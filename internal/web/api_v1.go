package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/JSP-IT/equipment-checkout/api"
	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/i18n"
	"github.com/JSP-IT/equipment-checkout/internal/sso"
	"github.com/JSP-IT/equipment-checkout/internal/store"
	"github.com/JSP-IT/equipment-checkout/internal/webhooks"
)

// The versioned API (/api/v1) for other systems, such as an inventory or a resource booking app. It is
// documented in api/openapi.json and docs/api.md. Callers authenticate with an API token made by an
// administrator (Authorization: Bearer eqc_...) or, with single sign-on on, with an access token of a person who
// has a role in the register. Records have stable UUIDs; lists are paged in ID order with limit and after.
// Writes accept an Idempotency-Key header: a retry with the same key gets the first answer again.

// access is what an API caller may do.
type access int

const (
	accessRead   access = iota // read equipment, categories, availability and loans
	accessLend                 // also check out, return and extend loans, and read and add borrowers
	accessManage               // also add, change and delete equipment
)

type principal struct {
	key    string // identifies the caller for idempotency keys: token:<id> or user:<id>
	access access
	actor  store.Actor
}

// problem is an RFC 9457 problem details answer.
type problem struct {
	Type   string            `json:"type"`
	Title  string            `json:"title"`
	Status int               `json:"status"`
	Detail string            `json:"detail,omitempty"`
	Code   string            `json:"code"`
	Errors map[string]string `json:"errors,omitempty"`
}

func apiProblem(status int, code, detail string) *problem {
	return &problem{Type: "about:blank", Title: http.StatusText(status), Status: status, Code: code, Detail: detail}
}

// apiHandler answers an API request with a status and a body to encode as JSON (a *problem for errors).
type apiHandler func(r *http.Request, p principal) (int, any)

func (s *Server) apiRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/openapi.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		w.Write(api.OpenAPI)
	})
	mux.Handle("GET /api/v1/equipment", s.api(accessRead, s.apiListEquipment))
	mux.Handle("POST /api/v1/equipment", s.api(accessManage, s.apiCreateEquipment))
	mux.Handle("GET /api/v1/equipment/{id}", s.api(accessRead, s.apiGetEquipment))
	mux.Handle("PATCH /api/v1/equipment/{id}", s.api(accessManage, s.apiUpdateEquipment))
	mux.Handle("DELETE /api/v1/equipment/{id}", s.api(accessManage, s.apiDeleteEquipment))
	mux.Handle("GET /api/v1/availability", s.api(accessRead, s.apiAvailability))
	mux.Handle("GET /api/v1/categories", s.api(accessRead, s.apiCategories))
	mux.Handle("GET /api/v1/borrowers", s.api(accessLend, s.apiListBorrowers))
	mux.Handle("POST /api/v1/borrowers", s.api(accessLend, s.apiCreateBorrower))
	mux.Handle("GET /api/v1/borrowers/{id}", s.api(accessLend, s.apiGetBorrower))
	mux.Handle("GET /api/v1/loans", s.api(accessRead, s.apiListLoans))
	mux.Handle("POST /api/v1/loans", s.api(accessLend, s.apiCheckout))
	mux.Handle("GET /api/v1/loans/{id}", s.api(accessRead, s.apiGetLoan))
	mux.Handle("POST /api/v1/loans/{id}/return", s.api(accessLend, s.apiReturn))
	mux.Handle("POST /api/v1/loans/{id}/extend", s.api(accessLend, s.apiExtend))
	mux.Handle("/api/v1/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeProblem(w, apiProblem(http.StatusNotFound, "not_found", "no such API endpoint"))
	}))
}

func writeProblem(w http.ResponseWriter, p *problem) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(p.Status)
	_ = json.NewEncoder(w).Encode(p)
}

