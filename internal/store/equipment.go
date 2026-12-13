package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
)

// Equipment is an item of the register.
type Equipment struct {
	ID           string
	AssetTag     string
	Name         string
	CategoryID   string
	CategoryName string
	LoanDays     int // the category's loan period, 0 for the default
	Description  string
	SerialNumber string
	Location     string
	Condition    domain.Condition
	Status       domain.Status
	Notes        string
	ExternalRef  string
	// The next inspection, the next calibration and the end of the warranty; zero when not set.
	InspectionDue  domain.Date
	CalibrationDue domain.Date
	WarrantyEnds   domain.Date
	Version        int
	CreatedAt      time.Time
	UpdatedAt      time.Time
	Demo           bool
	// Missing tells that the item has an open missing report: it was not found, for example in an inventory count,
	// and needs to be looked for.
	Missing bool
	// Loan is the open loan of an item that is out, or nil.
	Loan *Loan
}

// Availability tells whether the item can be lent now.
func (e Equipment) Availability() domain.Availability {
	return domain.AvailabilityOf(e.Status, e.Loan != nil)
}

// ServiceDates lists the item's care dates that are set: inspection, calibration, warranty.
func (e Equipment) ServiceDates() []domain.ServiceDate {
	var out []domain.ServiceDate
	for _, sd := range []domain.ServiceDate{{Kind: domain.ServiceInspection, Date: e.InspectionDue},
		{Kind: domain.ServiceCalibration, Date: e.CalibrationDue}, {Kind: domain.ServiceWarranty, Date: e.WarrantyEnds}} {
		if !sd.Date.IsZero() {
			out = append(out, sd)
		}
	}
	return out
}

// EquipmentInput is what a form or the API gives for an item.
type EquipmentInput struct {
	AssetTag     string
	Name         string
	CategoryID   string
	Description  string
	SerialNumber string
	Location     string
	Condition    domain.Condition
	Status       domain.Status
	Notes        string
	ExternalRef  string
	// Care dates; zero for none.
	InspectionDue  domain.Date
	CalibrationDue domain.Date
	WarrantyEnds   domain.Date
}

// InputOf returns what an item holds as an input, for a change of some of its fields.
func InputOf(e Equipment) EquipmentInput {
	return EquipmentInput{AssetTag: e.AssetTag, Name: e.Name, CategoryID: e.CategoryID, Description: e.Description,
		SerialNumber: e.SerialNumber, Location: e.Location, Condition: e.Condition, Status: e.Status, Notes: e.Notes,
		ExternalRef: e.ExternalRef, InspectionDue: e.InspectionDue, CalibrationDue: e.CalibrationDue, WarrantyEnds: e.WarrantyEnds}
}

// Errors of the equipment register.
var (
	ErrAssetTagTaken = errors.New("another item has this asset tag")
	ErrConflict      = errors.New("the record was changed by someone else")
	ErrHasLoans      = errors.New("the record has loans")
)

// EquipmentFilter selects equipment.
type EquipmentFilter struct {
	Q              string // matched in the asset tag, name, serial number, location and description
	CategoryID     string
	Availability   domain.Availability
	Condition      domain.Condition
	IncludeRetired bool
	ExternalRef    string
	UpdatedSince   time.Time
	// Missing lists only the items marked missing.
	Missing bool
	// Location lists only the items in this location (exact, case-insensitive).
	Location string
	// After and Limit page through the items in ID order (the API); without Limit all items are listed by
	// asset tag.
	After string
	Limit int
}

// missingExists is true for an item (e) with an open missing report.
const missingExists = `EXISTS (SELECT 1 FROM equipment_problems mp WHERE mp.equipment_id = e.id AND mp.kind = 'missing' AND mp.resolved_at IS NULL)`

const equipmentSelect = `SELECT e.id, e.asset_tag, e.name, COALESCE(e.category_id, ''), COALESCE(c.name, ''), COALESCE(c.loan_days, 0),
	e.description, e.serial_number, e.location, e.condition, e.status, e.notes, e.external_ref, e.version, e.created_at, e.updated_at, e.demo,
	COALESCE(e.inspection_due, ''), COALESCE(e.calibration_due, ''), COALESCE(e.warranty_ends, ''),
	COALESCE(l.id, ''), COALESCE(l.borrower_id, ''), COALESCE(b.name, ''), COALESCE(l.due_date, ''), COALESCE(l.checked_out_at, ''),
	` + missingExists + `
	FROM equipment e
	LEFT JOIN categories c ON c.id = e.category_id
	LEFT JOIN loans l ON l.equipment_id = e.id AND l.returned_at IS NULL
	LEFT JOIN borrowers b ON b.id = l.borrower_id`

