package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
)

// Loan is one checkout of an item to a borrower, open until the item is returned.
type Loan struct {
	ID                string
	EquipmentID       string
	AssetTag          string
	EquipmentName     string
	BorrowerID        string
	BorrowerName      string
	BorrowerReference string
	BorrowerEmail     string
	CheckedOutAt      time.Time
	DueDate           domain.Date
	ReturnedAt        time.Time // zero while open
	CheckoutNote      string
	ReturnNote        string
	ReturnCondition   domain.Condition // "" while open or when not recorded
	CheckedOutByID    int64
	CheckedOutBy      string // who checked it out, as text
	ReturnedBy        string
	ExternalRef       string
	Demo              bool
}

// Returned reports whether the item has been returned.
func (l Loan) Returned() bool { return !l.ReturnedAt.IsZero() }

// State returns the loan's state on today.
func (l Loan) State(today domain.Date) domain.LoanState {
	return domain.StateOf(l.DueDate, l.Returned(), today)
}

// DaysOverdue returns how many days the loan is overdue on today.
func (l Loan) DaysOverdue(today domain.Date) int {
	if l.Returned() {
		return 0
	}
	return domain.DaysOverdue(l.DueDate, today)
}

// CheckoutInput is a checkout.
type CheckoutInput struct {
	EquipmentID string
	BorrowerID  string
	DueDate     domain.Date
	Note        string
	ExternalRef string
}

// Errors of the lending workflow.
var (
	ErrNotAvailable     = errors.New("the item is on loan")
	ErrNotLendable      = errors.New("the item is in maintenance or retired")
	ErrBorrowerInactive = errors.New("the borrower is not active")
	ErrAlreadyReturned  = errors.New("the item has been returned already")
)

const loanSelect = `SELECT l.id, l.equipment_id, e.asset_tag, e.name, l.borrower_id, b.name, b.reference, b.email, l.checked_out_at,
	l.due_date, COALESCE(l.returned_at, ''), l.checkout_note, l.return_note, COALESCE(l.return_condition, ''), COALESCE(l.checked_out_by, 0),
	l.checkout_actor, l.return_actor, l.external_ref, l.demo
	FROM loans l JOIN equipment e ON e.id = l.equipment_id JOIN borrowers b ON b.id = l.borrower_id`

func scanLoan(row interface{ Scan(...any) error }) (Loan, error) {
	var l Loan
	var out, due, returned string
	err := row.Scan(&l.ID, &l.EquipmentID, &l.AssetTag, &l.EquipmentName, &l.BorrowerID, &l.BorrowerName, &l.BorrowerReference,
		&l.BorrowerEmail, &out, &due, &returned, &l.CheckoutNote, &l.ReturnNote, &l.ReturnCondition, &l.CheckedOutByID,
		&l.CheckedOutBy, &l.ReturnedBy, &l.ExternalRef, &l.Demo)
	if errors.Is(err, sql.ErrNoRows) {
		return l, ErrNotFound
	}
	if err != nil {
		return l, err
	}
	l.CheckedOutAt, _ = time.Parse(time.RFC3339, out)
	l.DueDate, _ = domain.ParseDate(due)
	if returned != "" {
		l.ReturnedAt, _ = time.Parse(time.RFC3339, returned)
	}
	return l, nil
}

// LoanByID returns a loan.
func (s *Store) LoanByID(ctx context.Context, id string) (Loan, error) {
	return scanLoan(s.db.QueryRowContext(ctx, loanSelect+" WHERE l.id = ?", id))
}

// LoanFilter selects loans.
type LoanFilter struct {
	State       domain.LoanState // "" for all
	OpenOnly    bool
	Today       domain.Date // needed for the states
	EquipmentID string
	BorrowerID  string
	Q           string // matched in the asset tag, the item's name and the borrower's name and reference
	DueFrom     domain.Date
	DueTo       domain.Date
	ExternalRef string
	// After and Limit page through loans in ID order (the API). Without Limit, open loans come first by due
	// date, then returned ones, the latest first; MaxRows limits that list.
	After   string
	Limit   int
	MaxRows int
}

