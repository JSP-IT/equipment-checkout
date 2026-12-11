package store

import (
	"context"
	"database/sql"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
)

// The webhook deliveries of a change are recorded in the same transaction as the change itself (a transactional
// outbox): a change that is stored always has its events, and a change that fails or is rolled back has none. The
// dispatcher sends the recorded deliveries afterwards. The store does not know the events' format: an EventMaker,
// set by the webhooks package, turns each change into an event. Demo data never makes events.

// ChangeKind names a change that other systems hear about.
type ChangeKind string

// The changes that make events.
const (
	ChangeEquipmentCreated ChangeKind = "equipment.created"
	ChangeEquipmentUpdated ChangeKind = "equipment.updated"
	ChangeEquipmentDeleted ChangeKind = "equipment.deleted"
	ChangeLoanCheckedOut   ChangeKind = "loan.checked-out"
	ChangeLoanReturned     ChangeKind = "loan.returned"
	ChangeLoanExtended     ChangeKind = "loan.extended"
	ChangeLoanOverdue      ChangeKind = "loan.overdue"
)

// Change is a stored change, with the record as it is after the change, read in the change's transaction.
type Change struct {
	Kind ChangeKind
	// Equipment is the item of an equipment change; of a deleted item only ID, AssetTag and Demo are set.
	Equipment Equipment
	// Loan is the loan of a loan change.
	Loan Loan
	// Today is the day the change is about, for the loan's state; zero for the day of the event's time.
	Today domain.Date
}

func (c Change) demo() bool {
	if c.Kind == ChangeLoanCheckedOut || c.Kind == ChangeLoanReturned || c.Kind == ChangeLoanExtended || c.Kind == ChangeLoanOverdue {
		return c.Loan.Demo
	}
	return c.Equipment.Demo
}

// OutboxEvent is an event ready to be delivered.
type OutboxEvent struct {
	ID      string // the event's ID, the same for every endpoint
	Type    string
	Subject string
	Payload []byte // the exact bytes to send
}

// EventMaker turns a change into an event, or returns nil for no event.
type EventMaker func(Change) (*OutboxEvent, error)

// SetEventMaker sets the function that turns changes into events. Call it before the store is used; without it no
// events are recorded.
func (s *Store) SetEventMaker(m EventMaker) { s.events = m }

// record makes the event of a change and records a delivery for every active endpoint that wants it, inside the
// change's transaction.
func (s *Store) record(ctx context.Context, tx *sql.Tx, c Change) error {
	if s.events == nil || c.demo() {
		return nil
	}
	endpoints, err := activeEndpoints(ctx, tx)
	if err != nil || len(endpoints) == 0 {
		return err
	}
	ev, err := s.events(c)
	if err != nil || ev == nil {
		return err
	}
	now := s.nowText()
	for _, e := range endpoints {
		if !e.Wants(ev.Type) {
			continue
		}
		if err := insertDelivery(ctx, tx, e.ID, ev, now); err != nil {
			return err
		}
	}
	return nil
}

// recordEquipment reads an item in the transaction and records its change.
func (s *Store) recordEquipment(ctx context.Context, tx *sql.Tx, kind ChangeKind, id string) error {
	if s.events == nil {
		return nil
	}
	e, err := scanEquipment(tx.QueryRowContext(ctx, equipmentSelect+" WHERE e.id = ?", id))
	if err != nil {
		return err
	}
	return s.record(ctx, tx, Change{Kind: kind, Equipment: e})
}

// recordLoan reads a loan in the transaction and records its change.
func (s *Store) recordLoan(ctx context.Context, tx *sql.Tx, kind ChangeKind, id string, today domain.Date) error {
	if s.events == nil {
		return nil
	}
	l, err := scanLoan(tx.QueryRowContext(ctx, loanSelect+" WHERE l.id = ?", id))
	if err != nil {
		return err
	}
	return s.record(ctx, tx, Change{Kind: kind, Loan: l, Today: today})
}

// activeEndpoints returns the IDs and event types of the endpoints that are on.
func activeEndpoints(ctx context.Context, tx *sql.Tx) ([]WebhookEndpoint, error) {
	rows, err := tx.QueryContext(ctx, "SELECT id, events FROM webhook_endpoints WHERE active = 1 ORDER BY created_at, id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WebhookEndpoint
	for rows.Next() {
		var e WebhookEndpoint
		var events string
		if err := rows.Scan(&e.ID, &events); err != nil {
			return nil, err
		}
		e.Events = splitEvents(events)
		out = append(out, e)
	}
	return out, rows.Err()
}

func insertDelivery(ctx context.Context, tx *sql.Tx, endpointID string, ev *OutboxEvent, now string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO webhook_deliveries (id, endpoint_id, event_id, event_type, subject, payload, status,
		next_attempt_at, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, 'pending', ?, ?, ?)`,
		NewID(), endpointID, ev.ID, ev.Type, ev.Subject, string(ev.Payload), now, now, now)
	return err
}