// authenticate finds the caller of an API request.
func (s *Server) authenticate(r *http.Request) (principal, *problem) {
	raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	raw = strings.TrimSpace(raw)
	if !ok || raw == "" {
		return principal{}, apiProblem(http.StatusUnauthorized, "unauthorized", "send an API token: Authorization: Bearer <token>")
	}
	if strings.HasPrefix(raw, store.TokenPrefix) {
		if len(raw) > 200 {
			return principal{}, apiProblem(http.StatusUnauthorized, "unauthorized", "the token is not valid")
		}
		t, err := s.store.APITokenBySecret(r.Context(), raw)
		if errors.Is(err, store.ErrNotFound) {
			return principal{}, apiProblem(http.StatusUnauthorized, "unauthorized", "the token is not valid")
		}
		if err != nil {
			s.log.Error("API token lookup failed", "error", err)
			return principal{}, apiProblem(http.StatusInternalServerError, "internal", "")
		}
		p := principal{key: "token:" + t.ID, access: accessRead, actor: store.Actor{Name: "API: " + t.Name}}
		if t.Access == store.AccessWrite {
			p.access = accessManage
		}
		return p, nil
	}
	if s.cfg.SSO == nil {
		return principal{}, apiProblem(http.StatusUnauthorized, "unauthorized", "the token is not valid")
	}
	claims, err := s.cfg.SSO.VerifyAccessToken(r.Context(), raw)
	if err != nil {
		if errors.Is(err, sso.ErrUnavailable) {
			return principal{}, apiProblem(http.StatusServiceUnavailable, "sso_unavailable", "the single sign-on provider is not reachable")
		}
		return principal{}, apiProblem(http.StatusUnauthorized, "unauthorized", "the token is not valid")
	}
	user, status, key := s.linkIdentity(r, claims)
	if key != "" {
		if status == http.StatusInternalServerError {
			return principal{}, apiProblem(status, "internal", "")
		}
		return principal{}, apiProblem(http.StatusForbidden, "forbidden", "no access to the register")
	}
	p := principal{key: "user:" + strconv.FormatInt(user.ID, 10), access: accessLend, actor: store.Actor{UserID: user.ID, Name: user.Name}}
	if user.Role == store.RoleAdmin {
		p.access = accessManage
	}
	return p, nil
}

// keyLocks serializes requests with the same idempotency key, so that a retry sent while the first request is
// still running waits for its answer instead of doing the work twice.
type keyLocks struct {
	mu    sync.Mutex
	locks map[string]*keyLock
}

type keyLock struct {
	sync.Mutex
	users int
}

func (k *keyLocks) lock(key string) func() {
	k.mu.Lock()
	if k.locks == nil {
		k.locks = map[string]*keyLock{}
	}
	l := k.locks[key]
	if l == nil {
		l = &keyLock{}
		k.locks[key] = l
	}
	l.users++
	k.mu.Unlock()
	l.Lock()
	return func() {
		l.Unlock()
		k.mu.Lock()
		if l.users--; l.users == 0 {
			delete(k.locks, key)
		}
		k.mu.Unlock()
	}
}

var idempotency keyLocks

// api wraps an API handler: authentication, access, idempotency and JSON encoding.
func (s *Server) api(need access, h apiHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, prob := s.authenticate(r)
		if prob != nil {
			if prob.Status == http.StatusUnauthorized {
				w.Header().Set("WWW-Authenticate", `Bearer realm="equipment-checkout"`)
			}
			writeProblem(w, prob)
			return
		}
		if p.access < need {
			writeProblem(w, apiProblem(http.StatusForbidden, "forbidden", "the token does not allow this"))
			return
		}
		key := r.Header.Get("Idempotency-Key")
		if r.Method == http.MethodGet || key == "" {
			s.apiAnswer(w, r, h, p, "", "")
			return
		}
		if len(key) > 200 || hasControl(key, false) {
			writeProblem(w, apiProblem(http.StatusBadRequest, "invalid_idempotency_key", "Idempotency-Key: 1 to 200 characters"))
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			writeProblem(w, apiProblem(http.StatusRequestEntityTooLarge, "too_large", ""))
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		sum := sha256.Sum256([]byte(r.Method + " " + r.URL.Path + "\n" + string(body)))
		hash := hex.EncodeToString(sum[:])
		unlock := idempotency.lock(p.key + "\n" + key)
		defer unlock()
		prev, found, err := s.store.IdempotentResult(r.Context(), p.key, key)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		if found {
			if prev.RequestHash != hash {
				writeProblem(w, apiProblem(http.StatusUnprocessableEntity, "idempotency_key_reused",
					"the Idempotency-Key was used for a different request"))
				return
			}
			w.Header().Set("Idempotent-Replayed", "true")
			ct := "application/json"
			if prev.Status >= 400 {
				ct = "application/problem+json"
			}
			w.Header().Set("Content-Type", ct)
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(prev.Status)
			w.Write(prev.Body)
			return
		}
		s.apiAnswer(w, r, h, p, key, hash)
	})
}

