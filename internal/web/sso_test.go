package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/outbound"
	"github.com/JSP-IT/equipment-checkout/internal/sso"
	"github.com/JSP-IT/equipment-checkout/internal/sso/ssotest"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

const clientID = "equipment-checkout"

func newSSOEnv(t *testing.T, localLogin bool) (*env, *ssotest.Provider) {
	t.Helper()
	p := ssotest.New(t)
	e := newEnvWith(t, func(c *Config) {
		c.BaseURL = "http://lending.example.test"
		c.SSO = sso.New(sso.Config{Issuer: p.URL, ClientID: clientID, ClientSecret: "secret",
			RedirectURL: c.BaseURL + "/auth/oidc/callback"}, outbound.New(false))
		c.NoLocalLogin = !localLogin
		c.SSOProviderName = "JSP-IT Business Suite"
		c.SuiteURL = "http://suite.example.test"
	})
	return e, p
}

// signIn runs the browser side of single sign-on with an ID token made from claims.
func signIn(t *testing.T, e *env, p *ssotest.Provider, claims ssotest.Claims) (*client, *http.Response, string) {
	t.Helper()
	return signInAt(t, e, p, claims, "/auth/oidc/login?next=/loans")
}

// signInAt is signIn from another sign-in address.
func signInAt(t *testing.T, e *env, p *ssotest.Provider, claims ssotest.Claims, start string) (*client, *http.Response, string) {
	t.Helper()
	c := e.anonymous()
	resp, _ := c.get(start)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("login start: status %d", resp.StatusCode)
	}
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil || !strings.HasPrefix(loc.String(), p.URL+"/auth?") {
		t.Fatalf("login start redirects to %q", resp.Header.Get("Location"))
	}
	q := loc.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("client_id") != clientID {
		t.Fatalf("authorization request lacks PKCE or client id: %v", q)
	}
	if claims != nil {
		claims["nonce"] = q.Get("nonce")
	}
	p.ExpectCode("code-1", p.Sign(t, claims))
	resp, body := c.get("/auth/oidc/callback?code=code-1&state=" + url.QueryEscape(q.Get("state")))
	return c, resp, body
}

func TestSSOSignInCreatesAndLinksUsers(t *testing.T) {
	e, p := newSSOEnv(t, false)
	ctx := context.Background()

	// A new person gets a new user with the role from the token.
	c, resp, _ := signIn(t, e, p, ssotest.Person("sub-new", "new@example.com", clientID, "user", "unknown"))
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/loans" {
		t.Fatalf("callback: status %d, location %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if resp, body := c.get("/loans"); resp.StatusCode != http.StatusOK || !strings.Contains(body, "Test sub-new") {
		t.Fatalf("signed-in page: status %d", resp.StatusCode)
	}
	u, err := e.st.UserByEmail(ctx, "new@example.com")
	if err != nil || u.Role != store.RoleUser || u.OIDCSubject != "sub-new" || u.HasPassword() {
		t.Fatalf("new user: %+v, %v", u, err)
	}

	// An existing user with a verified email is linked, and the role follows the token.
	_, resp, _ = signIn(t, e, p, ssotest.Person("sub-user", "user@example.com", clientID, "ADMIN", "user"))
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("linking: status %d", resp.StatusCode)
	}
	u, _ = e.st.UserByEmail(ctx, "user@example.com")
	if u.OIDCSubject != "sub-user" || u.Role != store.RoleAdmin {
		t.Fatalf("linked user: %+v", u)
	}

	// The same subject with a new name and role updates the user.
	claims := ssotest.Person("sub-user", "user@example.com", clientID, "user")
	claims["name"] = "Renamed"
	signIn(t, e, p, claims)
	u, _ = e.st.UserByEmail(ctx, "user@example.com")
	if u.Name != "Renamed" || u.Role != store.RoleUser {
		t.Fatalf("updated user: %+v", u)
	}
}

