package web

import (
	"bytes"
	"html/template"
	"io/fs"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/auth"
	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/i18n"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

var funcs = template.FuncMap{
	"add":       func(a, b int) int { return a + b },
	"languages": func() []string { return i18n.Languages },
	"err":       func(errs map[string]string, field string) string { return errs[field] },
	"availabilityBadge": func(l i18n.Localizer, a domain.Availability) badge {
		return badge{Class: "av-" + strings.ReplaceAll(string(a), "_", "-"), Text: l.Availability(a)}
	},
	"stateBadge": func(l i18n.Localizer, s domain.LoanState) badge {
		return badge{Class: "st-" + strings.ReplaceAll(string(s), "_", "-"), Text: l.State(s)}
	},
	"conditionBadge": func(l i18n.Localizer, c domain.Condition) badge {
		return badge{Class: "cond-" + string(c), Text: l.Condition(c)}
	},
	"loans": func(p Page, loans []store.Loan, show string) loanRows {
		return loanRows{P: p, Loans: loans, Show: show}
	},
	"equipment":      func(p Page, items []store.Equipment) equipmentRows { return equipmentRows{P: p, Items: items} },
	"conditions":     func() []domain.Condition { return domain.Conditions },
	"statuses":       func() []domain.Status { return domain.Statuses },
	"availabilities": func() []domain.Availability { return domain.Availabilities },
	"loanStates":     func() []domain.LoanState { return domain.LoanStates },
	"str":            func(v any) string { return toString(v) },
	"returnArgs": func(p Page, loanID string, f returnForm, back string) returnArgs {
		return returnArgs{P: p, LoanID: loanID, Form: f, Back: back}
	},
	"webhookArgs": func(p Page, f webhookForm, types []string) webhookArgs {
		return webhookArgs{P: p, Form: f, Types: types}
	},
	"has":           func(list []string, v string) bool { return slices.Contains(list, v) },
	"auditLink":     auditLink,
	"auditEntities": func() []string { return auditEntities },
	"audit":         func(p Page, events []store.AuditEvent) auditRows { return auditRows{P: p, Events: events} },
	"careState":     func(d, today domain.Date) string { return domain.ServiceState(d, today) },
	"careBadge": func(l i18n.Localizer, k domain.ServiceKind, state string) badge {
		switch {
		case state == "overdue" && k == domain.ServiceWarranty:
			return badge{Class: "tone-neutral", Text: l.T("care.ended")}
		case state == "overdue":
			return badge{Class: "tone-danger", Text: l.T("care.overdue")}
		}
		return badge{Class: "tone-warning", Text: l.T("care.soon")}
	},
	"badgeOf":      func(class, text string) badge { return badge{Class: class, Text: text} },
	"careLabel":    careLabel,
	"problemKinds": func() []domain.ProblemKind { return domain.ProblemKinds },
	"problemKind":  func(l i18n.Localizer, k domain.ProblemKind) string { return l.T("problem.kind." + string(k)) },
	"appName":      appName,
}

// careLabel names a kind of care date.
func careLabel(l i18n.Localizer, k domain.ServiceKind) string {
	switch k {
	case domain.ServiceInspection:
		return l.T("field.inspection_due")
	case domain.ServiceCalibration:
		return l.T("field.calibration_due")
	}
	return l.T("field.warranty_ends")
}

// appName names another app of the suite by its id (handover-log), or gives the id of an app it does not know.
func appName(l i18n.Localizer, id string) string {
	key := "app." + strings.ReplaceAll(id, "-", "_")
	if _, ok := i18n.Keys("en")[key]; ok {
		return l.T(key)
	}
	return id
}

func toString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case domain.Condition:
		return string(x)
	case domain.Status:
		return string(x)
	case domain.Availability:
		return string(x)
	case domain.LoanState:
		return string(x)
	case store.Role:
		return string(x)
	case domain.ProblemKind:
		return string(x)
	case domain.ServiceKind:
		return string(x)
	}
	return ""
}

// badge is a coloured label.
type badge struct{ Class, Text string }

// loanRows passes a loan list and the page to the shared table partial. Show is "equipment", "borrower" or
// "both": the columns that name the other side of the loans.
type loanRows struct {
	P     Page
	Loans []store.Loan
	Show  string
}

// equipmentRows passes an equipment list and the page to the shared table partial.
type equipmentRows struct {
	P     Page
	Items []store.Equipment
}

