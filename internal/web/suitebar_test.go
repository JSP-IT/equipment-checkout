package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/outbound"
	"github.com/JSP-IT/equipment-checkout/internal/sso"
	"github.com/JSP-IT/equipment-checkout/internal/sso/ssotest"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

// fakeDashboard is the suite's dashboard: it records the calls and answers with the current handler.
type fakeDashboard struct {
	*httptest.Server
	mu     sync.Mutex
	calls  []string // method, path and Authorization of each call
	langs  []string
	answer func(w http.ResponseWriter, r *http.Request)
}

func newFakeDashboard(t *testing.T) *fakeDashboard {
	d := &fakeDashboard{}
	d.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		d.calls = append(d.calls, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		d.langs = append(d.langs, r.Header.Get("Accept-Language"))
		answer := d.answer
		d.mu.Unlock()
		if answer == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		answer(w, r)
	}))
	t.Cleanup(d.Close)
	return d
}

func (d *fakeDashboard) set(answer func(w http.ResponseWriter, r *http.Request)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.answer = answer
}

func (d *fakeDashboard) answerJSON(status int, body string) {
	d.set(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		w.Write([]byte(body))
	})
}

func (d *fakeDashboard) log() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.calls...)
}

const goodBar = `{"contract": 1, "unread": 3, "unreadText": "3 unread", "complete": true,
	"panelUrl": "http://suite.example.test/notifications",
	"messages": [{"id": 7, "severity": "warning", "text": "Service break on Saturday", "link": "https://status.example.com/", "ends": "2026-12-13T08:00:00Z"}]}`

// newBarEnv is a register with single sign-on, SUITE_URL and the dashboard's internal address.
func newBarEnv(t *testing.T, localLogin bool) (*env, *ssotest.Provider, *fakeDashboard) {
	t.Helper()
	p := ssotest.New(t)
	d := newFakeDashboard(t)
	e := newEnvWith(t, func(c *Config) {
		c.BaseURL = "http://lending.example.test"
		c.SSO = sso.New(sso.Config{Issuer: p.URL, ClientID: clientID, ClientSecret: "secret",
			RedirectURL: c.BaseURL + "/auth/oidc/callback"}, outbound.New(false))
		c.NoLocalLogin = !localLogin
		c.SuiteURL = "http://suite.example.test"
		c.SuiteInternalURL = d.URL + "/"
	})
	return e, p, d
}

// barSignIn signs a person in through single sign-on and reads the CSRF token.
func barSignIn(t *testing.T, e *env, p *ssotest.Provider, claims ssotest.Claims) *client {
	t.Helper()
	c, resp, _ := signIn(t, e, p, claims)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("sign-in: status %d", resp.StatusCode)
	}
	_, body := c.get("/account")
	m := csrfMeta.FindStringSubmatch(body)
	if m == nil {
		t.Fatal("no CSRF token")
	}
	c.csrf = m[1]
	return c
}

// sessionKey returns the stored form of the client's session token.
func (c *client) sessionKey() string {
	u, _ := url.Parse(c.e.ts.URL)
	for _, ck := range c.http.Jar.Cookies(u) {
		if ck.Name == sessionCookie {
			return store.HashToken(ck.Value)
		}
	}
	return ""
}

func (c *client) bar() (*http.Response, map[string]any, string) {
	c.e.t.Helper()
	resp, body := c.get("/suite-bar")
	var bar map[string]any
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal([]byte(body), &bar); err != nil {
			c.e.t.Fatalf("suite bar: %v", err)
		}
	}
	return resp, bar, body
}

