package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/store"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestLoadConfigDefaults(t *testing.T) {
	c, err := loadConfig(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.Host != "127.0.0.1" || c.Port != "8080" || c.DefaultLang != "en" || c.CookieSecure || c.SMTP.Enabled() ||
		c.ReminderEvery != time.Hour || c.SessionIdle != 8*time.Hour || c.WebhookEvery != 15*time.Second ||
		c.SSO.ClientID != "equipment-checkout" || c.DatabasePath != filepath.Join("data", "checkout.db") {
		t.Errorf("defaults: %+v", c)
	}
}

func TestLoadConfig(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "smtp-password")
	os.WriteFile(secret, []byte("s3cret\n"), 0o600)
	c, err := loadConfig(env(map[string]string{"BASE_URL": "https://lending.example.com/", "DEFAULT_LANGUAGE": "fi",
		"SMTP_HOST": "smtp.example.com", "SMTP_PORT": "465", "SMTP_SECURITY": "TLS", "SMTP_USERNAME": "u",
		"SMTP_PASSWORD_FILE": secret, "SMTP_FROM": "Lending <lending@example.com>", "REMINDER_INTERVAL_MINUTES": "15",
		"OIDC_ISSUER": "https://id.example.com/realms/suite", "OIDC_CLIENT_SECRET": "x",
		"SUITE_URL": "https://apps.example.com/", "SUITE_INTERNAL_URL": "http://portal:8080/"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.BaseURL != "https://lending.example.com" || !c.CookieSecure || c.SMTP.Password != "s3cret" || c.SMTP.Security != "tls" ||
		c.ReminderEvery != 15*time.Minute || c.SSO.RedirectURL != "https://lending.example.com/auth/oidc/callback" ||
		c.SuiteURL != "https://apps.example.com" || c.SuiteInternalURL != "http://portal:8080" {
		t.Errorf("config: %+v", c)
	}
}

func TestLoadConfigErrors(t *testing.T) {
	_, err := loadConfig(env(map[string]string{"PORT": "99999", "DEFAULT_LANGUAGE": "sv", "COOKIE_SECURE": "maybe",
		"BASE_URL": "lending.example.com", "SMTP_HOST": "smtp.example.com", "SMTP_FROM": "x", "LOG_LEVEL": "loud",
		"REMINDER_INTERVAL_MINUTES": "1", "WEBHOOK_INTERVAL_SECONDS": "0", "AUTH_LOCAL_LOGIN": "false",
		"SUITE_INTERNAL_URL": "portal:8080"}))
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"PORT", "DEFAULT_LANGUAGE", "COOKIE_SECURE", "BASE_URL", "SMTP_FROM", "LOG_LEVEL",
		"REMINDER_INTERVAL_MINUTES", "WEBHOOK_INTERVAL_SECONDS", "AUTH_LOCAL_LOGIN", "SUITE_INTERNAL_URL"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not mention %s: %v", want, err)
		}
	}
}

func TestBootstrap(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := bootstrap(ctx, config{}, st, log); err == nil || !strings.Contains(err.Error(), "ADMIN_EMAIL") {
		t.Fatalf("no users and no admin settings: %v", err)
	}
	if err := bootstrap(ctx, config{AdminEmail: "admin@example.com", AdminPassword: "short", DefaultLang: "fi"}, st, log); err == nil {
		t.Fatal("short password accepted")
	}
	cfg := config{AdminEmail: "admin@example.com", AdminPassword: "a long enough password", AdminName: "Admin", DefaultLang: "fi"}
	if err := bootstrap(ctx, cfg, st, log); err != nil {
		t.Fatal(err)
	}
	cats, _ := st.Categories(ctx)
	if len(cats) != 5 {
		t.Errorf("categories: %+v", cats)
	}
	// A second start changes nothing.
	if err := bootstrap(ctx, cfg, st, log); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.CountUsers(ctx); n != 1 {
		t.Errorf("%d users", n)
	}
	// Demo data can be renewed: the second run replaces the first.
	if err := addDemo(ctx, cfg, st); err != nil {
		t.Fatal(err)
	}
	first, _ := st.DemoCount(ctx)
	if err := addDemo(ctx, cfg, st); err != nil {
		t.Fatal(err)
	}
	if again, _ := st.DemoCount(ctx); first == 0 || again != first {
		t.Errorf("demo records %d, then %d", first, again)
	}
	if cats, _ := st.Categories(ctx); len(cats) != 5 {
		t.Errorf("demo data duplicated the categories: %d", len(cats))
	}
}

func TestBackup(t *testing.T) {
	dir := t.TempDir()
	cfg := config{DatabasePath: filepath.Join(dir, "db", "checkout.db")}
	st, err := openStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	st.SetSetting(context.Background(), "org_name", "Example")
	st.Close()
	target := filepath.Join(dir, "backup.db")
	if err := backup(context.Background(), cfg, target); err != nil {
		t.Fatal(err)
	}
	if err := backup(context.Background(), cfg, target); err == nil {
		t.Error("overwrote an existing backup")
	}
	copy, err := store.Open(target)
	if err != nil {
		t.Fatal(err)
	}
	defer copy.Close()
	if copy.Setting(context.Background(), "org_name", "") != "Example" {
		t.Error("backup lacks data")
	}
}
