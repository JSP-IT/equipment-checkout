package web

import (
	"cmp"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

// The equipment endpoints of the JSP-IT Business Suite contract: other apps of the suite find items
// (GET /api/suite/equipment) and report a problem with one (POST /api/suite/equipment/{id}/problems), such as a
// broken or missing item noted in a handover of Handover Log. They take only a person's single sign-on access
// token, apply the person's role, and answer errors as the JSP-IT interoperability standard 1.0.0 says. Reports
// accept an Idempotency-Key, which the item also remembers, so a report is never made twice.

// Limits of the equipment endpoints.
const (
	maxEquipmentQuery    = 100
	defaultEquipmentHits = 20
	maxEquipmentHits     = 50
	maxSourceTitle       = 200
)

var sourceAppPattern = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)

// httpURL reports whether s is an absolute http or https address of at most maxURL characters.
func httpURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && len(s) <= maxURL && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && u.User == nil
}

// suiteAPI wraps a handler of the suite's equipment endpoints: they exist only with single sign-on on (404
// otherwise) and take a person's access token, not an API token; then they work like the API (see api).
func (s *Server) suiteAPI(need access, h apiHandler) http.Handler {
	inner := s.api(need, h)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.SSO == nil {
			writeProblem(w, r, apiProblem(http.StatusNotFound, "not_found", "single sign-on is off"))
			return
		}
		if raw, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); strings.HasPrefix(strings.TrimSpace(raw), store.TokenPrefix) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="equipment-checkout"`)
			writeProblem(w, r, apiProblem(http.StatusUnauthorized, "invalid_token", "the suite endpoints take a person's access token"))
			return
		}
		inner.ServeHTTP(w, r)
	})
}

// suiteValidation answers 400 validation, as the standard asks for new endpoints, with the invalid fields.
func suiteValidation(fields map[string]string) *problem {
	p := apiProblem(http.StatusBadRequest, "validation", "some fields are not valid")
	p.fields = fields
	return p
}

type suiteItem struct {
	ID           string  `json:"id"`
	AssetTag     string  `json:"assetTag"`
	Name         string  `json:"name"`
	Category     *string `json:"category"`
	Location     string  `json:"location"`
	Status       string  `json:"status"`
	Availability string  `json:"availability"`
	URL          string  `json:"url"`
}

func (s *Server) suiteItemOf(e store.Equipment) suiteItem {
	it := suiteItem{ID: e.ID, AssetTag: e.AssetTag, Name: e.Name, Location: e.Location, Status: string(e.Status),
		Availability: string(e.Availability()), URL: s.suiteURL("/equipment/" + e.ID)}
	if e.CategoryName != "" {
		name := e.CategoryName
		it.Category = &name
	}
	return it
}

type suiteItemsResponse struct {
	Contract int         `json:"contract"`
	App      string      `json:"app"`
	Items    []suiteItem `json:"items"`
}

// suiteFindEquipment finds items that are not retired by q (asset tag, name, serial number, location and
// description), an item whose asset tag is q first, then by asset tag.
func (s *Server) suiteFindEquipment(r *http.Request, _ principal) (int, any) {
	query := r.URL.Query()
	q := strings.TrimSpace(query.Get("q"))
	fields := map[string]string{}
	if utf8.RuneCountInString(q) > maxEquipmentQuery || hasControl(q, false) {
		fields["q"] = "error.too_long"
	}
	limit := defaultEquipmentHits
	if v := query.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxEquipmentHits {
			fields["limit"] = "error.invalid"
		}
		limit = n
	}
	if len(fields) > 0 {
		return http.StatusBadRequest, suiteValidation(fields)
	}
	items, err := s.store.ListEquipment(r.Context(), store.EquipmentFilter{Q: q})
	if err != nil {
		return internalError(s, err)
	}
	exact := func(e store.Equipment) int {
		if q != "" && strings.EqualFold(e.AssetTag, q) {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(items, func(a, b store.Equipment) int { return cmp.Compare(exact(a), exact(b)) })
	if len(items) > limit {
		items = items[:limit]
	}
	out := make([]suiteItem, len(items))
	for i, e := range items {
		out[i] = s.suiteItemOf(e)
	}
	return http.StatusOK, suiteItemsResponse{Contract: 1, App: suiteApp, Items: out}
}

// problemBody is the body of a problem report.
type problemBody struct {
	Kind        string `json:"kind"`
	Note        string `json:"note"`
	Maintenance bool   `json:"maintenance"`
	Source      *struct {
		App   string `json:"app"`
		Title string `json:"title"`
		URL   string `json:"url"`
	} `json:"source"`
}

type suiteProblem struct {
	ID         string    `json:"id"`
	Kind       string    `json:"kind"`
	ReportedAt string    `json:"reportedAt"`
	URL        string    `json:"url"`
	Item       suiteItem `json:"item"`
}

type suiteProblemResponse struct {
	Contract int          `json:"contract"`
	App      string       `json:"app"`
	Problem  suiteProblem `json:"problem"`
}

// validateProblem checks a problem report as the item page and the suite endpoint enter it, and returns the
// errors by field (message keys).
func validateProblem(in store.ProblemInput) map[string]string {
	errs := map[string]string{}
	switch {
	case in.Kind == "":
		errs["kind"] = "error.required"
	case !in.Kind.Valid():
		errs["kind"] = "error.invalid"
	}
	if tooLong(in.Note, domain.MaxProblemNote) || hasControl(in.Note, true) {
		errs["note"] = "error.too_long"
	}
	return errs
}

// suiteReportProblem reports a problem with an item for the person, from another app.
func (s *Server) suiteReportProblem(r *http.Request, p principal) (int, any) {
	id := r.PathValue("id")
	if !store.ValidID(id) {
		return http.StatusNotFound, apiProblem(http.StatusNotFound, "not_found", "no such item")
	}
	var b problemBody
	if prob := decode(r, &b); prob != nil {
		return prob.Status, prob
	}
	in := store.ProblemInput{EquipmentID: id, Kind: domain.ProblemKind(strings.TrimSpace(b.Kind)), Note: strings.TrimSpace(b.Note),
		Maintenance: b.Maintenance, IdempotencyKey: r.Header.Get("Idempotency-Key")}
	errs := validateProblem(in)
	if src := b.Source; src != nil {
		in.SourceApp, in.SourceTitle, in.SourceURL = strings.TrimSpace(src.App), strings.TrimSpace(src.Title), strings.TrimSpace(src.URL)
		if !sourceAppPattern.MatchString(in.SourceApp) {
			errs["source.app"] = "error.invalid"
		}
		if in.SourceTitle == "" {
			errs["source.title"] = "error.required"
		} else if tooLong(in.SourceTitle, maxSourceTitle) || hasControl(in.SourceTitle, false) {
			errs["source.title"] = "error.too_long"
		}
		if !httpURL(in.SourceURL) {
			errs["source.url"] = "error.invalid"
		}
	}
	if len(errs) > 0 {
		return http.StatusBadRequest, suiteValidation(errs)
	}
	pr, e, created, err := s.store.ReportProblem(r.Context(), in, p.actor)
	switch {
	case errors.Is(err, store.ErrNotFound), errors.Is(err, store.ErrRetired):
		return http.StatusNotFound, apiProblem(http.StatusNotFound, "not_found", "no such item, or it is retired")
	case err != nil:
		return internalError(s, err)
	}
	status := http.StatusCreated
	if !created {
		status = http.StatusOK
	}
	item := s.suiteItemOf(e)
	link := ""
	if item.URL != "" {
		link = item.URL + "#problem-" + pr.ID
	}
	return status, suiteProblemResponse{Contract: 1, App: suiteApp, Problem: suiteProblem{ID: pr.ID, Kind: string(pr.Kind),
		ReportedAt: pr.ReportedAt.UTC().Format(time.RFC3339), URL: link, Item: item}}
}
