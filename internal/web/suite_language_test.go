package web

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/sso/ssotest"
)

// suiteLanguage is the dashboard's side of the language: it gives the person's language with the bar and takes a new one.
type suiteLanguage struct {
	mu     sync.Mutex
	lang   string // "" is left out of the answer
	fail   bool   // the PUT answers 503
	puts   []string
	during func() // runs while the dashboard makes the bar's answer
}

func (l *suiteLanguage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if r.Method == http.MethodPut {
		body, _ := io.ReadAll(r.Body)
		l.puts = append(l.puts, r.URL.Path+" "+r.Header.Get("Authorization")+" "+r.Header.Get("Content-Type")+" "+string(body))
		if l.fail {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		l.lang = "fi"
		if strings.Contains(string(body), `"en"`) {
			l.lang = "en"
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	answer := `{"contract": 1, "unread": 0, "messages": []`
	if l.lang != "" {
		answer += `, "language": ` + strconv.Quote(l.lang)
	}
	if l.during != nil {
		during := l.during
		l.during = nil
		l.mu.Unlock()
		during()
		l.mu.Lock()
	}
	w.Header().Set("Content-Type", "application/json")
	io.WriteString(w, answer+"}")
}

func (l *suiteLanguage) set(lang string, fail bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lang, l.fail = lang, fail
}

func (l *suiteLanguage) sent() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.puts...)
}

func (e *env) savedLanguage(email string) string {
	e.t.Helper()
	u, err := e.st.UserByEmail(context.Background(), email)
	if err != nil {
		e.t.Fatal(err)
	}
	return u.Language
}

func (c *client) pageLanguage(path string) string {
	c.e.t.Helper()
	_, body := c.get(path)
	_, rest, _ := strings.Cut(body, `<html lang="`)
	lang, _, _ := strings.Cut(rest, `"`)
	return lang
}

func adminClaims() ssotest.Claims {
	return ssotest.Person("sub-admin", "admin@example.com", clientID, "admin")
}

func TestSignInTakesTheSuitesLanguage(t *testing.T) {
	e, p, _ := newBarEnv(t, false)
	for _, tc := range []struct{ query, uiLocales, want string }{
		{"&lang=fi", "fi", "fi"}, // the saved language is English
		{"", "", "fi"},
		{"&lang=sv", "", "fi"},
		{"&lang=EN", "", "fi"},
		{"&lang=en", "en", "en"},
	} {
		resp, _ := e.anonymous().get("/auth/oidc/login?next=/account" + tc.query)
		loc, _ := url.Parse(resp.Header.Get("Location"))
		if got := loc.Query().Get("ui_locales"); got != tc.uiLocales || loc.Query().Has("ui_locales") != (tc.uiLocales != "") {
			t.Errorf("%q: ui_locales %q", tc.query, got)
		}
		c, resp, _ := signInAt(t, e, p, adminClaims(), "/auth/oidc/login?next=/account"+tc.query)
		if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/account" {
			t.Fatalf("%q: status %d, location %q", tc.query, resp.StatusCode, resp.Header.Get("Location"))
		}
		if page, saved := c.pageLanguage("/account"), e.savedLanguage("admin@example.com"); page != tc.want || saved != tc.want {
			t.Errorf("%q: the first page in %q, saved %q, want %q", tc.query, page, saved, tc.want)
		}
	}
	// A new person starts in it too.
	c, _, _ := signInAt(t, e, p, ssotest.Person("sub-new", "new@example.com", clientID, "user"), "/auth/oidc/login?lang=fi")
	if got := c.pageLanguage("/account"); got != "fi" {
		t.Errorf("a new person's first page in %q", got)
	}
}

func TestSuiteBarChangesTheLanguage(t *testing.T) {
	e, p, d := newBarEnv(t, true)
	l := &suiteLanguage{lang: "fi"}
	d.set(l.ServeHTTP)
	c := barSignIn(t, e, p, adminClaims())
	if _, body := c.get("/"); !strings.Contains(body, " data-reload>") {
		t.Error("the page may not load itself again")
	}
	if _, bar, _ := c.bar(); bar["language"] != "fi" {
		t.Errorf("bar: %v", bar)
	}
	if page, saved := c.pageLanguage("/"), e.savedLanguage("admin@example.com"); page != "fi" || saved != "fi" {
		t.Errorf("after the bar: page %q, saved %q", page, saved)
	}
	// Another change is seen as soon as the kept answer is old.
	e.srv.bar.CacheFor = 0
	l.set("en", false)
	c.bar()
	if got := e.savedLanguage("admin@example.com"); got != "en" {
		t.Errorf("after the second change: %q", got)
	}
	// Without a language, or with an unknown one, nothing changes.
	for _, lang := range []string{"", "sv", "FI"} {
		l.set(lang, false)
		_, bar, _ := c.bar()
		if _, there := bar["language"]; there || bar == nil || e.savedLanguage("admin@example.com") != "en" {
			t.Errorf("language %q: bar %v, saved %q", lang, bar, e.savedLanguage("admin@example.com"))
		}
	}
	if puts := l.sent(); len(puts) != 0 {
		t.Errorf("a language that came from the suite was sent back: %v", puts)
	}
	// The answer to a sent form is not loaded again: that would send the form twice.
	if resp, body := c.postBody("/users", url.Values{"email": {""}}); resp.StatusCode != http.StatusUnprocessableEntity || strings.Contains(body, "data-reload") {
		t.Errorf("the answer to a form: status %d, or it may load itself again", resp.StatusCode)
	}
}