func (c *client) dismiss(id string, withCSRF bool) *http.Response {
	req, _ := http.NewRequest(http.MethodPost, c.e.ts.URL+"/suite-bar/messages/"+id+"/dismiss", nil)
	if withCSRF {
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	resp, _ := c.do(req)
	return resp
}

func TestSuiteBarNeedsSuiteURLAndSingleSignOn(t *testing.T) {
	// Without single sign-on: no bell, and the endpoint has nothing.
	plain := newEnvWith(t, func(c *Config) { c.SuiteURL = "http://suite.example.test" })
	admin := plain.login("admin@example.com")
	if _, body := admin.get("/"); strings.Contains(body, "suite-bell") || strings.Contains(body, "suite-banners") ||
		!strings.Contains(body, "http://suite.example.test/") {
		t.Error("without single sign-on: a bell, or no link back to the suite")
	}
	if resp, _, _ := admin.bar(); resp.StatusCode != http.StatusNoContent || resp.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("without single sign-on: status %d", resp.StatusCode)
	}

	// With single sign-on but without SUITE_URL: no bell either.
	p := ssotest.New(t)
	noSuite := newEnvWith(t, func(c *Config) {
		c.BaseURL = "http://lending.example.test"
		c.SSO = sso.New(sso.Config{Issuer: p.URL, ClientID: clientID, ClientSecret: "secret", RedirectURL: c.BaseURL + "/auth/oidc/callback"}, outbound.New(false))
	})
	c := barSignIn(t, noSuite, p, ssotest.Person("sub-user", "user@example.com", clientID, "user"))
	if _, body := c.get("/"); strings.Contains(body, "suite-bell") {
		t.Error("without SUITE_URL: a bell")
	}
	if resp, _, _ := c.bar(); resp.StatusCode != http.StatusNoContent {
		t.Errorf("without SUITE_URL: status %d", resp.StatusCode)
	}

	// Signed out: 204, never a redirect to the sign-in page.
	e, _, d := newBarEnv(t, true)
	if resp, _, _ := e.anonymous().bar(); resp.StatusCode != http.StatusNoContent {
		t.Errorf("signed out: status %d", resp.StatusCode)
	}
	// A password sign-in has no token: no bar, and the dashboard is not asked.
	pw := e.login("admin@example.com")
	if _, body := pw.get("/"); !strings.Contains(body, `id="suite-bell-item" hidden`) {
		t.Error("the page lacks the hidden bell")
	}
	if resp, _, _ := pw.bar(); resp.StatusCode != http.StatusNoContent {
		t.Errorf("password sign-in: status %d", resp.StatusCode)
	}
	if calls := d.log(); len(calls) != 0 {
		t.Errorf("dashboard asked without a token: %v", calls)
	}
}

func TestSuiteBarPage(t *testing.T) {
	e, p, _ := newBarEnv(t, false)
	c := barSignIn(t, e, p, ssotest.Person("sub-user", "user@example.com", clientID, "user"))
	_, body := c.get("/") // the user's language is Finnish
	for _, want := range []string{`<a href="http://suite.example.test/notifications" class="suite-bell" id="suite-bell">`,
		`<span class="visually-hidden">Ilmoitukset</span>`, `aria-live="polite"`, `aria-hidden="true"`,
		`aria-label="Ylläpitäjien tiedotteet"`, `data-info="Tiedote"`, `data-warning="Varoitus"`, `data-read-more="Lue lisää"`,
		`data-dismiss="Sulje"`} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %s", want)
		}
	}
	checkPage(t, "suite bar page", body)
	// The bell and the banners stay hidden until the script has the bar, so nothing appears outside the suite.
	if !strings.Contains(body, `id="suite-bell-item" hidden`) || !strings.Contains(body, `id="suite-banners" aria-label="Ylläpitäjien tiedotteet" hidden`) {
		t.Error("the bell or the banners are not hidden at first")
	}
	// Bare pages (the label sheet) have no top bar, and so no bell.
	if _, body := c.get("/labels"); strings.Contains(body, "suite-bell") || strings.Contains(body, "suite-banners") {
		t.Error("a bell on a bare page")
	}
}

