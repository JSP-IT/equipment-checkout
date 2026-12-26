package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/auth"
	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/i18n"
	"github.com/JSP-IT/equipment-checkout/internal/reminders"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

// --- categories ---

type categoryForm struct {
	ID          string
	Name        string
	Description string
	LoanDays    string
	Errors      map[string]string
}

func (f *categoryForm) validate() (store.Category, bool) {
	f.Errors = map[string]string{}
	c := store.Category{ID: f.ID, Name: f.Name, Description: f.Description}
	switch {
	case f.Name == "":
		f.Errors["name"] = "error.required"
	case tooLong(f.Name, 100) || hasControl(f.Name, false):
		f.Errors["name"] = "error.too_long"
	}
	if tooLong(f.Description, 500) || hasControl(f.Description, true) {
		f.Errors["description"] = "error.too_long"
	}
	if f.LoanDays != "" {
		n, err := strconv.Atoi(f.LoanDays)
		if err != nil || n < 1 || n > domain.MaxLoanDays {
			f.Errors["loan_days"] = "error.loan_days"
		}
		c.LoanDays = n
	}
	return c, len(f.Errors) == 0
}

func readCategoryForm(r *http.Request) categoryForm {
	return categoryForm{Name: strings.TrimSpace(r.PostFormValue("name")), Description: strings.TrimSpace(r.PostFormValue("description")),
		LoanDays: strings.TrimSpace(r.PostFormValue("loan_days"))}
}

type categoryListData struct {
	Categories      []store.Category
	DefaultLoanDays int
}

func (s *Server) categoryList(w http.ResponseWriter, r *http.Request, req *request) {
	cats, err := s.store.Categories(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "categories", s.page(r, req, "equipment", req.l.T("nav.categories"),
		categoryListData{Categories: cats, DefaultLoanDays: s.store.Lending(r.Context()).DefaultLoanDays}))
}

func (s *Server) categoryNew(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanManageEquipment(req.user) {
		s.forbidden(w, r, req)
		return
	}
	s.render(w, r, http.StatusOK, "category_form", s.page(r, req, "equipment", req.l.T("category.new"), categoryForm{}))
}

func (s *Server) categoryCreate(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanManageEquipment(req.user) {
		s.forbidden(w, r, req)
		return
	}
	s.saveCategory(w, r, req, readCategoryForm(r), req.l.T("category.new"))
}

func (s *Server) loadCategory(w http.ResponseWriter, r *http.Request, req *request) (store.Category, bool) {
	id := r.PathValue("id")
	if !store.ValidID(id) {
		s.notFound(w, r, req)
		return store.Category{}, false
	}
	c, err := s.store.CategoryByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r, req)
		return c, false
	}
	if err != nil {
		s.serverError(w, r, err)
		return c, false
	}
	return c, true
}

func (s *Server) categoryEdit(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanManageEquipment(req.user) {
		s.forbidden(w, r, req)
		return
	}
	c, ok := s.loadCategory(w, r, req)
	if !ok {
		return
	}
	f := categoryForm{ID: c.ID, Name: c.Name, Description: c.Description}
	if c.LoanDays > 0 {
		f.LoanDays = strconv.Itoa(c.LoanDays)
	}
	s.render(w, r, http.StatusOK, "category_form", s.page(r, req, "equipment", req.l.T("category.edit"), f))
}

func (s *Server) categoryUpdate(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanManageEquipment(req.user) {
		s.forbidden(w, r, req)
		return
	}
	c, ok := s.loadCategory(w, r, req)
	if !ok {
		return
	}
	f := readCategoryForm(r)
	f.ID = c.ID
	s.saveCategory(w, r, req, f, req.l.T("category.edit"))
}

func (s *Server) saveCategory(w http.ResponseWriter, r *http.Request, req *request, f categoryForm, title string) {
	c, ok := f.validate()
	if ok {
		_, err := s.store.SaveCategory(r.Context(), c, req.actor())
		switch {
		case errors.Is(err, store.ErrCategoryTaken):
			f.Errors["name"] = "error.category_taken"
		case errors.Is(err, store.ErrNotFound):
			s.notFound(w, r, req)
			return
		case err != nil:
			s.serverError(w, r, err)
			return
		default:
			redirect(w, r, "/categories?notice=saved")
			return
		}
	}
	p := s.page(r, req, "equipment", title, f)
	p.Error = req.l.T("error.form")
	s.render(w, r, http.StatusUnprocessableEntity, "category_form", p)
}

