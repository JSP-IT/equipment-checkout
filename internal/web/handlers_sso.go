package web

import (
	"crypto/subtle"
	"errors"
	"net/http"

	"github.com/JSP-IT/equipment-checkout/internal/i18n"
	"github.com/JSP-IT/equipment-checkout/internal/sso"
	"github.com/JSP-IT/equipment-checkout/internal/store"
	"github.com/JSP-IT/equipment-checkout/internal/suitebar"
)

// authInfo tells the templates how people sign in.
type authInfo struct {
	SSO          bool   // single sign-on is configured
	LocalLogin   bool   // password sign-in is available
	ProviderName string // name on the single sign-on button, or ""
	SuiteURL     string // link back to JSP-IT Business Suite, or ""
	SuiteBar     bool   // the suite bar (bell and messages) may load: single sign-on and SuiteURL are set
	Isolated     bool   // isolated mode: no connections to other servers
}

func (s *Server) authInfo() authInfo {
	return authInfo{SSO: s.cfg.SSO != nil, LocalLogin: s.localLogin(), ProviderName: s.cfg.SSOProviderName,
		SuiteURL: s.cfg.SuiteURL, SuiteBar: s.bar != nil, Isolated: s.cfg.Out.Isolated()}
}

// localLogin tells whether password sign-in is on. It is always on without single sign-on.
func (s *Server) localLogin() bool { return s.cfg.SSO == nil || !s.cfg.NoLocalLogin }

func (s *Server) ssoCookieName() string { return s.hostCookie("eqc_sso") }

// Short-lived cookies for the sign-in page: the browser was just signed out at the provider, or was just sent to
// single sign-on automatically.
const (
	signedOutCookie = "eqc_signed_out"
	ssoAutoCookie   = "eqc_sso_auto"
)

// hostCookie gives a cookie name the __Host- prefix when cookies are Secure.
func (s *Server) hostCookie(name string) string {
	if s.cfg.CookieSecure {
		return "__Host-" + name
	}
	return name
}

// setFlagCookie sets a flag cookie for maxAge seconds, or removes it when maxAge is negative.
func (s *Server) setFlagCookie(w http.ResponseWriter, name string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: s.hostCookie(name), Value: "1", Path: "/", MaxAge: maxAge, HttpOnly: true,
		Secure: s.cfg.CookieSecure, SameSite: http.SameSiteLaxMode})
}

