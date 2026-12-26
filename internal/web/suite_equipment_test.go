package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/store"
	"github.com/JSP-IT/equipment-checkout/internal/webhooks"
)

func TestSuiteEquipmentSearch(t *testing.T) {
	e, p := newSSOEnv(t, true)
	ctx := context.Background()
	staff := staffToken(t, p)
	e.realItem("CAM-10")
	exact := e.realItem("CAM-1")
	retired := e.realItem("CAM-2")
	in := store.InputOf(retired)
	in.Status = domain.StatusRetired
	if _, err := e.st.UpdateEquipment(ctx, retired.ID, retired.Version, in, store.SystemActor); err != nil {
		t.Fatal(err)
	}

	resp, body := suiteCall(e, http.MethodGet, "/api/suite/equipment?q=cam-1", staff, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("search: %d %s", resp.StatusCode, body)
	}
	got := decodeAs[suiteItemsResponse](t, body)
	if got.Contract != 1 || got.App != clientID || len(got.Items) != 2 || got.Items[0].ID != exact.ID {
		t.Fatalf("search: %+v", got)
	}
	first := got.Items[0]
	if first.AssetTag != "CAM-1" || first.Status != "active" || first.Availability != "available" || first.Category != nil ||
		first.URL != "http://lending.example.test/equipment/"+exact.ID {
		t.Errorf("item %+v", first)
	}
	// Retired items are left out; the limit applies; no query lists items.
	_, body = suiteCall(e, http.MethodGet, "/api/suite/equipment?q=CAM-2", staff, nil)
	if items := decodeAs[suiteItemsResponse](t, body).Items; len(items) != 0 {
		t.Errorf("retired item found: %+v", items)
	}
	_, body = suiteCall(e, http.MethodGet, "/api/suite/equipment?limit=3", staff, nil)
	if items := decodeAs[suiteItemsResponse](t, body).Items; len(items) != 3 {
		t.Errorf("%d items with limit 3", len(items))
	}
	_, body = suiteCall(e, http.MethodGet, "/api/suite/equipment?q=DEMO-AV-02", staff, nil)
	if items := decodeAs[suiteItemsResponse](t, body).Items; len(items) != 1 || items[0].Category == nil || items[0].AssetTag != "DEMO-AV-02" {
		t.Errorf("demo item: %+v", items)
	}

	// Bad parameters are a validation error of the standard.
	for _, q := range []string{"?limit=0", "?limit=51", "?limit=x", "?q=" + strings.Repeat("a", 101)} {
		resp, body := suiteCall(e, http.MethodGet, "/api/suite/equipment"+q, staff, nil)
		if resp.StatusCode != http.StatusBadRequest || suiteError(t, body) != "validation" {
			t.Errorf("%s: %d %s", q, resp.StatusCode, body)
		}
		checkStandardError(t, body)
	}
	// Only a person's access token: no token, an API token or a bad token are refused.
	if resp, _ := suiteCall(e, http.MethodGet, "/api/suite/equipment", "", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("no token: %d", resp.StatusCode)
	}
	apiToken := e.apiToken(store.AccessWrite).token
	if resp, body := suiteCall(e, http.MethodGet, "/api/suite/equipment", apiToken, nil); resp.StatusCode != http.StatusUnauthorized ||
		suiteError(t, body) != "invalid_token" {
		t.Errorf("API token: %d %s", resp.StatusCode, body)
	}
	if resp, _ := suiteCall(e, http.MethodGet, "/api/suite/equipment", "not-a-token", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("bad token: %d", resp.StatusCode)
	}
}

func TestSuiteEquipmentNeedsSingleSignOn(t *testing.T) {
	e := newEnv(t)
	token := e.apiToken(store.AccessWrite).token
	for _, c := range []struct{ method, path string }{{http.MethodGet, "/api/suite/equipment"},
		{http.MethodPost, "/api/suite/equipment/" + e.available + "/problems"}} {
		resp, body := suiteCall(e, c.method, c.path, token, []byte(`{"kind":"broken"}`))
		if resp.StatusCode != http.StatusNotFound || suiteError(t, body) != "not_found" {
			t.Errorf("%s %s: %d %s", c.method, c.path, resp.StatusCode, body)
		}
	}
}

