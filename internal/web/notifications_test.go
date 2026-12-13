package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/sso/ssotest"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

func notificationsRequest(e *env, token, query, lang string) (*http.Response, notificationsResponse, map[string]string) {
	e.t.Helper()
	req, _ := http.NewRequest(http.MethodGet, e.ts.URL+"/api/suite/notifications"+query, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if lang != "" {
		req.Header.Set("Accept-Language", lang)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	var n notificationsResponse
	var problem map[string]string
	switch resp.StatusCode {
	case http.StatusOK:
		if err := json.NewDecoder(resp.Body).Decode(&n); err != nil {
			e.t.Fatal(err)
		}
	case http.StatusBadRequest:
		if err := json.NewDecoder(resp.Body).Decode(&problem); err != nil {
			e.t.Fatal(err)
		}
	}
	return resp, n, problem
}

func TestSuiteNotificationsAccess(t *testing.T) {
	plain := newEnv(t)
	if resp, _, _ := notificationsRequest(plain, "x", "", ""); resp.StatusCode != http.StatusNotFound {
		t.Errorf("without single sign-on: status %d", resp.StatusCode)
	}

	e, p := newSSOEnv(t, false)
	resp, _, _ := notificationsRequest(e, "", "", "")
	if resp.StatusCode != http.StatusUnauthorized || resp.Header.Get("WWW-Authenticate") == "" || resp.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("no token: status %d", resp.StatusCode)
	}
	admin := ssotest.Person("sub-admin", "admin@example.com", clientID, "admin")
	for name, tok := range map[string]string{"garbage": "not.a.token", "unknown key": p.SignWithUnknownKey(t, admin)} {
		if resp, _, _ := notificationsRequest(e, tok, "", ""); resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s: status %d", name, resp.StatusCode)
		}
	}
	if resp, _, _ := notificationsRequest(e, p.Sign(t, ssotest.Person("sub-x", "x@example.com", clientID)), "", ""); resp.StatusCode != http.StatusForbidden {
		t.Errorf("no role: status %d", resp.StatusCode)
	}

	tok := adminToken(t, p)
	for _, since := range []string{"yesterday", "2026-11-12", "2026-11-12T08:00:00", "2026-11-12 08:00:00Z", "12.11.2026"} {
		resp, _, problem := notificationsRequest(e, tok, "?since="+url.QueryEscape(since), "fi")
		if resp.StatusCode != http.StatusBadRequest || problem["error"] != "invalid_since" || !strings.Contains(problem["message"], "RFC 3339 -aika") {
			t.Errorf("since %q: status %d, %v", since, resp.StatusCode, problem)
		}
	}
	resp, n, _ := notificationsRequest(e, tok, "?since=2026-11-12T08:00:00Z", "en")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" || n.Contract != 1 || n.App != clientID ||
		n.Items == nil || len(n.Kinds) != 4 {
		t.Fatalf("notifications: status %d, %+v", resp.StatusCode, n)
	}
	_, fi, _ := notificationsRequest(e, tok, "?since=2026-11-12T08:00:00%2B02:00", "fi-FI,fi;q=0.9")
	labels := map[string][2]string{}
	for i, k := range n.Kinds {
		labels[k.ID] = [2]string{k.Label, fi.Kinds[i].Label}
	}
	want := map[string][2]string{
		kindLoanDueSoon: {"Your loans due soon", "Pian erääntyvät lainasi"},
		kindLoanOverdue: {"Your overdue loans", "Myöhässä olevat lainasi"},
		kindCareDue:     {"Inspections, calibrations and warranties", "Tarkastukset, kalibroinnit ja takuut"},
		kindItemMissing: {"Missing items", "Kateissa olevat välineet"},
	}
	for id, w := range want {
		if labels[id] != w {
			t.Errorf("kind %s: labels %v, want %v", id, labels[id], w)
		}
	}
	// The care dates and the missing items are for administrators only.
	_, n, _ = notificationsRequest(e, staffToken(t, p), "", "en")
	if len(n.Kinds) != 2 || n.Kinds[0].ID != kindLoanDueSoon || n.Kinds[1].ID != kindLoanOverdue {
		t.Errorf("user's kinds: %+v", n.Kinds)
	}
}

