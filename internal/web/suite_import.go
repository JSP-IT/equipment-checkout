package web

import (
	"cmp"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/i18n"
	"github.com/JSP-IT/equipment-checkout/internal/reminders"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

// Limits of an import's URL rewrites.
const (
	maxURLRewrites = 100
	maxURL         = 500
)

// applyURLRewrites replaces a leading from with to in the external references of the equipment and the loans and
// in the sources of the problem reports, the stored values that may be addresses in other suite apps. The longest
// matching from wins; other text is left alone.
func applyURLRewrites(rewrites []urlRewrite, data *store.SuiteData) error {
	if len(rewrites) > maxURLRewrites {
		return fmt.Errorf("urlRewrites: at most %d", maxURLRewrites)
	}
	for i, rw := range rewrites {
		for _, v := range []string{rw.From, rw.To} {
			u, err := url.Parse(v)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || len(v) > maxURL {
				return fmt.Errorf("urlRewrites[%d]: from and to must be http or https addresses", i)
			}
		}
	}
	sorted := slices.Clone(rewrites)
	slices.SortStableFunc(sorted, func(a, b urlRewrite) int { return cmp.Compare(len(b.From), len(a.From)) })
	rewrite := func(s *string) {
		for _, rw := range sorted {
			if rest, ok := strings.CutPrefix(*s, rw.From); ok {
				*s = rw.To + rest
				return
			}
		}
	}
	for i := range data.Equipment {
		rewrite(&data.Equipment[i].ExternalRef)
	}
	for i := range data.Loans {
		rewrite(&data.Loans[i].ExternalRef)
	}
	for i := range data.Problems {
		rewrite(&data.Problems[i].SourceURL)
	}
	return nil
}

// asciiLower folds case like SQLite's NOCASE collation, which the register's unique names use.
func asciiLower(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, s)
}