// apiAnswer runs the handler and writes its answer; with an idempotency key, it also stores the answer unless it
// is a server error (which may be retried).
func (s *Server) apiAnswer(w http.ResponseWriter, r *http.Request, h apiHandler, p principal, key, hash string) {
	status, v := h(r, p)
	var body []byte
	ct := "application/json"
	if prob, ok := v.(*problem); ok {
		ct = "application/problem+json"
		if prob.Type == "" {
			prob.Type, prob.Title = "about:blank", http.StatusText(prob.Status)
		}
	}
	if status != http.StatusNoContent {
		var err error
		if body, err = json.Marshal(v); err != nil {
			s.serverError(w, r, err)
			return
		}
		body = append(body, '\n')
	}
	if key != "" && status < 500 {
		if err := s.store.SaveIdempotentResult(r.Context(), p.key, key, store.IdempotentResponse{RequestHash: hash, Status: status, Body: body}); err != nil {
			s.log.Error("storing an idempotent answer failed", "error", err)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	if status != http.StatusNoContent {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(status)
	w.Write(body)
}

func internalError(s *Server, err error) (int, any) {
	s.log.Error("API request failed", "error", err)
	return http.StatusInternalServerError, apiProblem(http.StatusInternalServerError, "internal", "")
}

// decode reads a JSON body strictly: unknown fields are an error.
func decode(r *http.Request, v any) *problem {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return apiProblem(http.StatusRequestEntityTooLarge, "too_large", "")
		}
		return apiProblem(http.StatusBadRequest, "invalid_json", err.Error())
	}
	if dec.More() {
		return apiProblem(http.StatusBadRequest, "invalid_json", "one JSON object expected")
	}
	return nil
}

// fieldNames maps the form field names of the validators to the API's JSON names.
var fieldNames = map[string]string{"asset_tag": "assetTag", "name": "name", "category_id": "categoryId", "description": "description",
	"serial_number": "serialNumber", "location": "location", "condition": "condition", "status": "status", "notes": "notes",
	"external_ref": "externalRef", "reference": "reference", "group": "group", "email": "email", "due_date": "dueDate"}

// validationProblem answers 422 with the errors by JSON field, in English.
func validationProblem(errs map[string]string) *problem {
	l := i18n.For("en")
	p := apiProblem(http.StatusUnprocessableEntity, "validation_failed", "some fields are not valid")
	p.Errors = map[string]string{}
	for field, key := range errs {
		name := field
		if n, ok := fieldNames[field]; ok {
			name = n
		}
		p.Errors[name] = l.T(key)
	}
	return p
}

type page[T any] struct {
	Items     []T     `json:"items"`
	NextAfter *string `json:"nextAfter"`
}

// paging reads limit (1 to 500, by default 100) and after (an ID).
func paging(r *http.Request) (int, string, *problem) {
	q := r.URL.Query()
	limit := 100
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 500 {
			return 0, "", apiProblem(http.StatusBadRequest, "invalid_parameter", "limit: 1 to 500")
		}
		limit = n
	}
	after := q.Get("after")
	if after != "" && !store.ValidID(after) {
		return 0, "", apiProblem(http.StatusBadRequest, "invalid_parameter", "after: an ID from nextAfter")
	}
	return limit, after, nil
}

// pageOf cuts a list read with limit+1 rows to limit and gives the next page's start.
func pageOf[T any](items []T, limit int, id func(T) string) page[T] {
	p := page[T]{Items: items}
	if p.Items == nil {
		p.Items = []T{}
	}
	if len(items) > limit {
		p.Items = items[:limit]
		next := id(items[limit-1])
		p.NextAfter = &next
	}
	return p
}

// --- equipment ---

