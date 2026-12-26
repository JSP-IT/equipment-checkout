package web

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/JSP-IT/equipment-checkout/internal/auth"
	"github.com/JSP-IT/equipment-checkout/internal/store"
	"github.com/JSP-IT/equipment-checkout/internal/webhooks"
)

// Webhook endpoints and API tokens, for administrators. Secrets and tokens are shown once, on the page that
// answers their creation; they cannot be read again.

type webhookForm struct {
	ID          string
	URL         string
	Description string
	Events      []string
	Active      bool
	Errors      map[string]string
}

type webhookListData struct {
	Endpoints []store.WebhookEndpoint
	Form      webhookForm
	Types     []string
	Secret    string // a new endpoint's secret, shown once
	SecretFor string
}

type webhookShowData struct {
	Endpoint   store.WebhookEndpoint
	Form       webhookForm
	Types      []string
	Deliveries []store.WebhookDelivery
	Secret     string // a new secret, shown once
}

func (s *Server) webhookList(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanManageUsers(req.user) {
		s.forbidden(w, r, req)
		return
	}
	d, err := s.webhookListData(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "webhooks", s.page(r, req, "settings", req.l.T("webhooks.title"), d))
}

func (s *Server) webhookListData(r *http.Request) (webhookListData, error) {
	list, err := s.store.WebhookEndpoints(r.Context())
	return webhookListData{Endpoints: list, Types: webhooks.Types, Form: webhookForm{Active: true}}, err
}

func (s *Server) readWebhookForm(r *http.Request) webhookForm {
	r.ParseForm()
	f := webhookForm{URL: strings.TrimSpace(r.PostFormValue("url")), Description: strings.TrimSpace(r.PostFormValue("description")),
		Active: r.PostFormValue("active") == "on", Errors: map[string]string{}}
	for _, t := range r.PostForm["events"] {
		if webhooks.KnownType(t) && !slices.Contains(f.Events, t) {
			f.Events = append(f.Events, t)
		}
	}
	if err := s.cfg.WebhookGuard.CheckURL(f.URL); err != nil {
		f.Errors["url"] = "error.webhook_url"
	}
	if tooLong(f.Description, 200) || hasControl(f.Description, false) {
		f.Errors["description"] = "error.too_long"
	}
	return f
}

func (s *Server) webhookCreate(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanManageUsers(req.user) {
		s.forbidden(w, r, req)
		return
	}
	f := s.readWebhookForm(r)
	f.Active = true
	d, err := s.webhookListData(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if s.cfg.Out.Isolated() { // the page has no form; its notice tells why
		s.render(w, r, http.StatusConflict, "webhooks", s.page(r, req, "settings", req.l.T("webhooks.title"), d))
		return
	}
	if len(f.Errors) > 0 {
		d.Form = f
		p := s.page(r, req, "settings", req.l.T("webhooks.title"), d)
		p.Error = req.l.T("error.form")
		s.render(w, r, http.StatusUnprocessableEntity, "webhooks", p)
		return
	}
	secret := webhooks.NewSecret()
	id, err := s.store.CreateWebhookEndpoint(r.Context(), store.WebhookEndpoint{URL: f.URL, Description: f.Description, Events: f.Events,
		Secret: secret}, req.actor())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if d, err = s.webhookListData(r); err != nil {
		s.serverError(w, r, err)
		return
	}
	d.Secret, d.SecretFor = secret, id
	p := s.page(r, req, "settings", req.l.T("webhooks.title"), d)
	p.Notice = req.l.T("notice.webhook_created")
	s.render(w, r, http.StatusOK, "webhooks", p)
}

func (s *Server) loadWebhook(w http.ResponseWriter, r *http.Request, req *request) (store.WebhookEndpoint, bool) {
	if !auth.CanManageUsers(req.user) {
		s.forbidden(w, r, req)
		return store.WebhookEndpoint{}, false
	}
	id := r.PathValue("id")
	if !store.ValidID(id) {
		s.notFound(w, r, req)
		return store.WebhookEndpoint{}, false
	}
	e, err := s.store.WebhookEndpoint(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r, req)
		return e, false
	}
	if err != nil {
		s.serverError(w, r, err)
		return e, false
	}
	return e, true
}

func (s *Server) webhookShowData(r *http.Request, e store.WebhookEndpoint) (webhookShowData, error) {
	d := webhookShowData{Endpoint: e, Types: webhooks.Types,
		Form: webhookForm{ID: e.ID, URL: e.URL, Description: e.Description, Events: e.Events, Active: e.Active}}
	var err error
	d.Deliveries, err = s.store.WebhookDeliveries(r.Context(), e.ID, 100)
	return d, err
}

func (s *Server) webhookShow(w http.ResponseWriter, r *http.Request, req *request) {
	e, ok := s.loadWebhook(w, r, req)
	if !ok {
		return
	}
	d, err := s.webhookShowData(r, e)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "webhook", s.page(r, req, "settings", req.l.T("webhooks.endpoint"), d))
}

