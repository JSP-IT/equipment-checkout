package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/sso/ssotest"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

func suiteCall(e *env, method, path, token string, body []byte, headers ...string) (*http.Response, []byte) {
	e.t.Helper()
	req, _ := http.NewRequest(method, e.ts.URL+path, bytes.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatal(err)
	}
	return resp, out
}

func adminToken(t *testing.T, p *ssotest.Provider) string {
	return p.Sign(t, ssotest.Person("sub-admin", "admin@example.com", clientID, "admin"))
}

func staffToken(t *testing.T, p *ssotest.Provider) string {
	return p.Sign(t, ssotest.Person("sub-user", "user@example.com", clientID, "user"))
}

func decodeAs[T any](t *testing.T, body []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	return v
}

func TestSuiteFeed(t *testing.T) {
	e, p := newSSOEnv(t, true)
	resp, body := suiteCall(e, http.MethodGet, "/api/suite/feed?tz=UTC", adminToken(t, p), nil, "Accept-Language", "en")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("feed: %d %s", resp.StatusCode, body)
	}
	f := decodeAs[feedResponse](t, body)
	if f.Contract != 1 || f.App != clientID || f.Date != testToday.String() {
		t.Errorf("feed head: %+v", f)
	}
	kinds := map[string]int{}
	for i, it := range f.Items {
		kind := strings.SplitN(it.ID, ":", 2)[0]
		kinds[kind]++
		want := "http://lending.example.test/loans/"
		if kind == "inspection" || kind == "calibration" || kind == "warranty" {
			want = "http://lending.example.test/equipment/"
		}
		if !strings.HasPrefix(it.URL, want) {
			t.Errorf("item %s: url %q", it.ID, it.URL)
		}
		if i > 0 && it.Time < f.Items[i-1].Time {
			t.Error("items are not in time order")
		}
		at, err := time.Parse(time.RFC3339, it.Time)
		if err != nil || at.After(testNow) && it.Kind == "activity" {
			t.Errorf("item %s: time %q", it.ID, it.Time)
		}
		if strings.Contains(it.Title+it.Detail, "@") {
			t.Errorf("item %s shows an email address", it.ID)
		}
	}
	// One demo loan is due today, one item was checked out and one returned earlier today, and the laser level is due
	// for calibration today.
	if kinds["due"] != 1 || kinds["checkout"] != 1 || kinds["return"] != 1 || kinds["calibration"] != 1 || len(kinds) != 4 {
		t.Errorf("items by kind: %v", kinds)
	}

	// Another day has only what is due then.
	_, body = suiteCall(e, http.MethodGet, "/api/suite/feed?date="+testToday.AddDays(1).String(), adminToken(t, p), nil)
	if f := decodeAs[feedResponse](t, body); len(f.Items) != 1 || f.Items[0].Kind != "agenda" || !f.Items[0].AllDay {
		t.Errorf("tomorrow: %+v", f.Items)
	}
	for _, q := range []string{"?date=2026-13-01", "?tz=Mars/Base"} {
		if resp, _ := suiteCall(e, http.MethodGet, "/api/suite/feed"+q, adminToken(t, p), nil); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: status %d", q, resp.StatusCode)
		}
	}
	if resp, _ := suiteCall(e, http.MethodGet, "/api/suite/feed", "", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("no token: status %d", resp.StatusCode)
	}
}

