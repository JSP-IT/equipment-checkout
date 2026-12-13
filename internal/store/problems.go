package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
)

// Problem reports: an item is broken or missing. A report is made on the item's page, by another app of JSP-IT
// Business Suite (POST /api/suite/equipment/{id}/problems), such as Handover Log for a problem noted in a handover
// (the other app is then the report's source, with a link back), or by an inventory count that did not find the
// item. A report may take an item that is in use out of use (maintenance). An administrator marks a report
// resolved; putting the item back in use is a separate change of its status. A missing report is resolved by
// itself when the item turns up: it is found in an inventory count, returned or checked out. An item with an open
// missing report is marked missing.

// Audit actions of problem reports. They belong to the item, so they show in its audit trail.
const (
	AuditProblemReported = "equipment.problem_reported"
	AuditProblemResolved = "equipment.problem_resolved"
)

// ErrRetired is returned when a problem is reported with a retired item.
var ErrRetired = errors.New("the item is retired")

// Problem is a problem reported with an item.
type Problem struct {
	ID            string
	EquipmentID   string
	AssetTag      string
	EquipmentName string
	Kind          domain.ProblemKind
	Note          string
	// Maintenance tells that the report took the item out of use.
	Maintenance    bool
	SourceApp      string
	SourceTitle    string
	SourceURL      string
	IdempotencyKey string
	ReportedAt     time.Time
	ReportedBy     int64
	ReportedActor  string
	ResolvedAt     time.Time // zero while open
	ResolvedBy     int64
	ResolvedActor  string
	// CountID is the inventory count that reported the item missing, or "".
	CountID string
	// Location is the item's location now.
	Location string
	Demo     bool
}

// Resolved reports whether an administrator has marked the problem resolved.
func (p Problem) Resolved() bool { return !p.ResolvedAt.IsZero() }

// ProblemInput is a new problem report.
type ProblemInput struct {
	EquipmentID string
	Kind        domain.ProblemKind
	Note        string
	// Maintenance asks to take the item out of use, if it is in use.
	Maintenance bool
	SourceApp   string
	SourceTitle string
	SourceURL   string
	// IdempotencyKey makes the report once per item: a report with the same key returns the one made earlier.
	IdempotencyKey string
}

const problemSelect = `SELECT p.id, p.equipment_id, e.asset_tag, e.name, p.kind, p.note, p.maintenance, p.source_app, p.source_title,
	p.source_url, p.idempotency_key, p.reported_at, COALESCE(p.reported_by, 0), p.reported_actor, p.resolved_at,
	COALESCE(p.resolved_by, 0), p.resolved_actor, COALESCE(p.count_id, ''), e.location, p.demo
	FROM equipment_problems p JOIN equipment e ON e.id = p.equipment_id`

func scanProblem(row interface{ Scan(...any) error }) (Problem, error) {
	var p Problem
	var reported string
	var resolved sql.NullString
	err := row.Scan(&p.ID, &p.EquipmentID, &p.AssetTag, &p.EquipmentName, &p.Kind, &p.Note, &p.Maintenance, &p.SourceApp, &p.SourceTitle,
		&p.SourceURL, &p.IdempotencyKey, &reported, &p.ReportedBy, &p.ReportedActor, &resolved, &p.ResolvedBy, &p.ResolvedActor,
		&p.CountID, &p.Location, &p.Demo)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	if err != nil {
		return p, err
	}
	p.ReportedAt, _ = time.Parse(time.RFC3339, reported)
	p.ResolvedAt = parseTime(resolved)
	return p, nil
}

// ProblemByID returns a problem report.
func (s *Store) ProblemByID(ctx context.Context, id string) (Problem, error) {
	return scanProblem(s.db.QueryRowContext(ctx, problemSelect+" WHERE p.id = ?", id))
}

