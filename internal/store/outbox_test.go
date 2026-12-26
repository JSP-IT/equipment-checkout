package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
)

// outbox attaches an event maker that names each change, and an endpoint that wants every event.
func outbox(t *testing.T, st *Store) (endpointID string, made *[]Change) {
	t.Helper()
	var changes []Change
	st.SetEventMaker(func(c Change) (*OutboxEvent, error) {
		changes = append(changes, c)
		subject := c.Equipment.ID
		if c.Loan.ID != "" {
			subject = c.Loan.ID
		}
		return &OutboxEvent{ID: NewID(), Type: "test." + string(c.Kind), Subject: subject, Payload: []byte(`{}`)}, nil
	})
	id, err := st.CreateWebhookEndpoint(context.Background(), WebhookEndpoint{URL: "https://hooks.example.com/in", Secret: "s"}, admin)
	if err != nil {
		t.Fatal(err)
	}
	return id, &changes
}

func deliveryTypes(t *testing.T, st *Store, endpointID string) []string {
	t.Helper()
	ds, err := st.WebhookDeliveries(context.Background(), endpointID, 100)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for i := len(ds) - 1; i >= 0; i-- { // oldest first
		out = append(out, ds[i].EventType)
	}
	return out
}

// Every change records its event in its own transaction; a change that fails records nothing.
func TestChangesRecordTheirEventsInTheirTransaction(t *testing.T) {
	st := open(t, ":memory:")
	ctx := context.Background()
	ep, changes := outbox(t, st)
	today := domain.DateOf(testNow, testNow.Location())

	e := item(t, st, "OB-1")
	if _, err := st.UpdateEquipment(ctx, e.ID, 0, EquipmentInput{AssetTag: "OB-1", Name: "Item OB-1"}, admin); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateEquipment(ctx, e.ID, 0, EquipmentInput{AssetTag: "OB-1", Name: "Renamed"}, admin); err != nil {
		t.Fatal(err)
	}
	// A refused change makes no event.
	if _, err := st.UpdateEquipment(ctx, e.ID, 1, EquipmentInput{AssetTag: "OB-1", Name: "Stale"}, admin); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale update: %v", err)
	}
	b := borrower(t, st, "Outbox Person")
	l, err := st.Checkout(ctx, CheckoutInput{EquipmentID: e.ID, BorrowerID: b.ID, DueDate: today}, admin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Checkout(ctx, CheckoutInput{EquipmentID: e.ID, BorrowerID: b.ID, DueDate: today}, admin); !errors.Is(err, ErrNotAvailable) {
		t.Fatalf("second checkout: %v", err)
	}
	if _, err := st.Extend(ctx, l.ID, today.AddDays(1), admin); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Extend(ctx, l.ID, today.AddDays(1), admin); err != nil { // the same date: no change, no event
		t.Fatal(err)
	}
	if n, err := st.NotifyOverdue(ctx, today.AddDays(2)); err != nil || n != 1 {
		t.Fatalf("overdue: %d %v", n, err)
	}
	if n, _ := st.NotifyOverdue(ctx, today.AddDays(3)); n != 0 {
		t.Errorf("overdue twice: %d", n)
	}
	if _, err := st.Return(ctx, l.ID, domain.ConditionFair, "", admin); err != nil {
		t.Fatal(err)
	}
	other := item(t, st, "OB-2")
	if err := st.DeleteEquipment(ctx, other.ID, admin); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteEquipment(ctx, e.ID, admin); !errors.Is(err, ErrHasLoans) {
		t.Fatalf("delete with loans: %v", err)
	}
	if _, err := st.ImportEquipment(ctx, []ImportEquipmentRow{{Input: EquipmentInput{AssetTag: "OB-3", Name: "Imported"}},
		{ID: e.ID, Input: EquipmentInput{AssetTag: "OB-1", Name: "Renamed again"}}}, admin); err != nil {
		t.Fatal(err)
	}
	// An import that fails in its last row records nothing, not even for its first row.
	if _, err := st.ImportEquipment(ctx, []ImportEquipmentRow{{Input: EquipmentInput{AssetTag: "OB-4", Name: "Never"}},
		{Input: EquipmentInput{AssetTag: "ob-3", Name: "Duplicate"}}}, admin); err == nil {
		t.Fatal("a duplicate tag was imported")
	}

	want := []string{"equipment.created", "equipment.updated", "loan.checked-out", "loan.extended", "loan.overdue", "loan.returned",
		"equipment.created", "equipment.deleted", "equipment.created", "equipment.updated"}
	got := deliveryTypes(t, st, ep)
	if strings.Join(got, " ") != "test."+strings.Join(want, " test.") {
		t.Errorf("deliveries %v, want %v", got, want)
	}
	// The maker gets the record as it is after the change, read in the transaction.
	for _, c := range *changes {
		switch c.Kind {
		case ChangeEquipmentUpdated:
			if c.Equipment.Name != "Renamed" && c.Equipment.Name != "Renamed again" {
				t.Errorf("updated item %+v", c.Equipment)
			}
		case ChangeLoanReturned:
			if !c.Loan.Returned() || c.Loan.ReturnCondition != domain.ConditionFair {
				t.Errorf("returned loan %+v", c.Loan)
			}
		case ChangeLoanOverdue:
			if c.Today != today.AddDays(2) || c.Loan.State(c.Today) != domain.LoanOverdue {
				t.Errorf("overdue change %+v", c)
			}
		case ChangeEquipmentDeleted:
			if c.Equipment.ID != other.ID || c.Equipment.AssetTag != "OB-2" {
				t.Errorf("deleted %+v", c.Equipment)
			}
		}
	}
}