func (s *Server) apiListEquipment(r *http.Request, _ principal) (int, any) {
	limit, after, prob := paging(r)
	if prob != nil {
		return prob.Status, prob
	}
	q := r.URL.Query()
	f := equipmentFilter(q)
	f.IncludeRetired, f.After, f.Limit, f.ExternalRef = true, after, limit+1, strings.TrimSpace(q.Get("externalRef"))
	if c := q.Get("categoryId"); c != "" {
		if !store.ValidID(c) {
			return http.StatusBadRequest, apiProblem(http.StatusBadRequest, "invalid_parameter", "categoryId: a category's ID")
		}
		f.CategoryID = c
	}
	if a := q.Get("availability"); a != "" && f.Availability == "" {
		return http.StatusBadRequest, apiProblem(http.StatusBadRequest, "invalid_parameter", "availability: available, on_loan, maintenance or retired")
	}
	if v := q.Get("updatedSince"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return http.StatusBadRequest, apiProblem(http.StatusBadRequest, "invalid_parameter", "updatedSince: an RFC 3339 time")
		}
		f.UpdatedSince = t
	}
	items, err := s.store.ListEquipment(r.Context(), f)
	if err != nil {
		return internalError(s, err)
	}
	out := make([]webhooks.Equipment, len(items))
	for i, e := range items {
		out[i] = webhooks.EquipmentOf(e)
	}
	return http.StatusOK, pageOf(out, limit, func(e webhooks.Equipment) string { return e.ID })
}

func (s *Server) apiEquipment(r *http.Request) (store.Equipment, *problem) {
	id := r.PathValue("id")
	if !store.ValidID(id) {
		return store.Equipment{}, apiProblem(http.StatusNotFound, "not_found", "no such item")
	}
	e, err := s.store.EquipmentByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		return e, apiProblem(http.StatusNotFound, "not_found", "no such item")
	}
	if err != nil {
		s.log.Error("API request failed", "error", err)
		return e, apiProblem(http.StatusInternalServerError, "internal", "")
	}
	return e, nil
}

func (s *Server) apiGetEquipment(r *http.Request, _ principal) (int, any) {
	e, prob := s.apiEquipment(r)
	if prob != nil {
		return prob.Status, prob
	}
	return http.StatusOK, webhooks.EquipmentOf(e)
}

// equipmentBody is the body of POST and PATCH: on PATCH, missing fields keep their values.
type equipmentBody struct {
	AssetTag     *string `json:"assetTag"`
	Name         *string `json:"name"`
	CategoryID   *string `json:"categoryId"`
	Description  *string `json:"description"`
	SerialNumber *string `json:"serialNumber"`
	Location     *string `json:"location"`
	Condition    *string `json:"condition"`
	Status       *string `json:"status"`
	Notes        *string `json:"notes"`
	ExternalRef  *string `json:"externalRef"`
	Version      *int    `json:"version"`
}

func (b equipmentBody) apply(in *store.EquipmentInput) {
	set := func(dst *string, v *string) {
		if v != nil {
			*dst = strings.TrimSpace(*v)
		}
	}
	set(&in.AssetTag, b.AssetTag)
	set(&in.Name, b.Name)
	set(&in.CategoryID, b.CategoryID)
	set(&in.Description, b.Description)
	set(&in.SerialNumber, b.SerialNumber)
	set(&in.Location, b.Location)
	set(&in.Notes, b.Notes)
	set(&in.ExternalRef, b.ExternalRef)
	if b.Condition != nil {
		in.Condition = domain.Condition(*b.Condition)
	}
	if b.Status != nil {
		in.Status = domain.Status(*b.Status)
	}
}

func (s *Server) saveAPIEquipment(r *http.Request, p principal, id string, version, before int, in store.EquipmentInput) (int, any) {
	set, _, err := s.categorySet(r)
	if err != nil {
		return internalError(s, err)
	}
	if errs := validateEquipment(in, set); len(errs) > 0 {
		return http.StatusUnprocessableEntity, validationProblem(errs)
	}
	var e store.Equipment
	status, typ := http.StatusCreated, webhooks.EquipmentCreated
	if id == "" {
		e, err = s.store.CreateEquipment(r.Context(), in, p.actor)
	} else {
		status, typ = http.StatusOK, webhooks.EquipmentUpdated
		e, err = s.store.UpdateEquipment(r.Context(), id, version, in, p.actor)
	}
	switch {
	case errors.Is(err, store.ErrAssetTagTaken):
		return http.StatusConflict, apiProblem(http.StatusConflict, "asset_tag_taken", "another item has this asset tag")
	case errors.Is(err, store.ErrConflict):
		return http.StatusPreconditionFailed, apiProblem(http.StatusPreconditionFailed, "version_mismatch",
			"the item was changed after the version given; read it again")
	case errors.Is(err, store.ErrNotFound):
		return http.StatusNotFound, apiProblem(http.StatusNotFound, "not_found", "no such item")
	case err != nil:
		return internalError(s, err)
	}
	if status == http.StatusCreated || e.Version != before {
		s.publishEquipment(r, typ, e)
	}
	return status, webhooks.EquipmentOf(e)
}

