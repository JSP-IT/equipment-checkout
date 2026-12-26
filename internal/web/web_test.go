package web

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/auth"
	"github.com/JSP-IT/equipment-checkout/internal/demo"
	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/outbound"
	"github.com/JSP-IT/equipment-checkout/internal/store"
	"github.com/JSP-IT/equipment-checkout/internal/webhooks"
)

const testPassword = "correct horse battery"

var testNow = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

var testToday = domain.DateOf(testNow, time.UTC)

type env struct {
	t         *testing.T
	st        *store.Store
	srv       *Server
	ts        *httptest.Server
	admin     int64
	user      int64
	available string // a demo item that can be lent
	onLoan    string // a demo item that is out
	overdue   string // an overdue demo loan
	borrower  string // an active demo borrower
}

func newEnv(t *testing.T) *env { t.Helper(); return newEnvWith(t, nil) }

// newEnvWith is newEnv with a change to the server configuration.
func newEnvWith(t *testing.T, configure func(*Config)) *env {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	st.Now = func() time.Time { return testNow }
	ctx := context.Background()
	hash, err := auth.HashPassword(testPassword)
	if err != nil {
		t.Fatal(err)
	}
	add := func(email string, role store.Role, lang string) int64 {
		id, err := st.CreateUser(ctx, store.User{Email: email, Name: strings.Split(email, "@")[0], Role: role, Language: lang, Active: true, PasswordHash: hash})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	e := &env{t: t, st: st}
	e.admin = add("admin@example.com", store.RoleAdmin, "en")
	e.user = add("user@example.com", store.RoleUser, "fi")
	if _, err := st.ReplaceDemo(ctx, demo.Data("en", testNow, time.UTC), store.Actor{UserID: e.admin, Name: "admin"}); err != nil {
		t.Fatal(err)
	}
	items, err := st.ListEquipment(ctx, store.EquipmentFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		switch it.Availability() {
		case domain.Available:
			if e.available == "" {
				e.available = it.ID
			}
		case domain.AvailabilityOnLoan:
			if e.onLoan == "" {
				e.onLoan = it.ID
			}
		}
	}
	loans, err := st.ListLoans(ctx, store.LoanFilter{State: domain.LoanOverdue, Today: testToday})
	if err != nil || len(loans) == 0 {
		t.Fatalf("no overdue demo loan: %v", err)
	}
	e.overdue = loans[0].ID
	borrowers, err := st.ListBorrowers(ctx, store.BorrowerFilter{})
	if err != nil || len(borrowers) == 0 {
		t.Fatalf("no demo borrowers: %v", err)
	}
	e.borrower = borrowers[0].ID
	if e.available == "" || e.onLoan == "" {
		t.Fatal("demo data lacks an available item or an item on loan")
	}
	cfg := Config{Location: time.UTC, DefaultLang: "en", Version: "test", Out: outbound.New(false)}
	if configure != nil {
		configure(&cfg)
	}
	// The changes record their events from here on, as in production; the demo data above makes none.
	hooks := &webhooks.Publisher{Store: st, Source: webhooks.Source("test"), Location: time.UTC, Now: func() time.Time { return testNow }}
	hooks.Attach()
	srv, err := New(cfg, st, nil, nil, hooks, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	srv.Now = func() time.Time { return testNow }
	e.srv = srv
	e.ts = httptest.NewServer(srv.Handler())
	t.Cleanup(e.ts.Close)
	return e
}

// realItem and realBorrower add records that are not demo data: changes to them send webhook events.
func (e *env) realItem(tag string) store.Equipment {
	e.t.Helper()
	it, err := e.st.CreateEquipment(context.Background(), store.EquipmentInput{AssetTag: tag, Name: "Projector " + tag,
		Condition: domain.ConditionGood, Status: domain.StatusActive}, store.Actor{UserID: e.admin, Name: "admin"})
	if err != nil {
		e.t.Fatal(err)
	}
	return it
}

func (e *env) realBorrower(name string) store.Borrower {
	e.t.Helper()
	b, err := e.st.CreateBorrower(context.Background(), store.BorrowerInput{Name: name, Email: strings.ToLower(strings.ReplaceAll(name, " ", ".")) + "@example.com",
		Active: true}, store.Actor{UserID: e.admin, Name: "admin"})
	if err != nil {
		e.t.Fatal(err)
	}
	return b
}

type client struct {
	e    *env
	http *http.Client
	csrf string
}

func (e *env) anonymous() *client {
	jar, _ := cookiejar.New(nil)
	return &client{e: e, http: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

var csrfMeta = regexp.MustCompile(`<meta name="csrf-token" content="([^"]+)">`)

func (e *env) login(email string) *client {
	e.t.Helper()
	c := e.anonymous()
	resp := c.post("/login", url.Values{"email": {email}, "password": {testPassword}})
	if resp.StatusCode != http.StatusSeeOther {
		e.t.Fatalf("login %s: status %d", email, resp.StatusCode)
	}
	_, body := c.get("/account")
	m := csrfMeta.FindStringSubmatch(body)
	if m == nil {
		e.t.Fatal("no CSRF token on the page")
	}
	c.csrf = m[1]
	return c
}

func (c *client) do(req *http.Request) (*http.Response, string) {
	c.e.t.Helper()
	resp, err := c.http.Do(req)
	if err != nil {
		c.e.t.Error(err)
		return &http.Response{StatusCode: 0, Header: http.Header{}}, ""
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func (c *client) get(path string, headers ...string) (*http.Response, string) {
	req, _ := http.NewRequest(http.MethodGet, c.e.ts.URL+path, nil)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	return c.do(req)
}

func (c *client) postBody(path string, form url.Values) (*http.Response, string) {
	if c.csrf != "" && form.Get("csrf") == "" {
		form.Set("csrf", c.csrf)
	}
	req, _ := http.NewRequest(http.MethodPost, c.e.ts.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return c.do(req)
}

func (c *client) post(path string, form url.Values) *http.Response {
	resp, _ := c.postBody(path, form)
	return resp
}

// upload posts a file with a multipart form.
func (c *client) upload(path string, fields map[string]string, file string) (*http.Response, string) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, v := range fields {
		w.WriteField(k, v)
	}
	w.WriteField("csrf", c.csrf)
	fw, _ := w.CreateFormFile("file", "import.csv")
	fw.Write([]byte(file))
	w.Close()
	req, _ := http.NewRequest(http.MethodPost, c.e.ts.URL+path, &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	return c.do(req)
}

var leftoverKey = regexp.MustCompile(`>\s*(nav|field|equipment|loan|borrower|category|labels|import|tokens|webhooks|user|account|settings|state|availability|condition|itemstatus|role|error|notice|filter|dashboard|delivery|lang|login|common|export|step|col|audit|demo|sso|mail|problem|care|inventory|missing)\.[a-z_.]+\s*<`)

func checkPage(t *testing.T, path, body string) {
	t.Helper()
	if strings.Contains(body, "%!") {
		t.Errorf("%s: formatting error in output", path)
	}
	if m := leftoverKey.FindString(body); m != "" {
		t.Errorf("%s: untranslated message key %q", path, m)
	}
}

func TestEveryPageRendersInBothLanguages(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	cats, _ := e.st.Categories(ctx)
	webhook, err := e.st.CreateWebhookEndpoint(ctx, store.WebhookEndpoint{URL: "https://hooks.example.com/in", Secret: webhooks.NewSecret(),
		Events: []string{webhooks.LoanCheckedOut}, Active: true}, store.Actor{UserID: e.admin})
	if err != nil {
		t.Fatal(err)
	}
	tablet, err := e.st.EquipmentByTag(ctx, "DEMO-TB-02") // in maintenance, with a problem report and none resolved
	if err != nil {
		t.Fatal(err)
	}
	mics, err := e.st.EquipmentByTag(ctx, "DEMO-AV-03") // with a resolved problem report
	if err != nil {
		t.Fatal(err)
	}
	level, err := e.st.EquipmentByTag(ctx, "DEMO-TL-02") // marked missing by the demo inventory count
	if err != nil || !level.Missing {
		t.Fatalf("laser level: %v %+v", err, level)
	}
	counts, err := e.st.InventoryCounts(ctx, 10)
	if err != nil || len(counts) != 1 {
		t.Fatalf("demo inventory counts: %v %d", err, len(counts))
	}
	pages := []string{"/", "/equipment", "/equipment?availability=on_loan", "/equipment?q=camera", "/equipment?retired=1",
		"/equipment/" + tablet.ID, "/equipment/" + mics.ID, "/equipment/" + level.ID, "/equipment?missing=1",
		"/inventory", "/inventory/" + counts[0].ID, "/audit?entity=inventory",
		"/equipment/new", "/equipment/" + e.available, "/equipment/" + e.onLoan, "/equipment/" + e.onLoan + "/edit",
		"/loans", "/loans?state=overdue", "/loans?state=returned", "/loans/" + e.overdue,
		"/borrowers", "/borrowers/new", "/borrowers/" + e.borrower, "/borrowers/" + e.borrower + "/edit",
		"/categories", "/categories/new", "/categories/" + cats[0].ID + "/edit", "/labels", "/labels?category=" + cats[0].ID,
		"/import", "/import?kind=borrowers", "/audit", "/audit?entity=loan", "/users", "/users/new", "/settings",
		"/settings/webhooks", "/settings/webhooks/" + webhook, "/settings/api-tokens", "/account", "/find?q=DEMO-LT-01"}
	for _, lang := range []string{"en", "fi"} {
		c := e.login("admin@example.com")
		if resp := c.post("/account/language", url.Values{"lang": {lang}}); resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("language: %d", resp.StatusCode)
		}
		for _, p := range pages {
			resp, body := c.get(p)
			if resp.StatusCode != http.StatusOK {
				if resp.StatusCode != http.StatusSeeOther || p != "/find?q=DEMO-LT-01" {
					t.Errorf("%s %s: status %d", lang, p, resp.StatusCode)
				}
				continue
			}
			if !strings.Contains(body, `<html lang="`+lang+`">`) {
				t.Errorf("%s %s: wrong language", lang, p)
			}
			checkPage(t, lang+" "+p, body)
		}
	}
	for _, lang := range []string{"en", "fi"} {
		c := e.anonymous()
		c.post("/language", url.Values{"lang": {lang}})
		_, body := c.get("/login")
		if !strings.Contains(body, `<html lang="`+lang+`">`) {
			t.Errorf("login page not in %s", lang)
		}
		checkPage(t, "login "+lang, body)
	}
}

func TestSignInRequiredAndNextIsLocal(t *testing.T) {
	e := newEnv(t)
	c := e.anonymous()
	resp, _ := c.get("/loans?state=overdue")
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/login?next=%2Floans%3Fstate%3Doverdue" {
		t.Fatalf("redirect: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp, _ = c.get("/equipment", "HX-Request", "true")
	if resp.StatusCode != http.StatusUnauthorized || resp.Header.Get("HX-Redirect") == "" {
		t.Errorf("htmx request without session: %d", resp.StatusCode)
	}
	for _, next := range []string{"//evil.example", "https://evil.example", "/\\evil.example", "/\t/evil.example"} {
		resp := c.post("/login", url.Values{"email": {"admin@example.com"}, "password": {testPassword}, "next": {next}})
		if loc := resp.Header.Get("Location"); loc != "/" {
			t.Errorf("next %q: redirected to %q", next, loc)
		}
		c = e.anonymous()
	}
	resp = c.post("/login", url.Values{"email": {"admin@example.com"}, "password": {testPassword}, "next": {"/loans"}})
	if loc := resp.Header.Get("Location"); loc != "/loans" {
		t.Errorf("local next: %q", loc)
	}
}

func TestLoginFailuresAreThrottled(t *testing.T) {
	e := newEnv(t)
	c := e.anonymous()
	resp, _ := c.postBody("/login", url.Values{"email": {"nobody@example.com"}, "password": {"wrong password!"}})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("unknown user: %d", resp.StatusCode)
	}
	for i := 0; i < 4; i++ {
		if resp := c.post("/login", url.Values{"email": {"admin@example.com"}, "password": {"wrong password!"}}); resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d", i, resp.StatusCode)
		}
	}
	if resp := c.post("/login", url.Values{"email": {"admin@example.com"}, "password": {testPassword}}); resp.StatusCode != http.StatusTooManyRequests {
		t.Errorf("after 5 failures: %d", resp.StatusCode)
	}
}

func TestCSRFAndOrigin(t *testing.T) {
	e := newEnv(t)
	c := e.login("admin@example.com")
	settings := url.Values{"org_name": {"Example Club"}, "default_loan_days": {"14"}, "reminder_before": {"1"}, "reminder_overdue": {"1, 7"}}
	form := url.Values{"csrf": {"wrong"}}
	for k, v := range settings {
		form[k] = v
	}
	if resp := c.post("/settings", form); resp.StatusCode != http.StatusForbidden {
		t.Errorf("wrong token: %d", resp.StatusCode)
	}
	req, _ := http.NewRequest(http.MethodPost, e.ts.URL+"/settings", strings.NewReader(settings.Encode()+"&csrf="+url.QueryEscape(c.csrf)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://evil.example")
	if resp, _ := c.do(req); resp.StatusCode != http.StatusForbidden {
		t.Errorf("foreign origin: %d", resp.StatusCode)
	}
	req, _ = http.NewRequest(http.MethodPost, e.ts.URL+"/settings", strings.NewReader(settings.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-CSRF-Token", c.csrf)
	req.Header.Set("HX-Request", "true")
	if resp, body := c.do(req); resp.StatusCode != http.StatusNoContent || !strings.HasPrefix(resp.Header.Get("HX-Redirect"), "/settings") {
		t.Errorf("htmx header: %d %q %s", resp.StatusCode, resp.Header.Get("HX-Redirect"), body)
	}
	if l := e.st.Lending(context.Background()); l.OrgName != "Example Club" || l.DefaultLoanDays != 14 {
		t.Errorf("settings %+v", l)
	}
}

func TestSecurityHeadersAndNoInlineCode(t *testing.T) {
	e := newEnv(t)
	c := e.login("admin@example.com")
	for _, p := range []string{"/equipment/" + e.onLoan, "/", "/labels"} {
		resp, body := c.get(p)
		csp := resp.Header.Get("Content-Security-Policy")
		if !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "unsafe") {
			t.Errorf("CSP %q", csp)
		}
		if resp.Header.Get("X-Frame-Options") != "DENY" || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Error("missing security headers")
		}
		for _, bad := range []string{"<script>", "style=", "onclick", "onsubmit", "javascript:"} {
			if strings.Contains(body, bad) {
				t.Errorf("%s contains %q", p, bad)
			}
		}
	}
}

func TestRoles(t *testing.T) {
	e := newEnv(t)
	u := e.login("user@example.com")
	// Staff users lend and keep borrowers, but do not change the register, users, settings or integrations.
	for _, p := range []string{"/equipment/new", "/equipment/" + e.available + "/edit", "/categories/new", "/users", "/settings",
		"/settings/webhooks", "/settings/api-tokens", "/import", "/audit", "/export/borrowers.csv", "/export/loans.csv"} {
		if resp, _ := u.get(p); resp.StatusCode != http.StatusForbidden {
			t.Errorf("user GET %s: %d", p, resp.StatusCode)
		}
	}
	for _, p := range []string{"/equipment", "/equipment/" + e.available + "/delete", "/categories", "/settings", "/users",
		"/borrowers/" + e.borrower + "/delete", "/settings/api-tokens"} {
		if resp := u.post(p, url.Values{"name": {"x"}}); resp.StatusCode != http.StatusForbidden {
			t.Errorf("user POST %s: %d", p, resp.StatusCode)
		}
	}
	for _, p := range []string{"/", "/equipment", "/loans", "/borrowers", "/borrowers/new", "/labels", "/export/equipment.csv"} {
		if resp, _ := u.get(p); resp.StatusCode != http.StatusOK {
			t.Errorf("user GET %s: %d", p, resp.StatusCode)
		}
	}
	// The navigation shows staff users only what they can use.
	_, body := u.get("/")
	if strings.Contains(body, `href="/users"`) || strings.Contains(body, `href="/settings"`) {
		t.Error("admin links shown to a staff user")
	}
}

func TestCheckoutReturnAndExtend(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	item, borrower := e.realItem("AV-100"), e.realBorrower("Test Borrower")
	u := e.login("user@example.com")

	// Validation: a due date in the past and a missing borrower.
	resp, body := u.postBody("/equipment/"+item.ID+"/checkout", url.Values{"due_date": {"2026-12-01"}})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("invalid checkout: %d", resp.StatusCode)
	}
	checkPage(t, "invalid checkout", body)

	due := testToday.AddDays(7)
	resp = u.post("/equipment/"+item.ID+"/checkout", url.Values{"borrower_id": {borrower.ID}, "due_date": {due.String()}, "note": {"for the spring fair"}})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/equipment/"+item.ID+"?notice=checked_out" {
		t.Fatalf("checkout: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	loans, _ := e.st.ListLoans(ctx, store.LoanFilter{EquipmentID: item.ID, Today: testToday})
	if len(loans) != 1 || loans[0].DueDate != due || loans[0].CheckoutNote != "for the spring fair" || loans[0].CheckedOutByID != e.user {
		t.Fatalf("loan %+v", loans)
	}
	loan := loans[0]

	// A second checkout of the same item is refused.
	other := e.realBorrower("Other Borrower")
	if resp := u.post("/equipment/"+item.ID+"/checkout", url.Values{"borrower_id": {other.ID}, "due_date": {due.String()}}); resp.StatusCode != http.StatusConflict {
		t.Errorf("second checkout: %d", resp.StatusCode)
	}

	// Extend: not before today, then a week more.
	if resp := u.post("/loans/"+loan.ID+"/extend", url.Values{"due_date": {"2026-12-08"}}); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("extend into the past: %d", resp.StatusCode)
	}
	later := due.AddDays(7)
	if resp := u.post("/loans/"+loan.ID+"/extend", url.Values{"due_date": {later.String()}}); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("extend: %d", resp.StatusCode)
	}
	if l, _ := e.st.LoanByID(ctx, loan.ID); l.DueDate != later {
		t.Errorf("due date %s", l.DueDate)
	}

	// Return with a condition; a second return is refused.
	if resp := u.post("/loans/"+loan.ID+"/return", url.Values{"condition": {"broken"}}); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("unknown condition: %d", resp.StatusCode)
	}
	if resp := u.post("/loans/"+loan.ID+"/return", url.Values{"condition": {"fair"}, "note": {"scratched lens cap"}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("return: %d", resp.StatusCode)
	}
	// A second press of the button only tells that the item is back already.
	if resp := u.post("/loans/"+loan.ID+"/return", url.Values{"condition": {"fair"}}); !strings.HasSuffix(resp.Header.Get("Location"), "notice=already_returned") {
		t.Errorf("second return: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	l, _ := e.st.LoanByID(ctx, loan.ID)
	it, _ := e.st.EquipmentByID(ctx, item.ID)
	if !l.Returned() || l.ReturnCondition != domain.ConditionFair || it.Condition != domain.ConditionFair || it.Availability() != domain.Available {
		t.Errorf("after return: %+v %+v", l, it)
	}
	// Extending a returned loan changes nothing.
	if resp := u.post("/loans/"+loan.ID+"/extend", url.Values{"due_date": {later.AddDays(1).String()}}); !strings.HasSuffix(resp.Header.Get("Location"), "notice=already_returned") {
		t.Errorf("extend returned loan: %d", resp.StatusCode)
	}
	if l, _ := e.st.LoanByID(ctx, loan.ID); l.DueDate != later {
		t.Errorf("a returned loan was extended to %s", l.DueDate)
	}

	// The item's page shows the history, and the audit trail has the changes.
	_, body = u.get("/equipment/" + item.ID)
	if !strings.Contains(body, "Test Borrower") {
		t.Error("history lacks the borrower")
	}
	events, _ := e.st.AuditEvents(ctx, store.AuditFilter{})
	actions := map[string]bool{}
	for _, ev := range events {
		actions[ev.Action] = true
	}
	for _, a := range []string{store.AuditLoanCheckedOut, store.AuditLoanExtended, store.AuditLoanReturned} {
		if !actions[a] {
			t.Errorf("audit lacks %s", a)
		}
	}
	// The changes were recorded as webhook events (no endpoint yet, so no deliveries).
	if n, _ := e.st.DueWebhookDeliveries(ctx, 50); len(n) != 0 {
		t.Errorf("deliveries without endpoints: %d", len(n))
	}
}

// TestConcurrentCheckoutOverHTTP presses the checkout button for one item from many sessions at once: exactly one
// loan is made, and everyone else gets a conflict.
func TestConcurrentCheckoutOverHTTP(t *testing.T) {
	e := newEnv(t)
	item := e.realItem("AV-200")
	const n = 12
	clients := make([]*client, n)
	borrowers := make([]string, n)
	for i := range clients {
		clients[i] = e.login("user@example.com")
		borrowers[i] = e.realBorrower("Borrower " + string(rune('A'+i))).ID
	}
	var wg sync.WaitGroup
	codes := make([]int, n)
	start := make(chan struct{})
	for i := range clients {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			codes[i] = clients[i].post("/equipment/"+item.ID+"/checkout", url.Values{"borrower_id": {borrowers[i]},
				"due_date": {testToday.AddDays(3).String()}}).StatusCode
		}(i)
	}
	close(start)
	wg.Wait()
	ok, conflict := 0, 0
	for _, c := range codes {
		switch c {
		case http.StatusSeeOther:
			ok++
		case http.StatusConflict:
			conflict++
		default:
			t.Errorf("status %d", c)
		}
	}
	if ok != 1 || conflict != n-1 {
		t.Errorf("%d checkouts, %d conflicts", ok, conflict)
	}
	loans, _ := e.st.ListLoans(context.Background(), store.LoanFilter{EquipmentID: item.ID, Today: testToday})
	if len(loans) != 1 {
		t.Errorf("%d loans", len(loans))
	}
}

func TestEquipmentRegister(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a := e.login("admin@example.com")
	cats, _ := e.st.Categories(ctx)
	form := url.Values{"asset_tag": {"AV-300"}, "name": {"Document camera"}, "category_id": {cats[0].ID}, "condition": {"new"},
		"status": {"active"}, "serial_number": {"SN-1"}, "location": {"Cabinet 2"}}
	resp := a.post("/equipment", form)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("create: %d", resp.StatusCode)
	}
	it, err := e.st.EquipmentByTag(ctx, "AV-300")
	if err != nil || it.Name != "Document camera" || it.CategoryID != cats[0].ID {
		t.Fatalf("created %+v %v", it, err)
	}
	// The asset tag is unique, without regard to case.
	form.Set("asset_tag", "av-300")
	if resp, body := a.postBody("/equipment", form); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("duplicate tag: %d", resp.StatusCode)
	} else {
		checkPage(t, "duplicate tag", body)
	}
	// An edit made from a page that someone else has changed since is refused.
	form.Set("asset_tag", "AV-300")
	form.Set("name", "Document camera HD")
	form.Set("version", "1")
	if resp := a.post("/equipment/"+it.ID, form); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("edit: %d", resp.StatusCode)
	}
	form.Set("name", "Document camera 4K")
	if resp := a.post("/equipment/"+it.ID, form); resp.StatusCode != http.StatusConflict {
		t.Errorf("stale edit: %d", resp.StatusCode)
	}
	// An item with loans cannot be deleted; retire it instead.
	if resp := a.post("/equipment/"+e.onLoan+"/delete", url.Values{}); !strings.HasSuffix(resp.Header.Get("Location"), "notice=has_loans") {
		t.Errorf("delete item with loans: %d", resp.StatusCode)
	}
	if resp := a.post("/equipment/"+it.ID+"/delete", url.Values{}); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("delete: %d", resp.StatusCode)
	}
	// Scanning a tag goes straight to the item.
	resp, _ = a.get("/find?q=demo-lt-01")
	if resp.StatusCode != http.StatusSeeOther || !strings.HasPrefix(resp.Header.Get("Location"), "/equipment/") {
		t.Errorf("find: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
}

func TestHTMXPartials(t *testing.T) {
	e := newEnv(t)
	c := e.login("admin@example.com")
	for _, p := range []string{"/equipment?q=DEMO", "/loans?state=overdue", "/borrowers?q=a"} {
		resp, body := c.get(p, "HX-Request", "true", "HX-Target", "results")
		if resp.StatusCode != http.StatusOK || strings.Contains(body, "<html") {
			t.Errorf("%s: %d, full page %v", p, resp.StatusCode, strings.Contains(body, "<html"))
		}
	}
}

func TestQRAndLabels(t *testing.T) {
	e := newEnvWith(t, func(c *Config) { c.BaseURL = "https://lending.example.com" })
	c := e.login("user@example.com")
	resp, body := c.get("/equipment/" + e.available + "/qr.svg")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/svg+xml" || !strings.HasPrefix(body, "<svg") {
		t.Errorf("QR: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	resp, body = c.get("/labels")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "/equipment/"+e.available+"/qr.svg") {
		t.Errorf("labels: %d", resp.StatusCode)
	}
}

func TestExports(t *testing.T) {
	e := newEnv(t)
	a := e.login("admin@example.com")
	resp, body := a.get("/export/equipment.csv")
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(body, bom) || !strings.Contains(body, "DEMO-LT-01") ||
		!strings.Contains(resp.Header.Get("Content-Disposition"), "attachment") {
		t.Errorf("equipment export: %d %q", resp.StatusCode, resp.Header.Get("Content-Disposition"))
	}
	if resp, body := a.get("/export/loans.csv"); resp.StatusCode != http.StatusOK || strings.Count(body, "\n") < 5 {
		t.Errorf("loans export: %d", resp.StatusCode)
	}
	if resp, body := a.get("/export/borrowers.csv"); resp.StatusCode != http.StatusOK || !strings.Contains(body, "@demo.invalid") {
		t.Errorf("borrowers export: %d", resp.StatusCode)
	}
	// In Finnish the separator is a semicolon.
	a.post("/account/language", url.Values{"lang": {"fi"}})
	if _, body := a.get("/export/equipment.csv"); !strings.Contains(strings.SplitN(body, "\n", 2)[0], ";") {
		t.Error("Finnish export does not use semicolons")
	}
}

func TestImportPreviewAndApply(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a := e.login("admin@example.com")
	file := "Asset tag,Name,Category,Condition,Status,Location\n" +
		"IMP-1,Tripod,New category,good,active,Shelf 1\n" +
		"IMP-2,Microphone,,new,,Shelf 2\n"
	resp, body := a.upload("/import", map[string]string{"kind": "equipment", "step": "preview"}, file)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("preview: %d", resp.StatusCode)
	}
	checkPage(t, "import preview", body)
	if _, err := e.st.EquipmentByTag(ctx, "IMP-1"); err == nil {
		t.Fatal("the preview stored data")
	}
	// Apply carries the previewed file in a hidden field.
	resp = a.post("/import", url.Values{"kind": {"equipment"}, "step": {"apply"}, "csv": {file}})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("apply: %d", resp.StatusCode)
	}
	it, err := e.st.EquipmentByTag(ctx, "IMP-1")
	if err != nil || it.CategoryName != "New category" || it.Location != "Shelf 1" {
		t.Errorf("imported %+v %v", it, err)
	}
	// A file with an error stores nothing.
	bad := "Asset tag,Name,Condition\nIMP-3,Cable,good\nIMP-4,,shiny\n"
	resp, body = a.upload("/import", map[string]string{"kind": "equipment", "step": "preview"}, bad)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("bad file: %d", resp.StatusCode)
	}
	checkPage(t, "import errors", body)
	if resp := a.post("/import", url.Values{"kind": {"equipment"}, "step": {"apply"}, "csv": {bad}}); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("bad apply: %d", resp.StatusCode)
	}
	if _, err := e.st.EquipmentByTag(ctx, "IMP-3"); err == nil {
		t.Error("a file with errors was partly imported")
	}
	// Finnish headers and semicolons, and borrowers.
	fi := bom + "Nimi;Viite;Ryhmä;Sähköposti\nImported Person;M-77;Team A;imported@example.com\n"
	if resp := a.post("/import", url.Values{"kind": {"borrowers"}, "step": {"apply"}, "csv": {fi}}); resp.StatusCode != http.StatusOK {
		t.Errorf("borrowers: %d", resp.StatusCode)
	}
	if b, err := e.st.BorrowerByReference(ctx, "M-77"); err != nil || b.Group != "Team A" || b.Email != "imported@example.com" {
		t.Errorf("borrower %+v %v", b, err)
	}
}

