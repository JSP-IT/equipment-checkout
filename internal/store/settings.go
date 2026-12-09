package store

import (
	"context"
	"strconv"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
)

// Settings keys.
const (
	settingOrgName         = "org_name"
	settingLoanDays        = "default_loan_days"
	settingReminderBefore  = "reminder_before"
	settingReminderOverdue = "reminder_overdue"
	settingRemindBorrowers = "remind_borrowers"
	settingRemindStaff     = "remind_staff"
	settingInstallationID  = "installation_id"
	settingImportedFrom    = "suite_imported_from" // the exportId of the last suite import
)

// Lending holds the organization's lending settings.
type Lending struct {
	OrgName         string
	DefaultLoanDays int
	ReminderBefore  []int // days before the due date (0: the due date)
	ReminderOverdue []int // days after it
	RemindBorrowers bool  // email borrowers who have an address
	RemindStaff     bool  // email the user who checked the item out
}

// DefaultLending is what a new register starts with: a two-week loan, a reminder the day before the due date and
// reminders one and seven days after it, to the borrower and to whoever lent the item.
var DefaultLending = Lending{DefaultLoanDays: domain.DefaultLoanDays, ReminderBefore: []int{1}, ReminderOverdue: []int{1, 7},
	RemindBorrowers: true, RemindStaff: true}

// Lending returns the lending settings.
func (s *Store) Lending(ctx context.Context) Lending {
	l := DefaultLending
	l.OrgName = s.Setting(ctx, settingOrgName, "")
	if n, err := strconv.Atoi(s.Setting(ctx, settingLoanDays, "")); err == nil && n >= 1 && n <= domain.MaxLoanDays {
		l.DefaultLoanDays = n
	}
	if d, err := domain.ParseDays(s.Setting(ctx, settingReminderBefore, domain.FormatDays(l.ReminderBefore)), domain.MaxReminderBefore); err == nil {
		l.ReminderBefore = d
	}
	if d, err := domain.ParseDays(s.Setting(ctx, settingReminderOverdue, domain.FormatDays(l.ReminderOverdue)), domain.MaxReminderOverdue); err == nil {
		l.ReminderOverdue = d
	}
	l.RemindBorrowers = s.Setting(ctx, settingRemindBorrowers, "1") == "1"
	l.RemindStaff = s.Setting(ctx, settingRemindStaff, "1") == "1"
	return l
}

func flag(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// SaveLending stores the lending settings. The caller has validated them.
func (s *Store) SaveLending(ctx context.Context, l Lending) error {
	for k, v := range map[string]string{settingOrgName: l.OrgName, settingLoanDays: strconv.Itoa(l.DefaultLoanDays),
		settingReminderBefore: domain.FormatDays(l.ReminderBefore), settingReminderOverdue: domain.FormatDays(l.ReminderOverdue),
		settingRemindBorrowers: flag(l.RemindBorrowers), settingRemindStaff: flag(l.RemindStaff)} {
		if err := s.SetSetting(ctx, k, v); err != nil {
			return err
		}
	}
	return nil
}

// InstallationID returns the random ID of this installation, made on first use. Webhook events name it in
// their source.
func (s *Store) InstallationID(ctx context.Context) (string, error) {
	if id := s.Setting(ctx, settingInstallationID, ""); id != "" {
		return id, nil
	}
	_, err := s.db.ExecContext(ctx, "INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT (key) DO NOTHING",
		settingInstallationID, NewID())
	if err != nil {
		return "", err
	}
	return s.Setting(ctx, settingInstallationID, ""), nil
}

// LoanDaysFor returns the loan period of an item: its category's, or the default.
func (l Lending) LoanDaysFor(e Equipment) int {
	if e.LoanDays > 0 {
		return e.LoanDays
	}
	return l.DefaultLoanDays
}