func (s *Server) webhookUpdate(w http.ResponseWriter, r *http.Request, req *request) {
	e, ok := s.loadWebhook(w, r, req)
	if !ok {
		return
	}
	f := s.readWebhookForm(r)
	f.ID = e.ID
	if len(f.Errors) > 0 {
		d, err := s.webhookShowData(r, e)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		d.Form = f
		p := s.page(r, req, "settings", req.l.T("webhooks.endpoint"), d)
		p.Error = req.l.T("error.form")
		s.render(w, r, http.StatusUnprocessableEntity, "webhook", p)
		return
	}
	if err := s.store.UpdateWebhookEndpoint(r.Context(), store.WebhookEndpoint{ID: e.ID, URL: f.URL, Description: f.Description,
		Events: f.Events, Active: f.Active}, req.actor()); err != nil {
		s.serverError(w, r, err)
		return
	}
	redirect(w, r, "/settings/webhooks/"+e.ID+"?notice=saved")
}

// webhookTest sends a test event to the endpoint (also when it is off), to check the address and the signature.
func (s *Server) webhookTest(w http.ResponseWriter, r *http.Request, req *request) {
	e, ok := s.loadWebhook(w, r, req)
	if !ok {
		return
	}
	if s.cfg.Out.Isolated() { // the page has no button; its notice tells why
		d, err := s.webhookShowData(r, e)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		s.render(w, r, http.StatusConflict, "webhook", s.page(r, req, "settings", req.l.T("webhooks.endpoint"), d))
		return
	}
	if err := s.hooks.PublishTest(r.Context(), e.ID, map[string]any{"message": "This is a test event from Equipment Checkout."}); err != nil {
		s.serverError(w, r, err)
		return
	}
	redirect(w, r, "/settings/webhooks/"+e.ID+"?notice=webhook_test")
}

// webhookRotate replaces the signing secret. Deliveries waiting for a retry are signed with the new one.
func (s *Server) webhookRotate(w http.ResponseWriter, r *http.Request, req *request) {
	e, ok := s.loadWebhook(w, r, req)
	if !ok {
		return
	}
	secret := webhooks.NewSecret()
	if err := s.store.SetWebhookSecret(r.Context(), e.ID, secret, req.actor()); err != nil {
		s.serverError(w, r, err)
		return
	}
	d, err := s.webhookShowData(r, e)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d.Secret = secret
	p := s.page(r, req, "settings", req.l.T("webhooks.endpoint"), d)
	p.Notice = req.l.T("notice.webhook_secret")
	s.render(w, r, http.StatusOK, "webhook", p)
}

func (s *Server) webhookDelete(w http.ResponseWriter, r *http.Request, req *request) {
	e, ok := s.loadWebhook(w, r, req)
	if !ok {
		return
	}
	if err := s.store.DeleteWebhookEndpoint(r.Context(), e.ID, req.actor()); err != nil {
		s.serverError(w, r, err)
		return
	}
	redirect(w, r, "/settings/webhooks?notice=deleted")
}

// --- API tokens ---

type tokenListData struct {
	Tokens  []store.APIToken
	Name    string
	Access  string
	Errors  map[string]string
	Token   string // a new token, shown once
	BaseURL string
}

func (s *Server) tokenListData(r *http.Request) (tokenListData, error) {
	list, err := s.store.APITokens(r.Context())
	base := s.cfg.BaseURL
	if base == "" {
		base = "http://" + r.Host
	}
	return tokenListData{Tokens: list, Access: store.AccessRead, BaseURL: base}, err
}

func (s *Server) tokenList(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanManageUsers(req.user) {
		s.forbidden(w, r, req)
		return
	}
	d, err := s.tokenListData(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "api_tokens", s.page(r, req, "settings", req.l.T("tokens.title"), d))
}

func (s *Server) tokenCreate(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanManageUsers(req.user) {
		s.forbidden(w, r, req)
		return
	}
	d, err := s.tokenListData(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d.Name, d.Access, d.Errors = strings.TrimSpace(r.PostFormValue("name")), r.PostFormValue("access"), map[string]string{}
	switch {
	case d.Name == "":
		d.Errors["name"] = "error.required"
	case tooLong(d.Name, 100) || hasControl(d.Name, false):
		d.Errors["name"] = "error.too_long"
	}
	if d.Access != store.AccessRead && d.Access != store.AccessWrite {
		d.Errors["access"] = "error.invalid"
	}
	if len(d.Errors) > 0 {
		p := s.page(r, req, "settings", req.l.T("tokens.title"), d)
		p.Error = req.l.T("error.form")
		s.render(w, r, http.StatusUnprocessableEntity, "api_tokens", p)
		return
	}
	token, _, err := s.store.CreateAPIToken(r.Context(), d.Name, d.Access, req.actor())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if d, err = s.tokenListData(r); err != nil {
		s.serverError(w, r, err)
		return
	}
	d.Token = token
	p := s.page(r, req, "settings", req.l.T("tokens.title"), d)
	p.Notice = req.l.T("notice.token_created")
	s.render(w, r, http.StatusOK, "api_tokens", p)
}

func (s *Server) tokenRevoke(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanManageUsers(req.user) {
		s.forbidden(w, r, req)
		return
	}
	id := r.PathValue("id")
	if !store.ValidID(id) {
		s.notFound(w, r, req)
		return
	}
	err := s.store.RevokeAPIToken(r.Context(), id, req.actor())
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r, req)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	redirect(w, r, "/settings/api-tokens?notice=token_revoked")
}
