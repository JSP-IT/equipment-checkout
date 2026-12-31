package i18n

import (
	"strings"
	"testing"
)

// Every app is called by its name in the page's language, no text mixes the names of the two languages, and no name in the
// user interface begins with JSP-: the suite is "Business Suite" there.
func TestAppNames(t *testing.T) {
	ids := strings.Fields(`business-calendar business-checklists cashflow-planner contract-reminder csv-excel-toolbox customer-management
		document-expiry-tracker employee-onboarding equipment-checkout expense-calculator handover-log invoicing meeting-minutes
		mileage-tracker office-booking price-list-builder project-management quotation-calculator staff-manager stock-counter timesheet`)
	if len(ids) != 21 || len(appNames) != len(ids) {
		t.Errorf("%d names, want %d", len(appNames), len(ids))
	}
	english, finnish := For("en"), For("fi")
	for _, id := range ids {
		e, f := english.App(id, "x"), finnish.App(id, "x")
		if e == "x" || f == "x" || e == f || strings.Contains(e+f, "JSP") {
			t.Errorf("%s: %q, %q", id, e, f)
		}
		for key, text := range fi {
			if strings.Contains(strings.ToLower(text), strings.ToLower(e)) {
				t.Errorf("the Finnish text %s has the English name %s: %s", key, e, text)
			}
		}
		for key, text := range en {
			if strings.Contains(text, f) {
				t.Errorf("the English text %s has the Finnish name %s: %s", key, f, text)
			}
		}
	}
	for _, l := range []Localizer{english, finnish} {
		if own := l.App("equipment-checkout", ""); own != l.T("app.name") {
			t.Errorf("the app's own name: %q and %q", own, l.T("app.name"))
		}
		for key, text := range l.messages() {
			if strings.Contains(strings.ReplaceAll(text, "JSP-IT Solutions", ""), "JSP-") {
				t.Errorf("%s: JSP- before a name: %s", key, text)
			}
		}
		if l.App("new-app", "Its Own Name") != "Its Own Name" || l.App("new-app", "") != "new-app" {
			t.Error("an app that is not in the list")
		}
	}
}
