package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/JSP-IT/equipment-checkout/api"
	"github.com/JSP-IT/equipment-checkout/internal/i18n"
	"github.com/JSP-IT/equipment-checkout/internal/store"
	"github.com/JSP-IT/equipment-checkout/internal/webhooks"
)

type apiClient struct {
	e     *env
	token string
}

func (e *env) apiToken(access string) apiClient {
	e.t.Helper()
	secret, _, err := e.st.CreateAPIToken(context.Background(), "test "+access, access, store.Actor{UserID: e.admin, Name: "admin"})
	if err != nil {
		e.t.Fatal(err)
	}
	return apiClient{e: e, token: secret}
}

// call sends a request; body is JSON-encoded unless it is a string. headers are name, value pairs.
func (c apiClient) call(method, path string, body any, headers ...string) (*http.Response, []byte) {
	c.e.t.Helper()
	var r io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		r = strings.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			c.e.t.Fatal(err)
		}
		r = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, c.e.ts.URL+path, r)
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.e.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp, out
}

func (c apiClient) expect(status int, method, path string, body any, headers ...string) []byte {
	c.e.t.Helper()
	resp, out := c.call(method, path, body, headers...)
	if resp.StatusCode != status {
		c.e.t.Fatalf("%s %s: status %d, want %d: %s", method, path, resp.StatusCode, status, out)
	}
	return out
}

var (
	errorSchemaOnce sync.Once
	errorSchema     *jsonschema.Schema
	errorSchemaErr  error
)

// standardErrorSchema is the interoperability standard's error format (docs/events/standard/error.schema.json).
func standardErrorSchema(t *testing.T) *jsonschema.Schema {
	t.Helper()
	errorSchemaOnce.Do(func() {
		c := jsonschema.NewCompiler()
		c.DefaultDraft(jsonschema.Draft2020)
		c.AssertFormat()
		errorSchema, errorSchemaErr = c.Compile(filepath.Join("..", "..", "docs", "events", "standard", "error.schema.json"))
	})
	if errorSchemaErr != nil {
		t.Fatal(errorSchemaErr)
	}
	return errorSchema
}

// problemCode checks an error answer and returns its error code: problem details with the members of the
// standard's error format, valid against its schema, with the code of version 0.1 next to it.
func problemCode(t *testing.T, resp *http.Response, body []byte) string {
	t.Helper()
	if ct := resp.Header.Get("Content-Type"); ct != "application/problem+json" {
		t.Errorf("problem content type %q", ct)
	}
	var p problem
	if err := json.Unmarshal(body, &p); err != nil || p.Status != resp.StatusCode || p.Type == "" || p.Title == "" {
		t.Errorf("problem %s: %v", body, err)
	}
	if want := legacyCodes[p.Error]; p.Message == "" || p.Code == "" || (want != "" && p.Code != want) || (want == "" && p.Code != p.Error) {
		t.Errorf("problem without message or code: %s", body)
	}
	if !slices.Contains(errorCodes, p.Error) {
		t.Errorf("error code %q is not in errorCodes", p.Error)
	}
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if err := standardErrorSchema(t).Validate(v); err != nil {
		t.Errorf("not the standard's error format: %v: %s", err, body)
	}
	return p.Error
}