// A failing event maker undoes the change: the change and its events are stored together or not at all.
func TestAChangeWithoutItsEventIsNotStored(t *testing.T) {
	st := open(t, ":memory:")
	ctx := context.Background()
	ep, _ := outbox(t, st)
	st.SetEventMaker(func(Change) (*OutboxEvent, error) { return nil, errors.New("no event") })
	if _, err := st.CreateEquipment(ctx, EquipmentInput{AssetTag: "RB-1", Name: "Rolled back"}, admin); err == nil {
		t.Fatal("the item was stored without its event")
	}
	if _, err := st.EquipmentByTag(ctx, "RB-1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("the item is there: %v", err)
	}
	if got := deliveryTypes(t, st, ep); len(got) != 0 {
		t.Errorf("deliveries %v", got)
	}
}

// Without an active endpoint and for demo data no event is made; an endpoint gets only the types it chose.
func TestEventsGoOnlyWhereWanted(t *testing.T) {
	st := open(t, ":memory:")
	ctx := context.Background()
	ep, changes := outbox(t, st)
	ep2, err := st.CreateWebhookEndpoint(ctx, WebhookEndpoint{URL: "https://hooks.example.com/loans", Secret: "s",
		Events: []string{"test.loan.checked-out"}}, admin)
	if err != nil {
		t.Fatal(err)
	}
	e := item(t, st, "W-1")
	if got := deliveryTypes(t, st, ep2); len(got) != 0 {
		t.Errorf("the loan endpoint got %v", got)
	}
	if got := deliveryTypes(t, st, ep); len(got) != 1 {
		t.Errorf("the endpoint for all got %v", got)
	}
	for _, id := range []string{ep, ep2} {
		if err := st.UpdateWebhookEndpoint(ctx, WebhookEndpoint{ID: id, URL: "https://hooks.example.com/x", Active: false}, admin); err != nil {
			t.Fatal(err)
		}
	}
	made := len(*changes)
	if _, err := st.UpdateEquipment(ctx, e.ID, 0, EquipmentInput{AssetTag: "W-1", Name: "Changed"}, admin); err != nil {
		t.Fatal(err)
	}
	if len(*changes) != made {
		t.Error("an event was made with no endpoint on")
	}
}

func TestWebhookSecretsAreEncrypted(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.db")
	ctx := context.Background()
	const secret = "plain-test-secret-value"

	// A database of version 0.1 holds the secret as it is.
	st := open(t, path)
	id, err := st.CreateWebhookEndpoint(ctx, WebhookEndpoint{URL: "https://hooks.example.com/in", Secret: secret}, admin)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()

	keyFile := filepath.Join(dir, "keys", "webhook-secrets.key")
	key, err := LoadOrCreateKeyFile(keyFile)
	if err != nil || len(key) != KeyFileSize {
		t.Fatalf("key %d bytes: %v", len(key), err)
	}
	if fi, err := os.Stat(keyFile); err != nil || (runtime.GOOS != "windows" && fi.Mode().Perm()&0o077 != 0) {
		t.Errorf("key file %v %v", fi, err)
	}
	if again, err := LoadOrCreateKeyFile(keyFile); err != nil || string(again) != string(key) {
		t.Errorf("the key file was not read again: %v", err)
	}

	st = open(t, path)
	if n, err := st.UseSecretKey(ctx, key); err != nil || n != 1 {
		t.Fatalf("migrated %d: %v", n, err)
	}
	if n, _ := st.UseSecretKey(ctx, key); n != 0 {
		t.Errorf("encrypted again: %d", n)
	}
	id2, err := st.CreateWebhookEndpoint(ctx, WebhookEndpoint{URL: "https://hooks.example.com/2", Secret: secret}, admin)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetWebhookSecret(ctx, id2, secret+"-2", admin); err != nil {
		t.Fatal(err)
	}
	for want, endpoint := range map[string]string{secret: id, secret + "-2": id2} {
		var stored string
		if err := st.db.QueryRowContext(ctx, "SELECT secret FROM webhook_endpoints WHERE id = ?", endpoint).Scan(&stored); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(stored, encryptedPrefix) || strings.Contains(stored, want) {
			t.Errorf("stored %q", stored)
		}
		if e, err := st.WebhookEndpoint(ctx, endpoint); err != nil || e.Secret != want || e.SecretUnreadable {
			t.Errorf("read back %q %v", e.Secret, err)
		}
	}
	// An encrypted secret is valid only for its own endpoint.
	if _, err := st.db.ExecContext(ctx, "UPDATE webhook_endpoints SET secret = (SELECT secret FROM webhook_endpoints WHERE id = ?) WHERE id = ?", id, id2); err != nil {
		t.Fatal(err)
	}
	if e, _ := st.WebhookEndpoint(ctx, id2); !e.SecretUnreadable || e.Secret != "" {
		t.Errorf("a moved secret was read: %+v", e)
	}
	// The export for the suite has no secrets, encrypted or not.
	users, data, err := st.SuiteExport(ctx)
	if err != nil {
		t.Fatal(err)
	}
	exported, _ := json.Marshal([]any{users, data})
	if strings.Contains(string(exported), secret) || strings.Contains(string(exported), encryptedPrefix) {
		t.Error("the export holds a webhook secret")
	}
	// A copy of the database with another key cannot read the secrets; the endpoints stay listed.
	if err := st.Backup(ctx, filepath.Join(dir, "copy.db")); err != nil {
		t.Fatal(err)
	}
	copyStore := open(t, filepath.Join(dir, "copy.db"))
	if _, err := copyStore.UseSecretKey(ctx, make([]byte, KeyFileSize)); err != nil {
		t.Fatal(err)
	}
	if e, err := copyStore.WebhookEndpoint(ctx, id); err != nil || !e.SecretUnreadable {
		t.Errorf("another key read the secret: %+v %v", e, err)
	}
	if list, err := copyStore.WebhookEndpoints(ctx); err != nil || len(list) != 2 {
		t.Errorf("endpoints %d %v", len(list), err)
	}
	// A broken key file is refused.
	bad := filepath.Join(dir, "bad.key")
	os.WriteFile(bad, []byte("short"), 0o600)
	if _, err := LoadOrCreateKeyFile(bad); err == nil {
		t.Error("a broken key file was accepted")
	}
}

