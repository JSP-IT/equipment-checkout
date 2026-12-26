// Package demo creates the default categories and the example data for trying the register: the equipment of a
// small Finnish organization, its borrowers and loans. All names, numbers and addresses are made up; the
// addresses end in .invalid, a domain that can never be real.
package demo

import (
	"context"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
	"github.com/JSP-IT/equipment-checkout/internal/store"
)

type category struct {
	en, fi         string
	enDesc, fiDesc string
	days           int // 0: the default loan period
}

// categories are the default categories created on first start, and the categories of the demo data.
var categories = []category{
	{"Laptops and tablets", "Kannettavat ja tabletit", "Computers lent for work, study or events.",
		"Työhön, opiskeluun tai tapahtumiin lainattavat tietokoneet.", 14},
	{"Cameras and AV", "Kamerat ja AV-laitteet", "Cameras, projectors, microphones and speakers.",
		"Kamerat, projektorit, mikrofonit ja kaiuttimet.", 7},
	{"Tools", "Työkalut", "Power tools and hand tools.", "Sähkö- ja käsityökalut.", 3},
	{"Event equipment", "Tapahtumavälineet", "Tents, tables, extension cords and other gear for events.",
		"Teltat, pöydät, jatkojohdot ja muut tapahtumien tarvikkeet.", 7},
	{"Sports and outdoor", "Liikunta- ja retkeilyvälineet", "Snowshoes, sleeping bags, balls and other equipment.",
		"Lumikengät, makuupussit, pallot ja muut välineet.", 14},
}

// SeedCategories creates the default categories in lang if there are none yet.
func SeedCategories(ctx context.Context, st *store.Store, lang string) error {
	existing, err := st.Categories(ctx)
	if err != nil || len(existing) > 0 {
		return err
	}
	for _, c := range categories {
		name, desc := c.en, c.enDesc
		if lang == "fi" {
			name, desc = c.fi, c.fiDesc
		}
		if _, err := st.SaveCategory(ctx, store.Category{Name: name, Description: desc, LoanDays: c.days}, store.SystemActor); err != nil {
			return err
		}
	}
	return nil
}

type item struct {
	tag              string
	en, fi           string
	category         int
	serial           string
	locEN, locFI     string
	condition        domain.Condition
	status           domain.Status
	notesEN, notesFI string
	ageDays          int // days since it was added
}

