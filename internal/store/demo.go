package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
)

// Demo data is example content for trying the register: the DEMO_DATA setting adds it to an empty database, and
// JSP-IT Business Suite adds and removes it (POST and DELETE /api/suite/demo). Every row it adds has demo = 1, so
// that removing it never touches real data. A loan of an example item or to an example borrower is example data
// too, whoever made it.

// DemoData is a set of example people, categories, equipment, borrowers and loans.
type DemoData struct {
	// Users are made-up staff. They are stored inactive, without a password and without a single sign-on
	// subject, so they cannot sign in.
	Users []User
	// Categories are those the equipment uses. An existing category with the same name, or with one of its
	// other names, is used as it is; otherwise the category is created and marked.
	Categories []DemoCategory
	Equipment  []DemoEquipment
	Borrowers  []BorrowerInput
	Loans      []DemoLoan
	Problems   []DemoProblem
	Counts     []DemoCount
}

// DemoCategory is a category of the demo data. OtherNames are its names in the other languages: the default
// categories are created on first start in the register's language, and the demo data in another language uses
// them too, so that it is the same data, with the same number of records, in every language.
type DemoCategory struct {
	Category
	OtherNames []string
}

// DemoCount is an example inventory count. Its missing items are marked missing with a report linked to it.
type DemoCount struct {
	By        int // index in DemoData.Users, or DemoCaller
	CountedAt time.Time
	Location  string
	SourceApp string
	// Indexes in DemoData.Equipment.
	Found, Missing, OnLoan []int
	Unknown                []string
}

// DemoProblem is an example problem report. It is stored as it is: it does not change the item's status (the
// example item has the status it should have).
type DemoProblem struct {
	Equipment   int // index in DemoData.Equipment
	By          int // index in DemoData.Users, or DemoCaller
	Kind        domain.ProblemKind
	Note        string
	Maintenance bool
	SourceApp   string
	SourceTitle string
	LinkKey     string // the integration contract's key of the record it came from, or "" (see SetDemoLinks)
	ReportedAt  time.Time
	ResolvedAt  time.Time // zero: still open
}

// DemoEquipment is an example item.
type DemoEquipment struct {
	Input     EquipmentInput // CategoryID is ignored: Category says it
	Category  int            // index in DemoData.Categories, or -1
	CreatedAt time.Time
}

// DemoLoan is an example loan, open or returned.
type DemoLoan struct {
	Equipment       int // index in DemoData.Equipment
	Borrower        int // index in DemoData.Borrowers
	By              int // index in DemoData.Users, or DemoCaller
	CheckedOutAt    time.Time
	DueDate         domain.Date
	ReturnedAt      time.Time // zero: still out
	ReturnCondition domain.Condition
	Note            string
}

// DemoCaller is the person who adds the demo data, in DemoLoan.By.
const DemoCaller = -1

// ErrDemoUser is returned when single sign-on would link a person to a made-up demo user.
var ErrDemoUser = errors.New("the email address belongs to a demo user")

// ErrNotEmpty is returned when demo data is added at start to a register that has equipment already.
var ErrNotEmpty = errors.New("the register has equipment already")