func TestSuiteAgenda(t *testing.T) {
	e, p := newSSOEnv(t, true)
	from, to := testToday.AddDays(-30), testToday.AddDays(30)
	resp, body := suiteCall(e, http.MethodGet, "/api/suite/agenda?from="+from.String()+"&to="+to.String(), staffToken(t, p), nil, "Accept-Language", "fi")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("agenda: %d %s", resp.StatusCode, body)
	}
	a := decodeAs[agendaResponse](t, body)
	open, _ := e.st.ListLoans(context.Background(), store.LoanFilter{OpenOnly: true, Today: testToday})
	if a.From != from.String() || a.To != to.String() || len(open) == 0 {
		t.Fatalf("agenda: %+v", a)
	}
	// The open loans, and the demo items' care dates in the 30 days on either side: the ladder's inspection 5 days
	// ago, the laser level's calibration today and the drill's warranty end in 20 days. The projector's inspection
	// (45 days) and the camera's warranty (200 days) are later.
	byKind := map[string]int{}
	for i, it := range a.Items {
		kind := strings.SplitN(it.ID, ":", 2)[0]
		byKind[kind]++
		title := map[string]string{"due": "Erääntyy", "inspection": "Tarkastus erääntyy", "calibration": "Kalibrointi erääntyy",
			"warranty": "Takuu päättyy"}[kind]
		if title == "" || !it.AllDay || it.Kind != "agenda" || !strings.HasPrefix(it.Title, title) {
			t.Errorf("item %+v", it)
		}
		if i > 0 && it.Time < a.Items[i-1].Time {
			t.Error("items are not in time order")
		}
	}
	if byKind["due"] != len(open) || byKind["inspection"] != 1 || byKind["calibration"] != 1 || byKind["warranty"] != 1 || len(byKind) != 4 {
		t.Errorf("items by kind %v for %d open loans", byKind, len(open))
	}
	// A retired item's dates are left out.
	ladder, err := e.st.EquipmentByTag(context.Background(), "DEMO-TL-03")
	if err != nil {
		t.Fatal(err)
	}
	in := store.InputOf(ladder)
	in.Status = domain.StatusRetired
	if _, err := e.st.UpdateEquipment(context.Background(), ladder.ID, ladder.Version, in, store.SystemActor); err != nil {
		t.Fatal(err)
	}
	_, body = suiteCall(e, http.MethodGet, "/api/suite/agenda?from="+from.String()+"&to="+to.String(), staffToken(t, p), nil)
	for _, it := range decodeAs[agendaResponse](t, body).Items {
		if strings.HasPrefix(it.ID, "inspection:") {
			t.Errorf("retired item in the agenda: %+v", it)
		}
	}
	// The feed and the agenda give a loan the same ID.
	_, body = suiteCall(e, http.MethodGet, "/api/suite/feed", staffToken(t, p), nil)
	f := decodeAs[feedResponse](t, body)
	ids := map[string]bool{}
	for _, it := range a.Items {
		ids[it.ID] = true
	}
	for _, it := range f.Items {
		if it.Kind == "agenda" && !ids[it.ID] {
			t.Errorf("feed item %s not in the agenda", it.ID)
		}
	}
	for _, q := range []string{"", "?from=2026-12-01", "?from=2026-12-10&to=2026-12-01", "?from=2026-01-01&to=2026-12-31"} {
		if resp, _ := suiteCall(e, http.MethodGet, "/api/suite/agenda"+q, staffToken(t, p), nil); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%q: status %d", q, resp.StatusCode)
		}
	}
}