func TestSSOSignInRefusals(t *testing.T) {
	e, p := newSSOEnv(t, false)
	ctx := context.Background()

	_, resp, body := signIn(t, e, p, ssotest.Person("sub-1", "someone@example.com", clientID))
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "do not have access") {
		t.Errorf("no role: status %d", resp.StatusCode)
	}
	other := ssotest.Person("sub-2", "someone@example.com", clientID)
	other["resource_access"] = map[string]any{"another-app": map[string]any{"roles": []any{"admin"}}}
	_, resp, _ = signIn(t, e, p, other)
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("roles of another client: status %d", resp.StatusCode)
	}

	unverified := ssotest.Person("sub-3", "user@example.com", clientID, "user")
	unverified["email_verified"] = false
	_, resp, body = signIn(t, e, p, unverified)
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "could not be linked") {
		t.Errorf("unverified email of an existing user: status %d", resp.StatusCode)
	}
	if u, _ := e.st.UserByEmail(ctx, "user@example.com"); u.OIDCSubject != "" {
		t.Error("unverified email linked the user")
	}

	// A deactivated user stays out.
	if _, err := e.st.CreateUser(ctx, store.User{Email: "other@example.com", Name: "other", Role: store.RoleUser, Language: "en"}); err != nil {
		t.Fatal(err)
	}
	_, resp, _ = signIn(t, e, p, ssotest.Person("sub-4", "other@example.com", clientID, "user"))
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("deactivated user: status %d", resp.StatusCode)
	}

	// A wrong state, a reused code and a wrong nonce fail.
	c := e.anonymous()
	c.get("/auth/oidc/login")
	if resp, _ := c.get("/auth/oidc/callback?code=x&state=wrong"); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("wrong state: status %d", resp.StatusCode)
	}
	c = e.anonymous()
	resp, _ = c.get("/auth/oidc/login")
	loc, _ := url.Parse(resp.Header.Get("Location"))
	bad := ssotest.Person("sub-5", "x@example.com", clientID, "user")
	bad["nonce"] = "not-the-nonce"
	p.ExpectCode("code-2", p.Sign(t, bad))
	if resp, _ := c.get("/auth/oidc/callback?code=code-2&state=" + url.QueryEscape(loc.Query().Get("state"))); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("wrong nonce: status %d", resp.StatusCode)
	}
}

func TestSSOOnlyTurnsOffPasswords(t *testing.T) {
	e, _ := newSSOEnv(t, false)
	c := e.anonymous()
	c.get("/login") // goes straight to single sign-on; the second visit within a minute shows the page
	_, body := c.get("/login")
	if strings.Contains(body, `name="password"`) || !strings.Contains(body, "Sign in with JSP-IT Business Suite") {
		t.Error("the sign-in page should only offer single sign-on")
	}
	if resp := c.post("/login", url.Values{"email": {"admin@example.com"}, "password": {testPassword}}); resp.StatusCode != http.StatusNotFound {
		t.Errorf("password sign-in: status %d", resp.StatusCode)
	}

	// With both, the page offers both and passwords still work.
	e2, _ := newSSOEnv(t, true)
	_, body = e2.anonymous().get("/login")
	if !strings.Contains(body, `name="password"`) || !strings.Contains(body, "/auth/oidc/login") {
		t.Error("the sign-in page should offer both ways")
	}
	admin := e2.login("admin@example.com")
	if resp, _ := admin.get("/users/new"); resp.StatusCode != http.StatusOK {
		t.Errorf("adding users with password sign-in on: status %d", resp.StatusCode)
	}
	if _, body := admin.get("/"); !strings.Contains(body, "http://suite.example.test/") {
		t.Error("no link back to the suite")
	}
}

func TestSSOOnlyHidesUserAndPasswordManagement(t *testing.T) {
	e, p := newSSOEnv(t, false)
	c, _, _ := signIn(t, e, p, ssotest.Person("sub-admin", "admin@example.com", clientID, "admin"))
	_, body := c.get("/account")
	m := csrfMeta.FindStringSubmatch(body)
	if m == nil {
		t.Fatal("no CSRF token")
	}
	c.csrf = m[1]
	if strings.Contains(body, "/account/password") {
		t.Error("account page offers a password change")
	}
	for _, path := range []string{"/users/new"} {
		if resp, _ := c.get(path); resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: status %d", path, resp.StatusCode)
		}
	}
	if resp := c.post("/users", url.Values{"name": {"X"}, "email": {"x@example.com"}, "role": {"user"}, "language": {"en"}, "password": {testPassword}}); resp.StatusCode != http.StatusNotFound {
		t.Errorf("creating a user: status %d", resp.StatusCode)
	}
	if resp := c.post("/users/2/password", url.Values{"password": {"another long password"}}); resp.StatusCode != http.StatusNotFound {
		t.Errorf("setting a password: status %d", resp.StatusCode)
	}
	if resp := c.post("/account/password", url.Values{"current": {testPassword}, "new": {"x"}, "confirm": {"x"}}); resp.StatusCode != http.StatusNotFound {
		t.Errorf("changing the own password: status %d", resp.StatusCode)
	}

	// Signing out goes to the provider with the ID token as a hint.
	resp := c.post("/logout", url.Values{})
	loc := resp.Header.Get("Location")
	if resp.StatusCode != http.StatusSeeOther || !strings.HasPrefix(loc, p.URL+"/logout?") || !strings.Contains(loc, "id_token_hint=") ||
		!strings.Contains(loc, url.QueryEscape("http://lending.example.test/")) {
		t.Errorf("sign-out: status %d, location %q", resp.StatusCode, loc)
	}
}

