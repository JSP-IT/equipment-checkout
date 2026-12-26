package web

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/JSP-IT/equipment-checkout/internal/demo"
	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/i18n"
	"github.com/JSP-IT/equipment-checkout/internal/sso"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

// The JSP-IT Business Suite endpoints (integration contract 1). They answer only with single sign-on on, to a
// bearer access token of a person who has a role in the register.

// suiteApp is the register's ID in the suite's answers.
const suiteApp = "equipment-checkout"

// suiteUser checks a suite request: single sign-on must be on and the bearer access token valid for a person with
// a role and an active user. It returns the user and the localizer for Accept-Language; on failure it has written
// the answer (404, 401, 403, 503 or 500).
func (s *Server) suiteUser(w http.ResponseWriter, r *http.Request) (store.User, i18n.Localizer, bool) {
	if s.cfg.SSO == nil {
		http.NotFound(w, r)
		return store.User{}, i18n.Localizer{}, false
	}
	w.Header().Set("Cache-Control", "no-store")
	raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || strings.TrimSpace(raw) == "" {
		s.bearerError(w, http.StatusUnauthorized, "missing bearer token")
		return store.User{}, i18n.Localizer{}, false
	}
	claims, err := s.cfg.SSO.VerifyAccessToken(r.Context(), strings.TrimSpace(raw))
	if err != nil {
		if errors.Is(err, sso.ErrUnavailable) {
			http.Error(w, "single sign-on provider is not reachable", http.StatusServiceUnavailable)
			return store.User{}, i18n.Localizer{}, false
		}
		s.bearerError(w, http.StatusUnauthorized, "invalid token")
		return store.User{}, i18n.Localizer{}, false
	}
	user, status, key := s.linkIdentity(r, claims)
	if key != "" {
		if status == http.StatusInternalServerError {
			http.Error(w, "internal error", status)
			return store.User{}, i18n.Localizer{}, false
		}
		http.Error(w, "no access", http.StatusForbidden)
		return store.User{}, i18n.Localizer{}, false
	}
	return user, i18n.For(i18n.Pick(r.Header.Get("Accept-Language"), s.cfg.DefaultLang)), true
}

// suiteURL returns the absolute address of a page under the public base URL, or "" without one.
func (s *Server) suiteURL(path string) string {
	base := strings.TrimRight(s.cfg.BaseURL, "/")
	if base == "" {
		return ""
	}
	return base + path
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) bearerError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
	http.Error(w, msg, status)
}

// clip shortens s to at most n characters, ending it with an ellipsis when it was cut.
func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

// --- summary ---

type summaryItem struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Value int    `json:"value"`
	Tone  string `json:"tone"`
	URL   string `json:"url"`
}

type summaryResponse struct {
	Contract int           `json:"contract"`
	App      string        `json:"app"`
	Items    []summaryItem `json:"items"`
}