func (s *Server) categoryDelete(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanManageEquipment(req.user) {
		s.forbidden(w, r, req)
		return
	}
	c, ok := s.loadCategory(w, r, req)
	if !ok {
		return
	}
	if err := s.store.DeleteCategory(r.Context(), c.ID, req.actor()); err != nil {
		s.serverError(w, r, err)
		return
	}
	redirect(w, r, "/categories?notice=deleted")
}

// --- settings ---

type settingsData struct {
	OrgName         string
	DefaultLoanDays string
	ReminderBefore  string
	ReminderOverdue string
	RemindBorrowers bool
	RemindStaff     bool
	SMTP            *reminders.SMTPConfig // nil when email is off
	BaseURL         string
	Timezone        string
	DefaultLang     string
	Version         string
	Errors          map[string]string
}

func (s *Server) settingsData(ctx context.Context) settingsData {
	l := s.store.Lending(ctx)
	d := settingsData{OrgName: l.OrgName, DefaultLoanDays: strconv.Itoa(l.DefaultLoanDays), ReminderBefore: domain.FormatDays(l.ReminderBefore),
		ReminderOverdue: domain.FormatDays(l.ReminderOverdue), RemindBorrowers: l.RemindBorrowers, RemindStaff: l.RemindStaff,
		BaseURL: s.cfg.BaseURL, Timezone: s.cfg.Location.String(), DefaultLang: s.cfg.DefaultLang, Version: s.cfg.Version,
		Errors: map[string]string{}}
	if m, ok := s.mailer.(*reminders.SMTPMailer); ok {
		c := m.Config
		c.Password = ""
		d.SMTP = &c
	}
	return d
}

func (s *Server) settingsPage(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanManageUsers(req.user) {
		s.forbidden(w, r, req)
		return
	}
	s.render(w, r, http.StatusOK, "settings", s.page(r, req, "settings", req.l.T("nav.settings"), s.settingsData(r.Context())))
}

func (s *Server) settingsSave(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanManageUsers(req.user) {
		s.forbidden(w, r, req)
		return
	}
	d := s.settingsData(r.Context())
	d.OrgName = strings.TrimSpace(r.PostFormValue("org_name"))
	d.DefaultLoanDays = strings.TrimSpace(r.PostFormValue("default_loan_days"))
	d.ReminderBefore = strings.TrimSpace(r.PostFormValue("reminder_before"))
	d.ReminderOverdue = strings.TrimSpace(r.PostFormValue("reminder_overdue"))
	d.RemindBorrowers, d.RemindStaff = r.PostFormValue("remind_borrowers") == "on", r.PostFormValue("remind_staff") == "on"
	l := store.Lending{OrgName: d.OrgName, RemindBorrowers: d.RemindBorrowers, RemindStaff: d.RemindStaff}
	if tooLong(d.OrgName, 100) || hasControl(d.OrgName, false) {
		d.Errors["org_name"] = "error.too_long"
	}
	n, err := strconv.Atoi(d.DefaultLoanDays)
	if err != nil || n < 1 || n > domain.MaxLoanDays {
		d.Errors["default_loan_days"] = "error.loan_days"
	}
	l.DefaultLoanDays = n
	if l.ReminderBefore, err = domain.ParseDays(d.ReminderBefore, domain.MaxReminderBefore); err != nil {
		d.Errors["reminder_before"] = "error.reminder_before"
	}
	if l.ReminderOverdue, err = domain.ParseDays(d.ReminderOverdue, domain.MaxReminderOverdue); err != nil || containsZero(l.ReminderOverdue) {
		d.Errors["reminder_overdue"] = "error.reminder_overdue"
	}
	if len(d.Errors) > 0 {
		p := s.page(r, req, "settings", req.l.T("nav.settings"), d)
		p.Error = req.l.T("error.form")
		s.render(w, r, http.StatusUnprocessableEntity, "settings", p)
		return
	}
	if err := s.store.SaveLending(r.Context(), l); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.store.Audit(r.Context(), req.actor(), store.AuditSettingsChanged, "lending", "")
	redirect(w, r, "/settings?notice=saved")
}

