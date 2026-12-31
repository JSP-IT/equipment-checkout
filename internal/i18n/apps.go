package i18n

// appNames are the names of the JSP-IT apps by their ids, in English and Finnish.
var appNames = map[string][2]string{
	"business-calendar":       {"Business Calendar", "Vuosikello"},
	"business-checklists":     {"Business Checklists", "Tarkistuslistat"},
	"cashflow-planner":        {"Cashflow Planner", "Kassavirtasuunnittelu"},
	"contract-reminder":       {"Contract Reminder", "Sopimusmuistuttaja"},
	"csv-excel-toolbox":       {"CSV and Excel Toolbox", "CSV- ja Excel-työkalut"},
	"customer-management":     {"Customer Management", "Asiakkuudenhallinta"},
	"document-expiry-tracker": {"Document Expiry Tracker", "Asiakirjaseuranta"},
	"employee-onboarding":     {"Employee Onboarding", "Perehdytys"},
	"equipment-checkout":      {"Equipment Checkout", "Lainausrekisteri"},
	"expense-calculator":      {"Expense Calculator", "Kululaskuri"},
	"handover-log":            {"Handover Log", "Vuoronvaihto"},
	"invoicing":               {"Invoicing", "Laskutus"},
	"meeting-minutes":         {"Meeting Minutes", "Kokousmuistio"},
	"mileage-tracker":         {"Mileage Tracker", "Ajopäiväkirja"},
	"office-booking":          {"Office Booking", "Tilavaraus"},
	"price-list-builder":      {"Price List Builder", "Hinnastotyökalu"},
	"project-management":      {"Project Management", "Projektinhallinta"},
	"quotation-calculator":    {"Quotation Calculator", "Tarjouslaskuri"},
	"staff-manager":           {"Staff Manager", "Henkilöstö"},
	"stock-counter":           {"Stock Counter", "Inventaariolaskuri"},
	"timesheet":               {"Timesheet", "Tuntikirjaus"},
}

// App names a JSP-IT app by its id in the page's language. For an app that is not in the list it gives name, the name the
// app told itself, or the id when there is none.
func (l Localizer) App(id, name string) string {
	if n, ok := appNames[id]; ok {
		if l.Lang == "fi" {
			return n[1]
		}
		return n[0]
	}
	if name != "" {
		return name
	}
	return id
}
