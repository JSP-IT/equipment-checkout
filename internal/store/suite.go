package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
)

// Moving the organization's data to another JSP-IT Business Suite installation (GET /api/suite/export and POST
// /api/suite/import). The export holds every non-demo record with its original ID; people who sign in are
// referred to by a ref and listed once with their email address, which identifies them in the other
// installation. Borrowers are records of the register, not users, and move with their IDs.

// SuiteUser is a person in an export.
type SuiteUser struct {
	Ref    string         `json:"ref"`
	Email  string         `json:"email"`
	Name   string         `json:"name"`
	Active bool           `json:"active"`
	Prefs  SuiteUserPrefs `json:"prefs"`
}

// SuiteUserPrefs are a person's own settings.
type SuiteUserPrefs struct {
	Language string `json:"language,omitempty"` // "en" or "fi"
}

// SuiteData is the register's content in an export.
type SuiteData struct {
	Settings   SuiteSettings    `json:"settings"`
	Categories []SuiteCategory  `json:"categories"`
	Equipment  []SuiteEquipment `json:"equipment"`
	Borrowers  []SuiteBorrower  `json:"borrowers"`
	Loans      []SuiteLoan      `json:"loans"`
	// Problems are the problem reports of the items (missing in exports of version 0.2 and earlier).
	Problems []SuiteProblem `json:"problems"`
	// InventoryCounts are the inventory counts with the result of each item (missing in exports of version 0.4 and
	// earlier).
	InventoryCounts []SuiteInventoryCount `json:"inventoryCounts"`
	// ReminderDeliveries is the reminder log: a reminder in it is not sent again.
	ReminderDeliveries []SuiteDelivery `json:"reminderDeliveries"`
	// AuditEvents is the audit trail, oldest first. Imported entries get new numbers.
	AuditEvents []SuiteAuditEvent `json:"auditEvents"`
}

// SuiteSettings are the organization's shared settings.
type SuiteSettings struct {
	OrgName         string `json:"orgName"`
	DefaultLoanDays int    `json:"defaultLoanDays"`
	ReminderBefore  []int  `json:"reminderBefore"`
	ReminderOverdue []int  `json:"reminderOverdue"`
	RemindBorrowers bool   `json:"remindBorrowers"`
	RemindStaff     bool   `json:"remindStaff"`
}

// SuiteCategory is a category; a null LoanDays means the default loan period.
type SuiteCategory struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	LoanDays    *int   `json:"loanDays"`
}

// SuiteEquipment is an item. Times are RFC 3339 in UTC.
type SuiteEquipment struct {
	ID           string  `json:"id"`
	AssetTag     string  `json:"assetTag"`
	Name         string  `json:"name"`
	CategoryID   *string `json:"categoryId"`
	Description  string  `json:"description"`
	SerialNumber string  `json:"serialNumber"`
	Location     string  `json:"location"`
	Condition    string  `json:"condition"`
	Status       string  `json:"status"`
	Notes        string  `json:"notes"`
	ExternalRef  string  `json:"externalRef"`
	// The care dates, YYYY-MM-DD or null (missing in exports of version 0.2 and earlier).
	InspectionDue  *string `json:"inspectionDue"`
	CalibrationDue *string `json:"calibrationDue"`
	WarrantyEnds   *string `json:"warrantyEnds"`
	Version        int     `json:"version"`
	CreatedAt      string  `json:"createdAt"`
	UpdatedAt      string  `json:"updatedAt"`
	CreatedBy      *string `json:"createdBy"` // user ref
	UpdatedBy      *string `json:"updatedBy"` // user ref
}