func TestAPIAuthenticationAndAccess(t *testing.T) {
	e := newEnv(t)
	anon := apiClient{e: e}
	resp, body := anon.call(http.MethodGet, "/api/v1/equipment", nil)
	if resp.StatusCode != http.StatusUnauthorized || resp.Header.Get("WWW-Authenticate") == "" || problemCode(t, resp, body) != "unauthorized" {
		t.Errorf("no token: %d", resp.StatusCode)
	}
	for _, tok := range []string{"eqc_not-a-token", "eqc_" + strings.Repeat("x", 300), "some-jwt"} {
		resp, body := (apiClient{e: e, token: tok}).call(http.MethodGet, "/api/v1/equipment", nil)
		if resp.StatusCode != http.StatusUnauthorized || problemCode(t, resp, body) != "invalid_token" || resp.Header.Get("WWW-Authenticate") == "" {
			t.Errorf("token %.10s: %d", tok, resp.StatusCode)
		}
	}
	read := e.apiToken(store.AccessRead)
	for _, p := range []string{"/api/v1/equipment", "/api/v1/equipment/" + e.available, "/api/v1/availability", "/api/v1/categories", "/api/v1/loans"} {
		read.expect(http.StatusOK, http.MethodGet, p, nil)
	}
	// Read tokens see no borrowers and change nothing.
	for _, c := range []struct{ method, path string }{{"GET", "/api/v1/borrowers"}, {"GET", "/api/v1/borrowers/" + e.borrower},
		{"POST", "/api/v1/equipment"}, {"POST", "/api/v1/loans"}, {"POST", "/api/v1/loans/" + e.overdue + "/return"},
		{"PATCH", "/api/v1/equipment/" + e.available}, {"DELETE", "/api/v1/equipment/" + e.available}} {
		resp, body := read.call(c.method, c.path, map[string]any{})
		if resp.StatusCode != http.StatusForbidden || problemCode(t, resp, body) != "forbidden" {
			t.Errorf("read token %s %s: %d", c.method, c.path, resp.StatusCode)
		}
	}
	// A revoked token stops working.
	secret, tok, _ := e.st.CreateAPIToken(context.Background(), "old", store.AccessWrite, store.SystemActor)
	if err := e.st.RevokeAPIToken(context.Background(), tok.ID, store.SystemActor); err != nil {
		t.Fatal(err)
	}
	if resp, _ := (apiClient{e: e, token: secret}).call(http.MethodGet, "/api/v1/equipment", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("revoked token: %d", resp.StatusCode)
	}
	// Unknown endpoints answer problem details too.
	resp, body = read.call(http.MethodGet, "/api/v1/nothing", nil)
	if resp.StatusCode != http.StatusNotFound || problemCode(t, resp, body) != "not_found" {
		t.Errorf("unknown endpoint: %d", resp.StatusCode)
	}
}

func TestAPIWithSingleSignOn(t *testing.T) {
	e, p := newSSOEnv(t, true)
	staff := apiClient{e: e, token: staffToken(t, p)}
	admin := apiClient{e: e, token: adminToken(t, p)}
	staff.expect(http.StatusOK, http.MethodGet, "/api/v1/borrowers", nil)
	// Staff lend but do not change the register.
	resp, _ := staff.call(http.MethodPost, "/api/v1/equipment", map[string]any{"assetTag": "SSO-1", "name": "Tablet"})
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("staff creates equipment: %d", resp.StatusCode)
	}
	staff.expect(http.StatusCreated, http.MethodPost, "/api/v1/loans", map[string]any{"equipmentId": e.available, "borrowerId": e.borrower})
	admin.expect(http.StatusCreated, http.MethodPost, "/api/v1/equipment", map[string]any{"assetTag": "SSO-1", "name": "Tablet"})
}

