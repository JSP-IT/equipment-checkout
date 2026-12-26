package suitebar

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/JSP-IT/equipment-checkout/internal/outbound"
)

// Bar is the suite bar of one person, checked and cleaned from the dashboard's answer.
type Bar struct {
	Unread     int       `json:"unread"`
	UnreadText string    `json:"unreadText"`
	Complete   bool      `json:"complete"`
	PanelURL   string    `json:"panelUrl"`
	Messages   []Message `json:"messages"`
	// Language is the language the person chose in the suite, "en" or "fi", or "" when the dashboard gave none.
	Language string `json:"language,omitempty"`
}

// Message is an administrators' message, shown as a banner.
type Message struct {
	ID       int64   `json:"id"`
	Severity string  `json:"severity"` // "info" or "warning"
	Text     string  `json:"text"`
	Link     *string `json:"link"` // an http or https address, or null
}

// Limits of the dashboard's answer.
const (
	maxBody        = 64 << 10
	maxUnreadText  = 40
	maxMessages    = 10
	maxMessageText = 500
	maxLink        = 2000
	maxUnread      = 1 << 30
)

// Client asks the suite's dashboard for the bar and forwards dismissals, with the person's own access token.
type Client struct {
	PublicURL   string        // SUITE_URL: the dashboard's address in the browser
	InternalURL string        // SUITE_INTERNAL_URL, or SUITE_URL: the dashboard's address for the server
	Out         outbound.Gate // every call goes through it
	Tokens      *TokenStore
	Timeout     time.Duration // per call to the dashboard (and per token refresh)
	CacheFor    time.Duration // how long an answer is reused for a session
	Now         func() time.Time

	mu    sync.Mutex
	cache map[cacheKey]cached
	drops int // how many times kept answers have been dropped: an answer asked before a drop is old
	// unheard has the language a session chose here while the dashboard has not confirmed it. Until it does, the
	// dashboard's own language is an older choice and is left out of the bar.
	unheard map[string]string
}

type cacheKey struct{ session, lang string }

type cached struct {
	bar *Bar // nil: the dashboard gave no bar
	at  time.Time
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Client) client() *http.Client {
	// Redirects are not followed: the token goes only to the configured address.
	return c.Out.Direct()
}

// Bar returns the person's bar in lang, or nil when there is none: no token for the session, or the dashboard
// refused, did not answer in time or answered something invalid. unreadText gives the words for a count when
// the dashboard's own are missing or invalid. An answer, also no bar, is reused for CacheFor.
func (c *Client) Bar(ctx context.Context, session, lang string, unreadText func(int) string) *Bar {
	if session == "" || !c.Tokens.Has(session) {
		return nil
	}
	key := cacheKey{session, lang}
	c.mu.Lock()
	if hit, ok := c.cache[key]; ok && c.now().Sub(hit.at) < c.CacheFor {
		c.mu.Unlock()
		return hit.bar
	}
	drops := c.drops
	c.mu.Unlock()

	tctx, cancel := context.WithTimeout(ctx, c.Timeout)
	token, err := c.Tokens.Access(tctx, session)
	cancel()
	if err != nil {
		return nil
	}
	bar := c.fetch(ctx, token, lang, unreadText)
	c.mu.Lock()
	defer c.mu.Unlock()
	if bar != nil && bar.Language != "" {
		if chosen, ok := c.unheard[session]; ok && chosen == bar.Language {
			delete(c.unheard, session)
		} else if ok || c.drops != drops {
			bar.Language = ""
		}
	}
	if c.drops != drops || (bar != nil && bar.Language != "" && bar.Language != lang) {
		return bar // old already, or it changes the language: a kept one could change it back later
	}
	now := c.now()
	if c.cache == nil {
		c.cache = map[cacheKey]cached{}
	}
	for k, v := range c.cache {
		if now.Sub(v.at) >= c.CacheFor {
			delete(c.cache, k)
		}
	}
	c.cache[key] = cached{bar: bar, at: now}
	return bar
}

func (c *Client) fetch(ctx context.Context, token, lang string, unreadText func(int) string) *Bar {
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.InternalURL+"/api/suite-bar", nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept-Language", lang)
	req.Header.Set("Accept", "application/json")
	resp, err := c.client().Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, io.LimitReader(resp.Body, maxBody))
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		return nil
	}
	bar, err := Parse(body, c.PublicURL, unreadText)
	if err != nil {
		return nil
	}
	return bar
}

// Dismiss forwards the dismissal of a message to the dashboard. The session's cached answer is dropped, so the
// next bar is fresh. Failures are ignored: the banner goes away for this page anyway.
func (c *Client) Dismiss(ctx context.Context, session, lang string, id int64) {
	c.forgetCache(session)
	if id <= 0 || !c.Tokens.Has(session) {
		return
	}
	tctx, cancel := context.WithTimeout(ctx, c.Timeout)
	token, err := c.Tokens.Access(tctx, session)
	cancel()
	if err != nil {
		return
	}
	ctx, cancel = context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.InternalURL+"/api/suite-bar/messages/"+strconv.FormatInt(id, 10)+"/dismiss", nil)
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept-Language", lang)
	req.Header.Set("Accept", "application/json")
	resp, err := c.client().Do(req)
	if err != nil {
		return
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, maxBody))
	resp.Body.Close()
}