func scanEquipment(row interface{ Scan(...any) error }) (Equipment, error) {
	var e Equipment
	var created, updated, inspection, calibration, warranty, loanID, borrowerID, borrowerName, due, out string
	err := row.Scan(&e.ID, &e.AssetTag, &e.Name, &e.CategoryID, &e.CategoryName, &e.LoanDays, &e.Description, &e.SerialNumber,
		&e.Location, &e.Condition, &e.Status, &e.Notes, &e.ExternalRef, &e.Version, &created, &updated, &e.Demo,
		&inspection, &calibration, &warranty, &loanID, &borrowerID, &borrowerName, &due, &out, &e.Missing)
	if errors.Is(err, sql.ErrNoRows) {
		return e, ErrNotFound
	}
	if err != nil {
		return e, err
	}
	e.CreatedAt, _ = time.Parse(time.RFC3339, created)
	e.UpdatedAt, _ = time.Parse(time.RFC3339, updated)
	e.InspectionDue, _ = domain.ParseDate(inspection)
	e.CalibrationDue, _ = domain.ParseDate(calibration)
	e.WarrantyEnds, _ = domain.ParseDate(warranty)
	if loanID != "" {
		l := &Loan{ID: loanID, EquipmentID: e.ID, AssetTag: e.AssetTag, EquipmentName: e.Name, BorrowerID: borrowerID, BorrowerName: borrowerName}
		l.DueDate, _ = domain.ParseDate(due)
		l.CheckedOutAt, _ = time.Parse(time.RFC3339, out)
		e.Loan = l
	}
	return e, nil
}

