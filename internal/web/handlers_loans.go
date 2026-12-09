package web

import (
	"cmp"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/JSP-IT/equipment-checkout/internal/auth"
	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/store"
	"github.com/JSP-IT/equipment-checkout/internal/webhooks"
)

// maxListRows limits the loan list on a page; the CSV export has all of them.
const maxListRows = 500

type loanListData struct {
	State  domain.LoanState
	Q      string
	Loans  []store.Loan
	Query  string
	Capped bool
}

func loanFilter(q url.Values, today domain.Date) store.LoanFilter {
	f := store.LoanFilter{Today: today, Q: strings.TrimSpace(q.Get("q")), State: domain.LoanState(q.Get("state"))}
	if len(f.Q) > 200 {
		f.Q = f.Q[:200]
	}
	if !slices.Contains(domain.LoanStates, f.State) {
		f.State = ""
	}
	if f.State == "" && q.Get("state") == "" {
		f.State = domain.LoanOpen // by default, what is out now
	}
	return f
}

func (s *Server) loanList(w http.ResponseWriter, r *http.Request, req *request) {
	f := loanFilter(r.URL.Query(), s.today())
	f.MaxRows = maxListRows + 1
	loans, err := s.store.ListLoans(r.Context(), f)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d := loanListData{State: f.State, Q: f.Q, Loans: loans}
	if len(loans) > maxListRows {
		d.Loans, d.Capped = loans[:maxListRows], true
	}
	v := url.Values{"state": {string(f.State)}}
	if f.Q != "" {
		v.Set("q", f.Q)
	}
	d.Query = v.Encode()
	s.render(w, r, http.StatusOK, "loans", s.page(r, req, "loans", req.l.T("nav.loans"), d))
}

type returnForm struct {
	Condition string
	Note      string
	Errors    map[string]string
}

type extendForm struct {
	DueDate string
	Errors  map[string]string
}

type loanShowData struct {
	Loan       store.Loan
	Item       store.Equipment
	Return     returnForm
	Extend     extendForm
	Deliveries []store.Delivery
	Audit      []store.AuditEvent
}

func (s *Server) loadLoan(w http.ResponseWriter, r *http.Request, req *request) (store.Loan, bool) {
	id := r.PathValue("id")
	if !store.ValidID(id) {
		s.notFound(w, r, req)
		return store.Loan{}, false
	}
	l, err := s.store.LoanByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r, req)
		return l, false
	}
	if err != nil {
		s.serverError(w, r, err)
		return l, false
	}
	return l, true
}

func (s *Server) loanData(r *http.Request, req *request, l store.Loan) (loanShowData, error) {
	ctx := r.Context()
	d := loanShowData{Loan: l}
	var err error
	if d.Item, err = s.store.EquipmentByID(ctx, l.EquipmentID); err != nil {
		return d, err
	}
	d.Return = returnForm{Condition: string(d.Item.Condition)}
	ext := l.DueDate.AddDays(s.store.Lending(ctx).LoanDaysFor(d.Item))
	if today := s.today(); ext.Before(today) {
		ext = domain.DueDate(today, s.store.Lending(ctx).LoanDaysFor(d.Item))
	}
	d.Extend = extendForm{DueDate: ext.String()}
	if d.Deliveries, err = s.store.Deliveries(ctx, l.ID); err != nil {
		return d, err
	}
	if auth.CanManageUsers(req.user) {
		if d.Audit, err = s.store.AuditEvents(ctx, store.AuditFilter{Entity: "loan", EntityID: l.ID, Limit: 20}); err != nil {
			return d, err
		}
	}
	return d, nil
}

func (s *Server) loanShow(w http.ResponseWriter, r *http.Request, req *request) {
	l, ok := s.loadLoan(w, r, req)
	if !ok {
		return
	}
	d, err := s.loanData(r, req, l)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "loan", s.page(r, req, "loans", l.AssetTag+" "+l.EquipmentName, d))
}

// back returns the page a lending form came from: the item's page or the loan's (the default).
func back(r *http.Request, l store.Loan) string {
	if r.PostFormValue("back") == "equipment" {
		return "/equipment/" + l.EquipmentID
	}
	return "/loans/" + l.ID
}

func (s *Server) loanReturn(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanLend(req.user) {
		s.forbidden(w, r, req)
		return
	}
	l, ok := s.loadLoan(w, r, req)
	if !ok {
		return
	}
	f := returnForm{Condition: r.PostFormValue("condition"), Note: strings.TrimSpace(r.PostFormValue("note")), Errors: map[string]string{}}
	if f.Condition != "" && !domain.Condition(f.Condition).Valid() {
		f.Errors["condition"] = "error.invalid"
	}
	if tooLong(f.Note, domain.MaxShort) || hasControl(f.Note, false) {
		f.Errors["return_note"] = "error.too_long"
	}
	if len(f.Errors) == 0 {
		done, err := s.store.Return(r.Context(), l.ID, domain.Condition(f.Condition), f.Note, req.actor())
		switch {
		case err == nil:
			s.publishLoan(r, webhooks.LoanReturned, done)
			redirect(w, r, back(r, l)+"?notice=returned")
			return
		case errors.Is(err, store.ErrAlreadyReturned):
			redirect(w, r, back(r, l)+"?notice=already_returned")
			return
		default:
			s.serverError(w, r, err)
			return
		}
	}
	d, err := s.loanData(r, req, l)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d.Return = f
	p := s.page(r, req, "loans", l.AssetTag+" "+l.EquipmentName, d)
	p.Error = req.l.T("error.form")
	s.render(w, r, http.StatusUnprocessableEntity, "loan", p)
}

func (s *Server) loanExtend(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanLend(req.user) {
		s.forbidden(w, r, req)
		return
	}
	l, ok := s.loadLoan(w, r, req)
	if !ok {
		return
	}
	f := extendForm{DueDate: strings.TrimSpace(r.PostFormValue("due_date")), Errors: map[string]string{}}
	due, err := domain.ParseDate(f.DueDate)
	switch {
	case err != nil:
		f.Errors["due_date"] = "error.date"
	case domain.CheckDueDate(due, s.today()) != nil:
		f.Errors["due_date"] = "error.due_date"
	}
	if len(f.Errors) == 0 {
		done, err := s.store.Extend(r.Context(), l.ID, due, req.actor())
		switch {
		case err == nil:
			if done.DueDate != l.DueDate {
				s.publishLoan(r, webhooks.LoanExtended, done)
			}
			redirect(w, r, "/loans/"+l.ID+"?notice=extended")
			return
		case errors.Is(err, store.ErrAlreadyReturned):
			redirect(w, r, "/loans/"+l.ID+"?notice=already_returned")
			return
		default:
			s.serverError(w, r, err)
			return
		}
	}
	d, err := s.loanData(r, req, l)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d.Extend = f
	p := s.page(r, req, "loans", l.AssetTag+" "+l.EquipmentName, d)
	p.Error = req.l.T("error.form")
	s.render(w, r, http.StatusUnprocessableEntity, "loan", p)
}

// sortAudit puts audit entries in order, the latest first.
func sortAudit(events []store.AuditEvent) {
	slices.SortFunc(events, func(a, b store.AuditEvent) int { return cmp.Compare(b.ID, a.ID) })
}
