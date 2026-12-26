package web

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

func TestDemoLinks(t *testing.T) {
	e, p := newSSOEnv(t, true)
	ctx := context.Background()
	admin, staff := adminToken(t, p), staffToken(t, p)
	put := func(token, body string) int {
		resp, _ := suiteCall(e, http.MethodPut, "/api/suite/demo/links", token, []byte(body))
		return resp.StatusCode
	}
	report := func(itemID, url string) store.Problem {
		pr, _, _, err := e.st.ReportProblem(ctx, store.ProblemInput{EquipmentID: itemID, Kind: domain.ProblemBroken, Note: "x",
			SourceApp: "handover-log", SourceTitle: "Evening shift handover", SourceURL: url, IdempotencyKey: url}, store.SystemActor)
		if err != nil {
			t.Fatal(err)
		}
		return pr
	}
	suiteCall(e, http.MethodPost, "/api/suite/demo", admin, nil, "Accept-Language", "en")
	tablet, err := e.st.EquipmentByTag(ctx, "DEMO-TB-02")
	if err != nil {
		t.Fatal(err)
	}
	// Reports that people made must keep their own links: on a real item, and on the same example item.
	const own, handover = "https://handovers.example.test/handovers/77", "https://handovers.example.test/handovers/1"
	real, onExample := report(e.realItem("REAL-1").ID, own), report(tablet.ID, own+"0")

	many := func(n int) string {
		list := make([]string, n)
		for i := range list {
			list[i] = fmt.Sprintf(`"key-%d": "https://x.example.test/%d"`, i, i)
		}
		return `{"links": {` + strings.Join(list, ",") + `}}`
	}
	body := fmt.Sprintf(`{"links": {"handover-evening": %q, "something-new": "https://x.example.test/", "": "https://x.example.test/"}}`, handover)
	for name, c := range map[string]struct {
		token, body string
		status      int
	}{
		"no token":       {"", body, http.StatusUnauthorized},
		"not an admin":   {staff, body, http.StatusForbidden},
		"not JSON":       {admin, "links", http.StatusBadRequest},
		"no links":       {admin, "{}", http.StatusBadRequest},
		"wrong shape":    {admin, `{"links": ["https://x.example.test/"]}`, http.StatusBadRequest},
		"not a text":     {admin, `{"links": {"handover-evening": 5}}`, http.StatusBadRequest},
		"a script":       {admin, `{"links": {"handover-evening": "javascript:alert(1)"}}`, http.StatusBadRequest},
		"a path":         {admin, `{"links": {"unknown": "/handovers/1"}}`, http.StatusBadRequest},
		"too long":       {admin, `{"links": {"handover-evening": "https://x.example.test/` + strings.Repeat("a", 2000) + `"}}`, http.StatusBadRequest},
		"too many links": {admin, many(101), http.StatusBadRequest},
		"unknown links":  {admin, many(100), http.StatusOK},
	} {
		if status := put(c.token, c.body); status != c.status {
			t.Errorf("%s: status %d, want %d", name, status, c.status)
		}
	}

	// links maps the example data's own reports to their links, and checks the reports that people made.
	links := func() map[domain.ProblemKind]string {
		out := map[domain.ProblemKind]string{}
		items, err := e.st.ListEquipment(ctx, store.EquipmentFilter{})
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range items {
			problems, _ := e.st.Problems(ctx, it.ID)
			for _, pr := range problems {
				switch {
				case pr.ID == real.ID || pr.ID == onExample.ID:
					if !strings.HasPrefix(pr.SourceURL, own) {
						t.Errorf("a person's report got the link %q", pr.SourceURL)
					}
				case pr.SourceApp == "handover-log":
					out[pr.Kind] = pr.SourceURL
				}
			}
		}
		return out
	}
	if l := links(); len(l) != 2 || l[domain.ProblemBroken] != "" || l[domain.ProblemMissing] != "" {
		t.Fatalf("before the links: %v", l)
	}
	for range 2 { // setting them twice is the same as once
		if status := put(admin, body); status != http.StatusOK {
			t.Fatalf("setting the links: status %d", status)
		}
	}
	// The older report is from another handover, which has no example.
	if l := links(); l[domain.ProblemBroken] != handover || l[domain.ProblemMissing] != "" {
		t.Errorf("links: %v", l)
	}
	if _, page := e.login("admin@example.com").get("/equipment/" + tablet.ID); !strings.Contains(page, `href="`+handover+`"`) {
		t.Error("the link is not on the item's page")
	}

	// New example data starts without links.
	suiteCall(e, http.MethodPost, "/api/suite/demo", admin, nil)
	if l := links(); len(l) != 2 || l[domain.ProblemBroken] != "" {
		t.Errorf("after replacing the example data: %v", l)
	}
}