func (s *Server) apiCreateEquipment(r *http.Request, p principal) (int, any) {
	var b equipmentBody
	if prob := decode(r, &b); prob != nil {
		return prob.Status, prob
	}
	in := store.EquipmentInput{Condition: domain.ConditionGood, Status: domain.StatusActive}
	b.apply(&in)
	return s.saveAPIEquipment(r, p, "", 0, 0, in)
}

func (s *Server) apiUpdateEquipment(r *http.Request, p principal) (int, any) {
	e, prob := s.apiEquipment(r)
	if prob != nil {
		return prob.Status, prob
	}
	var b equipmentBody
	if prob := decode(r, &b); prob != nil {
		return prob.Status, prob
	}
	version := 0
	if m := strings.Trim(r.Header.Get("If-Match"), `"W/ `); m != "" {
		n, err := strconv.Atoi(m)
		if err != nil || n < 1 {
			return http.StatusBadRequest, apiProblem(http.StatusBadRequest, "invalid_parameter", `If-Match: the item's version, such as "3"`)
		}
		version = n
	}
	if b.Version != nil {
		version = *b.Version
	}
	in := store.EquipmentInput{AssetTag: e.AssetTag, Name: e.Name, CategoryID: e.CategoryID, Description: e.Description,
		SerialNumber: e.SerialNumber, Location: e.Location, Condition: e.Condition, Status: e.Status, Notes: e.Notes, ExternalRef: e.ExternalRef}
	b.apply(&in)
	return s.saveAPIEquipment(r, p, e.ID, version, e.Version, in)
}

func (s *Server) apiDeleteEquipment(r *http.Request, p principal) (int, any) {
	e, prob := s.apiEquipment(r)
	if prob != nil {
		return prob.Status, prob
	}
	err := s.store.DeleteEquipment(r.Context(), e.ID, p.actor)
	switch {
	case errors.Is(err, store.ErrHasLoans):
		return http.StatusConflict, apiProblem(http.StatusConflict, "has_loans", "an item with loans cannot be deleted; set its status to retired")
	case errors.Is(err, store.ErrNotFound):
		return http.StatusNotFound, apiProblem(http.StatusNotFound, "not_found", "no such item")
	case err != nil:
		return internalError(s, err)
	}
	if !e.Demo {
		s.publish(r, webhooks.EquipmentDeleted, e.ID, map[string]any{"id": e.ID, "assetTag": e.AssetTag})
	}
	return http.StatusNoContent, nil
}

type availabilityResponse struct {
	Available   int `json:"available"`
	OnLoan      int `json:"onLoan"`
	Maintenance int `json:"maintenance"`
	Retired     int `json:"retired"`
	Overdue     int `json:"overdue"`
	DueToday    int `json:"dueToday"`
}

func (s *Server) apiAvailability(r *http.Request, _ principal) (int, any) {
	avail, err := s.store.AvailabilityCounts(r.Context())
	if err != nil {
		return internalError(s, err)
	}
	counts, err := s.store.LoanCounts(r.Context(), s.today())
	if err != nil {
		return internalError(s, err)
	}
	return http.StatusOK, availabilityResponse{Available: avail[domain.Available], OnLoan: avail[domain.AvailabilityOnLoan],
		Maintenance: avail[domain.AvailabilityInRepair], Retired: avail[domain.AvailabilityRetired],
		Overdue: counts[domain.LoanOverdue], DueToday: counts[domain.LoanDueToday]}
}

type apiCategory struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	LoanDays    *int   `json:"loanDays"`
}

