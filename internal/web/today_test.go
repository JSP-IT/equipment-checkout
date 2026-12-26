package web

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/sso/ssotest"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

// These tests keep the dashboard's Today the same as the register: what the summary counts as overdue and as due
// today is what Today shows, for every role.

type person struct {
	name, token string
	id          int64
}

// persons gives a person of every role.
func persons(t *testing.T, e *env, p *ssotest.Provider) []person {
	t.Helper()
	return []person{{"user", staffToken(t, p), e.user}, {"admin", adminToken(t, p), e.admin}}
}

// emptyEnv is newSSOEnv without the example data.
func emptyEnv(t *testing.T) (*env, *ssotest.Provider) {
	t.Helper()
	e, p := newSSOEnv(t, false)
	if err := e.st.RemoveDemo(context.Background()); err != nil {
		t.Fatal(err)
	}
	return e, p
}

// todayAgenda asks for what the dashboard's Today does: 84 days back and 7 ahead.
func todayAgenda(e *env, token, scope string) ([]feedItem, string) {
	e.t.Helper()
	q := "/api/suite/agenda?tz=UTC&from=" + testToday.AddDays(-84).String() + "&to=" + testToday.AddDays(7).String()
	if scope != "" {
		q += "&scope=" + scope
	}
	resp, body := suiteCall(e, http.MethodGet, q, token, nil, "Accept-Language", "en")
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("agenda: %d %s", resp.StatusCode, body)
	}
	return decodeAs[agendaResponse](e.t, body).Items, string(body)
}

func todayFeed(e *env, token string) []feedItem {
	e.t.Helper()
	_, body := suiteCall(e, http.MethodGet, "/api/suite/feed?tz=UTC", token, nil, "Accept-Language", "en")
	return decodeAs[feedResponse](e.t, body).Items
}

// openItems splits the items as the dashboard does: before today with the tone warning or danger (overdue), and today
// (not good).
func openItems(items []feedItem) (overdue, today map[string]feedItem) {
	overdue, today = map[string]feedItem{}, map[string]feedItem{}
	for _, it := range items {
		switch day := it.Time[:10]; {
		case day < testToday.String() && (it.Tone == "warning" || it.Tone == "danger"):
			overdue[it.ID] = it
		case day == testToday.String() && it.Kind == "agenda" && it.Tone != "good":
			today[it.ID] = it
		}
	}
	return overdue, today
}

func summaryItems(e *env, token string) map[string]summaryItem {
	_, s := summaryRequest(e, token, "en")
	out := map[string]summaryItem{}
	for _, it := range s.Items {
		out[it.ID] = it
	}
	return out
}

// lend lends a new item to b, due days from today.
func lend(e *env, tag string, b store.Borrower, days int, by int64) store.Loan {
	e.t.Helper()
	ln, err := e.st.Checkout(context.Background(), store.CheckoutInput{EquipmentID: e.realItem(tag).ID, BorrowerID: b.ID, DueDate: testToday.AddDays(days)},
		store.Actor{UserID: by, Name: "someone"})
	if err != nil {
		e.t.Fatal(err)
	}
	return ln
}

// care adds an item with care dates, in days from today.
func care(e *env, tag string, inspection, calibration, warranty int) store.Equipment {
	e.t.Helper()
	it, err := e.st.CreateEquipment(context.Background(), store.EquipmentInput{AssetTag: tag, Name: "Meter " + tag, Condition: domain.ConditionGood,
		Status: domain.StatusActive, InspectionDue: testToday.AddDays(inspection), CalibrationDue: testToday.AddDays(calibration),
		WarrantyEnds: testToday.AddDays(warranty)}, store.Actor{UserID: e.admin, Name: "admin"})
	if err != nil {
		e.t.Fatal(err)
	}
	return it
}