func TestSuiteReportProblem(t *testing.T) {
	e, p := newSSOEnv(t, true)
	ctx := context.Background()
	item := e.realItem("HL-1")
	endpoint, err := e.st.CreateWebhookEndpoint(ctx, store.WebhookEndpoint{URL: "https://hooks.example.com/in", Secret: webhooks.NewSecret(),
		Events: webhooks.Types, Active: true}, store.SystemActor)
	if err != nil {
		t.Fatal(err)
	}
	staff := staffToken(t, p)
	path := "/api/suite/equipment/" + item.ID + "/problems"
	body := []byte(`{"kind":"broken","note":"The lamp\nflickers.","maintenance":true,"source":{"app":"handover-log",` +
		`"title":"Evening shift handover","url":"https://handovers.example.com/handovers/7"}}`)
	key := "handover-log:equipment-problem:5f0c1a"

	resp, out := suiteCall(e, http.MethodPost, path, staff, body, "Idempotency-Key", key)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("report: %d %s", resp.StatusCode, out)
	}
	got := decodeAs[suiteProblemResponse](t, out)
	if got.Contract != 1 || got.App != clientID || got.Problem.Kind != "broken" || got.Problem.ID == "" ||
		got.Problem.URL != "http://lending.example.test/equipment/"+item.ID+"#problem-"+got.Problem.ID ||
		got.Problem.Item.ID != item.ID || got.Problem.Item.Status != "maintenance" || got.Problem.Item.Availability != "maintenance" {
		t.Fatalf("report: %+v", got)
	}
	// The report took the item out of use, by the person, and the change sent its webhook event.
	it, _ := e.st.EquipmentByID(ctx, item.ID)
	problems, _ := e.st.Problems(ctx, item.ID)
	if it.Status != domain.StatusMaintenance || len(problems) != 1 || problems[0].ReportedBy == 0 || !problems[0].Maintenance ||
		problems[0].SourceURL != "https://handovers.example.com/handovers/7" || problems[0].Note != "The lamp\nflickers." {
		t.Errorf("item %s, problems %+v", it.Status, problems)
	}
	deliveries, _ := e.st.WebhookDeliveries(ctx, endpoint, 50)
	var types []string
	for _, d := range deliveries {
		var ev webhooks.Event
		json.Unmarshal(d.Payload, &ev)
		types = append(types, ev.Type)
	}
	if strings.Join(types, ",") != webhooks.EquipmentUpdated {
		t.Errorf("events %v", types)
	}

	// A retry with the key gets the same answer; the key with another body is refused.
	resp2, out2 := suiteCall(e, http.MethodPost, path, staff, body, "Idempotency-Key", key)
	if resp2.StatusCode != http.StatusCreated || resp2.Header.Get("Idempotent-Replayed") != "true" || string(out2) != string(out) {
		t.Errorf("retry: %d %s", resp2.StatusCode, out2)
	}
	resp, out = suiteCall(e, http.MethodPost, path, staff, []byte(`{"kind":"missing"}`), "Idempotency-Key", key)
	if resp.StatusCode != http.StatusUnprocessableEntity || suiteError(t, out) != "idempotency_key_reused" {
		t.Errorf("reused key: %d %s", resp.StatusCode, out)
	}
	// The item remembers the key too: another person sending it gets the report that is there (200).
	resp, out = suiteCall(e, http.MethodPost, path, adminToken(t, p), body, "Idempotency-Key", key)
	if resp.StatusCode != http.StatusOK || decodeAs[suiteProblemResponse](t, out).Problem.ID != got.Problem.ID {
		t.Errorf("same key, other person: %d %s", resp.StatusCode, out)
	}
	if problems, _ := e.st.Problems(ctx, item.ID); len(problems) != 1 {
		t.Errorf("%d problems after retries", len(problems))
	}
	// Without source and maintenance it is a plain report; an item already out of use stays so.
	resp, out = suiteCall(e, http.MethodPost, path, staff, []byte(`{"kind":"missing"}`))
	if resp.StatusCode != http.StatusCreated {
		t.Errorf("plain report: %d %s", resp.StatusCode, out)
	}

	// Errors.
	cases := map[string]struct {
		path   string
		body   string
		token  string
		status int
		code   string
	}{
		"no kind":      {path, `{}`, staff, 400, "validation"},
		"unknown kind": {path, `{"kind":"lost"}`, staff, 400, "validation"},
		"long note":    {path, `{"kind":"broken","note":"` + strings.Repeat("a", 1001) + `"}`, staff, 400, "validation"},
		"bad source":   {path, `{"kind":"broken","source":{"app":"Handover Log","title":"","url":"javascript:alert(1)"}}`, staff, 400, "validation"},
		"not json":     {path, `{`, staff, 400, "invalid_json"},
		"unknown item": {"/api/suite/equipment/00000000-0000-4000-8000-000000000000/problems", `{"kind":"broken"}`, staff, 404, "not_found"},
		"bad item id":  {"/api/suite/equipment/x/problems", `{"kind":"broken"}`, staff, 404, "not_found"},
		"no token":     {path, `{"kind":"broken"}`, "", 401, "unauthorized"},
		"API token":    {path, `{"kind":"broken"}`, e.apiToken(store.AccessWrite).token, 401, "invalid_token"},
	}
	for name, c := range cases {
		resp, out := suiteCall(e, http.MethodPost, c.path, c.token, []byte(c.body))
		if resp.StatusCode != c.status || suiteError(t, out) != c.code {
			t.Errorf("%s: %d %s", name, resp.StatusCode, out)
			continue
		}
		checkStandardError(t, out)
	}
	resp, out = suiteCall(e, http.MethodPost, path, staff, []byte(`{"kind":"broken","source":{"app":"x","title":"","url":"ftp://a"}}`))
	var prob problem
	json.Unmarshal(out, &prob)
	paths := []string{}
	for _, is := range prob.Issues {
		paths = append(paths, is.Path)
	}
	if strings.Join(paths, ",") != "source.title,source.url" {
		t.Errorf("issues %s", out)
	}
	// A retired item takes no reports.
	retired := e.realItem("HL-2")
	in := store.InputOf(retired)
	in.Status = domain.StatusRetired
	if _, err := e.st.UpdateEquipment(ctx, retired.ID, retired.Version, in, store.SystemActor); err != nil {
		t.Fatal(err)
	}
	if resp, out := suiteCall(e, http.MethodPost, "/api/suite/equipment/"+retired.ID+"/problems", staff, []byte(`{"kind":"broken"}`)); resp.StatusCode != http.StatusNotFound {
		t.Errorf("retired item: %d %s", resp.StatusCode, out)
	}
}

