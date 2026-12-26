package web

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/i18n"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

// --- notifications for the JSP-IT Business Suite dashboard's bell (integration contract 1) ---

type notificationKind struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type notificationItem struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Severity string `json:"severity"`
	Title    string `json:"title"`
	Detail   string `json:"detail,omitempty"`
	Time     string `json:"time"`
	URL      string `json:"url,omitempty"`
}

type notificationsResponse struct {
	Contract int                `json:"contract"`
	App      string             `json:"app"`
	Kinds    []notificationKind `json:"kinds"`
	Items    []notificationItem `json:"items"`
}

// The kinds of notifications.
const (
	kindLoanDueSoon = "loan_due_soon" // a loan of the person is due within domain.DueSoonDays
	kindLoanOverdue = "loan_overdue"  // a loan of the person is late
	kindCareDue     = "care_due"      // an inspection, calibration or warranty end is near or has passed (administrators)
	kindItemMissing = "item_missing"  // an item is marked missing (administrators)
)

// Limits of the notifications.
const (
	maxNotifications    = 100
	notificationsWindow = 30 * 24 * time.Hour // the default of since
)

// suiteNotifications answers the dashboard's bell with the person's notifications since the given time (by
// default 30 days back), the newest first:
//
//   - loan_due_soon (warning): an open loan of the person is due within two days (the "due soon" and "due today"
//     states of the register). A loan of the person is one they recorded the checkout of, or one whose borrower has
//     the person's email address. The time is the start of the day it became due soon (two days before the due
//     date, or the day of the checkout when that is later). ID due_soon:<loan>.
//   - loan_overdue (danger): such a loan is late; the time is the start of the day after the due date, and the due
//     soon notification of the loan goes away. ID overdue:<loan>.
//   - care_due, for administrators only: an item that is not retired has an inspection, calibration or warranty
//     end within 30 days (warning, from the start of the day 30 days before the date), or its inspection or
//     calibration date has passed (danger, from the start of the day after). The IDs are those of the agenda:
//     inspection:<item>, calibration:<item> and warranty:<item>.
//   - item_missing (danger), for administrators only: an item that is not retired is marked missing, by an
//     inventory count that did not find it or by a missing report. The time is when it was reported; the
//     notification goes away when the item is found, returned or checked out, or the report is resolved. ID
//     missing:<report>.
//
// Day starts are in the register's time zone. The suite shows the notifications of every app in one list, so these
// IDs are only unique within the register's notifications.
func (s *Server) suiteNotifications(w http.ResponseWriter, r *http.Request) {
	user, l, ok := s.suiteUser(w, r)
	if !ok {
		return
	}
	now := s.Now()
	since := now.Add(-notificationsWindow)
	if v := r.URL.Query().Get("since"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_since", "message": l.T("notify.invalid_since")})
			return
		}
		since = t
	}
	items, err := s.notificationItems(r.Context(), user, l, since, now)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	kinds := []notificationKind{
		{ID: kindLoanDueSoon, Label: l.T("notify.kind.loan_due_soon")},
		{ID: kindLoanOverdue, Label: l.T("notify.kind.loan_overdue")},
	}
	if user.Role == store.RoleAdmin {
		kinds = append(kinds, notificationKind{ID: kindCareDue, Label: l.T("dashboard.care")},
			notificationKind{ID: kindItemMissing, Label: l.T("notify.kind.item_missing")})
	}
	writeJSON(w, http.StatusOK, notificationsResponse{Contract: 1, App: suiteApp, Kinds: kinds, Items: items})
}

type timedNotification struct {
	notificationItem
	at time.Time
}

// ownLoan tells whether a loan is the person's: they recorded its checkout, or the borrower has their address. The
// dashboard's bell and "Only my tasks" follow it.
func ownLoan(user store.User, ln store.Loan) bool {
	if ln.CheckedOutByID != 0 && ln.CheckedOutByID == user.ID {
		return true
	}
	email := strings.TrimSpace(user.Email)
	return email != "" && strings.EqualFold(strings.TrimSpace(ln.BorrowerEmail), email)
}