var items = []item{
	{"DEMO-LT-01", "Laptop 14\" (Windows)", "Kannettava 14\" (Windows)", 0, "SN-4CE2-1180", "IT cupboard", "IT-kaappi", domain.ConditionGood, domain.StatusActive, "", "", 420},
	{"DEMO-LT-02", "Laptop 14\" (Windows)", "Kannettava 14\" (Windows)", 0, "SN-4CE2-1181", "IT cupboard", "IT-kaappi", domain.ConditionGood, domain.StatusActive, "", "", 420},
	{"DEMO-LT-03", "Laptop 13\" (macOS)", "Kannettava 13\" (macOS)", 0, "SN-C02F-7731", "IT cupboard", "IT-kaappi", domain.ConditionFair, domain.StatusActive, "Small dent on the lid.", "Kannessa pieni kolhu.", 610},
	{"DEMO-TB-01", "Tablet 10\"", "Tabletti 10\"", 0, "SN-DMPX-2204", "IT cupboard", "IT-kaappi", domain.ConditionNew, domain.StatusActive, "", "", 30},
	{"DEMO-TB-02", "Tablet 10\"", "Tabletti 10\"", 0, "SN-DMPX-2205", "IT cupboard", "IT-kaappi", domain.ConditionGood, domain.StatusMaintenance, "Screen replacement ordered.", "Näytön vaihto tilattu.", 300},
	{"DEMO-AV-01", "Projector, full HD", "Projektori, full HD", 1, "SN-PJ-55021", "Meeting room Saimaa", "Neuvotteluhuone Saimaa", domain.ConditionGood, domain.StatusActive, "", "", 700},
	{"DEMO-AV-02", "Mirrorless camera with 18–55 mm lens", "Järjestelmäkamera ja 18–55 mm objektiivi", 1, "SN-CAM-88410", "Media room", "Mediahuone", domain.ConditionGood, domain.StatusActive, "Two batteries and a charger in the bag.", "Laukussa kaksi akkua ja laturi.", 380},
	{"DEMO-AV-03", "Wireless microphone set", "Langaton mikrofonisarja", 1, "", "Media room", "Mediahuone", domain.ConditionGood, domain.StatusActive, "", "", 250},
	{"DEMO-AV-04", "Portable speaker", "Kannettava kaiutin", 1, "", "Media room", "Mediahuone", domain.ConditionPoor, domain.StatusActive, "Battery lasts about an hour.", "Akku kestää noin tunnin.", 900},
	{"DEMO-TL-01", "Cordless drill", "Akkuporakone", 2, "SN-DR-3301", "Storage room", "Varasto", domain.ConditionGood, domain.StatusActive, "", "", 200},
	{"DEMO-TL-02", "Laser level", "Laservaaituslaite", 2, "SN-LL-0412", "Storage room", "Varasto", domain.ConditionNew, domain.StatusActive, "", "", 60},
	{"DEMO-TL-03", "Ladder 3 m", "Tikkaat 3 m", 2, "", "Storage room", "Varasto", domain.ConditionFair, domain.StatusActive, "", "", 1200},
	{"DEMO-EV-01", "Pop-up tent 3 × 3 m", "Pikateltta 3 × 3 m", 3, "", "Storage room", "Varasto", domain.ConditionGood, domain.StatusActive, "", "", 500},
	{"DEMO-EV-02", "Folding tables (4)", "Taittopöydät (4 kpl)", 3, "", "Storage room", "Varasto", domain.ConditionGood, domain.StatusActive, "", "", 800},
	{"DEMO-EV-03", "Extension cord reel 25 m", "Jatkojohtokela 25 m", 3, "", "Storage room", "Varasto", domain.ConditionDamaged, domain.StatusRetired, "Cable damaged; replaced by a new reel.", "Johto vaurioitunut; korvattu uudella.", 1500},
	{"DEMO-SP-01", "Snowshoes (pair)", "Lumikengät (pari)", 4, "", "Sports cupboard", "Liikuntavälinekaappi", domain.ConditionGood, domain.StatusActive, "", "", 340},
	{"DEMO-SP-02", "Sleeping bag −10 °C", "Makuupussi −10 °C", 4, "", "Sports cupboard", "Liikuntavälinekaappi", domain.ConditionGood, domain.StatusActive, "", "", 340},
	{"DEMO-SP-03", "Floorball set", "Salibandysetti", 4, "", "Sports cupboard", "Liikuntavälinekaappi", domain.ConditionFair, domain.StatusActive, "", "", 980},
}

type borrower struct {
	name      string
	reference string
	groupEN   string
	groupFI   string
	email     string
}

var borrowers = []borrower{
	{"Noora Salminen", "M-1042", "Customer service", "Asiakaspalvelu", "noora.salminen@demo.invalid"},
	{"Jari Salonen", "M-1077", "Warehouse", "Varasto", ""},
	{"Anna Mäkinen", "M-1103", "Customer service", "Asiakaspalvelu", "anna.makinen@demo.invalid"},
	{"Oskari Heikkinen", "M-1120", "Installations", "Asennus", "oskari.heikkinen@demo.invalid"},
	{"Sofia Järvinen", "Y-0207", "Youth club", "Nuorisokerho", ""},
	{"Leo Mattila", "Y-0219", "Youth club", "Nuorisokerho", "leo.mattila@demo.invalid"},
	{"Laura Hämäläinen", "M-1131", "Office", "Toimisto", "laura.hamalainen@demo.invalid"},
}

var staff = []store.User{
	{Name: "Maija Virtanen", Email: "maija.virtanen@demo.invalid", Role: store.RoleUser, Language: "fi"},
	{Name: "Juha Nieminen", Email: "juha.nieminen@demo.invalid", Role: store.RoleUser, Language: "fi"},
}

// Indexes in staff, and the person who adds the demo data.
const (
	maija  = 0
	juha   = 1
	caller = store.DemoCaller
)

type loan struct {
	item, borrower, by int
	outDaysAgo         int // 0: today, a little before now
	dueIn              int // days from today for open loans; the loan period for returned ones
	returnedDaysAgo    int // -1: still out; 0: today
	condition          domain.Condition
	noteEN, noteFI     string
}

