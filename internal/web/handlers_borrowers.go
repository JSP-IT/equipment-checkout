package web

import (
	"errors"
	"net/http"
	"strings"

	"github.com/JSP-IT/equipment-checkout/internal/auth"
	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/reminders"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

type borrowerListData struct {
	Q               string
	IncludeInactive bool
	Borrowers       []store.Borrower
}

func (s *Server) borrowerList(w http.ResponseWriter, r *http.Request, req *request) {
	q := r.URL.Query()
	d := borrowerListData{Q: strings.TrimSpace(q.Get("q")), IncludeInactive: q.Get("inactive") == "1"}
	if len(d.Q) > 200 {
		d.Q = d.Q[:200]
	}
	var err error
	if d.Borrowers, err = s.store.ListBorrowers(r.Context(), store.BorrowerFilter{Q: d.Q, IncludeInactive: d.IncludeInactive}); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "borrowers", s.page(r, req, "borrowers", req.l.T("nav.borrowers"), d))
}

type borrowerForm struct {
	ID        string
	Name      string
	Reference string
	Group     string
	Email     string
	Notes     string
	Active    bool
	Next      string // the item to go back to after adding a borrower during a checkout
	Errors    map[string]string
}

func readBorrowerForm(r *http.Request) borrowerForm {
	v := func(k string) string { return strings.TrimSpace(r.PostFormValue(k)) }
	return borrowerForm{Name: v("name"), Reference: v("reference"), Group: v("group"), Email: v("email"), Notes: v("notes"),
		Active: r.PostFormValue("active") == "on", Next: nextItem(r.PostFormValue("next"))}
}

// nextItem accepts only an item's ID as the place to go back to.
func nextItem(id string) string {
	if store.ValidID(id) {
		return id
	}
	return ""
}

// validateBorrower checks a borrower as the form, the import and the API enter them.
func validateBorrower(in store.BorrowerInput) map[string]string {
	errs := map[string]string{}
	switch {
	case in.Name == "":
		errs["name"] = "error.required"
	case tooLong(in.Name, domain.MaxName) || hasControl(in.Name, false):
		errs["name"] = "error.too_long"
	}
	for field, v := range map[string]string{"reference": in.Reference, "group": in.Group} {
		if tooLong(v, 100) || hasControl(v, false) {
			errs[field] = "error.too_long"
		}
	}
	if in.Email != "" && (len(in.Email) > 254 || !reminders.ValidAddress(in.Email)) {
		errs["email"] = "error.email"
	}
	if tooLong(in.Notes, 500) || hasControl(in.Notes, true) {
		errs["notes"] = "error.too_long"
	}
	return errs
}

func (s *Server) loadBorrower(w http.ResponseWriter, r *http.Request, req *request) (store.Borrower, bool) {
	id := r.PathValue("id")
	if !store.ValidID(id) {
		s.notFound(w, r, req)
		return store.Borrower{}, false
	}
	b, err := s.store.BorrowerByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r, req)
		return b, false
	}
	if err != nil {
		s.serverError(w, r, err)
		return b, false
	}
	return b, true
}

type borrowerShowData struct {
	Borrower store.Borrower
	Loans    []store.Loan
}

func (s *Server) borrowerShow(w http.ResponseWriter, r *http.Request, req *request) {
	b, ok := s.loadBorrower(w, r, req)
	if !ok {
		return
	}
	loans, err := s.store.ListLoans(r.Context(), store.LoanFilter{BorrowerID: b.ID, Today: s.today(), MaxRows: 500})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "borrower", s.page(r, req, "borrowers", b.Name, borrowerShowData{Borrower: b, Loans: loans}))
}

func (s *Server) borrowerNew(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanLend(req.user) {
		s.forbidden(w, r, req)
		return
	}
	f := borrowerForm{Active: true, Next: nextItem(r.URL.Query().Get("next"))}
	s.render(w, r, http.StatusOK, "borrower_form", s.page(r, req, "borrowers", req.l.T("borrower.new"), f))
}