// SuiteProblem is a problem report of an item. SourceURL links back to the record in another app, such as a
// handover in Handover Log; IdempotencyKey keeps a report from being made twice.
type SuiteProblem struct {
	ID             string  `json:"id"`
	EquipmentID    string  `json:"equipmentId"`
	Kind           string  `json:"kind"`
	Note           string  `json:"note"`
	Maintenance    bool    `json:"maintenance"`
	SourceApp      string  `json:"sourceApp"`
	SourceTitle    string  `json:"sourceTitle"`
	SourceURL      string  `json:"sourceUrl"`
	IdempotencyKey string  `json:"idempotencyKey"`
	ReportedAt     string  `json:"reportedAt"`
	ReportedBy     *string `json:"reportedBy"` // user ref
	ReportedActor  string  `json:"reportedActor"`
	ResolvedAt     *string `json:"resolvedAt"`
	ResolvedBy     *string `json:"resolvedBy"` // user ref
	ResolvedActor  string  `json:"resolvedActor"`
	// CountID is the inventory count that reported the item missing (version 0.5.0), or null.
	CountID *string `json:"countId"`
}

// SuiteInventoryCount is an inventory count. The items keep the asset tag and name they had when counted; their
// equipmentId may name an item that has since been deleted.
type SuiteInventoryCount struct {
	ID           string           `json:"id"`
	CountedAt    string           `json:"countedAt"`
	Counter      string           `json:"counter"`
	Location     string           `json:"location"`
	Note         string           `json:"note"`
	SourceApp    string           `json:"sourceApp"`
	UnknownCodes []string         `json:"unknownCodes"`
	CreatedAt    string           `json:"createdAt"`
	CreatedBy    *string          `json:"createdBy"` // user ref
	CreatedActor string           `json:"createdActor"`
	Items        []SuiteCountItem `json:"items"`
}

// SuiteCountItem is the result of one item in an inventory count: found, missing or on_loan. Marked tells that the
// count marked the item missing.
type SuiteCountItem struct {
	EquipmentID string `json:"equipmentId"`
	AssetTag    string `json:"assetTag"`
	Name        string `json:"name"`
	Result      string `json:"result"`
	Marked      bool   `json:"marked"`
}

// SuiteBorrower is a borrower.
type SuiteBorrower struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	Reference    string  `json:"reference"`
	Group        string  `json:"group"`
	Email        string  `json:"email"`
	Notes        string  `json:"notes"`
	Active       bool    `json:"active"`
	AnonymizedAt *string `json:"anonymizedAt"`
	CreatedAt    string  `json:"createdAt"`
	UpdatedAt    string  `json:"updatedAt"`
}

// SuiteLoan is a loan, open or returned. DueDate is YYYY-MM-DD.
type SuiteLoan struct {
	ID              string  `json:"id"`
	EquipmentID     string  `json:"equipmentId"`
	BorrowerID      string  `json:"borrowerId"`
	CheckedOutAt    string  `json:"checkedOutAt"`
	DueDate         string  `json:"dueDate"`
	ReturnedAt      *string `json:"returnedAt"`
	CheckoutNote    string  `json:"checkoutNote"`
	ReturnNote      string  `json:"returnNote"`
	ReturnCondition *string `json:"returnCondition"`
	CheckedOutBy    *string `json:"checkedOutBy"` // user ref
	ReturnedBy      *string `json:"returnedBy"`   // user ref
	CheckoutActor   string  `json:"checkoutActor"`
	ReturnActor     string  `json:"returnActor"`
	ExternalRef     string  `json:"externalRef"`
	OverdueNotified *string `json:"overdueNotified"` // the due date whose overdue event was sent
}

