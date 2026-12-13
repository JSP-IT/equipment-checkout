package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/JSP-IT/equipment-checkout/api"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

// The OpenAPI document's examples are valid against its schemas, as the JSP-IT interoperability standard asks, and
// the answers of the running API are valid against the same schemas. Error examples also match the standard's
// error format, and event examples the standard's event envelope and the register's schema of their type.

// openAPIBase is the URL the OpenAPI document is known by to the schema compiler. Nothing is fetched from it.
const openAPIBase = "https://equipment-checkout.invalid/api/v1/openapi.json"

// openAPI holds the parsed document and compiles the schemas at its locations.
type openAPI struct {
	t   *testing.T
	doc map[string]any
	c   *jsonschema.Compiler
}

func loadOpenAPI(t *testing.T) *openAPI {
	t.Helper()
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(api.OpenAPI))
	if err != nil {
		t.Fatal(err)
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.AssertFormat()
	if err := c.AddResource(openAPIBase, doc); err != nil {
		t.Fatal(err)
	}
	return &openAPI{t: t, doc: doc.(map[string]any), c: c}
}

// schemaAt compiles the schema at a location of the document, given as JSON Pointer tokens.
func (o *openAPI) schemaAt(tokens ...string) *jsonschema.Schema {
	o.t.Helper()
	escaped := make([]string, len(tokens))
	for i, tok := range tokens {
		escaped[i] = url.PathEscape(strings.NewReplacer("~", "~0", "/", "~1").Replace(tok))
	}
	s, err := o.c.Compile(openAPIBase + "#/" + strings.Join(escaped, "/"))
	if err != nil {
		o.t.Fatalf("schema at /%s: %v", strings.Join(tokens, "/"), err)
	}
	return s
}

// resolve follows a local $ref (#/components/...) of the document.
func (o *openAPI) resolve(v any) any {
	o.t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	ref, ok := m["$ref"].(string)
	if !ok {
		return v
	}
	var cur any = o.doc
	for _, tok := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
		tok = strings.NewReplacer("~1", "/", "~0", "~").Replace(tok)
		next, ok := cur.(map[string]any)[tok]
		if !ok {
			o.t.Fatalf("unresolved $ref %s", ref)
		}
		cur = next
	}
	return o.resolve(cur)
}

// example is an example of the document with where it is and the schema it must match.
type example struct {
	where   string
	mediaTy string
	value   any
	schema  *jsonschema.Schema
}

// mediaExamples returns the examples of a content map (media type to media type object) at a location.
func (o *openAPI) mediaExamples(content any, where []string) []example {
	o.t.Helper()
	var out []example
	cm, _ := content.(map[string]any)
	for mt, raw := range cm {
		media := raw.(map[string]any)
		if _, ok := media["schema"]; !ok {
			continue
		}
		loc := append(append([]string{}, where...), "content", mt)
		var values []any
		if v, ok := media["example"]; ok {
			values = append(values, v)
		}
		if exs, ok := media["examples"].(map[string]any); ok {
			for _, ex := range exs {
				values = append(values, o.resolve(ex).(map[string]any)["value"])
			}
		}
		if len(values) == 0 {
			continue
		}
		schema := o.schemaAt(append(loc, "schema")...)
		for _, v := range values {
			out = append(out, example{where: strings.Join(loc, "/"), mediaTy: mt, value: v, schema: schema})
		}
	}
	return out
}

// examples collects every media type example of the document: request bodies and responses of the paths and
// webhooks, and the shared responses.
func (o *openAPI) examples() (all []example, withoutExample []string) {
	o.t.Helper()
	operations := func(section string) {
		for path, item := range o.doc[section].(map[string]any) {
			for method, raw := range item.(map[string]any) {
				op, ok := raw.(map[string]any)
				if !ok || method == "parameters" {
					continue
				}
				if rb, ok := op["requestBody"].(map[string]any); ok {
					where := []string{section, path, method, "requestBody"}
					exs := o.mediaExamples(rb["content"], where)
					if len(exs) == 0 {
						withoutExample = append(withoutExample, strings.Join(where, "/"))
					}
					all = append(all, exs...)
				}
				for status, raw := range op["responses"].(map[string]any) {
					resp := raw.(map[string]any)
					if _, isRef := resp["$ref"]; isRef || resp["content"] == nil {
						continue
					}
					where := []string{section, path, method, "responses", status}
					exs := o.mediaExamples(resp["content"], where)
					if len(exs) == 0 && path != "/openapi.json" {
						withoutExample = append(withoutExample, strings.Join(where, "/"))
					}
					all = append(all, exs...)
				}
			}
		}
	}
	operations("paths")
	operations("webhooks")
	responses := o.doc["components"].(map[string]any)["responses"].(map[string]any)
	for name, raw := range responses {
		where := []string{"components", "responses", name}
		exs := o.mediaExamples(raw.(map[string]any)["content"], where)
		if len(exs) == 0 {
			withoutExample = append(withoutExample, strings.Join(where, "/"))
		}
		all = append(all, exs...)
	}
	sort.Strings(withoutExample)
	return all, withoutExample
}

