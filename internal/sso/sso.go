// Package sso signs people in through an OpenID Connect provider, such as the Keycloak of JSP-IT Business Suite,
// and checks the provider's access tokens for the suite's summary endpoint.
package sso

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/JSP-IT/equipment-checkout/internal/outbound"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

// Config holds the provider settings.
type Config struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	RedirectURL  string // the app's public base URL + /auth/oidc/callback
}

// Claims is what the app uses from a verified token.
type Claims struct {
	Subject       string
	Email         string
	EmailVerified bool
	Name          string
	Roles         []string // the person's roles for this app's client
	SessionID     string   // the provider's session (sid), or ""
}

// Role maps the token's roles to the app's role. The most privileged known role wins; unknown roles are
// ignored. It returns false when the person has no role in the app.
func (c Claims) Role() (store.Role, bool) {
	best, found := store.Role(""), false
	rank := map[store.Role]int{store.RoleUser: 1, store.RoleAdmin: 2}
	for _, r := range c.Roles {
		role := store.Role(strings.ToLower(strings.TrimSpace(r)))
		if rank[role] > rank[best] {
			best, found = role, true
		}
	}
	return best, found
}

// Identity turns the claims into a store identity with the given role.
func (c Claims) Identity(role store.Role, language string) store.Identity {
	return store.Identity{Subject: c.Subject, Email: c.Email, EmailVerified: c.EmailVerified, Name: c.Name,
		Role: role, Language: language}
}

// ErrUnavailable means the provider could not be reached (discovery failed).
var ErrUnavailable = errors.New("single sign-on provider is not reachable")

// ErrRefreshRefused means the provider answered a refresh with an error: the refresh token is no longer valid.
var ErrRefreshRefused = errors.New("the provider refused the refresh token")

// Client talks to the provider. Discovery happens on first use and is retried until it works, so the app can
// start before the provider is ready.
type Client struct {
	cfg  Config
	http *http.Client

	fetch *http.Client // for the provider's configuration and keys, through keys
	keys  *keyTransport

	mu         sync.Mutex
	provider   *oidc.Provider
	endSession string
}

// New makes a client that reaches the provider through out.
func New(cfg Config, out outbound.Gate) *Client {
	cfg.Issuer = strings.TrimRight(cfg.Issuer, "/")
	fetch := out.Client(15 * time.Second)
	keys := &keyTransport{base: fetch.Transport}
	fetch.Transport = keys
	return &Client{cfg: cfg, http: out.Client(15 * time.Second), fetch: fetch, keys: keys}
}

// IssuerOrigin is the provider's scheme and host, for the Content-Security-Policy.
func (c *Client) IssuerOrigin() string {
	u, err := url.Parse(c.cfg.Issuer)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func (c *Client) ctx(ctx context.Context) context.Context { return oidc.ClientContext(ctx, c.http) }

func (c *Client) discover(ctx context.Context) (*oidc.Provider, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.provider != nil {
		return c.provider, nil
	}
	// The provider keeps this client for fetching its keys.
	ctx, cancel := context.WithTimeout(oidc.ClientContext(ctx, c.fetch), 10*time.Second)
	defer cancel()
	p, err := oidc.NewProvider(ctx, c.cfg.Issuer)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	var extra struct {
		EndSession string `json:"end_session_endpoint"`
	}
	if err := p.Claims(&extra); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	c.provider, c.endSession = p, extra.EndSession
	return p, nil
}

func (c *Client) oauth(p *oidc.Provider) *oauth2.Config {
	return &oauth2.Config{ClientID: c.cfg.ClientID, ClientSecret: c.cfg.ClientSecret, RedirectURL: c.cfg.RedirectURL,
		Endpoint: p.Endpoint(), Scopes: []string{oidc.ScopeOpenID, "profile", "email"}}
}

// AuthCodeURL is where the browser goes to sign in (authorization code flow with PKCE). The provider's pages are asked in
// lang (ui_locales), unless it is empty.
func (c *Client) AuthCodeURL(ctx context.Context, state, nonce, verifier, lang string) (string, error) {
	p, err := c.discover(ctx)
	if err != nil {
		return "", err
	}
	opts := []oauth2.AuthCodeOption{oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)}
	if lang != "" {
		opts = append(opts, oauth2.SetAuthURLParam("ui_locales", lang))
	}
	return c.oauth(p).AuthCodeURL(state, opts...), nil
}

// Tokens are what the provider gives at sign-in: the raw ID token for signing out later, and the person's access
// token, refresh token and the access token's expiry for calls to the suite's dashboard. They are kept on the
// server only, never in the browser or in logs.
type Tokens struct {
	IDToken      string
	AccessToken  string
	RefreshToken string
	Expiry       time.Time // zero when the provider did not tell
}