var notificationID = regexp.MustCompile(`^[a-z0-9_.:-]{1,80}$`)

// checkNotifications checks the rules every answer follows and returns the items by ID.
func checkNotifications(t *testing.T, name string, n notificationsResponse, since, now time.Time) map[string]notificationItem {
	t.Helper()
	kinds := map[string]bool{}
	for _, k := range n.Kinds {
		if k.Label == "" || utf8.RuneCountInString(k.Label) > 80 {
			t.Errorf("%s: kind %+v", name, k)
		}
		kinds[k.ID] = true
	}
	if len(n.Items) > maxNotifications {
		t.Errorf("%s: %d items", name, len(n.Items))
	}
	byID := map[string]notificationItem{}
	var prev time.Time
	for i, it := range n.Items {
		if _, dup := byID[it.ID]; dup || !notificationID.MatchString(it.ID) {
			t.Errorf("%s: id %q", name, it.ID)
		}
		byID[it.ID] = it
		if !kinds[it.Kind] {
			t.Errorf("%s %s: kind %q is not in kinds", name, it.ID, it.Kind)
		}
		at, err := time.Parse(time.RFC3339, it.Time)
		if err != nil || at.Before(since) || at.After(now) {
			t.Errorf("%s %s: time %q outside %s..%s", name, it.ID, it.Time, since, now)
		}
		if i > 0 && at.After(prev) {
			t.Errorf("%s: %s is not newest first", name, it.ID)
		}
		prev = at
		if it.Severity != "info" && it.Severity != "warning" && it.Severity != "danger" {
			t.Errorf("%s %s: severity %q", name, it.ID, it.Severity)
		}
		if it.Title == "" || utf8.RuneCountInString(it.Title) > 160 || utf8.RuneCountInString(it.Detail) > 200 {
			t.Errorf("%s %s: title %q, detail %q", name, it.ID, it.Title, it.Detail)
		}
		want := "http://lending.example.test/loans/"
		if it.Kind == kindCareDue || it.Kind == kindItemMissing {
			want = "http://lending.example.test/equipment/"
		}
		if !strings.HasPrefix(it.URL, want) {
			t.Errorf("%s %s: url %q", name, it.ID, it.URL)
		}
	}
	return byID
}

