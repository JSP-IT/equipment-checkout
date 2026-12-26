package web

import (
	"encoding/base64"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/sso/ssotest"
)

// sendLogout sends a logout token like Keycloak does: from its server, without a cookie.
func sendLogout(e *env, form url.Values) (int, string) {
	e.t.Helper()
	resp, err := http.PostForm(e.ts.URL+"/auth/oidc/backchannel-logout", form)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.Header.Get("Cache-Control") != "no-store" {
		e.t.Errorf("Cache-Control %q", resp.Header.Get("Cache-Control"))
	}
	return resp.StatusCode, strings.TrimSpace(string(body))
}

func logoutForm(token string) url.Values { return url.Values{"logout_token": {token}} }

// logoutClaims are the claims of a logout token; changes replace them, and nil removes one.
func logoutClaims(changes ssotest.Claims) ssotest.Claims {
	c := ssotest.Claims{"aud": clientID, "jti": "logout-1", "sub": "sub-user", "sid": "browser-1",
		"events": map[string]any{"http://schemas.openid.net/event/backchannel-logout": map[string]any{}}}
	for k, v := range changes {
		if v == nil {
			delete(c, k)
		} else {
			c[k] = v
		}
	}
	return c
}

// signInAs signs a person in from a new browser with the provider's session sid.
func signInAs(t *testing.T, e *env, p *ssotest.Provider, name, sid string) *client {
	t.Helper()
	claims := ssotest.Person("sub-"+name, name+"@example.com", clientID, name)
	if sid != "" {
		claims["sid"] = sid
	}
	c, resp, _ := signIn(t, e, p, claims)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("sign-in of %s: status %d", name, resp.StatusCode)
	}
	return c
}