func TestOpenAPIExamplesMatchTheirSchemas(t *testing.T) {
	o := loadOpenAPI(t)
	all, without := o.examples()
	if len(without) > 0 {
		t.Errorf("without an example: %s", strings.Join(without, ", "))
	}
	if len(all) < 30 {
		t.Fatalf("found only %d examples", len(all))
	}
	events := 0
	for _, ex := range all {
		if err := ex.schema.Validate(ex.value); err != nil {
			t.Errorf("%s: the example does not match its schema: %v", ex.where, err)
		}
		switch ex.mediaTy {
		case "application/problem+json":
			if err := standardErrorSchema(t).Validate(ex.value); err != nil {
				t.Errorf("%s: not the standard's error format: %v", ex.where, err)
			}
		case "application/cloudevents+json":
			events++
			eventType, _ := ex.value.(map[string]any)["type"].(string)
			name := strings.TrimPrefix(eventType, "fi.jsp-it.equipment-checkout.")
			for _, s := range []*jsonschema.Schema{eventSchema(t, "standard/event.schema.json", "standard/common.schema.json"), eventSchema(t, name+".schema.json")} {
				if err := s.Validate(ex.value); err != nil {
					t.Errorf("%s: %v", ex.where, err)
				}
			}
		}
	}
	if events < 2 {
		t.Errorf("found %d event examples", events)
	}

	// Parameter and header examples match their schemas too.
	components := o.doc["components"].(map[string]any)
	for _, section := range []string{"parameters", "headers"} {
		for name, raw := range components[section].(map[string]any) {
			if v, ok := raw.(map[string]any)["example"]; ok {
				if err := o.schemaAt("components", section, name, "schema").Validate(v); err != nil {
					t.Errorf("%s %s: %v", section, name, err)
				}
			}
		}
	}

	// The check would see a wrong example.
	if err := o.schemaAt("components", "schemas", "EquipmentPage").Validate(map[string]any{"items": []any{}}); err == nil {
		t.Error("a page without nextCursor passed")
	}
	if err := o.schemaAt("components", "schemas", "Problem").Validate(map[string]any{"type": "about:blank", "title": "Not Found",
		"status": json.Number("404"), "error": "Not Found", "message": "x", "code": "not_found"}); err == nil {
		t.Error("a problem with an error code that is not snake_case passed")
	}
}