// The link back to the suite is the first item of the header on every page, and there is none without SUITE_URL.
func TestSuiteLinkIsFirstInHeader(t *testing.T) {
	header := func(c *client, path string) string {
		t.Helper()
		_, body := c.get(path)
		_, body, _ = strings.Cut(body, `<header class="site">`)
		body, _, ok := strings.Cut(body, "</header>")
		if !ok {
			t.Fatalf("%s has no header", path)
		}
		return body
	}
	e := newEnvWith(t, func(c *Config) { c.SuiteURL = "http://suite.example.test" })
	for name, page := range map[string]string{"sign-in page": header(e.anonymous(), "/login"), "overview": header(e.login("admin@example.com"), "/")} {
		first := strings.Index(page, "<a ")
		link := `<a href="http://suite.example.test/" class="suite-link" aria-label="JSP-IT Business Suite">`
		if i := strings.Index(page, link); i < 0 || i != first || i > strings.Index(page, `class="brand"`) || strings.Count(page, "suite-link") != 1 {
			t.Errorf("%s: the link to the suite is not the first item: %s", name, page)
		}
		// The arrow is not read aloud, and narrow screens show the short text.
		if !strings.Contains(page, `<span aria-hidden="true">← </span><span class="suite-long">JSP-IT Business Suite</span><span class="suite-short">Suite</span>`) {
			t.Errorf("%s: the texts of the link: %s", name, page)
		}
	}
	plain := newEnv(t)
	page := header(plain.login("admin@example.com"), "/")
	if strings.Contains(page, "suite-link") {
		t.Error("a link to the suite without its address")
	}
	// Narrow screens have the menu behind a button.
	if !strings.Contains(page, `aria-expanded="false" aria-controls="menu">`) || !strings.Contains(page, `<ul class="menu" id="menu">`) {
		t.Errorf("the menu button: %s", page)
	}
	if strings.Contains(header(plain.anonymous(), "/login"), "menu-button") {
		t.Error("a menu button without a menu")
	}
}

func TestSuiteBarAnswer(t *testing.T) {
	e, p, d := newBarEnv(t, false)
	d.answerJSON(http.StatusOK, goodBar)
	c := barSignIn(t, e, p, ssotest.Person("sub-admin", "admin@example.com", clientID, "admin"))
	resp, bar, _ := c.bar()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("suite bar: status %d", resp.StatusCode)
	}
	if bar["unread"] != float64(3) || bar["unreadText"] != "3 unread" || bar["complete"] != true ||
		bar["panelUrl"] != "http://suite.example.test/notifications" {
		t.Errorf("bar: %v", bar)
	}
	msgs, _ := bar["messages"].([]any)
	if len(msgs) != 1 {
		t.Fatalf("messages: %v", bar["messages"])
	}
	if m := msgs[0].(map[string]any); m["id"] != float64(7) || m["severity"] != "warning" || m["link"] != "https://status.example.com/" {
		t.Errorf("message: %v", m)
	}
	// The dashboard was asked once, with the person's own token, at its internal address, in their language.
	if calls := d.log(); len(calls) != 1 || calls[0] != "GET /api/suite-bar Bearer "+p.LastAccessToken() || d.langs[0] != "en" {
		t.Errorf("calls %v, languages %v", calls, d.langs)
	}
	// The answer is reused for a minute.
	c.bar()
	if calls := d.log(); len(calls) != 1 {
		t.Errorf("not cached: %v", calls)
	}

	// Dismissing needs the CSRF token, forwards the dismissal and clears the cache.
	if resp := c.dismiss("7", false); resp.StatusCode != http.StatusForbidden {
		t.Errorf("dismiss without CSRF: status %d", resp.StatusCode)
	}
	if resp := c.dismiss("7", true); resp.StatusCode != http.StatusNoContent {
		t.Errorf("dismiss: status %d", resp.StatusCode)
	}
	if calls := d.log(); len(calls) != 2 || calls[1] != "POST /api/suite-bar/messages/7/dismiss Bearer "+p.LastAccessToken() {
		t.Errorf("dismissal not forwarded: %v", calls)
	}
	d.answerJSON(http.StatusOK, `{"contract":1,"unread":0,"unreadText":"0 unread","complete":false,"panelUrl":"http://suite.example.test/notifications","messages":[]}`)
	if _, bar, _ := c.bar(); bar["unread"] != float64(0) || bar["complete"] != false || len(bar["messages"].([]any)) != 0 {
		t.Errorf("after dismissing: %v", bar)
	}
	// A bad id or a failing dashboard still answers 204: the banner goes away for this page.
	d.answerJSON(http.StatusNotFound, `{"error":"not_found","message":"No such message"}`)
	for _, id := range []string{"8", "0", "-1", "x"} {
		if resp := c.dismiss(id, true); resp.StatusCode != http.StatusNoContent {
			t.Errorf("dismiss %s: status %d", id, resp.StatusCode)
		}
	}
	if calls := d.log(); len(calls) != 4 {
		t.Errorf("only valid ids are forwarded: %v", calls)
	}

	// Signing out forgets the tokens.
	key := c.sessionKey()
	if !e.srv.bar.Tokens.Has(key) {
		t.Fatal("no token kept for the session")
	}
	c.post("/logout", url.Values{})
	if e.srv.bar.Tokens.Has(key) {
		t.Error("the token outlived the session")
	}
}