func TestSuiteDemo(t *testing.T) {
	e, p := newSSOEnv(t, true)
	ctx := context.Background()
	admin, staff := adminToken(t, p), staffToken(t, p)
	resp, body := suiteCall(e, http.MethodGet, "/api/suite/demo", staff, nil)
	if d := decodeAs[demoResponse](t, body); resp.StatusCode != http.StatusOK || !d.Demo.Present || d.Demo.Items == 0 {
		t.Fatalf("status: %d %+v", resp.StatusCode, d)
	}
	for _, m := range []string{http.MethodPost, http.MethodDelete} {
		if resp, _ := suiteCall(e, m, "/api/suite/demo", staff, nil); resp.StatusCode != http.StatusForbidden {
			t.Errorf("staff %s: status %d", m, resp.StatusCode)
		}
	}
	// Real records stay when demo data is removed and added again.
	item, borrower := e.realItem("REAL-1"), e.realBorrower("Real Borrower")
	if _, err := e.st.Checkout(ctx, store.CheckoutInput{EquipmentID: item.ID, BorrowerID: borrower.ID, DueDate: testToday.AddDays(3)}, store.SystemActor); err != nil {
		t.Fatal(err)
	}
	resp, body = suiteCall(e, http.MethodDelete, "/api/suite/demo", admin, nil)
	if d := decodeAs[demoResponse](t, body); resp.StatusCode != http.StatusOK || d.Demo.Present {
		t.Fatalf("delete: %d %+v", resp.StatusCode, d)
	}
	if items, _ := e.st.ListEquipment(ctx, store.EquipmentFilter{IncludeRetired: true}); len(items) != 1 || items[0].ID != item.ID || items[0].Loan == nil {
		t.Errorf("after removing demo data: %+v", items)
	}
	resp, body = suiteCall(e, http.MethodPost, "/api/suite/demo?tz=Europe/Helsinki", admin, nil, "Accept-Language", "fi")
	if d := decodeAs[demoResponse](t, body); resp.StatusCode != http.StatusOK || !d.Demo.Present {
		t.Fatalf("add: %d %+v", resp.StatusCode, d)
	}
	if _, err := e.st.EquipmentByTag(ctx, "DEMO-LT-01"); err != nil {
		t.Error("demo data not added")
	}
	// Twice in a row replaces it.
	first, _ := e.st.DemoCount(ctx)
	suiteCall(e, http.MethodPost, "/api/suite/demo", admin, nil)
	if again, _ := e.st.DemoCount(ctx); again != first {
		t.Errorf("demo records %d, then %d", first, again)
	}
	// A real item with a demo asset tag blocks adding demo data.
	suiteCall(e, http.MethodDelete, "/api/suite/demo", admin, nil)
	e.realItem("DEMO-LT-01")
	if resp, _ := suiteCall(e, http.MethodPost, "/api/suite/demo", admin, nil); resp.StatusCode != http.StatusConflict {
		t.Errorf("tag conflict: status %d", resp.StatusCode)
	}
	// Demo changes make no webhook events and no reminder emails (see the reminders tests).
	if d, _ := e.st.DueWebhookDeliveries(ctx, 100); len(d) != 0 {
		t.Errorf("%d webhook deliveries", len(d))
	}
}

