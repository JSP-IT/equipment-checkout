package domain

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Condition is the physical condition of an item, recorded when it is added, edited or returned.
type Condition string

const (
	ConditionNew     Condition = "new"
	ConditionGood    Condition = "good"
	ConditionFair    Condition = "fair"
	ConditionPoor    Condition = "poor"
	ConditionDamaged Condition = "damaged"
)

// Conditions lists the conditions from the best to the worst.
var Conditions = []Condition{ConditionNew, ConditionGood, ConditionFair, ConditionPoor, ConditionDamaged}

// Valid reports whether c is a known condition.
func (c Condition) Valid() bool {
	for _, k := range Conditions {
		if c == k {
			return true
		}
	}
	return false
}

// Status is whether an item is in use. Whether it is on loan follows from its loans.
type Status string

const (
	StatusActive      Status = "active"      // can be lent
	StatusMaintenance Status = "maintenance" // temporarily out of use, for example being repaired
	StatusRetired     Status = "retired"     // no longer lent; kept for its history
)

// Statuses lists the statuses.
var Statuses = []Status{StatusActive, StatusMaintenance, StatusRetired}

// Valid reports whether s is a known status.
func (s Status) Valid() bool {
	return s == StatusActive || s == StatusMaintenance || s == StatusRetired
}

// Availability is what the availability dashboard shows for an item.
type Availability string

const (
	Available            Availability = "available"
	AvailabilityOnLoan   Availability = "on_loan"
	AvailabilityInRepair Availability = "maintenance"
	AvailabilityRetired  Availability = "retired"
)

// Availabilities lists the availabilities in the order of the filters.
var Availabilities = []Availability{Available, AvailabilityOnLoan, AvailabilityInRepair, AvailabilityRetired}

// AvailabilityOf returns an item's availability: retired and maintenance win over an open loan (an item can be
// put in maintenance while it is still out, for example when it was reported broken).
func AvailabilityOf(s Status, onLoan bool) Availability {
	switch {
	case s == StatusRetired:
		return AvailabilityRetired
	case s == StatusMaintenance:
		return AvailabilityInRepair
	case onLoan:
		return AvailabilityOnLoan
	default:
		return Available
	}
}

// CanLend reports whether an item with status s can be checked out (when it is not on loan already).
func CanLend(s Status) bool { return s == StatusActive }

// ProblemKind is what is wrong with an item in a problem report.
type ProblemKind string

const (
	ProblemBroken  ProblemKind = "broken"
	ProblemMissing ProblemKind = "missing"
)

// ProblemKinds lists the kinds of problems.
var ProblemKinds = []ProblemKind{ProblemBroken, ProblemMissing}

// Valid reports whether k is a known kind of problem.
func (k ProblemKind) Valid() bool { return k == ProblemBroken || k == ProblemMissing }

// MaxProblemNote is the longest note of a problem report, in characters.
const MaxProblemNote = 1000

// ServiceKind names a date in an item's care: the next inspection, the next calibration or the end of the
// warranty.
type ServiceKind string

const (
	ServiceInspection  ServiceKind = "inspection"
	ServiceCalibration ServiceKind = "calibration"
	ServiceWarranty    ServiceKind = "warranty"
)

// ServiceDate is one of an item's care dates.
type ServiceDate struct {
	Kind ServiceKind
	Date Date
}

// ServiceSoonDays is how many days ahead a care date is shown as coming up.
const ServiceSoonDays = 30

// ServiceState tells whether a care date has passed ("overdue"), is today or within ServiceSoonDays ("soon"), or
// is later ("later").
func ServiceState(d, today Date) string {
	switch {
	case d.Before(today):
		return "overdue"
	case !d.After(today.AddDays(ServiceSoonDays)):
		return "soon"
	default:
		return "later"
	}
}

// Text length limits, in characters.
const (
	MaxAssetTag = 40
	MaxName     = 200
	MaxShort    = 200
	MaxNotes    = 2000
)

// TooLong reports whether s has more than n characters.
func TooLong(s string, n int) bool { return utf8.RuneCountInString(s) > n }

// HasControl reports control characters, other than line breaks and tabs when multiline.
func HasControl(s string, multiline bool) bool {
	for _, r := range s {
		if unicode.IsControl(r) && !(multiline && (r == '\n' || r == '\r' || r == '\t')) {
			return true
		}
	}
	return false
}

// ValidAssetTag checks an asset tag: 1 to MaxAssetTag letters, digits and the characters - _ . / # without
// spaces at the ends, so that it prints on a label and can be typed or scanned.
func ValidAssetTag(s string) bool {
	if s == "" || TooLong(s, MaxAssetTag) || strings.TrimSpace(s) != s {
		return false
	}
	for _, r := range s {
		if !(unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("-_./# ", r)) {
			return false
		}
	}
	return true
}
