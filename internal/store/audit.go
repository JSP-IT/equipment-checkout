package store

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Actor is who makes a change: a signed-in user, an API token or the system.
type Actor struct {
	UserID int64  // 0 when not a user
	Name   string // shown in the audit trail and the loan history
}

// SystemActor makes changes of its own, such as imports from the command line.
var SystemActor = Actor{Name: "system"}

func (a Actor) userID() any { return nullID(a.UserID) }

// nullID turns 0 into NULL.
func nullID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

// NewID returns a new random identifier for a record (a UUID).
func NewID() string { return uuid.NewString() }

// ValidID reports whether s looks like a record identifier: a UUID in lower case.
func ValidID(s string) bool {
	u, err := uuid.Parse(s)
	return err == nil && u.String() == s
}

// Audit actions. The entity is the first part.
const (
	AuditEquipmentCreated   = "equipment.created"
	AuditEquipmentUpdated   = "equipment.updated"
	AuditEquipmentDeleted   = "equipment.deleted"
	AuditCategoryCreated    = "category.created"
	AuditCategoryUpdated    = "category.updated"
	AuditCategoryDeleted    = "category.deleted"
	AuditBorrowerCreated    = "borrower.created"
	AuditBorrowerUpdated    = "borrower.updated"
	AuditBorrowerAnonymized = "borrower.anonymized"
	AuditBorrowerDeleted    = "borrower.deleted"
	AuditLoanCheckedOut     = "loan.checked_out"
	AuditLoanReturned       = "loan.returned"
	AuditLoanExtended       = "loan.extended"
	AuditImported           = "data.imported"
	AuditSettingsChanged    = "settings.changed"
	AuditWebhookChanged     = "webhook.changed"
	AuditTokenChanged       = "api_token.changed"
	AuditUserChanged        = "user.changed"
)

// AuditEvent is an entry of the audit trail.
type AuditEvent struct {
	ID       int64
	At       time.Time
	UserID   int64
	Actor    string
	Action   string
	Entity   string
	EntityID string
	Details  string
}

// audit adds an entry to the audit trail inside a transaction.
func audit(ctx context.Context, tx *sql.Tx, at string, a Actor, action, entityID, details string, demo bool) error {
	entity, _, _ := strings.Cut(action, ".")
	name := a.Name
	if name == "" {
		name = "system"
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO audit_events (at, user_id, actor, action, entity, entity_id, details, demo)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, at, a.userID(), name, action, entity, entityID, details, demo)
	return err
}

// Audit adds an entry to the audit trail on its own, for changes that are not stored in the register's tables
// (settings, webhooks, API tokens and users).
func (s *Store) Audit(ctx context.Context, a Actor, action, entityID, details string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error { return audit(ctx, tx, s.nowText(), a, action, entityID, details, false) })
}

// AuditFilter selects audit entries.
type AuditFilter struct {
	Entity   string // "" for all
	EntityID string
	Action   string
	Before   int64 // only entries with a smaller ID (for paging)
	Limit    int
	// ByTime orders the entries by the time of the event, not by when they were recorded: example data and
	// imports record events of the past after later ones. Not for paging with Before.
	ByTime bool
}

// AuditEvents lists audit entries, the latest first.
func (s *Store) AuditEvents(ctx context.Context, f AuditFilter) ([]AuditEvent, error) {
	q := "SELECT id, at, COALESCE(user_id, 0), actor, action, entity, entity_id, details FROM audit_events WHERE 1 = 1"
	var args []any
	if f.Entity != "" {
		q += " AND entity = ?"
		args = append(args, f.Entity)
	}
	if f.EntityID != "" {
		q += " AND entity_id = ?"
		args = append(args, f.EntityID)
	}
	if f.Action != "" {
		q += " AND action = ?"
		args = append(args, f.Action)
	}
	if f.Before > 0 {
		q += " AND id < ?"
		args = append(args, f.Before)
	}
	if f.Limit <= 0 || f.Limit > 500 {
		f.Limit = 100
	}
	if f.ByTime {
		q += " ORDER BY at DESC, id DESC LIMIT ?"
	} else {
		q += " ORDER BY id DESC LIMIT ?"
	}
	args = append(args, f.Limit)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditEvent
	for rows.Next() {
		var e AuditEvent
		var at string
		if err := rows.Scan(&e.ID, &at, &e.UserID, &e.Actor, &e.Action, &e.Entity, &e.EntityID, &e.Details); err != nil {
			return nil, err
		}
		e.At, _ = time.Parse(time.RFC3339, at)
		out = append(out, e)
	}
	return out, rows.Err()
}

// changed lists the names of the fields that differ, for the audit trail: "name, location".
func changed(fields ...any) string {
	var names []string
	for i := 0; i+2 < len(fields); i += 3 {
		if fields[i+1] != fields[i+2] {
			names = append(names, fields[i].(string))
		}
	}
	return strings.Join(names, ", ")
}
