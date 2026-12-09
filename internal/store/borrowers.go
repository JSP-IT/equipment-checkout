package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Borrower is a person or group that borrows equipment. Borrowers do not sign in.
type Borrower struct {
	ID         string
	Name       string
	Reference  string // a member, student or employee number, or ""
	Group      string // a class, team or department, or ""
	Email      string // for reminders, or ""
	Notes      string
	Active     bool
	Anonymized bool
	CreatedAt  time.Time
	UpdatedAt  time.Time
	OpenLoans  int
	Demo       bool
}

// BorrowerInput is what a form, an import or the API gives for a borrower.
type BorrowerInput struct {
	Name      string
	Reference string
	Group     string
	Email     string
	Notes     string
	Active    bool
}

// Errors of the borrower records.
var (
	ErrReferenceTaken = errors.New("another borrower has this reference")
	ErrOpenLoans      = errors.New("the borrower has equipment on loan")
)

// AnonymizedName replaces the name of an anonymised borrower.
const AnonymizedName = "–"

// BorrowerFilter selects borrowers.
type BorrowerFilter struct {
	Q               string // matched in the name, reference and group
	IncludeInactive bool
	WithOpenLoans   bool
	After           string // paging in ID order with Limit (the API)
	Limit           int
}

const borrowerSelect = `SELECT b.id, b.name, b.reference, b.grp, b.email, b.notes, b.active, b.anonymized_at IS NOT NULL,
	b.created_at, b.updated_at, b.demo, (SELECT COUNT(*) FROM loans l WHERE l.borrower_id = b.id AND l.returned_at IS NULL)
	FROM borrowers b`

func scanBorrower(row interface{ Scan(...any) error }) (Borrower, error) {
	var b Borrower
	var created, updated string
	err := row.Scan(&b.ID, &b.Name, &b.Reference, &b.Group, &b.Email, &b.Notes, &b.Active, &b.Anonymized, &created, &updated, &b.Demo, &b.OpenLoans)
	if errors.Is(err, sql.ErrNoRows) {
		return b, ErrNotFound
	}
	b.CreatedAt, _ = time.Parse(time.RFC3339, created)
	b.UpdatedAt, _ = time.Parse(time.RFC3339, updated)
	return b, err
}

// ListBorrowers lists borrowers by name.
func (s *Store) ListBorrowers(ctx context.Context, f BorrowerFilter) ([]Borrower, error) {
	q := borrowerSelect + " WHERE 1 = 1"
	var args []any
	if f.Q != "" {
		q += ` AND (b.name LIKE ? ESCAPE '\' OR b.reference LIKE ? ESCAPE '\' OR b.grp LIKE ? ESCAPE '\')`
		p := like(f.Q)
		args = append(args, p, p, p)
	}
	if !f.IncludeInactive {
		q += " AND b.active = 1"
	}
	if f.WithOpenLoans {
		q += " AND EXISTS (SELECT 1 FROM loans l WHERE l.borrower_id = b.id AND l.returned_at IS NULL)"
	}
	if f.Limit > 0 {
		if f.After != "" {
			q += " AND b.id > ?"
			args = append(args, f.After)
		}
		q += " ORDER BY b.id LIMIT ?"
		args = append(args, f.Limit)
	} else {
		q += " ORDER BY b.active DESC, b.name COLLATE NOCASE, b.id"
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Borrower
	for rows.Next() {
		b, err := scanBorrower(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// BorrowerByID returns a borrower.
func (s *Store) BorrowerByID(ctx context.Context, id string) (Borrower, error) {
	return scanBorrower(s.db.QueryRowContext(ctx, borrowerSelect+" WHERE b.id = ?", id))
}

// BorrowerByReference returns the borrower with a reference (case-insensitive).
func (s *Store) BorrowerByReference(ctx context.Context, ref string) (Borrower, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return Borrower{}, ErrNotFound
	}
	return scanBorrower(s.db.QueryRowContext(ctx, borrowerSelect+" WHERE b.reference = ? COLLATE NOCASE", ref))
}

func normalizeBorrower(in BorrowerInput) BorrowerInput {
	trim := strings.TrimSpace
	in.Name, in.Reference, in.Group, in.Email, in.Notes = trim(in.Name), trim(in.Reference), trim(in.Group), trim(in.Email), trim(in.Notes)
	return in
}

// CreateBorrower adds a borrower.
func (s *Store) CreateBorrower(ctx context.Context, in BorrowerInput, a Actor) (Borrower, error) {
	in = normalizeBorrower(in)
	id := NewID()
	err := s.inTx(ctx, func(tx *sql.Tx) error { return insertBorrower(ctx, tx, id, in, s.nowText(), a, false) })
	if err != nil {
		return Borrower{}, uniqueErr(err, "reference", ErrReferenceTaken)
	}
	return s.BorrowerByID(ctx, id)
}

func insertBorrower(ctx context.Context, tx *sql.Tx, id string, in BorrowerInput, now string, a Actor, demo bool) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO borrowers (id, name, reference, grp, email, notes, active, created_at, updated_at, demo)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, in.Name, in.Reference, in.Group, in.Email, in.Notes, in.Active, now, now, demo); err != nil {
		return err
	}
	// The audit trail names the borrower by ID only.
	return audit(ctx, tx, now, a, AuditBorrowerCreated, id, "", demo)
}

// UpdateBorrower changes a borrower. An anonymised borrower cannot be changed.
func (s *Store) UpdateBorrower(ctx context.Context, id string, in BorrowerInput, a Actor) (Borrower, error) {
	in = normalizeBorrower(in)
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		_, err := updateBorrower(ctx, tx, id, in, s.nowText(), a)
		return err
	})
	if err != nil {
		return Borrower{}, uniqueErr(err, "reference", ErrReferenceTaken)
	}
	return s.BorrowerByID(ctx, id)
}