func (s *Server) apiCategories(r *http.Request, _ principal) (int, any) {
	cats, err := s.store.Categories(r.Context())
	if err != nil {
		return internalError(s, err)
	}
	out := make([]apiCategory, len(cats))
	for i, c := range cats {
		out[i] = apiCategory{ID: c.ID, Name: c.Name, Description: c.Description}
		if c.LoanDays > 0 {
			n := c.LoanDays
			out[i].LoanDays = &n
		}
	}
	return http.StatusOK, map[string]any{"items": out}
}

// --- borrowers ---

// apiBorrower is a borrower as the API shows it: without the email address and notes.
type apiBorrower struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Reference string `json:"reference"`
	Group     string `json:"group"`
	Active    bool   `json:"active"`
	OpenLoans int    `json:"openLoans"`
}

func borrowerOf(b store.Borrower) apiBorrower {
	return apiBorrower{ID: b.ID, Name: b.Name, Reference: b.Reference, Group: b.Group, Active: b.Active && !b.Anonymized, OpenLoans: b.OpenLoans}
}

func (s *Server) apiListBorrowers(r *http.Request, _ principal) (int, any) {
	limit, after, prob := paging(r)
	if prob != nil {
		return prob.Status, prob
	}
	q := r.URL.Query()
	f := store.BorrowerFilter{Q: strings.TrimSpace(q.Get("q")), IncludeInactive: q.Get("includeInactive") == "true", After: after, Limit: limit + 1}
	if len(f.Q) > 200 {
		f.Q = f.Q[:200]
	}
	list, err := s.store.ListBorrowers(r.Context(), f)
	if err != nil {
		return internalError(s, err)
	}
	out := make([]apiBorrower, len(list))
	for i, b := range list {
		out[i] = borrowerOf(b)
	}
	return http.StatusOK, pageOf(out, limit, func(b apiBorrower) string { return b.ID })
}

func (s *Server) apiGetBorrower(r *http.Request, _ principal) (int, any) {
	id := r.PathValue("id")
	if !store.ValidID(id) {
		return http.StatusNotFound, apiProblem(http.StatusNotFound, "not_found", "no such borrower")
	}
	b, err := s.store.BorrowerByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		return http.StatusNotFound, apiProblem(http.StatusNotFound, "not_found", "no such borrower")
	}
	if err != nil {
		return internalError(s, err)
	}
	return http.StatusOK, borrowerOf(b)
}

type borrowerBody struct {
	Name      string `json:"name"`
	Reference string `json:"reference"`
	Group     string `json:"group"`
	Email     string `json:"email"`
}

func (b borrowerBody) input() store.BorrowerInput {
	return store.BorrowerInput{Name: strings.TrimSpace(b.Name), Reference: strings.TrimSpace(b.Reference), Group: strings.TrimSpace(b.Group),
		Email: strings.TrimSpace(b.Email), Active: true}
}

func (s *Server) apiCreateBorrower(r *http.Request, p principal) (int, any) {
	var b borrowerBody
	if prob := decode(r, &b); prob != nil {
		return prob.Status, prob
	}
	in := b.input()
	if errs := validateBorrower(in); len(errs) > 0 {
		return http.StatusUnprocessableEntity, validationProblem(errs)
	}
	created, err := s.store.CreateBorrower(r.Context(), in, p.actor)
	if errors.Is(err, store.ErrReferenceTaken) {
		return http.StatusConflict, apiProblem(http.StatusConflict, "reference_taken", "another borrower has this reference")
	}
	if err != nil {
		return internalError(s, err)
	}
	return http.StatusCreated, borrowerOf(created)
}

// --- loans ---

func (s *Server) apiListLoans(r *http.Request, _ principal) (int, any) {
	limit, after, prob := paging(r)
	if prob != nil {
		return prob.Status, prob
	}
	q := r.URL.Query()
	today := s.today()
	f := store.LoanFilter{Today: today, State: domain.LoanState(q.Get("state")), EquipmentID: q.Get("equipmentId"),
		BorrowerID: q.Get("borrowerId"), ExternalRef: strings.TrimSpace(q.Get("externalRef")), After: after, Limit: limit + 1}
	if f.State != "" {
		valid := false
		for _, st := range domain.LoanStates {
			valid = valid || st == f.State
		}
		if !valid {
			return http.StatusBadRequest, apiProblem(http.StatusBadRequest, "invalid_parameter", "state: open, due_soon, due_today, overdue or returned")
		}
	}
	for name, v := range map[string]string{"equipmentId": f.EquipmentID, "borrowerId": f.BorrowerID} {
		if v != "" && !store.ValidID(v) {
			return http.StatusBadRequest, apiProblem(http.StatusBadRequest, "invalid_parameter", name+": an ID")
		}
	}
	loans, err := s.store.ListLoans(r.Context(), f)
	if err != nil {
		return internalError(s, err)
	}
	out := make([]webhooks.Loan, len(loans))
	for i, l := range loans {
		out[i] = webhooks.LoanOf(l, today)
	}
	return http.StatusOK, pageOf(out, limit, func(l webhooks.Loan) string { return l.ID })
}