func TestOwnSwitchTellsTheSuite(t *testing.T) {
	e, p, d := newBarEnv(t, false)
	l := &suiteLanguage{lang: "en"}
	d.set(l.ServeHTTP)
	c := barSignIn(t, e, p, adminClaims())
	c.bar() // kept for a minute, in English
	choose := func(lang string) {
		t.Helper()
		if resp := c.post("/account/language", url.Values{"lang": {lang}}); resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("switch: status %d", resp.StatusCode)
		}
	}
	choose("fi")
	want := `/api/suite-bar/language Bearer ` + p.LastAccessToken() + ` application/json {"language":"fi"}`
	if puts := l.sent(); len(puts) != 1 || puts[0] != want {
		t.Fatalf("sent %v, want %s", puts, want)
	}
	before := len(d.log())
	if _, bar, _ := c.bar(); bar["language"] != "fi" || len(d.log()) != before+1 {
		t.Errorf("the kept bar was not dropped: %v", bar)
	}
	choose("sv") // not a language of the app
	if len(l.sent()) != 1 || e.savedLanguage("admin@example.com") != "fi" {
		t.Error("an unknown language was sent or saved")
	}

	// A bar that was asked before the switch and answered after it does not turn the language back.
	e.srv.bar.CacheFor = 0
	l.mu.Lock()
	l.during = func() { choose("en") }
	l.mu.Unlock()
	if _, bar, _ := c.bar(); bar["language"] != nil || e.savedLanguage("admin@example.com") != "en" {
		t.Errorf("an old answer: bar %v, saved %q", bar, e.savedLanguage("admin@example.com"))
	}

	// A failed PUT still changes the app, and the dashboard's older language does not undo it.
	l.set("en", true)
	choose("fi")
	c.bar()
	if page := c.pageLanguage("/"); page != "fi" || len(l.sent()) != 3 {
		t.Errorf("after a failed PUT: page %q, sent %v", page, l.sent())
	}
	// Once the suite has the same language, its later changes are followed again.
	l.set("fi", false)
	c.bar()
	l.set("en", false)
	c.bar()
	if page := c.pageLanguage("/"); page != "en" {
		t.Errorf("a later change in the suite: page %q", page)
	}

	// A dashboard that does not answer is given up after the limit.
	e.srv.bar.Timeout = 100 * time.Millisecond
	d.set(func(_ http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		select {
		case <-time.After(2 * time.Second):
		case <-r.Context().Done():
		}
	})
	start := time.Now()
	choose("fi")
	if took := time.Since(start); took > time.Second || e.savedLanguage("admin@example.com") != "fi" {
		t.Errorf("a slow dashboard: %s, saved %q", took, e.savedLanguage("admin@example.com"))
	}
}

func TestUserFormTellsOnlyTheOwnLanguage(t *testing.T) {
	e, p, d := newBarEnv(t, true)
	l := &suiteLanguage{}
	d.set(l.ServeHTTP)
	c := barSignIn(t, e, p, adminClaims())
	save := func(email, role, lang string) {
		t.Helper()
		u, err := e.st.UserByEmail(context.Background(), email)
		if err != nil {
			t.Fatal(err)
		}
		resp := c.post("/users/"+strconv.FormatInt(u.ID, 10), url.Values{"email": {email}, "name": {u.Name}, "role": {role}, "language": {lang}, "active": {"on"}})
		if resp.StatusCode != http.StatusSeeOther || e.savedLanguage(email) != lang {
			t.Fatalf("%s: status %d", email, resp.StatusCode)
		}
	}
	save("user@example.com", "user", "en")   // another person's
	save("admin@example.com", "admin", "en") // the own one, not changed
	if puts := l.sent(); len(puts) != 0 {
		t.Errorf("sent %v", puts)
	}
	save("admin@example.com", "admin", "fi")
	if puts := l.sent(); len(puts) != 1 || !strings.HasSuffix(puts[0], `{"language":"fi"}`) {
		t.Errorf("the own language: sent %v", puts)
	}
}

func TestLanguageStaysHereWithoutTheSuite(t *testing.T) {
	d := newFakeDashboard(t)
	withURL := func(c *Config) { c.SuiteURL, c.SuiteInternalURL = "http://suite.example.test", d.URL }
	withSuite, _, dashboard := newBarEnv(t, true)
	for name, e := range map[string]*env{"alone": newEnv(t), "no single sign-on": newEnvWith(t, withURL),
		"isolated": newIsolatedEnv(t), "password sign-in": withSuite} {
		c := e.login("admin@example.com")
		if resp := c.post("/account/language", url.Values{"lang": {"fi"}}); resp.StatusCode != http.StatusSeeOther {
			t.Errorf("%s: status %d", name, resp.StatusCode)
		}
		if got := c.pageLanguage("/"); got != "fi" {
			t.Errorf("%s: page in %q", name, got)
		}
	}
	if calls := append(d.log(), dashboard.log()...); len(calls) != 0 {
		t.Errorf("the dashboard was called: %v", calls)
	}
}