func TestAPIEquipment(t *testing.T) {
	e := newEnv(t)
	w := e.apiToken(store.AccessWrite)
	cats, _ := e.st.Categories(context.Background())

	var created webhooks.Equipment
	json.Unmarshal(w.expect(http.StatusCreated, http.MethodPost, "/api/v1/equipment", map[string]any{"assetTag": "API-1", "name": "Laser measure",
		"categoryId": cats[0].ID, "externalRef": "inv:4711"}), &created)
	if created.ID == "" || created.Version != 1 || created.Availability != "available" || created.Condition != "good" || created.Category == nil {
		t.Fatalf("created %+v", created)
	}
	// Validation (422, with issues by field in the language asked for and errors in English as in version 0.1),
	// duplicates, unknown fields (ignored) and malformed JSON (400).
	resp, body := w.call(http.MethodPost, "/api/v1/equipment", map[string]any{"assetTag": "", "name": "", "condition": "shiny"}, "Accept-Language", "fi-FI, en;q=0.5")
	if resp.StatusCode != http.StatusUnprocessableEntity || problemCode(t, resp, body) != "validation" {
		t.Errorf("invalid: %d", resp.StatusCode)
	}
	var p problem
	json.Unmarshal(body, &p)
	if p.Code != "validation_failed" || p.Message != i18nFi("api.error.validation") || len(p.Issues) != 3 {
		t.Errorf("validation problem %s", body)
	}
	for i, f := range []string{"assetTag", "condition", "name"} {
		if p.Errors[f] == "" || p.Issues[i].Path != f || p.Issues[i].Message == p.Errors[f] {
			t.Errorf("%s: errors %v, issues %v", f, p.Errors, p.Issues)
		}
	}
	if resp, body := w.call(http.MethodPost, "/api/v1/equipment", map[string]any{"assetTag": "api-1", "name": "Copy"}); resp.StatusCode != http.StatusConflict ||
		problemCode(t, resp, body) != "asset_tag_taken" {
		t.Errorf("duplicate tag: %d", resp.StatusCode)
	}
	var extra webhooks.Equipment
	resp, body = w.call(http.MethodPost, "/api/v1/equipment", map[string]any{"assetTag": "API-2", "name": "X", "colour": "red",
		"future": map[string]any{"nested": []int{1}}})
	json.Unmarshal(body, &extra)
	if resp.StatusCode != http.StatusCreated || extra.AssetTag != "API-2" || resp.Header.Get("ETag") != `"1"` {
		t.Errorf("with unknown fields: %d %+v, ETag %q", resp.StatusCode, extra, resp.Header.Get("ETag"))
	}
	for _, bad := range []string{`{"assetTag": "API-3",`, `[1]`, `{"assetTag": 3}`, `{} {}`} {
		if resp, body := w.call(http.MethodPost, "/api/v1/equipment", bad); resp.StatusCode != http.StatusBadRequest || problemCode(t, resp, body) != "invalid_json" {
			t.Errorf("malformed %s: %d", bad, resp.StatusCode)
		}
	}

	// Items carry their version as an ETag: on GET and on the answers of writes.
	resp, _ = w.call(http.MethodGet, "/api/v1/equipment/"+created.ID, nil)
	if resp.Header.Get("ETag") != `"1"` {
		t.Errorf("GET ETag %q", resp.Header.Get("ETag"))
	}
	// PATCH changes only the given fields; a stale version is refused, in If-Match or in the body.
	var changed webhooks.Equipment
	resp, body = w.call(http.MethodPatch, "/api/v1/equipment/"+created.ID, map[string]any{"location": "Van 2"}, "If-Match", resp.Header.Get("ETag"))
	json.Unmarshal(body, &changed)
	if resp.StatusCode != http.StatusOK || changed.Location != "Van 2" || changed.Name != "Laser measure" || changed.Version != 2 ||
		changed.ExternalRef != "inv:4711" || resp.Header.Get("ETag") != `"2"` {
		t.Errorf("changed %d %+v, ETag %q", resp.StatusCode, changed, resp.Header.Get("ETag"))
	}
	for _, c := range []struct {
		body   map[string]any
		header []string
	}{{map[string]any{"name": "Old", "version": 1}, nil}, {map[string]any{"name": "Old"}, []string{"If-Match", `"1"`}},
		{map[string]any{"name": "Old"}, []string{"If-Match", `W/"1"`}}} {
		if resp, body := w.call(http.MethodPatch, "/api/v1/equipment/"+created.ID, c.body, c.header...); resp.StatusCode != http.StatusPreconditionFailed ||
			problemCode(t, resp, body) != "version_mismatch" {
			t.Errorf("stale version %v %v: %d", c.body, c.header, resp.StatusCode)
		}
	}
	if resp, _ := w.call(http.MethodPatch, "/api/v1/equipment/"+created.ID, map[string]any{"location": "Van 3"}, "If-Match", "*"); resp.StatusCode != http.StatusOK ||
		resp.Header.Get("ETag") != `"3"` {
		t.Errorf("If-Match *: %d %q", resp.StatusCode, resp.Header.Get("ETag"))
	}
	if resp, body := w.call(http.MethodPatch, "/api/v1/equipment/"+created.ID, map[string]any{}, "If-Match", `"three"`); resp.StatusCode != http.StatusBadRequest ||
		problemCode(t, resp, body) != "invalid_parameter" {
		t.Errorf("bad If-Match: %d", resp.StatusCode)
	}
	// Lists filter by external reference.
	var list page[webhooks.Equipment]
	json.Unmarshal(w.expect(http.StatusOK, http.MethodGet, "/api/v1/equipment?externalRef=inv:4711", nil), &list)
	if len(list.Items) != 1 || list.Items[0].ID != created.ID {
		t.Errorf("by external reference: %+v", list.Items)
	}
	// An item with loans cannot be deleted.
	if resp, body := w.call(http.MethodDelete, "/api/v1/equipment/"+e.onLoan, nil); resp.StatusCode != http.StatusConflict || problemCode(t, resp, body) != "has_loans" {
		t.Errorf("delete with loans: %d", resp.StatusCode)
	}
	w.expect(http.StatusNoContent, http.MethodDelete, "/api/v1/equipment/"+created.ID, nil)
	w.expect(http.StatusNotFound, http.MethodGet, "/api/v1/equipment/"+created.ID, nil)
	w.expect(http.StatusNotFound, http.MethodGet, "/api/v1/equipment/not-an-id", nil)
}

