package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
)

// Inventory counts: someone goes through the items, for example with Stock Counter by scanning their QR labels,
// and records which were found, which are on loan (expected to be away) and which are missing. The register keeps
// the count and marks the missing items: each gets a missing report linked to the count, unless it already has an
// open one. The items found have their open missing reports resolved. Scanned codes that matched no item are kept
// with the count.

// AuditInventoryCounted is the audit action of a recorded inventory count.
const AuditInventoryCounted = "inventory.counted"

// InventoryResult is what a count found out about an item.
type InventoryResult string

const (
	InventoryFound   InventoryResult = "found"
	InventoryMissing InventoryResult = "missing"
	InventoryOnLoan  InventoryResult = "on_loan"
)

// Limits of an inventory count.
const (
	MaxCountItems   = 20000 // items in the found, missing and on loan lists together
	MaxUnknownCodes = 1000
	MaxUnknownCode  = 500 // characters
)

// InventoryCount is a recorded inventory count.
type InventoryCount struct {
	ID           string
	CountedAt    time.Time
	Counter      string
	Location     string // "" for all locations
	Note         string
	SourceApp    string
	UnknownCodes []string
	CreatedAt    time.Time
	CreatedBy    int64
	CreatedActor string
	Demo         bool
	Lines        []InventoryLine
	// Totals, also filled in by InventoryCounts, which leaves out the lines.
	Found, Missing, OnLoan, Marked int
}

// InventoryLine is the result of one item in a count.
type InventoryLine struct {
	EquipmentID string
	AssetTag    string
	Name        string
	Result      InventoryResult
	// Marked tells that the count marked the item missing; an item that was marked missing already is not marked
	// again.
	Marked bool
}

// InventoryInput is a count to record.
type InventoryInput struct {
	CountedAt time.Time
	Counter   string
	Location  string
	Note      string
	SourceApp string
	// The IDs of the items found, not found, and on loan (not looked for). An ID of no item is kept as an unknown
	// code.
	Found, Missing, OnLoan []string
	Unknown                []string
	// CallerKey and IdempotencyKey record the count once: a count with the same keys returns the one recorded.
	CallerKey      string
	IdempotencyKey string
}

const countSelect = `SELECT c.id, c.counted_at, c.counter, c.location, c.note, c.source_app, c.unknown_codes, c.created_at,
	COALESCE(c.created_by, 0), c.created_actor, c.demo,
	(SELECT COUNT(*) FROM inventory_count_items i WHERE i.count_id = c.id AND i.result = 'found'),
	(SELECT COUNT(*) FROM inventory_count_items i WHERE i.count_id = c.id AND i.result = 'missing'),
	(SELECT COUNT(*) FROM inventory_count_items i WHERE i.count_id = c.id AND i.result = 'on_loan'),
	(SELECT COUNT(*) FROM inventory_count_items i WHERE i.count_id = c.id AND i.marked = 1)
	FROM inventory_counts c`

func scanCount(row interface{ Scan(...any) error }) (InventoryCount, error) {
	var c InventoryCount
	var counted, created, unknown string
	err := row.Scan(&c.ID, &counted, &c.Counter, &c.Location, &c.Note, &c.SourceApp, &unknown, &created, &c.CreatedBy, &c.CreatedActor,
		&c.Demo, &c.Found, &c.Missing, &c.OnLoan, &c.Marked)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	if err != nil {
		return c, err
	}
	c.CountedAt, _ = time.Parse(time.RFC3339, counted)
	c.CreatedAt, _ = time.Parse(time.RFC3339, created)
	if err := json.Unmarshal([]byte(unknown), &c.UnknownCodes); err != nil || c.UnknownCodes == nil {
		c.UnknownCodes = []string{}
	}
	return c, nil
}