func (s *Server) apiLoan(r *http.Request) (store.Loan, *problem) {
	id := r.PathValue("id")
	if !store.ValidID(id) {
		return store.Loan{}, apiProblem(http.StatusNotFound, "not_found", "no such loan")
	}
	l, err := s.store.LoanByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		return l, apiProblem(http.StatusNotFound, "not_found", "no such loan")
	}
	if err != nil {
		s.log.Error("API request failed", "error", err)
		return l, apiProblem(http.StatusInternalServerError, "internal", "")
	}
	return l, nil
}

func (s *Server) apiGetLoan(r *http.Request, _ principal) (int, any) {
	l, prob := s.apiLoan(r)
	if prob != nil {
		return prob.Status, prob
	}
	return http.StatusOK, webhooks.LoanOf(l, s.today())
}

type checkoutBody struct {
	EquipmentID string        `json:"equipmentId"`
	BorrowerID  string        `json:"borrowerId"`
	Borrower    *borrowerBody `json:"borrower"`
	DueDate     string        `json:"dueDate"`
	Note        string        `json:"note"`
	ExternalRef string        `json:"externalRef"`
}

// apiCheckout lends an item. The borrower is given by ID, or as {name, reference, group, email}: a borrower with
// the same reference is used, otherwise a new one is added. Without dueDate the loan period of the item's
// category (or the default) applies.
func (s *Server) apiCheckout(r *http.Request, p principal) (int, any) {
	var b checkoutBody
	if prob := decode(r, &b); prob != nil {
		return prob.Status, prob
	}
	ctx := r.Context()
	today := s.today()
	errs := map[string]string{}
	if !store.ValidID(b.EquipmentID) {
		errs["equipmentId"] = "error.required"
	}
	if (b.BorrowerID == "") == (b.Borrower == nil) {
		errs["borrowerId"] = "error.borrower_one"
	} else if b.BorrowerID != "" && !store.ValidID(b.BorrowerID) {
		errs["borrowerId"] = "error.invalid"
	}
	b.Note, b.ExternalRef = strings.TrimSpace(b.Note), strings.TrimSpace(b.ExternalRef)
	if tooLong(b.Note, domain.MaxShort) || hasControl(b.Note, false) {
		errs["note"] = "error.too_long"
	}
	if tooLong(b.ExternalRef, domain.MaxShort) || hasControl(b.ExternalRef, false) {
		errs["externalRef"] = "error.too_long"
	}
	var due domain.Date
	if b.DueDate != "" {
		d, err := domain.ParseDate(b.DueDate)
		switch {
		case err != nil:
			errs["dueDate"] = "error.date"
		case domain.CheckDueDate(d, today) != nil:
			errs["dueDate"] = "error.due_date"
		}
		due = d
	}
	var newBorrower store.BorrowerInput
	if b.Borrower != nil {
		newBorrower = b.Borrower.input()
		for field, key := range validateBorrower(newBorrower) {
			errs["borrower."+fieldNames[field]] = key
		}
	}
	if len(errs) > 0 {
		return http.StatusUnprocessableEntity, validationProblem(errs)
	}
	e, err := s.store.EquipmentByID(ctx, b.EquipmentID)
	if errors.Is(err, store.ErrNotFound) {
		return http.StatusUnprocessableEntity, validationProblem(map[string]string{"equipmentId": "error.invalid"})
	}
	if err != nil {
		return internalError(s, err)
	}
	if due.IsZero() {
		due = domain.DueDate(today, s.store.Lending(ctx).LoanDaysFor(e))
	}
	borrowerID := b.BorrowerID
	if b.Borrower != nil {
		found := false
		if newBorrower.Reference != "" {
			if existing, err := s.store.BorrowerByReference(ctx, newBorrower.Reference); err == nil {
				borrowerID, found = existing.ID, true
			} else if !errors.Is(err, store.ErrNotFound) {
				return internalError(s, err)
			}
		}
		if !found {
			created, err := s.store.CreateBorrower(ctx, newBorrower, p.actor)
			if err != nil {
				return internalError(s, err)
			}
			borrowerID = created.ID
		}
	}
	l, err := s.store.Checkout(ctx, store.CheckoutInput{EquipmentID: e.ID, BorrowerID: borrowerID, DueDate: due, Note: b.Note,
		ExternalRef: b.ExternalRef}, p.actor)
	switch {
	case errors.Is(err, store.ErrNotAvailable):
		return http.StatusConflict, apiProblem(http.StatusConflict, "not_available", "the item is on loan")
	case errors.Is(err, store.ErrNotLendable):
		return http.StatusConflict, apiProblem(http.StatusConflict, "not_lendable", "the item is in maintenance or retired")
	case errors.Is(err, store.ErrBorrowerInactive):
		return http.StatusUnprocessableEntity, apiProblem(http.StatusUnprocessableEntity, "borrower_inactive", "the borrower is not active")
	case errors.Is(err, store.ErrNotFound):
		return http.StatusUnprocessableEntity, validationProblem(map[string]string{"borrowerId": "error.invalid"})
	case err != nil:
		return internalError(s, err)
	}
	s.publishLoan(r, webhooks.LoanCheckedOut, l)
	return http.StatusCreated, webhooks.LoanOf(l, today)
}