// ListEquipment lists equipment with its open loans.
func (s *Store) ListEquipment(ctx context.Context, f EquipmentFilter) ([]Equipment, error) {
	q := equipmentSelect + " WHERE 1 = 1"
	var args []any
	if f.Q != "" {
		q += ` AND (e.asset_tag LIKE ? ESCAPE '\' OR e.name LIKE ? ESCAPE '\' OR e.serial_number LIKE ? ESCAPE '\'
			OR e.location LIKE ? ESCAPE '\' OR e.description LIKE ? ESCAPE '\')`
		p := like(f.Q)
		args = append(args, p, p, p, p, p)
	}
	if f.CategoryID != "" {
		q += " AND e.category_id = ?"
		args = append(args, f.CategoryID)
	}
	switch f.Availability {
	case domain.Available:
		q += " AND e.status = 'active' AND l.id IS NULL"
	case domain.AvailabilityOnLoan:
		q += " AND e.status = 'active' AND l.id IS NOT NULL"
	case domain.AvailabilityInRepair:
		q += " AND e.status = 'maintenance'"
	case domain.AvailabilityRetired:
		q += " AND e.status = 'retired'"
	default:
		if !f.IncludeRetired {
			q += " AND e.status != 'retired'"
		}
	}
	if f.Condition != "" {
		q += " AND e.condition = ?"
		args = append(args, f.Condition)
	}
	if f.ExternalRef != "" {
		q += " AND e.external_ref = ?"
		args = append(args, f.ExternalRef)
	}
	if !f.UpdatedSince.IsZero() {
		q += " AND e.updated_at >= ?"
		args = append(args, f.UpdatedSince.UTC().Format(time.RFC3339))
	}
	if f.Missing {
		q += " AND " + missingExists
	}
	if f.Location != "" {
		q += " AND e.location = ? COLLATE NOCASE"
		args = append(args, strings.TrimSpace(f.Location))
	}
	if f.Limit > 0 {
		if f.After != "" {
			q += " AND e.id > ?"
			args = append(args, f.After)
		}
		q += " ORDER BY e.id LIMIT ?"
		args = append(args, f.Limit)
	} else {
		q += " ORDER BY e.asset_tag COLLATE NOCASE, e.id"
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Equipment
	for rows.Next() {
		e, err := scanEquipment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// EquipmentByID returns an item with its open loan.
func (s *Store) EquipmentByID(ctx context.Context, id string) (Equipment, error) {
	return scanEquipment(s.db.QueryRowContext(ctx, equipmentSelect+" WHERE e.id = ?", id))
}

// EquipmentByTag returns an item by its asset tag (case-insensitive).
func (s *Store) EquipmentByTag(ctx context.Context, tag string) (Equipment, error) {
	return scanEquipment(s.db.QueryRowContext(ctx, equipmentSelect+" WHERE e.asset_tag = ?", strings.TrimSpace(tag)))
}

// ServiceDue lists the items in use or in maintenance (not retired) that have a care date (inspection,
// calibration or warranty end) from from to to, both included; a zero from has no lower limit. They are sorted by
// asset tag.
func (s *Store) ServiceDue(ctx context.Context, from, to domain.Date) ([]Equipment, error) {
	low := "0000-00-00"
	if !from.IsZero() {
		low = from.String()
	}
	high := to.String()
	rows, err := s.db.QueryContext(ctx, equipmentSelect+` WHERE e.status != 'retired'
		AND ((e.inspection_due BETWEEN ? AND ?) OR (e.calibration_due BETWEEN ? AND ?) OR (e.warranty_ends BETWEEN ? AND ?))
		ORDER BY e.asset_tag COLLATE NOCASE, e.id`, low, high, low, high, low, high)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Equipment
	for rows.Next() {
		e, err := scanEquipment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// AvailabilityCounts counts the items by availability.
func (s *Store) AvailabilityCounts(ctx context.Context) (map[domain.Availability]int, error) {
	out := map[domain.Availability]int{}
	var avail, onLoan, repair, retired int
	err := s.db.QueryRowContext(ctx, `SELECT
		COALESCE(SUM(e.status = 'active' AND l.id IS NULL), 0), COALESCE(SUM(e.status = 'active' AND l.id IS NOT NULL), 0),
		COALESCE(SUM(e.status = 'maintenance'), 0), COALESCE(SUM(e.status = 'retired'), 0)
		FROM equipment e LEFT JOIN loans l ON l.equipment_id = e.id AND l.returned_at IS NULL`).Scan(&avail, &onLoan, &repair, &retired)
	out[domain.Available], out[domain.AvailabilityOnLoan], out[domain.AvailabilityInRepair], out[domain.AvailabilityRetired] = avail, onLoan, repair, retired
	return out, err
}

func normalizeEquipment(in EquipmentInput) EquipmentInput {
	trim := strings.TrimSpace
	in.AssetTag, in.Name, in.Description, in.SerialNumber = trim(in.AssetTag), trim(in.Name), trim(in.Description), trim(in.SerialNumber)
	in.Location, in.Notes, in.ExternalRef = trim(in.Location), trim(in.Notes), trim(in.ExternalRef)
	if in.Condition == "" {
		in.Condition = domain.ConditionGood
	}
	if in.Status == "" {
		in.Status = domain.StatusActive
	}
	return in
}

func uniqueErr(err error, field string, replacement error) error {
	if err != nil && strings.Contains(err.Error(), "UNIQUE") && strings.Contains(err.Error(), field) {
		return replacement
	}
	return err
}

// CreateEquipment adds an item and records its equipment.created event.
func (s *Store) CreateEquipment(ctx context.Context, in EquipmentInput, a Actor) (Equipment, error) {
	in = normalizeEquipment(in)
	id := NewID()
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if err := insertEquipment(ctx, tx, id, in, s.nowText(), a, false); err != nil {
			return err
		}
		return s.recordEquipment(ctx, tx, ChangeEquipmentCreated, id)
	})
	if err != nil {
		return Equipment{}, uniqueErr(err, "asset_tag", ErrAssetTagTaken)
	}
	return s.EquipmentByID(ctx, id)
}

func insertEquipment(ctx context.Context, tx *sql.Tx, id string, in EquipmentInput, now string, a Actor, demo bool) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO equipment (id, asset_tag, name, category_id, description, serial_number, location,
		condition, status, notes, external_ref, inspection_due, calibration_due, warranty_ends, created_at, updated_at, created_by,
		updated_by, demo) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, in.AssetTag, in.Name, nullText(in.CategoryID), in.Description, in.SerialNumber, in.Location, in.Condition, in.Status,
		in.Notes, in.ExternalRef, nullText(in.InspectionDue.String()), nullText(in.CalibrationDue.String()),
		nullText(in.WarrantyEnds.String()), now, now, a.userID(), a.userID(), demo); err != nil {
		return err
	}
	return audit(ctx, tx, now, a, AuditEquipmentCreated, id, in.AssetTag, demo)
}

// nullText turns "" into NULL.
func nullText(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// UpdateEquipment changes an item and, when anything changed, records its equipment.updated event. With
// version > 0 the change is refused with ErrConflict when someone else has changed the item since that version was
// read.
func (s *Store) UpdateEquipment(ctx context.Context, id string, version int, in EquipmentInput, a Actor) (Equipment, error) {
	in = normalizeEquipment(in)
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		changed, err := updateEquipment(ctx, tx, id, version, in, s.nowText(), a)
		if err != nil || !changed {
			return err
		}
		return s.recordEquipment(ctx, tx, ChangeEquipmentUpdated, id)
	})
	if err != nil {
		return Equipment{}, uniqueErr(err, "asset_tag", ErrAssetTagTaken)
	}
	return s.EquipmentByID(ctx, id)
}

