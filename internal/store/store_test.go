package store

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
)

var testNow = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

func open(t *testing.T, path string) *Store {
	t.Helper()
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	st.Now = func() time.Time { return testNow }
	return st
}

var admin = Actor{UserID: 0, Name: "Test"}

func item(t *testing.T, st *Store, tag string) Equipment {
	t.Helper()
	e, err := st.CreateEquipment(context.Background(), EquipmentInput{AssetTag: tag, Name: "Item " + tag}, admin)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func borrower(t *testing.T, st *Store, name string) Borrower {
	t.Helper()
	b, err := st.CreateBorrower(context.Background(), BorrowerInput{Name: name, Active: true}, admin)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestEquipmentRegister(t *testing.T) {
	st := open(t, ":memory:")
	ctx := context.Background()
	cat, err := st.SaveCategory(ctx, Category{Name: "Cameras", LoanDays: 7}, admin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveCategory(ctx, Category{Name: "cameras"}, admin); !errors.Is(err, ErrCategoryTaken) {
		t.Errorf("duplicate category: %v", err)
	}
	e, err := st.CreateEquipment(ctx, EquipmentInput{AssetTag: "CAM-1", Name: "Camera", CategoryID: cat}, admin)
	if err != nil {
		t.Fatal(err)
	}
	if !ValidID(e.ID) || e.Condition != domain.ConditionGood || e.Status != domain.StatusActive || e.LoanDays != 7 || e.Version != 1 {
		t.Fatalf("created %+v", e)
	}
	if _, err := st.CreateEquipment(ctx, EquipmentInput{AssetTag: "cam-1", Name: "Other"}, admin); !errors.Is(err, ErrAssetTagTaken) {
		t.Errorf("duplicate tag: %v", err)
	}
	if got, err := st.EquipmentByTag(ctx, "cam-1"); err != nil || got.ID != e.ID {
		t.Errorf("by tag: %v", err)
	}
	in := EquipmentInput{AssetTag: "CAM-1", Name: "Camera 1", CategoryID: cat, Location: "Shelf 2"}
	e2, err := st.UpdateEquipment(ctx, e.ID, 1, in, admin)
	if err != nil || e2.Version != 2 || e2.Location != "Shelf 2" {
		t.Fatalf("update: %+v %v", e2, err)
	}
	// An edit based on the old version is refused.
	if _, err := st.UpdateEquipment(ctx, e.ID, 1, EquipmentInput{AssetTag: "CAM-1", Name: "Lost update"}, admin); !errors.Is(err, ErrConflict) {
		t.Errorf("stale version: %v", err)
	}
	events, err := st.AuditEvents(ctx, AuditFilter{EntityID: e.ID})
	if err != nil || len(events) != 2 || events[0].Action != AuditEquipmentUpdated || events[0].Details != "name, location" {
		t.Fatalf("audit %+v %v", events, err)
	}
	// Deleting the category keeps the item.
	if err := st.DeleteCategory(ctx, cat, admin); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.EquipmentByID(ctx, e.ID); got.CategoryID != "" {
		t.Error("category kept")
	}
}

func TestCheckoutAndReturn(t *testing.T) {
	st := open(t, ":memory:")
	ctx := context.Background()
	e := item(t, st, "LAP-1")
	b := borrower(t, st, "Anna")
	due := domain.MustDate("2026-12-23")
	l, err := st.Checkout(ctx, CheckoutInput{EquipmentID: e.ID, BorrowerID: b.ID, DueDate: due, Note: "with charger"}, Actor{Name: "Desk"})
	if err != nil {
		t.Fatal(err)
	}
	if l.Returned() || l.DueDate != due || l.BorrowerName != "Anna" || l.CheckedOutBy != "Desk" || !l.CheckedOutAt.Equal(testNow) {
		t.Fatalf("loan %+v", l)
	}
	got, _ := st.EquipmentByID(ctx, e.ID)
	if got.Availability() != domain.AvailabilityOnLoan || got.Loan == nil || got.Loan.ID != l.ID {
		t.Fatalf("item after checkout: %+v", got)
	}
	if _, err := st.Checkout(ctx, CheckoutInput{EquipmentID: e.ID, BorrowerID: b.ID, DueDate: due}, admin); !errors.Is(err, ErrNotAvailable) {
		t.Errorf("second checkout: %v", err)
	}
	if err := st.AnonymizeBorrower(ctx, b.ID, admin); !errors.Is(err, ErrOpenLoans) {
		t.Errorf("anonymising a borrower with a loan: %v", err)
	}
	ext, err := st.Extend(ctx, l.ID, due.AddDays(7), admin)
	if err != nil || ext.DueDate != due.AddDays(7) {
		t.Fatalf("extend: %v", err)
	}
	r, err := st.Return(ctx, l.ID, domain.ConditionDamaged, "screen cracked", Actor{Name: "Desk 2"})
	if err != nil || !r.Returned() || r.ReturnCondition != domain.ConditionDamaged || r.ReturnedBy != "Desk 2" {
		t.Fatalf("return: %+v %v", r, err)
	}
	if _, err := st.Return(ctx, l.ID, "", "", admin); !errors.Is(err, ErrAlreadyReturned) {
		t.Errorf("second return: %v", err)
	}
	got, _ = st.EquipmentByID(ctx, e.ID)
	if got.Availability() != domain.Available || got.Condition != domain.ConditionDamaged {
		t.Fatalf("item after return: %+v", got)
	}
	// Items that are not in use cannot be lent, and inactive borrowers cannot borrow.
	in := EquipmentInput{AssetTag: e.AssetTag, Name: e.Name, Condition: got.Condition, Status: domain.StatusMaintenance}
	if _, err := st.UpdateEquipment(ctx, e.ID, 0, in, admin); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Checkout(ctx, CheckoutInput{EquipmentID: e.ID, BorrowerID: b.ID, DueDate: due}, admin); !errors.Is(err, ErrNotLendable) {
		t.Errorf("checkout in maintenance: %v", err)
	}
	other := item(t, st, "LAP-2")
	if _, err := st.UpdateBorrower(ctx, b.ID, BorrowerInput{Name: "Anna", Active: false}, admin); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Checkout(ctx, CheckoutInput{EquipmentID: other.ID, BorrowerID: b.ID, DueDate: due}, admin); !errors.Is(err, ErrBorrowerInactive) {
		t.Errorf("inactive borrower: %v", err)
	}
	if _, err := st.Checkout(ctx, CheckoutInput{EquipmentID: NewID(), BorrowerID: b.ID, DueDate: due}, admin); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown item: %v", err)
	}
	// The history stays: items and borrowers with loans are not deleted.
	if err := st.DeleteEquipment(ctx, e.ID, admin); !errors.Is(err, ErrHasLoans) {
		t.Errorf("deleting an item with loans: %v", err)
	}
	if err := st.DeleteBorrower(ctx, b.ID, admin); !errors.Is(err, ErrHasLoans) {
		t.Errorf("deleting a borrower with loans: %v", err)
	}
	if err := st.DeleteEquipment(ctx, other.ID, admin); err != nil {
		t.Errorf("deleting an item without loans: %v", err)
	}
	// Anonymising removes the personal data and the notes, and keeps the loan.
	if err := st.AnonymizeBorrower(ctx, b.ID, admin); err != nil {
		t.Fatal(err)
	}
	anon, _ := st.BorrowerByID(ctx, b.ID)
	r, _ = st.LoanByID(ctx, l.ID)
	if !anon.Anonymized || anon.Name != AnonymizedName || anon.Active || r.ReturnNote != "" || r.CheckoutNote != "" {
		t.Errorf("anonymised: %+v, loan %+v", anon, r)
	}
}

// TestNoDoubleCheckout checks out the same item from many goroutines and from two connections to the same
// database file, as two server processes would: exactly one checkout succeeds.
func TestNoDoubleCheckout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "race.db")
	first := open(t, path)
	second := open(t, path)
	ctx := context.Background()
	e := item(t, first, "PRJ-1")
	var borrowers []Borrower
	for i := range 20 {
		borrowers = append(borrowers, borrower(t, first, "Borrower "+string(rune('A'+i))))
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	succeeded, refused := 0, 0
	for i, b := range borrowers {
		st := first
		if i%2 == 1 {
			st = second
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := st.Checkout(ctx, CheckoutInput{EquipmentID: e.ID, BorrowerID: b.ID, DueDate: domain.MustDate("2026-12-20")}, admin)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				succeeded++
			case errors.Is(err, ErrNotAvailable):
				refused++
			default:
				t.Errorf("checkout: %v", err)
			}
		}()
	}
	wg.Wait()
	if succeeded != 1 || refused != len(borrowers)-1 {
		t.Fatalf("%d succeeded, %d refused", succeeded, refused)
	}
	loans, err := first.ListLoans(ctx, LoanFilter{OpenOnly: true, EquipmentID: e.ID})
	if err != nil || len(loans) != 1 {
		t.Fatalf("open loans: %d %v", len(loans), err)
	}
}