func TestSuiteBarCleansTheAnswer(t *testing.T) {
	e, p, d := newBarEnv(t, false)
	e.srv.bar.CacheFor = 0
	c := barSignIn(t, e, p, ssotest.Person("sub-user", "user@example.com", clientID, "user"))
	var many []string
	for i := 10; i < 22; i++ {
		many = append(many, `{"id": `+strconv.Itoa(i)+`, "severity": "info", "text": "Message"}`)
	}
	d.answerJSON(http.StatusOK, `{"contract": 1, "unread": 150, "unreadText": "`+strings.Repeat("x", 41)+`",
		"panelUrl": "http://suite.example.test.evil.example/notifications",
		"messages": [
			{"id": 1, "severity": "critical", "text": "<script>alert(1)</script>", "link": "javascript:alert(1)"},
			{"id": 2, "severity": "warning", "text": "", "link": null},
			{"id": -3, "text": "negative id"},
			{"id": "4", "text": "id as a string"},
			{"id": 5.5, "text": "fraction"},
			{"id": 6, "text": "`+strings.Repeat("a", 501)+`"},
			{"id": 7, "text": "Kept", "link": "ftp://files.example.com/"},
			{"id": 7, "text": "Duplicate"},
			`+strings.Join(many, ",")+`]}`)
	resp, bar, body := c.bar()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if bar["unread"] != float64(150) || bar["unreadText"] != "150 lukematonta" || bar["panelUrl"] != "http://suite.example.test/notifications" {
		t.Errorf("bar: %v", bar)
	}
	msgs := bar["messages"].([]any)
	if len(msgs) != 10 {
		t.Fatalf("%d messages: %v", len(msgs), msgs)
	}
	first, second := msgs[0].(map[string]any), msgs[1].(map[string]any)
	if first["id"] != float64(1) || first["severity"] != "info" || first["link"] != nil || first["text"] != "<script>alert(1)</script>" {
		t.Errorf("first message: %v", first)
	}
	if second["id"] != float64(7) || second["text"] != "Kept" || second["link"] != nil {
		t.Errorf("second message: %v", second)
	}
	// The JSON itself carries no markup that a careless page could run; the page's script sets text, not HTML.
	if strings.Contains(body, "<script>") {
		t.Error("markup in the answer is not escaped")
	}

	// A panel address under SUITE_URL is kept.
	d.answerJSON(http.StatusOK, `{"contract": 1, "unread": 1, "unreadText": "1 unread", "panelUrl": "http://suite.example.test/notifications?app=equipment", "messages": []}`)
	if _, bar, _ := c.bar(); bar["panelUrl"] != "http://suite.example.test/notifications?app=equipment" || bar["complete"] != true {
		t.Errorf("panel address: %v", bar)
	}

	// Anything that is not a bar of contract 1 gives no bar.
	for name, answer := range map[string]string{
		"garbage":           `<html>Bad gateway</html>`,
		"array":             `[1, 2]`,
		"wrong contract":    `{"contract": 2, "unread": 1, "messages": []}`,
		"no contract":       `{"unread": 1, "messages": []}`,
		"negative unread":   `{"contract": 1, "unread": -1, "messages": []}`,
		"unread as string":  `{"contract": 1, "unread": "3", "messages": []}`,
		"fractional unread": `{"contract": 1, "unread": 2.5, "messages": []}`,
	} {
		d.answerJSON(http.StatusOK, answer)
		if resp, _, _ := c.bar(); resp.StatusCode != http.StatusNoContent {
			t.Errorf("%s: status %d", name, resp.StatusCode)
		}
	}
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusInternalServerError, http.StatusServiceUnavailable, http.StatusFound} {
		d.answerJSON(status, goodBar)
		if resp, _, _ := c.bar(); resp.StatusCode != http.StatusNoContent {
			t.Errorf("dashboard status %d: status %d", status, resp.StatusCode)
		}
	}

	// A slow dashboard is given up after the timeout, and a stopped one answers nothing.
	e.srv.bar.Timeout = 100 * time.Millisecond
	d.set(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
		case <-r.Context().Done():
		}
		w.Write([]byte(goodBar))
	})
	start := time.Now()
	if resp, _, _ := c.bar(); resp.StatusCode != http.StatusNoContent || time.Since(start) > time.Second {
		t.Errorf("slow dashboard: status %d after %s", resp.StatusCode, time.Since(start))
	}
	d.Close()
	if resp, _, _ := c.bar(); resp.StatusCode != http.StatusNoContent {
		t.Errorf("dashboard down: status %d", resp.StatusCode)
	}
	// The pages still work.
	if resp, _ := c.get("/equipment"); resp.StatusCode != http.StatusOK {
		t.Errorf("equipment with the dashboard down: status %d", resp.StatusCode)
	}
}