// DemoCount returns the number of demo records stored.
func (s *Store) DemoCount(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM users WHERE demo = 1) + (SELECT COUNT(*) FROM categories WHERE demo = 1)
		+ (SELECT COUNT(*) FROM equipment WHERE demo = 1) + (SELECT COUNT(*) FROM borrowers WHERE demo = 1)
		+ (SELECT COUNT(*) FROM loans WHERE demo = 1) + (SELECT COUNT(*) FROM equipment_problems WHERE demo = 1)
		+ (SELECT COUNT(*) FROM inventory_counts WHERE demo = 1)`).Scan(&n)
	return n, err
}

// SetDemoLinks sets the links of the example problem reports to the example records they came from, by the integration
// contract's keys. Keys of no example report are ignored. The links go with the demo data when it is removed or
// replaced.
func (s *Store) SetDemoLinks(ctx context.Context, links map[string]string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		for key, link := range links {
			if key == "" {
				continue // the mark of every other report
			}
			if _, err := tx.ExecContext(ctx, "UPDATE equipment_problems SET source_url = ? WHERE demo = 1 AND demo_key = ?", link, key); err != nil {
				return err
			}
		}
		return nil
	})
}

// RemoveDemo removes every demo record and nothing else. Real equipment in a demo category loses its category,
// and real records made or changed by a demo user lose that reference.
func (s *Store) RemoveDemo(ctx context.Context) error {
	return s.inTx(ctx, func(tx *sql.Tx) error { return removeDemo(ctx, tx) })
}

func removeDemo(ctx context.Context, tx *sql.Tx) error {
	for _, q := range []string{
		// Loans of demo items or to demo borrowers are demo loans (see checkout), so nothing real is left
		// pointing at the demo items and borrowers removed below. Their reminder log goes with them.
		"DELETE FROM loans WHERE demo = 1 OR equipment_id IN (SELECT id FROM equipment WHERE demo = 1) OR borrower_id IN (SELECT id FROM borrowers WHERE demo = 1)",
		"DELETE FROM audit_events WHERE demo = 1",
		// Problem reports of demo items are demo reports (see ReportProblem); they would go with the items anyway.
		"DELETE FROM equipment_problems WHERE demo = 1 OR equipment_id IN (SELECT id FROM equipment WHERE demo = 1)",
		// The lines of an example count go with it.
		"DELETE FROM inventory_counts WHERE demo = 1",
		"DELETE FROM equipment WHERE demo = 1",
		"DELETE FROM borrowers WHERE demo = 1",
		"DELETE FROM categories WHERE demo = 1",
		"DELETE FROM users WHERE demo = 1",
	} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

// ReplaceDemo removes the demo data there is and adds data, in one transaction. caller is the user who adds it.
// It returns the number of demo records stored.
func (s *Store) ReplaceDemo(ctx context.Context, data DemoData, caller Actor) (int, error) {
	var n int
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if err := removeDemo(ctx, tx); err != nil {
			return err
		}
		now := s.nowText()
		users := make([]Actor, len(data.Users))
		for i, u := range data.Users {
			res, err := tx.ExecContext(ctx, `INSERT INTO users (email, name, password_hash, role, language, active, created_at, demo)
				VALUES (?, ?, '', ?, ?, 0, ?, 1)`, strings.TrimSpace(u.Email), strings.TrimSpace(u.Name), u.Role, u.Language, now)
			if err != nil {
				if strings.Contains(err.Error(), "UNIQUE") {
					return ErrEmailTaken
				}
				return err
			}
			id, err := res.LastInsertId()
			if err != nil {
				return err
			}
			users[i] = Actor{UserID: id, Name: strings.TrimSpace(u.Name)}
			n++
		}
		person := func(i int) Actor {
			if i >= 0 && i < len(users) {
				return users[i]
			}
			return caller
		}
		categories := make([]string, len(data.Categories))
		for i, c := range data.Categories {
			found, err := existingCategory(ctx, tx, append([]string{c.Name}, c.OtherNames...))
			if err != nil {
				return err
			}
			if found != "" {
				categories[i] = found
				continue
			}
			categories[i] = NewID()
			days := any(nil)
			if c.LoanDays > 0 {
				days = c.LoanDays
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO categories (id, name, description, loan_days, demo) VALUES (?, ?, ?, ?, 1)",
				categories[i], strings.TrimSpace(c.Name), strings.TrimSpace(c.Description), days); err != nil {
				return err
			}
			n++
		}
		items := make([]string, len(data.Equipment))
		for i, e := range data.Equipment {
			in := normalizeEquipment(e.Input)
			in.CategoryID = ""
			if e.Category >= 0 && e.Category < len(categories) {
				in.CategoryID = categories[e.Category]
			}
			items[i] = NewID()
			at := e.CreatedAt.UTC().Format(time.RFC3339)
			if err := insertEquipment(ctx, tx, items[i], in, at, caller, true); err != nil {
				if strings.Contains(err.Error(), "UNIQUE") {
					return ErrAssetTagTaken
				}
				return err
			}
			n++
		}
		borrowers := make([]string, len(data.Borrowers))
		for i, b := range data.Borrowers {
			borrowers[i] = NewID()
			if err := insertBorrower(ctx, tx, borrowers[i], normalizeBorrower(b), now, caller, true); err != nil {
				if strings.Contains(err.Error(), "UNIQUE") {
					return ErrReferenceTaken
				}
				return err
			}
			n++
		}
		for _, l := range data.Loans {
			id := NewID()
			by := person(l.By)
			out := l.CheckedOutAt.UTC().Format(time.RFC3339)
			if err := checkout(ctx, tx, id, CheckoutInput{EquipmentID: items[l.Equipment], BorrowerID: borrowers[l.Borrower],
				DueDate: l.DueDate, Note: l.Note}, out, by, true); err != nil {
				return err
			}
			if !l.ReturnedAt.IsZero() {
				if err := returnLoan(ctx, tx, id, l.ReturnCondition, "", l.ReturnedAt.UTC().Format(time.RFC3339), by); err != nil {
					return err
				}
			}
			n++
		}
		for _, p := range data.Problems {
			by := person(p.By)
			var resolved, resolvedBy any
			resolvedActor := ""
			if !p.ResolvedAt.IsZero() {
				resolved, resolvedBy, resolvedActor = p.ResolvedAt.UTC().Format(time.RFC3339), caller.userID(), caller.Name
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO equipment_problems (id, equipment_id, kind, note, maintenance, source_app,
				source_title, reported_at, reported_by, reported_actor, resolved_at, resolved_by, resolved_actor, demo_key, demo)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1)`, NewID(), items[p.Equipment], p.Kind, p.Note, p.Maintenance, p.SourceApp,
				p.SourceTitle, p.ReportedAt.UTC().Format(time.RFC3339), by.userID(), by.Name, resolved, resolvedBy, resolvedActor,
				p.LinkKey); err != nil {
				return err
			}
			n++
		}
		for _, c := range data.Counts {
			if err := insertDemoCount(ctx, tx, c, items, person(c.By)); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

// insertDemoCount stores an example count as it is, with a missing report of each missing item.
func insertDemoCount(ctx context.Context, tx *sql.Tx, c DemoCount, items []string, by Actor) error {
	id := NewID()
	at := c.CountedAt.UTC().Format(time.RFC3339)
	unknown := "[]"
	if len(c.Unknown) > 0 {
		b, err := json.Marshal(c.Unknown)
		if err != nil {
			return err
		}
		unknown = string(b)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO inventory_counts (id, counted_at, counter, location, source_app, unknown_codes, created_at,
		created_by, created_actor, demo) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 1)`, id, at, by.Name, c.Location, c.SourceApp, unknown, at,
		by.userID(), by.Name); err != nil {
		return err
	}
	for _, list := range []struct {
		items  []int
		result InventoryResult
	}{{c.Found, InventoryFound}, {c.Missing, InventoryMissing}, {c.OnLoan, InventoryOnLoan}} {
		for _, i := range list.items {
			var tag, name string
			if err := tx.QueryRowContext(ctx, "SELECT asset_tag, name FROM equipment WHERE id = ?", items[i]).Scan(&tag, &name); err != nil {
				return err
			}
			marked := list.result == InventoryMissing
			if _, err := tx.ExecContext(ctx, `INSERT INTO inventory_count_items (count_id, equipment_id, asset_tag, name, result, marked)
				VALUES (?, ?, ?, ?, ?, ?)`, id, items[i], tag, name, list.result, marked); err != nil {
				return err
			}
			if marked {
				if _, err := tx.ExecContext(ctx, `INSERT INTO equipment_problems (id, equipment_id, kind, note, reported_at, reported_by,
					reported_actor, count_id, demo) VALUES (?, ?, 'missing', '', ?, ?, ?, ?, 1)`, NewID(), items[i], at, by.userID(), by.Name,
					id); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// EquipmentCount returns the number of items that are not demo data.
func (s *Store) EquipmentCount(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM equipment WHERE demo = 0").Scan(&n)
	return n, err
}

// existingCategory returns the ID of the first category that has one of names, or "" if there is none.
func existingCategory(ctx context.Context, tx *sql.Tx, names []string) (string, error) {
	for _, name := range names {
		var id string
		err := tx.QueryRowContext(ctx, "SELECT id FROM categories WHERE name = ?", strings.TrimSpace(name)).Scan(&id)
		if err == nil {
			return id, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
	}
	return "", nil
}
