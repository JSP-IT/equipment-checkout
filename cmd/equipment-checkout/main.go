// Command equipment-checkout runs the lending register's web server and its maintenance commands.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // time zones also in minimal container images

	"github.com/JSP-IT/equipment-checkout/internal/auth"
	"github.com/JSP-IT/equipment-checkout/internal/demo"
	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/i18n"
	"github.com/JSP-IT/equipment-checkout/internal/outbound"
	"github.com/JSP-IT/equipment-checkout/internal/reminders"
	"github.com/JSP-IT/equipment-checkout/internal/sso"
	"github.com/JSP-IT/equipment-checkout/internal/store"
	"github.com/JSP-IT/equipment-checkout/internal/web"
	"github.com/JSP-IT/equipment-checkout/internal/webhooks"
)

// version is set at build time.
var version = "dev"

const usage = `Equipment Checkout %s

Usage:
  equipment-checkout [serve]        run the web server (the default)
  equipment-checkout backup FILE    write a consistent copy of the database to FILE
  equipment-checkout demo           add (or renew) the example equipment, borrowers and loans
  equipment-checkout healthcheck    exit 0 if the local server answers (for container health checks)
  equipment-checkout version        print the version

Configuration is read from environment variables; see the README.
`

func main() {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	cfg, err := loadConfig(os.Getenv)
	if err != nil && cmd != "version" && cmd != "help" && cmd != "-h" && cmd != "--help" {
		fmt.Fprintln(os.Stderr, "configuration error:", err)
		os.Exit(2)
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch cmd {
	case "serve":
		err = serve(ctx, cfg, log)
	case "backup":
		if len(os.Args) != 3 {
			err = errors.New("usage: equipment-checkout backup FILE")
			break
		}
		err = backup(ctx, cfg, os.Args[2])
	case "demo":
		err = seedDemo(ctx, cfg, log)
	case "healthcheck":
		err = healthcheck(cfg)
	case "version":
		fmt.Println(version)
	case "help", "-h", "--help":
		fmt.Printf(usage, version)
	default:
		fmt.Fprintf(os.Stderr, usage, version)
		os.Exit(2)
	}
	if err != nil {
		log.Error(cmd+" failed", "error", err)
		os.Exit(1)
	}
}

// config is read from the environment.
type config struct {
	// Isolated is ISOLATED_MODE: no connections to other servers. Ignored names the settings it turns off.
	Isolated bool
	Ignored  []string

	Host, Port    string
	DatabasePath  string
	BaseURL       string
	CookieSecure  bool
	TrustProxy    bool
	SessionIdle   time.Duration
	SessionMax    time.Duration
	DefaultLang   string
	AdminEmail    string
	AdminPassword string
	AdminName     string
	SMTP          reminders.SMTPConfig
	ReminderEvery time.Duration
	WebhookEvery  time.Duration
	// WebhooksAllowPrivate allows webhook endpoints in private networks (WEBHOOKS_ALLOW_PRIVATE_NETWORKS).
	WebhooksAllowPrivate bool
	// SecretsKeyFile holds the key that encrypts the webhook secrets (WEBHOOK_SECRETS_KEY_FILE).
	SecretsKeyFile string
	SSO            sso.Config // single sign-on; on when SSO.Issuer is set
	SSOName        string
	LocalLogin     bool
	SuiteURL       string
	LogLevel       slog.Level
	DemoData       bool

	// SuiteInternalURL is the dashboard's address for the server's calls (the suite bar); empty: SuiteURL.
	SuiteInternalURL string
}

// outboundSettings are the settings of the connections to other servers: single sign-on, the suite, email and webhooks.
// WEBHOOKS_ALLOW_PRIVATE_NETWORKS is not one of them: it is a rule for the addresses that administrators may save.
var outboundSettings = []string{
	"OIDC_ISSUER", "OIDC_CLIENT_ID", "OIDC_CLIENT_SECRET", "OIDC_CLIENT_SECRET_FILE", "OIDC_PROVIDER_NAME",
	"SUITE_URL", "SUITE_INTERNAL_URL", "SMTP_HOST", "SMTP_PORT", "SMTP_SECURITY", "SMTP_USERNAME",
	"SMTP_PASSWORD", "SMTP_PASSWORD_FILE", "SMTP_FROM", "WEBHOOK_INTERVAL_SECONDS",
}

// withoutOutbound hides the outbound settings from the rest of the configuration, so that isolated mode wins over
// all of them, and returns the names of those that had a value. AUTH_LOCAL_LOGIN=false goes with them: a password is
// the only way in when single sign-on is off.
func withoutOutbound(getenv func(string) string) (func(string) string, []string) {
	hidden := slices.Clone(outboundSettings)
	if on, err := strconv.ParseBool(strings.TrimSpace(getenv("AUTH_LOCAL_LOGIN"))); err != nil || !on {
		hidden = append(hidden, "AUTH_LOCAL_LOGIN")
	}
	var ignored []string
	for _, name := range hidden {
		if strings.TrimSpace(getenv(name)) != "" {
			ignored = append(ignored, name)
		}
	}
	return func(name string) string {
		if slices.Contains(hidden, name) {
			return ""
		}
		return getenv(name)
	}, ignored
}

func loadConfig(getenv func(string) string) (config, error) {
	get := func(k, def string) string {
		if v := strings.TrimSpace(getenv(k)); v != "" {
			return v
		}
		return def
	}
	// A secret can also be read from a file (Docker and Kubernetes secrets): NAME_FILE.
	secret := func(k string) (string, error) {
		if f := getenv(k + "_FILE"); f != "" {
			b, err := os.ReadFile(f)
			if err != nil {
				return "", fmt.Errorf("%s_FILE: %w", k, err)
			}
			return strings.TrimRight(string(b), "\r\n"), nil
		}
		return getenv(k), nil
	}
	var errs []error
	boolean := func(k string, def bool) bool {
		v := get(k, "")
		if v == "" {
			return def
		}
		b, err := strconv.ParseBool(v)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s must be true or false", k))
		}
		return b
	}
	number := func(k string, def, min, max int) int {
		v := get(k, "")
		if v == "" {
			return def
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < min || n > max {
			errs = append(errs, fmt.Errorf("%s must be a whole number from %d to %d", k, min, max))
			return def
		}
		return n
	}

	isolated := boolean("ISOLATED_MODE", false)
	var ignored []string
	if isolated {
		getenv, ignored = withoutOutbound(getenv)
	}

	c := config{
		Isolated:     isolated,
		Ignored:      ignored,
		Host:         get("HOST", "127.0.0.1"),
		Port:         get("PORT", "8080"),
		DatabasePath: get("DATABASE_PATH", filepath.Join("data", "checkout.db")),
		BaseURL:      strings.TrimRight(get("BASE_URL", ""), "/"),
		TrustProxy:   boolean("TRUST_PROXY", false),
		SessionIdle:  time.Duration(number("SESSION_IDLE_HOURS", 8, 1, 24*30)) * time.Hour,
		SessionMax:   time.Duration(number("SESSION_MAX_DAYS", 7, 1, 90)) * 24 * time.Hour,
		DefaultLang:  get("DEFAULT_LANGUAGE", "en"),
		AdminEmail:   get("ADMIN_EMAIL", ""),
		AdminName:    get("ADMIN_NAME", "Administrator"),
		DemoData:     boolean("DEMO_DATA", false),
	}
	c.CookieSecure = boolean("COOKIE_SECURE", strings.HasPrefix(c.BaseURL, "https://"))
	if c.BaseURL != "" && !strings.HasPrefix(c.BaseURL, "https://") && !strings.HasPrefix(c.BaseURL, "http://") {
		errs = append(errs, errors.New("BASE_URL must start with https:// or http://"))
	}
	if !i18n.Supported(c.DefaultLang) {
		errs = append(errs, errors.New("DEFAULT_LANGUAGE must be en or fi"))
	}
	if p, err := strconv.Atoi(c.Port); err != nil || p < 1 || p > 65535 {
		errs = append(errs, errors.New("PORT must be a port number"))
	}
	var err error
	if c.AdminPassword, err = secret("ADMIN_PASSWORD"); err != nil {
		errs = append(errs, err)
	}
	c.ReminderEvery = time.Duration(number("REMINDER_INTERVAL_MINUTES", 60, 5, 24*60)) * time.Minute
	c.WebhookEvery = time.Duration(number("WEBHOOK_INTERVAL_SECONDS", 15, 5, 3600)) * time.Second
	c.WebhooksAllowPrivate = boolean("WEBHOOKS_ALLOW_PRIVATE_NETWORKS", false)
	c.SecretsKeyFile = get("WEBHOOK_SECRETS_KEY_FILE", filepath.Join(filepath.Dir(c.DatabasePath), "webhook-secrets.key"))

	// Single sign-on (JSP-IT Business Suite integration contract 1).
	c.SSO.Issuer = strings.TrimRight(get("OIDC_ISSUER", ""), "/")
	c.SSO.ClientID = get("OIDC_CLIENT_ID", "equipment-checkout")
	c.SSOName = get("OIDC_PROVIDER_NAME", "")
	c.LocalLogin = boolean("AUTH_LOCAL_LOGIN", true)
	c.SuiteURL = strings.TrimRight(get("SUITE_URL", ""), "/")
	if c.SSO.ClientSecret, err = secret("OIDC_CLIENT_SECRET"); err != nil {
		errs = append(errs, err)
	}
	if c.SSO.Issuer != "" {
		if !strings.HasPrefix(c.SSO.Issuer, "https://") && !strings.HasPrefix(c.SSO.Issuer, "http://") {
			errs = append(errs, errors.New("OIDC_ISSUER must start with https:// or http://"))
		}
		if c.BaseURL == "" {
			errs = append(errs, errors.New("BASE_URL is required with OIDC_ISSUER: the sign-in redirect address is built from it"))
		}
		if c.SSO.ClientSecret == "" {
			errs = append(errs, errors.New("OIDC_CLIENT_SECRET (or OIDC_CLIENT_SECRET_FILE) is required with OIDC_ISSUER"))
		}
		c.SSO.RedirectURL = c.BaseURL + "/auth/oidc/callback"
	} else if !c.LocalLogin {
		errs = append(errs, errors.New("AUTH_LOCAL_LOGIN=false needs single sign-on: set OIDC_ISSUER"))
	}
	if c.SuiteURL != "" && !strings.HasPrefix(c.SuiteURL, "https://") && !strings.HasPrefix(c.SuiteURL, "http://") {
		errs = append(errs, errors.New("SUITE_URL must start with https:// or http://"))
	}
	c.SuiteInternalURL = strings.TrimRight(get("SUITE_INTERNAL_URL", ""), "/")
	if c.SuiteInternalURL != "" && !strings.HasPrefix(c.SuiteInternalURL, "https://") && !strings.HasPrefix(c.SuiteInternalURL, "http://") {
		errs = append(errs, errors.New("SUITE_INTERNAL_URL must start with https:// or http://"))
	}

	c.SMTP = reminders.SMTPConfig{
		Host:     get("SMTP_HOST", ""),
		Port:     number("SMTP_PORT", 587, 1, 65535),
		Username: get("SMTP_USERNAME", ""),
		From:     get("SMTP_FROM", ""),
		Security: strings.ToLower(get("SMTP_SECURITY", reminders.SecurityStartTLS)),
		Timeout:  30 * time.Second,
	}
	if c.SMTP.Password, err = secret("SMTP_PASSWORD"); err != nil {
		errs = append(errs, err)
	}
	if err := c.SMTP.Validate(); err != nil {
		errs = append(errs, err)
	}

	switch strings.ToLower(get("LOG_LEVEL", "info")) {
	case "debug":
		c.LogLevel = slog.LevelDebug
	case "info":
		c.LogLevel = slog.LevelInfo
	case "warn":
		c.LogLevel = slog.LevelWarn
	case "error":
		c.LogLevel = slog.LevelError
	default:
		errs = append(errs, errors.New("LOG_LEVEL must be debug, info, warn or error"))
	}
	return c, errors.Join(errs...)
}

func openStore(cfg config) (*store.Store, error) {
	if dir := filepath.Dir(cfg.DatabasePath); dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	return store.Open(cfg.DatabasePath)
}

// useSecretsKey turns on the encryption of the webhook secrets with the key file, which is made at the first start,
// and encrypts the secrets stored without it.
func useSecretsKey(ctx context.Context, cfg config, st *store.Store, log *slog.Logger) error {
	key, err := store.LoadOrCreateKeyFile(cfg.SecretsKeyFile)
	if err != nil {
		return fmt.Errorf("webhook secrets key: %w", err)
	}
	n, err := st.UseSecretKey(ctx, key)
	if err != nil {
		return fmt.Errorf("webhook secrets key: %w", err)
	}
	if n > 0 {
		log.Info("encrypted the stored webhook secrets", "endpoints", n)
	}
	return nil
}

// bootstrap creates the first administrator and the default categories in a new database.
func bootstrap(ctx context.Context, cfg config, st *store.Store, log *slog.Logger) error {
	n, err := st.CountUsers(ctx)
	if err != nil {
		return err
	}
	if n == 0 && cfg.SSO.Issuer != "" && !cfg.LocalLogin {
		// People come from single sign-on; the first one with the admin role administers the register.
		log.Info("no users yet: they are created at their first single sign-on")
		return demo.SeedCategories(ctx, st, cfg.DefaultLang)
	}
	if n == 0 {
		if err := createAdmin(ctx, cfg, st, "the database has no users: set ADMIN_EMAIL and ADMIN_PASSWORD (or ADMIN_PASSWORD_FILE) for the first start"); err != nil {
			return err
		}
		// The address is personal data: the log names only the event.
		log.Info("created the first administrator")
		return demo.SeedCategories(ctx, st, cfg.DefaultLang)
	}
	if cfg.Isolated {
		if used, err := isolatedAdmin(ctx, cfg, st, log); used || err != nil {
			return err
		}
	}
	if cfg.AdminPassword != "" {
		log.Warn("ADMIN_PASSWORD is set but users already exist: it is ignored; remove it from the environment")
	}
	return nil
}

// adminHash checks ADMIN_EMAIL and ADMIN_PASSWORD and returns the hash of the password. The error is missing when they
// are not set.
func adminHash(cfg config, missing string) (string, error) {
	if cfg.AdminEmail == "" || cfg.AdminPassword == "" {
		return "", errors.New(missing)
	}
	if !reminders.ValidAddress(cfg.AdminEmail) {
		return "", errors.New("ADMIN_EMAIL is not a valid email address")
	}
	if err := auth.ValidatePassword(cfg.AdminPassword); err != nil {
		return "", fmt.Errorf("ADMIN_PASSWORD: %w", err)
	}
	return auth.HashPassword(cfg.AdminPassword)
}

// createAdmin adds the administrator of ADMIN_EMAIL and ADMIN_PASSWORD.
func createAdmin(ctx context.Context, cfg config, st *store.Store, missing string) error {
	hash, err := adminHash(cfg, missing)
	if err != nil {
		return err
	}
	_, err = st.CreateUser(ctx, store.User{Email: cfg.AdminEmail, Name: cfg.AdminName, Role: store.RoleAdmin,
		Language: cfg.DefaultLang, Active: true, PasswordHash: hash})
	return err
}

// isolatedAdmin gives an administrator a way in when isolated mode has turned single sign-on off and no active
// administrator has a password: ADMIN_EMAIL and ADMIN_PASSWORD, as at the first start. The address of an existing
// administrator gets the password, a new address becomes an administrator. Nobody else's rights change, and nothing
// happens when an administrator can sign in already. It tells whether the settings were used.
func isolatedAdmin(ctx context.Context, cfg config, st *store.Store, log *slog.Logger) (bool, error) {
	const missing = "isolated mode turns single sign-on off and no active administrator has a password: set ADMIN_EMAIL and ADMIN_PASSWORD (or ADMIN_PASSWORD_FILE)"
	users, err := st.Users(ctx)
	if err != nil {
		return false, err
	}
	for _, u := range users {
		if u.Role == store.RoleAdmin && u.Active && u.HasPassword() {
			return false, nil
		}
	}
	u, err := st.UserByEmail(ctx, cfg.AdminEmail)
	switch {
	case errors.Is(err, store.ErrNotFound):
		if err := createAdmin(ctx, cfg, st, missing); err != nil {
			return false, err
		}
		log.Info("created an administrator for isolated mode")
		return true, nil
	case err != nil:
		return false, err
	case u.Role != store.RoleAdmin || !u.Active:
		return false, errors.New("ADMIN_EMAIL is the address of a user who is not an active administrator: use an administrator's address or a new one")
	}
	hash, err := adminHash(cfg, missing)
	if err != nil {
		return false, err
	}
	if err := st.SetPassword(ctx, u.ID, hash, ""); err != nil {
		return false, err
	}
	log.Info("set the administrator's password for isolated mode")
	return true, nil
}

func firstAdmin(ctx context.Context, st *store.Store) (store.Actor, error) {
	users, err := st.Users(ctx)
	if err != nil {
		return store.Actor{}, err
	}
	for _, u := range users {
		if u.Role == store.RoleAdmin && u.Active {
			return store.Actor{UserID: u.ID, Name: u.Name}, nil
		}
	}
	return store.Actor{}, errors.New("no active administrator")
}

func serve(ctx context.Context, cfg config, log *slog.Logger) error {
	if cfg.Isolated {
		log.Info("isolated mode: no connections to other servers", "ignored settings", strings.Join(cfg.Ignored, ", "))
	}
	out := outbound.New(cfg.Isolated)
	st, err := openStore(cfg)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := useSecretsKey(ctx, cfg, st, log); err != nil {
		return err
	}
	if err := bootstrap(ctx, cfg, st, log); err != nil {
		return err
	}
	if cfg.DemoData {
		if n, err := st.DemoCount(ctx); err != nil {
			return err
		} else if n == 0 {
			if err := addDemo(ctx, cfg, st); err != nil {
				return err
			}
			log.Info("added demo data")
		}
	}
	installation, err := st.InstallationID(ctx)
	if err != nil {
		return err
	}
	// Every change records its events in its own transaction from here on. In isolated mode it records none, so that
	// no old events are sent when the mode is turned off.
	hooks := &webhooks.Publisher{Store: st, Source: webhooks.Source(installation), Location: time.Local}
	if !cfg.Isolated {
		hooks.Attach()
	}
	guard := webhooks.Guard{AllowPrivateNetworks: cfg.WebhooksAllowPrivate}
	if guard.AllowPrivateNetworks {
		log.Warn("webhook endpoints in private networks are allowed (WEBHOOKS_ALLOW_PRIVATE_NETWORKS)")
	}

	var mailer reminders.Mailer
	var scheduler *reminders.Scheduler
	if cfg.SMTP.Enabled() {
		mailer = &reminders.SMTPMailer{Config: cfg.SMTP, Out: out}
		scheduler = &reminders.Scheduler{Store: st, Mailer: mailer, Location: time.Local, BaseURL: cfg.BaseURL,
			DefaultLang: cfg.DefaultLang, Logger: log}
		go scheduler.Loop(ctx, cfg.ReminderEvery)
		log.Info("email reminders on", "smtp", net.JoinHostPort(cfg.SMTP.Host, strconv.Itoa(cfg.SMTP.Port)), "every", cfg.ReminderEvery)
	} else if !cfg.Isolated {
		log.Warn("email reminders off: SMTP_HOST is not set")
	}
	dispatcher := &webhooks.Dispatcher{Store: st, Guard: guard, Out: out, UserAgent: "equipment-checkout/" + version, Logger: log}
	go dispatcher.Loop(ctx, cfg.WebhookEvery)
	go maintain(ctx, st, hooks, cfg, log)

	var ssoClient *sso.Client
	if cfg.SSO.Issuer != "" {
		ssoClient = sso.New(cfg.SSO, out)
		log.Info("single sign-on on", "issuer", cfg.SSO.Issuer, "client", cfg.SSO.ClientID, "password sign-in", cfg.LocalLogin)
	}
	srv, err := web.New(web.Config{Out: out, CookieSecure: cfg.CookieSecure, TrustProxy: cfg.TrustProxy, SessionIdle: cfg.SessionIdle,
		SessionMax: cfg.SessionMax, Location: time.Local, DefaultLang: cfg.DefaultLang, BaseURL: cfg.BaseURL, Version: version,
		SSO: ssoClient, NoLocalLogin: !cfg.LocalLogin, SSOProviderName: cfg.SSOName, SuiteURL: cfg.SuiteURL,
		SuiteInternalURL: cfg.SuiteInternalURL, WebhookGuard: guard},
		st, mailer, scheduler, hooks, log)
	if err != nil {
		return err
	}
	hs := &http.Server{
		Addr:              net.JoinHostPort(cfg.Host, cfg.Port),
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      3 * time.Minute,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "address", "http://"+hs.Addr, "version", version, "timezone", time.Local.String())
		errc <- hs.ListenAndServe()
	}()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down")
	shutdown, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return hs.Shutdown(shutdown)
}