// fillSuiteData adds real records of every kind besides the demo data: settings, a category with its own loan
// period, items with and without a category, borrowers (one anonymised), open and returned loans, problem reports,
// an inventory count that marked an item missing and a reminder delivery.
func fillSuiteData(e *env) {
	e.t.Helper()
	ctx := context.Background()
	must := func(err error) {
		e.t.Helper()
		if err != nil {
			e.t.Fatal(err)
		}
	}
	admin := store.Actor{UserID: e.admin, Name: "admin"}
	must(e.st.SaveLending(ctx, store.Lending{OrgName: "Example Club", DefaultLoanDays: 10, ReminderBefore: []int{2, 0},
		ReminderOverdue: []int{1, 7}, RemindBorrowers: true, RemindStaff: false}))
	cat, err := e.st.SaveCategory(ctx, store.Category{Name: "Stage equipment", Description: "Lights\nand stands", LoanDays: 5}, admin)
	must(err)
	light, err := e.st.CreateEquipment(ctx, store.EquipmentInput{AssetTag: "ST-1", Name: "Spot light", CategoryID: cat, SerialNumber: "L-9",
		Location: "Stage store", Condition: domain.ConditionGood, Status: domain.StatusActive, Notes: "Two\nlines",
		ExternalRef: "https://inventory.old.example/items/7", InspectionDue: testToday.AddDays(40), WarrantyEnds: testToday.AddDays(-3)}, admin)
	must(err)
	stand, err := e.st.CreateEquipment(ctx, store.EquipmentInput{AssetTag: "ST-2", Name: "Stand", Condition: domain.ConditionFair,
		Status: domain.StatusMaintenance, CalibrationDue: testToday.AddDays(9)}, store.Actor{UserID: e.user, Name: "user"})
	must(err)
	_, _, _, err = e.st.ReportProblem(ctx, store.ProblemInput{EquipmentID: light.ID, Kind: domain.ProblemBroken, Note: "Flickers\nat full power",
		SourceApp: "handover-log", SourceTitle: "Morning handover", SourceURL: "https://handovers.old.example/handovers/5",
		IdempotencyKey: "handover-log:equipment-problem:p-1"}, store.Actor{UserID: e.user, Name: "user"})
	must(err)
	fixed, _, _, err := e.st.ReportProblem(ctx, store.ProblemInput{EquipmentID: stand.ID, Kind: domain.ProblemMissing}, admin)
	must(err)
	must(e.st.ResolveProblem(ctx, stand.ID, fixed.ID, admin))
	box, err := e.st.CreateEquipment(ctx, store.EquipmentInput{AssetTag: "ST-3", Name: "Cable box", Location: "Stage store",
		Condition: domain.ConditionGood, Status: domain.StatusActive}, admin)
	must(err)
	_, _, err = e.st.RecordInventory(ctx, store.InventoryInput{CountedAt: testNow.Add(-2 * time.Hour), Counter: "Stage crew",
		Location: "Stage store", Note: "Before the show", SourceApp: "stock-counter", Found: []string{light.ID, stand.ID},
		Missing: []string{box.ID}, Unknown: []string{"OLD-77"}, CallerKey: "test", IdempotencyKey: "count-1"}, admin)
	must(err)
	kim := e.realBorrower("Kim Example")
	gone := e.realBorrower("Gone Example")
	loan, err := e.st.Checkout(ctx, store.CheckoutInput{EquipmentID: light.ID, BorrowerID: gone.ID, DueDate: testToday.AddDays(2), Note: "Show",
		ExternalRef: "https://booking.old.example/b/3"}, admin)
	must(err)
	_, err = e.st.Return(ctx, loan.ID, domain.ConditionFair, "Bent clip", store.Actor{UserID: e.user, Name: "user"})
	must(err)
	must(e.st.AnonymizeBorrower(ctx, gone.ID, admin))
	open, err := e.st.Checkout(ctx, store.CheckoutInput{EquipmentID: light.ID, BorrowerID: kim.ID, DueDate: testToday}, store.Actor{UserID: e.user, Name: "user"})
	must(err)
	id, claimed, err := e.st.ClaimDelivery(ctx, open.ID, open.DueDate, 0, "kim.example@example.com")
	must(err)
	if !claimed {
		e.t.Fatal("delivery not claimed")
	}
	must(e.st.FinishDelivery(ctx, id, nil))
}

func exportDocument(e *env, token string) suiteExportDocument {
	e.t.Helper()
	resp, body := suiteCall(e, http.MethodGet, "/api/suite/export", token, nil)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" ||
		!strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		e.t.Fatalf("export: status %d: %s", resp.StatusCode, body)
	}
	return decodeAs[suiteExportDocument](e.t, body)
}