// Exchange turns the callback's code into the verified claims of the ID token, and returns the tokens.
func (c *Client) Exchange(ctx context.Context, code, verifier, nonce string) (Claims, Tokens, error) {
	p, err := c.discover(ctx)
	if err != nil {
		return Claims{}, Tokens{}, err
	}
	tok, err := c.oauth(p).Exchange(c.ctx(ctx), code, oauth2.VerifierOption(verifier))
	if err != nil {
		return Claims{}, Tokens{}, fmt.Errorf("code exchange: %w", err)
	}
	raw, _ := tok.Extra("id_token").(string)
	if raw == "" {
		return Claims{}, Tokens{}, errors.New("no ID token in the token response")
	}
	idt, err := p.Verifier(&oidc.Config{ClientID: c.cfg.ClientID}).Verify(c.ctx(ctx), raw)
	if err != nil {
		return Claims{}, Tokens{}, fmt.Errorf("ID token: %w", err)
	}
	if idt.Nonce != nonce {
		return Claims{}, Tokens{}, errors.New("ID token: nonce does not match")
	}
	cl, err := c.claims(idt)
	return cl, Tokens{IDToken: raw, AccessToken: tok.AccessToken, RefreshToken: tok.RefreshToken, Expiry: tok.Expiry}, err
}

// Refresh gets a new access token with a refresh token (grant_type=refresh_token). The answer's refresh token
// replaces the old one; when the provider sends none, the old one stays.
func (c *Client) Refresh(ctx context.Context, refreshToken string) (Tokens, error) {
	if refreshToken == "" {
		return Tokens{}, errors.New("no refresh token")
	}
	p, err := c.discover(ctx)
	if err != nil {
		return Tokens{}, err
	}
	// A token without an access token is never valid, so the token source refreshes it.
	tok, err := c.oauth(p).TokenSource(c.ctx(ctx), &oauth2.Token{RefreshToken: refreshToken}).Token()
	if err != nil {
		var refused *oauth2.RetrieveError
		if errors.As(err, &refused) {
			return Tokens{}, fmt.Errorf("%w: %v", ErrRefreshRefused, err)
		}
		return Tokens{}, fmt.Errorf("refresh: %w", err)
	}
	if tok.AccessToken == "" {
		return Tokens{}, errors.New("refresh: no access token in the answer")
	}
	return Tokens{AccessToken: tok.AccessToken, RefreshToken: tok.RefreshToken, Expiry: tok.Expiry}, nil
}

// VerifyAccessToken checks a bearer token for the summary endpoint: signature, issuer, expiry and that the
// audience includes this app's client.
func (c *Client) VerifyAccessToken(ctx context.Context, raw string) (Claims, error) {
	p, err := c.discover(ctx)
	if err != nil {
		return Claims{}, err
	}
	t, err := p.Verifier(&oidc.Config{ClientID: c.cfg.ClientID}).Verify(c.ctx(ctx), raw)
	if err != nil {
		return Claims{}, err
	}
	return c.claims(t)
}

// logoutLeeway is how much the provider's clock may differ from the app's in a logout token.
const logoutLeeway = time.Minute

// VerifyLogoutToken checks a logout token of OpenID Connect Back-Channel Logout and returns the provider's session and
// the person's subject; one of them may be "". The library checks the signature, issuer, audience and expiry, that
// the token has the logout event and a session or a subject, and that it has no nonce, so that an ID token does not do.
// It returns an error wrapping ErrUnavailable when the provider's keys could not be fetched.
func (c *Client) VerifyLogoutToken(ctx context.Context, raw string) (sid, subject string, err error) {
	p, err := c.discover(ctx)
	if err != nil {
		return "", "", err
	}
	failures := c.keys.failures.Load()
	now := time.Now()
	t, err := p.Verifier(&oidc.Config{ClientID: c.cfg.ClientID, Now: func() time.Time { return now.Add(-logoutLeeway) }}).VerifyLogout(ctx, raw)
	if err != nil {
		if c.keys.failures.Load() != failures {
			return "", "", fmt.Errorf("%w: %v", ErrUnavailable, err)
		}
		return "", "", err
	}
	if t.IssuedAt.Unix() <= 0 || t.IssuedAt.After(now.Add(logoutLeeway)) {
		return "", "", errors.New("logout token: iat is missing or in the future")
	}
	return t.SessionID, t.Subject, nil
}

func (c *Client) claims(t *oidc.IDToken) (Claims, error) {
	var raw struct {
		Email             string `json:"email"`
		EmailVerified     any    `json:"email_verified"`
		Name              string `json:"name"`
		PreferredUsername string `json:"preferred_username"`
		SessionID         string `json:"sid"`
		ResourceAccess    map[string]struct {
			Roles []string `json:"roles"`
		} `json:"resource_access"`
	}
	if err := t.Claims(&raw); err != nil {
		return Claims{}, err
	}
	if t.Subject == "" {
		return Claims{}, errors.New("token has no subject")
	}
	cl := Claims{Subject: t.Subject, Email: raw.Email, Name: raw.Name, Roles: raw.ResourceAccess[c.cfg.ClientID].Roles,
		SessionID: raw.SessionID}
	// Some providers send email_verified as a string.
	switch v := raw.EmailVerified.(type) {
	case bool:
		cl.EmailVerified = v
	case string:
		cl.EmailVerified = v == "true"
	}
	if cl.Name == "" {
		cl.Name = raw.PreferredUsername
	}
	return cl, nil
}

// LogoutURL is where the browser goes to end the provider session, or "" if the provider has none.
func (c *Client) LogoutURL(ctx context.Context, idToken, postLogout string) string {
	if _, err := c.discover(ctx); err != nil || c.endSession == "" {
		return ""
	}
	q := url.Values{"client_id": {c.cfg.ClientID}, "post_logout_redirect_uri": {postLogout}}
	if idToken != "" {
		q.Set("id_token_hint", idToken)
	}
	return c.endSession + "?" + q.Encode()
}