// TestOpenLoanIndex checks the database constraint itself, without the checks in Checkout.
func TestOpenLoanIndex(t *testing.T) {
	st := open(t, ":memory:")
	ctx := context.Background()
	e := item(t, st, "X-1")
	b := borrower(t, st, "B")
	insert := func(id string) error {
		_, err := st.db.ExecContext(ctx, `INSERT INTO loans (id, equipment_id, borrower_id, checked_out_at, due_date) VALUES (?, ?, ?, ?, ?)`,
			id, e.ID, b.ID, "2026-12-09T10:00:00Z", "2026-12-20")
		return err
	}
	if err := insert(NewID()); err != nil {
		t.Fatal(err)
	}
	if err := insert(NewID()); err == nil {
		t.Fatal("a second open loan of the same item was stored")
	}
}

func TestLoanStatesAndCounts(t *testing.T) {
	st := open(t, ":memory:")
	ctx := context.Background()
	today := domain.DateOf(testNow, time.UTC)
	b := borrower(t, st, "B")
	for i, days := range []int{-3, 0, 1, 2, 3, 10} {
		e := item(t, st, "T-"+string(rune('a'+i)))
		if _, err := st.db.ExecContext(ctx, `INSERT INTO loans (id, equipment_id, borrower_id, checked_out_at, due_date) VALUES (?, ?, ?, ?, ?)`,
			NewID(), e.ID, b.ID, "2026-12-01T10:00:00Z", today.AddDays(days).String()); err != nil {
			t.Fatal(err)
		}
	}
	counts, err := st.LoanCounts(ctx, today)
	if err != nil {
		t.Fatal(err)
	}
	if counts[domain.LoanOverdue] != 1 || counts[domain.LoanDueToday] != 1 || counts[domain.LoanDueSoon] != 2 || counts[domain.LoanOpen] != 6 {
		t.Errorf("counts %v", counts)
	}
	for state, want := range map[domain.LoanState]int{domain.LoanOverdue: 1, domain.LoanDueToday: 1, domain.LoanDueSoon: 2, domain.LoanOpen: 6, domain.LoanReturned: 0} {
		loans, err := st.ListLoans(ctx, LoanFilter{State: state, Today: today})
		if err != nil || len(loans) != want {
			t.Errorf("%s: %d loans, %v", state, len(loans), err)
		}
		for _, l := range loans {
			if state != domain.LoanOpen && l.State(today) != state {
				t.Errorf("%s list has a %s loan", state, l.State(today))
			}
		}
	}
	all, _ := st.ListLoans(ctx, LoanFilter{Today: today})
	for i := 1; i < len(all); i++ {
		if all[i].DueDate.Before(all[i-1].DueDate) {
			t.Error("open loans are not sorted by due date")
		}
	}
	overdue, err := st.OverdueToNotify(ctx, today)
	if err != nil || len(overdue) != 1 {
		t.Fatalf("overdue to notify: %d %v", len(overdue), err)
	}
	if n, err := st.NotifyOverdue(ctx, today); err != nil || n != 1 {
		t.Fatalf("notified %d: %v", n, err)
	}
	if again, _ := st.OverdueToNotify(ctx, today); len(again) != 0 {
		t.Error("an overdue loan is notified twice")
	}
	// A new due date that passes again is notified again.
	if _, err := st.Extend(ctx, overdue[0].ID, today.AddDays(-1), admin); err != nil {
		t.Fatal(err)
	}
	if again, _ := st.OverdueToNotify(ctx, today); len(again) != 1 {
		t.Error("the new due date was not notified")
	}
}