// ListLoans lists loans.
func (s *Store) ListLoans(ctx context.Context, f LoanFilter) ([]Loan, error) {
	q := loanSelect + " WHERE 1 = 1"
	var args []any
	today := f.Today.String()
	switch f.State {
	case domain.LoanReturned:
		q += " AND l.returned_at IS NOT NULL"
	case domain.LoanOverdue:
		q += " AND l.returned_at IS NULL AND l.due_date < ?"
		args = append(args, today)
	case domain.LoanDueToday:
		q += " AND l.returned_at IS NULL AND l.due_date = ?"
		args = append(args, today)
	case domain.LoanDueSoon:
		q += " AND l.returned_at IS NULL AND l.due_date > ? AND l.due_date <= ?"
		args = append(args, today, f.Today.AddDays(domain.DueSoonDays).String())
	case domain.LoanOpen:
		// "open" as a filter means everything that is out.
		q += " AND l.returned_at IS NULL"
	}
	if f.OpenOnly {
		q += " AND l.returned_at IS NULL"
	}
	if f.EquipmentID != "" {
		q += " AND l.equipment_id = ?"
		args = append(args, f.EquipmentID)
	}
	if f.BorrowerID != "" {
		q += " AND l.borrower_id = ?"
		args = append(args, f.BorrowerID)
	}
	if f.ExternalRef != "" {
		q += " AND l.external_ref = ?"
		args = append(args, f.ExternalRef)
	}
	if f.Q != "" {
		q += ` AND (e.asset_tag LIKE ? ESCAPE '\' OR e.name LIKE ? ESCAPE '\' OR b.name LIKE ? ESCAPE '\' OR b.reference LIKE ? ESCAPE '\')`
		p := like(f.Q)
		args = append(args, p, p, p, p)
	}
	if !f.DueFrom.IsZero() {
		q += " AND l.due_date >= ?"
		args = append(args, f.DueFrom.String())
	}
	if !f.DueTo.IsZero() {
		q += " AND l.due_date <= ?"
		args = append(args, f.DueTo.String())
	}
	if f.Limit > 0 {
		if f.After != "" {
			q += " AND l.id > ?"
			args = append(args, f.After)
		}
		q += " ORDER BY l.id LIMIT ?"
		args = append(args, f.Limit)
	} else {
		q += " ORDER BY l.returned_at IS NOT NULL, CASE WHEN l.returned_at IS NULL THEN l.due_date END, l.returned_at DESC, l.id"
		if f.MaxRows > 0 {
			q += " LIMIT ?"
			args = append(args, f.MaxRows)
		}
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Loan
	for rows.Next() {
		l, err := scanLoan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// LoanCounts counts the open loans by state on today.
func (s *Store) LoanCounts(ctx context.Context, today domain.Date) (map[domain.LoanState]int, error) {
	var overdue, dueToday, dueSoon, open int
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(due_date < ?1), 0), COALESCE(SUM(due_date = ?1), 0),
		COALESCE(SUM(due_date > ?1 AND due_date <= ?2), 0), COUNT(*) FROM loans WHERE returned_at IS NULL`,
		today.String(), today.AddDays(domain.DueSoonDays).String()).Scan(&overdue, &dueToday, &dueSoon, &open)
	return map[domain.LoanState]int{domain.LoanOverdue: overdue, domain.LoanDueToday: dueToday, domain.LoanDueSoon: dueSoon,
		domain.LoanOpen: open}, err
}

// Checkout lends an item, in one transaction: the item must exist and be in use, it must not be on loan and the
// borrower must be active. The unique index on open loans refuses a second open loan of the same item even when
// another process checks it out at the same moment; that also ends in ErrNotAvailable. The loan.checked-out event
// is recorded in the same transaction.
func (s *Store) Checkout(ctx context.Context, in CheckoutInput, a Actor) (Loan, error) {
	id := NewID()
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if err := checkout(ctx, tx, id, in, s.nowText(), a, false); err != nil {
			return err
		}
		return s.recordLoan(ctx, tx, ChangeLoanCheckedOut, id, domain.Date{})
	})
	if err != nil {
		return Loan{}, err
	}
	return s.LoanByID(ctx, id)
}

func checkout(ctx context.Context, tx *sql.Tx, id string, in CheckoutInput, now string, a Actor, demo bool) error {
	var status domain.Status
	var itemDemo bool
	err := tx.QueryRowContext(ctx, "SELECT status, demo FROM equipment WHERE id = ?", in.EquipmentID).Scan(&status, &itemDemo)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if !domain.CanLend(status) {
		return ErrNotLendable
	}
	var active, borrowerDemo bool
	err = tx.QueryRowContext(ctx, "SELECT active, demo FROM borrowers WHERE id = ?", in.BorrowerID).Scan(&active, &borrowerDemo)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if !active {
		return ErrBorrowerInactive
	}
	var open int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM loans WHERE equipment_id = ? AND returned_at IS NULL", in.EquipmentID).Scan(&open); err != nil {
		return err
	}
	if open > 0 {
		return ErrNotAvailable
	}
	// A loan of a demo item or to a demo borrower is demo data too, so that removing the demo data removes it.
	demo = demo || itemDemo || borrowerDemo
	_, err = tx.ExecContext(ctx, `INSERT INTO loans (id, equipment_id, borrower_id, checked_out_at, due_date, checkout_note,
		checked_out_by, checkout_actor, external_ref, demo) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, in.EquipmentID, in.BorrowerID, now, in.DueDate.String(), strings.TrimSpace(in.Note), a.userID(), a.Name,
		strings.TrimSpace(in.ExternalRef), demo)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return ErrNotAvailable
		}
		return err
	}
	if err := audit(ctx, tx, now, a, AuditLoanCheckedOut, id, "equipment "+in.EquipmentID+", due "+in.DueDate.String(), demo); err != nil {
		return err
	}
	// An item that is checked out is at hand: it is no longer missing.
	return resolveMissing(ctx, tx, in.EquipmentID, now, a, FoundAtCheckout)
}