func TestSuiteBarRefreshesTheToken(t *testing.T) {
	e, p, d := newBarEnv(t, false)
	e.srv.bar.CacheFor = 0
	d.answerJSON(http.StatusOK, goodBar)
	p.SetExpiresIn(10) // within 30 seconds of expiry from the start
	c := barSignIn(t, e, p, ssotest.Person("sub-user", "user@example.com", clientID, "user"))
	if resp, _, _ := c.bar(); resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if calls := d.log(); p.Refreshes() != 1 || len(calls) != 1 || calls[0] != "GET /api/suite-bar Bearer access-2" {
		t.Errorf("refreshes %d, calls %v", p.Refreshes(), calls)
	}
	// A token that is valid long enough is used as it is.
	p.SetExpiresIn(300)
	c.bar() // refreshes once more and gets a token for 5 minutes
	c.bar()
	if calls := d.log(); p.Refreshes() != 2 || len(calls) != 3 || calls[2] != "GET /api/suite-bar Bearer access-3" {
		t.Errorf("refreshes %d, calls %v", p.Refreshes(), calls)
	}

	// A refused refresh gives no bar and forgets the tokens; the person's pages still work.
	e2, p2, d2 := newBarEnv(t, false)
	e2.srv.bar.CacheFor = 0
	d2.answerJSON(http.StatusOK, goodBar)
	p2.SetExpiresIn(10)
	c2 := barSignIn(t, e2, p2, ssotest.Person("sub-user", "user@example.com", clientID, "user"))
	p2.SetRefreshFails(true)
	if resp, _, _ := c2.bar(); resp.StatusCode != http.StatusNoContent {
		t.Errorf("refused refresh: status %d", resp.StatusCode)
	}
	p2.SetRefreshFails(false)
	if resp, _, _ := c2.bar(); resp.StatusCode != http.StatusNoContent || p2.Refreshes() != 0 || len(d2.log()) != 0 {
		t.Errorf("after a refused refresh: status %d, refreshes %d, calls %v", resp.StatusCode, p2.Refreshes(), d2.log())
	}
	if resp, _ := c2.get("/equipment"); resp.StatusCode != http.StatusOK {
		t.Errorf("equipment: status %d", resp.StatusCode)
	}
}
