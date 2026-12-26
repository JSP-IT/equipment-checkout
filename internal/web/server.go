// Package web serves the register's pages: server-rendered HTML with htmx for partial updates (every page also
// works without JavaScript), the versioned API under /api/v1 and the JSP-IT Business Suite endpoints.
package web

import (
	"context"
	"crypto/subtle"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/auth"
	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/i18n"
	"github.com/JSP-IT/equipment-checkout/internal/outbound"
	"github.com/JSP-IT/equipment-checkout/internal/reminders"
	"github.com/JSP-IT/equipment-checkout/internal/sso"
	"github.com/JSP-IT/equipment-checkout/internal/store"
	"github.com/JSP-IT/equipment-checkout/internal/suitebar"
	"github.com/JSP-IT/equipment-checkout/internal/webhooks"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

// Config holds the server settings.
type Config struct {
	CookieSecure bool
	TrustProxy   bool
	SessionIdle  time.Duration
	SessionMax   time.Duration
	Location     *time.Location
	DefaultLang  string
	BaseURL      string
	Version      string

	// Out is the way of every connection to another server. When it is closed (ISOLATED_MODE), the pages say so to the
	// administrators.
	Out outbound.Gate

	// SSO is the single sign-on client, or nil when single sign-on is off.
	SSO *sso.Client
	// NoLocalLogin turns off password sign-in when single sign-on is on (AUTH_LOCAL_LOGIN=false).
	NoLocalLogin bool
	// SSOProviderName is shown on the single sign-on button; empty gives a generic text.
	SSOProviderName string
	// SuiteURL is the JSP-IT Business Suite dashboard, linked from the header; empty hides the link.
	SuiteURL string
	// SuiteInternalURL is the dashboard's address for calls from the server (the suite bar); empty: SuiteURL.
	SuiteInternalURL string
	// WebhookGuard checks webhook endpoint addresses when they are saved.
	WebhookGuard webhooks.Guard
}

// Server handles HTTP requests.
type Server struct {
	cfg       Config
	store     *store.Store
	mailer    reminders.Mailer // nil when SMTP is not configured
	scheduler *reminders.Scheduler
	hooks     *webhooks.Publisher
	throttle  *auth.Throttle
	pending   *sso.Pendings
	bar       *suitebar.Client // nil without single sign-on or SUITE_URL
	csp       string
	pages     map[string]*template.Template
	log       *slog.Logger
	Now       func() time.Time
}

// New builds a server. hooks sends test events to webhook endpoints; the events of changes are recorded by the
// store, with the Publisher attached to it (Publisher.Attach). hooks may be nil: then no test events are sent.
func New(cfg Config, st *store.Store, mailer reminders.Mailer, scheduler *reminders.Scheduler, hooks *webhooks.Publisher, log *slog.Logger) (*Server, error) {
	if cfg.Location == nil {
		cfg.Location = time.Local
	}
	if cfg.SessionIdle == 0 {
		cfg.SessionIdle = 8 * time.Hour
	}
	if cfg.SessionMax == 0 {
		cfg.SessionMax = 7 * 24 * time.Hour
	}
	s := &Server{cfg: cfg, store: st, mailer: mailer, scheduler: scheduler, hooks: hooks, log: log,
		throttle: auth.NewThrottle(5, 15*time.Minute), pending: &sso.Pendings{}, Now: time.Now}
	formAction := "'self'"
	if cfg.SSO != nil {
		// Signing out redirects the form submission to the provider.
		formAction += " " + cfg.SSO.IssuerOrigin()
	}
	s.csp = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; " +
		"connect-src 'self'; form-action " + formAction + "; frame-ancestors 'none'; base-uri 'none'; object-src 'none'"
	pages, err := parseTemplates()
	if err != nil {
		return nil, err
	}
	s.pages = pages
	if cfg.SSO != nil && cfg.SuiteURL != "" {
		s.bar = newSuiteBar(cfg)
	}
	return s, nil
}

// newSuiteBar makes the suite bar's client: the dashboard at SuiteInternalURL (or SuiteURL), 3 seconds per call,
// answers reused for a minute, and the people's tokens kept in memory for as long as a session can last.
func newSuiteBar(cfg Config) *suitebar.Client {
	internal := cfg.SuiteInternalURL
	if internal == "" {
		internal = cfg.SuiteURL
	}
	provider := cfg.SSO
	refresh := func(ctx context.Context, refreshToken string) (suitebar.Tokens, error) {
		t, err := provider.Refresh(ctx, refreshToken)
		if errors.Is(err, sso.ErrRefreshRefused) {
			return suitebar.Tokens{}, fmt.Errorf("%w: %v", suitebar.ErrRefused, err)
		}
		if err != nil {
			return suitebar.Tokens{}, err
		}
		return suitebar.Tokens{Access: t.AccessToken, Refresh: t.RefreshToken, Expiry: t.Expiry}, nil
	}
	return &suitebar.Client{PublicURL: strings.TrimRight(cfg.SuiteURL, "/"), InternalURL: strings.TrimRight(internal, "/"),
		Timeout: 3 * time.Second, CacheFor: time.Minute, Out: cfg.Out,
		Tokens: &suitebar.TokenStore{Refresh: refresh, MaxAge: cfg.SessionMax}}
}

func (s *Server) today() domain.Date { return domain.DateOf(s.Now(), s.cfg.Location) }

const sessionCookie = "eqc_session"

func (s *Server) cookieName() string {
	if s.cfg.CookieSecure {
		return "__Host-" + sessionCookie
	}
	return sessionCookie
}

// Handler returns the HTTP handler with all routes and middleware.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(staticFS, "static")
	mux.Handle("GET /static/", http.StripPrefix("/static/", cacheStatic(http.FileServerFS(static))))
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /login", s.loginPage)
	mux.HandleFunc("POST /login", s.login)
	mux.HandleFunc("POST /logout", s.logout)
	mux.HandleFunc("POST /language", s.setLanguage)
	mux.HandleFunc("GET /auth/oidc/login", s.ssoLogin)
	mux.HandleFunc("GET /auth/oidc/callback", s.ssoCallback)
	mux.HandleFunc("POST /auth/oidc/backchannel-logout", s.backchannelLogout)
	mux.HandleFunc("GET /api/suite/summary", s.suiteSummary)
	mux.HandleFunc("GET /api/suite/feed", s.suiteFeed)
	mux.HandleFunc("GET /api/suite/agenda", s.suiteAgenda)
	mux.HandleFunc("GET /api/suite/demo", s.suiteDemo)
	mux.HandleFunc("POST /api/suite/demo", s.suiteDemo)
	mux.HandleFunc("DELETE /api/suite/demo", s.suiteDemo)
	mux.HandleFunc("PUT /api/suite/demo/links", s.suiteDemoLinks)
	mux.HandleFunc("GET /api/suite/export", s.suiteExport)
	mux.HandleFunc("GET /api/suite/import", s.suiteImportStatus)
	mux.HandleFunc("POST /api/suite/import", s.suiteImportPost)
	mux.HandleFunc("GET /api/suite/notifications", s.suiteNotifications)
	mux.HandleFunc("GET /suite-bar", s.suiteBarGet)
	mux.HandleFunc("POST /suite-bar/messages/{id}/dismiss", s.suiteBarDismiss)
	mux.Handle("GET /api/suite/equipment", s.suiteAPI(accessRead, s.suiteFindEquipment))
	mux.Handle("POST /api/suite/equipment/{id}/problems", s.suiteAPI(accessLend, s.suiteReportProblem))
	s.apiRoutes(mux)

	authed := func(pattern string, h func(http.ResponseWriter, *http.Request, *request)) {
		mux.Handle(pattern, s.requireUser(h))
	}
	authed("GET /{$}", s.dashboard)
	authed("GET /find", s.find)
	authed("GET /equipment", s.equipmentList)
	authed("GET /equipment/new", s.equipmentNew)
	authed("POST /equipment", s.equipmentCreate)
	authed("GET /equipment/{id}", s.equipmentShow)
	authed("GET /equipment/{id}/edit", s.equipmentEdit)
	authed("POST /equipment/{id}", s.equipmentUpdate)
	authed("POST /equipment/{id}/delete", s.equipmentDelete)
	authed("POST /equipment/{id}/checkout", s.equipmentCheckout)
	authed("POST /equipment/{id}/problems", s.problemReport)
	authed("POST /equipment/{id}/problems/{pid}/resolve", s.problemResolve)
	authed("GET /equipment/{id}/qr.svg", s.equipmentQR)
	authed("GET /labels", s.labels)
	authed("GET /inventory", s.inventoryList)
	authed("GET /inventory/{id}", s.inventoryShow)
	authed("GET /loans", s.loanList)
	authed("GET /loans/{id}", s.loanShow)
	authed("POST /loans/{id}/return", s.loanReturn)
	authed("POST /loans/{id}/extend", s.loanExtend)
	authed("GET /borrowers", s.borrowerList)
	authed("GET /borrowers/new", s.borrowerNew)
	authed("POST /borrowers", s.borrowerCreate)
	authed("GET /borrowers/{id}", s.borrowerShow)
	authed("GET /borrowers/{id}/edit", s.borrowerEdit)
	authed("POST /borrowers/{id}", s.borrowerUpdate)
	authed("POST /borrowers/{id}/anonymize", s.borrowerAnonymize)
	authed("POST /borrowers/{id}/delete", s.borrowerDelete)
	authed("GET /categories", s.categoryList)
	authed("GET /categories/new", s.categoryNew)
	authed("POST /categories", s.categoryCreate)
	authed("GET /categories/{id}/edit", s.categoryEdit)
	authed("POST /categories/{id}", s.categoryUpdate)
	authed("POST /categories/{id}/delete", s.categoryDelete)
	authed("GET /export/equipment.csv", s.exportEquipment)
	authed("GET /export/borrowers.csv", s.exportBorrowers)
	authed("GET /export/loans.csv", s.exportLoans)
	authed("GET /import", s.importPage)
	authed("POST /import", s.importPost)
	authed("GET /audit", s.auditPage)
	authed("GET /users", s.userList)
	authed("GET /users/new", s.userNew)
	authed("POST /users", s.userCreate)
	authed("GET /users/{id}/edit", s.userEdit)
	authed("POST /users/{id}", s.userUpdate)
	authed("POST /users/{id}/password", s.userPassword)
	authed("GET /settings", s.settingsPage)
	authed("POST /settings", s.settingsSave)
	authed("POST /settings/test-email", s.settingsTestEmail)
	authed("POST /settings/run-reminders", s.settingsRunReminders)
	authed("GET /settings/webhooks", s.webhookList)
	authed("POST /settings/webhooks", s.webhookCreate)
	authed("GET /settings/webhooks/{id}", s.webhookShow)
	authed("POST /settings/webhooks/{id}", s.webhookUpdate)
	authed("POST /settings/webhooks/{id}/test", s.webhookTest)
	authed("POST /settings/webhooks/{id}/secret", s.webhookRotate)
	authed("POST /settings/webhooks/{id}/delete", s.webhookDelete)
	authed("GET /settings/api-tokens", s.tokenList)
	authed("POST /settings/api-tokens", s.tokenCreate)
	authed("POST /settings/api-tokens/{id}/revoke", s.tokenRevoke)
	authed("GET /account", s.accountPage)
	authed("POST /account/password", s.accountPassword)
	authed("POST /account/language", s.accountLanguage)

	return s.recover(s.securityHeaders(s.limitBody(s.loadSession(s.checkCSRF(mux)))))
}