// InventoryCountByID returns a count with its lines, by asset tag.
func (s *Store) InventoryCountByID(ctx context.Context, id string) (InventoryCount, error) {
	c, err := scanCount(s.db.QueryRowContext(ctx, countSelect+" WHERE c.id = ?", id))
	if err != nil {
		return c, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT equipment_id, asset_tag, name, result, marked FROM inventory_count_items WHERE count_id = ?
		ORDER BY CASE result WHEN 'missing' THEN 0 WHEN 'on_loan' THEN 1 ELSE 2 END, asset_tag COLLATE NOCASE, equipment_id`, id)
	if err != nil {
		return c, err
	}
	defer rows.Close()
	c.Lines = []InventoryLine{}
	for rows.Next() {
		var l InventoryLine
		if err := rows.Scan(&l.EquipmentID, &l.AssetTag, &l.Name, &l.Result, &l.Marked); err != nil {
			return c, err
		}
		c.Lines = append(c.Lines, l)
	}
	return c, rows.Err()
}

// InventoryCounts lists the counts with their totals but without their lines, the latest first, at most limit.
func (s *Store) InventoryCounts(ctx context.Context, limit int) ([]InventoryCount, error) {
	rows, err := s.db.QueryContext(ctx, countSelect+" ORDER BY c.counted_at DESC, c.id LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []InventoryCount
	for rows.Next() {
		c, err := scanCount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// MissingCount counts the items marked missing that are not retired.
func (s *Store) MissingCount(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM equipment e WHERE e.status != 'retired' AND "+missingExists).Scan(&n)
	return n, err
}

// countItem is what recording a count needs to know of an item.
type countItem struct {
	tag, name string
	status    domain.Status
	onLoan    bool
	missing   bool
	demo      bool
}

// RecordInventory records a count in one transaction, as the package comment above tells. An item on the missing
// list that is on loan now is recorded as on loan and not marked; a retired one is recorded as missing but not
// marked. A count with the CallerKey and IdempotencyKey of a recorded count changes nothing and returns that count
// (created is false).
func (s *Store) RecordInventory(ctx context.Context, in InventoryInput, a Actor) (c InventoryCount, created bool, err error) {
	in.Counter, in.Location = strings.TrimSpace(in.Counter), strings.TrimSpace(in.Location)
	in.Note, in.SourceApp = strings.TrimSpace(in.Note), strings.TrimSpace(in.SourceApp)
	var id string
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		if in.IdempotencyKey != "" {
			err := tx.QueryRowContext(ctx, "SELECT id FROM inventory_counts WHERE caller_key = ? AND idempotency_key = ?",
				in.CallerKey, in.IdempotencyKey).Scan(&id)
			if err == nil {
				return nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		items, err := countItems(ctx, tx)
		if err != nil {
			return err
		}
		now := s.nowText()
		id = NewID()
		unknown := []string{}
		seen := map[string]bool{}
		addUnknown := func(code string) {
			if code != "" && !seen[code] {
				seen[code] = true
				unknown = append(unknown, code)
			}
		}
		type line struct {
			id     string
			item   countItem
			result InventoryResult
			marked bool
		}
		var lines []line
		for _, list := range []struct {
			ids    []string
			result InventoryResult
		}{{in.Found, InventoryFound}, {in.Missing, InventoryMissing}, {in.OnLoan, InventoryOnLoan}} {
			for _, eid := range list.ids {
				it, ok := items[eid]
				if !ok {
					addUnknown(eid)
					continue
				}
				l := line{id: eid, item: it, result: list.result}
				if l.result == InventoryMissing && it.onLoan {
					l.result = InventoryOnLoan // lent after the list was read: it is expected to be away
				}
				l.marked = l.result == InventoryMissing && it.status != domain.StatusRetired && !it.missing
				lines = append(lines, l)
			}
		}
		for _, code := range in.Unknown {
			addUnknown(code)
		}
		codes, err := json.Marshal(unknown)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO inventory_counts (id, counted_at, counter, location, note, source_app, unknown_codes,
			created_at, created_by, created_actor, caller_key, idempotency_key) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, in.CountedAt.UTC().Format(time.RFC3339), in.Counter, in.Location, in.Note, in.SourceApp, string(codes), now, a.userID(),
			a.Name, in.CallerKey, in.IdempotencyKey); err != nil {
			return err
		}
		var found, missing, onLoan int
		for _, l := range lines {
			if _, err := tx.ExecContext(ctx, `INSERT INTO inventory_count_items (count_id, equipment_id, asset_tag, name, result, marked)
				VALUES (?, ?, ?, ?, ?, ?)`, id, l.id, l.item.tag, l.item.name, l.result, l.marked); err != nil {
				return err
			}
			switch l.result {
			case InventoryFound:
				found++
				if err := resolveMissing(ctx, tx, l.id, now, a, FoundByCount); err != nil {
					return err
				}
			case InventoryMissing:
				missing++
				if !l.marked {
					continue
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO equipment_problems (id, equipment_id, kind, note, reported_at, reported_by,
					reported_actor, count_id, demo) VALUES (?, ?, 'missing', '', ?, ?, ?, ?, ?)`, NewID(), l.id, now, a.userID(), a.Name,
					id, l.item.demo); err != nil {
					return err
				}
				if err := audit(ctx, tx, now, a, AuditProblemReported, l.id, "missing; inventory count", l.item.demo); err != nil {
					return err
				}
			case InventoryOnLoan:
				onLoan++
			}
		}
		created = true
		details := "found " + strconv.Itoa(found) + ", missing " + strconv.Itoa(missing) + ", on loan " + strconv.Itoa(onLoan) +
			", unknown " + strconv.Itoa(len(unknown))
		return audit(ctx, tx, now, a, AuditInventoryCounted, id, details, false)
	})
	if err != nil {
		return InventoryCount{}, false, err
	}
	c, err = s.InventoryCountByID(ctx, id)
	return c, created, err
}

// countItems reads every item with what a count needs to know of it, by ID.
func countItems(ctx context.Context, tx *sql.Tx) (map[string]countItem, error) {
	rows, err := tx.QueryContext(ctx, `SELECT e.id, e.asset_tag, e.name, e.status, e.demo,
		EXISTS (SELECT 1 FROM loans l WHERE l.equipment_id = e.id AND l.returned_at IS NULL), `+missingExists+` FROM equipment e`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]countItem{}
	for rows.Next() {
		var id string
		var it countItem
		if err := rows.Scan(&id, &it.tag, &it.name, &it.status, &it.demo, &it.onLoan, &it.missing); err != nil {
			return nil, err
		}
		out[id] = it
	}
	return out, rows.Err()
}
