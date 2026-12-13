// Package suitebar gives the register's pages the bar of JSP-IT Business Suite: the person's number of unread
// notifications and the administrators' messages. The server asks the suite's dashboard with the person's own
// access token, which it keeps in memory per session, never in the browser or in logs (integration contract,
// "Suite bar" and "Calls between apps").
package suitebar

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Tokens are a person's tokens from single sign-on.
type Tokens struct {
	Access  string
	Refresh string
	Expiry  time.Time // zero: the provider did not tell, and the token is used as it is
}

// RefreshFunc gets new tokens with a refresh token (grant_type=refresh_token). It returns an error wrapping
// ErrRefused when the provider refused the refresh token.
type RefreshFunc func(ctx context.Context, refreshToken string) (Tokens, error)

var (
	// ErrNoToken means the session has no usable access token: a password sign-in, a session from before the
	// register kept tokens or from before a restart, or a refresh the provider refused.
	ErrNoToken = errors.New("no access token for the session")
	// ErrRefused is wrapped by a RefreshFunc when the provider refused the refresh token.
	ErrRefused = errors.New("the provider refused the refresh token")
)

// refreshMargin: an access token that expires within it is refreshed before use.
const refreshMargin = 30 * time.Second

// TokenStore keeps the tokens of single sign-on sessions in memory, keyed by the session (its token hash). A
// restart forgets them: the bar then stays away until the person signs in again.
type TokenStore struct {
	Refresh RefreshFunc
	// MaxAge drops tokens of sessions that have ended without a sign-out: the longest a session lasts.
	MaxAge time.Duration
	Now    func() time.Time

	mu      sync.Mutex
	entries map[string]*tokenEntry
}

type tokenEntry struct {
	mu     sync.Mutex // one refresh per session at a time
	tokens Tokens
	stored time.Time
	gone   bool
}

func (s *TokenStore) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Put keeps the tokens of a session, replacing earlier ones.
func (s *TokenStore) Put(key string, t Tokens) {
	if key == "" || t.Access == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if s.entries == nil {
		s.entries = map[string]*tokenEntry{}
	}
	for k, e := range s.entries {
		if s.MaxAge > 0 && now.Sub(e.stored) > s.MaxAge {
			delete(s.entries, k)
		}
	}
	s.entries[key] = &tokenEntry{tokens: t, stored: now}
}

// Delete forgets the tokens of a session (at sign-out).
func (s *TokenStore) Delete(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e := s.entries[key]; e != nil {
		delete(s.entries, key)
	}
}

// Has tells whether the session has tokens.
func (s *TokenStore) Has(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entries[key]
	return e != nil && (s.MaxAge <= 0 || s.now().Sub(e.stored) <= s.MaxAge)
}

// Access returns the session's access token, refreshed first when it expires within 30 seconds. Concurrent
// callers of one session wait for the same refresh. A refused refresh forgets the tokens; another failure (the
// provider not reachable) keeps them for the next try.
func (s *TokenStore) Access(ctx context.Context, key string) (string, error) {
	s.mu.Lock()
	e := s.entries[key]
	s.mu.Unlock()
	if e == nil {
		return "", ErrNoToken
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.gone {
		return "", ErrNoToken
	}
	if e.tokens.Expiry.IsZero() || e.tokens.Expiry.Sub(s.now()) > refreshMargin {
		return e.tokens.Access, nil
	}
	if e.tokens.Refresh == "" || s.Refresh == nil {
		s.drop(key, e)
		return "", ErrNoToken
	}
	t, err := s.Refresh(ctx, e.tokens.Refresh)
	if err != nil {
		if errors.Is(err, ErrRefused) {
			s.drop(key, e)
		}
		return "", fmt.Errorf("%w: %v", ErrNoToken, err)
	}
	if t.Access == "" {
		return "", ErrNoToken
	}
	if t.Refresh == "" {
		t.Refresh = e.tokens.Refresh
	}
	e.tokens = t
	return t.Access, nil
}

// drop forgets e, if it is still the session's entry. The caller holds e.mu.
func (s *TokenStore) drop(key string, e *tokenEntry) {
	e.gone = true
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.entries[key] == e {
		delete(s.entries, key)
	}
}