func TestSuiteNotificationsItems(t *testing.T) {
	e, p := newSSOEnv(t, false)
	ctx := context.Background()
	day := testToday // 2026-12-09; now is 10:00 UTC
	adminActor, userActor := store.Actor{UserID: e.admin, Name: "admin"}, store.Actor{UserID: e.user, Name: "user"}
	item := func(tag string, in store.EquipmentInput) string {
		t.Helper()
		in.AssetTag, in.Name, in.Condition = tag, "Projector", domain.ConditionGood
		if in.Status == "" {
			in.Status = domain.StatusActive
		}
		it, err := e.st.CreateEquipment(ctx, in, adminActor)
		if err != nil {
			t.Fatal(err)
		}
		return it.ID
	}
	other := e.realBorrower("Ville Virtanen")
	self := e.realBorrower("User") // user@example.com: the signed-in user borrows it themselves
	lend := func(tag string, borrower string, due domain.Date, by store.Actor, at time.Time) string {
		t.Helper()
		e.st.Now = func() time.Time { return at }
		defer func() { e.st.Now = func() time.Time { return testNow } }()
		ln, err := e.st.Checkout(ctx, store.CheckoutInput{EquipmentID: item(tag, store.EquipmentInput{}), BorrowerID: borrower, DueDate: due}, by)
		if err != nil {
			t.Fatal(err)
		}
		return ln.ID
	}
	weekAgo := testNow.Add(-8 * 24 * time.Hour)
	dueSoon := lend("N-1", other.ID, day.AddDays(1), userActor, weekAgo)
	overdue := lend("N-2", other.ID, day.AddDays(-3), userActor, weekAgo)
	othersLoan := lend("N-3", other.ID, day.AddDays(1), adminActor, weekAgo)
	borrowed := lend("N-4", self.ID, day, adminActor, testNow.Add(-time.Hour))
	later := lend("N-5", other.ID, day.AddDays(5), userActor, weekAgo)
	returned := lend("N-6", other.ID, day.AddDays(-1), userActor, weekAgo)
	if _, err := e.st.Return(ctx, returned, "", "", userActor); err != nil {
		t.Fatal(err)
	}
	longAgo := lend("N-7", other.ID, day.AddDays(-40), userActor, testNow.Add(-60*24*time.Hour))

	inspection := item("CARE-1", store.EquipmentInput{InspectionDue: day.AddDays(10), WarrantyEnds: day.AddDays(25), Location: "Store room"})
	calibration := item("CARE-2", store.EquipmentInput{CalibrationDue: day.AddDays(-2), WarrantyEnds: day.AddDays(-2)})
	farOff := item("CARE-3", store.EquipmentInput{InspectionDue: day.AddDays(40)})
	retired := item("CARE-4", store.EquipmentInput{InspectionDue: day.AddDays(1), Status: domain.StatusRetired})

	has := func(name string, items map[string]notificationItem, want map[string]bool) {
		t.Helper()
		for k, w := range want {
			if _, ok := items[k]; ok != w {
				t.Errorf("%s: %s present %v, want %v", name, k, ok, w)
			}
		}
	}
	since := testNow.Add(-30 * 24 * time.Hour)

	userTok := staffToken(t, p)
	resp, n, _ := notificationsRequest(e, userTok, "", "en")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("user: status %d", resp.StatusCode)
	}
	items := checkNotifications(t, "user", n, since, testNow)
	has("user", items, map[string]bool{
		"due_soon:" + dueSoon: true, "overdue:" + overdue: true, "due_soon:" + overdue: false, "due_soon:" + othersLoan: false,
		"due_soon:" + borrowed: true, "due_soon:" + later: false, "overdue:" + returned: false, "overdue:" + longAgo: false,
		"inspection:" + inspection: false, "calibration:" + calibration: false,
	})
	if it := items["due_soon:"+dueSoon]; it.Kind != kindLoanDueSoon || it.Severity != "warning" || it.Time != "2026-12-08T00:00:00Z" ||
		it.Title != "Due soon: N-1 Projector" || it.Detail != "To Ville Virtanen, due 10 Dec 2026" ||
		it.URL != "http://lending.example.test/loans/"+dueSoon {
		t.Errorf("due soon: %+v", it)
	}
	if it := items["overdue:"+overdue]; it.Kind != kindLoanOverdue || it.Severity != "danger" || it.Time != "2026-12-07T00:00:00Z" ||
		it.Title != "Overdue: N-2 Projector" || it.Detail != "To Ville Virtanen, due 6 Dec 2026" {
		t.Errorf("overdue: %+v", it)
	}
	// Lent today, due today: due soon from the day of the checkout.
	if it := items["due_soon:"+borrowed]; it.Time != "2026-12-09T00:00:00Z" || it.Detail != "To User, due 9 Dec 2026" {
		t.Errorf("borrowed: %+v", it)
	}

	// The administrator gets their own loans and the care dates.
	adminTok := adminToken(t, p)
	_, n, _ = notificationsRequest(e, adminTok, "", "en")
	items = checkNotifications(t, "admin", n, since, testNow)
	has("admin", items, map[string]bool{
		"due_soon:" + othersLoan: true, "due_soon:" + borrowed: true, "due_soon:" + dueSoon: false, "overdue:" + overdue: false,
		"inspection:" + inspection: true, "warranty:" + inspection: true, "calibration:" + calibration: true,
		"warranty:" + calibration: false, "inspection:" + farOff: false, "inspection:" + retired: false,
	})
	if it := items["inspection:"+inspection]; it.Kind != kindCareDue || it.Severity != "warning" || it.Time != "2026-11-19T00:00:00Z" ||
		it.Title != "Inspection due: CARE-1 Projector" || it.Detail != "19 Dec 2026, Location: Store room" ||
		it.URL != "http://lending.example.test/equipment/"+inspection {
		t.Errorf("inspection: %+v", it)
	}
	if it := items["warranty:"+inspection]; it.Severity != "warning" || it.Time != "2026-12-04T00:00:00Z" || it.Title != "Warranty ends: CARE-1 Projector" {
		t.Errorf("warranty: %+v", it)
	}
	if it := items["calibration:"+calibration]; it.Severity != "danger" || it.Time != "2026-12-08T00:00:00Z" ||
		it.Title != "Calibration overdue: CARE-2 Projector" || it.Detail != "7 Dec 2026" {
		t.Errorf("calibration: %+v", it)
	}

	// since leaves out what is older; an earlier since brings it back.
	_, n, _ = notificationsRequest(e, userTok, "?since=2026-12-08T00:00:00Z", "en")
	has("since", checkNotifications(t, "since", n, time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC), testNow), map[string]bool{
		"due_soon:" + dueSoon: true, "overdue:" + overdue: false, "due_soon:" + borrowed: true})
	_, n, _ = notificationsRequest(e, userTok, "?since=2026-10-01T00:00:00Z", "en")
	has("earlier", checkNotifications(t, "earlier", n, time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), testNow), map[string]bool{
		"overdue:" + longAgo: true})

	// The same answer again has the same IDs and times.
	_, again, _ := notificationsRequest(e, userTok, "", "en")
	_, first, _ := notificationsRequest(e, userTok, "", "en")
	if fmt.Sprint(again.Items) != fmt.Sprint(first.Items) {
		t.Error("the answer changed without a change in the data")
	}

	// Two days later the loan due tomorrow is late: an overdue notification of its own, and no due soon one.
	at := testNow.Add(48 * time.Hour)
	e.srv.Now = func() time.Time { return at }
	_, n, _ = notificationsRequest(e, userTok, "", "en")
	items = checkNotifications(t, "two days later", n, at.Add(-30*24*time.Hour), at)
	has("two days later", items, map[string]bool{"due_soon:" + dueSoon: false, "overdue:" + dueSoon: true})
	if it := items["overdue:"+dueSoon]; it.Time != "2026-12-11T00:00:00Z" {
		t.Errorf("overdue after due soon: %+v", it)
	}
	e.srv.Now = func() time.Time { return testNow }

	// Finnish.
	_, n, _ = notificationsRequest(e, userTok, "", "fi")
	items = checkNotifications(t, "fi", n, since, testNow)
	if it := items["due_soon:"+dueSoon]; it.Title != "Erääntyy pian: N-1 Projector" || it.Detail != "Lainaaja Ville Virtanen, eräpäivä 10.12.2026" {
		t.Errorf("Finnish due soon: %+v", it)
	}
	if it := items["overdue:"+overdue]; it.Title != "Myöhässä: N-2 Projector" {
		t.Errorf("Finnish overdue: %+v", it)
	}
	_, n, _ = notificationsRequest(e, adminTok, "", "fi")
	if it := checkNotifications(t, "fi admin", n, since, testNow)["calibration:"+calibration]; it.Title != "Kalibrointi myöhässä: CARE-2 Projector" ||
		it.Detail != "7.12.2026" {
		t.Errorf("Finnish calibration: %+v", it)
	}
}