// ssoStart returns the next page of a redirect to the start of single sign-on, and fails for any other answer.
func ssoStart(t *testing.T, resp *http.Response) string {
	t.Helper()
	loc, err := url.Parse(resp.Header.Get("Location"))
	if resp.StatusCode != http.StatusSeeOther || err != nil || loc.Path != "/auth/oidc/login" {
		t.Fatalf("status %d, location %q: want a redirect to single sign-on", resp.StatusCode, resp.Header.Get("Location"))
	}
	return loc.Query().Get("next")
}

func TestSSOOnlyGoesStraightToSignIn(t *testing.T) {
	e, p := newSSOEnv(t, false)
	button := "Sign in with JSP-IT Business Suite"

	// The sign-in page goes to single sign-on and sets the loop guard.
	c := e.anonymous()
	resp, _ := c.get("/login")
	if next := ssoStart(t, resp); next != "/" {
		t.Errorf("next %q", next)
	}
	if sc := resp.Header.Get("Set-Cookie"); !strings.HasPrefix(sc, "eqc_sso_auto=1;") || !strings.Contains(sc, "Max-Age=60") ||
		!strings.Contains(sc, "HttpOnly") || !strings.Contains(sc, "SameSite=Lax") || !strings.Contains(sc, "Path=/") {
		t.Errorf("loop guard cookie %q", sc)
	}
	// Within a minute the page is shown instead.
	if resp, body := c.get("/login"); resp.StatusCode != http.StatusOK || !strings.Contains(body, button) {
		t.Errorf("with the loop guard: status %d", resp.StatusCode)
	}

	// A protected page ends at single sign-on with the page as next, and the provider is asked to sign in.
	c = e.anonymous()
	resp, _ = c.get("/loans?state=overdue")
	resp, _ = c.get(resp.Header.Get("Location"))
	if next := ssoStart(t, resp); next != "/loans?state=overdue" {
		t.Errorf("next %q", next)
	}
	if resp, _ = c.get(resp.Header.Get("Location")); !strings.HasPrefix(resp.Header.Get("Location"), p.URL+"/auth?") {
		t.Errorf("single sign-on start: location %q", resp.Header.Get("Location"))
	}

	// An unsafe next falls back to the start page.
	for _, next := range []string{"//evil.example", "https://evil.example", "/\\evil.example", "/\t/evil.example"} {
		resp, _ := e.anonymous().get("/login?next=" + url.QueryEscape(next))
		if got := ssoStart(t, resp); got != "/" {
			t.Errorf("next %q became %q", next, got)
		}
	}

	// A page with a message stays.
	for path, text := range map[string]string{"/login?error=sso": "Single sign-on did not succeed",
		"/login?notice=signed_out": "You have signed out."} {
		if resp, body := e.anonymous().get(path); resp.StatusCode != http.StatusOK || !strings.Contains(body, text) ||
			!strings.Contains(body, button) {
			t.Errorf("%s: status %d", path, resp.StatusCode)
		}
	}

	// After signing out at the provider, which returns to the start page, the page shows the notice once.
	c, _, _ = signIn(t, e, p, ssotest.Person("sub-out", "out@example.com", clientID, "user"))
	_, body := c.get("/account")
	c.csrf = csrfMeta.FindStringSubmatch(body)[1]
	if resp := c.post("/logout", url.Values{}); !strings.HasPrefix(resp.Header.Get("Location"), p.URL+"/logout?") {
		t.Fatalf("sign-out: location %q", resp.Header.Get("Location"))
	}
	resp, _ = c.get("/")
	if resp.Header.Get("Location") != "/login" {
		t.Fatalf("start page after sign-out: location %q", resp.Header.Get("Location"))
	}
	resp, body = c.get("/login", "Accept-Language", "fi")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "Olet kirjautunut ulos.") || !strings.Contains(body, "/auth/oidc/login") {
		t.Errorf("after sign-out: status %d", resp.StatusCode)
	}
	resp, _ = c.get("/login")
	ssoStart(t, resp)

	// With password sign-in on, the page stays.
	e2, _ := newSSOEnv(t, true)
	if resp, body := e2.anonymous().get("/login"); resp.StatusCode != http.StatusOK || !strings.Contains(body, `name="password"`) {
		t.Errorf("with password sign-in: status %d", resp.StatusCode)
	}
}

