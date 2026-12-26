package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/auth"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

// connected is the environment of a server that is connected to everything at address.
func connected(address string) map[string]string {
	host, port, _ := net.SplitHostPort(address)
	return map[string]string{
		"OIDC_ISSUER": "http://" + address + "/realms/suite", "OIDC_CLIENT_ID": "app", "OIDC_CLIENT_SECRET": "oidc-value",
		"OIDC_PROVIDER_NAME": "Work account", "AUTH_LOCAL_LOGIN": "false", "SUITE_URL": "http://" + address,
		"SUITE_INTERNAL_URL": "http://" + address, "WEBHOOK_INTERVAL_SECONDS": "5", "SMTP_HOST": host, "SMTP_PORT": port,
		"SMTP_SECURITY": "starttls", "SMTP_USERNAME": "mailer", "SMTP_PASSWORD_FILE": "/no/such/file",
		"SMTP_FROM": "app@example.com", "BASE_URL": "http://app.example.test",
	}
}

func TestIsolatedModeIgnoresTheOutboundSettings(t *testing.T) {
	m := connected("127.0.0.1:9")
	m["ISOLATED_MODE"] = "true"
	m["SMTP_SECURITY"] = "carrier pigeon" // not even checked
	c, err := loadConfig(env(m))
	if err != nil {
		t.Fatal(err)
	}
	if !c.Isolated || c.SSO.Issuer != "" || c.SSO.ClientSecret != "" || !c.LocalLogin || c.SuiteURL != "" || c.SuiteInternalURL != "" ||
		c.SMTP.Enabled() || c.SMTP.Password != "" || c.BaseURL != "http://app.example.test" {
		t.Errorf("config: %+v", c)
	}
	want := []string{"AUTH_LOCAL_LOGIN", "OIDC_CLIENT_ID", "OIDC_CLIENT_SECRET", "OIDC_ISSUER", "OIDC_PROVIDER_NAME", "SMTP_FROM",
		"SMTP_HOST", "SMTP_PASSWORD_FILE", "SMTP_PORT", "SMTP_SECURITY", "SMTP_USERNAME", "SUITE_INTERNAL_URL", "SUITE_URL", "WEBHOOK_INTERVAL_SECONDS"}
	got := slices.Clone(c.Ignored)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("ignored settings:\n got %v\nwant %v", got, want)
	}
	// A setting that changes nothing is not named.
	c, err = loadConfig(env(map[string]string{"ISOLATED_MODE": "true", "AUTH_LOCAL_LOGIN": "true"}))
	if err != nil || len(c.Ignored) != 0 {
		t.Errorf("nothing to ignore: %v, %v", c.Ignored, err)
	}
}

func TestIsolatedModeValue(t *testing.T) {
	for _, v := range []string{"yes please", "2", "on"} {
		if _, err := loadConfig(env(map[string]string{"ISOLATED_MODE": v})); err == nil || !strings.Contains(err.Error(), "ISOLATED_MODE must be true or false") {
			t.Errorf("ISOLATED_MODE=%s: %v", v, err)
		}
	}
	for _, v := range []string{"", "false"} {
		m := connected("127.0.0.1:9")
		m["ISOLATED_MODE"], m["SMTP_PASSWORD_FILE"], m["SMTP_PASSWORD"] = v, "", "smtp-value"
		c, err := loadConfig(env(m))
		if err != nil {
			t.Fatal(err)
		}
		if c.Isolated || len(c.Ignored) != 0 || c.SSO.Issuer == "" || c.LocalLogin || c.SuiteURL == "" || !c.SMTP.Enabled() {
			t.Errorf("ISOLATED_MODE=%q changes the configuration: %+v", v, c)
		}
	}
}