// updateEquipment changes an item inside a transaction and reports whether anything changed.
func updateEquipment(ctx context.Context, tx *sql.Tx, id string, version int, in EquipmentInput, now string, a Actor) (bool, error) {
	old, err := scanEquipment(tx.QueryRowContext(ctx, equipmentSelect+" WHERE e.id = ?", id))
	if err != nil {
		return false, err
	}
	if version > 0 && old.Version != version {
		return false, ErrConflict
	}
	details := changed("asset_tag", old.AssetTag, in.AssetTag, "name", old.Name, in.Name, "category", old.CategoryID, in.CategoryID,
		"description", old.Description, in.Description, "serial_number", old.SerialNumber, in.SerialNumber,
		"location", old.Location, in.Location, "condition", string(old.Condition), string(in.Condition),
		"status", string(old.Status), string(in.Status), "notes", old.Notes, in.Notes, "external_ref", old.ExternalRef, in.ExternalRef,
		"inspection_due", old.InspectionDue.String(), in.InspectionDue.String(),
		"calibration_due", old.CalibrationDue.String(), in.CalibrationDue.String(),
		"warranty_ends", old.WarrantyEnds.String(), in.WarrantyEnds.String())
	if details == "" {
		return false, nil // nothing changed
	}
	if _, err := tx.ExecContext(ctx, `UPDATE equipment SET asset_tag = ?, name = ?, category_id = ?, description = ?, serial_number = ?,
		location = ?, condition = ?, status = ?, notes = ?, external_ref = ?, inspection_due = ?, calibration_due = ?, warranty_ends = ?,
		version = version + 1, updated_at = ?, updated_by = ? WHERE id = ?`, in.AssetTag, in.Name, nullText(in.CategoryID), in.Description,
		in.SerialNumber, in.Location, in.Condition, in.Status, in.Notes, in.ExternalRef, nullText(in.InspectionDue.String()),
		nullText(in.CalibrationDue.String()), nullText(in.WarrantyEnds.String()), now, a.userID(), id); err != nil {
		return false, err
	}
	if old.Status != in.Status {
		details += "; status " + string(old.Status) + " → " + string(in.Status)
	}
	if old.Condition != in.Condition {
		details += "; condition " + string(old.Condition) + " → " + string(in.Condition)
	}
	return true, audit(ctx, tx, now, a, AuditEquipmentUpdated, id, details, old.Demo)
}

// DeleteEquipment removes an item that has never been lent and records its equipment.deleted event. Items with
// loans are retired instead, so that the lending history stays.
func (s *Store) DeleteEquipment(ctx context.Context, id string, a Actor) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var tag string
		var demo bool
		err := tx.QueryRowContext(ctx, "SELECT asset_tag, demo FROM equipment WHERE id = ?", id).Scan(&tag, &demo)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		var loans int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM loans WHERE equipment_id = ?", id).Scan(&loans); err != nil {
			return err
		}
		if loans > 0 {
			return ErrHasLoans
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM equipment WHERE id = ?", id); err != nil {
			return err
		}
		if err := audit(ctx, tx, s.nowText(), a, AuditEquipmentDeleted, id, tag, demo); err != nil {
			return err
		}
		return s.record(ctx, tx, Change{Kind: ChangeEquipmentDeleted, Equipment: Equipment{ID: id, AssetTag: tag, Demo: demo}})
	})
}