func TestSuiteNotificationsLimit(t *testing.T) {
	e, p := newSSOEnv(t, false)
	ctx := context.Background()
	actor := store.Actor{UserID: e.user, Name: "user"}
	b := e.realBorrower("Ville Virtanen")
	e.st.Now = func() time.Time { return testNow.Add(-25 * 24 * time.Hour) }
	for i := range 110 {
		it, err := e.st.CreateEquipment(ctx, store.EquipmentInput{AssetTag: fmt.Sprintf("L-%03d", i), Name: strings.Repeat("Ž", 190),
			Condition: domain.ConditionGood, Status: domain.StatusActive}, actor)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.st.Checkout(ctx, store.CheckoutInput{EquipmentID: it.ID, BorrowerID: b.ID, DueDate: testToday.AddDays(-1 - i%20)}, actor); err != nil {
			t.Fatal(err)
		}
	}
	e.st.Now = func() time.Time { return testNow }
	_, n, _ := notificationsRequest(e, staffToken(t, p), "", "en")
	if len(n.Items) != maxNotifications {
		t.Fatalf("%d items, want %d", len(n.Items), maxNotifications)
	}
	checkNotifications(t, "limit", n, testNow.Add(-30*24*time.Hour), testNow)
	if n.Items[0].Time != "2026-12-09T00:00:00Z" || !strings.HasSuffix(n.Items[0].Title, "…") {
		t.Errorf("newest first, long titles shortened: %+v", n.Items[0])
	}
}