// validateSuiteImport checks an export as the register's own forms check what people enter, and that every
// reference points to a record in the document. It returns the first problem found.
func validateSuiteImport(users []store.SuiteUser, data *store.SuiteData) error {
	refs := map[string]bool{}
	emails := map[string]bool{}
	for i, u := range users {
		at := fmt.Sprintf("users[%d]", i)
		switch {
		case u.Ref == "" || tooLong(u.Ref, 100) || hasControl(u.Ref, false):
			return fmt.Errorf("%s.ref: required, at most 100 characters", at)
		case refs[u.Ref]:
			return fmt.Errorf("%s.ref: duplicate %q", at, u.Ref)
		case !reminders.ValidAddress(strings.TrimSpace(u.Email)):
			return fmt.Errorf("%s.email: not a valid email address", at)
		case emails[asciiLower(strings.TrimSpace(u.Email))]:
			return fmt.Errorf("%s.email: duplicate %q", at, u.Email)
		case strings.TrimSpace(u.Name) == "" || tooLong(u.Name, 200) || hasControl(u.Name, false):
			return fmt.Errorf("%s.name: required, at most 200 characters", at)
		case u.Prefs.Language != "" && !i18n.Supported(u.Prefs.Language):
			return fmt.Errorf("%s.prefs.language: en or fi", at)
		}
		refs[u.Ref], emails[asciiLower(strings.TrimSpace(u.Email))] = true, true
	}
	userRef := func(at string, r *string) error {
		if r != nil && !refs[*r] {
			return fmt.Errorf("%s: unknown user ref %q", at, *r)
		}
		return nil
	}
	date := func(at, s string) (domain.Date, error) {
		d, err := domain.ParseDate(s)
		if err != nil || d.IsZero() {
			return d, fmt.Errorf("%s: a date YYYY-MM-DD is required", at)
		}
		return d, nil
	}
	timestamp := func(at, s string) error {
		if _, err := time.Parse(time.RFC3339, s); err != nil {
			return fmt.Errorf("%s: not an RFC 3339 time", at)
		}
		return nil
	}
	short := func(at, v string, n int) error {
		if tooLong(v, n) || hasControl(v, false) {
			return fmt.Errorf("%s: at most %d characters", at, n)
		}
		return nil
	}
	long := func(at, v string, n int) error {
		if tooLong(v, n) || hasControl(v, true) {
			return fmt.Errorf("%s: at most %d characters", at, n)
		}
		return nil
	}
	id := func(at, v string, seen map[string]bool) error {
		if !store.ValidID(v) {
			return fmt.Errorf("%s.id: must be a UUID in lower case", at)
		}
		if seen[v] {
			return fmt.Errorf("%s.id: duplicate %q", at, v)
		}
		return nil
	}

	st := data.Settings
	if err := short("data.settings.orgName", st.OrgName, 100); err != nil {
		return err
	}
	if st.DefaultLoanDays < 1 || st.DefaultLoanDays > domain.MaxLoanDays {
		return fmt.Errorf("data.settings.defaultLoanDays: between 1 and %d", domain.MaxLoanDays)
	}
	steps := func(at string, days []int, max int) error {
		if len(days) > domain.MaxReminderSteps {
			return fmt.Errorf("%s: at most %d", at, domain.MaxReminderSteps)
		}
		for j, n := range days {
			if n < 0 || n > max || slices.Contains(days[:j], n) {
				return fmt.Errorf("%s: days between 0 and %d, each once", at, max)
			}
		}
		return nil
	}
	if err := cmp.Or(steps("data.settings.reminderBefore", st.ReminderBefore, domain.MaxReminderBefore),
		steps("data.settings.reminderOverdue", st.ReminderOverdue, domain.MaxReminderOverdue)); err != nil {
		return err
	}
	if slices.Contains(st.ReminderOverdue, 0) {
		return fmt.Errorf("data.settings.reminderOverdue: days after the due date start from 1")
	}

	categories := map[string]bool{}
	names := map[string]bool{}
	for i, c := range data.Categories {
		at := fmt.Sprintf("data.categories[%d]", i)
		if err := id(at, c.ID, categories); err != nil {
			return err
		}
		switch {
		case strings.TrimSpace(c.Name) == "" || tooLong(c.Name, 100) || hasControl(c.Name, false):
			return fmt.Errorf("%s.name: required, at most 100 characters", at)
		case names[asciiLower(strings.TrimSpace(c.Name))]:
			return fmt.Errorf("%s.name: duplicate %q", at, c.Name)
		case c.LoanDays != nil && (*c.LoanDays < 1 || *c.LoanDays > domain.MaxLoanDays):
			return fmt.Errorf("%s.loanDays: null or between 1 and %d", at, domain.MaxLoanDays)
		}
		if err := long(at+".description", c.Description, 500); err != nil {
			return err
		}
		categories[c.ID], names[asciiLower(strings.TrimSpace(c.Name))] = true, true
	}

	equipment := map[string]bool{}
	tags := map[string]bool{}
	for i, e := range data.Equipment {
		at := fmt.Sprintf("data.equipment[%d]", i)
		if err := id(at, e.ID, equipment); err != nil {
			return err
		}
		switch {
		case !domain.ValidAssetTag(e.AssetTag):
			return fmt.Errorf("%s.assetTag: required, at most %d letters, digits and - _ . / # or spaces", at, domain.MaxAssetTag)
		case tags[asciiLower(e.AssetTag)]:
			return fmt.Errorf("%s.assetTag: duplicate %q", at, e.AssetTag)
		case strings.TrimSpace(e.Name) == "":
			return fmt.Errorf("%s.name: required", at)
		case e.CategoryID != nil && !categories[*e.CategoryID]:
			return fmt.Errorf("%s.categoryId: unknown category %q", at, *e.CategoryID)
		case !domain.Condition(e.Condition).Valid():
			return fmt.Errorf("%s.condition: one of new, good, fair, poor, damaged", at)
		case !domain.Status(e.Status).Valid():
			return fmt.Errorf("%s.status: one of active, maintenance, retired", at)
		case e.Version < 0:
			return fmt.Errorf("%s.version: not negative", at)
		}
		for _, err := range []error{
			short(at+".name", e.Name, domain.MaxName), short(at+".serialNumber", e.SerialNumber, domain.MaxShort),
			short(at+".location", e.Location, domain.MaxShort), short(at+".externalRef", e.ExternalRef, domain.MaxShort),
			long(at+".description", e.Description, domain.MaxNotes), long(at+".notes", e.Notes, domain.MaxNotes),
			userRef(at+".createdBy", e.CreatedBy), userRef(at+".updatedBy", e.UpdatedBy),
			timestamp(at+".createdAt", e.CreatedAt), timestamp(at+".updatedAt", e.UpdatedAt),
		} {
			if err != nil {
				return err
			}
		}
		for field, v := range map[string]*string{"inspectionDue": e.InspectionDue, "calibrationDue": e.CalibrationDue, "warrantyEnds": e.WarrantyEnds} {
			if v != nil {
				if _, err := date(at+"."+field, *v); err != nil {
					return err
				}
			}
		}
		equipment[e.ID], tags[asciiLower(e.AssetTag)] = true, true
	}

	counts := map[string]bool{}
	for i, c := range data.InventoryCounts {
		at := fmt.Sprintf("data.inventoryCounts[%d]", i)
		if err := id(at, c.ID, counts); err != nil {
			return err
		}
		if c.SourceApp != "" && !sourceAppPattern.MatchString(c.SourceApp) {
			return fmt.Errorf("%s.sourceApp: lower-case letters, digits and -, at most 40", at)
		}
		if len(c.UnknownCodes) > store.MaxUnknownCodes {
			return fmt.Errorf("%s.unknownCodes: at most %d", at, store.MaxUnknownCodes)
		}
		if len(c.Items) > store.MaxCountItems {
			return fmt.Errorf("%s.items: at most %d", at, store.MaxCountItems)
		}
		for _, err := range []error{
			timestamp(at+".countedAt", c.CountedAt), timestamp(at+".createdAt", c.CreatedAt),
			short(at+".counter", c.Counter, domain.MaxName), short(at+".location", c.Location, domain.MaxShort),
			long(at+".note", c.Note, domain.MaxProblemNote), short(at+".createdActor", c.CreatedActor, domain.MaxName),
			userRef(at+".createdBy", c.CreatedBy),
		} {
			if err != nil {
				return err
			}
		}
		for j, code := range c.UnknownCodes {
			if code == "" {
				return fmt.Errorf("%s.unknownCodes[%d]: not empty", at, j)
			}
			if err := short(fmt.Sprintf("%s.unknownCodes[%d]", at, j), code, store.MaxUnknownCode); err != nil {
				return err
			}
		}
		lines := map[string]bool{}
		for j, it := range c.Items {
			lat := fmt.Sprintf("%s.items[%d]", at, j)
			switch {
			case !store.ValidID(it.EquipmentID):
				return fmt.Errorf("%s.equipmentId: must be a UUID in lower case", lat)
			case lines[it.EquipmentID]:
				return fmt.Errorf("%s.equipmentId: the same item twice", lat)
			case it.Result != string(store.InventoryFound) && it.Result != string(store.InventoryMissing) && it.Result != string(store.InventoryOnLoan):
				return fmt.Errorf("%s.result: found, missing or on_loan", lat)
			}
			if err := cmp.Or(short(lat+".assetTag", it.AssetTag, domain.MaxAssetTag), short(lat+".name", it.Name, domain.MaxName)); err != nil {
				return err
			}
			lines[it.EquipmentID] = true
		}
		counts[c.ID] = true
	}

	problems := map[string]bool{}
	problemKeys := map[string]bool{}
	for i, p := range data.Problems {
		at := fmt.Sprintf("data.problems[%d]", i)
		if err := id(at, p.ID, problems); err != nil {
			return err
		}
		key := p.EquipmentID + "|" + p.IdempotencyKey
		switch {
		case !equipment[p.EquipmentID]:
			return fmt.Errorf("%s.equipmentId: unknown item %q", at, p.EquipmentID)
		case p.CountID != nil && !counts[*p.CountID]:
			return fmt.Errorf("%s.countId: unknown inventory count %q", at, *p.CountID)
		case !domain.ProblemKind(p.Kind).Valid():
			return fmt.Errorf("%s.kind: broken or missing", at)
		case p.SourceApp != "" && !sourceAppPattern.MatchString(p.SourceApp):
			return fmt.Errorf("%s.sourceApp: lower-case letters, digits and -, at most 40", at)
		case p.SourceURL != "" && !httpURL(p.SourceURL):
			return fmt.Errorf("%s.sourceUrl: an http or https address of at most %d characters", at, maxURL)
		case p.IdempotencyKey != "" && problemKeys[key]:
			return fmt.Errorf("%s.idempotencyKey: the same key twice for one item", at)
		}
		for _, err := range []error{
			long(at+".note", p.Note, domain.MaxProblemNote), short(at+".sourceTitle", p.SourceTitle, maxSourceTitle),
			short(at+".idempotencyKey", p.IdempotencyKey, 200), timestamp(at+".reportedAt", p.ReportedAt),
			short(at+".reportedActor", p.ReportedActor, domain.MaxName), short(at+".resolvedActor", p.ResolvedActor, domain.MaxName),
			userRef(at+".reportedBy", p.ReportedBy), userRef(at+".resolvedBy", p.ResolvedBy),
		} {
			if err != nil {
				return err
			}
		}
		if p.ResolvedAt != nil {
			if err := timestamp(at+".resolvedAt", *p.ResolvedAt); err != nil {
				return err
			}
		}
		problems[p.ID] = true
		if p.IdempotencyKey != "" {
			problemKeys[key] = true
		}
	}

	borrowers := map[string]bool{}
	references := map[string]bool{}
	for i, b := range data.Borrowers {
		at := fmt.Sprintf("data.borrowers[%d]", i)
		if err := id(at, b.ID, borrowers); err != nil {
			return err
		}
		switch {
		case strings.TrimSpace(b.Name) == "":
			return fmt.Errorf("%s.name: required", at)
		case b.Reference != "" && references[asciiLower(b.Reference)]:
			return fmt.Errorf("%s.reference: duplicate %q", at, b.Reference)
		case b.Email != "" && (len(b.Email) > 254 || !reminders.ValidAddress(b.Email)):
			return fmt.Errorf("%s.email: not a valid email address", at)
		}
		for _, err := range []error{
			short(at+".name", b.Name, domain.MaxName), short(at+".reference", b.Reference, 100), short(at+".group", b.Group, 100),
			long(at+".notes", b.Notes, 500), timestamp(at+".createdAt", b.CreatedAt), timestamp(at+".updatedAt", b.UpdatedAt),
		} {
			if err != nil {
				return err
			}
		}
		if b.AnonymizedAt != nil {
			if err := timestamp(at+".anonymizedAt", *b.AnonymizedAt); err != nil {
				return err
			}
		}
		borrowers[b.ID] = true
		if b.Reference != "" {
			references[asciiLower(b.Reference)] = true
		}
	}

	loans := map[string]bool{}
	open := map[string]bool{} // items with an open loan
	for i, l := range data.Loans {
		at := fmt.Sprintf("data.loans[%d]", i)
		if err := id(at, l.ID, loans); err != nil {
			return err
		}
		switch {
		case !equipment[l.EquipmentID]:
			return fmt.Errorf("%s.equipmentId: unknown item %q", at, l.EquipmentID)
		case !borrowers[l.BorrowerID]:
			return fmt.Errorf("%s.borrowerId: unknown borrower %q", at, l.BorrowerID)
		case l.ReturnCondition != nil && !domain.Condition(*l.ReturnCondition).Valid():
			return fmt.Errorf("%s.returnCondition: null or one of new, good, fair, poor, damaged", at)
		case l.ReturnedAt == nil && open[l.EquipmentID]:
			return fmt.Errorf("%s: the item has another open loan", at)
		}
		if _, err := date(at+".dueDate", l.DueDate); err != nil {
			return err
		}
		if l.OverdueNotified != nil {
			if _, err := date(at+".overdueNotified", *l.OverdueNotified); err != nil {
				return err
			}
		}
		for _, err := range []error{
			timestamp(at+".checkedOutAt", l.CheckedOutAt), short(at+".checkoutNote", l.CheckoutNote, domain.MaxShort),
			short(at+".returnNote", l.ReturnNote, domain.MaxShort), short(at+".checkoutActor", l.CheckoutActor, domain.MaxName),
			short(at+".returnActor", l.ReturnActor, domain.MaxName), short(at+".externalRef", l.ExternalRef, domain.MaxShort),
			userRef(at+".checkedOutBy", l.CheckedOutBy), userRef(at+".returnedBy", l.ReturnedBy),
		} {
			if err != nil {
				return err
			}
		}
		if l.ReturnedAt != nil {
			if err := timestamp(at+".returnedAt", *l.ReturnedAt); err != nil {
				return err
			}
		} else {
			open[l.EquipmentID] = true
		}
		loans[l.ID] = true
	}

	keys := map[string]bool{}
	for i, d := range data.ReminderDeliveries {
		at := fmt.Sprintf("data.reminderDeliveries[%d]", i)
		key := fmt.Sprintf("%s|%s|%d|%s", d.LoanID, d.DueDate, d.Step, asciiLower(d.Recipient))
		switch {
		case !loans[d.LoanID]:
			return fmt.Errorf("%s.loanId: unknown loan %q", at, d.LoanID)
		case d.Step < -domain.MaxReminderOverdue || d.Step > domain.MaxReminderBefore:
			return fmt.Errorf("%s.step: between %d and %d", at, -domain.MaxReminderOverdue, domain.MaxReminderBefore)
		case d.Recipient == "" || len(d.Recipient) > 254 || hasControl(d.Recipient, false):
			return fmt.Errorf("%s.recipient: required, at most 254 characters", at)
		case d.Status != store.DeliveryPending && d.Status != store.DeliverySent && d.Status != store.DeliveryFailed:
			return fmt.Errorf("%s.status: pending, sent or failed", at)
		case d.Attempts < 0 || d.Attempts > 1000:
			return fmt.Errorf("%s.attempts: between 0 and 1000", at)
		case tooLong(d.LastError, 1000):
			return fmt.Errorf("%s.lastError: at most 1000 characters", at)
		case keys[key]:
			return fmt.Errorf("%s: the same reminder twice", at)
		}
		if _, err := date(at+".dueDate", d.DueDate); err != nil {
			return err
		}
		if err := cmp.Or(timestamp(at+".createdAt", d.CreatedAt), timestamp(at+".updatedAt", d.UpdatedAt)); err != nil {
			return err
		}
		keys[key] = true
	}

	for i, a := range data.AuditEvents {
		at := fmt.Sprintf("data.auditEvents[%d]", i)
		switch {
		case a.Action == "" || tooLong(a.Action, 100) || hasControl(a.Action, false):
			return fmt.Errorf("%s.action: required, at most 100 characters", at)
		case a.Entity == "" || tooLong(a.Entity, 100) || hasControl(a.Entity, false):
			return fmt.Errorf("%s.entity: required, at most 100 characters", at)
		}
		for _, err := range []error{
			timestamp(at+".at", a.At), short(at+".actor", a.Actor, domain.MaxName), short(at+".entityId", a.EntityID, 100),
			short(at+".details", a.Details, 1000), userRef(at+".user", a.User),
		} {
			if err != nil {
				return err
			}
		}
	}
	return nil
}
