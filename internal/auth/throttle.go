package auth

import (
	"strings"
	"sync"
	"time"
)

// Throttle limits failed sign-ins: after Limit failures within Window for the same key (an address or an email
// address), further attempts for that key are refused until the window has passed.
type Throttle struct {
	Limit  int
	Window time.Duration
	Now    func() time.Time

	mu       sync.Mutex
	failures map[string][]time.Time
}

// NewThrottle returns a throttle allowing limit failures per window.
func NewThrottle(limit int, window time.Duration) *Throttle {
	return &Throttle{Limit: limit, Window: window, Now: time.Now, failures: map[string][]time.Time{}}
}

func (t *Throttle) recent(key string, now time.Time) []time.Time {
	list := t.failures[key]
	i := 0
	for i < len(list) && now.Sub(list[i]) >= t.Window {
		i++
	}
	list = list[i:]
	if len(list) == 0 {
		delete(t.failures, key)
	} else {
		t.failures[key] = list
	}
	return list
}

// Blocked reports whether any of the keys has too many recent failures.
func (t *Throttle) Blocked(keys ...string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.Now()
	for _, k := range keys {
		if len(t.recent(strings.ToLower(k), now)) >= t.Limit {
			return true
		}
	}
	return false
}

// Fail records a failed attempt for the keys.
func (t *Throttle) Fail(keys ...string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.Now()
	for _, k := range keys {
		k = strings.ToLower(k)
		t.failures[k] = append(t.recent(k, now), now)
	}
	// Keep memory bounded if someone sprays many keys.
	if len(t.failures) > 10000 {
		for k := range t.failures {
			t.recent(k, now)
		}
	}
}

// Reset forgets the failures of the keys after a successful sign-in.
func (t *Throttle) Reset(keys ...string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, k := range keys {
		delete(t.failures, strings.ToLower(k))
	}
}