func TestBorrowerPrivacy(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	b := e.realBorrower("Private Person")
	a := e.login("admin@example.com")
	// A borrower with loans is anonymised, not deleted: the loan history stays.
	item := e.realItem("AV-400")
	if _, err := e.st.Checkout(ctx, store.CheckoutInput{EquipmentID: item.ID, BorrowerID: b.ID, DueDate: testToday.AddDays(2)}, store.SystemActor); err != nil {
		t.Fatal(err)
	}
	if resp := a.post("/borrowers/"+b.ID+"/anonymize", url.Values{}); !strings.HasSuffix(resp.Header.Get("Location"), "notice=open_loans") {
		t.Errorf("anonymise with an open loan: %d", resp.StatusCode)
	}
	loans, _ := e.st.ListLoans(ctx, store.LoanFilter{BorrowerID: b.ID, Today: testToday})
	if _, err := e.st.Return(ctx, loans[0].ID, domain.ConditionGood, "", store.SystemActor); err != nil {
		t.Fatal(err)
	}
	if resp := a.post("/borrowers/"+b.ID+"/delete", url.Values{}); !strings.HasSuffix(resp.Header.Get("Location"), "notice=has_loans") {
		t.Errorf("delete with history: %d", resp.StatusCode)
	}
	if resp := a.post("/borrowers/"+b.ID+"/anonymize", url.Values{}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("anonymise: %d", resp.StatusCode)
	}
	got, _ := e.st.BorrowerByID(ctx, b.ID)
	if !got.Anonymized || got.Email != "" || strings.Contains(got.Name, "Private") {
		t.Errorf("anonymised %+v", got)
	}
	// The audit trail never holds the personal data itself.
	events, _ := e.st.AuditEvents(ctx, store.AuditFilter{})
	for _, ev := range events {
		if strings.Contains(ev.Details, "private.person@example.com") || strings.Contains(ev.Details, "Private Person") {
			t.Errorf("audit event %s holds personal data: %s", ev.Action, ev.Details)
		}
	}
}