func cacheStatic(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Vendored files have the version in their name; the app's own files change with releases.
		if strings.HasPrefix(r.URL.Path, "vendor/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=3600")
		}
		h.ServeHTTP(w, r)
	})
}

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.store.Ping(ctx); err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte("ok\n"))
}

// request carries the signed-in user and the per-request helpers.
type request struct {
	user    store.User
	session store.Session
	l       i18n.Localizer
}

// actor is the signed-in user as the author of a change.
func (req *request) actor() store.Actor { return store.Actor{UserID: req.user.ID, Name: req.user.Name} }

type ctxKey int

const sessionKey ctxKey = 1

func (s *Server) loadSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie(s.cookieName()); err == nil && c.Value != "" && len(c.Value) < 200 {
			lookup := s.store.SessionByToken
			if r.URL.Path == "/suite-bar" {
				// The page refreshes the bar by itself; that is no activity of the person.
				lookup = s.store.PeekSession
			}
			sess, err := lookup(r.Context(), c.Value, s.cfg.SessionIdle, s.cfg.SessionMax)
			if err == nil {
				r = r.WithContext(context.WithValue(r.Context(), sessionKey, sess))
			} else if !errors.Is(err, store.ErrNotFound) {
				s.log.Error("session lookup failed", "error", err)
			}
		}
		next.ServeHTTP(w, r)
	})
}