func TestAPIPaging(t *testing.T) {
	e := newEnv(t)
	r := e.apiToken(store.AccessRead)
	all, _ := e.st.ListEquipment(context.Background(), store.EquipmentFilter{IncludeRetired: true})
	// The cursor of the standard, and after, deprecated, page the same way.
	for _, param := range []string{"cursor", "after"} {
		seen := map[string]bool{}
		position := ""
		for pages := 0; ; pages++ {
			if pages > 10 {
				t.Fatal("paging does not end")
			}
			var p page[webhooks.Equipment]
			json.Unmarshal(r.expect(http.StatusOK, http.MethodGet, "/api/v1/equipment?limit=5&"+param+"="+url.QueryEscape(position), nil), &p)
			if len(p.Items) > 5 {
				t.Fatalf("%d items on a page", len(p.Items))
			}
			for _, it := range p.Items {
				if seen[it.ID] {
					t.Errorf("%s: %s twice", param, it.ID)
				}
				seen[it.ID] = true
			}
			if (p.NextCursor == nil) != (p.NextAfter == nil) {
				t.Fatalf("nextCursor %v, nextAfter %v", p.NextCursor, p.NextAfter)
			}
			if p.NextCursor == nil {
				break
			}
			if *p.NextCursor == *p.NextAfter {
				t.Error("the cursor is the ID itself")
			}
			position = *p.NextCursor
			if param == "after" {
				position = *p.NextAfter
			}
		}
		if len(seen) != len(all) {
			t.Errorf("%s: paged %d of %d items", param, len(seen), len(all))
		}
	}
	// The last page has nextCursor null; the categories are one page.
	raw := string(r.expect(http.StatusOK, http.MethodGet, "/api/v1/equipment?limit=500", nil))
	if !strings.Contains(raw, `"nextCursor":null`) || !strings.Contains(raw, `"nextAfter":null`) {
		t.Errorf("last page %.200s", raw)
	}
	if raw := string(r.expect(http.StatusOK, http.MethodGet, "/api/v1/categories", nil)); !strings.Contains(raw, `"nextCursor":null`) {
		t.Errorf("categories %.200s", raw)
	}
	first := all[0].ID
	for _, q := range []string{"limit=0", "limit=501", "after=x", "cursor=x", "cursor=" + first, "cursor=" + encodeCursor(first) + "&after=" + first,
		"availability=lost", "updatedSince=yesterday"} {
		resp, body := r.call(http.MethodGet, "/api/v1/equipment?"+q, nil)
		if resp.StatusCode != http.StatusBadRequest || problemCode(t, resp, body) != "invalid_parameter" {
			t.Errorf("%s: %d", q, resp.StatusCode)
		}
	}
	var avail availabilityResponse
	json.Unmarshal(r.expect(http.StatusOK, http.MethodGet, "/api/v1/availability", nil), &avail)
	if avail.Available == 0 || avail.OnLoan == 0 || avail.Overdue == 0 || avail.DueToday == 0 {
		t.Errorf("availability %+v", avail)
	}
}