// suiteSummary gives the suite dashboard's numbers: what is overdue (loans, inspections and calibrations), what is
// due today, the items marked missing and the items available now.
func (s *Server) suiteSummary(w http.ResponseWriter, r *http.Request) {
	user, l, ok := s.suiteUser(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	// The numbers count the open items of the agenda, so they agree with the dashboard's Today.
	today := s.today()
	open, err := s.agendaItems(ctx, user, l, domain.Date{}, today, s.cfg.Location)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	var overdue, dueToday int
	overdueURL, dueTodayURL := "/loans?state="+string(domain.LoanOverdue), "/loans?state="+string(domain.LoanDueToday)
	for _, it := range open {
		// Only the overview lists loans and care dates on the same page.
		loan := strings.HasPrefix(it.ID, "due:")
		switch {
		case !it.at.Before(dayStart(today, s.cfg.Location)):
			dueToday++
			if !loan {
				dueTodayURL = "/"
			}
		case it.Tone == "danger":
			overdue++
			if !loan {
				overdueURL = "/"
			}
		}
	}
	avail, err := s.store.AvailabilityCounts(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	missing, err := s.store.MissingCount(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	tone := func(n int, t string) string {
		if n == 0 {
			return "neutral"
		}
		return t
	}
	// The items out are on the register's own overview; the summary has room for four figures, and the missing
	// items need someone to act.
	writeJSON(w, http.StatusOK, summaryResponse{Contract: 1, App: suiteApp, Items: []summaryItem{
		{ID: "overdue", Label: l.T("summary.overdue"), Value: overdue, Tone: tone(overdue, "danger"),
			URL: s.suiteURL(overdueURL)},
		{ID: "due_today", Label: l.T("summary.due_today"), Value: dueToday, Tone: tone(dueToday, "warning"),
			URL: s.suiteURL(dueTodayURL)},
		{ID: "missing", Label: l.T("summary.missing"), Value: missing, Tone: tone(missing, "danger"),
			URL: s.suiteURL("/equipment?missing=1")},
		{ID: "available", Label: l.T("summary.available"), Value: avail[domain.Available], Tone: tone(avail[domain.Available], "good"),
			URL: s.suiteURL("/equipment?availability=" + string(domain.Available))},
	}})
}

// --- feed and agenda ---

type feedItem struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"` // "agenda" or "activity"
	Time   string `json:"time"`
	End    string `json:"end,omitempty"`
	AllDay bool   `json:"allDay"`
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
	Tone   string `json:"tone"`
	URL    string `json:"url"`
	Mine   bool   `json:"mine"` // the item is the person's own; the dashboard's "Only my tasks" shows these
}

type feedResponse struct {
	Contract int        `json:"contract"`
	App      string     `json:"app"`
	Date     string     `json:"date"`
	Items    []feedItem `json:"items"`
}

// Limits of the feed (in items and characters).
const (
	maxFeedItems  = 50
	maxFeedTitle  = 160
	maxFeedDetail = 200
)

// Importance of feed items, the most important first: when there are more than maxFeedItems, the least important
// are left out.
const (
	feedOwnDue   = iota // a loan of the person is due (see ownLoan)
	feedDue             // another loan is due
	feedActivity        // a checkout or a return was recorded
)

// suiteLocation reads the optional tz parameter: an IANA time zone, by default the register's own. On a bad one
// it answers 400 and returns false.
func (s *Server) suiteLocation(w http.ResponseWriter, r *http.Request) (*time.Location, bool) {
	tz := r.URL.Query().Get("tz")
	if tz == "" {
		return s.cfg.Location, true
	}
	z, err := time.LoadLocation(tz)
	if err != nil || tz == "Local" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid tz: use an IANA time zone such as Europe/Helsinki"})
		return nil, false
	}
	return z, true
}

type rankedFeedItem struct {
	feedItem
	rank int
	at   time.Time
}

// dayStart returns the start of day in loc: the time of all-day items.
func dayStart(day domain.Date, loc *time.Location) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, loc)
}

// agendaItems lists the all-day items of the days from first to last (inclusive): the open loans due on each day,
// and the inspections, calibrations and warranty ends of the items that are not retired (ids inspection:<item>,
// calibration:<item> and warranty:<item>). The feed and the agenda share them, so an item has the same ID in both.
// The care dates are only here: they are not sent to Document Expiry Tracker, so the suite shows each date once.
// The summary counts the same items: a loan that was not returned, or an inspection or calibration that was not done,
// stays on its day when the day has passed (danger), and a warranty that has ended is simply over (neutral). An item
// has no responsible person, so its care dates are nobody's own.
func (s *Server) agendaItems(ctx context.Context, user store.User, l i18n.Localizer, first, last domain.Date, loc *time.Location) ([]rankedFeedItem, error) {
	out, err := s.loanAgendaItems(ctx, user, l, first, last, loc)
	if err != nil {
		return nil, err
	}
	items, err := s.store.ServiceDue(ctx, first, last)
	if err != nil {
		return nil, err
	}
	for _, e := range items {
		for _, sd := range e.ServiceDates() {
			if sd.Date.Before(first) || sd.Date.After(last) {
				continue
			}
			detail := ""
			if e.Location != "" {
				detail = l.T("field.location") + ": " + e.Location
			}
			tone := s.dueTone(sd.Date)
			if tone == "danger" && sd.Kind == domain.ServiceWarranty {
				tone = "neutral"
			}
			start := dayStart(sd.Date, loc)
			out = append(out, rankedFeedItem{rank: feedDue, at: start, feedItem: feedItem{ID: string(sd.Kind) + ":" + e.ID, Kind: "agenda",
				Time: start.Format(time.RFC3339), AllDay: true, Title: clip(l.T("feed."+string(sd.Kind), e.AssetTag+" "+e.Name), maxFeedTitle),
				Detail: clip(detail, maxFeedDetail), Tone: tone, URL: s.suiteURL("/equipment/" + e.ID)}})
		}
	}
	return out, nil
}

