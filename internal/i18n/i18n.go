// Package i18n translates the interface, the CSV files and the emails into English and Finnish and formats dates
// and day counts for each language.
package i18n

import (
	"fmt"
	"strings"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
)

// Languages lists the supported language codes.
var Languages = []string{"en", "fi"}

// Supported reports whether lang is a supported language code.
func Supported(lang string) bool { return lang == "en" || lang == "fi" }

// Localizer translates for one language.
type Localizer struct {
	Lang string
}

// For returns the localizer of lang, falling back to English.
func For(lang string) Localizer {
	if !Supported(lang) {
		lang = "en"
	}
	return Localizer{Lang: lang}
}

func (l Localizer) messages() map[string]string {
	if l.Lang == "fi" {
		return fi
	}
	return en
}

// T returns the message for key, formatted with args like fmt.Sprintf. A missing key returns the key itself, so
// it shows up in testing (and a test checks that every key used exists in both languages).
func (l Localizer) T(key string, args ...any) string {
	msg, ok := l.messages()[key]
	if !ok {
		msg, ok = en[key]
		if !ok {
			return key
		}
	}
	if len(args) == 0 {
		return msg
	}
	return fmt.Sprintf(msg, args...)
}

// N picks the singular (key + ".one") or plural (key + ".other") form for n and formats it with n.
func (l Localizer) N(key string, n int) string {
	if n == 1 || n == -1 {
		return l.T(key+".one", n)
	}
	return l.T(key+".other", n)
}

var monthsEN = []string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"}

// Date formats a date: 31.12.2026 in Finnish, 31 Dec 2026 in English. The zero date gives "–".
func (l Localizer) Date(d domain.Date) string {
	if d.IsZero() {
		return "–"
	}
	if l.Lang == "fi" {
		return fmt.Sprintf("%d.%d.%d", d.Day(), int(d.Month()), d.Year())
	}
	return fmt.Sprintf("%d %s %d", d.Day(), monthsEN[d.Month()-1], d.Year())
}

// DateTime formats an instant in loc.
func (l Localizer) DateTime(t time.Time, loc *time.Location) string {
	if t.IsZero() {
		return "–"
	}
	t = t.In(loc)
	if l.Lang == "fi" {
		return fmt.Sprintf("%d.%d.%d klo %s", t.Day(), int(t.Month()), t.Year(), t.Format("15.04"))
	}
	return fmt.Sprintf("%d %s %d %s", t.Day(), monthsEN[t.Month()-1], t.Year(), t.Format("15:04"))
}

// DueIn describes the days to a due date: "due today", "due in 5 days", "3 days overdue".
func (l Localizer) DueIn(n int) string {
	switch {
	case n == 0:
		return l.T("due.today")
	case n == 1:
		return l.T("due.tomorrow")
	case n == -1:
		return l.T("due.overdue_one")
	case n > 0:
		return l.T("due.in", n)
	default:
		return l.T("due.overdue", -n)
	}
}

// DueText describes a loan's due date on today: "due in 5 days", "returned".
func (l Localizer) DueText(due domain.Date, returned bool, today domain.Date) string {
	if returned {
		return l.T("state.returned")
	}
	return l.DueIn(today.DaysUntil(due))
}

// State names a loan state.
func (l Localizer) State(s domain.LoanState) string { return l.T("state." + string(s)) }

// Availability names an availability.
func (l Localizer) Availability(a domain.Availability) string {
	return l.T("availability." + string(a))
}

// Condition names a condition.
func (l Localizer) Condition(c domain.Condition) string { return l.T("condition." + string(c)) }

// ItemStatus names an equipment status.
func (l Localizer) ItemStatus(s domain.Status) string { return l.T("itemstatus." + string(s)) }

// Role names a role.
func (l Localizer) Role(r string) string { return l.T("role." + r) }

// Step describes a reminder step: "2 days before", "on the due date", "7 days overdue".
func (l Localizer) Step(step int) string {
	switch {
	case step == 0:
		return l.T("step.day")
	case step > 0:
		return l.T("step.before", step)
	default:
		return l.T("step.overdue", -step)
	}
}

// LoanDays describes a loan period: "14 days".
func (l Localizer) LoanDays(n int) string { return l.N("loan_days", n) }

// Pick chooses a supported language from an Accept-Language header, or def.
func Pick(acceptLanguage, def string) string {
	for _, part := range strings.Split(acceptLanguage, ",") {
		tag := strings.ToLower(strings.TrimSpace(strings.SplitN(part, ";", 2)[0]))
		base := strings.SplitN(tag, "-", 2)[0]
		if Supported(base) {
			return base
		}
	}
	if Supported(def) {
		return def
	}
	return "en"
}

// Keys returns the message keys of a language, for tests.
func Keys(lang string) map[string]string {
	if lang == "fi" {
		return fi
	}
	return en
}