// parseTemplates parses each page together with the layout and the shared partials.
func parseTemplates() (map[string]*template.Template, error) {
	names, err := fs.Glob(templateFS, "templates/*.html")
	if err != nil {
		return nil, err
	}
	pages := map[string]*template.Template{}
	for _, name := range names {
		base := path.Base(name)
		if base == "layout.html" || base == "partials.html" {
			continue
		}
		t, err := template.New(base).Funcs(funcs).ParseFS(templateFS, "templates/layout.html", "templates/partials.html", name)
		if err != nil {
			return nil, err
		}
		pages[strings.TrimSuffix(base, ".html")] = t
	}
	return pages, nil
}

// Page is the data every template gets.
type Page struct {
	L       i18n.Localizer
	User    store.User
	CSRF    string
	Title   string
	Nav     string
	Notice  string
	Error   string
	OrgName string
	Today   domain.Date
	Version string
	Loc     *time.Location
	Data    any
	Auth    authInfo
	// Bare leaves out the header and footer (printable labels).
	Bare bool
}

// The Can methods tell the templates which actions to offer.
func (p Page) CanLend() bool               { return auth.CanLend(p.User) }
func (p Page) CanManageEquipment() bool    { return auth.CanManageEquipment(p.User) }
func (p Page) CanRemoveBorrowers() bool    { return auth.CanRemoveBorrowers(p.User) }
func (p Page) CanExportPersonalData() bool { return auth.CanExportPersonalData(p.User) }
func (p Page) CanImport() bool             { return auth.CanImport(p.User) }
func (p Page) CanManageUsers() bool        { return auth.CanManageUsers(p.User) }
func (p Page) SignedIn() bool              { return p.User.ID != 0 }

func (s *Server) page(r *http.Request, req *request, nav, title string, data any) Page {
	p := Page{Nav: nav, Title: title, Data: data, Today: s.today(), Version: s.cfg.Version, Loc: s.cfg.Location,
		OrgName: s.store.Setting(r.Context(), "org_name", ""), Auth: s.authInfo()}
	if req != nil {
		p.L, p.User, p.CSRF = req.l, req.user, req.session.CSRFToken
	} else {
		p.L = i18n.For(s.anonymousLang(r))
	}
	if n := r.URL.Query().Get("notice"); n != "" {
		key := "notice." + n
		if _, ok := i18n.Keys("en")[key]; ok {
			p.Notice = p.L.T(key)
		}
	}
	return p
}

func (s *Server) anonymousLang(r *http.Request) string {
	if c, err := r.Cookie("lang"); err == nil && i18n.Supported(c.Value) {
		return c.Value
	}
	return i18n.Pick(r.Header.Get("Accept-Language"), s.cfg.DefaultLang)
}

// render writes a page, or only the named block for htmx requests that target part of the page.
func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, name string, p Page) {
	t, ok := s.pages[name]
	if !ok {
		s.log.Error("unknown template", "name", name)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	block := "layout"
	if part := r.Header.Get("HX-Target"); r.Header.Get("HX-Request") == "true" && r.Header.Get("HX-Boosted") != "true" && part != "" {
		if t.Lookup(part) != nil {
			block = part
		}
	}
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, block, p); err != nil {
		s.log.Error("template failed", "name", name, "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Add("Vary", "HX-Request, HX-Target")
	w.WriteHeader(status)
	buf.WriteTo(w)
}

func (s *Server) notFound(w http.ResponseWriter, r *http.Request, req *request) {
	s.render(w, r, http.StatusNotFound, "error", s.page(r, req, "", req.l.T("error.notfound.title"), req.l.T("error.notfound")))
}

func (s *Server) forbidden(w http.ResponseWriter, r *http.Request, req *request) {
	s.render(w, r, http.StatusForbidden, "error", s.page(r, req, "", req.l.T("error.forbidden.title"), req.l.T("error.forbidden")))
}

func (s *Server) serverError(w http.ResponseWriter, r *http.Request, err error) {
	s.log.Error("request failed", "path", r.URL.Path, "error", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}

// redirect sends the browser to target after a POST; htmx follows it as a full navigation.
func redirect(w http.ResponseWriter, r *http.Request, target string) {
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", target)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// tooLong and hasControl are the domain's checks under shorter names.
func tooLong(s string, n int) bool             { return domain.TooLong(s, n) }
func hasControl(s string, multiline bool) bool { return domain.HasControl(s, multiline) }

// auditRows passes audit entries and the page to the shared list partial.
type auditRows struct {
	P      Page
	Events []store.AuditEvent
}

// returnArgs passes the return form of a loan to its partial; Back is the page to come back to.
type returnArgs struct {
	P      Page
	LoanID string
	Form   returnForm
	Back   string
}

// webhookArgs passes an endpoint form to its partial.
type webhookArgs struct {
	P     Page
	Form  webhookForm
	Types []string
}