// Problems lists the problem reports of an item: the open ones first, then the resolved ones, the latest first.
func (s *Store) Problems(ctx context.Context, equipmentID string) ([]Problem, error) {
	rows, err := s.db.QueryContext(ctx, problemSelect+` WHERE p.equipment_id = ?
		ORDER BY p.resolved_at IS NOT NULL, p.reported_at DESC, p.id`, equipmentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Problem
	for rows.Next() {
		p, err := scanProblem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ReportProblem stores a problem report and, when it asks for it and the item is in use, takes the item out of
// use, in one transaction: the item's change is audited and makes its equipment.updated event. A report with the
// IdempotencyKey of an earlier report of the same item changes nothing and returns that report (created is false).
// It returns the report and the item after it. A retired item gives ErrRetired, an unknown one ErrNotFound.
func (s *Store) ReportProblem(ctx context.Context, in ProblemInput, a Actor) (p Problem, e Equipment, created bool, err error) {
	in.Note, in.SourceApp = strings.TrimSpace(in.Note), strings.TrimSpace(in.SourceApp)
	in.SourceTitle, in.SourceURL = strings.TrimSpace(in.SourceTitle), strings.TrimSpace(in.SourceURL)
	var id string
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		old, err := scanEquipment(tx.QueryRowContext(ctx, equipmentSelect+" WHERE e.id = ?", in.EquipmentID))
		if err != nil {
			return err
		}
		if in.IdempotencyKey != "" {
			err := tx.QueryRowContext(ctx, "SELECT id FROM equipment_problems WHERE equipment_id = ? AND idempotency_key = ?",
				old.ID, in.IdempotencyKey).Scan(&id)
			if err == nil {
				return nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		if old.Status == domain.StatusRetired {
			return ErrRetired
		}
		now := s.nowText()
		takeOut := in.Maintenance && old.Status == domain.StatusActive
		id = NewID()
		if _, err := tx.ExecContext(ctx, `INSERT INTO equipment_problems (id, equipment_id, kind, note, maintenance, source_app,
			source_title, source_url, idempotency_key, reported_at, reported_by, reported_actor, demo)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, old.ID, in.Kind, in.Note, takeOut, in.SourceApp, in.SourceTitle,
			in.SourceURL, in.IdempotencyKey, now, a.userID(), a.Name, old.Demo); err != nil {
			return err
		}
		// The audit trail names the kind and the source, not the note, which may name people.
		details := string(in.Kind)
		if in.SourceApp != "" {
			details += "; source " + in.SourceApp
		}
		if err := audit(ctx, tx, now, a, AuditProblemReported, old.ID, details, old.Demo); err != nil {
			return err
		}
		created = true
		if !takeOut {
			return nil
		}
		next := InputOf(old)
		next.Status = domain.StatusMaintenance
		changed, err := updateEquipment(ctx, tx, old.ID, 0, next, now, a)
		if err != nil || !changed {
			return err
		}
		return s.recordEquipment(ctx, tx, ChangeEquipmentUpdated, old.ID)
	})
	if err != nil {
		return Problem{}, Equipment{}, false, err
	}
	if p, err = s.ProblemByID(ctx, id); err != nil {
		return Problem{}, Equipment{}, false, err
	}
	if e, err = s.EquipmentByID(ctx, p.EquipmentID); err != nil {
		return Problem{}, Equipment{}, false, err
	}
	return p, e, created, nil
}

// ResolveProblem marks an open problem report of the item resolved. Resolving a resolved report changes nothing.
func (s *Store) ResolveProblem(ctx context.Context, equipmentID, id string, a Actor) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var resolved sql.NullString
		var demo bool
		err := tx.QueryRowContext(ctx, "SELECT resolved_at, demo FROM equipment_problems WHERE id = ? AND equipment_id = ?", id, equipmentID).
			Scan(&resolved, &demo)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil || resolved.Valid {
			return err
		}
		now := s.nowText()
		if _, err := tx.ExecContext(ctx, "UPDATE equipment_problems SET resolved_at = ?, resolved_by = ?, resolved_actor = ? WHERE id = ?",
			now, a.userID(), a.Name, id); err != nil {
			return err
		}
		return audit(ctx, tx, now, a, AuditProblemResolved, equipmentID, "", demo)
	})
}

// The reasons an item's missing reports are resolved by themselves, in the audit trail.
const (
	FoundByCount    = "found in an inventory count"
	FoundAtReturn   = "returned"
	FoundAtCheckout = "checked out"
)

// resolveMissing marks the open missing reports of an item resolved, inside a transaction: the item has turned up
// (found in an inventory count, returned or checked out). Each resolved report is audited with the reason.
func resolveMissing(ctx context.Context, tx *sql.Tx, equipmentID, now string, a Actor, reason string) error {
	rows, err := tx.QueryContext(ctx, `SELECT id, demo FROM equipment_problems WHERE equipment_id = ? AND kind = 'missing'
		AND resolved_at IS NULL`, equipmentID)
	if err != nil {
		return err
	}
	type open struct {
		id   string
		demo bool
	}
	var list []open
	for rows.Next() {
		var o open
		if err := rows.Scan(&o.id, &o.demo); err != nil {
			rows.Close()
			return err
		}
		list = append(list, o)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, o := range list {
		if _, err := tx.ExecContext(ctx, "UPDATE equipment_problems SET resolved_at = ?, resolved_by = ?, resolved_actor = ? WHERE id = ?",
			now, a.userID(), a.Name, o.id); err != nil {
			return err
		}
		if err := audit(ctx, tx, now, a, AuditProblemResolved, equipmentID, "missing; "+reason, o.demo); err != nil {
			return err
		}
	}
	return nil
}

// OpenMissing lists the open missing reports of the items that are not retired, the latest first. An item with two
// open reports is listed twice.
func (s *Store) OpenMissing(ctx context.Context) ([]Problem, error) {
	rows, err := s.db.QueryContext(ctx, problemSelect+` WHERE p.kind = 'missing' AND p.resolved_at IS NULL AND e.status != 'retired'
		ORDER BY p.reported_at DESC, p.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Problem
	for rows.Next() {
		p, err := scanProblem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