// Migration 002 gives the endpoints that chose the old checkout event type the new one.
func TestMigrationRenamesTheCheckoutEventType(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	first, err := migrations.ReadFile("migrations/001_init.sql")
	if err != nil {
		t.Fatal(err)
	}
	const old = "fi.jsp-it.equipment-checkout.loan.checked_out.v1"
	for _, q := range []string{string(first), "PRAGMA user_version = 1",
		`INSERT INTO webhook_endpoints (id, url, secret, events, created_at, updated_at) VALUES
			('a', 'https://a.example.com', 's', '` + old + `', 'x', 'x'),
			('b', 'https://b.example.com', 's', 'fi.jsp-it.equipment-checkout.equipment.created.v1 ` + old + ` fi.jsp-it.equipment-checkout.loan.returned.v1', 'x', 'x'),
			('c', 'https://c.example.com', 's', '', 'x', 'x')`,
		"INSERT INTO idempotency_keys (principal, key, request_hash, status, body, created_at) VALUES ('p', 'k', 'h', 201, '{}', 'x')"} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	st := open(t, path)
	want := map[string]string{"a": "fi.jsp-it.equipment-checkout.loan.checked-out.v1",
		"b": "fi.jsp-it.equipment-checkout.equipment.created.v1 fi.jsp-it.equipment-checkout.loan.checked-out.v1 fi.jsp-it.equipment-checkout.loan.returned.v1",
		"c": ""}
	for id, events := range want {
		e, err := st.WebhookEndpoint(context.Background(), id)
		if err != nil || strings.Join(e.Events, " ") != events {
			t.Errorf("%s: %q %v", id, e.Events, err)
		}
	}
	var etag string
	if err := st.db.QueryRow("SELECT etag FROM idempotency_keys").Scan(&etag); err != nil || etag != "" {
		t.Errorf("etag %q %v", etag, err)
	}
}

// Migration 006 marks the example report that was added before it, and no report that a person made.
func TestMigrationMarksTheExampleReport(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	var queries []string
	for _, name := range []string{"001_init", "002_interop", "003_problems_and_due_dates", "004_inventory", "005_audit_by_time"} {
		b, err := migrations.ReadFile("migrations/" + name + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		queries = append(queries, string(b))
	}
	queries = append(queries, "PRAGMA user_version = 5",
		"INSERT INTO equipment (id, asset_tag, name, condition, status, created_at, updated_at, demo) VALUES ('e', 'D-1', 'Tablet', 'good', 'active', 'x', 'x', 1)",
		`INSERT INTO equipment_problems (id, equipment_id, kind, source_app, source_title, source_url, reported_at, demo) VALUES
			('example', 'e', 'broken', 'handover-log', 'Evening shift handover', '', 'x', 1),
			('older', 'e', 'missing', 'handover-log', 'Evening shift handover', '', 'x', 1),
			('person', 'e', 'broken', 'handover-log', 'Handover', 'https://handovers.example.com/7', 'x', 1)`)
	for _, q := range queries {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	st := open(t, path)
	if err := st.SetDemoLinks(context.Background(), map[string]string{"handover-evening": "https://handovers.example.com/1"}); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"example": "https://handovers.example.com/1", "older": "", "person": "https://handovers.example.com/7"} {
		if p, err := st.ProblemByID(context.Background(), id); err != nil || p.SourceURL != want {
			t.Errorf("%s: %q, %v", id, p.SourceURL, err)
		}
	}
}
