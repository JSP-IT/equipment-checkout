// Package ssotest is a fake OpenID Connect provider for tests: discovery, a key set, a token endpoint and
// signed tokens, all on a local httptest server.
package ssotest

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
)

// Provider is the fake provider.
type Provider struct {
	*httptest.Server
	key   *rsa.PrivateKey
	other *rsa.PrivateKey // a key the provider does not publish

	mu    sync.Mutex
	codes map[string]string // code -> ID token
}

// New starts a provider that stops with the test.
func New(t testing.TB) *Provider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &Provider{key: key, other: other, codes: map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{
			"issuer":                                p.URL,
			"authorization_endpoint":                p.URL + "/auth",
			"token_endpoint":                        p.URL + "/token",
			"jwks_uri":                              p.URL + "/jwks",
			"end_session_endpoint":                  p.URL + "/logout",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "test", Algorithm: "RS256", Use: "sig"}}})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		idToken, ok := p.codes[r.PostFormValue("code")]
		delete(p.codes, r.PostFormValue("code"))
		p.mu.Unlock()
		if !ok || r.PostFormValue("code_verifier") == "" {
			w.WriteHeader(http.StatusBadRequest)
			writeJSON(w, map[string]string{"error": "invalid_grant"})
			return
		}
		writeJSON(w, map[string]any{"access_token": "opaque", "token_type": "Bearer", "expires_in": 300, "id_token": idToken})
	})
	p.Server = httptest.NewServer(mux)
	t.Cleanup(p.Close)
	return p
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// Claims are token claims. Sign fills in iss, iat and exp when they are missing.
type Claims map[string]any

// Sign makes a token signed with the published key.
func (p *Provider) Sign(t testing.TB, c Claims) string { return p.sign(t, p.key, c) }

// SignWithUnknownKey makes a token signed with a key the provider does not publish.
func (p *Provider) SignWithUnknownKey(t testing.TB, c Claims) string { return p.sign(t, p.other, c) }

func (p *Provider) sign(t testing.TB, key *rsa.PrivateKey, c Claims) string {
	t.Helper()
	now := time.Now()
	full := Claims{"iss": p.URL, "iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix()}
	for k, v := range c {
		full[k] = v
	}
	payload, err := json.Marshal(full)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: "test"}},
		(&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		t.Fatal(err)
	}
	obj, err := signer.Sign(payload)
	if err != nil {
		t.Fatal(err)
	}
	s, err := obj.CompactSerialize()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// ExpectCode makes the token endpoint answer code with idToken, once.
func (p *Provider) ExpectCode(code, idToken string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.codes[code] = idToken
}

// Person returns typical claims of a person with roles for a client.
func Person(sub, email, clientID string, roles ...string) Claims {
	r := make([]any, len(roles))
	for i, v := range roles {
		r[i] = v
	}
	return Claims{"sub": sub, "email": email, "email_verified": true, "name": "Test " + sub,
		"aud": clientID, "azp": clientID,
		"resource_access": map[string]any{clientID: map[string]any{"roles": r}}}
}