func TestAPILoans(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	w := e.apiToken(store.AccessWrite)
	item := e.realItem("API-10")

	// Check out to a borrower given by reference: a new one is added, then reused.
	var loan webhooks.Loan
	json.Unmarshal(w.expect(http.StatusCreated, http.MethodPost, "/api/v1/loans", map[string]any{"equipmentId": item.ID,
		"borrower":    map[string]any{"name": "Booking Person", "reference": "BK-1", "email": "booking.person@example.com"},
		"externalRef": "booking:99"}), &loan)
	lending := e.st.Lending(ctx)
	if loan.State != "open" || loan.DueDate != testToday.AddDays(lending.DefaultLoanDays).String() || loan.ExternalRef != "booking:99" ||
		loan.Equipment.ID != item.ID || loan.Borrower.ID == "" {
		t.Fatalf("loan %+v", loan)
	}
	raw := string(w.expect(http.StatusOK, http.MethodGet, "/api/v1/loans/"+loan.ID, nil))
	if strings.Contains(raw, "Booking Person") || strings.Contains(raw, "@") {
		t.Errorf("a loan names its borrower only by ID: %s", raw)
	}
	resp, body := w.call(http.MethodPost, "/api/v1/loans", map[string]any{"equipmentId": item.ID, "borrower": map[string]any{"name": "X", "reference": "BK-1"}})
	if resp.StatusCode != http.StatusConflict || problemCode(t, resp, body) != "not_available" {
		t.Errorf("second checkout: %d", resp.StatusCode)
	}
	if b, _ := e.st.BorrowerByReference(ctx, "BK-1"); b.ID != loan.Borrower.ID || b.Name != "Booking Person" {
		t.Errorf("the reference was not reused: %+v", b)
	}
	// Borrowers in the API have no email address or notes.
	raw = string(w.expect(http.StatusOK, http.MethodGet, "/api/v1/borrowers/"+loan.Borrower.ID, nil))
	if strings.Contains(raw, "@") || strings.Contains(raw, "email") || !strings.Contains(raw, `"openLoans":1`) {
		t.Errorf("borrower %s", raw)
	}

	// Validation.
	for name, b := range map[string]map[string]any{
		"no item":          {"borrowerId": e.borrower},
		"both borrowers":   {"equipmentId": item.ID, "borrowerId": e.borrower, "borrower": map[string]any{"name": "Y"}},
		"past due date":    {"equipmentId": e.available, "borrowerId": e.borrower, "dueDate": "2026-01-01"},
		"unknown item":     {"equipmentId": "00000000-0000-4000-8000-000000000000", "borrowerId": e.borrower},
		"borrower no name": {"equipmentId": e.available, "borrower": map[string]any{"reference": "R"}},
	} {
		if resp, body := w.call(http.MethodPost, "/api/v1/loans", b); resp.StatusCode != http.StatusUnprocessableEntity || problemCode(t, resp, body) != "validation" {
			t.Errorf("%s: %d %s", name, resp.StatusCode, body)
		}
	}

	// Extend, return, and the answers after the return.
	var ext webhooks.Loan
	json.Unmarshal(w.expect(http.StatusOK, http.MethodPost, "/api/v1/loans/"+loan.ID+"/extend", map[string]any{"dueDate": testToday.AddDays(30).String()}), &ext)
	if ext.DueDate != testToday.AddDays(30).String() {
		t.Errorf("extended %+v", ext)
	}
	var ret webhooks.Loan
	json.Unmarshal(w.expect(http.StatusOK, http.MethodPost, "/api/v1/loans/"+loan.ID+"/return", map[string]any{"condition": "poor", "note": "Dent"}), &ret)
	if ret.State != "returned" || ret.ReturnedAt == nil || ret.ReturnCondition == nil || *ret.ReturnCondition != "poor" {
		t.Errorf("returned %+v", ret)
	}
	for path, b := range map[string]any{"/return": map[string]any{}, "/extend": map[string]any{"dueDate": testToday.AddDays(31).String()}} {
		resp, body := w.call(http.MethodPost, "/api/v1/loans/"+loan.ID+path, b)
		if resp.StatusCode != http.StatusConflict || problemCode(t, resp, body) != "already_returned" {
			t.Errorf("%s after return: %d", path, resp.StatusCode)
		}
	}
	// A return without a body is fine.
	var l2 webhooks.Loan
	json.Unmarshal(w.expect(http.StatusCreated, http.MethodPost, "/api/v1/loans", map[string]any{"equipmentId": item.ID, "borrowerId": loan.Borrower.ID,
		"dueDate": testToday.String()}), &l2)
	w.expect(http.StatusOK, http.MethodPost, "/api/v1/loans/"+l2.ID+"/return", nil)

	// Lists by state and by item.
	var overdue page[webhooks.Loan]
	json.Unmarshal(w.expect(http.StatusOK, http.MethodGet, "/api/v1/loans?state=overdue", nil), &overdue)
	if len(overdue.Items) == 0 {
		t.Error("no overdue loans")
	}
	for _, l := range overdue.Items {
		if l.State != "overdue" || l.DaysOverdue < 1 {
			t.Errorf("overdue list has %+v", l)
		}
	}
	var byItem page[webhooks.Loan]
	json.Unmarshal(w.expect(http.StatusOK, http.MethodGet, "/api/v1/loans?equipmentId="+item.ID, nil), &byItem)
	if len(byItem.Items) != 2 {
		t.Errorf("%d loans of the item", len(byItem.Items))
	}
	if resp, _ := w.call(http.MethodGet, "/api/v1/loans?state=lost", nil); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown state: %d", resp.StatusCode)
	}
}