func sessionOf(r *http.Request) (store.Session, bool) {
	sess, ok := r.Context().Value(sessionKey).(store.Session)
	return sess, ok
}

// bearerOnly reports whether a path accepts only a bearer token, never the session cookie: the versioned API and
// the suite's demo data and import endpoints. Another site cannot make a browser use them with the person's
// rights, so the CSRF check does not apply to them. The provider's sign-out is here too: its signed token is the
// authorization, and it ends sessions without the cookie.
func bearerOnly(path string) bool {
	return strings.HasPrefix(path, "/api/v1/") || path == "/api/suite/demo" || path == "/api/suite/demo/links" ||
		path == "/api/suite/import" || strings.HasPrefix(path, "/api/suite/equipment/") || path == "/auth/oidc/backchannel-logout"
}

// checkCSRF rejects state-changing requests without the session's CSRF token (form field or htmx header) or
// from another origin.
func (s *Server) checkCSRF(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead || bearerOnly(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && origin != "null" {
			u, err := url.Parse(origin)
			if err != nil || !strings.EqualFold(u.Host, r.Host) {
				http.Error(w, "cross-origin request refused", http.StatusForbidden)
				return
			}
		}
		if site := r.Header.Get("Sec-Fetch-Site"); site == "cross-site" {
			http.Error(w, "cross-site request refused", http.StatusForbidden)
			return
		}
		// The sign-in form has no session yet; it is protected by the origin checks above and SameSite cookies.
		if r.URL.Path == "/login" || r.URL.Path == "/language" {
			next.ServeHTTP(w, r)
			return
		}
		sess, ok := sessionOf(r)
		token := r.Header.Get("X-CSRF-Token")
		if token == "" {
			token = r.PostFormValue("csrf")
		}
		if !ok || subtle.ConstantTimeCompare([]byte(token), []byte(sess.CSRFToken)) != 1 {
			http.Error(w, "the form has expired; reload the page and try again", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requireUser(h func(http.ResponseWriter, *http.Request, *request)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sess, ok := sessionOf(r)
		if !ok {
			target := "/login"
			if r.Method == http.MethodGet && r.URL.Path != "/" {
				target += "?next=" + url.QueryEscape(r.URL.RequestURI())
			}
			if r.Header.Get("HX-Request") == "true" {
				w.Header().Set("HX-Redirect", target)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			http.Redirect(w, r, target, http.StatusSeeOther)
			return
		}
		h(w, r, &request{user: sess.User, session: sess, l: i18n.For(sess.User.Language)})
	})
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", s.csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		if s.cfg.CookieSecure {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

// Request body limits.
const (
	maxBody       = 256 << 10
	maxCSVBody    = 4 << 20  // an uploaded CSV file
	maxImportBody = 64 << 20 // a whole suite export document
)

func (s *Server) limitBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit := int64(maxBody)
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/suite/import":
			limit = maxImportBody
		case r.Method == http.MethodPost && r.URL.Path == "/import":
			limit = maxCSVBody
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/inventory/counts":
			limit = maxCountBody
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		next.ServeHTTP(w, r)
	})
}

func (s *Server) recover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				s.log.Error("panic", "path", r.URL.Path, "value", v)
				http.Error(w, "internal error", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// clientIP returns the client's address, from X-Forwarded-For only behind a trusted proxy.
func (s *Server) clientIP(r *http.Request) string {
	if s.cfg.TrustProxy {
		if f := r.Header.Get("X-Forwarded-For"); f != "" {
			parts := strings.Split(f, ",")
			return strings.TrimSpace(parts[len(parts)-1])
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Server) setSessionCookie(w http.ResponseWriter, token string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: s.cookieName(), Value: token, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: s.cfg.CookieSecure, SameSite: http.SameSiteLaxMode})
}