func importBody(t *testing.T, exportID string, document any, rewrites ...urlRewrite) []byte {
	t.Helper()
	raw, ok := document.([]byte)
	if !ok {
		var err error
		if raw, err = json.Marshal(document); err != nil {
			t.Fatal(err)
		}
	}
	body, err := json.Marshal(importRequest{Contract: 1, ExportID: exportID, Document: raw, URLRewrites: rewrites})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// normalized replaces user refs by email addresses and drops what differs between installations by design:
// the numbers of the reminder log and the import's own audit entry.
func normalized(t *testing.T, doc suiteExportDocument) store.SuiteData {
	t.Helper()
	emails := map[string]string{}
	for _, u := range doc.Users {
		emails[u.Ref] = strings.ToLower(u.Email)
	}
	ref := func(r *string) *string {
		if r == nil {
			return nil
		}
		e, ok := emails[*r]
		if !ok {
			t.Errorf("unknown user ref %q", *r)
		}
		return &e
	}
	var d store.SuiteData
	if err := json.Unmarshal([]byte(mustJSON(t, doc.Data)), &d); err != nil { // a copy: the caller's document stays as it is
		t.Fatal(err)
	}
	for i := range d.Equipment {
		d.Equipment[i].CreatedBy, d.Equipment[i].UpdatedBy = ref(d.Equipment[i].CreatedBy), ref(d.Equipment[i].UpdatedBy)
	}
	for i := range d.Loans {
		d.Loans[i].CheckedOutBy, d.Loans[i].ReturnedBy = ref(d.Loans[i].CheckedOutBy), ref(d.Loans[i].ReturnedBy)
	}
	for i := range d.Problems {
		d.Problems[i].ReportedBy, d.Problems[i].ResolvedBy = ref(d.Problems[i].ReportedBy), ref(d.Problems[i].ResolvedBy)
	}
	for i := range d.InventoryCounts {
		d.InventoryCounts[i].CreatedBy = ref(d.InventoryCounts[i].CreatedBy)
	}
	for i := range d.ReminderDeliveries {
		d.ReminderDeliveries[i].ID = 0
	}
	var events []store.SuiteAuditEvent
	for _, ev := range d.AuditEvents {
		if ev.Action == store.AuditImported && ev.EntityID == "suite" {
			continue
		}
		ev.User = ref(ev.User)
		events = append(events, ev)
	}
	d.AuditEvents = events
	return d
}

func TestSuiteExportAndImportRoundTrip(t *testing.T) {
	a, pa := newSSOEnv(t, true)
	fillSuiteData(a)
	doc := exportDocument(a, adminToken(t, pa))
	if doc.Format != "equipment-checkout-suite-export" || doc.FormatVersion != 1 || doc.Contract != 1 || doc.App != clientID {
		t.Fatalf("head: %+v", doc)
	}
	// Demo data stays out; everything else is in.
	for _, it := range doc.Data.Equipment {
		if strings.HasPrefix(it.AssetTag, "DEMO-") {
			t.Errorf("demo item %s exported", it.AssetTag)
		}
	}
	want := map[string]int{"categories": 1, "equipment": 3, "borrowers": 2, "loans": 2, "problems": 3, "inventoryCounts": 1, "reminderDeliveries": 1}
	for k, n := range want {
		if doc.Counts[k] != n {
			t.Errorf("%s: %d, want %d", k, doc.Counts[k], n)
		}
	}
	if doc.Counts["auditEvents"] == 0 || doc.Data.Settings.OrgName != "Example Club" || !slices.Equal(doc.Data.Settings.ReminderOverdue, []int{1, 7}) {
		t.Errorf("settings %+v, counts %v", doc.Data.Settings, doc.Counts)
	}
	raw, _ := json.Marshal(doc)
	for _, secret := range []string{"password", "oidc", "subject", "token", "secret"} {
		if strings.Contains(strings.ToLower(string(raw)), secret) {
			t.Errorf("the export contains %q", secret)
		}
	}
	// Staff users cannot export.
	if resp, _ := suiteCall(a, http.MethodGet, "/api/suite/export", staffToken(t, pa), nil); resp.StatusCode != http.StatusForbidden {
		t.Errorf("staff export: status %d", resp.StatusCode)
	}

	// A second installation with only demo data takes the import.
	b, pb := newSSOEnv(t, true)
	token := adminToken(t, pb)
	resp, body := suiteCall(b, http.MethodGet, "/api/suite/import", token, nil)
	st := decodeAs[importStatusResponse](t, body)
	if resp.StatusCode != http.StatusOK || !st.Empty || !st.Demo || st.ImportedFrom != nil {
		t.Fatalf("status before: %d %+v", resp.StatusCode, st)
	}
	resp, body = suiteCall(b, http.MethodPost, "/api/suite/import", token,
		importBody(t, "export-1", doc, urlRewrite{From: "https://inventory.old.example", To: "https://inventory.new.example"},
			urlRewrite{From: "https://handovers.old.example", To: "https://handovers.new.example"}))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("import: %d %s", resp.StatusCode, body)
	}
	res := decodeAs[importResponse](t, body)
	if res.Users.Matched != 2 || res.Users.Created != 0 || res.Imported["loans"] != 2 {
		t.Errorf("import result %+v", res)
	}
	_, body = suiteCall(b, http.MethodGet, "/api/suite/import", token, nil)
	if st := decodeAs[importStatusResponse](t, body); st.Empty || st.Demo || st.ImportedFrom == nil || *st.ImportedFrom != "export-1" {
		t.Errorf("status after: %+v", st)
	}

	// Exporting again gives the same data, with the rewritten links.
	again := exportDocument(b, token)
	got, wantData := normalized(t, again), normalized(t, doc)
	for i := range wantData.Equipment {
		wantData.Equipment[i].ExternalRef = strings.Replace(wantData.Equipment[i].ExternalRef, "inventory.old.example", "inventory.new.example", 1)
	}
	for i := range wantData.Problems {
		wantData.Problems[i].SourceURL = strings.Replace(wantData.Problems[i].SourceURL, "handovers.old.example", "handovers.new.example", 1)
	}
	if !strings.Contains(mustJSON(t, got.Problems), "https://handovers.new.example/handovers/5") ||
		!strings.Contains(mustJSON(t, got.Equipment), `"inspectionDue":"`+testToday.AddDays(40).String()+`"`) {
		t.Errorf("problems %s, equipment %s", mustJSON(t, got.Problems), mustJSON(t, got.Equipment))
	}
	// The inventory count keeps its lines, and the missing report its link to the count.
	if len(got.InventoryCounts) != 1 || len(got.InventoryCounts[0].Items) != 3 ||
		!strings.Contains(mustJSON(t, got.Problems), `"countId":"`+got.InventoryCounts[0].ID+`"`) {
		t.Errorf("inventory counts %s", mustJSON(t, got.InventoryCounts))
	}
	if g, w := mustJSON(t, got), mustJSON(t, wantData); g != w {
		t.Errorf("round trip differs:\n got %s\nwant %s", g, w)
	}

	// The imported register works: the open loan can be returned.
	open, _ := b.st.ListLoans(context.Background(), store.LoanFilter{OpenOnly: true, Today: testToday})
	if len(open) != 1 {
		t.Fatalf("%d open loans", len(open))
	}
	if _, err := b.st.Return(context.Background(), open[0].ID, "", "", store.SystemActor); err != nil {
		t.Error(err)
	}

	// A second import is refused: the register is no longer empty.
	resp, body = suiteCall(b, http.MethodPost, "/api/suite/import", token, importBody(t, "export-2", doc))
	if resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), "not_empty") {
		t.Errorf("second import: %d %s", resp.StatusCode, body)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSuiteImportCreatesMissingUsers(t *testing.T) {
	a, pa := newSSOEnv(t, true)
	fillSuiteData(a)
	doc := exportDocument(a, adminToken(t, pa))
	doc.Users = append(doc.Users, store.SuiteUser{Ref: "u999", Email: "former@example.com", Name: "Former Staff", Active: false,
		Prefs: store.SuiteUserPrefs{Language: "fi"}})
	doc.Data.Loans[0].CheckedOutBy = ptr("u999")

	b, pb := newSSOEnv(t, true)
	resp, body := suiteCall(b, http.MethodPost, "/api/suite/import", adminToken(t, pb), importBody(t, "export-1", doc))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("import: %d %s", resp.StatusCode, body)
	}
	if res := decodeAs[importResponse](t, body); res.Users.Created != 1 {
		t.Errorf("users %+v", res.Users)
	}
	u, err := b.st.UserByEmail(context.Background(), "former@example.com")
	if err != nil || u.Role != store.RoleUser || u.Active || u.HasPassword() || u.Language != "fi" {
		t.Errorf("created user %+v %v", u, err)
	}
}