// SuiteDelivery is a reminder sent (or being sent) to one recipient.
type SuiteDelivery struct {
	ID        int64  `json:"id"`
	LoanID    string `json:"loanId"`
	DueDate   string `json:"dueDate"`
	Step      int    `json:"step"`
	Recipient string `json:"recipient"`
	Status    string `json:"status"`
	Attempts  int    `json:"attempts"`
	LastError string `json:"lastError"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

// SuiteAuditEvent is an entry of the audit trail.
type SuiteAuditEvent struct {
	At       string  `json:"at"`
	User     *string `json:"user"` // user ref
	Actor    string  `json:"actor"`
	Action   string  `json:"action"`
	Entity   string  `json:"entity"`
	EntityID string  `json:"entityId"`
	Details  string  `json:"details"`
}

// Counts returns the number of records per kind, as the export and import report them.
func (d SuiteData) Counts() map[string]int {
	return map[string]int{"categories": len(d.Categories), "equipment": len(d.Equipment), "borrowers": len(d.Borrowers),
		"loans": len(d.Loans), "problems": len(d.Problems), "inventoryCounts": len(d.InventoryCounts),
		"reminderDeliveries": len(d.ReminderDeliveries), "auditEvents": len(d.AuditEvents)}
}

// UserRef is the ref of a local user in an export.
func UserRef(id int64) string { return "u" + strconv.FormatInt(id, 10) }

func userRef(id sql.NullInt64) *string {
	if !id.Valid {
		return nil
	}
	r := UserRef(id.Int64)
	return &r
}

func optText(s sql.NullString) *string {
	if !s.Valid || s.String == "" {
		return nil
	}
	return &s.String
}

// SuiteExport reads everything the organization has in the register, without demo data, sessions, passwords,
// single sign-on subjects, API tokens and webhook endpoints (their secrets belong to one installation). It reads
// inside a transaction that first removes the demo data exactly as DELETE /api/suite/demo does and is then
// rolled back, so nothing is changed.
func (s *Store) SuiteExport(ctx context.Context) ([]SuiteUser, SuiteData, error) {
	// The settings are read before the transaction: the store has one connection, which the transaction holds.
	l := s.Lending(ctx)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, SuiteData{}, err
	}
	defer tx.Rollback()
	if err := removeDemo(ctx, tx); err != nil {
		return nil, SuiteData{}, err
	}
	users, err := exportUsers(ctx, tx)
	if err != nil {
		return nil, SuiteData{}, err
	}
	data := SuiteData{Categories: []SuiteCategory{}, Equipment: []SuiteEquipment{}, Borrowers: []SuiteBorrower{},
		Loans: []SuiteLoan{}, Problems: []SuiteProblem{}, InventoryCounts: []SuiteInventoryCount{}, ReminderDeliveries: []SuiteDelivery{},
		AuditEvents: []SuiteAuditEvent{}}
	data.Settings = SuiteSettings{OrgName: l.OrgName, DefaultLoanDays: l.DefaultLoanDays, ReminderBefore: l.ReminderBefore,
		ReminderOverdue: l.ReminderOverdue, RemindBorrowers: l.RemindBorrowers, RemindStaff: l.RemindStaff}

	if err := scanAll(ctx, tx, "SELECT id, name, description, loan_days FROM categories ORDER BY name, id", func(rows *sql.Rows) error {
		var c SuiteCategory
		var days sql.NullInt64
		if err := rows.Scan(&c.ID, &c.Name, &c.Description, &days); err != nil {
			return err
		}
		if days.Valid {
			n := int(days.Int64)
			c.LoanDays = &n
		}
		data.Categories = append(data.Categories, c)
		return nil
	}); err != nil {
		return nil, SuiteData{}, err
	}

	if err := scanAll(ctx, tx, `SELECT id, asset_tag, name, category_id, description, serial_number, location, condition, status, notes,
		external_ref, inspection_due, calibration_due, warranty_ends, version, created_at, updated_at, created_by, updated_by
		FROM equipment ORDER BY created_at, id`, func(rows *sql.Rows) error {
		var e SuiteEquipment
		var category, inspection, calibration, warranty sql.NullString
		var createdBy, updatedBy sql.NullInt64
		if err := rows.Scan(&e.ID, &e.AssetTag, &e.Name, &category, &e.Description, &e.SerialNumber, &e.Location, &e.Condition,
			&e.Status, &e.Notes, &e.ExternalRef, &inspection, &calibration, &warranty, &e.Version, &e.CreatedAt, &e.UpdatedAt,
			&createdBy, &updatedBy); err != nil {
			return err
		}
		e.CategoryID, e.CreatedBy, e.UpdatedBy = optText(category), userRef(createdBy), userRef(updatedBy)
		e.InspectionDue, e.CalibrationDue, e.WarrantyEnds = optText(inspection), optText(calibration), optText(warranty)
		data.Equipment = append(data.Equipment, e)
		return nil
	}); err != nil {
		return nil, SuiteData{}, err
	}

	if err := scanAll(ctx, tx, `SELECT id, name, reference, grp, email, notes, active, anonymized_at, created_at, updated_at
		FROM borrowers ORDER BY created_at, id`, func(rows *sql.Rows) error {
		var b SuiteBorrower
		var anonymized sql.NullString
		if err := rows.Scan(&b.ID, &b.Name, &b.Reference, &b.Group, &b.Email, &b.Notes, &b.Active, &anonymized,
			&b.CreatedAt, &b.UpdatedAt); err != nil {
			return err
		}
		b.AnonymizedAt = optText(anonymized)
		data.Borrowers = append(data.Borrowers, b)
		return nil
	}); err != nil {
		return nil, SuiteData{}, err
	}

	if err := scanAll(ctx, tx, `SELECT id, equipment_id, borrower_id, checked_out_at, due_date, returned_at, checkout_note, return_note,
		return_condition, checked_out_by, returned_by, checkout_actor, return_actor, external_ref, overdue_notified
		FROM loans ORDER BY checked_out_at, id`, func(rows *sql.Rows) error {
		var l SuiteLoan
		var returned, condition, notified sql.NullString
		var by, returnedBy sql.NullInt64
		if err := rows.Scan(&l.ID, &l.EquipmentID, &l.BorrowerID, &l.CheckedOutAt, &l.DueDate, &returned, &l.CheckoutNote,
			&l.ReturnNote, &condition, &by, &returnedBy, &l.CheckoutActor, &l.ReturnActor, &l.ExternalRef, &notified); err != nil {
			return err
		}
		l.ReturnedAt, l.ReturnCondition, l.OverdueNotified = optText(returned), optText(condition), optText(notified)
		l.CheckedOutBy, l.ReturnedBy = userRef(by), userRef(returnedBy)
		data.Loans = append(data.Loans, l)
		return nil
	}); err != nil {
		return nil, SuiteData{}, err
	}

	if err := scanAll(ctx, tx, `SELECT id, equipment_id, kind, note, maintenance, source_app, source_title, source_url, idempotency_key,
		reported_at, reported_by, reported_actor, resolved_at, resolved_by, resolved_actor, count_id FROM equipment_problems
		ORDER BY reported_at, id`, func(rows *sql.Rows) error {
		var p SuiteProblem
		var resolved, count sql.NullString
		var by, resolvedBy sql.NullInt64
		if err := rows.Scan(&p.ID, &p.EquipmentID, &p.Kind, &p.Note, &p.Maintenance, &p.SourceApp, &p.SourceTitle, &p.SourceURL,
			&p.IdempotencyKey, &p.ReportedAt, &by, &p.ReportedActor, &resolved, &resolvedBy, &p.ResolvedActor, &count); err != nil {
			return err
		}
		p.ReportedBy, p.ResolvedAt, p.ResolvedBy, p.CountID = userRef(by), optText(resolved), userRef(resolvedBy), optText(count)
		data.Problems = append(data.Problems, p)
		return nil
	}); err != nil {
		return nil, SuiteData{}, err
	}

	counts := map[string]int{} // index by ID
	if err := scanAll(ctx, tx, `SELECT id, counted_at, counter, location, note, source_app, unknown_codes, created_at, created_by, created_actor
		FROM inventory_counts ORDER BY counted_at, id`, func(rows *sql.Rows) error {
		var c SuiteInventoryCount
		var unknown string
		var by sql.NullInt64
		if err := rows.Scan(&c.ID, &c.CountedAt, &c.Counter, &c.Location, &c.Note, &c.SourceApp, &unknown, &c.CreatedAt, &by,
			&c.CreatedActor); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(unknown), &c.UnknownCodes); err != nil || c.UnknownCodes == nil {
			c.UnknownCodes = []string{}
		}
		c.CreatedBy, c.Items = userRef(by), []SuiteCountItem{}
		counts[c.ID] = len(data.InventoryCounts)
		data.InventoryCounts = append(data.InventoryCounts, c)
		return nil
	}); err != nil {
		return nil, SuiteData{}, err
	}
	if err := scanAll(ctx, tx, `SELECT count_id, equipment_id, asset_tag, name, result, marked FROM inventory_count_items
		ORDER BY count_id, asset_tag, equipment_id`, func(rows *sql.Rows) error {
		var countID string
		var it SuiteCountItem
		if err := rows.Scan(&countID, &it.EquipmentID, &it.AssetTag, &it.Name, &it.Result, &it.Marked); err != nil {
			return err
		}
		if i, ok := counts[countID]; ok {
			data.InventoryCounts[i].Items = append(data.InventoryCounts[i].Items, it)
		}
		return nil
	}); err != nil {
		return nil, SuiteData{}, err
	}

	if err := scanAll(ctx, tx, `SELECT id, loan_id, due_date, step, recipient, status, attempts, last_error, created_at, updated_at
		FROM reminder_deliveries ORDER BY id`, func(rows *sql.Rows) error {
		var d SuiteDelivery
		if err := rows.Scan(&d.ID, &d.LoanID, &d.DueDate, &d.Step, &d.Recipient, &d.Status, &d.Attempts, &d.LastError,
			&d.CreatedAt, &d.UpdatedAt); err != nil {
			return err
		}
		data.ReminderDeliveries = append(data.ReminderDeliveries, d)
		return nil
	}); err != nil {
		return nil, SuiteData{}, err
	}

	if err := scanAll(ctx, tx, "SELECT at, user_id, actor, action, entity, entity_id, details FROM audit_events ORDER BY id", func(rows *sql.Rows) error {
		var a SuiteAuditEvent
		var user sql.NullInt64
		if err := rows.Scan(&a.At, &user, &a.Actor, &a.Action, &a.Entity, &a.EntityID, &a.Details); err != nil {
			return err
		}
		a.User = userRef(user)
		data.AuditEvents = append(data.AuditEvents, a)
		return nil
	}); err != nil {
		return nil, SuiteData{}, err
	}
	return users, data, nil
}

// exportUsers lists every user (the demo users have been removed), by ID.
func exportUsers(ctx context.Context, tx *sql.Tx) ([]SuiteUser, error) {
	users := []SuiteUser{}
	err := scanAll(ctx, tx, "SELECT id, email, name, active, language FROM users ORDER BY id", func(rows *sql.Rows) error {
		var id int64
		var u SuiteUser
		if err := rows.Scan(&id, &u.Email, &u.Name, &u.Active, &u.Prefs.Language); err != nil {
			return err
		}
		u.Ref, u.Email = UserRef(id), strings.ToLower(u.Email)
		users = append(users, u)
		return nil
	})
	return users, err
}

func scanAll(ctx context.Context, tx *sql.Tx, query string, scan func(*sql.Rows) error) error {
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

type queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// suiteBlocking counts the organization's own records that keep an import out: equipment, borrowers and loans
// that are not demo data. Users, settings, categories and the audit trail do not count: a new register has its
// default categories, and an import replaces the categories like the other shared settings.
func suiteBlocking(ctx context.Context, q queryer) (map[string]int, error) {
	var equipment, borrowers, loans int
	err := q.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM equipment WHERE demo = 0), (SELECT COUNT(*) FROM borrowers WHERE demo = 0),
		(SELECT COUNT(*) FROM loans WHERE demo = 0)`).Scan(&equipment, &borrowers, &loans)
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	for k, n := range map[string]int{"equipment": equipment, "borrowers": borrowers, "loans": loans} {
		if n > 0 {
			out[k] = n
		}
	}
	return out, nil
}

