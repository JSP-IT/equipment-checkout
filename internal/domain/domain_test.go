package domain

import (
	"slices"
	"testing"
	"time"
)

func TestStateOf(t *testing.T) {
	due := MustDate("2026-12-10")
	cases := []struct {
		today    string
		returned bool
		want     LoanState
	}{
		{"2026-12-01", false, LoanOpen},
		{"2026-12-07", false, LoanOpen},
		{"2026-12-08", false, LoanDueSoon},
		{"2026-12-09", false, LoanDueSoon},
		{"2026-12-10", false, LoanDueToday},
		{"2026-12-11", false, LoanOverdue},
		{"2027-01-11", false, LoanOverdue},
		{"2026-12-11", true, LoanReturned},
	}
	for _, c := range cases {
		if got := StateOf(due, c.returned, MustDate(c.today)); got != c.want {
			t.Errorf("due %s on %s (returned %v): %s, want %s", due, c.today, c.returned, got, c.want)
		}
	}
}

func TestDaysOverdueAcrossMonthsAndYears(t *testing.T) {
	cases := []struct {
		due, today string
		want       int
	}{
		{"2026-12-10", "2026-12-10", 0},
		{"2026-12-10", "2026-12-09", 0},
		{"2026-12-10", "2026-12-11", 1},
		{"2026-01-31", "2026-03-01", 29},  // February 2026 has 28 days
		{"2028-02-28", "2028-03-01", 2},   // a leap year
		{"2026-12-31", "2027-01-01", 1},   // over the new year
		{"2026-03-28", "2026-03-30", 2},   // over the start of summer time in Europe
		{"2026-10-24", "2026-10-26", 2},   // over its end
		{"2025-12-09", "2026-12-09", 365}, // a year
	}
	for _, c := range cases {
		if got := DaysOverdue(MustDate(c.due), MustDate(c.today)); got != c.want {
			t.Errorf("due %s, today %s: %d, want %d", c.due, c.today, got, c.want)
		}
	}
}

func TestDateOfUsesTheTimeZone(t *testing.T) {
	helsinki, err := time.LoadLocation("Europe/Helsinki")
	if err != nil {
		t.Fatal(err)
	}
	// 23.30 UTC on 9 December is already 10 December in Helsinki: a loan due on the 9th is overdue there.
	instant := time.Date(2026, 12, 9, 23, 30, 0, 0, time.UTC)
	if DateOf(instant, time.UTC) != MustDate("2026-12-09") || DateOf(instant, helsinki) != MustDate("2026-12-10") {
		t.Fatal("DateOf")
	}
	due := MustDate("2026-12-09")
	if StateOf(due, false, DateOf(instant, time.UTC)) != LoanDueToday || StateOf(due, false, DateOf(instant, helsinki)) != LoanOverdue {
		t.Error("overdue depends on the time zone's date")
	}
}

func TestCheckDueDate(t *testing.T) {
	today := MustDate("2026-12-09")
	for due, ok := range map[string]bool{"2026-12-09": true, "2026-12-23": true, "2027-12-09": true, "2027-12-10": false,
		"2026-12-08": false, "": false} {
		d, _ := ParseDate(due)
		if got := CheckDueDate(d, today) == nil; got != ok {
			t.Errorf("%q: %v", due, got)
		}
	}
	if DueDate(MustDate("2026-12-20"), 14) != MustDate("2027-01-03") {
		t.Error("DueDate")
	}
}

func TestParseDays(t *testing.T) {
	days, err := ParseDays("7; 1, 1 14", 30)
	if err != nil || !slices.Equal(days, []int{1, 7, 14}) {
		t.Fatalf("%v %v", days, err)
	}
	if FormatDays(days) != "1, 7, 14" {
		t.Error("FormatDays")
	}
	if d, err := ParseDays("", 30); err != nil || len(d) != 0 {
		t.Error("empty")
	}
	for _, bad := range []string{"x", "-1", "31", "1,2,3,4,5,6,7,8,9", "1.5"} {
		if _, err := ParseDays(bad, 30); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestDueStep(t *testing.T) {
	due := MustDate("2026-12-10")
	steps := ReminderSteps([]int{2, 0}, []int{1, 7})
	cases := []struct {
		today string
		step  int
		ok    bool
	}{
		{"2026-12-07", 0, false}, // three days before: nothing yet
		{"2026-12-08", 2, true},  // two days before
		{"2026-12-09", 2, true},  // still the same step (sent once by the delivery log)
		{"2026-12-10", 0, true},  // the due date
		{"2026-12-11", -1, true}, // one day overdue
		{"2026-12-16", -1, true},
		{"2026-12-17", -7, true}, // seven days overdue
		{"2027-02-01", -7, true}, // the last step stays due; the delivery log sends it once
	}
	for _, c := range cases {
		step, ok := DueStep(due, steps, MustDate(c.today))
		if step != c.step || ok != c.ok {
			t.Errorf("%s: step %d %v, want %d %v", c.today, step, ok, c.step, c.ok)
		}
	}
	// Without overdue steps, nothing is due after the due date: a reminder before it would be wrong then.
	if _, ok := DueStep(due, []int{1}, MustDate("2026-12-12")); ok {
		t.Error("a before-step after the due date")
	}
	if _, ok := DueStep(Date{}, steps, due); ok {
		t.Error("no due date")
	}
}

func TestAvailability(t *testing.T) {
	cases := []struct {
		s      Status
		onLoan bool
		want   Availability
	}{
		{StatusActive, false, Available}, {StatusActive, true, AvailabilityOnLoan},
		{StatusMaintenance, true, AvailabilityInRepair}, {StatusRetired, false, AvailabilityRetired},
	}
	for _, c := range cases {
		if got := AvailabilityOf(c.s, c.onLoan); got != c.want {
			t.Errorf("%s %v: %s", c.s, c.onLoan, got)
		}
	}
	if !CanLend(StatusActive) || CanLend(StatusMaintenance) || CanLend(StatusRetired) {
		t.Error("CanLend")
	}
	if !ConditionGood.Valid() || Condition("broken").Valid() || !StatusRetired.Valid() || Status("x").Valid() {
		t.Error("Valid")
	}
}

func TestValidAssetTag(t *testing.T) {
	for tag, ok := range map[string]bool{"LAP-014": true, "AV/2026/3": true, "Kamera 2": true, "#12": true, "äö-1": true,
		"": false, " LAP": false, "LAP ": false, "a<b": false, "x\ny": false, "0123456789012345678901234567890123456789X": false} {
		if ValidAssetTag(tag) != ok {
			t.Errorf("%q: want %v", tag, ok)
		}
	}
}
