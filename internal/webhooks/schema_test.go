package webhooks

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

// Every event the register sends is checked with a JSON Schema 2020-12 validator against two schemas: the
// interoperability standard's event envelope (docs/events/standard/event.schema.json with common.schema.json,
// copied from the standard 1.0.0), and the register's own schema of the event type (docs/events), which also fixes
// the data. The events are made the way the register makes them: by the store's changes, in their transactions.

var eventsDir = filepath.Join("..", "..", "docs", "events")

// compileSchema compiles the schema in file, with the other files as the resources it refers to.
func compileSchema(t *testing.T, file string, refs ...string) *jsonschema.Schema {
	t.Helper()
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.AssertFormat()
	for _, f := range append([]string{file}, refs...) {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		abs, err := filepath.Abs(f)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.AddResource(abs, doc); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	abs, _ := filepath.Abs(file)
	s, err := c.Compile(abs)
	if err != nil {
		t.Fatalf("%s: %v", file, err)
	}
	return s
}

// standardEventSchema is the standard's event envelope.
func standardEventSchema(t *testing.T) *jsonschema.Schema {
	return compileSchema(t, filepath.Join(eventsDir, "standard", "event.schema.json"), filepath.Join(eventsDir, "standard", "common.schema.json"))
}

// typeSchema is the register's schema of an event type, by its file name: loan.checked-out for
// fi.jsp-it.equipment-checkout.loan.checked-out.v1.
func typeSchema(t *testing.T, eventType string) *jsonschema.Schema {
	name := strings.TrimPrefix(eventType, "fi.jsp-it."+App+".")
	return compileSchema(t, filepath.Join(eventsDir, name+".schema.json"))
}

func instance(t *testing.T, payload []byte) any {
	t.Helper()
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// checkEvent validates an event's exact bytes against both schemas and the rule that a schema cannot express:
// the app ID in the source and in the type agree.
func checkEvent(t *testing.T, standard *jsonschema.Schema, payload []byte) []string {
	t.Helper()
	var problems []string
	v := instance(t, payload)
	if err := standard.Validate(v); err != nil {
		problems = append(problems, "standard: "+err.Error())
	}
	var ev Event
	if err := json.Unmarshal(payload, &ev); err != nil {
		return append(problems, err.Error())
	}
	if !strings.HasPrefix(ev.Source, "urn:jsp-it:"+App+":") || !strings.HasPrefix(ev.Type, "fi.jsp-it."+App+".") {
		problems = append(problems, "source and type name other apps: "+ev.Source+" "+ev.Type)
	}
	if _, err := os.Stat(filepath.Join(eventsDir, strings.TrimPrefix(ev.Type, "fi.jsp-it."+App+".")+".schema.json")); err != nil {
		return append(problems, "no schema for "+ev.Type)
	}
	if err := typeSchema(t, ev.Type).Validate(v); err != nil {
		problems = append(problems, ev.Type+": "+err.Error())
	}
	return problems
}

func TestEventsMatchTheStandardAndTheirSchemas(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	st.Now = func() time.Time { return now }
	today := domain.DateOf(now, time.UTC)
	if _, err := st.CreateWebhookEndpoint(ctx, store.WebhookEndpoint{URL: "https://hooks.example.com/in", Secret: NewSecret(), Active: true},
		store.SystemActor); err != nil {
		t.Fatal(err)
	}
	installation, err := st.InstallationID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pub := &Publisher{Store: st, Source: Source(installation), Location: time.UTC, Now: func() time.Time { return now }}
	pub.Attach()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	catID, err := st.SaveCategory(ctx, store.Category{Name: "Tools", LoanDays: 3}, store.SystemActor)
	must(err)
	drill, err := st.CreateEquipment(ctx, store.EquipmentInput{AssetTag: "TL-1", Name: "Cordless drill", CategoryID: catID,
		Condition: domain.ConditionGood, Status: domain.StatusActive, ExternalRef: "INV-1"}, store.SystemActor)
	must(err)
	tent, err := st.CreateEquipment(ctx, store.EquipmentInput{AssetTag: "EV-1", Name: "Tent", Condition: domain.ConditionNew,
		Status: domain.StatusActive}, store.SystemActor) // without a category
	must(err)
	b, err := st.CreateBorrower(ctx, store.BorrowerInput{Name: "Scout Group", Active: true}, store.SystemActor)
	must(err)
	l, err := st.Checkout(ctx, store.CheckoutInput{EquipmentID: drill.ID, BorrowerID: b.ID, DueDate: today.AddDays(1), ExternalRef: "BK-7"}, store.SystemActor)
	must(err)
	_, err = st.UpdateEquipment(ctx, drill.ID, 0, store.EquipmentInput{AssetTag: "TL-1", Name: "Cordless drill", CategoryID: catID,
		Location: "Van 2", Condition: domain.ConditionGood, Status: domain.StatusActive, ExternalRef: "INV-1"}, store.SystemActor) // with the open loan
	must(err)
	_, err = st.Extend(ctx, l.ID, today.AddDays(2), store.SystemActor)
	must(err)
	_, err = pub.PublishOverdue(ctx, today.AddDays(3))
	must(err)
	_, err = st.Return(ctx, l.ID, domain.ConditionFair, "", store.SystemActor)
	must(err)
	must(st.DeleteEquipment(ctx, tent.ID, store.SystemActor))
	eps, _ := st.WebhookEndpoints(ctx)
	must(pub.PublishTest(ctx, eps[0].ID, map[string]any{"message": "This is a test event from Equipment Checkout."}))

	deliveries, err := st.WebhookDeliveries(ctx, eps[0].ID, 100)
	must(err)
	standard := standardEventSchema(t)
	seen := map[string]bool{}
	for _, d := range deliveries {
		for _, p := range checkEvent(t, standard, d.Payload) {
			t.Errorf("%s: %s", d.EventType, p)
		}
		seen[d.EventType] = true
	}
	for _, typ := range append(Types, WebhookTest) {
		if !seen[typ] {
			t.Errorf("no event of type %s was checked", typ)
		}
	}
	files, _ := filepath.Glob(filepath.Join(eventsDir, "*.schema.json"))
	if len(files) != len(Types)+1 {
		t.Errorf("%d schema files for %d event types", len(files), len(Types)+1)
	}
}

// TestSchemasRefuseWrongEvents makes sure that the checks above can fail.
func TestSchemasRefuseWrongEvents(t *testing.T) {
	standard := standardEventSchema(t)
	valid := map[string]any{"specversion": "1.0", "id": "0f8e5c2a-3b4d-4e6f-8a1b-2c3d4e5f6a7b",
		"source": "urn:jsp-it:equipment-checkout:5b1f0c0e-8d7a-4f61-9a43-2f0d6c1e9b77", "type": LoanReturned,
		"time": "2026-12-09T08:30:00Z", "subject": "9a7e2c51-0f1b-4d1e-8c55-3a8f0e2b6d41", "datacontenttype": "application/json",
		"data": map[string]any{"id": "9a7e2c51-0f1b-4d1e-8c55-3a8f0e2b6d41",
			"equipment": map[string]any{"id": "1c2d3e4f-5a6b-4c7d-8e9f-0a1b2c3d4e5f", "assetTag": "TL-1", "name": "Drill"},
			"borrower":  map[string]any{"id": "2c2d3e4f-5a6b-4c7d-8e9f-0a1b2c3d4e5f"}, "checkedOutAt": "2026-12-01T08:00:00Z",
			"dueDate": "2026-12-08", "returnedAt": "2026-12-09T08:30:00Z", "state": "returned", "daysOverdue": 0,
			"returnCondition": "fair", "externalRef": ""}}
	encode := func(change func(map[string]any)) []byte {
		raw, _ := json.Marshal(valid)
		var ev map[string]any
		json.Unmarshal(raw, &ev)
		if change != nil {
			change(ev)
		}
		out, _ := json.Marshal(ev)
		return out
	}
	if p := checkEvent(t, standard, encode(nil)); len(p) != 0 {
		t.Fatalf("the valid event is refused: %v", p)
	}
	data := func(ev map[string]any) map[string]any { return ev["data"].(map[string]any) }
	for name, change := range map[string]func(map[string]any){
		"wrong specversion":       func(ev map[string]any) { ev["specversion"] = "0.3" },
		"underscore in the type":  func(ev map[string]any) { ev["type"] = "fi.jsp-it.equipment-checkout.loan.checked_out.v1" },
		"unversioned type":        func(ev map[string]any) { ev["type"] = "fi.jsp-it.equipment-checkout.loan.returned" },
		"local time":              func(ev map[string]any) { ev["time"] = "2026-12-09T10:30:00+02:00" },
		"missing subject":         func(ev map[string]any) { delete(ev, "subject") },
		"URL as source":           func(ev map[string]any) { ev["source"] = "https://checkout.example.com" },
		"another app's source":    func(ev map[string]any) { ev["source"] = "urn:jsp-it:handover-log:5b1f0c0e-8d7a-4f61-9a43-2f0d6c1e9b77" },
		"extension of wrong type": func(ev map[string]any) { ev["traceparent"] = map[string]any{} },
		"wrong data type":         func(ev map[string]any) { data(ev)["daysOverdue"] = "3" },
		"bad enum":                func(ev map[string]any) { data(ev)["state"] = "lost" },
		"bad oneOf":               func(ev map[string]any) { data(ev)["returnCondition"] = "broken" },
		"extra data field":        func(ev map[string]any) { data(ev)["borrowerEmail"] = "someone@example.com" },
		"bad date":                func(ev map[string]any) { data(ev)["dueDate"] = "8.12.2026" },
	} {
		if p := checkEvent(t, standard, encode(change)); len(p) == 0 {
			t.Errorf("%s: no problem found", name)
		}
	}
}
