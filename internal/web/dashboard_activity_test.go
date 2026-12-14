package web

import (
	"context"
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

// The overview's latest checkouts and returns are in the order they happened, the latest first, also when they
// were recorded in another order (as the example data and imports record them).
func TestDashboardActivityByEventTime(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if err := e.st.RemoveDemo(ctx); err != nil {
		t.Fatal(err)
	}
	a, b := e.realItem("REAL-A"), e.realItem("REAL-B")
	borrower := e.realBorrower("Real Borrower")
	actor := store.Actor{UserID: e.admin, Name: "admin"}
	at := func(d time.Duration) { e.st.Now = func() time.Time { return testNow.Add(d) } }
	defer at(0)

	// Recorded in this order: A lent 3 hours ago, A returned an hour ago, B lent 2 hours ago.
	at(-3 * time.Hour)
	loan, err := e.st.Checkout(ctx, store.CheckoutInput{EquipmentID: a.ID, BorrowerID: borrower.ID, DueDate: testToday.AddDays(3)}, actor)
	if err != nil {
		t.Fatal(err)
	}
	at(-time.Hour)
	if _, err := e.st.Return(ctx, loan.ID, domain.ConditionGood, "", actor); err != nil {
		t.Fatal(err)
	}
	at(-2 * time.Hour)
	if _, err := e.st.Checkout(ctx, store.CheckoutInput{EquipmentID: b.ID, BorrowerID: borrower.ID, DueDate: testToday.AddDays(3)}, actor); err != nil {
		t.Fatal(err)
	}
	at(0)

	_, body := e.login("admin@example.com").get("/")
	var got []string
	for _, m := range regexp.MustCompile(`<li><small class="muted">[^<]*</small> · ([^:]+): <a href="/loans/[^"]+">(REAL-[AB]) `).FindAllStringSubmatch(body, -1) {
		got = append(got, m[1]+" "+m[2])
	}
	want := []string{"Returned REAL-A", "Lent REAL-B", "Lent REAL-A"}
	if !slices.Equal(got, want) {
		t.Errorf("latest checkouts and returns: %q, want %q", got, want)
	}
}