func TestTodayHasOverdueUntilDone(t *testing.T) {
	ctx := context.Background()
	for _, role := range []int{0, 1} {
		e, p := emptyEnv(t)
		who := persons(t, e, p)[role]
		t.Run(who.name, func(t *testing.T) {
			ln := lend(e, "T-1", e.realBorrower("Kim Example"), -3, e.admin)
			it := care(e, "T-2", -5, -6, -7)
			items, _ := todayAgenda(e, who.token, "all")
			late, _ := openItems(items)
			if len(late) != 3 || late["due:"+ln.ID].Tone != "danger" || late["inspection:"+it.ID].Tone != "danger" || late["calibration:"+it.ID].Tone != "danger" {
				t.Errorf("overdue: %+v", late)
			}
			// A warranty that has ended needs nothing from anyone.
			for _, x := range items {
				if x.ID == "warranty:"+it.ID && x.Tone != "neutral" {
					t.Errorf("ended warranty: %+v", x)
				}
			}
			if _, err := e.st.Return(ctx, ln.ID, domain.ConditionGood, "", store.SystemActor); err != nil {
				t.Fatal(err)
			}
			in := store.InputOf(it)
			in.InspectionDue, in.CalibrationDue = testToday.AddDays(365), domain.Date{}
			if _, err := e.st.UpdateEquipment(ctx, it.ID, it.Version, in, store.SystemActor); err != nil {
				t.Fatal(err)
			}
			items, _ = todayAgenda(e, who.token, "all")
			if late, _ := openItems(items); len(late) != 0 || summaryItems(e, who.token)["overdue"].Value != 0 {
				t.Errorf("after the return and the inspection: %+v", late)
			}
		})
	}
}

func TestTodayAgreesWithSummary(t *testing.T) {
	check := func(t *testing.T, e *env, who person, wantOverdue, wantToday int) {
		t.Helper()
		s := summaryItems(e, who.token)
		items, _ := todayAgenda(e, who.token, "all")
		late, today := openItems(items)
		if n := s["overdue"].Value; n != len(late) || n != wantOverdue {
			t.Errorf("the summary has %d overdue, Today %d, want %d", n, len(late), wantOverdue)
		}
		if n := s["due_today"].Value; n != len(today) || n != wantToday {
			t.Errorf("the summary has %d due today, the agenda %d, want %d", n, len(today), wantToday)
		}
		if _, feed := openItems(todayFeed(e, who.token)); len(feed) != len(today) {
			t.Errorf("the feed has %d items for today, the agenda %d", len(feed), len(today))
		}
	}
	// The example data: two overdue loans and the ladder's inspection; a loan due today and the laser level's calibration.
	e, p := newSSOEnv(t, true)
	for _, who := range persons(t, e, p) {
		t.Run("example data/"+who.name, func(t *testing.T) { check(t, e, who, 3, 2) })
	}

	e, p = emptyEnv(t)
	kim := e.realBorrower("Kim Example")
	for i, days := range []int{-80, -1, -1, 0, 1, 9} {
		lend(e, fmt.Sprintf("L-%d", i), kim, days, e.user)
	}
	for _, who := range persons(t, e, p) {
		t.Run("loans/"+who.name, func(t *testing.T) {
			check(t, e, who, 3, 1)
			s := summaryItems(e, who.token)
			if s["overdue"].URL != "http://lending.example.test/loans?state=overdue" || s["due_today"].URL != "http://lending.example.test/loans?state=due_today" {
				t.Errorf("addresses with loans only: %+v", s)
			}
		})
	}
	care(e, "C-1", -1, 0, -1)
	care(e, "C-2", 0, -30, 0)
	retired := care(e, "C-3", -1, 0, 0)
	in := store.InputOf(retired)
	in.Status = domain.StatusRetired
	if _, err := e.st.UpdateEquipment(context.Background(), retired.ID, retired.Version, in, store.SystemActor); err != nil {
		t.Fatal(err)
	}
	for _, who := range persons(t, e, p) {
		t.Run("loans and care dates/"+who.name, func(t *testing.T) {
			check(t, e, who, 5, 4)
			// Only the overview lists both.
			s := summaryItems(e, who.token)
			if s["overdue"].URL != "http://lending.example.test/" || s["due_today"].URL != "http://lending.example.test/" {
				t.Errorf("addresses with care dates: %+v", s)
			}
		})
	}
}