func TestSettings(t *testing.T) {
	st := open(t, ":memory:")
	ctx := context.Background()
	l := st.Lending(ctx)
	if l.DefaultLoanDays != 14 || len(l.ReminderBefore) != 1 || !l.RemindBorrowers {
		t.Fatalf("defaults %+v", l)
	}
	l.OrgName, l.DefaultLoanDays, l.ReminderOverdue, l.RemindStaff = "School", 21, []int{2, 5}, false
	if err := st.SaveLending(ctx, l); err != nil {
		t.Fatal(err)
	}
	got := st.Lending(ctx)
	if got.OrgName != "School" || got.DefaultLoanDays != 21 || domain.FormatDays(got.ReminderOverdue) != "2, 5" || got.RemindStaff {
		t.Errorf("saved %+v", got)
	}
	id1, err := st.InstallationID(ctx)
	id2, _ := st.InstallationID(ctx)
	if err != nil || !ValidID(id1) || id1 != id2 {
		t.Errorf("installation id %q %q %v", id1, id2, err)
	}
}

func TestPeekSessionRecordsNoActivity(t *testing.T) {
	st := open(t, ":memory:")
	ctx := context.Background()
	user, err := st.CreateUser(ctx, User{Email: "staff@example.com", Name: "Staff", Role: RoleUser, Language: "en", Active: true})
	if err != nil {
		t.Fatal(err)
	}
	now := testNow
	st.Now = func() time.Time { return now }
	token, err := st.CreateSession(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	start := now
	// The suite bar's refreshes every few minutes do not keep the session alive.
	for range 3 {
		now = now.Add(20 * time.Minute)
		if _, err := st.PeekSession(ctx, token, time.Hour, 24*time.Hour); err != nil {
			t.Fatalf("peek: %v", err)
		}
	}
	now = now.Add(20 * time.Minute)
	if _, err := st.PeekSession(ctx, token, time.Hour, 24*time.Hour); !errors.Is(err, ErrNotFound) {
		t.Fatal("peeking kept an idle session alive")
	}
	// A page view does.
	now = start
	token, _ = st.CreateSession(ctx, user)
	for range 4 {
		now = now.Add(20 * time.Minute)
		if _, err := st.SessionByToken(ctx, token, time.Hour, 24*time.Hour); err != nil {
			t.Fatalf("page view: %v", err)
		}
	}
}

func TestBackup(t *testing.T) {
	dir := t.TempDir()
	st := open(t, filepath.Join(dir, "a.db"))
	item(t, st, "B-1")
	target := filepath.Join(dir, "backup.db")
	if err := st.Backup(context.Background(), target); err != nil {
		t.Fatal(err)
	}
	copy := open(t, target)
	if n, err := copy.EquipmentCount(context.Background()); err != nil || n != 1 {
		t.Errorf("backup has %d items: %v", n, err)
	}
}