// dueTone is the tone of something open that is due on day: danger when the day has passed, else warning. Today is
// the register's own, as in its lists.
func (s *Server) dueTone(day domain.Date) string {
	if day.Before(s.today()) {
		return "danger"
	}
	return "warning"
}

// loanAgendaItems lists the open loans due on the days from first to last (inclusive).
func (s *Server) loanAgendaItems(ctx context.Context, user store.User, l i18n.Localizer, first, last domain.Date, loc *time.Location) ([]rankedFeedItem, error) {
	loans, err := s.store.ListLoans(ctx, store.LoanFilter{OpenOnly: true, Today: first, DueFrom: first, DueTo: last})
	if err != nil {
		return nil, err
	}
	out := make([]rankedFeedItem, 0, len(loans))
	for _, ln := range loans {
		rank := feedDue
		if ownLoan(user, ln) {
			rank = feedOwnDue
		}
		start := dayStart(ln.DueDate, loc)
		out = append(out, rankedFeedItem{rank: rank, at: start, feedItem: feedItem{ID: "due:" + ln.ID, Kind: "agenda",
			Time: start.Format(time.RFC3339), AllDay: true, Title: clip(l.T("feed.due", ln.AssetTag+" "+ln.EquipmentName), maxFeedTitle),
			Detail: clip(l.T("field.borrower")+": "+ln.BorrowerName, maxFeedDetail), Tone: s.dueTone(ln.DueDate), URL: s.suiteURL("/loans/" + ln.ID), Mine: ownLoan(user, ln)}})
	}
	return out, nil
}

// suiteFeed lists what is on the person's day: the loans and the care dates of items due on the day (see agendaItems)
// and the checkouts (neutral) and returns (good) recorded during the day up to now.
func (s *Server) suiteFeed(w http.ResponseWriter, r *http.Request) {
	user, l, ok := s.suiteUser(w, r)
	if !ok {
		return
	}
	loc, ok := s.suiteLocation(w, r)
	if !ok {
		return
	}
	day := domain.DateOf(s.Now(), loc)
	if ds := r.URL.Query().Get("date"); ds != "" {
		d, err := domain.ParseDate(ds)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid date: use YYYY-MM-DD"})
			return
		}
		day = d
	}
	items, err := s.feedItems(r.Context(), user, l, day, loc)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, feedResponse{Contract: 1, App: suiteApp, Date: day.String(), Items: items})
}

func (s *Server) feedItems(ctx context.Context, user store.User, l i18n.Localizer, day domain.Date, loc *time.Location) ([]feedItem, error) {
	start, end := dayStart(day, loc), dayStart(day.AddDays(1), loc)
	out, err := s.agendaItems(ctx, user, l, day, day, loc)
	if err != nil {
		return nil, err
	}
	now := s.Now()
	if now.After(start) {
		checkouts, returns, err := s.store.LoansRecorded(ctx, start, end)
		if err != nil {
			return nil, err
		}
		activity := func(id string, at time.Time, title, detail, tone string, ln store.Loan) {
			if at.After(now) {
				return
			}
			out = append(out, rankedFeedItem{rank: feedActivity, at: at, feedItem: feedItem{ID: id, Kind: "activity",
				Time: at.In(loc).Format(time.RFC3339), Title: clip(title, maxFeedTitle), Detail: clip(detail, maxFeedDetail),
				Tone: tone, URL: s.suiteURL("/loans/" + ln.ID), Mine: ownLoan(user, ln)}})
		}
		for _, ln := range checkouts {
			detail := l.T("feed.checked_out_detail", ln.BorrowerName, l.Date(ln.DueDate))
			activity("checkout:"+ln.ID, ln.CheckedOutAt, l.T("feed.checked_out", ln.AssetTag+" "+ln.EquipmentName), detail, "neutral", ln)
		}
		for _, ln := range returns {
			detail := l.T("field.borrower") + ": " + ln.BorrowerName
			activity("return:"+ln.ID, ln.ReturnedAt, l.T("feed.returned", ln.AssetTag+" "+ln.EquipmentName), detail, "good", ln)
		}
	}
	// Keep the most important items, then order them by time (the most important first at the same time).
	slices.SortStableFunc(out, func(a, b rankedFeedItem) int { return cmp.Or(cmp.Compare(a.rank, b.rank), a.at.Compare(b.at)) })
	if len(out) > maxFeedItems {
		out = out[:maxFeedItems]
	}
	slices.SortStableFunc(out, func(a, b rankedFeedItem) int { return a.at.Compare(b.at) })
	items := make([]feedItem, len(out))
	for i, it := range out {
		items[i] = it.feedItem
	}
	return items, nil
}