func (s *Server) borrowerEdit(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanLend(req.user) {
		s.forbidden(w, r, req)
		return
	}
	b, ok := s.loadBorrower(w, r, req)
	if !ok {
		return
	}
	if b.Anonymized {
		s.notFound(w, r, req)
		return
	}
	f := borrowerForm{ID: b.ID, Name: b.Name, Reference: b.Reference, Group: b.Group, Email: b.Email, Notes: b.Notes, Active: b.Active}
	s.render(w, r, http.StatusOK, "borrower_form", s.page(r, req, "borrowers", req.l.T("borrower.edit"), f))
}

func (s *Server) borrowerCreate(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanLend(req.user) {
		s.forbidden(w, r, req)
		return
	}
	f := readBorrowerForm(r)
	f.Active = true
	s.saveBorrower(w, r, req, f, req.l.T("borrower.new"))
}

func (s *Server) borrowerUpdate(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanLend(req.user) {
		s.forbidden(w, r, req)
		return
	}
	b, ok := s.loadBorrower(w, r, req)
	if !ok {
		return
	}
	f := readBorrowerForm(r)
	f.ID, f.Next = b.ID, ""
	s.saveBorrower(w, r, req, f, req.l.T("borrower.edit"))
}

func (s *Server) saveBorrower(w http.ResponseWriter, r *http.Request, req *request, f borrowerForm, title string) {
	in := store.BorrowerInput{Name: f.Name, Reference: f.Reference, Group: f.Group, Email: f.Email, Notes: f.Notes, Active: f.Active}
	f.Errors = validateBorrower(in)
	if len(f.Errors) == 0 {
		var b store.Borrower
		var err error
		if f.ID == "" {
			b, err = s.store.CreateBorrower(r.Context(), in, req.actor())
		} else {
			b, err = s.store.UpdateBorrower(r.Context(), f.ID, in, req.actor())
		}
		switch {
		case err == nil:
			switch {
			case f.Next != "":
				redirect(w, r, "/equipment/"+f.Next+"?borrower="+b.ID+"#checkout")
			case f.ID == "":
				redirect(w, r, "/borrowers/"+b.ID+"?notice=created")
			default:
				redirect(w, r, "/borrowers/"+b.ID+"?notice=saved")
			}
			return
		case errors.Is(err, store.ErrReferenceTaken):
			f.Errors["reference"] = "error.reference_taken"
		case errors.Is(err, store.ErrNotFound):
			s.notFound(w, r, req)
			return
		default:
			s.serverError(w, r, err)
			return
		}
	}
	p := s.page(r, req, "borrowers", title, f)
	p.Error = req.l.T("error.form")
	s.render(w, r, http.StatusUnprocessableEntity, "borrower_form", p)
}

func (s *Server) borrowerAnonymize(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanRemoveBorrowers(req.user) {
		s.forbidden(w, r, req)
		return
	}
	b, ok := s.loadBorrower(w, r, req)
	if !ok {
		return
	}
	err := s.store.AnonymizeBorrower(r.Context(), b.ID, req.actor())
	switch {
	case errors.Is(err, store.ErrOpenLoans):
		redirect(w, r, "/borrowers/"+b.ID+"?notice=open_loans")
	case err != nil:
		s.serverError(w, r, err)
	default:
		redirect(w, r, "/borrowers/"+b.ID+"?notice=anonymized")
	}
}

func (s *Server) borrowerDelete(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanRemoveBorrowers(req.user) {
		s.forbidden(w, r, req)
		return
	}
	b, ok := s.loadBorrower(w, r, req)
	if !ok {
		return
	}
	err := s.store.DeleteBorrower(r.Context(), b.ID, req.actor())
	switch {
	case errors.Is(err, store.ErrHasLoans):
		redirect(w, r, "/borrowers/"+b.ID+"?notice=has_loans")
	case err != nil:
		s.serverError(w, r, err)
	default:
		redirect(w, r, "/borrowers?notice=deleted")
	}
}