func TestUserAdministration(t *testing.T) {
	e := newEnv(t)
	a := e.login("admin@example.com")
	resp := a.post("/users", url.Values{"email": {"new@example.com"}, "name": {"New User"}, "role": {"user"}, "language": {"fi"},
		"active": {"on"}, "password": {testPassword}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("create user: %d", resp.StatusCode)
	}
	if resp := a.post("/users", url.Values{"email": {"new@example.com"}, "name": {"Again"}, "role": {"user"}, "language": {"fi"},
		"password": {"a long enough password"}}); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("duplicate email: %d", resp.StatusCode)
	}
	// The last administrator cannot be demoted.
	if resp := a.post("/users/"+itoa(e.admin), url.Values{"email": {"admin@example.com"}, "name": {"admin"}, "role": {"user"},
		"language": {"en"}, "active": {"on"}}); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("demote last admin: %d", resp.StatusCode)
	}
	e.login("new@example.com")
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// bom is the byte order mark that starts the CSV files, so that spreadsheets read them as UTF-8.
const bom = "\xef\xbb\xbf"

func TestAccountPasswordAndLogout(t *testing.T) {
	e := newEnv(t)
	c := e.login("user@example.com")
	if resp := c.post("/account/password", url.Values{"current": {"wrong"}, "new": {"another long password"}, "confirm": {"another long password"}}); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("wrong current password: %d", resp.StatusCode)
	}
	if resp := c.post("/account/password", url.Values{"current": {testPassword}, "new": {"another long password"}, "confirm": {"another long password"}}); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("change password: %d", resp.StatusCode)
	}
	if resp := c.post("/logout", url.Values{}); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("logout: %d", resp.StatusCode)
	}
	if resp, _ := c.get("/"); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("after logout: %d", resp.StatusCode)
	}
}

func TestHealthz(t *testing.T) {
	e := newEnv(t)
	resp, body := e.anonymous().get("/healthz")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "ok") {
		t.Errorf("healthz: %d %s", resp.StatusCode, body)
	}
}