func TestAPIIdempotency(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	w := e.apiToken(store.AccessWrite)
	item := e.realItem("API-20")
	body := map[string]any{"equipmentId": item.ID, "borrowerId": e.realBorrower("Idem Person").ID}

	resp1, first := w.call(http.MethodPost, "/api/v1/loans", body, "Idempotency-Key", "k-1")
	resp2, second := w.call(http.MethodPost, "/api/v1/loans", body, "Idempotency-Key", "k-1")
	if resp1.StatusCode != http.StatusCreated || resp2.StatusCode != http.StatusCreated || !bytes.Equal(first, second) ||
		resp2.Header.Get("Idempotent-Replayed") != "true" || resp1.Header.Get("Idempotent-Replayed") != "" {
		t.Fatalf("retry: %d %d %q", resp1.StatusCode, resp2.StatusCode, resp2.Header.Get("Idempotent-Replayed"))
	}
	if loans, _ := e.st.ListLoans(ctx, store.LoanFilter{EquipmentID: item.ID, Today: testToday}); len(loans) != 1 {
		t.Errorf("%d loans", len(loans))
	}
	// The same key for another request is an error; error answers are replayed too.
	resp, out := w.call(http.MethodPost, "/api/v1/loans", map[string]any{"equipmentId": e.available, "borrowerId": e.borrower}, "Idempotency-Key", "k-1")
	if resp.StatusCode != http.StatusUnprocessableEntity || problemCode(t, resp, out) != "idempotency_key_reused" {
		t.Errorf("reused key: %d", resp.StatusCode)
	}
	resp1, first = w.call(http.MethodPost, "/api/v1/loans", body, "Idempotency-Key", "k-2")
	resp2, second = w.call(http.MethodPost, "/api/v1/loans", body, "Idempotency-Key", "k-2")
	if resp1.StatusCode != http.StatusConflict || resp2.StatusCode != http.StatusConflict || !bytes.Equal(first, second) {
		t.Errorf("replayed conflict: %d %d", resp1.StatusCode, resp2.StatusCode)
	}
	// Keys belong to their caller: another token may use the same key.
	other := e.apiToken(store.AccessWrite)
	item2 := e.realItem("API-21")
	other.expect(http.StatusCreated, http.MethodPost, "/api/v1/loans", map[string]any{"equipmentId": item2.ID, "borrowerId": e.borrower}, "Idempotency-Key", "k-1")
	if resp, _ := w.call(http.MethodPost, "/api/v1/loans", body, "Idempotency-Key", strings.Repeat("k", 201)); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("long key: %d", resp.StatusCode)
	}

	// Concurrent retries with one key make one loan.
	item3 := e.realItem("API-22")
	b3 := map[string]any{"equipmentId": item3.ID, "borrowerId": e.borrower}
	var wg sync.WaitGroup
	bodies := make([][]byte, 8)
	for i := range bodies {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, bodies[i] = w.call(http.MethodPost, "/api/v1/loans", b3, "Idempotency-Key", "k-3")
		}(i)
	}
	wg.Wait()
	for i := range bodies {
		if !bytes.Equal(bodies[i], bodies[0]) {
			t.Errorf("answer %d differs: %s", i, bodies[i])
		}
	}
	if loans, _ := e.st.ListLoans(ctx, store.LoanFilter{EquipmentID: item3.ID, Today: testToday}); len(loans) != 1 {
		t.Errorf("%d loans from concurrent retries", len(loans))
	}

	// A replayed answer about an item carries the item's ETag too; another path with the same key is refused.
	item4 := e.realItem("API-23")
	resp1, first = w.call(http.MethodPatch, "/api/v1/equipment/"+item4.ID, map[string]any{"location": "Shelf"}, "Idempotency-Key", "k-4")
	resp2, second = w.call(http.MethodPatch, "/api/v1/equipment/"+item4.ID, map[string]any{"location": "Shelf"}, "Idempotency-Key", "k-4")
	if resp1.StatusCode != http.StatusOK || !bytes.Equal(first, second) || resp1.Header.Get("ETag") != `"2"` || resp2.Header.Get("ETag") != `"2"` ||
		resp2.Header.Get("Idempotent-Replayed") != "true" {
		t.Errorf("replayed PATCH: %d, ETags %q %q", resp1.StatusCode, resp1.Header.Get("ETag"), resp2.Header.Get("ETag"))
	}
	if it, _ := e.st.EquipmentByID(ctx, item4.ID); it.Version != 2 {
		t.Errorf("the PATCH was done again: version %d", it.Version)
	}
	resp, out = w.call(http.MethodPatch, "/api/v1/equipment/"+e.available, map[string]any{"location": "Shelf"}, "Idempotency-Key", "k-4")
	if resp.StatusCode != http.StatusUnprocessableEntity || problemCode(t, resp, out) != "idempotency_key_reused" {
		t.Errorf("the key on another path: %d", resp.StatusCode)
	}
}

