package web

import (
	"bytes"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/auth"
	"github.com/JSP-IT/equipment-checkout/internal/csvio"
	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/i18n"
	"github.com/JSP-IT/equipment-checkout/internal/store"
	"github.com/JSP-IT/equipment-checkout/internal/webhooks"
)

// CSV export and import. The exported files open right in Excel with Finnish and English settings and can be
// imported again: the importer recognises the column names of both languages and the values of conditions and
// statuses in both languages. An import is checked as a whole first and shown as a preview; nothing is stored
// until the preview is accepted, and then everything is stored in one transaction or nothing is.

// Columns of the files.
var (
	equipmentColumns = []string{"id", "asset_tag", "name", "category", "serial_number", "location", "condition", "status",
		"availability", "due_date", "description", "notes", "external_ref", "updated_at"}
	borrowerColumns = []string{"id", "name", "reference", "group", "email", "active", "open_loans", "notes"}
	loanColumns     = []string{"id", "asset_tag", "equipment", "borrower", "reference", "checked_out_at", "due_date", "returned_at",
		"state", "days_overdue", "return_condition", "checked_out_by", "returned_by", "checkout_note", "return_note", "external_ref"}
)

// csvHeader returns the localized column names.
func csvHeader(l i18n.Localizer, cols []string) []string {
	out := make([]string, len(cols))
	for i, c := range cols {
		out[i] = l.T("col." + c)
	}
	return out
}