func TestTodayMine(t *testing.T) {
	e, p := emptyEnv(t)
	ctx := context.Background()
	kim := e.realBorrower("Kim Example")
	// The names of the borrower and of whoever recorded the loan do not make it anyone's own.
	namesake, err := e.st.CreateBorrower(ctx, store.BorrowerInput{Name: "admin", Email: "another@example.com", Active: true}, store.SystemActor)
	if err != nil {
		t.Fatal(err)
	}
	byUser, byAdmin := lend(e, "M-1", kim, -2, e.user), lend(e, "M-2", kim, 0, e.admin)
	borrower, err := e.st.CreateBorrower(ctx, store.BorrowerInput{Name: "Someone", Email: "User@Example.com", Active: true}, store.SystemActor)
	if err != nil {
		t.Fatal(err)
	}
	borrowed, others := lend(e, "M-3", borrower, 2, e.admin), lend(e, "M-4", namesake, -1, 0)
	returned := lend(e, "M-5", kim, 3, e.user)
	if _, err := e.st.Return(ctx, returned.ID, domain.ConditionGood, "", store.Actor{UserID: e.admin, Name: "admin"}); err != nil {
		t.Fatal(err)
	}
	item := care(e, "M-6", 0, -1, 3)
	own := map[string]map[string]bool{
		"user":  {byUser.ID: true, borrowed.ID: true, returned.ID: true},
		"admin": {byAdmin.ID: true, borrowed.ID: true},
	}
	for _, who := range persons(t, e, p) {
		t.Run(who.name, func(t *testing.T) {
			items, body := todayAgenda(e, who.token, "all")
			if len(items) != 7 || strings.Count(body, `"mine":`) != len(items) {
				t.Errorf("agenda: %s", body)
			}
			feed := todayFeed(e, who.token)
			kinds := map[string]int{}
			for _, it := range append(items, feed...) {
				kind, id, _ := strings.Cut(it.ID, ":")
				kinds[kind]++
				if it.Mine != own[who.name][id] {
					t.Errorf("mine is %v: %+v", it.Mine, it)
				}
			}
			if kinds["checkout"] != 5 || kinds["return"] != 1 || kinds["inspection"] != 2 || others.ID == "" || item.ID == "" {
				t.Errorf("kinds: %v", kinds)
			}
		})
	}
}

// The register shows every loan and item to every role, so the scope changes nothing, and a missing item stays a number.
func TestTodayScope(t *testing.T) {
	e, p := newSSOEnv(t, true)
	for _, who := range persons(t, e, p) {
		t.Run(who.name, func(t *testing.T) {
			_, plain := todayAgenda(e, who.token, "")
			items, all := todayAgenda(e, who.token, "all")
			if _, unknown := todayAgenda(e, who.token, "everything"); plain != all || plain != unknown {
				t.Errorf("without scope %s\nwith all %s\nwith an unknown one %s", plain, all, unknown)
			}
			if n := summaryItems(e, who.token)["missing"].Value; n != 1 {
				t.Errorf("%d missing items", n)
			}
			for _, it := range append(items, todayFeed(e, who.token)...) {
				if strings.HasPrefix(it.ID, "missing:") {
					t.Errorf("missing item without a day: %+v", it)
				}
			}
		})
	}
}

// What is over does not pile up as overdue: returned loans and ended warranties, however many.
func TestTodayOldMattersAreNotOverdue(t *testing.T) {
	e, p := emptyEnv(t)
	kim := e.realBorrower("Kim Example")
	for i := range 30 {
		ln := lend(e, fmt.Sprintf("O-%d", i), kim, -i-1, e.user)
		if _, err := e.st.Return(context.Background(), ln.ID, domain.ConditionGood, "", store.SystemActor); err != nil {
			t.Fatal(err)
		}
		care(e, fmt.Sprintf("W-%d", i), 100, 100, -i-1)
	}
	late := lend(e, "O-late", kim, -40, e.user)
	for _, who := range persons(t, e, p) {
		t.Run(who.name, func(t *testing.T) {
			items, _ := todayAgenda(e, who.token, "all")
			got, _ := openItems(items)
			if len(items) != 31 || len(got) != 1 || got["due:"+late.ID].Tone != "danger" || summaryItems(e, who.token)["overdue"].Value != 1 {
				t.Errorf("%d items, overdue %+v", len(items), got)
			}
		})
	}
}

func TestNearestItems(t *testing.T) {
	today := dayStart(testToday, time.UTC)
	item := func(id string, days int, tone string) rankedFeedItem {
		return rankedFeedItem{at: today.AddDate(0, 0, days), feedItem: feedItem{ID: id, Tone: tone}}
	}
	items := []rankedFeedItem{item("late", -84, "danger")}
	for i := range maxAgendaItems {
		items = append(items, item(fmt.Sprintf("old:%d", i), -1, "neutral"))
	}
	items = append(items, item("near", 1, "warning"), item("far", 90, "warning"))
	kept := map[string]bool{}
	got := nearestItems(items, today)
	for _, it := range got {
		kept[it.ID] = true
	}
	if len(got) != maxAgendaItems || !kept["late"] || !kept["near"] || !kept["far"] {
		t.Errorf("%d kept, late %v, near %v, far %v", len(got), kept["late"], kept["near"], kept["far"])
	}
	var open []rankedFeedItem
	for i := range maxAgendaItems {
		open = append(open, item(fmt.Sprintf("late:%d", i), -i%20, "danger"))
	}
	for _, it := range nearestItems(append(open, item("far", 40, "warning")), today) {
		if it.ID == "far" {
			t.Error("the farthest item is kept")
		}
	}
}