func containsZero(days []int) bool {
	for _, d := range days {
		if d == 0 {
			return true
		}
	}
	return false
}

// emailOff tells why there is no email.
func (s *Server) emailOff(req *request) string {
	if s.cfg.Out.Isolated() {
		return req.l.T("isolated.email")
	}
	return req.l.T("settings.email_off")
}

// settingsTestEmail sends a test email to the signed-in administrator.
func (s *Server) settingsTestEmail(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanManageUsers(req.user) {
		s.forbidden(w, r, req)
		return
	}
	p := s.page(r, req, "settings", req.l.T("nav.settings"), s.settingsData(r.Context()))
	if s.mailer == nil {
		p.Error = s.emailOff(req)
		s.render(w, r, http.StatusConflict, "settings", p)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	msg := reminders.Message{To: req.user.Email, Subject: req.l.T("settings.test_subject"), Text: req.l.T("settings.test_body")}
	if err := s.mailer.Send(ctx, msg); err != nil {
		s.log.Warn("test email failed", "error", err)
		p.Error = req.l.T("settings.test_failed", err.Error())
		s.render(w, r, http.StatusBadGateway, "settings", p)
		return
	}
	p.Notice = req.l.T("settings.test_sent", req.user.Email)
	s.render(w, r, http.StatusOK, "settings", p)
}

// settingsRunReminders sends the reminders that are due now instead of waiting for the next scheduled run.
func (s *Server) settingsRunReminders(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanManageUsers(req.user) {
		s.forbidden(w, r, req)
		return
	}
	p := s.page(r, req, "settings", req.l.T("nav.settings"), s.settingsData(r.Context()))
	if s.scheduler == nil || s.mailer == nil {
		p.Error = s.emailOff(req)
		s.render(w, r, http.StatusConflict, "settings", p)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	res, err := s.scheduler.Run(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	p.Notice = req.l.T("settings.run_result", res.Sent, res.Items, res.Failed)
	s.render(w, r, http.StatusOK, "settings", p)
}

// --- audit trail ---

type auditData struct {
	Entity string
	Events []store.AuditEvent
	Before int64 // the next page, or 0
	Loc    *time.Location
}

var auditEntities = []string{"equipment", "loan", "borrower", "category", "inventory", "data", "settings", "webhook", "api_token", "user"}

func (s *Server) auditPage(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanManageUsers(req.user) {
		s.forbidden(w, r, req)
		return
	}
	q := r.URL.Query()
	d := auditData{Entity: q.Get("entity"), Loc: s.cfg.Location}
	valid := false
	for _, e := range auditEntities {
		valid = valid || e == d.Entity
	}
	if !valid {
		d.Entity = ""
	}
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	const pageSize = 100
	events, err := s.store.AuditEvents(r.Context(), store.AuditFilter{Entity: d.Entity, Before: before, Limit: pageSize + 1})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if len(events) > pageSize {
		events = events[:pageSize]
		d.Before = events[pageSize-1].ID
	}
	d.Events = events
	s.render(w, r, http.StatusOK, "audit", s.page(r, req, "settings", req.l.T("audit.title"), d))
}

// auditLink returns the page of an audit entry's record, or "".
func auditLink(e store.AuditEvent) string {
	switch e.Entity {
	case "equipment":
		if e.Action != store.AuditEquipmentDeleted {
			return "/equipment/" + e.EntityID
		}
	case "loan":
		return "/loans/" + e.EntityID
	case "inventory":
		return "/inventory/" + e.EntityID
	case "borrower":
		if e.Action != store.AuditBorrowerDeleted {
			return "/borrowers/" + e.EntityID
		}
	case "webhook":
		if !strings.HasSuffix(e.Details, "deleted") {
			return "/settings/webhooks/" + e.EntityID
		}
	case "user":
		return "/users/" + e.EntityID + "/edit"
	}
	return ""
}

func userChange(old, u store.User) string {
	var parts []string
	if old.Role != u.Role {
		parts = append(parts, "role "+string(old.Role)+" → "+string(u.Role))
	}
	if old.Active != u.Active {
		if u.Active {
			parts = append(parts, "activated")
		} else {
			parts = append(parts, "deactivated")
		}
	}
	if old.Name != u.Name || !strings.EqualFold(old.Email, u.Email) || old.Language != u.Language {
		parts = append(parts, "details")
	}
	return strings.Join(parts, ", ")
}

// --- users ---

type userForm struct {
	ID       int64
	Email    string
	Name     string
	Role     string
	Language string
	Active   bool
	Self     bool
	Roles    []store.Role
	// SSOUser and HasPassword describe an existing user: linked to single sign-on, able to use a password.
	SSOUser     bool
	HasPassword bool
	Languages   []string
	Errors      map[string]string
}

func readUserForm(r *http.Request) userForm {
	return userForm{Email: strings.TrimSpace(r.PostFormValue("email")), Name: strings.TrimSpace(r.PostFormValue("name")),
		Role: r.PostFormValue("role"), Language: r.PostFormValue("language"), Active: r.PostFormValue("active") == "on",
		Roles: store.Roles, Languages: i18n.Languages}
}

func (f *userForm) validate() store.User {
	f.Errors = map[string]string{}
	switch {
	case f.Name == "":
		f.Errors["name"] = "error.required"
	case tooLong(f.Name, 100) || hasControl(f.Name, false):
		f.Errors["name"] = "error.too_long"
	}
	switch {
	case f.Email == "":
		f.Errors["email"] = "error.required"
	case len(f.Email) > 254 || !reminders.ValidAddress(f.Email):
		f.Errors["email"] = "error.email"
	}
	if !store.Role(f.Role).Valid() {
		f.Errors["role"] = "error.invalid"
	}
	if !i18n.Supported(f.Language) {
		f.Errors["language"] = "error.invalid"
	}
	return store.User{ID: f.ID, Email: f.Email, Name: f.Name, Role: store.Role(f.Role), Language: f.Language, Active: f.Active}
}

type userListData struct {
	Users []store.User
	Loc   *time.Location
}

func (s *Server) userList(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanManageUsers(req.user) {
		s.forbidden(w, r, req)
		return
	}
	users, err := s.store.Users(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "users", s.page(r, req, "users", req.l.T("nav.users"), userListData{Users: users, Loc: s.cfg.Location}))
}

func (s *Server) userNew(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanManageUsers(req.user) {
		s.forbidden(w, r, req)
		return
	}
	// With single sign-on only, people and their passwords are managed at the provider.
	if !s.localLogin() {
		s.notFound(w, r, req)
		return
	}
	f := userForm{Role: string(store.RoleUser), Language: req.user.Language, Active: true, Roles: store.Roles, Languages: i18n.Languages}
	s.render(w, r, http.StatusOK, "user_form", s.page(r, req, "users", req.l.T("user.new"), f))
}

func (s *Server) userCreate(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanManageUsers(req.user) {
		s.forbidden(w, r, req)
		return
	}
	// With single sign-on only, people and their passwords are managed at the provider.
	if !s.localLogin() {
		s.notFound(w, r, req)
		return
	}
	f := readUserForm(r)
	f.Active = true
	u := f.validate()
	password := r.PostFormValue("password")
	if err := auth.ValidatePassword(password); err != nil {
		f.Errors["password"] = passwordErrorKey(err)
	}
	if len(f.Errors) == 0 {
		hash, err := auth.HashPassword(password)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		u.PasswordHash = hash
		id, err := s.store.CreateUser(r.Context(), u)
		switch {
		case errors.Is(err, store.ErrEmailTaken):
			f.Errors["email"] = "error.email_taken"
		case err != nil:
			s.serverError(w, r, err)
			return
		default:
			s.store.Audit(r.Context(), req.actor(), store.AuditUserChanged, strconv.FormatInt(id, 10), "created, "+string(u.Role))
			redirect(w, r, "/users?notice=user_created")
			return
		}
	}
	p := s.page(r, req, "users", req.l.T("user.new"), f)
	p.Error = req.l.T("error.form")
	s.render(w, r, http.StatusUnprocessableEntity, "user_form", p)
}

func (s *Server) loadUser(w http.ResponseWriter, r *http.Request, req *request) (store.User, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.notFound(w, r, req)
		return store.User{}, false
	}
	u, err := s.store.UserByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r, req)
		return u, false
	}
	if err != nil {
		s.serverError(w, r, err)
		return u, false
	}
	return u, true
}