// loans gives the dashboard and the suite's day something to show: loans that are overdue, due today and soon,
// a checkout and a return earlier today, and some history.
var loans = []loan{
	{item: 0, borrower: 0, by: caller, outDaysAgo: 14, dueIn: 0, returnedDaysAgo: -1},
	{item: 6, borrower: 2, by: caller, outDaysAgo: 10, dueIn: -3, returnedDaysAgo: -1, noteEN: "For the product photos.", noteFI: "Tuotekuviin."},
	{item: 9, borrower: 3, by: maija, outDaysAgo: 15, dueIn: -12, returnedDaysAgo: -1},
	{item: 3, borrower: 6, by: juha, outDaysAgo: 13, dueIn: 1, returnedDaysAgo: -1},
	{item: 12, borrower: 5, by: maija, outDaysAgo: 2, dueIn: 5, returnedDaysAgo: -1, noteEN: "Summer camp.", noteFI: "Kesäleiri."},
	{item: 15, borrower: 4, by: caller, outDaysAgo: 0, dueIn: 14, returnedDaysAgo: -1},
	{item: 1, borrower: 1, by: juha, outDaysAgo: 4, dueIn: 10, returnedDaysAgo: -1},
	{item: 5, borrower: 6, by: caller, outDaysAgo: 3, dueIn: 7, returnedDaysAgo: 0, condition: domain.ConditionGood},
	{item: 2, borrower: 0, by: maija, outDaysAgo: 40, dueIn: 14, returnedDaysAgo: 27, condition: domain.ConditionFair},
	{item: 7, borrower: 2, by: juha, outDaysAgo: 30, dueIn: 7, returnedDaysAgo: 22, condition: domain.ConditionGood},
	{item: 8, borrower: 5, by: maija, outDaysAgo: 60, dueIn: 7, returnedDaysAgo: 50, condition: domain.ConditionPoor,
		noteEN: "For the spring party.", noteFI: "Kevätjuhlaan."},
	{item: 13, borrower: 3, by: caller, outDaysAgo: 120, dueIn: 7, returnedDaysAgo: 112, condition: domain.ConditionGood},
	{item: 10, borrower: 3, by: juha, outDaysAgo: 9, dueIn: 3, returnedDaysAgo: 6, condition: domain.ConditionNew},
}

// careDate is an example item's inspection, calibration or warranty date, in days from today.
type careDate struct {
	item   int
	kind   domain.ServiceKind
	inDays int
}

// careDates give the dashboard and the suite's agenda something to show: an overdue inspection, a calibration
// today, a warranty that ends soon and dates further ahead.
var careDates = []careDate{
	{item: 11, kind: domain.ServiceInspection, inDays: -5},
	{item: 10, kind: domain.ServiceCalibration, inDays: 0},
	{item: 9, kind: domain.ServiceWarranty, inDays: 20},
	{item: 5, kind: domain.ServiceInspection, inDays: 45},
	{item: 6, kind: domain.ServiceWarranty, inDays: 200},
}

type problem struct {
	item, by       int
	kind           domain.ProblemKind
	noteEN, noteFI string
	maintenance    bool
	fromHandover   bool // reported from a handover in Handover Log
	daysAgo        int
	resolvedAgo    int // -1: still open
}

// problems are example problem reports, one of them open and from Handover Log: the tablet in maintenance.
var problems = []problem{
	{item: 4, by: juha, kind: domain.ProblemBroken, noteEN: "The screen is cracked in the top corner. Taken out of use until it is repaired.",
		noteFI: "Näytön yläkulma on haljennut. Poistettu käytöstä korjauksen ajaksi.", maintenance: true, fromHandover: true, daysAgo: 2, resolvedAgo: -1},
	{item: 7, by: maija, kind: domain.ProblemMissing, noteEN: "One of the two microphones was not in the case after the weekend event.",
		noteFI: "Toinen kahdesta mikrofonista puuttui laukusta viikonlopun tapahtuman jälkeen.", fromHandover: true, daysAgo: 20, resolvedAgo: 18},
}