func TestIsolatedModeWayIn(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx := context.Background()
	const password = "a long enough password"
	newStore := func(users ...store.User) *store.Store {
		st, err := store.Open(":memory:")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { st.Close() })
		for _, u := range users {
			u.Language, u.Name = "en", u.Email
			if _, err := st.CreateUser(ctx, u); err != nil {
				t.Fatal(err)
			}
		}
		return st
	}
	// Everybody has used single sign-on: nobody has a password.
	ssoAdmin := store.User{Email: "boss@example.com", Role: store.RoleAdmin, Active: true}
	other := store.User{Email: "other@example.com", Role: store.RoleUser, Active: true}
	former := store.User{Email: "former@example.com", Role: store.RoleAdmin}
	cfg := func(email string) config {
		return config{Isolated: true, AdminEmail: email, AdminPassword: password, AdminName: "Admin", DefaultLang: "en"}
	}
	canSignIn := func(st *store.Store, email string) bool {
		u, err := st.UserByEmail(ctx, email)
		return err == nil && u.Active && u.Role == store.RoleAdmin && auth.CheckPassword(u.PasswordHash, password)
	}

	st := newStore(ssoAdmin, other, former)
	if err := bootstrap(ctx, config{Isolated: true}, st, log); err == nil || !strings.Contains(err.Error(), "ADMIN_EMAIL") {
		t.Errorf("no way in, and no settings for one: %v", err)
	}
	for _, email := range []string{other.Email, former.Email} {
		if err := bootstrap(ctx, cfg(email), st, log); err == nil {
			t.Errorf("%s got the administrator's rights", email)
		}
		if u, _ := st.UserByEmail(ctx, email); u.HasPassword() {
			t.Errorf("%s got a password", email)
		}
	}
	short := cfg(ssoAdmin.Email)
	short.AdminPassword = "short"
	if err := bootstrap(ctx, short, st, log); err == nil {
		t.Error("a short password was accepted")
	}
	if err := bootstrap(ctx, cfg(ssoAdmin.Email), st, log); err != nil || !canSignIn(st, ssoAdmin.Email) {
		t.Errorf("an existing administrator cannot sign in: %v", err)
	}
	// Now that there is a way in, the settings change nothing any more.
	if err := bootstrap(ctx, cfg("second@example.com"), st, log); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.CountUsers(ctx); n != 3 {
		t.Errorf("%d users", n)
	}

	st = newStore(ssoAdmin, other)
	if err := bootstrap(ctx, cfg("new@example.com"), st, log); err != nil || !canSignIn(st, "new@example.com") {
		t.Errorf("a new administrator cannot sign in: %v", err)
	}

	// Outside isolated mode nobody gets a password.
	st = newStore(ssoAdmin)
	usual := cfg(ssoAdmin.Email)
	usual.Isolated = false
	if err := bootstrap(ctx, usual, st, log); err != nil || canSignIn(st, ssoAdmin.Email) {
		t.Errorf("a password was set outside isolated mode: %v", err)
	}
}

// buffer is a log that the server and the test use at the same time.
type buffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *buffer) Write(p []byte) (int, error) { b.mu.Lock(); defer b.mu.Unlock(); return b.b.Write(p) }
func (b *buffer) String() string              { b.mu.Lock(); defer b.mu.Unlock(); return b.b.String() }

// The whole server, with every outbound setting given: it starts, people sign in with a password, and the address of
// all the settings gets no connection.
func TestIsolatedServer(t *testing.T) {
	outside, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer outside.Close()
	var connections atomic.Int32
	go func() {
		for {
			c, err := outside.Accept()
			if err != nil {
				return
			}
			connections.Add(1)
			c.Close()
		}
	}()
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(free.Addr().String())
	free.Close()

	m := connected(outside.Addr().String())
	m["ISOLATED_MODE"], m["PORT"], m["DATABASE_PATH"] = "true", port, filepath.Join(t.TempDir(), "app.db")
	m["ADMIN_EMAIL"], m["ADMIN_PASSWORD"], m["DEMO_DATA"] = "admin@example.com", "a long enough password", "true"
	cfg, err := loadConfig(env(m))
	if err != nil {
		t.Fatal(err)
	}
	var log buffer
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, cfg, slog.New(slog.NewTextHandler(&log, nil))) }()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Errorf("serve: %v", err)
		}
	}()
	base := "http://127.0.0.1:" + port
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var resp *http.Response
	for range 100 {
		if resp, err = client.Get(base + "/healthz"); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("the server does not answer: %v\n%s", err, log.String())
	}
	resp.Body.Close()
	resp, err = client.PostForm(base+"/login", url.Values{"email": {"admin@example.com"}, "password": {"a long enough password"}})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || len(resp.Cookies()) == 0 {
		t.Errorf("sign-in with a password: status %d", resp.StatusCode)
	}
	req, _ := http.NewRequest(http.MethodGet, base+"/api/suite/summary", nil)
	req.Header.Set("Authorization", "Bearer x.y.z")
	if resp, err = client.Do(req); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("suite endpoint: status %d", resp.StatusCode)
	}
	text := log.String()
	if strings.Count(text, "isolated mode:") != 1 || !strings.Contains(text, "OIDC_ISSUER") || !strings.Contains(text, "SMTP_PASSWORD_FILE") ||
		strings.Contains(text, "oidc-value") || strings.Contains(text, outside.Addr().String()) || strings.Contains(text, "/no/such/file") {
		t.Errorf("the log does not name the ignored settings once, or tells their values:\n%s", text)
	}
	if n := connections.Load(); n != 0 {
		t.Errorf("%d connections from an isolated server", n)
	}
}
