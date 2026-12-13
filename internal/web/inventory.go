package web

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/store"
	"github.com/JSP-IT/equipment-checkout/internal/webhooks"
)

// Inventory counts. Stock Counter (or another client of /api/v1) reads the items to count with their codes,
// counts them offline by scanning the QR labels, and sends the result back as an inventory count:
//
//   - GET /api/v1/inventory/items lists the items that are not retired, with the codes that identify them (the
//     address in the QR label and the asset tag), their location and whether they are on loan or marked missing.
//   - POST /api/v1/inventory/counts records a count: the items found, missing and on loan, and the scanned codes
//     that matched no item. The missing items are marked missing; the items found are no longer missing.
//   - GET /api/v1/inventory/counts/{id} returns a count.
//
// The counts are listed on the register's own pages (/inventory). An item stays marked missing until it is found
// in a count, returned or checked out, or an administrator resolves the missing report.

// maxCountBody is the body limit of POST /api/v1/inventory/counts: room for MaxCountItems IDs.
const maxCountBody = 4 << 20

// inventoryItem is an item to count.
type inventoryItem struct {
	ID           string                `json:"id"`
	AssetTag     string                `json:"assetTag"`
	Name         string                `json:"name"`
	Category     *webhooks.CategoryRef `json:"category"`
	Location     string                `json:"location"`
	Status       string                `json:"status"`
	Availability string                `json:"availability"`
	OnLoan       bool                  `json:"onLoan"`
	DueDate      *string               `json:"dueDate"`
	Missing      bool                  `json:"missing"`
	// Codes identify the item when scanned: the address in its QR label and its asset tag.
	Codes []string `json:"codes"`
}

func (s *Server) apiInventoryItems(r *http.Request, _ principal) (int, any) {
	limit, after, prob := paging(r)
	if prob != nil {
		return prob.Status, prob
	}
	loc := strings.TrimSpace(r.URL.Query().Get("location"))
	if tooLong(loc, domain.MaxShort) || hasControl(loc, false) {
		return http.StatusBadRequest, apiProblem(http.StatusBadRequest, "invalid_parameter", "location: at most 200 characters")
	}
	items, err := s.store.ListEquipment(r.Context(), store.EquipmentFilter{Location: loc, After: after, Limit: limit + 1})
	if err != nil {
		return internalError(s, err)
	}
	out := make([]inventoryItem, len(items))
	for i, e := range items {
		it := inventoryItem{ID: e.ID, AssetTag: e.AssetTag, Name: e.Name, Location: e.Location, Status: string(e.Status),
			Availability: string(e.Availability()), OnLoan: e.Loan != nil, Missing: e.Missing, Codes: []string{s.itemURL(r, e.ID), e.AssetTag}}
		if e.CategoryID != "" {
			it.Category = &webhooks.CategoryRef{ID: e.CategoryID, Name: e.CategoryName}
		}
		if e.Loan != nil {
			due := e.Loan.DueDate.String()
			it.DueDate = &due
		}
		out[i] = it
	}
	return http.StatusOK, pageOf(out, limit, func(it inventoryItem) string { return it.ID })
}

// countBody is the body of POST /api/v1/inventory/counts.
type countBody struct {
	CountedAt string   `json:"countedAt"`
	Counter   string   `json:"counter"`
	Location  string   `json:"location"`
	Note      string   `json:"note"`
	App       string   `json:"app"`
	Found     []string `json:"found"`
	Missing   []string `json:"missing"`
	OnLoan    []string `json:"onLoan"`
	Unknown   []string `json:"unknown"`
}

// input checks a count and returns it as the store takes it, with the errors by field (message keys).
func (b countBody) input(now time.Time, p principal) (store.InventoryInput, map[string]string) {
	errs := map[string]string{}
	in := store.InventoryInput{CountedAt: now, Counter: strings.TrimSpace(b.Counter), Location: strings.TrimSpace(b.Location),
		Note: strings.TrimSpace(b.Note), SourceApp: strings.TrimSpace(b.App)}
	if v := strings.TrimSpace(b.CountedAt); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		switch {
		case err != nil:
			errs["countedAt"] = "error.invalid"
		case t.After(now.Add(time.Hour)): // an hour for clocks that run fast
			errs["countedAt"] = "error.count_time"
		default:
			in.CountedAt = t
		}
	}
	if in.Counter == "" {
		in.Counter = p.actor.Name
	}
	if tooLong(in.Counter, domain.MaxName) || hasControl(in.Counter, false) {
		errs["counter"] = "error.too_long"
	}
	if tooLong(in.Location, domain.MaxShort) || hasControl(in.Location, false) {
		errs["location"] = "error.too_long"
	}
	if tooLong(in.Note, domain.MaxProblemNote) || hasControl(in.Note, true) {
		errs["note"] = "error.too_long"
	}
	if in.SourceApp != "" && !sourceAppPattern.MatchString(in.SourceApp) {
		errs["app"] = "error.invalid"
	}
	seen := map[string]bool{}
	for _, list := range []struct {
		field string
		ids   []string
		dst   *[]string
	}{{"found", b.Found, &in.Found}, {"missing", b.Missing, &in.Missing}, {"onLoan", b.OnLoan, &in.OnLoan}} {
		for _, id := range list.ids {
			switch {
			case !store.ValidID(id):
				errs[list.field] = "error.invalid"
			case seen[id]:
				errs[list.field] = "error.count_twice"
			}
			seen[id] = true
			*list.dst = append(*list.dst, id)
		}
	}
	if len(seen) > store.MaxCountItems {
		errs["found"] = "error.count_too_many"
	}
	if len(b.Unknown) > store.MaxUnknownCodes {
		errs["unknown"] = "error.count_too_many"
	}
	for _, code := range b.Unknown {
		code = strings.TrimSpace(code)
		if code == "" || tooLong(code, store.MaxUnknownCode) || hasControl(code, false) {
			errs["unknown"] = "error.too_long"
			continue
		}
		in.Unknown = append(in.Unknown, code)
	}
	if len(seen) == 0 && len(b.Unknown) == 0 {
		errs["found"] = "error.count_empty"
	}
	return in, errs
}

