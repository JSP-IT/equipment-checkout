package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/JSP-IT/equipment-checkout/internal/auth"
	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/store"
	"github.com/JSP-IT/equipment-checkout/internal/webhooks"
)

// --- dashboard ---

type dashboardData struct {
	Availability map[string]int // by domain.Availability
	Loans        map[string]int // open loans by domain.LoanState
	Overdue      []store.Loan
	DueSoon      []store.Loan // due today or within DueSoonDays
	Activity     []store.AuditEvent
	Loaned       map[string]store.Loan // the loans of the activity entries
	Total        int
	NoEmail      bool
}

func (s *Server) dashboard(w http.ResponseWriter, r *http.Request, req *request) {
	ctx := r.Context()
	today := s.today()
	avail, err := s.store.AvailabilityCounts(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	counts, err := s.store.LoanCounts(ctx, today)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	overdue, err := s.store.ListLoans(ctx, store.LoanFilter{State: domain.LoanOverdue, Today: today, MaxRows: 20})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	soon, err := s.store.ListLoans(ctx, store.LoanFilter{OpenOnly: true, Today: today, DueFrom: today, DueTo: today.AddDays(domain.DueSoonDays), MaxRows: 20})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d := dashboardData{Availability: map[string]int{}, Loans: map[string]int{}, Overdue: overdue, DueSoon: soon, Loaned: map[string]store.Loan{},
		NoEmail: s.mailer == nil}
	for a, n := range avail {
		d.Availability[string(a)] = n
		d.Total += n
	}
	for st, n := range counts {
		d.Loans[string(st)] = n
	}
	for _, action := range []string{store.AuditLoanCheckedOut, store.AuditLoanReturned} {
		events, err := s.store.AuditEvents(ctx, store.AuditFilter{Action: action, Limit: 8})
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		d.Activity = append(d.Activity, events...)
	}
	sortAudit(d.Activity)
	if len(d.Activity) > 8 {
		d.Activity = d.Activity[:8]
	}
	for _, e := range d.Activity {
		if l, err := s.store.LoanByID(ctx, e.EntityID); err == nil {
			d.Loaned[e.EntityID] = l
		}
	}
	s.render(w, r, http.StatusOK, "dashboard", s.page(r, req, "dashboard", req.l.T("nav.dashboard"), d))
}

// find opens an item by its asset tag (as a barcode or QR scanner types it), or searches.
func (s *Server) find(w http.ResponseWriter, r *http.Request, req *request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		http.Redirect(w, r, "/equipment", http.StatusSeeOther)
		return
	}
	// A scanned QR label gives the item's address; take the ID from its end.
	if i := strings.LastIndex(q, "/equipment/"); i >= 0 && store.ValidID(q[i+len("/equipment/"):]) {
		q = q[i+len("/equipment/"):]
	}
	if store.ValidID(q) {
		if e, err := s.store.EquipmentByID(r.Context(), q); err == nil {
			http.Redirect(w, r, "/equipment/"+e.ID, http.StatusSeeOther)
			return
		}
	}
	if e, err := s.store.EquipmentByTag(r.Context(), q); err == nil {
		http.Redirect(w, r, "/equipment/"+e.ID, http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/equipment?q="+url.QueryEscape(q), http.StatusSeeOther)
}

// --- equipment list ---

type equipmentListData struct {
	Filter     store.EquipmentFilter
	Categories []store.Category
	Items      []store.Equipment
	Query      string
}

func equipmentFilter(q url.Values) store.EquipmentFilter {
	f := store.EquipmentFilter{Q: strings.TrimSpace(q.Get("q")), CategoryID: q.Get("category"),
		Availability: domain.Availability(q.Get("availability")), Condition: domain.Condition(q.Get("condition"))}
	if len(f.Q) > 200 {
		f.Q = f.Q[:200]
	}
	if !store.ValidID(f.CategoryID) {
		f.CategoryID = ""
	}
	valid := false
	for _, a := range domain.Availabilities {
		valid = valid || a == f.Availability
	}
	if !valid {
		f.Availability = ""
	}
	if !f.Condition.Valid() {
		f.Condition = ""
	}
	return f
}

func filterQuery(f store.EquipmentFilter) string {
	v := url.Values{}
	for k, val := range map[string]string{"q": f.Q, "category": f.CategoryID, "availability": string(f.Availability), "condition": string(f.Condition)} {
		if val != "" {
			v.Set(k, val)
		}
	}
	return v.Encode()
}

func (s *Server) equipmentList(w http.ResponseWriter, r *http.Request, req *request) {
	f := equipmentFilter(r.URL.Query())
	items, err := s.store.ListEquipment(r.Context(), f)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	cats, err := s.store.Categories(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "equipment", s.page(r, req, "equipment", req.l.T("nav.equipment"),
		equipmentListData{Filter: f, Categories: cats, Items: items, Query: filterQuery(f)}))
}

// --- one item ---

type checkoutForm struct {
	BorrowerID string
	DueDate    string
	Note       string
	Errors     map[string]string
}

type equipmentShowData struct {
	Item      store.Equipment
	Loans     []store.Loan
	Borrowers []store.Borrower
	Checkout  checkoutForm
	Return    returnForm
	LoanDays  int
	Audit     []store.AuditEvent
}

func (s *Server) loadEquipment(w http.ResponseWriter, r *http.Request, req *request) (store.Equipment, bool) {
	id := r.PathValue("id")
	if !store.ValidID(id) {
		s.notFound(w, r, req)
		return store.Equipment{}, false
	}
	e, err := s.store.EquipmentByID(r.Context(), id)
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

func (s *Server) equipmentData(r *http.Request, req *request, e store.Equipment) (equipmentShowData, error) {
	ctx := r.Context()
	d := equipmentShowData{Item: e, LoanDays: s.store.Lending(ctx).LoanDaysFor(e), Return: returnForm{Condition: string(e.Condition)}}
	d.Checkout = checkoutForm{DueDate: domain.DueDate(s.today(), d.LoanDays).String()}
	var err error
	if d.Loans, err = s.store.ListLoans(ctx, store.LoanFilter{EquipmentID: e.ID, Today: s.today(), MaxRows: 200}); err != nil {
		return d, err
	}
	if e.Loan == nil && domain.CanLend(e.Status) {
		if d.Borrowers, err = s.store.ListBorrowers(ctx, store.BorrowerFilter{}); err != nil {
			return d, err
		}
	}
	if auth.CanManageUsers(req.user) {
		if d.Audit, err = s.store.AuditEvents(ctx, store.AuditFilter{Entity: "equipment", EntityID: e.ID, Limit: 20}); err != nil {
			return d, err
		}
	}
	return d, nil
}

func (s *Server) equipmentShow(w http.ResponseWriter, r *http.Request, req *request) {
	e, ok := s.loadEquipment(w, r, req)
	if !ok {
		return
	}
	d, err := s.equipmentData(r, req, e)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if b := r.URL.Query().Get("borrower"); store.ValidID(b) {
		d.Checkout.BorrowerID = b // just added on the borrower form
	}
	s.render(w, r, http.StatusOK, "equipment_show", s.page(r, req, "equipment", e.AssetTag+" "+e.Name, d))
}

// equipmentCheckout lends the item. The store refuses a second checkout of an item that is out, also when two
// people press the button at the same moment.
func (s *Server) equipmentCheckout(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanLend(req.user) {
		s.forbidden(w, r, req)
		return
	}
	e, ok := s.loadEquipment(w, r, req)
	if !ok {
		return
	}
	f := checkoutForm{BorrowerID: r.PostFormValue("borrower_id"), DueDate: strings.TrimSpace(r.PostFormValue("due_date")),
		Note: strings.TrimSpace(r.PostFormValue("note")), Errors: map[string]string{}}
	today := s.today()
	due, err := domain.ParseDate(f.DueDate)
	switch {
	case err != nil:
		f.Errors["due_date"] = "error.date"
	case domain.CheckDueDate(due, today) != nil:
		f.Errors["due_date"] = "error.due_date"
	}
	if !store.ValidID(f.BorrowerID) {
		f.Errors["borrower_id"] = "error.required"
	}
	if tooLong(f.Note, domain.MaxShort) || hasControl(f.Note, false) {
		f.Errors["note"] = "error.too_long"
	}
	status := http.StatusUnprocessableEntity
	if len(f.Errors) == 0 {
		l, err := s.store.Checkout(r.Context(), store.CheckoutInput{EquipmentID: e.ID, BorrowerID: f.BorrowerID, DueDate: due, Note: f.Note}, req.actor())
		switch {
		case err == nil:
			s.publishLoan(r, webhooks.LoanCheckedOut, l)
			redirect(w, r, "/equipment/"+e.ID+"?notice=checked_out")
			return
		case errors.Is(err, store.ErrNotAvailable):
			f.Errors["form"], status = "error.not_available", http.StatusConflict
		case errors.Is(err, store.ErrNotLendable):
			f.Errors["form"], status = "error.not_lendable", http.StatusConflict
		case errors.Is(err, store.ErrBorrowerInactive), errors.Is(err, store.ErrNotFound):
			f.Errors["borrower_id"] = "error.invalid"
		default:
			s.serverError(w, r, err)
			return
		}
	}
	// Show the item as it is now: someone else may have just checked it out.
	if e, err = s.store.EquipmentByID(r.Context(), e.ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	d, err := s.equipmentData(r, req, e)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d.Checkout = f
	p := s.page(r, req, "equipment", e.AssetTag+" "+e.Name, d)
	p.Error = req.l.T("error.form")
	if k := f.Errors["form"]; k != "" {
		p.Error = req.l.T(k)
	}
	s.render(w, r, status, "equipment_show", p)
}

// --- equipment form ---

type equipmentForm struct {
	ID           string
	Version      int
	AssetTag     string
	Name         string
	CategoryID   string
	Description  string
	SerialNumber string
	Location     string
	Condition    string
	Status       string
	Notes        string
	ExternalRef  string
	Categories   []store.Category
	Errors       map[string]string
}

func readEquipmentForm(r *http.Request) equipmentForm {
	v := func(k string) string { return strings.TrimSpace(r.PostFormValue(k)) }
	version, _ := strconv.Atoi(r.PostFormValue("version"))
	return equipmentForm{AssetTag: v("asset_tag"), Name: v("name"), CategoryID: v("category_id"), Description: v("description"),
		SerialNumber: v("serial_number"), Location: v("location"), Condition: v("condition"), Status: v("status"), Notes: v("notes"),
		ExternalRef: v("external_ref"), Version: version}
}

// validateEquipment checks an item as the form, the import and the API enter it, and returns the errors by field
// (message keys).
func validateEquipment(in store.EquipmentInput, categories map[string]bool) map[string]string {
	errs := map[string]string{}
	switch {
	case in.AssetTag == "":
		errs["asset_tag"] = "error.required"
	case !domain.ValidAssetTag(in.AssetTag):
		errs["asset_tag"] = "error.asset_tag"
	}
	switch {
	case in.Name == "":
		errs["name"] = "error.required"
	case tooLong(in.Name, domain.MaxName) || hasControl(in.Name, false):
		errs["name"] = "error.too_long"
	}
	if in.CategoryID != "" && !categories[in.CategoryID] {
		errs["category_id"] = "error.invalid"
	}
	for field, v := range map[string]string{"serial_number": in.SerialNumber, "location": in.Location, "external_ref": in.ExternalRef} {
		if tooLong(v, domain.MaxShort) || hasControl(v, false) {
			errs[field] = "error.too_long"
		}
	}
	for field, v := range map[string]string{"description": in.Description, "notes": in.Notes} {
		if tooLong(v, domain.MaxNotes) || hasControl(v, true) {
			errs[field] = "error.too_long"
		}
	}
	if in.Condition != "" && !in.Condition.Valid() {
		errs["condition"] = "error.invalid"
	}
	if in.Status != "" && !in.Status.Valid() {
		errs["status"] = "error.invalid"
	}
	return errs
}

func (s *Server) categorySet(r *http.Request) (map[string]bool, []store.Category, error) {
	cats, err := s.store.Categories(r.Context())
	set := map[string]bool{}
	for _, c := range cats {
		set[c.ID] = true
	}
	return set, cats, err
}

func (s *Server) equipmentNew(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanManageEquipment(req.user) {
		s.forbidden(w, r, req)
		return
	}
	_, cats, err := s.categorySet(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	f := equipmentForm{Condition: string(domain.ConditionGood), Status: string(domain.StatusActive), Categories: cats,
		CategoryID: r.URL.Query().Get("category")}
	s.render(w, r, http.StatusOK, "equipment_form", s.page(r, req, "equipment", req.l.T("equipment.new"), f))
}

func (s *Server) equipmentEdit(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanManageEquipment(req.user) {
		s.forbidden(w, r, req)
		return
	}
	e, ok := s.loadEquipment(w, r, req)
	if !ok {
		return
	}
	_, cats, err := s.categorySet(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	f := equipmentForm{ID: e.ID, Version: e.Version, AssetTag: e.AssetTag, Name: e.Name, CategoryID: e.CategoryID, Description: e.Description,
		SerialNumber: e.SerialNumber, Location: e.Location, Condition: string(e.Condition), Status: string(e.Status), Notes: e.Notes,
		ExternalRef: e.ExternalRef, Categories: cats}
	s.render(w, r, http.StatusOK, "equipment_form", s.page(r, req, "equipment", req.l.T("equipment.edit"), f))
}

func (s *Server) equipmentCreate(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanManageEquipment(req.user) {
		s.forbidden(w, r, req)
		return
	}
	s.saveEquipment(w, r, req, readEquipmentForm(r), req.l.T("equipment.new"))
}

func (s *Server) equipmentUpdate(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanManageEquipment(req.user) {
		s.forbidden(w, r, req)
		return
	}
	e, ok := s.loadEquipment(w, r, req)
	if !ok {
		return
	}
	f := readEquipmentForm(r)
	f.ID = e.ID
	s.saveEquipment(w, r, req, f, req.l.T("equipment.edit"))
}

func (s *Server) saveEquipment(w http.ResponseWriter, r *http.Request, req *request, f equipmentForm, title string) {
	set, cats, err := s.categorySet(r)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	f.Categories = cats
	in := store.EquipmentInput{AssetTag: f.AssetTag, Name: f.Name, CategoryID: f.CategoryID, Description: f.Description,
		SerialNumber: f.SerialNumber, Location: f.Location, Condition: domain.Condition(f.Condition), Status: domain.Status(f.Status),
		Notes: f.Notes, ExternalRef: f.ExternalRef}
	f.Errors = validateEquipment(in, set)
	status := http.StatusUnprocessableEntity
	if len(f.Errors) == 0 {
		var e store.Equipment
		typ := webhooks.EquipmentCreated
		if f.ID == "" {
			e, err = s.store.CreateEquipment(r.Context(), in, req.actor())
		} else {
			typ = webhooks.EquipmentUpdated
			e, err = s.store.UpdateEquipment(r.Context(), f.ID, f.Version, in, req.actor())
		}
		switch {
		case err == nil:
			s.publishEquipment(r, typ, e)
			notice := "saved"
			if f.ID == "" {
				notice = "created"
			}
			redirect(w, r, "/equipment/"+e.ID+"?notice="+notice)
			return
		case errors.Is(err, store.ErrAssetTagTaken):
			f.Errors["asset_tag"] = "error.asset_tag_taken"
		case errors.Is(err, store.ErrConflict):
			f.Errors["form"], status = "error.conflict", http.StatusConflict
		case errors.Is(err, store.ErrNotFound):
			s.notFound(w, r, req)
			return
		default:
			s.serverError(w, r, err)
			return
		}
	}
	p := s.page(r, req, "equipment", title, f)
	p.Error = req.l.T("error.form")
	if k := f.Errors["form"]; k != "" {
		p.Error = req.l.T(k)
	}
	s.render(w, r, status, "equipment_form", p)
}

func (s *Server) equipmentDelete(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanManageEquipment(req.user) {
		s.forbidden(w, r, req)
		return
	}
	e, ok := s.loadEquipment(w, r, req)
	if !ok {
		return
	}
	err := s.store.DeleteEquipment(r.Context(), e.ID, req.actor())
	switch {
	case errors.Is(err, store.ErrHasLoans):
		redirect(w, r, "/equipment/"+e.ID+"?notice=has_loans")
	case err != nil:
		s.serverError(w, r, err)
	default:
		if !e.Demo {
			s.publish(r, webhooks.EquipmentDeleted, e.ID, map[string]any{"id": e.ID, "assetTag": e.AssetTag})
		}
		redirect(w, r, "/equipment?notice=deleted")
	}
}
