package suitebar

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestTokenStoreRefreshes(t *testing.T) {
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	var calls atomic.Int32
	s := &TokenStore{MaxAge: time.Hour, Now: func() time.Time { return now },
		Refresh: func(_ context.Context, refresh string) (Tokens, error) {
			n := calls.Add(1)
			time.Sleep(20 * time.Millisecond) // long enough for the other callers to queue up
			return Tokens{Access: fmt.Sprintf("access-%d", n+1), Expiry: now.Add(5 * time.Minute)}, nil
		}}
	ctx := context.Background()
	if _, err := s.Access(ctx, "nobody"); !errors.Is(err, ErrNoToken) {
		t.Errorf("unknown session: %v", err)
	}

	// A token valid for longer than 30 seconds is used as it is.
	s.Put("a", Tokens{Access: "access-1", Refresh: "refresh-1", Expiry: now.Add(31 * time.Second)})
	if tok, err := s.Access(ctx, "a"); tok != "access-1" || err != nil || calls.Load() != 0 {
		t.Errorf("valid token: %q %v, %d refreshes", tok, err, calls.Load())
	}

	// Within 30 seconds of expiry it is refreshed once, however many ask at the same time.
	s.Put("a", Tokens{Access: "access-1", Refresh: "refresh-1", Expiry: now.Add(30 * time.Second)})
	var wg sync.WaitGroup
	got := make([]string, 8)
	for i := range got {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[i], _ = s.Access(ctx, "a")
		}()
	}
	wg.Wait()
	for _, tok := range got {
		if tok != "access-2" {
			t.Errorf("token %q", tok)
		}
	}
	if calls.Load() != 1 {
		t.Errorf("%d refreshes, want 1", calls.Load())
	}

	// A refresh that did not reach the provider keeps the tokens for the next try; a refused one forgets them.
	failing := &TokenStore{MaxAge: time.Hour, Now: func() time.Time { return now }}
	failing.Refresh = func(context.Context, string) (Tokens, error) { return Tokens{}, errors.New("connection refused") }
	failing.Put("b", Tokens{Access: "x", Refresh: "r", Expiry: now})
	if _, err := failing.Access(ctx, "b"); !errors.Is(err, ErrNoToken) || !failing.Has("b") {
		t.Errorf("network failure: %v, kept %v", err, failing.Has("b"))
	}
	failing.Refresh = func(context.Context, string) (Tokens, error) {
		return Tokens{}, fmt.Errorf("%w: invalid_grant", ErrRefused)
	}
	if _, err := failing.Access(ctx, "b"); !errors.Is(err, ErrNoToken) || failing.Has("b") {
		t.Errorf("refused: %v, kept %v", err, failing.Has("b"))
	}
	// Without a refresh token an expiring token is forgotten.
	failing.Put("c", Tokens{Access: "x", Expiry: now})
	if _, err := failing.Access(ctx, "c"); !errors.Is(err, ErrNoToken) || failing.Has("c") {
		t.Errorf("no refresh token: %v", err)
	}
	// A refresh answer without a new refresh token keeps the old one.
	keep := &TokenStore{Now: func() time.Time { return now }}
	var seen []string
	keep.Refresh = func(_ context.Context, refresh string) (Tokens, error) {
		seen = append(seen, refresh)
		return Tokens{Access: "new", Expiry: now}, nil
	}
	keep.Put("d", Tokens{Access: "old", Refresh: "refresh-d", Expiry: now})
	keep.Access(ctx, "d")
	keep.Access(ctx, "d")
	if strings.Join(seen, ",") != "refresh-d,refresh-d" {
		t.Errorf("refresh tokens used: %v", seen)
	}
}

func TestTokenStoreForgets(t *testing.T) {
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	s := &TokenStore{MaxAge: time.Hour, Now: func() time.Time { return now }}
	s.Put("a", Tokens{Access: "a"})
	s.Put("", Tokens{Access: "x"})
	s.Put("empty", Tokens{})
	if !s.Has("a") || s.Has("") || s.Has("empty") {
		t.Error("Put")
	}
	if tok, err := s.Access(context.Background(), "a"); tok != "a" || err != nil {
		t.Errorf("a token without an expiry: %q %v", tok, err)
	}
	s.Delete("a")
	if s.Has("a") {
		t.Error("Delete")
	}
	// Tokens of sessions that ended without a sign-out go after the longest session.
	s.Put("old", Tokens{Access: "old"})
	now = now.Add(2 * time.Hour)
	if s.Has("old") {
		t.Error("an old token is still there")
	}
	s.Put("new", Tokens{Access: "new"})
	s.mu.Lock()
	_, kept := s.entries["old"]
	s.mu.Unlock()
	if kept {
		t.Error("old tokens are not swept")
	}
}