type returnBody struct {
	Condition string `json:"condition"`
	Note      string `json:"note"`
}

func (s *Server) apiReturn(r *http.Request, p principal) (int, any) {
	l, prob := s.apiLoan(r)
	if prob != nil {
		return prob.Status, prob
	}
	var b returnBody
	if r.ContentLength != 0 {
		if prob := decode(r, &b); prob != nil {
			return prob.Status, prob
		}
	}
	b.Note = strings.TrimSpace(b.Note)
	errs := map[string]string{}
	if b.Condition != "" && !domain.Condition(b.Condition).Valid() {
		errs["condition"] = "error.invalid"
	}
	if tooLong(b.Note, domain.MaxShort) || hasControl(b.Note, false) {
		errs["note"] = "error.too_long"
	}
	if len(errs) > 0 {
		return http.StatusUnprocessableEntity, validationProblem(errs)
	}
	done, err := s.store.Return(r.Context(), l.ID, domain.Condition(b.Condition), b.Note, p.actor)
	if errors.Is(err, store.ErrAlreadyReturned) {
		return http.StatusConflict, apiProblem(http.StatusConflict, "already_returned", "the loan has been returned")
	}
	if err != nil {
		return internalError(s, err)
	}
	s.publishLoan(r, webhooks.LoanReturned, done)
	return http.StatusOK, webhooks.LoanOf(done, s.today())
}

type extendBody struct {
	DueDate string `json:"dueDate"`
}

func (s *Server) apiExtend(r *http.Request, p principal) (int, any) {
	l, prob := s.apiLoan(r)
	if prob != nil {
		return prob.Status, prob
	}
	var b extendBody
	if prob := decode(r, &b); prob != nil {
		return prob.Status, prob
	}
	today := s.today()
	due, err := domain.ParseDate(b.DueDate)
	switch {
	case err != nil || due.IsZero():
		return http.StatusUnprocessableEntity, validationProblem(map[string]string{"dueDate": "error.date"})
	case domain.CheckDueDate(due, today) != nil:
		return http.StatusUnprocessableEntity, validationProblem(map[string]string{"dueDate": "error.due_date"})
	}
	done, err := s.store.Extend(r.Context(), l.ID, due, p.actor)
	if errors.Is(err, store.ErrAlreadyReturned) {
		return http.StatusConflict, apiProblem(http.StatusConflict, "already_returned", "the loan has been returned")
	}
	if err != nil {
		return internalError(s, err)
	}
	if done.DueDate != l.DueDate {
		s.publishLoan(r, webhooks.LoanExtended, done)
	}
	return http.StatusOK, webhooks.LoanOf(done, today)
}
