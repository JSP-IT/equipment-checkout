package reminders

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/i18n"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

// Scheduler finds the due-date reminders that are due and sends them.
type Scheduler struct {
	Store       *store.Store
	Mailer      Mailer
	Location    *time.Location
	BaseURL     string // for links in the staff emails; empty for none
	DefaultLang string // language of the emails to borrowers
	Logger      *slog.Logger
	Now         func() time.Time
}

// Result counts what one run did.
type Result struct {
	Sent    int // emails sent
	Failed  int // emails that failed (retried later)
	Items   int // reminders included in the sent emails
	Skipped int // loans with a due reminder but no recipient
}

type item struct {
	loan       store.Loan
	step       int
	deliveryID int64
	borrower   bool // the email goes to the borrower, not to staff
}

// Run sends every reminder that is due now. Each reminder step goes once to each recipient for each due date,
// however often Run is called: reminders are claimed in the delivery log before sending, and extending a loan
// starts its reminders again for the new due date. Reminders for one recipient are combined into one email.
//
// Recipients follow the lending settings: the borrower, when they have an email address and borrowers are
// reminded, and the user who checked the item out, when staff are reminded. An overdue loan with neither goes
// to the administrators, so that it is not forgotten.
func (s *Scheduler) Run(ctx context.Context) (Result, error) {
	var res Result
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	today := domain.DateOf(now(), s.Location)
	settings := s.Store.Lending(ctx)
	steps := domain.ReminderSteps(settings.ReminderBefore, settings.ReminderOverdue)
	targets, err := s.Store.ReminderTargets(ctx)
	if err != nil {
		return res, err
	}
	admins, err := s.Store.AdminAddresses(ctx)
	if err != nil {
		return res, err
	}
	type recipient struct {
		lang     string
		borrower bool
	}
	byRecipient := map[string][]item{}
	about := map[string]recipient{}
	for _, t := range targets {
		step, due := domain.DueStep(t.Loan.DueDate, steps, today)
		if !due {
			continue
		}
		var to []string
		add := func(addr, lang string, borrower bool) {
			addr = strings.TrimSpace(addr)
			if !ValidAddress(addr) {
				return
			}
			for _, o := range to {
				if strings.EqualFold(o, addr) {
					return
				}
			}
			to = append(to, addr)
			if _, ok := about[strings.ToLower(addr)]; !ok {
				about[strings.ToLower(addr)] = recipient{lang: lang, borrower: borrower}
			}
		}
		if settings.RemindBorrowers && t.Loan.BorrowerEmail != "" {
			add(t.Loan.BorrowerEmail, s.DefaultLang, true)
		}
		if settings.RemindStaff && t.StaffEmail != "" {
			add(t.StaffEmail, t.StaffLang, false)
		}
		if len(to) == 0 && step < 0 {
			addrs := make([]string, 0, len(admins))
			for a := range admins {
				addrs = append(addrs, a)
			}
			slices.Sort(addrs)
			for _, a := range addrs {
				add(a, admins[a], false)
			}
		}
		if len(to) == 0 {
			res.Skipped++
			continue
		}
		for _, addr := range to {
			id, claimed, err := s.Store.ClaimDelivery(ctx, t.Loan.ID, t.Loan.DueDate, step, addr)
			if err != nil {
				return res, err
			}
			if claimed {
				key := strings.ToLower(addr)
				byRecipient[addr] = append(byRecipient[addr], item{loan: t.Loan, step: step, deliveryID: id, borrower: about[key].borrower})
			}
		}
	}
	recipients := make([]string, 0, len(byRecipient))
	for to := range byRecipient {
		recipients = append(recipients, to)
	}
	slices.Sort(recipients)
	for _, to := range recipients {
		items := byRecipient[to]
		info := about[strings.ToLower(to)]
		msg := compose(i18n.For(info.lang), to, items, today, s.BaseURL, settings.OrgName, info.borrower)
		sendErr := s.Mailer.Send(ctx, msg)
		for _, it := range items {
			if err := s.Store.FinishDelivery(ctx, it.deliveryID, sendErr); err != nil {
				return res, err
			}
		}
		if sendErr != nil {
			res.Failed++
			// The address is personal data: the log names only the failure.
			s.log().Warn("reminder email failed; it will be retried", "error", sendErr)
			continue
		}
		res.Sent++
		res.Items += len(items)
	}
	return res, nil
}

// compose writes the reminder email for one recipient. Borrowers get a short note about their own loans without
// links into the register; staff get each loan with the borrower's name and a link.
func compose(l i18n.Localizer, to string, items []item, today domain.Date, baseURL, org string, borrower bool) Message {
	slices.SortFunc(items, func(a, b item) int { return a.loan.DueDate.Time().Compare(b.loan.DueDate.Time()) })
	var subject string
	if len(items) == 1 {
		ln := items[0].loan
		left := today.DaysUntil(ln.DueDate)
		if left < 0 {
			subject = l.T("mail.subject.overdue", ln.EquipmentName)
		} else {
			subject = l.T("mail.subject.one", ln.EquipmentName, l.DueIn(left))
		}
	} else {
		subject = l.T("mail.subject.many", len(items))
	}
	var b strings.Builder
	if borrower {
		b.WriteString(l.T("mail.intro.borrower") + "\n\n")
	} else {
		b.WriteString(l.T("mail.intro.staff") + "\n\n")
	}
	for _, it := range items {
		ln := it.loan
		fmt.Fprintf(&b, "- %s (%s)\n", ln.EquipmentName, ln.AssetTag)
		if !borrower {
			fmt.Fprintf(&b, "  %s: %s\n", l.T("field.borrower"), ln.BorrowerName)
		}
		fmt.Fprintf(&b, "  %s: %s (%s)\n", l.T("field.due_date"), l.Date(ln.DueDate), l.DueIn(today.DaysUntil(ln.DueDate)))
		if !borrower && baseURL != "" {
			fmt.Fprintf(&b, "  %s/loans/%s\n", strings.TrimRight(baseURL, "/"), ln.ID)
		}
		b.WriteString("\n")
	}
	if borrower {
		b.WriteString(l.T("mail.return.borrower") + "\n\n")
	} else {
		b.WriteString(l.T("mail.return.staff") + "\n\n")
	}
	footer := l.T("mail.footer")
	if org != "" {
		footer = org + " · " + footer
	}
	b.WriteString("-- \n" + footer + "\n")
	return Message{To: to, Subject: subject, Text: b.String()}
}

// Loop runs the scheduler at start and then every interval until ctx ends.
func (s *Scheduler) Loop(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		res, err := s.Run(ctx)
		if err != nil {
			s.log().Error("reminder run failed", "error", err)
		} else if res.Sent+res.Failed+res.Skipped > 0 {
			s.log().Info("reminders", "sent", res.Sent, "items", res.Items, "failed", res.Failed, "without_recipient", res.Skipped)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Scheduler) log() *slog.Logger {
	if s.Logger != nil {
		return s.Logger
	}
	return slog.Default()
}