type agendaResponse struct {
	Contract int        `json:"contract"`
	App      string     `json:"app"`
	From     string     `json:"from"`
	To       string     `json:"to"`
	Items    []feedItem `json:"items"`
}

// Limits of the agenda.
const (
	maxAgendaItems = 500
	maxAgendaDays  = 92
)

// nearestItems keeps at most maxAgendaItems items: those that are over go first, then those farthest from today.
func nearestItems(items []rankedFeedItem, today time.Time) []rankedFeedItem {
	if len(items) <= maxAgendaItems {
		return items
	}
	over := func(it rankedFeedItem) int {
		if it.Tone == "neutral" {
			return 1
		}
		return 0
	}
	slices.SortFunc(items, func(a, b rankedFeedItem) int {
		return cmp.Or(cmp.Compare(over(a), over(b)), cmp.Compare(a.at.Sub(today).Abs(), b.at.Sub(today).Abs()), cmp.Compare(a.ID, b.ID))
	})
	return items[:maxAgendaItems]
}

// suiteAgenda lists the due dates of the open loans and the care dates of the items from from to to (inclusive),
// sorted by time and ID. Nothing recurs. Everyone sees every loan and item, as in the register's own lists, so
// scope=all has nothing to add and the parameter is not read. A missing item has no day of its own: it is a number of
// the summary and, for administrators, a notification.
func (s *Server) suiteAgenda(w http.ResponseWriter, r *http.Request) {
	user, l, ok := s.suiteUser(w, r)
	if !ok {
		return
	}
	loc, ok := s.suiteLocation(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	from, errFrom := domain.ParseDate(q.Get("from"))
	to, errTo := domain.ParseDate(q.Get("to"))
	switch {
	case errFrom != nil || errTo != nil || from.IsZero() || to.IsZero():
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "from and to are required: use YYYY-MM-DD"})
		return
	case to.Before(from):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "to is before from"})
		return
	case from.DaysUntil(to)+1 > maxAgendaDays:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "the range is longer than " + strconv.Itoa(maxAgendaDays) + " days"})
		return
	}
	out, err := s.agendaItems(r.Context(), user, l, from, to, loc)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	out = nearestItems(out, dayStart(s.today(), loc))
	slices.SortFunc(out, func(a, b rankedFeedItem) int { return cmp.Or(a.at.Compare(b.at), cmp.Compare(a.ID, b.ID)) })
	items := make([]feedItem, len(out))
	for i, it := range out {
		items[i] = it.feedItem
	}
	writeJSON(w, http.StatusOK, agendaResponse{Contract: 1, App: suiteApp, From: from.String(), To: to.String(), Items: items})
}

// --- demo data ---

type demoStatus struct {
	Present bool `json:"present"`
	Items   int  `json:"items"`
}

type demoResponse struct {
	Contract int        `json:"contract"`
	App      string     `json:"app"`
	Demo     demoStatus `json:"demo"`
}