func (s *Server) userEdit(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanManageUsers(req.user) {
		s.forbidden(w, r, req)
		return
	}
	u, ok := s.loadUser(w, r, req)
	if !ok {
		return
	}
	f := userForm{ID: u.ID, Email: u.Email, Name: u.Name, Role: string(u.Role), Language: u.Language, Active: u.Active,
		Self: u.ID == req.user.ID, Roles: store.Roles, Languages: i18n.Languages, SSOUser: u.SingleSignOn(), HasPassword: u.HasPassword()}
	s.render(w, r, http.StatusOK, "user_form", s.page(r, req, "users", req.l.T("user.edit"), f))
}

func (s *Server) userUpdate(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanManageUsers(req.user) {
		s.forbidden(w, r, req)
		return
	}
	old, ok := s.loadUser(w, r, req)
	if !ok {
		return
	}
	f := readUserForm(r)
	f.ID, f.Self, f.SSOUser, f.HasPassword = old.ID, old.ID == req.user.ID, old.SingleSignOn(), old.HasPassword()
	u := f.validate()
	if len(f.Errors) == 0 {
		err := s.store.UpdateUser(r.Context(), u)
		switch {
		case errors.Is(err, store.ErrEmailTaken):
			f.Errors["email"] = "error.email_taken"
		case errors.Is(err, store.ErrLastAdmin):
			f.Errors["role"] = "error.last_admin"
		case err != nil:
			s.serverError(w, r, err)
			return
		default:
			s.store.Audit(r.Context(), req.actor(), store.AuditUserChanged, strconv.FormatInt(u.ID, 10), userChange(old, u))
			if f.Self && u.Language != old.Language {
				s.tellSuiteLanguage(r, req, u.Language)
			}
			redirect(w, r, "/users?notice=saved")
			return
		}
	}
	p := s.page(r, req, "users", req.l.T("user.edit"), f)
	p.Error = req.l.T("error.form")
	s.render(w, r, http.StatusUnprocessableEntity, "user_form", p)
}

