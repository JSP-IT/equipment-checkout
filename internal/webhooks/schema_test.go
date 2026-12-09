package webhooks

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

// The JSON schemas of the events in docs/events are part of the documented contract: every event the register
// sends must match its schema, and every event type must have one.
func TestEventsMatchTheirSchemas(t *testing.T) {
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
	pub := &Publisher{Store: st, Source: Source(installation), Now: func() time.Time { return now }}
	publish := func(typ, subject string, data any) {
		t.Helper()
		if err := pub.Publish(ctx, typ, subject, data); err != nil {
			t.Fatal(err)
		}
	}

	catID, err := st.SaveCategory(ctx, store.Category{Name: "Tools", LoanDays: 3}, store.SystemActor)
	if err != nil {
		t.Fatal(err)
	}
	drill, err := st.CreateEquipment(ctx, store.EquipmentInput{AssetTag: "TL-1", Name: "Cordless drill", CategoryID: catID,
		Condition: domain.ConditionGood, Status: domain.StatusActive, ExternalRef: "INV-1"}, store.SystemActor)
	if err != nil {
		t.Fatal(err)
	}
	tent, err := st.CreateEquipment(ctx, store.EquipmentInput{AssetTag: "EV-1", Name: "Tent", Condition: domain.ConditionNew,
		Status: domain.StatusActive}, store.SystemActor)
	if err != nil {
		t.Fatal(err)
	}
	publish(EquipmentCreated, drill.ID, EquipmentOf(drill))
	publish(EquipmentCreated, tent.ID, EquipmentOf(tent)) // without a category
	b, err := st.CreateBorrower(ctx, store.BorrowerInput{Name: "Scout Group", Active: true}, store.SystemActor)
	if err != nil {
		t.Fatal(err)
	}
	l, err := st.Checkout(ctx, store.CheckoutInput{EquipmentID: drill.ID, BorrowerID: b.ID, DueDate: today.AddDays(1), ExternalRef: "BK-7"}, store.SystemActor)
	if err != nil {
		t.Fatal(err)
	}
	publish(LoanCheckedOut, l.ID, LoanOf(l, today))
	onLoan, _ := st.EquipmentByID(ctx, drill.ID)
	publish(EquipmentUpdated, drill.ID, EquipmentOf(onLoan)) // with the open loan
	if l, err = st.Extend(ctx, l.ID, today.AddDays(2), store.SystemActor); err != nil {
		t.Fatal(err)
	}
	publish(LoanExtended, l.ID, LoanOf(l, today))
	publish(LoanOverdue, l.ID, LoanOf(l, today.AddDays(3)))
	if l, err = st.Return(ctx, l.ID, domain.ConditionFair, "", store.SystemActor); err != nil {
		t.Fatal(err)
	}
	publish(LoanReturned, l.ID, LoanOf(l, today))
	publish(EquipmentDeleted, tent.ID, map[string]any{"id": tent.ID, "assetTag": tent.AssetTag}) // as the handlers send it
	eps, _ := st.WebhookEndpoints(ctx)
	if err := pub.PublishTest(ctx, eps[0].ID, map[string]any{"message": "This is a test event from Equipment Checkout."}); err != nil {
		t.Fatal(err)
	}

	deliveries, err := st.WebhookDeliveries(ctx, eps[0].ID, 100)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, d := range deliveries {
		name := strings.TrimSuffix(strings.TrimPrefix(d.EventType, "fi.jsp-it."+App+"."), ".v1")
		schema := loadSchema(t, name)
		var ev any
		if err := json.Unmarshal(d.Payload, &ev); err != nil {
			t.Fatal(err)
		}
		for _, e := range validate(schema, schema, ev, "event") {
			t.Errorf("%s: %s", d.EventType, e)
		}
		seen[d.EventType] = true
	}
	for _, typ := range append(Types, WebhookTest) {
		if !seen[typ] {
			t.Errorf("no event of type %s was checked", typ)
		}
	}
	files, _ := filepath.Glob(filepath.Join("..", "..", "docs", "events", "*.schema.json"))
	if len(files) != len(Types)+1 {
		t.Errorf("%d schema files for %d event types", len(files), len(Types)+1)
	}
}

