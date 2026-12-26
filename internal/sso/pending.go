package sso

import (
	"crypto/rand"
	"encoding/base64"
	"sync"
	"time"
)

// Pending is a sign-in that waits for the provider's callback.
type Pending struct {
	State    string
	Nonce    string
	Verifier string
	Next     string
	Lang     string // the suite's language, "en" or "fi", or "" when the sign-in address had none
	created  time.Time
}

// Pendings keeps pending sign-ins in memory for ten minutes. Each state works once.
type Pendings struct {
	Now func() time.Time

	mu    sync.Mutex
	items map[string]Pending
}

const (
	pendingTTL = 10 * time.Minute
	maxPending = 10000
)

// RandomToken returns a URL-safe random string with 32 bytes of entropy.
func RandomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand does not fail on supported platforms
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// Begin makes and records a new pending sign-in, which keeps next and lang for the callback. It returns false when too many are waiting.
func (p *Pendings) Begin(next, lang string) (Pending, bool) {
	now := p.now()
	item := Pending{State: RandomToken(), Nonce: RandomToken(), Verifier: RandomToken() + RandomToken(), Next: next,
		Lang: lang, created: now}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.items == nil {
		p.items = map[string]Pending{}
	}
	if len(p.items) >= maxPending {
		for k, v := range p.items {
			if now.Sub(v.created) > pendingTTL {
				delete(p.items, k)
			}
		}
		if len(p.items) >= maxPending {
			return Pending{}, false
		}
	}
	p.items[item.State] = item
	return item, true
}

// Finish takes a pending sign-in by its state.
func (p *Pendings) Finish(state string) (Pending, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	item, ok := p.items[state]
	if !ok {
		return Pending{}, false
	}
	delete(p.items, state)
	if p.now().Sub(item.created) > pendingTTL {
		return Pending{}, false
	}
	return item, true
}

func (p *Pendings) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}