// apiCount is an inventory count as the API shows it.
type apiCount struct {
	ID        string `json:"id"`
	CountedAt string `json:"countedAt"`
	Counter   string `json:"counter"`
	Location  string `json:"location"`
	Note      string `json:"note"`
	App       string `json:"app"`
	// RecordedBy is who sent the count: the person, or the API token as "API: <name>".
	RecordedBy string      `json:"recordedBy"`
	CreatedAt  string      `json:"createdAt"`
	URL        string      `json:"url"`
	Totals     countTotals `json:"totals"`
	Items      []countLine `json:"items"`
	Unknown    []string    `json:"unknown"`
}

type countTotals struct {
	Found         int `json:"found"`
	Missing       int `json:"missing"`
	OnLoan        int `json:"onLoan"`
	Unknown       int `json:"unknown"`
	MarkedMissing int `json:"markedMissing"`
}

type countLine struct {
	ID       string `json:"id"`
	AssetTag string `json:"assetTag"`
	Name     string `json:"name"`
	Result   string `json:"result"`
	// MarkedMissing tells that this count marked the item missing; an item marked missing already is not marked
	// again.
	MarkedMissing bool `json:"markedMissing"`
}

func (s *Server) countOf(r *http.Request, c store.InventoryCount) apiCount {
	out := apiCount{ID: c.ID, CountedAt: c.CountedAt.UTC().Format(time.RFC3339), Counter: c.Counter, Location: c.Location, Note: c.Note,
		App: c.SourceApp, RecordedBy: c.CreatedActor, CreatedAt: c.CreatedAt.UTC().Format(time.RFC3339), URL: s.absURL(r, "/inventory/"+c.ID),
		Totals: countTotals{Found: c.Found, Missing: c.Missing, OnLoan: c.OnLoan, Unknown: len(c.UnknownCodes), MarkedMissing: c.Marked},
		Items:  make([]countLine, len(c.Lines)), Unknown: c.UnknownCodes}
	for i, l := range c.Lines {
		out.Items[i] = countLine{ID: l.EquipmentID, AssetTag: l.AssetTag, Name: l.Name, Result: string(l.Result), MarkedMissing: l.Marked}
	}
	return out
}

// apiRecordCount records an inventory count. With an Idempotency-Key the count is recorded once, also when the
// same count is sent again after the idempotent answer has expired.
func (s *Server) apiRecordCount(r *http.Request, p principal) (int, any) {
	var b countBody
	if prob := decode(r, &b); prob != nil {
		return prob.Status, prob
	}
	in, errs := b.input(s.Now(), p)
	if len(errs) > 0 {
		return http.StatusUnprocessableEntity, validationProblem(errs)
	}
	in.CallerKey, in.IdempotencyKey = p.key, r.Header.Get("Idempotency-Key")
	c, _, err := s.store.RecordInventory(r.Context(), in, p.actor)
	if err != nil {
		return internalError(s, err)
	}
	return http.StatusCreated, s.countOf(r, c)
}

func (s *Server) apiGetCount(r *http.Request, _ principal) (int, any) {
	id := r.PathValue("id")
	if !store.ValidID(id) {
		return http.StatusNotFound, apiProblem(http.StatusNotFound, "not_found", "no such inventory count")
	}
	c, err := s.store.InventoryCountByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		return http.StatusNotFound, apiProblem(http.StatusNotFound, "not_found", "no such inventory count")
	}
	if err != nil {
		return internalError(s, err)
	}
	return http.StatusOK, s.countOf(r, c)
}

// --- pages ---

func (s *Server) inventoryList(w http.ResponseWriter, r *http.Request, req *request) {
	counts, err := s.store.InventoryCounts(r.Context(), 200)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "inventory", s.page(r, req, "equipment", req.l.T("nav.inventory"), counts))
}

// countPage is the page of one count: its lines by result.
type countPage struct {
	Count   store.InventoryCount
	Missing []store.InventoryLine
	OnLoan  []store.InventoryLine
	Found   []store.InventoryLine
}

func (s *Server) inventoryShow(w http.ResponseWriter, r *http.Request, req *request) {
	id := r.PathValue("id")
	if !store.ValidID(id) {
		s.notFound(w, r, req)
		return
	}
	c, err := s.store.InventoryCountByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r, req)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d := countPage{Count: c}
	for _, l := range c.Lines {
		switch l.Result {
		case store.InventoryMissing:
			d.Missing = append(d.Missing, l)
		case store.InventoryOnLoan:
			d.OnLoan = append(d.OnLoan, l)
		default:
			d.Found = append(d.Found, l)
		}
	}
	title := req.l.T("inventory.count_of", req.l.DateTime(c.CountedAt, s.cfg.Location))
	s.render(w, r, http.StatusOK, "inventory_count", s.page(r, req, "equipment", title, d))
}