// Messages follow Accept-Language; the codes never change with it.
func TestAPIErrorMessagesFollowTheLanguage(t *testing.T) {
	e := newEnv(t)
	anon := apiClient{e: e}
	for header, want := range map[string]string{"": "en", "fi": "fi", "fi-FI,fi;q=0.9": "fi", "sv-SE, en;q=0.5": "en", "de": "en"} {
		var headers []string
		if header != "" {
			headers = []string{"Accept-Language", header}
		}
		resp, body := anon.call(http.MethodGet, "/api/v1/equipment", nil, headers...)
		var p problem
		json.Unmarshal(body, &p)
		if problemCode(t, resp, body) != "unauthorized" || p.Message != i18n.For(want).T("api.error.unauthorized") {
			t.Errorf("%q: %s", header, body)
		}
	}
}

// Every error code has a message in both languages.
func TestAPIErrorCodesAreTranslated(t *testing.T) {
	en, fi := i18n.Keys("en"), i18n.Keys("fi")
	for _, code := range errorCodes {
		if en["api.error."+code] == "" || fi["api.error."+code] == "" || en["api.error."+code] == fi["api.error."+code] {
			t.Errorf("%s: en %q, fi %q", code, en["api.error."+code], fi["api.error."+code])
		}
	}
	for code := range legacyCodes {
		if !slices.Contains(errorCodes, code) {
			t.Errorf("legacy code of unknown %s", code)
		}
	}
	// Every code the handlers use is listed.
	src, err := os.ReadFile("api_v1.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`apiProblem\(http\.Status\w+, "([a-z_]+)"`).FindAllStringSubmatch(string(src), -1) {
		if !slices.Contains(errorCodes, m[1]) {
			t.Errorf("%s is not in errorCodes", m[1])
		}
	}
}

func i18nFi(key string) string { return i18n.For("fi").T(key) }

// TestConcurrentCheckoutOverAPI sends checkouts of one item with different keys at once: one wins.
func TestConcurrentCheckoutOverAPI(t *testing.T) {
	e := newEnv(t)
	w := e.apiToken(store.AccessWrite)
	item := e.realItem("API-30")
	var wg sync.WaitGroup
	codes := make([]int, 10)
	for i := range codes {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			resp, _ := w.call(http.MethodPost, "/api/v1/loans", map[string]any{"equipmentId": item.ID, "borrowerId": e.borrower})
			codes[i] = resp.StatusCode
		}(i)
	}
	wg.Wait()
	slices.Sort(codes)
	if codes[0] != http.StatusCreated || codes[1] != http.StatusConflict || codes[len(codes)-1] != http.StatusConflict {
		t.Errorf("statuses %v", codes)
	}
}