// eventSchema compiles a schema of docs/events with the other files it refers to.
func eventSchema(t *testing.T, file string, refs ...string) *jsonschema.Schema {
	t.Helper()
	dir := filepath.Join("..", "..", "docs", "events")
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.AssertFormat()
	for _, f := range refs {
		abs, _ := filepath.Abs(filepath.Join(dir, f))
		if _, err := c.Compile(abs); err != nil {
			t.Fatal(err)
		}
	}
	abs, _ := filepath.Abs(filepath.Join(dir, file))
	s, err := c.Compile(abs)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// TestAPIAnswersMatchTheOpenAPISchemas checks real answers of the API against the schemas of the document.
func TestAPIAnswersMatchTheOpenAPISchemas(t *testing.T) {
	o := loadOpenAPI(t)
	e := newEnv(t)
	w := e.apiToken(store.AccessWrite)
	item := e.realItem("OAS-1")

	check := func(path, method, status string, resp *http.Response, body []byte) {
		t.Helper()
		if strconv.Itoa(resp.StatusCode) != status {
			t.Fatalf("%s %s: status %s, want %s: %s", method, path, resp.Status, status, body)
		}
		op := o.doc["paths"].(map[string]any)[path].(map[string]any)[method].(map[string]any)
		r := o.resolve(op["responses"].(map[string]any)[status]).(map[string]any)
		mt := strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0])
		if _, ok := r["content"].(map[string]any)[mt]; !ok {
			t.Fatalf("%s %s %s: %s is not documented", method, path, status, mt)
		}
		var tokens []string
		if _, isRef := op["responses"].(map[string]any)[status].(map[string]any)["$ref"]; isRef {
			ref := op["responses"].(map[string]any)[status].(map[string]any)["$ref"].(string)
			tokens = strings.Split(strings.TrimPrefix(ref, "#/"), "/")
		} else {
			tokens = []string{"paths", path, method, "responses", status}
		}
		v, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if err := o.schemaAt(append(tokens, "content", mt, "schema")...).Validate(v); err != nil {
			t.Errorf("%s %s %s: %v: %s", method, path, status, err, body)
		}
	}

	var created struct {
		ID string `json:"id"`
	}
	resp, body := w.call(http.MethodPost, "/api/v1/equipment", map[string]any{"assetTag": "OAS-2", "name": "Tripod", "unknownField": 1})
	check("/equipment", "post", "201", resp, body)
	json.Unmarshal(body, &created)
	resp, body = w.call(http.MethodGet, "/api/v1/equipment/"+created.ID, nil)
	check("/equipment/{id}", "get", "200", resp, body)
	resp, body = w.call(http.MethodPatch, "/api/v1/equipment/"+created.ID, map[string]any{"location": "Shelf 1"}, "If-Match", `"1"`)
	check("/equipment/{id}", "patch", "200", resp, body)
	resp, body = w.call(http.MethodPatch, "/api/v1/equipment/"+created.ID, map[string]any{"location": "Shelf 2"}, "If-Match", `"1"`)
	check("/equipment/{id}", "patch", "412", resp, body)
	resp, body = w.call(http.MethodGet, "/api/v1/equipment?limit=1", nil)
	check("/equipment", "get", "200", resp, body)
	resp, body = w.call(http.MethodGet, "/api/v1/equipment?limit=x", nil)
	check("/equipment", "get", "400", resp, body)
	resp, body = w.call(http.MethodPost, "/api/v1/equipment", map[string]any{"name": ""}, "Accept-Language", "fi")
	check("/equipment", "post", "422", resp, body)
	resp, body = w.call(http.MethodGet, "/api/v1/categories", nil)
	check("/categories", "get", "200", resp, body)
	resp, body = w.call(http.MethodGet, "/api/v1/availability", nil)
	check("/availability", "get", "200", resp, body)

	var loan struct {
		ID string `json:"id"`
	}
	resp, body = w.call(http.MethodPost, "/api/v1/loans", map[string]any{"equipmentId": item.ID, "borrower": map[string]any{"name": "Sample Student", "reference": "OAS-B"}})
	check("/loans", "post", "201", resp, body)
	json.Unmarshal(body, &loan)
	resp, body = w.call(http.MethodPost, "/api/v1/loans", map[string]any{"equipmentId": item.ID, "borrower": map[string]any{"name": "Other", "reference": "OAS-C"}})
	check("/loans", "post", "409", resp, body)
	resp, body = w.call(http.MethodGet, "/api/v1/loans", nil)
	check("/loans", "get", "200", resp, body)
	resp, body = w.call(http.MethodPost, "/api/v1/loans/"+loan.ID+"/extend", map[string]any{"dueDate": testToday.AddDays(20).String()})
	check("/loans/{id}/extend", "post", "200", resp, body)
	resp, body = w.call(http.MethodPost, "/api/v1/loans/"+loan.ID+"/return", map[string]any{"condition": "fair"})
	check("/loans/{id}/return", "post", "200", resp, body)
	resp, body = w.call(http.MethodGet, "/api/v1/loans/"+loan.ID, nil)
	check("/loans/{id}", "get", "200", resp, body)
	resp, body = w.call(http.MethodGet, "/api/v1/borrowers", nil)
	check("/borrowers", "get", "200", resp, body)
	resp, body = w.call(http.MethodPost, "/api/v1/borrowers", map[string]any{"name": "Group A", "reference": "OAS-G"})
	check("/borrowers", "post", "201", resp, body)
	resp, body = w.call(http.MethodGet, "/api/v1/borrowers/"+loan.ID, nil)
	check("/borrowers/{id}", "get", "404", resp, body)
	resp, body = (apiClient{e: e, token: "eqc_not-a-token"}).call(http.MethodGet, "/api/v1/loans", nil)
	check("/loans", "get", "401", resp, body)
	r := e.apiToken(store.AccessRead)
	resp, body = r.call(http.MethodPost, "/api/v1/borrowers", map[string]any{"name": "No"})
	check("/borrowers", "post", "403", resp, body)

	resp, body = r.call(http.MethodGet, "/api/v1/inventory/items?limit=3", nil)
	check("/inventory/items", "get", "200", resp, body)
	resp, body = w.call(http.MethodPost, "/api/v1/inventory/counts", map[string]any{"countedAt": testNow.Add(-time.Hour).Format(time.RFC3339),
		"location": "Storage room", "app": "stock-counter", "found": []string{item.ID}, "missing": []string{created.ID}, "unknown": []string{"OAS-X"}},
		"Idempotency-Key", "oas-count")
	check("/inventory/counts", "post", "201", resp, body)
	var count struct {
		ID string `json:"id"`
	}
	json.Unmarshal(body, &count)
	resp, body = w.call(http.MethodPost, "/api/v1/inventory/counts", map[string]any{"found": []string{"not-an-id"}})
	check("/inventory/counts", "post", "422", resp, body)
	resp, body = r.call(http.MethodPost, "/api/v1/inventory/counts", map[string]any{"found": []string{item.ID}})
	check("/inventory/counts", "post", "403", resp, body)
	resp, body = r.call(http.MethodGet, "/api/v1/inventory/counts/"+count.ID, nil)
	check("/inventory/counts/{id}", "get", "200", resp, body)
	resp, body = r.call(http.MethodGet, "/api/v1/inventory/counts/"+item.ID, nil)
	check("/inventory/counts/{id}", "get", "404", resp, body)
}