func TestSchemaCheckFindsMismatches(t *testing.T) {
	s := loadSchema(t, "loan.returned")
	for name, ev := range map[string]string{
		"extra field":  `{"specversion":"1.0","id":"x","extra":1}`,
		"wrong const":  `{"specversion":"0.3"}`,
		"wrong type":   `{"data":{"daysOverdue":"3"}}`,
		"bad enum":     `{"data":{"state":"lost"}}`,
		"bad format":   `{"time":"yesterday"}`,
		"bad oneOf":    `{"data":{"returnCondition":"broken"}}`,
		"missing data": `{}`,
	} {
		var v any
		json.Unmarshal([]byte(ev), &v)
		if len(validate(s, s, v, "event")) == 0 {
			t.Errorf("%s: no problem found", name)
		}
	}
}

func loadSchema(t *testing.T, name string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "events", name+".v1.schema.json"))
	if err != nil {
		t.Fatalf("no schema: %v", err)
	}
	var s map[string]any
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return s
}

// validate checks v against the parts of JSON Schema that the event schemas use: $ref to $defs, oneOf, const,
// enum, type, pattern, the uuid, date and date-time formats, minimum, properties, required and
// additionalProperties false. It returns the problems found.
func validate(root, s map[string]any, v any, at string) []string {
	if ref, ok := s["$ref"].(string); ok {
		name := strings.TrimPrefix(ref, "#/$defs/")
		def, ok := root["$defs"].(map[string]any)[name].(map[string]any)
		if !ok {
			return []string{at + ": unknown $ref " + ref}
		}
		return validate(root, def, v, at)
	}
	if alts, ok := s["oneOf"].([]any); ok {
		n := 0
		for _, a := range alts {
			if len(validate(root, a.(map[string]any), v, at)) == 0 {
				n++
			}
		}
		if n != 1 {
			return []string{fmt.Sprintf("%s: %v matches %d of oneOf", at, v, n)}
		}
		return nil
	}
	var errs []string
	if c, ok := s["const"]; ok && !reflect.DeepEqual(c, v) {
		errs = append(errs, fmt.Sprintf("%s: %v is not %v", at, v, c))
	}
	if enum, ok := s["enum"].([]any); ok {
		found := false
		for _, e := range enum {
			found = found || reflect.DeepEqual(e, v)
		}
		if !found {
			errs = append(errs, fmt.Sprintf("%s: %v is not in %v", at, v, enum))
		}
	}
	if typ, ok := s["type"]; ok {
		types, _ := typ.([]any)
		if str, ok := typ.(string); ok {
			types = []any{str}
		}
		found := false
		for _, want := range types {
			found = found || jsonType(v, want.(string))
		}
		if !found {
			return append(errs, fmt.Sprintf("%s: %v is not of type %v", at, v, typ))
		}
	}
	if str, ok := v.(string); ok {
		if p, ok := s["pattern"].(string); ok && !regexp.MustCompile(p).MatchString(str) {
			errs = append(errs, fmt.Sprintf("%s: %q does not match %s", at, str, p))
		}
		var err error
		switch s["format"] {
		case "uuid":
			if !store.ValidID(str) {
				err = fmt.Errorf("not a UUID")
			}
		case "date":
			_, err = domain.ParseDate(str)
		case "date-time":
			_, err = time.Parse(time.RFC3339, str)
		}
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %q: %v", at, str, err))
		}
	}
	if n, ok := v.(float64); ok {
		if m, ok := s["minimum"].(float64); ok && n < m {
			errs = append(errs, fmt.Sprintf("%s: %v is below %v", at, n, m))
		}
	}
	if obj, ok := v.(map[string]any); ok {
		props, _ := s["properties"].(map[string]any)
		for _, r := range asStrings(s["required"]) {
			if _, ok := obj[r]; !ok {
				errs = append(errs, at+": missing "+r)
			}
		}
		for k, val := range obj {
			ps, ok := props[k].(map[string]any)
			if !ok {
				if s["additionalProperties"] == false {
					errs = append(errs, at+": unexpected "+k)
				}
				continue
			}
			errs = append(errs, validate(root, ps, val, at+"."+k)...)
		}
	}
	return errs
}

func jsonType(v any, want string) bool {
	switch x := v.(type) {
	case nil:
		return want == "null"
	case string:
		return want == "string"
	case bool:
		return want == "boolean"
	case float64:
		return want == "number" || (want == "integer" && x == float64(int64(x)))
	case map[string]any:
		return want == "object"
	case []any:
		return want == "array"
	}
	return false
}

func asStrings(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, x := range list {
		out = append(out, x.(string))
	}
	return out
}