func suiteError(t *testing.T, body []byte) string {
	t.Helper()
	var p struct {
		Error string `json:"error"`
	}
	json.Unmarshal(body, &p)
	return p.Error
}

// checkStandardError validates an error answer against the standard's error schema.
func checkStandardError(t *testing.T, body []byte) {
	t.Helper()
	var v any
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	if err := standardErrorSchema(t).Validate(v); err != nil {
		t.Errorf("not the standard's error format: %v: %s", err, body)
	}
}

func TestProblemReportsOnTheItemPage(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	item := e.realItem("PR-1")
	page := "/equipment/" + item.ID
	u := e.login("user@example.com")

	// The page offers the form to people who lend; nothing is reported yet.
	_, body := u.get(page)
	if !strings.Contains(body, `action="/equipment/`+item.ID+`/problems"`) || !strings.Contains(body, i18nFi("problem.none")) {
		t.Fatal("no report form")
	}
	checkPage(t, "item with no problems", body)
	if resp, body := u.postBody(page+"/problems", url.Values{"kind": {"lost"}}); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("bad kind: %d", resp.StatusCode)
	} else {
		checkPage(t, "bad problem", body)
	}
	resp := u.post(page+"/problems", url.Values{"kind": {"broken"}, "note": {"Cracked\nlens"}, "maintenance": {"on"}})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != page+"?notice=problem_reported#problems" {
		t.Fatalf("report: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	it, _ := e.st.EquipmentByID(ctx, item.ID)
	problems, _ := e.st.Problems(ctx, item.ID)
	if it.Status != domain.StatusMaintenance || len(problems) != 1 || problems[0].Resolved() {
		t.Fatalf("item %s, problems %+v", it.Status, problems)
	}
	_, body = u.get(page)
	if !strings.Contains(body, `id="problem-`+problems[0].ID+`"`) || !strings.Contains(body, "Cracked\nlens") ||
		strings.Contains(body, "/problems/"+problems[0].ID+"/resolve") {
		t.Error("the report is not shown, or a user may resolve it")
	}
	checkPage(t, "item with a problem", body)
	// Only administrators resolve reports.
	if resp := u.post(page+"/problems/"+problems[0].ID+"/resolve", url.Values{}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("user resolves: %d", resp.StatusCode)
	}
	a := e.login("admin@example.com")
	_, body = a.get(page)
	if !strings.Contains(body, "/problems/"+problems[0].ID+"/resolve") {
		t.Error("no resolve button for the administrator")
	}
	if resp := a.post(page+"/problems/"+problems[0].ID+"/resolve", url.Values{}); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("resolve: %d", resp.StatusCode)
	}
	if resp := a.post(page+"/problems/00000000-0000-4000-8000-000000000000/resolve", url.Values{}); resp.StatusCode != http.StatusNotFound {
		t.Errorf("resolve unknown: %d", resp.StatusCode)
	}
	if problems, _ := e.st.Problems(ctx, item.ID); !problems[0].Resolved() || problems[0].ResolvedActor != "admin" {
		t.Errorf("not resolved: %+v", problems[0])
	}
	// Resolving does not put the item back in use; that is an administrator's change of its status.
	if it, _ := e.st.EquipmentByID(ctx, item.ID); it.Status != domain.StatusMaintenance {
		t.Errorf("status %s after resolving", it.Status)
	}
	// The audit trail names both.
	events, _ := e.st.AuditEvents(ctx, store.AuditFilter{Entity: "equipment", EntityID: item.ID, Limit: 20})
	var actions []string
	for _, ev := range events {
		actions = append(actions, ev.Action)
	}
	if j := strings.Join(actions, ","); !strings.Contains(j, store.AuditProblemReported) || !strings.Contains(j, store.AuditProblemResolved) {
		t.Errorf("audit %v", actions)
	}
	// The demo tablet shows its report from Handover Log.
	tablet, _ := e.st.EquipmentByTag(ctx, "DEMO-TB-02")
	_, body = a.get("/equipment/" + tablet.ID)
	if !strings.Contains(body, "Handover Log") || !strings.Contains(body, "Evening shift handover") {
		t.Error("the demo report from Handover Log is not shown")
	}
	if err := e.st.SetLanguage(ctx, e.admin, "fi"); err != nil {
		t.Fatal(err)
	}
	if _, body = a.get("/equipment/" + tablet.ID); !strings.Contains(body, "Lähde Vuoronvaihto:") || strings.Contains(body, "Handover Log") {
		t.Error("the Finnish page has the English name of the other app")
	}
}

