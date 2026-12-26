package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"unicode"

	"github.com/JSP-IT/equipment-checkout/internal/auth"
	"github.com/JSP-IT/equipment-checkout/internal/i18n"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

type loginData struct {
	Email string
	Next  string
}

// safeNext accepts only a local path as the place to go after signing in. Browsers leave tabs and line breaks out of an
// address, so "/\t/host" would mean "//host": control characters are not accepted.
func safeNext(next string) string {
	if next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.HasPrefix(next, "/\\") ||
		strings.ContainsFunc(next, unicode.IsControl) {
		return "/"
	}
	return next
}

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	if _, ok := sessionOf(r); ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	next := safeNext(r.URL.Query().Get("next"))
	p := s.page(r, nil, "login", "", loginData{Next: next})
	if e := r.URL.Query().Get("error"); e == "sso" {
		p.Error = p.L.T("sso.failed")
	}
	if _, err := r.Cookie(s.hostCookie(signedOutCookie)); err == nil {
		s.setFlagCookie(w, signedOutCookie, -1)
		p.Notice = p.L.T("notice.signed_out")
	}
	// With single sign-on as the only way in, the page goes straight to the provider, unless it has a message to
	// show or this browser was sent there automatically within the last minute (which stops a redirect loop).
	if !s.localLogin() && p.Error == "" && p.Notice == "" {
		if _, err := r.Cookie(s.hostCookie(ssoAutoCookie)); err != nil {
			s.setFlagCookie(w, ssoAutoCookie, 60)
			http.Redirect(w, r, "/auth/oidc/login?next="+url.QueryEscape(next), http.StatusSeeOther)
			return
		}
	}
	p.Title = p.L.T("login.title")
	s.render(w, r, http.StatusOK, "login", p)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !s.localLogin() {
		http.NotFound(w, r)
		return
	}
	email := strings.TrimSpace(r.PostFormValue("email"))
	password := r.PostFormValue("password")
	next := safeNext(r.PostFormValue("next"))
	ip := s.clientIP(r)
	fail := func(status int, key string) {
		p := s.page(r, nil, "login", "", loginData{Email: email, Next: next})
		p.Title, p.Error = p.L.T("login.title"), p.L.T(key)
		s.render(w, r, status, "login", p)
	}
	if s.throttle.Blocked("ip:"+ip, "email:"+email) {
		fail(http.StatusTooManyRequests, "login.throttled")
		return
	}
	if len(email) > 254 || len(password) > auth.MaxPasswordLength*4 {
		fail(http.StatusUnauthorized, "login.failed")
		return
	}
	user, err := s.store.UserByEmail(r.Context(), email)
	ok := false
	switch {
	case errors.Is(err, store.ErrNotFound):
		auth.CheckUnknownUser(password)
	case err != nil:
		s.serverError(w, r, err)
		return
	default:
		ok = auth.CheckPassword(user.PasswordHash, password) && user.Active
	}
	if !ok {
		s.throttle.Fail("ip:"+ip, "email:"+email)
		s.log.Warn("sign-in failed", "ip", ip)
		fail(http.StatusUnauthorized, "login.failed")
		return
	}
	s.throttle.Reset("email:" + email)
	token, err := s.store.CreateSession(r.Context(), user.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.store.RecordLogin(r.Context(), user.ID)
	s.setSessionCookie(w, token, int(s.cfg.SessionMax.Seconds()))
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// forgetTokens drops what the server keeps in memory for calls to other suite apps in an ended session.
func (s *Server) forgetTokens(session string) {
	if s.bar != nil {
		s.bar.Forget(session)
	}
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	var idToken string
	if sess, ok := sessionOf(r); ok {
		idToken = sess.IDToken
		s.store.DeleteSession(r.Context(), sess.TokenHash)
		s.forgetTokens(sess.TokenHash)
	}
	s.setSessionCookie(w, "", -1)
	// A single sign-on session also ends at the provider, which then returns to the start page.
	if s.cfg.SSO != nil && idToken != "" && s.cfg.BaseURL != "" {
		if target := s.cfg.SSO.LogoutURL(r.Context(), idToken, s.cfg.BaseURL+"/"); target != "" {
			// The provider returns to the start page, so the sign-in page learns from a cookie that this was a
			// sign-out: it shows the notice instead of going straight back to single sign-on.
			s.setFlagCookie(w, signedOutCookie, 300)
			redirect(w, r, target)
			return
		}
	}
	redirect(w, r, "/login?notice=signed_out")
}

// setLanguage changes the language of the sign-in page (signed-in users change theirs under Account).
func (s *Server) setLanguage(w http.ResponseWriter, r *http.Request) {
	lang := r.PostFormValue("lang")
	if i18n.Supported(lang) {
		http.SetCookie(w, &http.Cookie{Name: "lang", Value: lang, Path: "/", MaxAge: 365 * 24 * 3600,
			HttpOnly: true, Secure: s.cfg.CookieSecure, SameSite: http.SameSiteLaxMode})
	}
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

type accountData struct {
	Languages []string
}

func (s *Server) accountPage(w http.ResponseWriter, r *http.Request, req *request) {
	s.render(w, r, http.StatusOK, "account", s.page(r, req, "account", req.l.T("account.title"), accountData{Languages: i18n.Languages}))
}

func (s *Server) accountPassword(w http.ResponseWriter, r *http.Request, req *request) {
	if !s.localLogin() || !req.user.HasPassword() {
		s.notFound(w, r, req)
		return
	}
	current, next, confirm := r.PostFormValue("current"), r.PostFormValue("new"), r.PostFormValue("confirm")
	fail := func(key string) {
		p := s.page(r, req, "account", req.l.T("account.title"), accountData{Languages: i18n.Languages})
		p.Error = req.l.T(key)
		s.render(w, r, http.StatusUnprocessableEntity, "account", p)
	}
	ip := s.clientIP(r)
	if s.throttle.Blocked("pw:" + ip) {
		fail("login.throttled")
		return
	}
	if !auth.CheckPassword(req.user.PasswordHash, current) {
		s.throttle.Fail("pw:" + ip)
		fail("account.wrong_password")
		return
	}
	if err := auth.ValidatePassword(next); err != nil {
		fail(passwordErrorKey(err))
		return
	}
	if next != confirm {
		fail("account.mismatch")
		return
	}
	hash, err := auth.HashPassword(next)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if err := s.store.SetPassword(r.Context(), req.user.ID, hash, req.session.TokenHash); err != nil {
		s.serverError(w, r, err)
		return
	}
	redirect(w, r, "/account?notice=password_changed")
}

func passwordErrorKey(err error) string {
	if errors.Is(err, auth.ErrPasswordTooLong) {
		return "error.password_long"
	}
	return "error.password_short"
}

func (s *Server) accountLanguage(w http.ResponseWriter, r *http.Request, req *request) {
	lang := r.PostFormValue("lang")
	if i18n.Supported(lang) {
		if err := s.store.SetLanguage(r.Context(), req.user.ID, lang); err != nil {
			s.serverError(w, r, err)
			return
		}
		s.tellSuiteLanguage(r, req, lang)
	}
	redirect(w, r, "/account?notice=saved")
}

// tellSuiteLanguage tells the suite's dashboard the language that the signed-in person chose for themselves, so that the
// other apps follow it. Without the suite nothing is sent.
func (s *Server) tellSuiteLanguage(r *http.Request, req *request, lang string) {
	if s.bar != nil {
		s.bar.SetLanguage(context.WithoutCancel(r.Context()), req.session.TokenHash, lang)
	}
}