func summaryRequest(e *env, token, lang string) (*http.Response, summaryResponse) {
	req, _ := http.NewRequest(http.MethodGet, e.ts.URL+"/api/suite/summary", nil)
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
	var s summaryResponse
	if resp.StatusCode == http.StatusOK {
		if err := json.NewDecoder(resp.Body).Decode(&s); err != nil {
			e.t.Fatal(err)
		}
	}
	return resp, s
}

func TestSuiteSummary(t *testing.T) {
	plain := newEnv(t)
	if resp, _ := summaryRequest(plain, "x", ""); resp.StatusCode != http.StatusNotFound {
		t.Errorf("without single sign-on: status %d", resp.StatusCode)
	}

	e, p := newSSOEnv(t, false)
	if resp, _ := summaryRequest(e, "", ""); resp.StatusCode != http.StatusUnauthorized || resp.Header.Get("WWW-Authenticate") == "" {
		t.Errorf("no token: status %d", resp.StatusCode)
	}
	admin := ssotest.Person("sub-admin", "admin@example.com", clientID, "admin")
	bad := map[string]string{
		"unknown key": p.SignWithUnknownKey(t, admin),
		"garbage":     "not.a.token",
	}
	wrongIssuer := ssotest.Person("sub-admin", "admin@example.com", clientID, "admin")
	wrongIssuer["iss"] = "http://elsewhere.test"
	bad["wrong issuer"] = p.Sign(t, wrongIssuer)
	wrongAudience := ssotest.Person("sub-admin", "admin@example.com", clientID, "admin")
	wrongAudience["aud"] = "another-app"
	bad["wrong audience"] = p.Sign(t, wrongAudience)
	expired := ssotest.Person("sub-admin", "admin@example.com", clientID, "admin")
	expired["exp"] = time.Now().Add(-time.Minute).Unix()
	bad["expired"] = p.Sign(t, expired)
	for name, tok := range bad {
		if resp, _ := summaryRequest(e, tok, ""); resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s: status %d", name, resp.StatusCode)
		}
	}
	if resp, _ := summaryRequest(e, p.Sign(t, ssotest.Person("sub-x", "x@example.com", clientID)), ""); resp.StatusCode != http.StatusForbidden {
		t.Errorf("no role: status %d", resp.StatusCode)
	}

	// The suite's dashboard token has several audiences.
	admin["aud"] = []string{"suite-portal", clientID, "another-app"}
	resp, s := summaryRequest(e, p.Sign(t, admin), "fi")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("summary: status %d", resp.StatusCode)
	}
	if s.Contract != 1 || s.App != clientID || len(s.Items) == 0 || len(s.Items) > 4 {
		t.Fatalf("summary: %+v", s)
	}
	byID := map[string]summaryItem{}
	for _, it := range s.Items {
		byID[it.ID] = it
		if !strings.HasPrefix(it.URL, "http://lending.example.test/") {
			t.Errorf("item %s: url %q", it.ID, it.URL)
		}
		if (it.Tone == "warning" || it.Tone == "danger") && it.Value == 0 {
			t.Errorf("item %s: tone %s with value 0", it.ID, it.Tone)
		}
	}
	if byID["overdue"].Value == 0 || byID["overdue"].Tone != "danger" || byID["overdue"].Label != "Myöhässä olevat lainat ja tarkastukset" {
		t.Errorf("overdue item: %+v", byID["overdue"])
	}
	// The demo data's inventory count marked the laser level missing.
	if byID["available"].Value == 0 || byID["missing"].Value != 1 || byID["missing"].Tone != "danger" || byID["due_today"].Value == 0 {
		t.Errorf("items: %+v", s.Items)
	}
	_, en := summaryRequest(e, p.Sign(t, admin), "en-GB,en;q=0.8")
	if en.Items[0].Label != "Overdue loans and checks" {
		t.Errorf("English label: %q", en.Items[0].Label)
	}

	// Staff users see the same numbers: the register has no private items.
	staff := ssotest.Person("sub-user", "user@example.com", clientID, "user")
	if resp, us := summaryRequest(e, p.Sign(t, staff), "en"); resp.StatusCode != http.StatusOK || us.Items[0].Value != en.Items[0].Value {
		t.Errorf("staff summary: status %d, %+v", resp.StatusCode, us.Items)
	}
}
