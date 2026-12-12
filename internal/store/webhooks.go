package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"
)

// WebhookEndpoint is a receiver of webhook events.
type WebhookEndpoint struct {
	ID          string
	URL         string
	Description string
	// Secret is the signing secret in clear text; "" when it cannot be decrypted (SecretUnreadable).
	Secret           string
	SecretUnreadable bool
	Events           []string // event types; empty for all
	Active           bool
	DisabledReason   string // why the app turned it off, or ""
	CreatedAt        time.Time
	UpdatedAt        time.Time
	Pending          int // deliveries waiting
	Failed           int // deliveries that failed for good, in the log
}

// Wants reports whether the endpoint receives events of type typ.
func (e WebhookEndpoint) Wants(typ string) bool {
	return len(e.Events) == 0 || slices.Contains(e.Events, typ)
}

// Webhook delivery states.
const (
	WebhookPending   = "pending"
	WebhookSucceeded = "succeeded"
	WebhookFailed    = "failed"
)

// WebhookDelivery is one event to one endpoint, with the state of its attempts.
type WebhookDelivery struct {
	ID             string
	EndpointID     string
	EventID        string // also the webhook-id header, the same on every attempt
	EventType      string
	Subject        string
	Payload        []byte
	Status         string
	Attempts       int
	NextAttemptAt  time.Time
	LastStatusCode int
	LastError      string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

const endpointSelect = `SELECT w.id, w.url, w.description, w.secret, w.events, w.active, w.disabled_reason, w.created_at, w.updated_at,
	(SELECT COUNT(*) FROM webhook_deliveries d WHERE d.endpoint_id = w.id AND d.status = 'pending'),
	(SELECT COUNT(*) FROM webhook_deliveries d WHERE d.endpoint_id = w.id AND d.status = 'failed')
	FROM webhook_endpoints w`

func (s *Store) scanEndpoint(row interface{ Scan(...any) error }) (WebhookEndpoint, error) {
	var e WebhookEndpoint
	var secret, events, created, updated string
	err := row.Scan(&e.ID, &e.URL, &e.Description, &secret, &events, &e.Active, &e.DisabledReason, &created, &updated, &e.Pending, &e.Failed)
	if errors.Is(err, sql.ErrNoRows) {
		return e, ErrNotFound
	}
	if err != nil {
		return e, err
	}
	if e.Secret, err = s.openSecret(e.ID, secret); err != nil {
		e.Secret, e.SecretUnreadable = "", true
	}
	e.Events = splitEvents(events)
	e.CreatedAt, _ = time.Parse(time.RFC3339, created)
	e.UpdatedAt, _ = time.Parse(time.RFC3339, updated)
	return e, nil
}

func splitEvents(events string) []string { return strings.Fields(events) }

// WebhookEndpoints lists the endpoints, the oldest first.
func (s *Store) WebhookEndpoints(ctx context.Context) ([]WebhookEndpoint, error) {
	rows, err := s.db.QueryContext(ctx, endpointSelect+" ORDER BY w.created_at, w.id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WebhookEndpoint
	for rows.Next() {
		e, err := s.scanEndpoint(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// WebhookEndpoint returns an endpoint.
func (s *Store) WebhookEndpoint(ctx context.Context, id string) (WebhookEndpoint, error) {
	return s.scanEndpoint(s.db.QueryRowContext(ctx, endpointSelect+" WHERE w.id = ?", id))
}

// CreateWebhookEndpoint adds an endpoint with its secret.
func (s *Store) CreateWebhookEndpoint(ctx context.Context, e WebhookEndpoint, a Actor) (string, error) {
	id := NewID()
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowText()
		if _, err := tx.ExecContext(ctx, `INSERT INTO webhook_endpoints (id, url, description, secret, events, active, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, 1, ?, ?)`, id, e.URL, strings.TrimSpace(e.Description), s.sealSecret(id, e.Secret), strings.Join(e.Events, " "), now, now); err != nil {
			return err
		}
		return audit(ctx, tx, now, a, AuditWebhookChanged, id, "created", false)
	})
	return id, err
}

// UpdateWebhookEndpoint changes an endpoint's address, description, events and whether it is on. Turning it on
// clears the reason the app turned it off.
func (s *Store) UpdateWebhookEndpoint(ctx context.Context, e WebhookEndpoint, a Actor) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowText()
		res, err := tx.ExecContext(ctx, `UPDATE webhook_endpoints SET url = ?, description = ?, events = ?, active = ?,
			disabled_reason = CASE WHEN ? THEN '' ELSE disabled_reason END, updated_at = ? WHERE id = ?`,
			e.URL, strings.TrimSpace(e.Description), strings.Join(e.Events, " "), e.Active, e.Active, now, e.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		state := "updated, off"
		if e.Active {
			state = "updated, on"
		}
		return audit(ctx, tx, now, a, AuditWebhookChanged, e.ID, state, false)
	})
}

// SetWebhookSecret replaces an endpoint's secret.
func (s *Store) SetWebhookSecret(ctx context.Context, id, secret string, a Actor) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowText()
		res, err := tx.ExecContext(ctx, "UPDATE webhook_endpoints SET secret = ?, updated_at = ? WHERE id = ?", s.sealSecret(id, secret), now, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return audit(ctx, tx, now, a, AuditWebhookChanged, id, "new secret", false)
	})
}