// Return records the return of a loan and its loan.returned event. A condition, when given, becomes the item's
// condition. Open missing reports of the item are resolved.
func (s *Store) Return(ctx context.Context, loanID string, condition domain.Condition, note string, a Actor) (Loan, error) {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if err := returnLoan(ctx, tx, loanID, condition, note, s.nowText(), a); err != nil {
			return err
		}
		return s.recordLoan(ctx, tx, ChangeLoanReturned, loanID, domain.Date{})
	})
	if err != nil {
		return Loan{}, err
	}
	return s.LoanByID(ctx, loanID)
}

func returnLoan(ctx context.Context, tx *sql.Tx, loanID string, condition domain.Condition, note, now string, a Actor) error {
	var equipmentID string
	var returned sql.NullString
	var demo bool
	err := tx.QueryRowContext(ctx, "SELECT equipment_id, returned_at, demo FROM loans WHERE id = ?", loanID).Scan(&equipmentID, &returned, &demo)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if returned.Valid {
		return ErrAlreadyReturned
	}
	if _, err := tx.ExecContext(ctx, `UPDATE loans SET returned_at = ?, return_note = ?, return_condition = ?, returned_by = ?, return_actor = ?
		WHERE id = ?`, now, strings.TrimSpace(note), nullText(string(condition)), a.userID(), a.Name, loanID); err != nil {
		return err
	}
	details := ""
	if condition != "" {
		var old domain.Condition
		if err := tx.QueryRowContext(ctx, "SELECT condition FROM equipment WHERE id = ?", equipmentID).Scan(&old); err != nil {
			return err
		}
		details = "condition " + string(condition)
		if old != condition {
			if _, err := tx.ExecContext(ctx, "UPDATE equipment SET condition = ?, version = version + 1, updated_at = ?, updated_by = ? WHERE id = ?",
				condition, now, a.userID(), equipmentID); err != nil {
				return err
			}
			if err := audit(ctx, tx, now, a, AuditEquipmentUpdated, equipmentID, "condition; condition "+string(old)+" → "+string(condition)+" at return", demo); err != nil {
				return err
			}
		}
	}
	if err := audit(ctx, tx, now, a, AuditLoanReturned, loanID, details, demo); err != nil {
		return err
	}
	// A returned item is back: it is no longer missing.
	return resolveMissing(ctx, tx, equipmentID, now, a, FoundAtReturn)
}

