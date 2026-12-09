package domain

import (
	"errors"
	"slices"
	"strconv"
	"strings"
)

// Loan periods, in days.
const (
	DefaultLoanDays = 14
	MaxLoanDays     = 365
	// DueSoonDays is how many days before the due date a loan counts as due soon.
	DueSoonDays = 2
)

// LoanState is where a loan stands on a given day.
type LoanState string

const (
	LoanOpen     LoanState = "open"      // on loan, due later
	LoanDueSoon  LoanState = "due_soon"  // due within DueSoonDays (not today)
	LoanDueToday LoanState = "due_today" // due today
	LoanOverdue  LoanState = "overdue"   // the due date has passed
	LoanReturned LoanState = "returned"  // returned
)

// LoanStates lists the states in the order of the filters.
var LoanStates = []LoanState{LoanOverdue, LoanDueToday, LoanDueSoon, LoanOpen, LoanReturned}

// StateOf returns the state of a loan due on due, on today. A loan is due through its due date: it is overdue
// from the next day on.
func StateOf(due Date, returned bool, today Date) LoanState {
	switch left := today.DaysUntil(due); {
	case returned:
		return LoanReturned
	case left < 0:
		return LoanOverdue
	case left == 0:
		return LoanDueToday
	case left <= DueSoonDays:
		return LoanDueSoon
	default:
		return LoanOpen
	}
}

// DaysOverdue returns how many days a loan due on due is overdue on today, 0 when it is not.
func DaysOverdue(due, today Date) int {
	if n := due.DaysUntil(today); n > 0 {
		return n
	}
	return 0
}

// DueDate returns the due date of a loan of days days that starts on start: start + days.
func DueDate(start Date, days int) Date { return start.AddDays(days) }

// ErrDueDate is returned by CheckDueDate.
var ErrDueDate = errors.New("the due date must be today or later, and at most a year away")

// CheckDueDate checks a due date for a loan that starts today: from today to MaxLoanDays ahead.
func CheckDueDate(due, today Date) error {
	if due.IsZero() || due.Before(today) || today.DaysUntil(due) > MaxLoanDays {
		return ErrDueDate
	}
	return nil
}

// Reminder steps are days relative to a loan's due date: a positive step is that many days before it, 0 the due
// date itself and a negative step that many days after it (an overdue reminder).

// Limits of reminder steps.
const (
	MaxReminderSteps   = 8
	MaxReminderBefore  = 30
	MaxReminderOverdue = 365
)

// ErrReminderDays is returned for a bad list of reminder days.
var ErrReminderDays = errors.New("reminder days must be whole numbers, each once")

// ParseDays reads a list of whole numbers from 0 to max separated by commas, semicolons or spaces, such as
// "1, 7, 14". An empty string gives an empty list. The result is sorted and has each number once.
func ParseDays(s string, max int) ([]int, error) {
	fields := strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\t' })
	out := []int{}
	for _, f := range fields {
		n, err := strconv.Atoi(f)
		if err != nil || n < 0 || n > max {
			return nil, ErrReminderDays
		}
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	if len(out) > MaxReminderSteps {
		return nil, ErrReminderDays
	}
	slices.Sort(out)
	return out, nil
}

// FormatDays writes a list of days as "1, 7, 14".
func FormatDays(days []int) string {
	parts := make([]string, len(days))
	for i, d := range days {
		parts[i] = strconv.Itoa(d)
	}
	return strings.Join(parts, ", ")
}

// ReminderSteps combines the days before the due date and the days after it into steps.
func ReminderSteps(before, overdue []int) []int {
	steps := make([]int, 0, len(before)+len(overdue))
	steps = append(steps, before...)
	for _, d := range overdue {
		if d > 0 {
			steps = append(steps, -d)
		}
	}
	return steps
}

// DueStep returns the reminder step that is due on today for an open loan due on due, and false when none is.
//
// Each step falls on a day (due minus the step). The due step is the one whose day came last, up to today: with
// the steps 1 (the day before), -1 and -7 (one and seven days overdue) and the loan four days overdue, the -1
// step is due. A step is sent once per due date (the delivery log makes sure of it), so the next reminder comes
// when the -7 step's day arrives. If the server was off on a step's day, the step is sent on its next run. Steps
// before or on the due date are no longer due after it.
func DueStep(due Date, steps []int, today Date) (int, bool) {
	if due.IsZero() {
		return 0, false
	}
	overdue := today.After(due)
	best, found := 0, false
	for _, s := range steps {
		day := due.AddDays(-s)
		if day.After(today) || (s >= 0 && overdue) {
			continue
		}
		if !found || day.After(due.AddDays(-best)) {
			best, found = s, true
		}
	}
	return best, found
}