// DisableWebhookEndpoint turns an endpoint off on behalf of the app, for example when the receiver answers 410 Gone.
func (s *Store) DisableWebhookEndpoint(ctx context.Context, id, reason string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowText()
		if _, err := tx.ExecContext(ctx, "UPDATE webhook_endpoints SET active = 0, disabled_reason = ?, updated_at = ? WHERE id = ?",
			reason, now, id); err != nil {
			return err
		}
		return audit(ctx, tx, now, SystemActor, AuditWebhookChanged, id, "turned off: "+reason, false)
	})
}

// DeleteWebhookEndpoint removes an endpoint and its delivery log.
func (s *Store) DeleteWebhookEndpoint(ctx context.Context, id string, a Actor) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "DELETE FROM webhook_endpoints WHERE id = ?", id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return audit(ctx, tx, s.nowText(), a, AuditWebhookChanged, id, "deleted", false)
	})
}

// EnqueueWebhook records an event that is not about a stored change (such as a test event) for every active
// endpoint that wants it, or only for endpointID when it is given, and returns the number of deliveries made. The
// events of changes are recorded with the changes themselves (see outbox.go). The first attempt is due at once.
func (s *Store) EnqueueWebhook(ctx context.Context, ev OutboxEvent, endpointID string) (int, error) {
	n := 0
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.nowText()
		var endpoints []WebhookEndpoint
		if endpointID != "" {
			var events string
			err := tx.QueryRowContext(ctx, "SELECT events FROM webhook_endpoints WHERE id = ?", endpointID).Scan(&events)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			if err != nil {
				return err
			}
			endpoints = []WebhookEndpoint{{ID: endpointID}} // a test event goes to its endpoint whatever it wants
		} else {
			all, err := activeEndpoints(ctx, tx)
			if err != nil {
				return err
			}
			for _, e := range all {
				if e.Wants(ev.Type) {
					endpoints = append(endpoints, e)
				}
			}
		}
		for _, e := range endpoints {
			if err := insertDelivery(ctx, tx, e.ID, &ev, now); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	return n, err
}

const deliverySelect = `SELECT id, endpoint_id, event_id, event_type, subject, payload, status, attempts, COALESCE(next_attempt_at, ''),
	last_status_code, last_error, created_at, updated_at FROM webhook_deliveries`

func scanWebhookDelivery(row interface{ Scan(...any) error }) (WebhookDelivery, error) {
	var d WebhookDelivery
	var payload, next, created, updated string
	err := row.Scan(&d.ID, &d.EndpointID, &d.EventID, &d.EventType, &d.Subject, &payload, &d.Status, &d.Attempts, &next,
		&d.LastStatusCode, &d.LastError, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	d.Payload = []byte(payload)
	d.NextAttemptAt, _ = time.Parse(time.RFC3339, next)
	d.CreatedAt, _ = time.Parse(time.RFC3339, created)
	d.UpdatedAt, _ = time.Parse(time.RFC3339, updated)
	return d, err
}

// DueWebhookDeliveries returns up to limit pending deliveries to active endpoints whose next attempt is due.
func (s *Store) DueWebhookDeliveries(ctx context.Context, limit int) ([]WebhookDelivery, error) {
	rows, err := s.db.QueryContext(ctx, deliverySelect+` WHERE status = 'pending' AND next_attempt_at <= ?
		AND endpoint_id IN (SELECT id FROM webhook_endpoints WHERE active = 1) ORDER BY next_attempt_at, created_at LIMIT ?`,
		s.nowText(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WebhookDelivery
	for rows.Next() {
		d, err := scanWebhookDelivery(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// WebhookDeliveries returns the latest deliveries of an endpoint, the latest first.
func (s *Store) WebhookDeliveries(ctx context.Context, endpointID string, limit int) ([]WebhookDelivery, error) {
	rows, err := s.db.QueryContext(ctx, deliverySelect+" WHERE endpoint_id = ? ORDER BY created_at DESC, rowid DESC LIMIT ?", endpointID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WebhookDelivery
	for rows.Next() {
		d, err := scanWebhookDelivery(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// WebhookAttempt is the result of one delivery attempt.
type WebhookAttempt struct {
	StatusCode int       // 0 without an answer
	Error      string    // short, without the receiver's answer
	Status     string    // the new state: pending (retry), succeeded or failed
	Next       time.Time // the next attempt, for pending
}

// FinishWebhookAttempt records an attempt.
func (s *Store) FinishWebhookAttempt(ctx context.Context, id string, a WebhookAttempt) error {
	next := any(nil)
	if a.Status == WebhookPending {
		next = a.Next.UTC().Format(time.RFC3339)
	}
	if len(a.Error) > 300 {
		a.Error = a.Error[:300]
	}
	_, err := s.db.ExecContext(ctx, `UPDATE webhook_deliveries SET status = ?, attempts = attempts + 1, next_attempt_at = ?, last_status_code = ?,
		last_error = ?, updated_at = ? WHERE id = ?`, a.Status, next, a.StatusCode, a.Error, s.nowText(), id)
	return err
}

// PruneWebhookDeliveries removes finished deliveries older than age.
func (s *Store) PruneWebhookDeliveries(ctx context.Context, age time.Duration) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM webhook_deliveries WHERE status != 'pending' AND created_at < ?",
		s.Now().UTC().Add(-age).Format(time.RFC3339))
	return err
}