func TestAPIWritesSendWebhookEvents(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	endpoint, err := e.st.CreateWebhookEndpoint(ctx, store.WebhookEndpoint{URL: "https://hooks.example.com/in", Secret: webhooks.NewSecret(),
		Events: webhooks.Types, Active: true}, store.SystemActor)
	if err != nil {
		t.Fatal(err)
	}
	w := e.apiToken(store.AccessWrite)
	var it webhooks.Equipment
	json.Unmarshal(w.expect(http.StatusCreated, http.MethodPost, "/api/v1/equipment", map[string]any{"assetTag": "HOOK-1", "name": "Drill"}), &it)
	// A PATCH that changes nothing sends nothing.
	w.expect(http.StatusOK, http.MethodPatch, "/api/v1/equipment/"+it.ID, map[string]any{"name": "Drill"})
	var l webhooks.Loan
	json.Unmarshal(w.expect(http.StatusCreated, http.MethodPost, "/api/v1/loans", map[string]any{"equipmentId": it.ID, "borrowerId": e.realBorrower("Hook Person").ID}), &l)
	w.expect(http.StatusOK, http.MethodPost, "/api/v1/loans/"+l.ID+"/return", nil)
	// Demo records send nothing.
	w.expect(http.StatusCreated, http.MethodPost, "/api/v1/loans", map[string]any{"equipmentId": e.available, "borrowerId": e.borrower})

	deliveries, err := e.st.WebhookDeliveries(ctx, endpoint, 50)
	if err != nil {
		t.Fatal(err)
	}
	var types []string
	for _, d := range deliveries {
		var ev webhooks.Event
		if err := json.Unmarshal(d.Payload, &ev); err != nil {
			t.Fatal(err)
		}
		if ev.SpecVersion != "1.0" || ev.Source != webhooks.Source("test") || ev.ID == "" || ev.DataContentType != "application/json" {
			t.Errorf("event %+v", ev)
		}
		types = append(types, ev.Type)
	}
	slices.Sort(types)
	want := []string{webhooks.EquipmentCreated, webhooks.LoanCheckedOut, webhooks.LoanReturned}
	slices.Sort(want)
	if !slices.Equal(types, want) {
		t.Errorf("events %v, want %v", types, want)
	}
}

var routePattern = regexp.MustCompile(`mux\.Handle(?:Func)?\("(GET|POST|PATCH|DELETE|PUT) (/api/v1/[^"]*)"`)

// TestOpenAPIDocumentsEveryRoute keeps api/openapi.json and the routes in step: every route is documented, and
// every documented operation exists.
func TestOpenAPIDocumentsEveryRoute(t *testing.T) {
	src, err := os.ReadFile("api_v1.go")
	if err != nil {
		t.Fatal(err)
	}
	routes := map[string]bool{}
	for _, m := range routePattern.FindAllStringSubmatch(string(src), -1) {
		routes[strings.ToLower(m[1])+" "+m[2]] = true
	}
	if len(routes) < 15 {
		t.Fatalf("found only %d routes", len(routes))
	}
	var doc struct {
		OpenAPI string `json:"openapi"`
		Info    struct {
			Version string `json:"version"`
		} `json:"info"`
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(api.OpenAPI, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.OpenAPI != "3.1.0" {
		t.Errorf("openapi %q", doc.OpenAPI)
	}
	documented := map[string]bool{}
	for path, ops := range doc.Paths {
		for method := range ops {
			if method == "parameters" {
				continue
			}
			documented[method+" /api/v1"+path] = true
		}
	}
	for r := range routes {
		if !documented[r] {
			t.Errorf("route %s is not documented", r)
		}
	}
	for d := range documented {
		if !routes[d] {
			t.Errorf("documented %s does not exist", d)
		}
	}
	// The document is served as it is in the repository.
	e := newEnv(t)
	resp, body := (apiClient{e: e}).call(http.MethodGet, "/api/v1/openapi.json", nil)
	if resp.StatusCode != http.StatusOK || !bytes.Equal(body, api.OpenAPI) {
		t.Errorf("served document: %d", resp.StatusCode)
	}
}