// maintain runs the periodic housekeeping: expired sessions and idempotency keys go, and loans that have become
// overdue get their loan.overdue event. In isolated mode they are only marked, so that they get no late event
// afterwards.
func maintain(ctx context.Context, st *store.Store, hooks *webhooks.Publisher, cfg config, log *slog.Logger) {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		if err := st.DeleteExpiredSessions(ctx, cfg.SessionIdle, cfg.SessionMax); err != nil && ctx.Err() == nil {
			log.Warn("session cleanup failed", "error", err)
		}
		if err := st.PruneIdempotency(ctx); err != nil && ctx.Err() == nil {
			log.Warn("idempotency key cleanup failed", "error", err)
		}
		if n, err := hooks.PublishOverdue(ctx, domain.DateOf(time.Now(), time.Local)); err != nil && ctx.Err() == nil {
			log.Warn("overdue events failed", "error", err)
		} else if n > 0 && !cfg.Isolated {
			log.Info("recorded overdue events", "loans", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// addDemo replaces the demo data with a fresh set dated from today; real data is not touched.
func addDemo(ctx context.Context, cfg config, st *store.Store) error {
	admin, err := firstAdmin(ctx, st)
	if err != nil {
		return err
	}
	_, err = st.ReplaceDemo(ctx, demo.Data(cfg.DefaultLang, time.Now(), time.Local), admin)
	return err
}

func seedDemo(ctx context.Context, cfg config, log *slog.Logger) error {
	st, err := openStore(cfg)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := bootstrap(ctx, cfg, st, log); err != nil {
		return err
	}
	if err := addDemo(ctx, cfg, st); err != nil {
		return err
	}
	log.Info("added demo data", "database", cfg.DatabasePath)
	return nil
}

func backup(ctx context.Context, cfg config, target string) error {
	if _, err := os.Stat(cfg.DatabasePath); err != nil {
		return fmt.Errorf("database %s: %w", cfg.DatabasePath, err)
	}
	if _, err := os.Stat(target); err == nil {
		return fmt.Errorf("%s already exists", target)
	}
	st, err := store.Open(cfg.DatabasePath)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.Backup(ctx, target); err != nil {
		return err
	}
	fmt.Println("backup written to", target)
	return nil
}

func healthcheck(cfg config) error {
	host := cfg.Host
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + net.JoinHostPort(host, cfg.Port) + "/healthz")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}
