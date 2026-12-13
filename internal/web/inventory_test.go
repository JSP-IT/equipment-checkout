package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/sso/ssotest"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

// countAnswer is an inventory count as the API returns it.
type countAnswer struct {
	ID         string      `json:"id"`
	CountedAt  string      `json:"countedAt"`
	Counter    string      `json:"counter"`
	Location   string      `json:"location"`
	App        string      `json:"app"`
	RecordedBy string      `json:"recordedBy"`
	URL        string      `json:"url"`
	Totals     countTotals `json:"totals"`
	Items      []countLine `json:"items"`
	Unknown    []string    `json:"unknown"`
}

func (c countAnswer) line(id string) countLine {
	for _, l := range c.Items {
		if l.ID == id {
			return l
		}
	}
	return countLine{}
}

// itemMissing reads whether an item is marked missing now.
func (e *env) itemMissing(id string) bool {
	e.t.Helper()
	it, err := e.st.EquipmentByID(context.Background(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	return it.Missing
}

func TestInventoryItemsToCount(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.apiToken(store.AccessRead)
	admin := store.Actor{UserID: e.admin, Name: "admin"}
	retired, err := e.st.CreateEquipment(ctx, store.EquipmentInput{AssetTag: "INV-R", Name: "Old drill", Condition: domain.ConditionPoor,
		Status: domain.StatusRetired}, admin)
	if err != nil {
		t.Fatal(err)
	}
	van, err := e.st.CreateEquipment(ctx, store.EquipmentInput{AssetTag: "INV-V", Name: "Ladder", Location: "Van 7", Condition: domain.ConditionGood,
		Status: domain.StatusActive}, admin)
	if err != nil {
		t.Fatal(err)
	}
	level, err := e.st.EquipmentByTag(ctx, "DEMO-TL-02") // marked missing by the demo inventory count
	if err != nil {
		t.Fatal(err)
	}
	shelf := e.realItem("INV-S")

	// Every item that is not retired, page by page, with the codes of its label.
	seen := map[string]inventoryItem{}
	cursor := ""
	for pages := 0; ; pages++ {
		if pages > 20 {
			t.Fatal("paging does not end")
		}
		var p page[inventoryItem]
		json.Unmarshal(r.expect(http.StatusOK, http.MethodGet, "/api/v1/inventory/items?limit=5&cursor="+url.QueryEscape(cursor), nil), &p)
		for _, it := range p.Items {
			if _, dup := seen[it.ID]; dup {
				t.Errorf("%s twice", it.ID)
			}
			seen[it.ID] = it
			if len(it.Codes) != 2 || it.Codes[0] != e.ts.URL+"/equipment/"+it.ID || it.Codes[1] != it.AssetTag {
				t.Errorf("codes of %s: %v", it.AssetTag, it.Codes)
			}
		}
		if p.NextCursor == nil {
			break
		}
		cursor = *p.NextCursor
	}
	active, _ := e.st.ListEquipment(ctx, store.EquipmentFilter{})
	if len(seen) != len(active) {
		t.Errorf("%d items to count, %d not retired", len(seen), len(active))
	}
	if _, ok := seen[retired.ID]; ok {
		t.Error("a retired item is to be counted")
	}
	if it := seen[e.onLoan]; !it.OnLoan || it.DueDate == nil || it.Availability != "on_loan" {
		t.Errorf("item on loan: %+v", it)
	}
	if it := seen[shelf.ID]; it.OnLoan || it.DueDate != nil || it.Missing || it.Availability != "available" || it.Name != shelf.Name {
		t.Errorf("available item: %+v", it)
	}
	if !seen[level.ID].Missing {
		t.Errorf("the missing item is not marked: %+v", seen[level.ID])
	}

	// One location, without regard to case.
	var vanItems page[inventoryItem]
	json.Unmarshal(r.expect(http.StatusOK, http.MethodGet, "/api/v1/inventory/items?location=van+7", nil), &vanItems)
	if len(vanItems.Items) != 1 || vanItems.Items[0].ID != van.ID || vanItems.Items[0].Location != "Van 7" {
		t.Errorf("items in the van: %+v", vanItems.Items)
	}
	for _, q := range []string{"location=" + strings.Repeat("x", 201), "limit=0", "cursor=x"} {
		if resp, body := r.call(http.MethodGet, "/api/v1/inventory/items?"+q, nil); resp.StatusCode != http.StatusBadRequest ||
			problemCode(t, resp, body) != "invalid_parameter" {
			t.Errorf("%.20s: %d", q, resp.StatusCode)
		}
	}
}

func TestRecordInventoryCount(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	w := e.apiToken(store.AccessWrite)
	admin := store.Actor{UserID: e.admin, Name: "admin"}
	found, gone, lent, lentLater := e.realItem("INV-1"), e.realItem("INV-2"), e.realItem("INV-3"), e.realItem("INV-4")
	retired, err := e.st.CreateEquipment(ctx, store.EquipmentInput{AssetTag: "INV-5", Name: "Old drill", Condition: domain.ConditionPoor,
		Status: domain.StatusRetired}, admin)
	if err != nil {
		t.Fatal(err)
	}
	level, _ := e.st.EquipmentByTag(ctx, "DEMO-TL-02") // marked missing already
	before, _ := e.st.Problems(ctx, level.ID)
	for _, id := range []string{lent.ID, lentLater.ID} {
		w.expect(http.StatusCreated, http.MethodPost, "/api/v1/loans", map[string]any{"equipmentId": id, "borrowerId": e.borrower})
	}
	nobody := "00000000-0000-4000-8000-000000000000"
	body := map[string]any{"countedAt": testNow.Add(-30 * time.Minute).Format(time.RFC3339), "location": " Storage room ", "app": "stock-counter",
		"found":   []string{found.ID, nobody},
		"missing": []string{gone.ID, lentLater.ID, level.ID, retired.ID}, // lentLater was lent after the list was read
		"onLoan":  []string{lent.ID},
		"unknown": []string{"6417700050015", "6417700050015", " " + nobody + " "}}

	resp, raw := w.call(http.MethodPost, "/api/v1/inventory/counts", body, "Idempotency-Key", "count-1")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("count: %d %s", resp.StatusCode, raw)
	}
	var c countAnswer
	json.Unmarshal(raw, &c)
	if c.Counter != "API: test write" || c.RecordedBy != "API: test write" || c.Location != "Storage room" || c.App != "stock-counter" ||
		c.CountedAt != "2026-12-09T09:30:00Z" || c.URL != e.ts.URL+"/inventory/"+c.ID {
		t.Errorf("count %+v", c)
	}
	if want := (countTotals{Found: 1, Missing: 3, OnLoan: 2, Unknown: 2, MarkedMissing: 1}); c.Totals != want {
		t.Errorf("totals %+v, want %+v", c.Totals, want)
	}
	if len(c.Unknown) != 2 || c.Unknown[0] != nobody || c.Unknown[1] != "6417700050015" {
		t.Errorf("unknown codes %v", c.Unknown)
	}
	for id, want := range map[string]countLine{
		found.ID:     {Result: "found"},
		gone.ID:      {Result: "missing", MarkedMissing: true},
		lentLater.ID: {Result: "on_loan"},
		lent.ID:      {Result: "on_loan"},
		level.ID:     {Result: "missing"}, // marked missing already
		retired.ID:   {Result: "missing"}, // retired items are not marked
	} {
		if l := c.line(id); l.Result != want.Result || l.MarkedMissing != want.MarkedMissing || l.AssetTag == "" {
			t.Errorf("line of %s: %+v, want %+v", l.AssetTag, l, want)
		}
	}
	if c.Items[0].Result != "missing" || c.Items[len(c.Items)-1].Result != "found" {
		t.Errorf("lines are not missing first: %+v", c.Items)
	}
	if !e.itemMissing(gone.ID) || e.itemMissing(found.ID) || e.itemMissing(lentLater.ID) || e.itemMissing(retired.ID) {
		t.Error("the wrong items are marked missing")
	}
	problems, _ := e.st.Problems(ctx, gone.ID)
	if len(problems) != 1 || problems[0].Kind != domain.ProblemMissing || problems[0].CountID != c.ID || problems[0].Resolved() {
		t.Errorf("missing report %+v", problems)
	}
	if after, _ := e.st.Problems(ctx, level.ID); len(after) != len(before) {
		t.Errorf("an item marked missing already got another report: %d, was %d", len(after), len(before))
	}
	if got := w.expect(http.StatusOK, http.MethodGet, "/api/v1/inventory/counts/"+c.ID, nil); !bytes.Equal(got, raw) {
		t.Errorf("the count read back differs:\n%s\n%s", got, raw)
	}

	// A retry gets the same answer; after the answer has expired, the count is still recorded once.
	resp2, again := w.call(http.MethodPost, "/api/v1/inventory/counts", body, "Idempotency-Key", "count-1")
	if resp2.StatusCode != http.StatusCreated || resp2.Header.Get("Idempotent-Replayed") != "true" || !bytes.Equal(again, raw) {
		t.Errorf("retry: %d %q", resp2.StatusCode, resp2.Header.Get("Idempotent-Replayed"))
	}
	later := testNow.Add(store.IdempotencyTTL + time.Hour)
	e.st.Now = func() time.Time { return later }
	e.srv.Now = func() time.Time { return later }
	resp3, late := w.call(http.MethodPost, "/api/v1/inventory/counts", body, "Idempotency-Key", "count-1")
	e.st.Now = func() time.Time { return testNow }
	e.srv.Now = func() time.Time { return testNow }
	var lateCount countAnswer
	json.Unmarshal(late, &lateCount)
	if resp3.StatusCode != http.StatusCreated || resp3.Header.Get("Idempotent-Replayed") != "" || lateCount.ID != c.ID {
		t.Errorf("late retry: %d, count %s, want %s", resp3.StatusCode, lateCount.ID, c.ID)
	}
	if counts, _ := e.st.InventoryCounts(ctx, 10); len(counts) != 2 { // the demo count and this one
		t.Errorf("%d counts", len(counts))
	}

	// The next count finds the missing item: it is no longer missing. Without a time, the count is of now.
	var next countAnswer
	json.Unmarshal(w.expect(http.StatusCreated, http.MethodPost, "/api/v1/inventory/counts", map[string]any{"found": []string{gone.ID}}), &next)
	if e.itemMissing(gone.ID) || next.CountedAt != "2026-12-09T10:00:00Z" || next.Location != "" || next.Totals.Found != 1 {
		t.Errorf("found again: missing %v, count %+v", e.itemMissing(gone.ID), next)
	}
	if problems, _ := e.st.Problems(ctx, gone.ID); len(problems) != 1 || !problems[0].Resolved() {
		t.Errorf("the missing report is open: %+v", problems)
	}

	// Validation, by field.
	for field, b := range map[string]map[string]any{
		"found":     {},
		"missing":   {"found": []string{found.ID}, "missing": []string{found.ID}},
		"onLoan":    {"onLoan": []string{"not-an-id"}},
		"countedAt": {"found": []string{found.ID}, "countedAt": testNow.Add(2 * time.Hour).Format(time.RFC3339)},
		"app":       {"found": []string{found.ID}, "app": "Stock Counter!"},
		"unknown":   {"unknown": []string{strings.Repeat("x", store.MaxUnknownCode+1)}},
		"location":  {"found": []string{found.ID}, "location": strings.Repeat("x", 201)},
	} {
		resp, out := w.call(http.MethodPost, "/api/v1/inventory/counts", b)
		var p problem
		json.Unmarshal(out, &p)
		if resp.StatusCode != http.StatusUnprocessableEntity || problemCode(t, resp, out) != "validation" || p.Errors[field] == "" {
			t.Errorf("%s: %d %s", field, resp.StatusCode, out)
		}
	}
	if resp, out := w.call(http.MethodPost, "/api/v1/inventory/counts", `{"found": "x"}`); resp.StatusCode != http.StatusBadRequest ||
		problemCode(t, resp, out) != "invalid_json" {
		t.Errorf("malformed: %d", resp.StatusCode)
	}
	// Read tokens list the items but do not record counts.
	r := e.apiToken(store.AccessRead)
	if resp, out := r.call(http.MethodPost, "/api/v1/inventory/counts", map[string]any{"found": []string{found.ID}}); resp.StatusCode != http.StatusForbidden ||
		problemCode(t, resp, out) != "forbidden" {
		t.Errorf("read token: %d", resp.StatusCode)
	}
	if resp, out := r.call(http.MethodGet, "/api/v1/inventory/counts/"+found.ID, nil); resp.StatusCode != http.StatusNotFound ||
		problemCode(t, resp, out) != "not_found" {
		t.Errorf("no such count: %d", resp.StatusCode)
	}
}

// An item marked missing turns up when it is checked out or returned.
func TestMissingEndsAtCheckoutAndReturn(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	w := e.apiToken(store.AccessWrite)
	item := e.realItem("INV-10")
	w.expect(http.StatusCreated, http.MethodPost, "/api/v1/inventory/counts", map[string]any{"missing": []string{item.ID}})
	if !e.itemMissing(item.ID) {
		t.Fatal("not marked missing")
	}
	var loan struct {
		ID string `json:"id"`
	}
	json.Unmarshal(w.expect(http.StatusCreated, http.MethodPost, "/api/v1/loans", map[string]any{"equipmentId": item.ID, "borrowerId": e.borrower}), &loan)
	if e.itemMissing(item.ID) {
		t.Error("still missing after the checkout")
	}
	// Reported missing while on loan, then returned.
	if _, _, _, err := e.st.ReportProblem(ctx, store.ProblemInput{EquipmentID: item.ID, Kind: domain.ProblemMissing}, store.Actor{UserID: e.admin, Name: "admin"}); err != nil {
		t.Fatal(err)
	}
	if !e.itemMissing(item.ID) {
		t.Fatal("the report did not mark the item missing")
	}
	w.expect(http.StatusOK, http.MethodPost, "/api/v1/loans/"+loan.ID+"/return", nil)
	if e.itemMissing(item.ID) {
		t.Error("still missing after the return")
	}
	problems, _ := e.st.Problems(ctx, item.ID)
	for _, p := range problems {
		if !p.Resolved() {
			t.Errorf("open report %+v", p)
		}
	}
}

// Stock Counter signs in to the suite and sends the person's access token: the token is for Stock Counter (azp)
// with the register in its audience and the person's roles in the register.
func TestInventoryWithSingleSignOn(t *testing.T) {
	e, p := newSSOEnv(t, true)
	claims := ssotest.Person("sub-user", "user@example.com", clientID, "user")
	claims["aud"], claims["azp"] = []any{clientID, "account"}, "stock-counter"
	counter := apiClient{e: e, token: p.Sign(t, claims)}
	var items page[inventoryItem]
	json.Unmarshal(counter.expect(http.StatusOK, http.MethodGet, "/api/v1/inventory/items?limit=500", nil), &items)
	if len(items.Items) == 0 || items.Items[0].Codes[0] != "http://lending.example.test/equipment/"+items.Items[0].ID {
		t.Fatalf("items %+v", items.Items)
	}
	var c countAnswer
	json.Unmarshal(counter.expect(http.StatusCreated, http.MethodPost, "/api/v1/inventory/counts", map[string]any{"found": []string{e.realItem("SSO-C").ID}},
		"Idempotency-Key", "phone-1"), &c)
	if c.Counter == "" || c.Counter != c.RecordedBy || strings.HasPrefix(c.Counter, "API") || c.URL != "http://lending.example.test/inventory/"+c.ID {
		t.Errorf("count %+v", c)
	}
	// A token only for Stock Counter is not for the register.
	other := ssotest.Person("sub-user", "user@example.com", "stock-counter", "user")
	if resp, _ := (apiClient{e: e, token: p.Sign(t, other)}).call(http.MethodGet, "/api/v1/inventory/items", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("token for another audience: %d", resp.StatusCode)
	}

	// Administrators get a notification of each missing item in the suite.
	level, _ := e.st.EquipmentByTag(context.Background(), "DEMO-TL-02")
	problems, _ := e.st.Problems(context.Background(), level.ID)
	if len(problems) == 0 || problems[0].CountID == "" {
		t.Fatalf("demo missing report %+v", problems)
	}
	_, n, _ := notificationsRequest(e, adminToken(t, p), "", "en")
	items2 := checkNotifications(t, "admin", n, testNow.Add(-30*24*time.Hour), testNow)
	if it := items2["missing:"+problems[0].ID]; it.Kind != kindItemMissing || it.Severity != "danger" || it.Title != "Missing: DEMO-TL-02 "+level.Name ||
		it.URL != "http://lending.example.test/equipment/"+level.ID {
		t.Errorf("missing notification %+v", it)
	}
	_, n, _ = notificationsRequest(e, staffToken(t, p), "", "en")
	if _, ok := checkNotifications(t, "user", n, testNow.Add(-30*24*time.Hour), testNow)["missing:"+problems[0].ID]; ok {
		t.Error("a user gets the missing items")
	}
}

// The register shows the missing items: a filter of the list, a badge, the overview, the item's page and the counts.
func TestMissingItemsInTheRegister(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	level, _ := e.st.EquipmentByTag(ctx, "DEMO-TL-02")
	available := e.realItem("INV-OK")
	counts, _ := e.st.InventoryCounts(ctx, 10)
	if len(counts) != 1 {
		t.Fatalf("%d demo counts", len(counts))
	}
	u := e.login("user@example.com")
	_, list := u.get("/equipment?missing=1")
	if !strings.Contains(list, "DEMO-TL-02") || strings.Contains(list, ">"+available.AssetTag+"<") || !strings.Contains(list, "Kateissa") {
		t.Errorf("missing filter: %.300s", list)
	}
	a := e.login("admin@example.com")
	_, home := a.get("/")
	if !strings.Contains(home, "Marked missing") || !strings.Contains(home, "/equipment/"+level.ID) {
		t.Error("the overview does not show the missing item")
	}
	_, page := a.get("/equipment/" + level.ID)
	if !strings.Contains(page, "Not found in an inventory count") || !strings.Contains(page, "/inventory/"+counts[0].ID) {
		t.Error("the item's page does not link the count")
	}
	_, inv := a.get("/inventory")
	if !strings.Contains(inv, "/inventory/"+counts[0].ID) {
		t.Error("the count is not listed")
	}
	_, one := a.get("/inventory/" + counts[0].ID)
	if !strings.Contains(one, "DEMO-TL-04") || !strings.Contains(one, "Marked missing") {
		t.Error("the count's page lacks its unknown code or the marked item")
	}
	if resp, _ := a.get("/inventory/" + level.ID); resp.StatusCode != http.StatusNotFound {
		t.Errorf("no such count: %d", resp.StatusCode)
	}
}