func (s *Server) writeCSV(w http.ResponseWriter, r *http.Request, req *request, name string, cols []string, rows [][]string) {
	var buf bytes.Buffer
	cw, err := csvio.NewWriter(&buf, req.l.Lang)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	cw.Write(csvHeader(req.l, cols))
	for _, row := range rows {
		for i := range row {
			row[i] = csvio.SafeCell(row[i])
		}
		cw.Write(row)
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		s.serverError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+"-"+s.today().String()+`.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Write(buf.Bytes())
}

func (s *Server) exportEquipment(w http.ResponseWriter, r *http.Request, req *request) {
	f := equipmentFilter(r.URL.Query())
	f.IncludeRetired = true
	items, err := s.store.ListEquipment(r.Context(), f)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	l := req.l
	rows := make([][]string, 0, len(items))
	for _, e := range items {
		due := ""
		if e.Loan != nil {
			due = e.Loan.DueDate.String()
		}
		rows = append(rows, []string{e.ID, e.AssetTag, e.Name, e.CategoryName, e.SerialNumber, e.Location, l.Condition(e.Condition),
			l.ItemStatus(e.Status), l.Availability(e.Availability()), due, e.Description, e.Notes, e.ExternalRef,
			e.UpdatedAt.In(s.cfg.Location).Format("2006-01-02 15:04")})
	}
	s.writeCSV(w, r, req, l.T("file.equipment"), equipmentColumns, rows)
}

func (s *Server) exportBorrowers(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanExportPersonalData(req.user) {
		s.forbidden(w, r, req)
		return
	}
	list, err := s.store.ListBorrowers(r.Context(), store.BorrowerFilter{IncludeInactive: true})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	l := req.l
	rows := make([][]string, 0, len(list))
	for _, b := range list {
		if b.Anonymized {
			continue
		}
		rows = append(rows, []string{b.ID, b.Name, b.Reference, b.Group, b.Email, yesNo(l, b.Active), strconv.Itoa(b.OpenLoans), b.Notes})
	}
	s.writeCSV(w, r, req, l.T("file.borrowers"), borrowerColumns, rows)
}

func (s *Server) exportLoans(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanExportPersonalData(req.user) {
		s.forbidden(w, r, req)
		return
	}
	today := s.today()
	loans, err := s.store.ListLoans(r.Context(), loanFilter(r.URL.Query(), today))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	l := req.l
	at := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.In(s.cfg.Location).Format("2006-01-02 15:04")
	}
	rows := make([][]string, 0, len(loans))
	for _, ln := range loans {
		cond := ""
		if ln.ReturnCondition != "" {
			cond = l.Condition(ln.ReturnCondition)
		}
		rows = append(rows, []string{ln.ID, ln.AssetTag, ln.EquipmentName, ln.BorrowerName, ln.BorrowerReference, at(ln.CheckedOutAt),
			ln.DueDate.String(), at(ln.ReturnedAt), l.State(ln.State(today)), strconv.Itoa(ln.DaysOverdue(today)), cond, ln.CheckedOutBy,
			ln.ReturnedBy, ln.CheckoutNote, ln.ReturnNote, ln.ExternalRef})
	}
	s.writeCSV(w, r, req, l.T("file.loans"), loanColumns, rows)
}

func yesNo(l i18n.Localizer, b bool) string {
	if b {
		return l.T("common.yes")
	}
	return l.T("common.no")
}

// --- import ---

// importKinds are the files that can be imported.
var importKinds = []string{"equipment", "borrowers"}

// importColumns are the columns an import reads; the others (such as availability) are ignored.
var importColumns = map[string][]string{
	"equipment": {"id", "asset_tag", "name", "category", "serial_number", "location", "condition", "status", "description", "notes", "external_ref"},
	"borrowers": {"id", "name", "reference", "group", "email", "active", "notes"},
}

// headerNames maps the accepted column names (keys and the names in both languages, in lower case) to keys.
func headerNames(kind string) map[string]string {
	names := map[string]string{}
	all := equipmentColumns
	if kind == "borrowers" {
		all = borrowerColumns
	}
	for _, c := range all {
		names[c] = c
		for _, lang := range i18n.Languages {
			names[strings.ToLower(i18n.For(lang).T("col."+c))] = c
		}
	}
	return names
}

// valueOf recognises a localized value: the key itself or its name in either language.
func valueOf(v, prefix string, keys []string) (string, bool) {
	v = strings.ToLower(strings.TrimSpace(v))
	for _, k := range keys {
		if v == k {
			return k, true
		}
		for _, lang := range i18n.Languages {
			if v == strings.ToLower(i18n.For(lang).T(prefix+k)) {
				return k, true
			}
		}
	}
	return "", false
}

func parseBool(v string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "kyllä", "x", "active", "aktiivinen":
		return true, true
	case "0", "false", "no", "ei", "inactive", "ei aktiivinen", "passiivinen":
		return false, true
	}
	return false, false
}

type importRow struct {
	Line   int
	Action string // "create", "update" or "error"
	Label  string
	Errors []string
}

type importData struct {
	Kind       string
	Kinds      []string
	CSV        string // the file, carried from the preview to the apply step
	Rows       []importRow
	Creates    int
	Updates    int
	Invalid    int
	Categories []string // categories the import will create
	Unknown    []string // columns that are ignored
	Done       *store.ImportResult
	FileError  string
}

func (s *Server) importPage(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanImport(req.user) {
		s.forbidden(w, r, req)
		return
	}
	kind := r.URL.Query().Get("kind")
	if kind != "borrowers" {
		kind = "equipment"
	}
	s.render(w, r, http.StatusOK, "import", s.page(r, req, "import", req.l.T("import.title"), importData{Kind: kind, Kinds: importKinds}))
}

// importPost previews an uploaded file (step "preview") or stores a previewed one (step "apply").
func (s *Server) importPost(w http.ResponseWriter, r *http.Request, req *request) {
	if !auth.CanImport(req.user) {
		s.forbidden(w, r, req)
		return
	}
	d := importData{Kind: r.PostFormValue("kind"), Kinds: importKinds}
	if d.Kind != "borrowers" {
		d.Kind = "equipment"
	}
	if r.PostFormValue("step") == "apply" {
		d.CSV = r.PostFormValue("csv")
	} else if f, _, err := r.FormFile("file"); err == nil {
		var buf bytes.Buffer
		_, err := buf.ReadFrom(f)
		f.Close()
		if err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				d.FileError = req.l.T("import.too_large")
			} else {
				s.serverError(w, r, err)
				return
			}
		}
		d.CSV = buf.String()
	}
	status := http.StatusOK
	if d.FileError == "" && strings.TrimSpace(d.CSV) == "" {
		d.FileError = req.l.T("import.no_file")
	}
	var plan importPlan
	if d.FileError == "" {
		var err error
		plan, err = s.planImport(r, req.l, &d)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	if d.FileError != "" || d.Invalid > 0 {
		status = http.StatusUnprocessableEntity
		d.CSV = "" // nothing to apply
	} else if r.PostFormValue("step") == "apply" {
		var res store.ImportResult
		var err error
		if d.Kind == "borrowers" {
			res, err = s.store.ImportBorrowers(r.Context(), plan.borrowers, req.actor())
		} else {
			res, err = s.store.ImportEquipment(r.Context(), plan.equipment, req.actor())
		}
		var rowErr *store.RowError
		switch {
		case errors.As(err, &rowErr):
			// Someone changed the register between the preview and now.
			d.Rows = []importRow{{Line: plan.lines[rowErr.Row], Action: "error", Errors: []string{req.l.T(storeErrorKey(rowErr.Err))}}}
			d.Invalid, d.CSV, status = 1, "", http.StatusConflict
		case err != nil:
			s.serverError(w, r, err)
			return
		default:
			d.Done = &res
			d.CSV, d.Rows = "", nil
			if d.Kind == "equipment" {
				s.publishImported(r, res)
			}
		}
	}
	p := s.page(r, req, "import", req.l.T("import.title"), d)
	if status != http.StatusOK {
		p.Error = req.l.T("import.failed")
	}
	s.render(w, r, status, "import", p)
}

// publishImported records the events of the items an import created or changed.
func (s *Server) publishImported(r *http.Request, res store.ImportResult) {
	for _, list := range []struct {
		typ string
		ids []string
	}{{webhooks.EquipmentCreated, res.CreatedIDs}, {webhooks.EquipmentUpdated, res.UpdatedIDs}} {
		for _, id := range list.ids {
			e, err := s.store.EquipmentByID(r.Context(), id)
			if err != nil {
				s.log.Error("reading an imported item failed", "error", err)
				continue
			}
			s.publishEquipment(r, list.typ, e)
		}
	}
}

func storeErrorKey(err error) string {
	switch {
	case errors.Is(err, store.ErrAssetTagTaken):
		return "error.asset_tag_taken"
	case errors.Is(err, store.ErrReferenceTaken):
		return "error.reference_taken"
	case errors.Is(err, store.ErrNotFound):
		return "import.not_found"
	}
	return "error.invalid"
}

type importPlan struct {
	equipment []store.ImportEquipmentRow
	borrowers []store.ImportBorrowerRow
	lines     []int // file line of each planned row
}

// planImport reads and checks the file in d.CSV and fills in the preview. Rows of the file that match a record
// by ID (or by asset tag or borrower reference) update it; the others are new. Columns missing from the file
// keep their stored values.
func (s *Server) planImport(r *http.Request, l i18n.Localizer, d *importData) (importPlan, error) {
	var plan importPlan
	t, err := csvio.Read(strings.NewReader(d.CSV))
	if err != nil {
		d.FileError = l.T("import.bad_file", err.Error())
		return plan, nil
	}
	idx, unknown := t.Columns(headerNames(d.Kind))
	for _, h := range unknown {
		d.Unknown = append(d.Unknown, h)
	}
	known := map[string]bool{}
	for _, c := range importColumns[d.Kind] {
		known[c] = true
	}
	for k := range idx {
		if !known[k] {
			d.Unknown = append(d.Unknown, t.Header[idx[k]])
			delete(idx, k)
		}
	}
	required := []string{"asset_tag", "name"}
	if d.Kind == "borrowers" {
		required = []string{"name"}
	}
	for _, c := range required {
		if _, ok := idx[c]; !ok {
			d.FileError = l.T("import.missing_column", l.T("col."+c))
			return plan, nil
		}
	}
	if len(t.Rows) == 0 {
		d.FileError = l.T("import.no_rows")
		return plan, nil
	}
	if d.Kind == "borrowers" {
		return plan, s.planBorrowers(r, l, d, t, idx, &plan)
	}
	return plan, s.planEquipment(r, l, d, t, idx, &plan)
}

// fieldErrors turns validation errors by field into messages that name the column.
func fieldErrors(l i18n.Localizer, errs map[string]string) []string {
	out := make([]string, 0, len(errs))
	for field, key := range errs {
		out = append(out, l.T("col."+field)+": "+l.T(key))
	}
	slices.Sort(out)
	return out
}

func (s *Server) planEquipment(r *http.Request, l i18n.Localizer, d *importData, t csvio.Table, idx map[string]int, plan *importPlan) error {
	items, err := s.store.ListEquipment(r.Context(), store.EquipmentFilter{IncludeRetired: true})
	if err != nil {
		return err
	}
	byID, byTag := map[string]store.Equipment{}, map[string]store.Equipment{}
	for _, e := range items {
		byID[e.ID], byTag[asciiLower(e.AssetTag)] = e, e
	}
	cats, err := s.store.Categories(r.Context())
	if err != nil {
		return err
	}
	catNames := map[string]bool{}
	for _, c := range cats {
		catNames[asciiLower(c.Name)] = true
	}
	newCats := map[string]bool{}
	seenTag, seenID := map[string]int{}, map[string]int{}
	conditions := make([]string, len(domain.Conditions))
	for i, c := range domain.Conditions {
		conditions[i] = string(c)
	}
	statuses := make([]string, len(domain.Statuses))
	for i, st := range domain.Statuses {
		statuses[i] = string(st)
	}
	for n, rec := range t.Rows {
		line := n + 2
		get := func(k string) (string, bool) {
			i, ok := idx[k]
			if !ok {
				return "", false
			}
			return rec[i], true
		}
		row := importRow{Line: line, Action: "create"}
		var errs []string
		var existing store.Equipment
		found := false
		if id, ok := get("id"); ok && id != "" {
			existing, found = byID[strings.ToLower(id)]
			if !found {
				errs = append(errs, l.T("col.id")+": "+l.T("import.not_found"))
			}
		}
		tag, _ := get("asset_tag")
		if !found && tag != "" {
			existing, found = byTag[asciiLower(tag)]
		}
		in := store.EquipmentInput{Condition: domain.ConditionGood, Status: domain.StatusActive}
		category := ""
		if found {
			row.Action = "update"
			in = store.EquipmentInput{AssetTag: existing.AssetTag, Name: existing.Name, Description: existing.Description,
				SerialNumber: existing.SerialNumber, Location: existing.Location, Condition: existing.Condition, Status: existing.Status,
				Notes: existing.Notes, ExternalRef: existing.ExternalRef}
			category = existing.CategoryName
		}
		set := func(k string, dst *string) {
			if v, ok := get(k); ok {
				*dst = v
			}
		}
		set("asset_tag", &in.AssetTag)
		set("name", &in.Name)
		set("serial_number", &in.SerialNumber)
		set("location", &in.Location)
		set("description", &in.Description)
		set("notes", &in.Notes)
		set("external_ref", &in.ExternalRef)
		set("category", &category)
		if v, ok := get("condition"); ok && v != "" {
			if c, ok := valueOf(v, "condition.", conditions); ok {
				in.Condition = domain.Condition(c)
			} else {
				errs = append(errs, l.T("col.condition")+": "+l.T("error.invalid"))
			}
		}
		if v, ok := get("status"); ok && v != "" {
			if st, ok := valueOf(v, "itemstatus.", statuses); ok {
				in.Status = domain.Status(st)
			} else {
				errs = append(errs, l.T("col.status")+": "+l.T("error.invalid"))
			}
		}
		category = strings.TrimSpace(category)
		if tooLong(category, 100) || hasControl(category, false) {
			errs = append(errs, l.T("col.category")+": "+l.T("error.too_long"))
		} else if category != "" && !catNames[asciiLower(category)] && !newCats[asciiLower(category)] {
			newCats[asciiLower(category)] = true
			d.Categories = append(d.Categories, category)
		}
		v := validateEquipment(in, nil)
		delete(v, "category_id")
		errs = append(errs, fieldErrors(l, v)...)
		key := asciiLower(in.AssetTag)
		if prev, dup := seenTag[key]; dup && in.AssetTag != "" {
			errs = append(errs, l.T("col.asset_tag")+": "+l.T("import.duplicate", prev))
		}
		if other, ok := byTag[key]; ok && in.AssetTag != "" && (!found || other.ID != existing.ID) {
			errs = append(errs, l.T("col.asset_tag")+": "+l.T("error.asset_tag_taken"))
		}
		if found {
			if prev, dup := seenID[existing.ID]; dup {
				errs = append(errs, l.T("import.duplicate", prev))
			}
			seenID[existing.ID] = line
		}
		if in.AssetTag != "" {
			seenTag[key] = line
		}
		row.Label = in.AssetTag + " " + in.Name
		if len(errs) > 0 {
			row.Action, row.Errors = "error", errs
			d.Invalid++
		} else if found {
			d.Updates++
		} else {
			d.Creates++
		}
		d.Rows = append(d.Rows, row)
		id := ""
		if found {
			id = existing.ID
		}
		plan.equipment = append(plan.equipment, store.ImportEquipmentRow{ID: id, Input: in, Category: category})
		plan.lines = append(plan.lines, line)
	}
	return nil
}

func (s *Server) planBorrowers(r *http.Request, l i18n.Localizer, d *importData, t csvio.Table, idx map[string]int, plan *importPlan) error {
	list, err := s.store.ListBorrowers(r.Context(), store.BorrowerFilter{IncludeInactive: true})
	if err != nil {
		return err
	}
	byID, byRef := map[string]store.Borrower{}, map[string]store.Borrower{}
	for _, b := range list {
		byID[b.ID] = b
		if b.Reference != "" {
			byRef[asciiLower(b.Reference)] = b
		}
	}
	seenRef, seenID := map[string]int{}, map[string]int{}
	for n, rec := range t.Rows {
		line := n + 2
		get := func(k string) (string, bool) {
			i, ok := idx[k]
			if !ok {
				return "", false
			}
			return rec[i], true
		}
		row := importRow{Line: line, Action: "create"}
		var errs []string
		var existing store.Borrower
		found := false
		if id, ok := get("id"); ok && id != "" {
			existing, found = byID[strings.ToLower(id)]
			if !found {
				errs = append(errs, l.T("col.id")+": "+l.T("import.not_found"))
			}
		}
		ref, _ := get("reference")
		if !found && ref != "" {
			existing, found = byRef[asciiLower(ref)]
		}
		in := store.BorrowerInput{Active: true}
		if found {
			if existing.Anonymized {
				errs = append(errs, l.T("import.anonymized"))
			}
			row.Action = "update"
			in = store.BorrowerInput{Name: existing.Name, Reference: existing.Reference, Group: existing.Group, Email: existing.Email,
				Notes: existing.Notes, Active: existing.Active}
		}
		set := func(k string, dst *string) {
			if v, ok := get(k); ok {
				*dst = v
			}
		}
		set("name", &in.Name)
		set("reference", &in.Reference)
		set("group", &in.Group)
		set("email", &in.Email)
		set("notes", &in.Notes)
		if v, ok := get("active"); ok && v != "" {
			if b, ok := parseBool(v); ok {
				in.Active = b
			} else if b, ok := valueOf(v, "common.", []string{"yes", "no"}); ok {
				in.Active = b == "yes"
			} else {
				errs = append(errs, l.T("col.active")+": "+l.T("error.invalid"))
			}
		}
		errs = append(errs, fieldErrors(l, validateBorrower(in))...)
		key := asciiLower(in.Reference)
		if in.Reference != "" {
			if prev, dup := seenRef[key]; dup {
				errs = append(errs, l.T("col.reference")+": "+l.T("import.duplicate", prev))
			}
			if other, ok := byRef[key]; ok && (!found || other.ID != existing.ID) {
				errs = append(errs, l.T("col.reference")+": "+l.T("error.reference_taken"))
			}
			seenRef[key] = line
		}
		if found {
			if prev, dup := seenID[existing.ID]; dup {
				errs = append(errs, l.T("import.duplicate", prev))
			}
			seenID[existing.ID] = line
		}
		row.Label = in.Name
		if in.Reference != "" {
			row.Label += " (" + in.Reference + ")"
		}
		if len(errs) > 0 {
			row.Action, row.Errors = "error", errs
			d.Invalid++
		} else if found {
			d.Updates++
		} else {
			d.Creates++
		}
		d.Rows = append(d.Rows, row)
		id := ""
		if found {
			id = existing.ID
		}
		plan.borrowers = append(plan.borrowers, store.ImportBorrowerRow{ID: id, Input: in})
		plan.lines = append(plan.lines, line)
	}
	return nil
}