// SetLanguage tells the dashboard the language the person chose in the app, with their own token, in at most Timeout.
// The session's kept answer is dropped, so that it does not turn the language back. Failures are ignored.
func (c *Client) SetLanguage(ctx context.Context, session, lang string) {
	c.forgetCache(session)
	if !c.Tokens.Has(session) {
		return
	}
	c.mu.Lock()
	if c.unheard == nil {
		c.unheard = map[string]string{}
	}
	for k := range c.unheard {
		if !c.Tokens.Has(k) {
			delete(c.unheard, k) // the session has ended
		}
	}
	c.unheard[session] = lang
	c.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	if !c.putLanguage(ctx, session, lang) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.drops++ // a bar asked before the dashboard knew has the older language
	if c.unheard[session] == lang {
		delete(c.unheard, session)
	}
}

func (c *Client) putLanguage(ctx context.Context, session, lang string) bool {
	token, err := c.Tokens.Access(ctx, session)
	if err != nil {
		return false
	}
	body, err := json.Marshal(map[string]string{"language": lang})
	if err != nil {
		return false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.InternalURL+"/api/suite-bar/language", bytes.NewReader(body))
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := c.client().Do(req)
	if err != nil {
		return false
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, maxBody))
	resp.Body.Close()
	return resp.StatusCode == http.StatusNoContent
}

// Forget drops the session's tokens and cached answers (at sign-out).
func (c *Client) Forget(session string) {
	c.Tokens.Delete(session)
	c.forgetCache(session)
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.unheard, session)
}

func (c *Client) forgetCache(session string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.drops++
	for k := range c.cache {
		if k.session == session {
			delete(c.cache, k)
		}
	}
}

var errInvalid = errors.New("invalid suite bar answer")

// Parse checks the dashboard's answer. The answer is refused as a whole when it is not an object of contract 1 with a
// non-negative whole number unread; any other field that is invalid is dropped or replaced: unreadText with
// unreadText(unread), panelUrl with <publicURL>/notifications, a message without a positive id or a text of 1 to 500
// characters is left out, a language other than en or fi is left out, a severity other than info or warning is read
// as info, and a link that is not an http or https address is left out. At most 10 messages are kept.
func Parse(body []byte, publicURL string, unreadText func(int) string) (*Bar, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(body, &top); err != nil || top == nil {
		return nil, errInvalid
	}
	if n, ok := intField(top["contract"]); !ok || n != 1 {
		return nil, errInvalid
	}
	unread, ok := intField(top["unread"])
	if !ok || unread < 0 || unread > maxUnread {
		return nil, errInvalid
	}
	bar := &Bar{Unread: int(unread), Complete: true, Messages: []Message{}}
	if s, ok := stringField(top["unreadText"]); ok && validText(s, maxUnreadText) {
		bar.UnreadText = strings.TrimSpace(s)
	} else if unreadText != nil {
		bar.UnreadText = unreadText(bar.Unread)
	}
	if bytes.Equal(bytes.TrimSpace(top["complete"]), []byte("false")) {
		bar.Complete = false
	}
	if s, ok := stringField(top["language"]); ok && (s == "en" || s == "fi") {
		bar.Language = s
	}
	public := strings.TrimRight(publicURL, "/")
	bar.PanelURL = public + "/notifications"
	if s, ok := stringField(top["panelUrl"]); ok && webAddress(s) && (s == public || strings.HasPrefix(s, public+"/")) {
		bar.PanelURL = s
	}
	var list []json.RawMessage
	if err := json.Unmarshal(top["messages"], &list); err == nil {
		seen := map[int64]bool{}
		for _, raw := range list {
			if len(bar.Messages) == maxMessages {
				break
			}
			if m, ok := parseMessage(raw); ok && !seen[m.ID] {
				seen[m.ID] = true
				bar.Messages = append(bar.Messages, m)
			}
		}
	}
	return bar, nil
}

func parseMessage(raw json.RawMessage) (Message, bool) {
	var f map[string]json.RawMessage
	if err := json.Unmarshal(raw, &f); err != nil || f == nil {
		return Message{}, false
	}
	id, ok := intField(f["id"])
	if !ok || id <= 0 {
		return Message{}, false
	}
	text, ok := stringField(f["text"])
	if !ok || !validText(text, maxMessageText) {
		return Message{}, false
	}
	m := Message{ID: id, Severity: "info", Text: strings.TrimSpace(text)}
	if s, ok := stringField(f["severity"]); ok && s == "warning" {
		m.Severity = "warning"
	}
	if s, ok := stringField(f["link"]); ok && len(s) <= maxLink && webAddress(s) {
		m.Link = &s
	}
	return m, true
}

// intField reads a JSON whole number (not a string).
func intField(raw json.RawMessage) (int64, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] == '"' {
		return 0, false
	}
	var n json.Number
	if err := json.Unmarshal(raw, &n); err != nil {
		return 0, false
	}
	i, err := strconv.ParseInt(n.String(), 10, 64)
	return i, err == nil
}

// stringField reads a JSON string.
func stringField(raw json.RawMessage) (string, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '"' {
		return "", false
	}
	var s string
	err := json.Unmarshal(raw, &s)
	return s, err == nil
}

// validText accepts text of 1 to max characters without control characters other than line breaks and tabs.
func validText(s string, max int) bool {
	t := strings.TrimSpace(s)
	if t == "" || !utf8.ValidString(t) || utf8.RuneCountInString(t) > max {
		return false
	}
	for _, r := range t {
		if unicode.IsControl(r) && r != '\n' && r != '\t' && r != '\r' {
			return false
		}
	}
	return true
}

// webAddress accepts an absolute http or https address with a host and without credentials.
func webAddress(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	return scheme == "http" || scheme == "https"
}