// userPassword sets a new password for a user and signs them out everywhere (except this browser, when
// administrators change their own).
func (s *Server) userPassword(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanManageUsers(req.user) {
		s.forbidden(w, r, req)
		return
	}
	// With single sign-on only, people and their passwords are managed at the provider.
	if !s.localLogin() {
		s.notFound(w, r, req)
		return
	}
	u, ok := s.loadUser(w, r, req)
	if !ok {
		return
	}
	password := r.PostFormValue("password")
	if err := auth.ValidatePassword(password); err != nil {
		f := userForm{ID: u.ID, Email: u.Email, Name: u.Name, Role: string(u.Role), Language: u.Language, Active: u.Active,
			Self: u.ID == req.user.ID, Roles: store.Roles, Languages: i18n.Languages, Errors: map[string]string{"password": passwordErrorKey(err)}}
		p := s.page(r, req, "users", req.l.T("user.edit"), f)
		p.Error = req.l.T("error.form")
		s.render(w, r, http.StatusUnprocessableEntity, "user_form", p)
		return
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	keep := ""
	if u.ID == req.user.ID {
		keep = req.session.TokenHash
	}
	if err := s.store.SetPassword(r.Context(), u.ID, hash, keep); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.store.Audit(r.Context(), req.actor(), store.AuditUserChanged, strconv.FormatInt(u.ID, 10), "password set")
	redirect(w, r, "/users?notice=password_set")
}