// Data returns the demo data in lang, with dates relative to now in loc.
func Data(lang string, now time.Time, loc *time.Location) store.DemoData {
	fi := lang == "fi"
	pick := func(en, f string) string {
		if fi {
			return f
		}
		return en
	}
	today := domain.DateOf(now, loc)
	start := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, loc)
	at := func(daysAgo int, hour, minute int) time.Time {
		t := start.AddDate(0, 0, -daysAgo).Add(time.Duration(hour)*time.Hour + time.Duration(minute)*time.Minute)
		if daysAgo == 0 && !t.Before(now) {
			// Earlier today: a little before now, but not before the day began.
			t = now.Add(-time.Minute)
			if t.Before(start) {
				t = start
			}
		}
		return t
	}
	var d store.DemoData
	d.Users = staff
	// The default categories may exist in the other language: the demo data uses them as they are.
	for _, c := range categories {
		d.Categories = append(d.Categories, store.DemoCategory{
			Category:   store.Category{Name: pick(c.en, c.fi), Description: pick(c.enDesc, c.fiDesc), LoanDays: c.days},
			OtherNames: []string{pick(c.fi, c.en)},
		})
	}
	for _, it := range items {
		d.Equipment = append(d.Equipment, store.DemoEquipment{Category: it.category, CreatedAt: at(it.ageDays, 9, 0),
			Input: store.EquipmentInput{AssetTag: it.tag, Name: pick(it.en, it.fi), SerialNumber: it.serial, Location: pick(it.locEN, it.locFI),
				Condition: it.condition, Status: it.status, Notes: pick(it.notesEN, it.notesFI)}})
	}
	for _, c := range careDates {
		in := &d.Equipment[c.item].Input
		switch c.kind {
		case domain.ServiceInspection:
			in.InspectionDue = today.AddDays(c.inDays)
		case domain.ServiceCalibration:
			in.CalibrationDue = today.AddDays(c.inDays)
		case domain.ServiceWarranty:
			in.WarrantyEnds = today.AddDays(c.inDays)
		}
	}
	for _, p := range problems {
		dp := store.DemoProblem{Equipment: p.item, By: p.by, Kind: p.kind, Note: pick(p.noteEN, p.noteFI), Maintenance: p.maintenance,
			ReportedAt: at(p.daysAgo, 21, 40)}
		if p.fromHandover {
			dp.SourceApp, dp.SourceTitle = "handover-log", pick("Evening shift handover", "Iltavuoron vaihto")
			if p.resolvedAgo < 0 { // the handover that Handover Log's example data has as well
				dp.LinkKey = "handover-evening"
			}
		}
		if p.resolvedAgo >= 0 {
			dp.ResolvedAt = at(p.resolvedAgo, 9, 30)
		}
		d.Problems = append(d.Problems, dp)
	}
	// Yesterday's inventory count of the storage room, made with Stock Counter: the laser level was not found and
	// is marked missing; a label of no item was scanned.
	d.Counts = []store.DemoCount{{By: maija, CountedAt: at(1, 15, 10), Location: pick("Storage room", "Varasto"), SourceApp: "stock-counter",
		Found: []int{11, 13}, Missing: []int{10}, OnLoan: []int{9, 12}, Unknown: []string{"DEMO-TL-04"}}}
	for _, b := range borrowers {
		d.Borrowers = append(d.Borrowers, store.BorrowerInput{Name: b.name, Reference: b.reference, Group: pick(b.groupEN, b.groupFI),
			Email: b.email, Active: true})
	}
	for _, l := range loans {
		out := at(l.outDaysAgo, 10, 15)
		dl := store.DemoLoan{Equipment: l.item, Borrower: l.borrower, By: l.by, CheckedOutAt: out, Note: pick(l.noteEN, l.noteFI)}
		if l.returnedDaysAgo < 0 {
			dl.DueDate = today.AddDays(l.dueIn)
		} else {
			dl.DueDate = domain.DateOf(out, loc).AddDays(l.dueIn)
			dl.ReturnedAt, dl.ReturnCondition = at(l.returnedDaysAgo, 14, 30), l.condition
		}
		d.Loans = append(d.Loans, dl)
	}
	// Returned loans of an item come before its open loan (the store lends an item once at a time).
	sortLoans(d.Loans)
	return d
}

// sortLoans orders the loans by checkout time, so that each item's history is lent and returned in order.
func sortLoans(l []store.DemoLoan) {
	for i := 1; i < len(l); i++ {
		for j := i; j > 0 && l[j].CheckedOutAt.Before(l[j-1].CheckedOutAt); j-- {
			l[j], l[j-1] = l[j-1], l[j]
		}
	}
}
