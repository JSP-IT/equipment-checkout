package store

import (
	"context"
	"database/sql"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
)

// Delivery states.
const (
	DeliveryPending = "pending"
	DeliverySent    = "sent"
	DeliveryFailed  = "failed"
)

// Delivery retry rules.
const (
	MaxDeliveryAttempts = 5
	// RetryAfter is how long a failed delivery waits before the next attempt, and how long a pending one may
	// stay pending (the process stopped while sending) before it is retried.
	RetryAfter = time.Hour
)

// Delivery is one reminder to one recipient.
type Delivery struct {
	ID        int64
	LoanID    string
	DueDate   domain.Date
	Step      int
	Recipient string
	Status    string
	Attempts  int
	LastError string
	UpdatedAt time.Time
}

// ClaimDelivery reserves the delivery of a reminder step to a recipient. It returns the delivery ID and true
// when the caller should send it now: the reminder has not been sent before, or an earlier attempt failed (or
// was interrupted) at least RetryAfter ago and attempts remain. Claims are atomic, so two schedulers never send
// the same reminder.
func (s *Store) ClaimDelivery(ctx context.Context, loanID string, due domain.Date, step int, recipient string) (int64, bool, error) {
	var id int64
	claimed := false
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		now := s.Now().UTC()
		res, err := tx.ExecContext(ctx, `INSERT INTO reminder_deliveries (loan_id, due_date, step, recipient, status, attempts,
			created_at, updated_at) VALUES (?, ?, ?, ?, 'pending', 1, ?, ?) ON CONFLICT DO NOTHING`,
			loanID, due.String(), step, recipient, now.Format(time.RFC3339), now.Format(time.RFC3339))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 1 {
			id, err = res.LastInsertId()
			claimed = true
			return err
		}
		var status string
		var attempts int
		var updated sql.NullString
		err = tx.QueryRowContext(ctx, `SELECT id, status, attempts, updated_at FROM reminder_deliveries
			WHERE loan_id = ? AND due_date = ? AND step = ? AND recipient = ?`, loanID, due.String(), step, recipient).
			Scan(&id, &status, &attempts, &updated)
		if err != nil {
			return err
		}
		if status == DeliverySent || attempts >= MaxDeliveryAttempts || now.Sub(parseTime(updated)) < RetryAfter {
			return nil
		}
		_, err = tx.ExecContext(ctx, "UPDATE reminder_deliveries SET status = 'pending', attempts = attempts + 1, updated_at = ? WHERE id = ?",
			now.Format(time.RFC3339), id)
		claimed = err == nil
		return err
	})
	return id, claimed, err
}

// FinishDelivery records the result of a delivery attempt.
func (s *Store) FinishDelivery(ctx context.Context, id int64, sendErr error) error {
	status, msg := DeliverySent, ""
	if sendErr != nil {
		status, msg = DeliveryFailed, sendErr.Error()
		if len(msg) > 500 {
			msg = msg[:500]
		}
	}
	_, err := s.db.ExecContext(ctx, "UPDATE reminder_deliveries SET status = ?, last_error = ?, updated_at = ? WHERE id = ?",
		status, msg, s.nowText(), id)
	return err
}

// Deliveries returns the reminder log of a loan, the latest first.
func (s *Store) Deliveries(ctx context.Context, loanID string) ([]Delivery, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, loan_id, due_date, step, recipient, status, attempts, last_error, updated_at
		FROM reminder_deliveries WHERE loan_id = ? ORDER BY updated_at DESC, id DESC LIMIT 100`, loanID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Delivery
	for rows.Next() {
		var d Delivery
		var due string
		var updated sql.NullString
		if err := rows.Scan(&d.ID, &d.LoanID, &due, &d.Step, &d.Recipient, &d.Status, &d.Attempts, &d.LastError, &updated); err != nil {
			return nil, err
		}
		d.DueDate, _ = domain.ParseDate(due)
		d.UpdatedAt = parseTime(updated)
		out = append(out, d)
	}
	return out, rows.Err()
}

// ReminderTarget is an open loan that may need a reminder, with the people who may get it.
type ReminderTarget struct {
	Loan       Loan
	StaffEmail string // the active user who checked it out, or ""
	StaffLang  string
}

// ReminderTargets returns every open loan, with the address of the active user who checked it out. Demo loans
// are left out: example data never sends email to anyone.
func (s *Store) ReminderTargets(ctx context.Context) ([]ReminderTarget, error) {
	loans, err := s.loansWhere(ctx, " WHERE l.returned_at IS NULL AND l.demo = 0 ORDER BY l.due_date, l.id")
	if err != nil {
		return nil, err
	}
	staff := map[int64][2]string{}
	rows, err := s.db.QueryContext(ctx, "SELECT id, email, language FROM users WHERE active = 1")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var email, lang string
		if err := rows.Scan(&id, &email, &lang); err != nil {
			return nil, err
		}
		staff[id] = [2]string{email, lang}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]ReminderTarget, 0, len(loans))
	for _, l := range loans {
		t := ReminderTarget{Loan: l}
		if u, ok := staff[l.CheckedOutByID]; ok {
			t.StaffEmail, t.StaffLang = u[0], u[1]
		}
		out = append(out, t)
	}
	return out, nil
}

// AdminAddresses returns the email addresses and languages of the active administrators.
func (s *Store) AdminAddresses(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT email, language FROM users WHERE active = 1 AND role = 'admin'")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var email, lang string
		if err := rows.Scan(&email, &lang); err != nil {
			return nil, err
		}
		out[email] = lang
	}
	return out, rows.Err()
}