func unread(n int) string { return fmt.Sprintf("%d unread (own words)", n) }

func TestParse(t *testing.T) {
	const public = "https://apps.example.com"
	bar, err := Parse([]byte(`{"contract":1,"unread":3,"unreadText":"3 unread","complete":false,
		"panelUrl":"https://apps.example.com/notifications","messages":[
		{"id":7,"severity":"warning","text":"  Service break  ","link":"https://status.example.com/","ends":"2026-12-13T08:00:00Z"},
		{"id":8,"severity":"danger","text":"Info","link":null},
		{"id":9,"text":"Line\u0007bell"},
		{"id":10,"text":"Credentials","link":"https://user:pw@example.com/"},
		{"id":11,"text":"Relative","link":"/news"},
		"not an object"]}`), public, unread)
	if err != nil {
		t.Fatal(err)
	}
	if bar.Unread != 3 || bar.UnreadText != "3 unread" || bar.Complete || bar.PanelURL != public+"/notifications" || len(bar.Messages) != 4 {
		t.Fatalf("bar: %+v", bar)
	}
	m := bar.Messages
	if m[0].ID != 7 || m[0].Severity != "warning" || m[0].Text != "Service break" || m[0].Link == nil || *m[0].Link != "https://status.example.com/" {
		t.Errorf("message 7: %+v", m[0])
	}
	if m[1].Severity != "info" || m[1].Link != nil {
		t.Errorf("message 8: %+v", m[1])
	}
	if m[2].ID != 10 || m[2].Link != nil || m[3].ID != 11 || m[3].Link != nil {
		t.Errorf("links: %+v %+v", m[2], m[3])
	}

	// Missing or invalid optional fields get defaults.
	bar, err = Parse([]byte(`{"contract":1,"unread":0,"panelUrl":"https://apps.example.com.evil.example/x","messages":"none"}`), public+"/", unread)
	if err != nil || bar.UnreadText != "0 unread (own words)" || !bar.Complete || bar.PanelURL != public+"/notifications" ||
		bar.Messages == nil || len(bar.Messages) != 0 {
		t.Errorf("defaults: %+v, %v", bar, err)
	}
	bar, _ = Parse([]byte(`{"contract":1,"unread":2,"unreadText":"","panelUrl":"javascript:alert(1)"}`), public, unread)
	if bar.UnreadText != "2 unread (own words)" || bar.PanelURL != public+"/notifications" {
		t.Errorf("empty unreadText, bad panel: %+v", bar)
	}
	bar, _ = Parse([]byte(`{"contract":1,"unread":2,"panelUrl":"https://apps.example.com/notifications?x=1"}`), public, unread)
	if bar.PanelURL != "https://apps.example.com/notifications?x=1" {
		t.Errorf("panel under SUITE_URL: %q", bar.PanelURL)
	}

	// Only the languages of the suite are passed on.
	for raw, want := range map[string]string{`"fi"`: "fi", `"en"`: "en", `"sv"`: "", `"FI"`: "", `""`: "", `null`: "", `1`: "", `["fi"]`: ""} {
		bar, err := Parse([]byte(`{"contract":1,"unread":0,"language":`+raw+`}`), public, unread)
		if err != nil || bar.Language != want {
			t.Errorf("language %s: %+v, %v", raw, bar, err)
		}
	}

	for _, bad := range []string{``, `null`, `[]`, `"text"`, `{}`, `{"contract":"1","unread":1}`, `{"contract":1}`,
		`{"contract":1,"unread":-2}`, `{"contract":1,"unread":1.5}`, `{"contract":1,"unread":1e3}`, `{"contract":1,"unread":99999999999}`} {
		if _, err := Parse([]byte(bad), public, unread); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}