// updateBorrower changes a borrower inside a transaction and reports whether anything changed.
func updateBorrower(ctx context.Context, tx *sql.Tx, id string, in BorrowerInput, now string, a Actor) (bool, error) {
	old, err := scanBorrower(tx.QueryRowContext(ctx, borrowerSelect+" WHERE b.id = ?", id))
	if err != nil {
		return false, err
	}
	if old.Anonymized {
		return false, ErrNotFound
	}
	details := changed("name", old.Name, in.Name, "reference", old.Reference, in.Reference, "group", old.Group, in.Group,
		"email", old.Email, in.Email, "notes", old.Notes, in.Notes, "active", old.Active, in.Active)
	if details == "" {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE borrowers SET name = ?, reference = ?, grp = ?, email = ?, notes = ?, active = ?, updated_at = ?
		WHERE id = ?`, in.Name, in.Reference, in.Group, in.Email, in.Notes, in.Active, now, id); err != nil {
		return false, err
	}
	return true, audit(ctx, tx, now, a, AuditBorrowerUpdated, id, details, old.Demo)
}

// AnonymizeBorrower removes a borrower's personal data and keeps the record, so that the lending history stays
// complete without saying who borrowed. A borrower with equipment on loan cannot be anonymised.
func (s *Store) AnonymizeBorrower(ctx context.Context, id string, a Actor) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		old, err := scanBorrower(tx.QueryRowContext(ctx, borrowerSelect+" WHERE b.id = ?", id))
		if err != nil {
			return err
		}
		if old.OpenLoans > 0 {
			return ErrOpenLoans
		}
		now := s.nowText()
		if _, err := tx.ExecContext(ctx, `UPDATE borrowers SET name = ?, reference = '', grp = '', email = '', notes = '', active = 0,
			anonymized_at = ?, updated_at = ? WHERE id = ?`, AnonymizedName, now, now, id); err != nil {
			return err
		}
		// Notes written at checkout and return may name the person too.
		if _, err := tx.ExecContext(ctx, "UPDATE loans SET checkout_note = '', return_note = '' WHERE borrower_id = ?", id); err != nil {
			return err
		}
		return audit(ctx, tx, now, a, AuditBorrowerAnonymized, id, "", old.Demo)
	})
}

// DeleteBorrower removes a borrower who has never borrowed anything.
func (s *Store) DeleteBorrower(ctx context.Context, id string, a Actor) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var demo bool
		err := tx.QueryRowContext(ctx, "SELECT demo FROM borrowers WHERE id = ?", id).Scan(&demo)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		var loans int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM loans WHERE borrower_id = ?", id).Scan(&loans); err != nil {
			return err
		}
		if loans > 0 {
			return ErrHasLoans
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM borrowers WHERE id = ?", id); err != nil {
			return err
		}
		return audit(ctx, tx, s.nowText(), a, AuditBorrowerDeleted, id, "", demo)
	})
}
