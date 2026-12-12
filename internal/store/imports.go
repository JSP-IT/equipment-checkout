package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
)

// CSV imports are checked row by row by the caller and then stored all or nothing, in one transaction.

// ImportEquipmentRow is one item of an import: an update of ID, or a new item when ID is "".
type ImportEquipmentRow struct {
	ID       string
	Input    EquipmentInput // CategoryID is ignored: Category names it
	Category string         // the category's name; a missing category is created; "" for none
}

// ImportResult counts what an import did and lists the records it created or changed.
type ImportResult struct {
	Created, Updated, Unchanged int
	Categories                  int // categories created
	CreatedIDs, UpdatedIDs      []string
}

// ImportEquipment stores the rows of an equipment import, with the events of the items created and changed, in
// one transaction.
func (s *Store) ImportEquipment(ctx context.Context, rows []ImportEquipmentRow, a Actor) (ImportResult, error) {
	var res ImportResult
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowText()
		categories := map[string]string{} // lower-case name -> ID
		category := func(name string) (string, error) {
			name = strings.TrimSpace(name)
			if name == "" {
				return "", nil
			}
			key := strings.ToLower(name)
			if id, ok := categories[key]; ok {
				return id, nil
			}
			var id string
			err := tx.QueryRowContext(ctx, "SELECT id FROM categories WHERE name = ?", name).Scan(&id)
			if errors.Is(err, sql.ErrNoRows) {
				id = NewID()
				if _, err := tx.ExecContext(ctx, "INSERT INTO categories (id, name) VALUES (?, ?)", id, name); err != nil {
					return "", err
				}
				if err := audit(ctx, tx, now, a, AuditCategoryCreated, id, name, false); err != nil {
					return "", err
				}
				res.Categories++
			} else if err != nil {
				return "", err
			}
			categories[key] = id
			return id, nil
		}
		for i, row := range rows {
			in := normalizeEquipment(row.Input)
			var err error
			if in.CategoryID, err = category(row.Category); err != nil {
				return err
			}
			if row.ID == "" {
				id := NewID()
				if err := insertEquipment(ctx, tx, id, in, now, a, false); err != nil {
					return rowError(i, uniqueErr(err, "asset_tag", ErrAssetTagTaken))
				}
				if err := s.recordEquipment(ctx, tx, ChangeEquipmentCreated, id); err != nil {
					return err
				}
				res.Created++
				res.CreatedIDs = append(res.CreatedIDs, id)
				continue
			}
			changed, err := updateEquipment(ctx, tx, row.ID, 0, in, now, a)
			if err != nil {
				return rowError(i, uniqueErr(err, "asset_tag", ErrAssetTagTaken))
			}
			if changed {
				if err := s.recordEquipment(ctx, tx, ChangeEquipmentUpdated, row.ID); err != nil {
					return err
				}
				res.Updated++
				res.UpdatedIDs = append(res.UpdatedIDs, row.ID)
			} else {
				res.Unchanged++
			}
		}
		return audit(ctx, tx, now, a, AuditImported, "equipment", importSummary(res), false)
	})
	return res, err
}

// ImportBorrowerRow is one borrower of an import: an update of ID, or a new borrower when ID is "".
type ImportBorrowerRow struct {
	ID    string
	Input BorrowerInput
}

// ImportBorrowers stores the rows of a borrower import in one transaction.
func (s *Store) ImportBorrowers(ctx context.Context, rows []ImportBorrowerRow, a Actor) (ImportResult, error) {
	var res ImportResult
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowText()
		for i, row := range rows {
			in := normalizeBorrower(row.Input)
			if row.ID == "" {
				id := NewID()
				if err := insertBorrower(ctx, tx, id, in, now, a, false); err != nil {
					return rowError(i, uniqueErr(err, "reference", ErrReferenceTaken))
				}
				res.Created++
				res.CreatedIDs = append(res.CreatedIDs, id)
				continue
			}
			changed, err := updateBorrower(ctx, tx, row.ID, in, now, a)
			if err != nil {
				return rowError(i, uniqueErr(err, "reference", ErrReferenceTaken))
			}
			if changed {
				res.Updated++
				res.UpdatedIDs = append(res.UpdatedIDs, row.ID)
			} else {
				res.Unchanged++
			}
		}
		return audit(ctx, tx, now, a, AuditImported, "borrowers", importSummary(res), false)
	})
	return res, err
}

// RowError tells which row of an import failed in the database.
type RowError struct {
	Row int // index in the rows given
	Err error
}

func (e *RowError) Error() string { return "row " + strconv.Itoa(e.Row+1) + ": " + e.Err.Error() }
func (e *RowError) Unwrap() error { return e.Err }

func rowError(i int, err error) error { return &RowError{Row: i, Err: err} }

func importSummary(r ImportResult) string {
	return "created " + strconv.Itoa(r.Created) + ", updated " + strconv.Itoa(r.Updated) + ", unchanged " + strconv.Itoa(r.Unchanged)
}