func ptr[T any](v T) *T { return &v }

func TestSuiteImportValidation(t *testing.T) {
	a, pa := newSSOEnv(t, true)
	fillSuiteData(a)
	doc := exportDocument(a, adminToken(t, pa))
	b, pb := newSSOEnv(t, true)
	token := adminToken(t, pb)
	bad := func(change func(d *suiteExportDocument)) []byte {
		var d suiteExportDocument
		json.Unmarshal([]byte(mustJSON(t, doc)), &d)
		change(&d)
		return importBody(t, "x", d)
	}
	cases := map[string]struct {
		body   []byte
		status int
		code   string
	}{
		"not json":         {[]byte("{"), 400, "invalid_document"},
		"wrong contract":   {[]byte(`{"contract":2,"exportId":"x","document":{}}`), 400, "invalid_document"},
		"no export id":     {importBody(t, "", doc), 400, "invalid_document"},
		"other format":     {bad(func(d *suiteExportDocument) { d.Format = "document-expiry-tracker-suite-export" }), 400, "unsupported_format"},
		"newer version":    {bad(func(d *suiteExportDocument) { d.FormatVersion = 2 }), 400, "unsupported_format"},
		"bad asset tag":    {bad(func(d *suiteExportDocument) { d.Data.Equipment[0].AssetTag = "" }), 400, "invalid_document"},
		"unknown item":     {bad(func(d *suiteExportDocument) { d.Data.Loans[0].EquipmentID = "00000000-0000-4000-8000-000000000000" }), 400, "invalid_document"},
		"unknown user ref": {bad(func(d *suiteExportDocument) { d.Data.Loans[0].CheckedOutBy = ptr("u404") }), 400, "invalid_document"},
		"two open loans": {bad(func(d *suiteExportDocument) {
			for i := range d.Data.Loans {
				d.Data.Loans[i].ReturnedAt = nil
			}
		}), 400, "invalid_document"},
		"bad rewrite":      {importBody(t, "x", doc, urlRewrite{From: "ftp://a", To: "https://b"}), 400, "invalid_document"},
		"bad care date":    {bad(func(d *suiteExportDocument) { d.Data.Equipment[0].WarrantyEnds = ptr("2026-02-30") }), 400, "invalid_document"},
		"problem kind":     {bad(func(d *suiteExportDocument) { d.Data.Problems[0].Kind = "lost" }), 400, "invalid_document"},
		"problem item":     {bad(func(d *suiteExportDocument) { d.Data.Problems[0].EquipmentID = "00000000-0000-4000-8000-000000000000" }), 400, "invalid_document"},
		"problem source":   {bad(func(d *suiteExportDocument) { d.Data.Problems[0].SourceURL = "javascript:alert(1)" }), 400, "invalid_document"},
		"problem user ref": {bad(func(d *suiteExportDocument) { d.Data.Problems[0].ReportedBy = ptr("u404") }), 400, "invalid_document"},
		"problem count":    {bad(func(d *suiteExportDocument) { d.Data.Problems[0].CountID = ptr("00000000-0000-4000-8000-000000000000") }), 400, "invalid_document"},
		"count result":     {bad(func(d *suiteExportDocument) { d.Data.InventoryCounts[0].Items[0].Result = "lost" }), 400, "invalid_document"},
		"count user ref":   {bad(func(d *suiteExportDocument) { d.Data.InventoryCounts[0].CreatedBy = ptr("u404") }), 400, "invalid_document"},
		"count app":        {bad(func(d *suiteExportDocument) { d.Data.InventoryCounts[0].SourceApp = "Stock Counter" }), 400, "invalid_document"},
		"count time":       {bad(func(d *suiteExportDocument) { d.Data.InventoryCounts[0].CountedAt = "yesterday" }), 400, "invalid_document"},
	}
	for name, c := range cases {
		resp, body := suiteCall(b, http.MethodPost, "/api/suite/import", token, c.body)
		if resp.StatusCode != c.status || !strings.Contains(string(body), c.code) {
			t.Errorf("%s: %d %s", name, resp.StatusCode, body)
		}
	}
	// Nothing was stored, and the demo data is still there.
	if n, _ := b.st.DemoCount(context.Background()); n == 0 {
		t.Error("a failed import removed the demo data")
	}
	if items, _ := b.st.ListEquipment(context.Background(), store.EquipmentFilter{Q: "ST-"}); len(items) != 0 {
		t.Error("a failed import stored items")
	}
	if resp, _ := suiteCall(b, http.MethodPost, "/api/suite/import", staffToken(t, pb), importBody(t, "x", doc)); resp.StatusCode != http.StatusForbidden {
		t.Errorf("staff import: status %d", resp.StatusCode)
	}
}