// suiteDemo tells whether there is demo data (GET, any role), adds a fresh set of it (POST) or removes it
// (DELETE). Adding and removing need the admin role. The demo data is in the language of Accept-Language, and
// its dates are relative to today in tz. It never sends email or webhook events.
func (s *Server) suiteDemo(w http.ResponseWriter, r *http.Request) {
	user, l, ok := s.suiteUser(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodGet && user.Role != store.RoleAdmin {
		http.Error(w, "no access", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	switch r.Method {
	case http.MethodPost:
		loc, ok := s.suiteLocation(w, r)
		if !ok {
			return
		}
		if _, err := s.store.ReplaceDemo(ctx, demo.Data(l.Lang, s.Now(), loc), store.Actor{UserID: user.ID, Name: user.Name}); err != nil {
			switch {
			case errors.Is(err, store.ErrEmailTaken):
				writeJSON(w, http.StatusConflict, map[string]string{"error": "a real user has the address of a demo user"})
			case errors.Is(err, store.ErrAssetTagTaken):
				writeJSON(w, http.StatusConflict, map[string]string{"error": "a real item has the asset tag of a demo item"})
			case errors.Is(err, store.ErrReferenceTaken):
				writeJSON(w, http.StatusConflict, map[string]string{"error": "a real borrower has the reference of a demo borrower"})
			default:
				s.serverError(w, r, err)
			}
			return
		}
	case http.MethodDelete:
		if err := s.store.RemoveDemo(ctx); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	s.writeDemo(w, r)
}

// writeDemo answers how much demo data there is.
func (s *Server) writeDemo(w http.ResponseWriter, r *http.Request) {
	n, err := s.store.DemoCount(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, demoResponse{Contract: 1, App: suiteApp, Demo: demoStatus{Present: n > 0, Items: n}})
}

// maxDemoLinks is how many addresses PUT /api/suite/demo/links takes at a time.
const maxDemoLinks = 100

// suiteDemoLinks sets where the example records that came from other apps lead: the suite collects the addresses of
// the example records from every app and hands them out here. Only example rows get a link, keys this app does not
// know are ignored, and the addresses are never opened by the server.
func (s *Server) suiteDemoLinks(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.suiteAdmin(w, r); !ok {
		return
	}
	var in struct {
		Links map[string]string `json:"links"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Links == nil || len(in.Links) > maxDemoLinks {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("links must be an object of at most %d addresses", maxDemoLinks)})
		return
	}
	for _, link := range in.Links {
		if !demoLink(link) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "every link must be an absolute http or https address of at most 2000 characters"})
			return
		}
	}
	if err := s.store.SetDemoLinks(r.Context(), in.Links); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.writeDemo(w, r)
}

// demoLink reports whether s is an absolute http or https address of at most 2000 characters.
func demoLink(s string) bool {
	u, err := url.Parse(s)
	return err == nil && len(s) <= 2000 && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && u.User == nil
}

// --- moving to another installation: export and import ---

// The export format, and the newest version of it that this release reads.
const (
	suiteExportFormat  = suiteApp + "-suite-export"
	suiteFormatVersion = 1
)

// suiteExportDocument is the export: every non-demo record of the organization (see store.SuiteData).
type suiteExportDocument struct {
	Contract      int               `json:"contract"`
	App           string            `json:"app"`
	Format        string            `json:"format"`
	FormatVersion int               `json:"formatVersion"`
	AppVersion    string            `json:"appVersion"`
	ExportedAt    string            `json:"exportedAt"`
	Users         []store.SuiteUser `json:"users"`
	Data          store.SuiteData   `json:"data"`
	Counts        map[string]int    `json:"counts"`
}

// suiteAdmin is suiteUser for the export and import endpoints, which need the admin role (403 otherwise).
func (s *Server) suiteAdmin(w http.ResponseWriter, r *http.Request) (store.User, bool) {
	user, _, ok := s.suiteUser(w, r)
	if !ok {
		return store.User{}, false
	}
	if user.Role != store.RoleAdmin {
		http.Error(w, "no access", http.StatusForbidden)
		return store.User{}, false
	}
	return user, true
}

// suiteExport answers the whole export document. Demo data, sessions, passwords, single sign-on subjects, API
// tokens and webhook endpoints are left out.
func (s *Server) suiteExport(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.suiteAdmin(w, r); !ok {
		return
	}
	users, data, err := s.store.SuiteExport(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, suiteExportDocument{Contract: 1, App: suiteApp, Format: suiteExportFormat,
		FormatVersion: suiteFormatVersion, AppVersion: s.cfg.Version, ExportedAt: s.Now().UTC().Format(time.RFC3339),
		Users: users, Data: data, Counts: data.Counts()})
}

type importFormat struct {
	Format         string `json:"format"`
	FormatVersions []int  `json:"formatVersions"`
}

type importStatusResponse struct {
	Contract     int            `json:"contract"`
	App          string         `json:"app"`
	Empty        bool           `json:"empty"`
	Blocking     map[string]int `json:"blocking"`
	Demo         bool           `json:"demo"`
	Accepts      []importFormat `json:"accepts"`
	ImportedFrom *string        `json:"importedFrom"`
}

// suiteImportStatus tells whether the register can take an import: it has no equipment, borrowers or loans of
// its own (users, settings, categories, the audit trail and demo data do not count).
func (s *Server) suiteImportStatus(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.suiteAdmin(w, r); !ok {
		return
	}
	ctx := r.Context()
	blocking, importedFrom, err := s.store.SuiteImportStatus(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	n, err := s.store.DemoCount(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	resp := importStatusResponse{Contract: 1, App: suiteApp, Empty: len(blocking) == 0, Blocking: blocking, Demo: n > 0,
		Accepts: []importFormat{{Format: suiteExportFormat, FormatVersions: []int{1}}}}
	if importedFrom != "" {
		resp.ImportedFrom = &importedFrom
	}
	writeJSON(w, http.StatusOK, resp)
}

type urlRewrite struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type importRequest struct {
	Contract    int             `json:"contract"`
	ExportID    string          `json:"exportId"`
	Document    json.RawMessage `json:"document"`
	URLRewrites []urlRewrite    `json:"urlRewrites"`
}

type importUsers struct {
	Matched int `json:"matched"`
	Created int `json:"created"`
}

type importResponse struct {
	Contract int            `json:"contract"`
	App      string         `json:"app"`
	Imported map[string]int `json:"imported"`
	Users    importUsers    `json:"users"`
}

func invalidDocument(w http.ResponseWriter, detail string) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_document", "detail": detail})
}

// suiteImportPost stores an export in an empty register, all or nothing. The whole document is validated before
// anything is written; demo data is removed in the same transaction. Nothing is sent: imported reminder
// deliveries keep reminders that were sent already from going out again, and imports make no webhook events.
func (s *Server) suiteImportPost(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.suiteAdmin(w, r); !ok {
		return
	}
	// A large document may take longer to arrive than the server's usual read timeout.
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(10 * time.Minute))
	var req importRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "too_large"})
			return
		}
		invalidDocument(w, "the body is not valid JSON: "+err.Error())
		return
	}
	switch {
	case req.Contract != 1:
		invalidDocument(w, "contract: must be 1")
		return
	case strings.TrimSpace(req.ExportID) == "" || tooLong(req.ExportID, 100) || hasControl(req.ExportID, false):
		invalidDocument(w, "exportId: required, at most 100 characters")
		return
	case len(req.Document) == 0 || string(req.Document) == "null":
		invalidDocument(w, "document: required")
		return
	}
	var head struct {
		Contract      int    `json:"contract"`
		Format        string `json:"format"`
		FormatVersion int    `json:"formatVersion"`
	}
	if err := json.Unmarshal(req.Document, &head); err != nil {
		invalidDocument(w, "document: "+err.Error())
		return
	}
	if head.Contract != 1 || head.Format != suiteExportFormat || head.FormatVersion < 1 || head.FormatVersion > suiteFormatVersion {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported_format"})
		return
	}
	var doc suiteExportDocument
	if err := json.Unmarshal(req.Document, &doc); err != nil {
		invalidDocument(w, "document: "+err.Error())
		return
	}
	if err := applyURLRewrites(req.URLRewrites, &doc.Data); err != nil {
		invalidDocument(w, err.Error())
		return
	}
	if err := validateSuiteImport(doc.Users, &doc.Data); err != nil {
		invalidDocument(w, err.Error())
		return
	}
	res, err := s.store.SuiteImport(r.Context(), doc.Users, doc.Data, strings.TrimSpace(req.ExportID))
	if err != nil {
		var notEmpty *store.NotEmptyError
		if errors.As(err, &notEmpty) {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "not_empty", "blocking": notEmpty.Blocking})
			return
		}
		s.serverError(w, r, err)
		return
	}
	s.log.Info("suite import", "export_id", strings.TrimSpace(req.ExportID), "equipment", len(doc.Data.Equipment),
		"loans", len(doc.Data.Loans), "users_matched", res.Matched, "users_created", res.Created)
	writeJSON(w, http.StatusOK, importResponse{Contract: 1, App: suiteApp, Imported: doc.Data.Counts(),
		Users: importUsers{Matched: res.Matched, Created: res.Created}})
}