func TestCareDates(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a := e.login("admin@example.com")
	form := url.Values{"asset_tag": {"CARE-1"}, "name": {"Gas detector"}, "condition": {"good"}, "status": {"active"},
		"inspection_due": {testToday.AddDays(-1).String()}, "calibration_due": {"2026-13-01"}, "warranty_ends": {""}}
	if resp, body := a.postBody("/equipment", form); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("bad date: %d", resp.StatusCode)
	} else {
		checkPage(t, "bad care date", body)
	}
	form.Set("calibration_due", testToday.AddDays(10).String())
	if resp := a.post("/equipment", form); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("create: %d", resp.StatusCode)
	}
	it, err := e.st.EquipmentByTag(ctx, "CARE-1")
	if err != nil || it.InspectionDue.String() != testToday.AddDays(-1).String() || it.CalibrationDue.String() != testToday.AddDays(10).String() ||
		!it.WarrantyEnds.IsZero() {
		t.Fatalf("created %+v %v", it, err)
	}
	// The item page and the overview show the dates.
	_, body := a.get("/equipment/" + it.ID)
	if !strings.Contains(body, "Next inspection") || !strings.Contains(body, "tone-danger") {
		t.Error("the item page does not show the overdue inspection")
	}
	_, body = a.get("/")
	if !strings.Contains(body, "CARE-1 Gas detector") || !strings.Contains(body, "DEMO-TL-02") {
		t.Error("the overview does not list the care dates")
	}
	checkPage(t, "overview", body)

	// The API keeps the dates when a PATCH leaves them out, and clears one with null.
	w := e.apiToken(store.AccessWrite)
	var got webhooks.Equipment
	json.Unmarshal(w.expect(http.StatusOK, http.MethodPatch, "/api/v1/equipment/"+it.ID, map[string]any{"location": "Van"}), &got)
	if got.InspectionDue == nil || *got.InspectionDue != testToday.AddDays(-1).String() || got.WarrantyEnds != nil {
		t.Errorf("after PATCH: %+v", got)
	}
	json.Unmarshal(w.expect(http.StatusOK, http.MethodPatch, "/api/v1/equipment/"+it.ID, map[string]any{"inspectionDue": nil,
		"warrantyEnds": "2028-01-31"}), &got)
	if got.InspectionDue != nil || got.WarrantyEnds == nil || *got.WarrantyEnds != "2028-01-31" || got.CalibrationDue == nil {
		t.Errorf("after clearing: %+v", got)
	}
	resp, out := w.call(http.MethodPatch, "/api/v1/equipment/"+it.ID, map[string]any{"calibrationDue": "31.1.2028"})
	if resp.StatusCode != http.StatusUnprocessableEntity || problemCode(t, resp, out) != "validation" || !strings.Contains(string(out), "calibrationDue") {
		t.Errorf("bad API date: %d %s", resp.StatusCode, out)
	}

	// The CSV export has the dates, and an import with other columns keeps them.
	_, csv := a.get("/export/equipment.csv")
	if !strings.Contains(csv, "Calibration due") || !strings.Contains(csv, "2028-01-31") {
		t.Errorf("export: %s", strings.SplitN(csv, "\n", 2)[0])
	}
	file := "Asset tag,Name,Location\nCARE-1,Gas detector,Shelf 3\n"
	if resp := a.post("/import", url.Values{"kind": {"equipment"}, "step": {"apply"}, "csv": {file}}); resp.StatusCode != http.StatusOK {
		t.Fatalf("import: %d", resp.StatusCode)
	}
	it, _ = e.st.EquipmentByTag(ctx, "CARE-1")
	if it.Location != "Shelf 3" || it.WarrantyEnds.String() != "2028-01-31" || it.CalibrationDue.String() != testToday.AddDays(10).String() {
		t.Errorf("after import: %+v", it)
	}
	file = "Asset tag,Name,Warranty end\nCARE-1,Gas detector,31.1.2029\n"
	if resp, body := a.upload("/import", map[string]string{"kind": "equipment", "step": "preview"}, file); resp.StatusCode != http.StatusUnprocessableEntity ||
		!strings.Contains(body, "2026-12-31") {
		t.Errorf("bad import date: %d", resp.StatusCode)
	}
}
