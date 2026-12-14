package web

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/JSP-IT/equipment-checkout/internal/demo"
	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

// sameCategories tells whether two lists of categories have the same categories with the same settings.
func sameCategories(a, b []store.Category) bool {
	return slices.EqualFunc(a, b, func(x, y store.Category) bool {
		return x.ID == y.ID && x.Name == y.Name && x.Description == y.Description && x.LoanDays == y.LoanDays
	})
}

// demoPost adds the demo data in lang and returns its number of records.
func demoPost(e *env, token, lang string) int {
	e.t.Helper()
	resp, body := suiteCall(e, http.MethodPost, "/api/suite/demo?tz=Europe/Helsinki", token, nil, "Accept-Language", lang)
	d := decodeAs[demoResponse](e.t, body)
	if resp.StatusCode != http.StatusOK || !d.Demo.Present {
		e.t.Fatalf("POST in %s: status %d, %+v", lang, resp.StatusCode, d)
	}
	return d.Demo.Items
}

func demoDelete(e *env, token string) {
	e.t.Helper()
	resp, body := suiteCall(e, http.MethodDelete, "/api/suite/demo", token, nil)
	if d := decodeAs[demoResponse](e.t, body); resp.StatusCode != http.StatusOK || d.Demo.Present || d.Demo.Items != 0 {
		e.t.Fatalf("DELETE: status %d, %+v", resp.StatusCode, d)
	}
}

// The demo data is the same in both languages, with the same number of records, whatever the language of the
// register's own (default) categories; removing it leaves the register's categories as they were.
func TestSuiteDemoIsTheSameInEveryLanguage(t *testing.T) {
	ctx := context.Background()
	// Without categories of its own the register gets the demo categories, in either language.
	e, p := newSSOEnv(t, true)
	admin := adminToken(t, p)
	demoDelete(e, admin)
	withCategories := demoPost(e, admin, "en")
	if fi := demoPost(e, admin, "fi"); fi != withCategories {
		t.Errorf("without categories: %d records in English, %d in Finnish", withCategories, fi)
	}
	demoDelete(e, admin)
	if cats, _ := e.st.Categories(ctx); len(cats) != 0 {
		t.Errorf("categories left after DELETE: %+v", cats)
	}

	want := -1
	for _, registerLang := range []string{"en", "fi"} {
		e, p := newSSOEnv(t, true)
		admin := adminToken(t, p)
		// The register's default categories, created on first start in its language.
		demoDelete(e, admin)
		if err := demo.SeedCategories(ctx, e.st, registerLang); err != nil {
			t.Fatal(err)
		}
		before, _ := e.st.Categories(ctx)
		for _, lang := range []string{"en", "fi", "en"} {
			n := demoPost(e, admin, lang)
			if want < 0 {
				want = n
			}
			if n != want || n != withCategories-len(before) {
				t.Errorf("%s register, %s demo: %d records, want %d", registerLang, lang, n, want)
			}
			if cats, _ := e.st.Categories(ctx); !sameCategories(cats, before) {
				t.Errorf("%s register, %s demo: categories %+v, before %+v", registerLang, lang, cats, before)
			}
			demoDelete(e, admin)
			if cats, _ := e.st.Categories(ctx); !sameCategories(cats, before) {
				t.Errorf("%s register, %s demo, after DELETE: categories %+v, before %+v", registerLang, lang, cats, before)
			}
			if items, _ := e.st.ListEquipment(ctx, store.EquipmentFilter{IncludeRetired: true}); len(items) != 0 {
				t.Errorf("%s register, %s demo, after DELETE: %d items", registerLang, lang, len(items))
			}
		}
	}
}

// A category of the organisation's own with the name of a demo category is used as it is, and removing the
// demo data keeps it, with its settings and its own equipment.
func TestSuiteDemoUsesTheOrganisationsCategory(t *testing.T) {
	ctx := context.Background()
	for _, lang := range []string{"en", "fi"} {
		e, p := newSSOEnv(t, true)
		admin := adminToken(t, p)
		demoDelete(e, admin)
		// The organisation's own "Työkalut", with its own settings, and an item in it.
		own, err := e.st.SaveCategory(ctx, store.Category{Name: "Työkalut", Description: "Our own", LoanDays: 10}, store.SystemActor)
		if err != nil {
			t.Fatal(err)
		}
		real, err := e.st.CreateEquipment(ctx, store.EquipmentInput{AssetTag: "REAL-1", Name: "Our drill", CategoryID: own,
			Condition: domain.ConditionGood, Status: domain.StatusActive}, store.SystemActor)
		if err != nil {
			t.Fatal(err)
		}
		before, _ := e.st.Categories(ctx)

		demoPost(e, admin, lang)
		drill, err := e.st.EquipmentByTag(ctx, "DEMO-TL-01")
		if err != nil || drill.CategoryID != own {
			t.Errorf("%s: the demo drill is not in the existing category: %+v, %v", lang, drill, err)
		}
		if cats, _ := e.st.Categories(ctx); len(cats) != len(before)+4 || !slices.ContainsFunc(cats, func(c store.Category) bool {
			return c.ID == own && c.Name == "Työkalut" && c.Description == "Our own" && c.LoanDays == 10
		}) {
			t.Errorf("%s: categories %+v", lang, cats)
		}

		demoDelete(e, admin)
		if cats, _ := e.st.Categories(ctx); !sameCategories(cats, before) {
			t.Errorf("%s after DELETE: categories %+v, before %+v", lang, cats, before)
		}
		if kept, err := e.st.EquipmentByTag(ctx, "REAL-1"); err != nil || kept.ID != real.ID || kept.CategoryID != own {
			t.Errorf("%s: real item after DELETE: %+v, %v", lang, kept, err)
		}
	}
}