func (s *Server) notificationItems(ctx context.Context, user store.User, l i18n.Localizer, since, now time.Time) ([]notificationItem, error) {
	loc := s.cfg.Location
	today := domain.DateOf(now, loc)
	var out []timedNotification
	add := func(at time.Time, it notificationItem) {
		if at.Before(since) || at.After(now) {
			return
		}
		it.Time = at.In(loc).Format(time.RFC3339)
		it.Title, it.Detail = clip(it.Title, maxFeedTitle), clip(it.Detail, maxFeedDetail)
		out = append(out, timedNotification{notificationItem: it, at: at})
	}

	loans, err := s.store.ListLoans(ctx, store.LoanFilter{OpenOnly: true, Today: today, DueTo: today.AddDays(domain.DueSoonDays)})
	if err != nil {
		return nil, err
	}
	for _, ln := range loans {
		if !ownLoan(user, ln) {
			continue
		}
		what := ln.AssetTag + " " + ln.EquipmentName
		detail := l.T("feed.checked_out_detail", ln.BorrowerName, l.Date(ln.DueDate))
		url := s.suiteURL("/loans/" + ln.ID)
		if ln.DueDate.Before(today) {
			add(dayStart(ln.DueDate.AddDays(1), loc), notificationItem{ID: "overdue:" + ln.ID, Kind: kindLoanOverdue,
				Severity: "danger", Title: l.T("notify.overdue", what), Detail: detail, URL: url})
			continue
		}
		start := dayStart(ln.DueDate.AddDays(-domain.DueSoonDays), loc)
		if lent := dayStart(domain.DateOf(ln.CheckedOutAt, loc), loc); lent.After(start) {
			start = lent
		}
		add(start, notificationItem{ID: "due_soon:" + ln.ID, Kind: kindLoanDueSoon, Severity: "warning",
			Title: l.T("notify.due_soon", what), Detail: detail, URL: url})
	}

	if user.Role == store.RoleAdmin {
		items, err := s.store.ServiceDue(ctx, domain.Date{}, today.AddDays(domain.ServiceSoonDays))
		if err != nil {
			return nil, err
		}
		for _, e := range items {
			what := e.AssetTag + " " + e.Name
			url := s.suiteURL("/equipment/" + e.ID)
			for _, sd := range e.ServiceDates() {
				if sd.Date.After(today.AddDays(domain.ServiceSoonDays)) {
					continue
				}
				detail := l.Date(sd.Date)
				if e.Location != "" {
					detail += ", " + l.T("field.location") + ": " + e.Location
				}
				it := notificationItem{ID: string(sd.Kind) + ":" + e.ID, Kind: kindCareDue, Severity: "warning",
					Title: l.T("feed."+string(sd.Kind), what), Detail: detail, URL: url}
				at := dayStart(sd.Date.AddDays(-domain.ServiceSoonDays), loc)
				// A passed inspection or calibration needs attention again; an ended warranty does not.
				if sd.Date.Before(today) && sd.Kind != domain.ServiceWarranty {
					it.Severity, it.Title = "danger", l.T("notify."+string(sd.Kind)+"_overdue", what)
					at = dayStart(sd.Date.AddDays(1), loc)
				}
				add(at, it)
			}
		}
		missing, err := s.store.OpenMissing(ctx)
		if err != nil {
			return nil, err
		}
		for _, p := range missing {
			detail := ""
			if p.Location != "" {
				detail = l.T("field.location") + ": " + p.Location
			}
			add(p.ReportedAt, notificationItem{ID: "missing:" + p.ID, Kind: kindItemMissing, Severity: "danger",
				Title: l.T("notify.missing", p.AssetTag+" "+p.EquipmentName), Detail: detail, URL: s.suiteURL("/equipment/" + p.EquipmentID)})
		}
	}

	slices.SortFunc(out, func(a, b timedNotification) int { return cmp.Or(b.at.Compare(a.at), strings.Compare(a.ID, b.ID)) })
	if len(out) > maxNotifications {
		out = out[:maxNotifications]
	}
	items := make([]notificationItem, len(out))
	for i, it := range out {
		items[i] = it.notificationItem
	}
	return items, nil
}

// --- the suite bar in the register's pages: the bell and the administrators' messages ---

// suiteBarGet answers the page's script with the person's suite bar (the dashboard's answer, checked), or 204
// when there is none: no suite bar configured, not signed in, no stored token, or the dashboard refused, did not
// answer within 3 seconds or answered something invalid. The suite's language, when it is another one than the person's
// here, is saved like a choice under Account: the next page is in it, and the script loads an untouched page again.
func (s *Server) suiteBarGet(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	sess, ok := sessionOf(r)
	if s.bar == nil || !ok {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	l := i18n.For(sess.User.Language)
	// The answer is cached for the next page even when this page has gone away in the meantime.
	bar := s.bar.Bar(context.WithoutCancel(r.Context()), sess.TokenHash, l.Lang, func(n int) string { return l.N("bar.unread", n) })
	if bar == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if bar.Language != "" && bar.Language != sess.User.Language {
		if err := s.store.SetLanguage(context.WithoutCancel(r.Context()), sess.User.ID, bar.Language); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, bar)
}

// suiteBarDismiss forwards the dismissal of a message to the dashboard. It answers 204 also when that fails: the
// banner goes away for this page anyway. The CSRF check has already passed.
func (s *Server) suiteBarDismiss(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	sess, ok := sessionOf(r)
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if s.bar != nil && ok && err == nil && id > 0 {
		s.bar.Dismiss(context.WithoutCancel(r.Context()), sess.TokenHash, i18n.For(sess.User.Language).Lang, id)
	}
	w.WriteHeader(http.StatusNoContent)
}