// ssoLogin starts single sign-on: authorization code flow with PKCE. The suite's links have the person's language in
// lang; another value is ignored.
func (s *Server) ssoLogin(w http.ResponseWriter, r *http.Request) {
	if s.cfg.SSO == nil {
		http.NotFound(w, r)
		return
	}
	lang := r.URL.Query().Get("lang")
	if !i18n.Supported(lang) {
		lang = ""
	}
	p, ok := s.pending.Begin(safeNext(r.URL.Query().Get("next")), lang)
	if !ok {
		s.ssoError(w, r, http.StatusServiceUnavailable, "sso.unavailable")
		return
	}
	target, err := s.cfg.SSO.AuthCodeURL(r.Context(), p.State, p.Nonce, p.Verifier, p.Lang)
	if err != nil {
		s.log.Warn("single sign-on provider not reachable", "error", err)
		s.ssoError(w, r, http.StatusServiceUnavailable, "sso.unavailable")
		return
	}
	// The callback is a cross-site navigation from the provider, so this cookie must be SameSite=Lax.
	http.SetCookie(w, &http.Cookie{Name: s.ssoCookieName(), Value: p.State, Path: "/", MaxAge: 600, HttpOnly: true,
		Secure: s.cfg.CookieSecure, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// ssoCallback finishes single sign-on.
func (s *Server) ssoCallback(w http.ResponseWriter, r *http.Request) {
	if s.cfg.SSO == nil {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	c, cookieErr := r.Cookie(s.ssoCookieName())
	http.SetCookie(w, &http.Cookie{Name: s.ssoCookieName(), Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		Secure: s.cfg.CookieSecure, SameSite: http.SameSiteLaxMode})
	state := q.Get("state")
	if cookieErr != nil || state == "" || subtle.ConstantTimeCompare([]byte(c.Value), []byte(state)) != 1 {
		s.ssoError(w, r, http.StatusBadRequest, "sso.failed")
		return
	}
	p, ok := s.pending.Finish(state)
	if !ok {
		s.ssoError(w, r, http.StatusBadRequest, "sso.failed")
		return
	}
	if e := q.Get("error"); e != "" {
		s.log.Info("single sign-on refused by the provider", "error", e)
		s.ssoError(w, r, http.StatusBadRequest, "sso.failed")
		return
	}
	claims, tokens, err := s.cfg.SSO.Exchange(r.Context(), q.Get("code"), p.Verifier, p.Nonce)
	if err != nil {
		if errors.Is(err, sso.ErrUnavailable) {
			s.ssoError(w, r, http.StatusServiceUnavailable, "sso.unavailable")
			return
		}
		s.log.Warn("single sign-on failed", "error", err)
		s.ssoError(w, r, http.StatusBadRequest, "sso.failed")
		return
	}
	user, status, key := s.linkIdentity(r, claims)
	if key != "" {
		s.ssoError(w, r, status, key)
		return
	}
	// The language chosen in the suite is saved before the first page. A failure does not stop the sign-in.
	if p.Lang != "" && p.Lang != user.Language {
		if err := s.store.SetLanguage(r.Context(), user.ID, p.Lang); err != nil {
			s.log.Error("the suite's language could not be saved", "error", err)
		}
	}
	token, err := s.store.CreateSSOSession(r.Context(), user.ID, tokens.IDToken, claims.SessionID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	// The suite bar calls the dashboard with the person's own access token, kept in the server's memory.
	if s.bar != nil && tokens.AccessToken != "" {
		s.bar.Tokens.Put(store.HashToken(token), suitebar.Tokens{Access: tokens.AccessToken, Refresh: tokens.RefreshToken,
			Expiry: tokens.Expiry})
	}
	s.store.RecordLogin(r.Context(), user.ID)
	s.setSessionCookie(w, token, int(s.cfg.SessionMax.Seconds()))
	http.Redirect(w, r, p.Next, http.StatusSeeOther)
}

// backchannelLogout ends sessions when the provider tells that the person signed out there or in another app (OpenID
// Connect Back-Channel Logout). The provider calls it from its server, so there is no cookie and no CSRF token: the
// signature of the logout token is the authorization.
func (s *Server) backchannelLogout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.cfg.SSO == nil {
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	invalid := func() { writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"}) }
	if err := r.ParseForm(); err != nil {
		invalid()
		return
	}
	sid, subject, err := s.cfg.SSO.VerifyLogoutToken(r.Context(), r.PostForm.Get("logout_token"))
	if errors.Is(err, sso.ErrUnavailable) {
		s.log.Warn("sign-out from the provider could not be checked", "error", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "unavailable"})
		return
	}
	if err != nil {
		s.log.Warn("sign-out from the provider refused", "error", err)
		invalid()
		return
	}
	ended, err := s.store.EndSSOSessions(r.Context(), sid, subject)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	for _, session := range ended {
		s.forgetTokens(session)
	}
	s.log.Info("signed out by the provider", "sessions", len(ended))
	w.WriteHeader(http.StatusOK)
}

// linkIdentity maps the claims to a local user. On failure it returns the status and message key to show.
func (s *Server) linkIdentity(r *http.Request, claims sso.Claims) (store.User, int, string) {
	role, ok := claims.Role()
	if !ok {
		return store.User{}, http.StatusForbidden, "sso.no_access"
	}
	if claims.Email == "" {
		return store.User{}, http.StatusForbidden, "sso.no_email"
	}
	user, err := s.store.LinkIdentity(r.Context(), claims.Identity(role, s.anonymousLang(r)))
	switch {
	case errors.Is(err, store.ErrEmailUnverified), errors.Is(err, store.ErrEmailLinked), errors.Is(err, store.ErrDemoUser):
		s.log.Warn("single sign-on could not be linked to a user", "error", err)
		return store.User{}, http.StatusForbidden, "sso.email_conflict"
	case err != nil:
		s.log.Error("single sign-on linking failed", "error", err)
		return store.User{}, http.StatusInternalServerError, "sso.failed"
	case !user.Active:
		return store.User{}, http.StatusForbidden, "sso.inactive"
	}
	return user, 0, ""
}

func (s *Server) ssoError(w http.ResponseWriter, r *http.Request, status int, key string) {
	p := s.page(r, nil, "", "", nil)
	p.Title, p.Data = p.L.T("sso.error_title"), p.L.T(key)
	s.render(w, r, status, "error", p)
}