// SuiteImportStatus tells what keeps an import out (empty when nothing does) and the exportId of the last
// import ("" for none).
func (s *Store) SuiteImportStatus(ctx context.Context) (blocking map[string]int, importedFrom string, err error) {
	blocking, err = suiteBlocking(ctx, s.db)
	if err != nil {
		return nil, "", err
	}
	return blocking, s.Setting(ctx, settingImportedFrom, ""), nil
}

// NotEmptyError is returned by SuiteImport when the register has records of its own.
type NotEmptyError struct{ Blocking map[string]int }

func (e *NotEmptyError) Error() string {
	return fmt.Sprintf("the register is not empty: %v", e.Blocking)
}

// SuiteImportResult tells what an import did.
type SuiteImportResult struct {
	Matched, Created int // users
}

// SuiteImport stores an export in an empty register, in one transaction: on any error nothing changes. The
// caller has validated users and data. It removes the demo data first (as DELETE /api/suite/demo does) and
// returns a *NotEmptyError when the register has equipment, borrowers or loans of its own. Categories and the
// lending settings are replaced by the imported ones. Each person is the local user with the same email address
// (case-insensitive), or a new user without a password or single sign-on subject, with the lowest role, linked
// at their first single sign-on. Records keep their IDs.
func (s *Store) SuiteImport(ctx context.Context, users []SuiteUser, data SuiteData, exportID string) (SuiteImportResult, error) {
	var res SuiteImportResult
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if err := removeDemo(ctx, tx); err != nil {
			return err
		}
		blocking, err := suiteBlocking(ctx, tx)
		if err != nil {
			return err
		}
		if len(blocking) > 0 {
			return &NotEmptyError{Blocking: blocking}
		}
		now := s.nowText()
		ids := map[string]int64{}
		for _, u := range users {
			var id int64
			err := tx.QueryRowContext(ctx, "SELECT id FROM users WHERE email = ?", strings.TrimSpace(u.Email)).Scan(&id)
			switch {
			case err == nil:
				res.Matched++
			case errors.Is(err, sql.ErrNoRows):
				lang := u.Prefs.Language
				if lang == "" {
					lang = "en"
				}
				r, err := tx.ExecContext(ctx, `INSERT INTO users (email, name, password_hash, role, language, active, created_at)
					VALUES (?, ?, '', ?, ?, ?, ?)`, strings.TrimSpace(u.Email), strings.TrimSpace(u.Name), RoleUser, lang, u.Active, now)
				if err != nil {
					return err
				}
				if id, err = r.LastInsertId(); err != nil {
					return err
				}
				res.Created++
			default:
				return err
			}
			ids[u.Ref] = id
		}
		ref := func(r *string) any {
			if r == nil {
				return nil
			}
			return ids[*r]
		}
		text := func(p *string) any {
			if p == nil {
				return nil
			}
			return *p
		}
		utcPtr := func(p *string) any {
			if p == nil {
				return nil
			}
			return utcText(*p)
		}

		// Items in categories that are replaced lose their category (ON DELETE SET NULL); there are only demo
		// items left at this point, and they were removed above.
		if _, err := tx.ExecContext(ctx, "DELETE FROM categories"); err != nil {
			return err
		}
		for _, c := range data.Categories {
			var days any
			if c.LoanDays != nil {
				days = *c.LoanDays
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO categories (id, name, description, loan_days) VALUES (?, ?, ?, ?)",
				c.ID, c.Name, c.Description, days); err != nil {
				return err
			}
		}
		for _, e := range data.Equipment {
			if _, err := tx.ExecContext(ctx, `INSERT INTO equipment (id, asset_tag, name, category_id, description, serial_number, location,
				condition, status, notes, external_ref, inspection_due, calibration_due, warranty_ends, version, created_at, updated_at,
				created_by, updated_by) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				e.ID, e.AssetTag, e.Name, text(e.CategoryID), e.Description, e.SerialNumber, e.Location, e.Condition, e.Status, e.Notes,
				e.ExternalRef, text(e.InspectionDue), text(e.CalibrationDue), text(e.WarrantyEnds), max(e.Version, 1), utcText(e.CreatedAt),
				utcText(e.UpdatedAt), ref(e.CreatedBy), ref(e.UpdatedBy)); err != nil {
				return err
			}
		}
		// The counts come before the problem reports, which may link to them.
		for _, c := range data.InventoryCounts {
			codes := c.UnknownCodes
			if codes == nil {
				codes = []string{}
			}
			unknown, err := json.Marshal(codes)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO inventory_counts (id, counted_at, counter, location, note, source_app, unknown_codes,
				created_at, created_by, created_actor) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, c.ID, utcText(c.CountedAt), c.Counter, c.Location,
				c.Note, c.SourceApp, string(unknown), utcText(c.CreatedAt), ref(c.CreatedBy), c.CreatedActor); err != nil {
				return err
			}
			for _, it := range c.Items {
				if _, err := tx.ExecContext(ctx, `INSERT INTO inventory_count_items (count_id, equipment_id, asset_tag, name, result, marked)
					VALUES (?, ?, ?, ?, ?, ?)`, c.ID, it.EquipmentID, it.AssetTag, it.Name, it.Result, it.Marked); err != nil {
					return err
				}
			}
		}
		for _, p := range data.Problems {
			if _, err := tx.ExecContext(ctx, `INSERT INTO equipment_problems (id, equipment_id, kind, note, maintenance, source_app,
				source_title, source_url, idempotency_key, reported_at, reported_by, reported_actor, resolved_at, resolved_by, resolved_actor,
				count_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				p.ID, p.EquipmentID, p.Kind, p.Note, p.Maintenance, p.SourceApp, p.SourceTitle, p.SourceURL, p.IdempotencyKey,
				utcText(p.ReportedAt), ref(p.ReportedBy), p.ReportedActor, utcPtr(p.ResolvedAt), ref(p.ResolvedBy), p.ResolvedActor,
				text(p.CountID)); err != nil {
				return err
			}
		}
		for _, b := range data.Borrowers {
			if _, err := tx.ExecContext(ctx, `INSERT INTO borrowers (id, name, reference, grp, email, notes, active, anonymized_at,
				created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				b.ID, b.Name, b.Reference, b.Group, b.Email, b.Notes, b.Active, utcPtr(b.AnonymizedAt), utcText(b.CreatedAt),
				utcText(b.UpdatedAt)); err != nil {
				return err
			}
		}
		for _, l := range data.Loans {
			if _, err := tx.ExecContext(ctx, `INSERT INTO loans (id, equipment_id, borrower_id, checked_out_at, due_date, returned_at,
				checkout_note, return_note, return_condition, checked_out_by, returned_by, checkout_actor, return_actor, external_ref,
				overdue_notified) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				l.ID, l.EquipmentID, l.BorrowerID, utcText(l.CheckedOutAt), l.DueDate, utcPtr(l.ReturnedAt), l.CheckoutNote, l.ReturnNote,
				text(l.ReturnCondition), ref(l.CheckedOutBy), ref(l.ReturnedBy), l.CheckoutActor, l.ReturnActor, l.ExternalRef,
				text(l.OverdueNotified)); err != nil {
				return err
			}
		}
		for _, d := range data.ReminderDeliveries {
			if _, err := tx.ExecContext(ctx, `INSERT INTO reminder_deliveries (loan_id, due_date, step, recipient, status, attempts,
				last_error, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				d.LoanID, d.DueDate, d.Step, d.Recipient, d.Status, d.Attempts, d.LastError, utcText(d.CreatedAt), utcText(d.UpdatedAt)); err != nil {
				return err
			}
		}
		for _, a := range data.AuditEvents {
			if _, err := tx.ExecContext(ctx, `INSERT INTO audit_events (at, user_id, actor, action, entity, entity_id, details)
				VALUES (?, ?, ?, ?, ?, ?, ?)`, utcText(a.At), ref(a.User), a.Actor, a.Action, a.Entity, a.EntityID, a.Details); err != nil {
				return err
			}
		}
		st := data.Settings
		for k, v := range map[string]string{settingOrgName: st.OrgName, settingLoanDays: strconv.Itoa(st.DefaultLoanDays),
			settingReminderBefore: domain.FormatDays(st.ReminderBefore), settingReminderOverdue: domain.FormatDays(st.ReminderOverdue),
			settingRemindBorrowers: flag(st.RemindBorrowers), settingRemindStaff: flag(st.RemindStaff), settingImportedFrom: exportID} {
			if _, err := tx.ExecContext(ctx, "INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value",
				k, v); err != nil {
				return err
			}
		}
		return audit(ctx, tx, now, SystemActor, AuditImported, "suite", "export "+exportID, false)
	})
	if err != nil {
		return SuiteImportResult{}, err
	}
	return res, nil
}

// utcText writes an RFC 3339 time in UTC, the form the register stores times in (they are compared as text).
func utcText(s string) string {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return s
	}
	return t.UTC().Format(time.RFC3339)
}
