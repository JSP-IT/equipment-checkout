package sso

import (
	"context"
	"errors"
	"testing"

	"github.com/JSP-IT/equipment-checkout/internal/outbound"
	"github.com/JSP-IT/equipment-checkout/internal/sso/ssotest"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

func TestRole(t *testing.T) {
	cases := []struct {
		roles []string
		want  store.Role
		ok    bool
	}{
		{nil, "", false},
		{[]string{"unknown", "manage-users"}, "", false},
		{[]string{"user"}, store.RoleUser, true},
		{[]string{"viewer", "user"}, store.RoleUser, true},
		{[]string{"Admin", "user"}, store.RoleAdmin, true},
		{[]string{" USER "}, store.RoleUser, true},
	}
	for _, c := range cases {
		got, ok := Claims{Roles: c.roles}.Role()
		if got != c.want || ok != c.ok {
			t.Errorf("Role(%v) = %q, %v; want %q, %v", c.roles, got, ok, c.want, c.ok)
		}
	}
}

func TestVerifyAccessToken(t *testing.T) {
	p := ssotest.New(t)
	c := New(Config{Issuer: p.URL + "/", ClientID: "app", ClientSecret: "s"}, outbound.New(false))
	ctx := context.Background()
	claims := ssotest.Person("sub-1", "a@example.com", "app", "viewer", "editor")
	claims["email_verified"] = "true"
	claims["name"] = ""
	claims["preferred_username"] = "alice"
	got, err := c.VerifyAccessToken(ctx, p.Sign(t, claims))
	if err != nil {
		t.Fatal(err)
	}
	if got.Subject != "sub-1" || got.Email != "a@example.com" || !got.EmailVerified || got.Name != "alice" || len(got.Roles) != 2 {
		t.Errorf("claims: %+v", got)
	}
	noSub := ssotest.Person("", "a@example.com", "app", "viewer")
	if _, err := c.VerifyAccessToken(ctx, p.Sign(t, noSub)); err == nil {
		t.Error("a token without a subject was accepted")
	}

	down := New(Config{Issuer: "http://127.0.0.1:1", ClientID: "app"}, outbound.New(false))
	if _, err := down.VerifyAccessToken(ctx, "x"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("unreachable provider: %v", err)
	}
	if down.LogoutURL(ctx, "id", "http://app.test/") != "" {
		t.Error("logout URL without a provider")
	}
	if got := c.IssuerOrigin(); got != p.URL {
		t.Errorf("issuer origin %q", got)
	}
}

func TestRefresh(t *testing.T) {
	p := ssotest.New(t)
	c := New(Config{Issuer: p.URL, ClientID: "app", ClientSecret: "s", RedirectURL: "http://app.test/auth/oidc/callback"}, outbound.New(false))
	ctx := context.Background()
	if _, err := c.Refresh(ctx, ""); err == nil {
		t.Error("refresh without a refresh token")
	}
	// The provider has given no tokens yet, so it refuses any refresh token.
	if _, err := c.Refresh(ctx, "refresh-1"); !errors.Is(err, ErrRefreshRefused) {
		t.Errorf("unknown refresh token: %v", err)
	}
	p.ExpectCode("code", p.Sign(t, ssotest.Person("sub-1", "a@example.com", "app", "user")))
	if _, tokens, err := c.Exchange(ctx, "code", "verifier-verifier-verifier-verifier-verifier", "the-nonce"); err == nil || tokens.AccessToken != "" {
		t.Errorf("a token without the nonce was accepted: %v", err)
	}
	got, err := c.Refresh(ctx, "refresh-1")
	if err != nil || got.AccessToken != "access-2" || got.RefreshToken != "refresh-2" || got.Expiry.IsZero() {
		t.Errorf("refresh: %+v %v", got, err)
	}
	down := New(Config{Issuer: "http://127.0.0.1:1", ClientID: "app"}, outbound.New(false))
	if _, err := down.Refresh(ctx, "refresh-1"); err == nil || errors.Is(err, ErrRefreshRefused) {
		t.Errorf("unreachable provider: %v", err)
	}
}

func TestPendings(t *testing.T) {
	var p Pendings
	a, ok := p.Begin("/next", "fi")
	if !ok || a.State == "" || a.Nonce == "" || len(a.Verifier) < 43 {
		t.Fatalf("begin: %+v", a)
	}
	if got, ok := p.Finish(a.State); !ok || got.Next != "/next" || got.Lang != "fi" {
		t.Fatalf("finish: %+v %v", got, ok)
	}
	if _, ok := p.Finish(a.State); ok {
		t.Error("a state worked twice")
	}
}