// Extend changes the due date of an open loan and records its loan.extended event. The reminders start over for
// the new date.
func (s *Store) Extend(ctx context.Context, loanID string, due domain.Date, a Actor) (Loan, error) {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var old string
		var returned sql.NullString
		var demo bool
		err := tx.QueryRowContext(ctx, "SELECT due_date, returned_at, demo FROM loans WHERE id = ?", loanID).Scan(&old, &returned, &demo)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if returned.Valid {
			return ErrAlreadyReturned
		}
		if old == due.String() {
			return nil
		}
		if _, err := tx.ExecContext(ctx, "UPDATE loans SET due_date = ? WHERE id = ?", due.String(), loanID); err != nil {
			return err
		}
		if err := audit(ctx, tx, s.nowText(), a, AuditLoanExtended, loanID, "due "+old+" → "+due.String(), demo); err != nil {
			return err
		}
		return s.recordLoan(ctx, tx, ChangeLoanExtended, loanID, domain.Date{})
	})
	if err != nil {
		return Loan{}, err
	}
	return s.LoanByID(ctx, loanID)
}

// OverdueToNotify returns the open loans that are overdue on today and whose overdue event has not been sent for
// their current due date. Demo loans never send anything.
func (s *Store) OverdueToNotify(ctx context.Context, today domain.Date) ([]Loan, error) {
	rows, err := s.db.QueryContext(ctx, loanSelect+` WHERE l.returned_at IS NULL AND l.due_date < ? AND l.demo = 0
		AND (l.overdue_notified IS NULL OR l.overdue_notified != l.due_date) ORDER BY l.due_date, l.id`, today.String())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Loan
	for rows.Next() {
		l, err := scanLoan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// NotifyOverdue records a loan.overdue event for each open loan that has become overdue on today, once per due
// date: extending the loan and letting it become overdue again makes a new event. Each loan is marked and its
// event recorded in one transaction. It returns the number of loans.
func (s *Store) NotifyOverdue(ctx context.Context, today domain.Date) (int, error) {
	loans, err := s.OverdueToNotify(ctx, today)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, l := range loans {
		marked := false
		err := s.inTx(ctx, func(tx *sql.Tx) error {
			// The loan may have been returned or extended since it was listed.
			res, err := tx.ExecContext(ctx, `UPDATE loans SET overdue_notified = due_date WHERE id = ? AND returned_at IS NULL AND due_date = ?
				AND (overdue_notified IS NULL OR overdue_notified != due_date)`, l.ID, l.DueDate.String())
			if err != nil {
				return err
			}
			if changed, _ := res.RowsAffected(); changed == 0 {
				return nil
			}
			marked = true
			return s.recordLoan(ctx, tx, ChangeLoanOverdue, l.ID, today)
		})
		if err != nil {
			return n, err
		}
		if marked {
			n++
		}
	}
	return n, nil
}

// LoansRecorded lists the checkouts and returns recorded from start (inclusive) to end (exclusive), for the
// suite's feed: each loan once per event in the range.
func (s *Store) LoansRecorded(ctx context.Context, start, end time.Time) (checkouts, returns []Loan, err error) {
	from, to := start.UTC().Format(time.RFC3339), end.UTC().Format(time.RFC3339)
	checkouts, err = s.loansWhere(ctx, " WHERE l.checked_out_at >= ? AND l.checked_out_at < ? ORDER BY l.checked_out_at, l.id", from, to)
	if err != nil {
		return nil, nil, err
	}
	returns, err = s.loansWhere(ctx, " WHERE l.returned_at >= ? AND l.returned_at < ? ORDER BY l.returned_at, l.id", from, to)
	return checkouts, returns, err
}

func (s *Store) loansWhere(ctx context.Context, where string, args ...any) ([]Loan, error) {
	rows, err := s.db.QueryContext(ctx, loanSelect+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Loan
	for rows.Next() {
		l, err := scanLoan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