// signedIn checks which browsers are still signed in.
func signedIn(t *testing.T, when string, want map[string]bool, browsers map[string]*client) {
	t.Helper()
	for name, c := range browsers {
		resp, _ := c.get("/loans")
		if in := resp.StatusCode == http.StatusOK; in != want[name] {
			t.Errorf("%s: %s signed in: %v", when, name, in)
		}
		if !want[name] && !strings.HasPrefix(resp.Header.Get("Location"), "/login") {
			t.Errorf("%s: %s is not led to the sign-in: %d %q", when, name, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
}

func TestBackchannelLogout(t *testing.T) {
	e, p := newSSOEnv(t, true)
	browsers := map[string]*client{"first": signInAs(t, e, p, "user", "browser-1"), "second": signInAs(t, e, p, "user", "browser-2"),
		"without sid": signInAs(t, e, p, "user", ""), "other person": signInAs(t, e, p, "admin", "browser-3"), "password": e.login("user@example.com")}
	want := map[string]bool{"first": true, "second": true, "without sid": true, "other person": true, "password": true}
	signedIn(t, "at first", want, browsers)

	// Nothing but the provider's own logout token for this app ends a session.
	const event = "http://schemas.openid.net/event/backchannel-logout"
	good := p.Sign(t, logoutClaims(nil))
	parts := strings.Split(good, ".")
	none := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`)) + "." + parts[1] + "."
	idToken := ssotest.Person("sub-user", "user@example.com", clientID, "user")
	idToken["sid"], idToken["nonce"] = "browser-1", "n"
	for name, form := range map[string]url.Values{
		"nothing":            {},
		"empty":              logoutForm(""),
		"not a token":        logoutForm("a.b.c"),
		"unsigned":           logoutForm(none),
		"unknown key":        logoutForm(p.SignWithUnknownKey(t, logoutClaims(nil))),
		"another issuer":     logoutForm(p.Sign(t, logoutClaims(ssotest.Claims{"iss": "http://elsewhere.test"}))),
		"another app":        logoutForm(p.Sign(t, logoutClaims(ssotest.Claims{"aud": "another-app"}))),
		"expired":            logoutForm(p.Sign(t, logoutClaims(ssotest.Claims{"exp": time.Now().Add(-5 * time.Minute).Unix()}))),
		"from the future":    logoutForm(p.Sign(t, logoutClaims(ssotest.Claims{"iat": time.Now().Add(5 * time.Minute).Unix()}))),
		"no time of issue":   logoutForm(p.Sign(t, logoutClaims(ssotest.Claims{"iat": 0}))),
		"no events":          logoutForm(p.Sign(t, logoutClaims(ssotest.Claims{"events": nil}))),
		"another event":      logoutForm(p.Sign(t, logoutClaims(ssotest.Claims{"events": map[string]any{event + "/other": map[string]any{}}}))),
		"events is a text":   logoutForm(p.Sign(t, logoutClaims(ssotest.Claims{"events": event}))),
		"a nonce":            logoutForm(p.Sign(t, logoutClaims(ssotest.Claims{"nonce": "n"}))),
		"no sid and no sub":  logoutForm(p.Sign(t, logoutClaims(ssotest.Claims{"sid": nil, "sub": nil}))),
		"the ID token":       logoutForm(p.Sign(t, idToken)),
		"an access token":    logoutForm(p.Sign(t, ssotest.Person("sub-user", "user@example.com", clientID, "user"))),
		"too long a request": {"logout_token": {good}, "x": {strings.Repeat("x", 64<<10)}},
	} {
		if status, body := sendLogout(e, form); status != http.StatusBadRequest || body != `{"error":"invalid_request"}` {
			t.Errorf("%s: %d %s", name, status, body)
		}
	}
	// The token does not count in the address.
	if resp, err := http.Post(e.ts.URL+"/auth/oidc/backchannel-logout?logout_token="+good, "application/x-www-form-urlencoded", nil); err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Errorf("token in the address: %v %v", resp, err)
	}
	signedIn(t, "after refused tokens", want, browsers)

	// An unknown sid is no error.
	if status, body := sendLogout(e, logoutForm(p.Sign(t, logoutClaims(ssotest.Claims{"sid": "unknown"})))); status != http.StatusOK || body != "" {
		t.Errorf("unknown sid: %d %s", status, body)
	}
	signedIn(t, "after an unknown sid", want, browsers)

	// With sid only that browser is signed out.
	if status, body := sendLogout(e, logoutForm(good)); status != http.StatusOK || body != "" {
		t.Fatalf("logout: %d %s", status, body)
	}
	want["first"] = false
	signedIn(t, "after the logout", want, browsers)
	if status, _ := sendLogout(e, logoutForm(good)); status != http.StatusOK {
		t.Errorf("the same token again: %d", status)
	}

	// With sub alone every single sign-on session of the person ends, but not a password session.
	if status, _ := sendLogout(e, logoutForm(p.Sign(t, logoutClaims(ssotest.Claims{"sid": nil})))); status != http.StatusOK {
		t.Errorf("logout with sub: %d", status)
	}
	want["second"], want["without sid"] = false, false
	signedIn(t, "after the logout of the person", want, browsers)

	// The person can sign in again.
	signedIn(t, "a new sign-in", map[string]bool{"new": true}, map[string]*client{"new": signInAs(t, e, p, "user", "browser-4")})
}

// The tokens for calls to the suite are forgotten with the session.
func TestBackchannelLogoutForgetsTokens(t *testing.T) {
	e, p, _ := newBarEnv(t, false)
	claims := ssotest.Person("sub-user", "user@example.com", clientID, "user")
	claims["sid"] = "browser-1"
	session := barSignIn(t, e, p, claims).sessionKey()
	if !e.srv.bar.Tokens.Has(session) {
		t.Fatal("no tokens after the sign-in")
	}
	sendLogout(e, logoutForm(p.Sign(t, logoutClaims(nil))))
	if e.srv.bar.Tokens.Has(session) {
		t.Error("the tokens are kept after the sign-out")
	}
}

func TestBackchannelLogoutNeedsTheKeys(t *testing.T) {
	plain := newEnv(t)
	if status, _ := sendLogout(plain, logoutForm("x")); status != http.StatusNotFound {
		t.Errorf("without single sign-on: status %d", status)
	}

	e, p := newSSOEnv(t, false)
	token := logoutForm(p.Sign(t, logoutClaims(nil)))
	p.SetKeysFail(true)
	if status, body := sendLogout(e, token); status != http.StatusServiceUnavailable || body != `{"error":"unavailable"}` {
		t.Errorf("without the keys: %d %s", status, body)
	}
	p.SetKeysFail(false)
	if status, _ := sendLogout(e, token); status != http.StatusOK {
		t.Errorf("with the keys again: %d", status)
	}
	// Made-up tokens do not make the app fetch the keys again and again.
	before := p.KeyFetches()
	for range 20 {
		if status, _ := sendLogout(e, logoutForm(p.SignWithUnknownKey(t, logoutClaims(nil)))); status != http.StatusBadRequest {
			t.Errorf("unknown key: status %d", status)
		}
	}
	if n := p.KeyFetches() - before; n > 1 {
		t.Errorf("the keys were fetched %d times", n)
	}
}
