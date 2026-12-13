package i18n

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/JSP-IT/equipment-checkout/internal/domain"
)

func TestLanguagesHaveTheSameKeys(t *testing.T) {
	for k := range en {
		if _, ok := fi[k]; !ok {
			t.Errorf("fi lacks %q", k)
		}
	}
	for k := range fi {
		if _, ok := en[k]; !ok && en["audit."+k] == "" { // audit actions are named in code and shown as audit.<action>
			t.Errorf("en lacks %q", k)
		}
	}
}

var verb = regexp.MustCompile(`%[sdv]`)

func TestTranslationsTakeTheSameArguments(t *testing.T) {
	for k, e := range en {
		if a, b := verb.FindAllString(e, -1), verb.FindAllString(fi[k], -1); strings.Join(a, "") != strings.Join(b, "") {
			t.Errorf("%s: en %v, fi %v", k, a, b)
		}
	}
}

// TestUsedKeysExist checks every key the templates and the code name, so that no page shows a raw key.
func TestUsedKeysExist(t *testing.T) {
	inTemplate := regexp.MustCompile(`\.T "([a-z_.]+)"`)
	inTemplateN := regexp.MustCompile(`\.N "([a-z_.]+)"`)
	inCode := regexp.MustCompile(`"((?:nav|field|equipment|loan|borrower|category|labels|import|tokens|webhooks|user|account|settings|state|availability|condition|itemstatus|role|error|notice|filter|dashboard|delivery|login|common|export|step|due|mail|summary|feed|sso|col|file|audit|demo|problem|care|notify|bar)\.[a-z_.]+)"`)
	notice := regexp.MustCompile(`notice=([a-z_]+)`)
	used := map[string]bool{}
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(filepath.Join(root, "internal"), func(path string, d fs.DirEntry, err error) error {
		// outbox.go names the kinds of changes (loan.overdue, ...), which look like message keys but are not.
		if err != nil || d.IsDir() || strings.HasSuffix(path, "_test.go") || strings.HasSuffix(path, "messages.go") ||
			strings.HasSuffix(path, "outbox.go") {
			return err
		}
		if !strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, ".html") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range inTemplate.FindAllStringSubmatch(string(b), -1) {
			used[m[1]] = true
		}
		for _, m := range inTemplateN.FindAllStringSubmatch(string(b), -1) {
			used[m[1]+".one"], used[m[1]+".other"] = true, true
		}
		if strings.HasSuffix(path, ".go") {
			for _, m := range inCode.FindAllStringSubmatch(string(b), -1) {
				used[m[1]] = true
			}
			for _, m := range notice.FindAllStringSubmatch(string(b), -1) {
				used["notice."+m[1]] = true
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Keys built at run time.
	for _, k := range []string{"role.admin", "role.user", "lang.en", "lang.fi", "delivery.pending", "delivery.sent", "delivery.failed",
		"webhook_status.pending", "webhook_status.succeeded", "webhook_status.failed", "tokens.access.read", "tokens.access.write",
		"import.kind.equipment", "import.kind.borrowers", "loan_days.one", "loan_days.other",
		"notice.signed_out", "notice.password_changed", "notice.user_created", "notice.password_set",
		"feed.inspection", "feed.calibration", "feed.warranty", "notify.inspection_overdue", "notify.calibration_overdue"} {
		used[k] = true
	}
	for _, s := range domain.LoanStates {
		used["state."+string(s)] = true
	}
	for _, a := range domain.Availabilities {
		used["availability."+string(a)] = true
	}
	for _, c := range domain.Conditions {
		used["condition."+string(c)] = true
	}
	for _, s := range domain.Statuses {
		used["itemstatus."+string(s)] = true
	}
	if len(used) < 300 {
		t.Fatalf("found only %d keys; is the scan broken?", len(used))
	}
	for k := range used {
		if _, plural := en[k+".one"]; plural || strings.HasSuffix(k, ".") {
			continue // the base of a plural, or a prefix completed at run time
		}
		if _, ok := en[k]; !ok && en["audit."+k] == "" { // audit actions are named in code and shown as audit.<action>
			t.Errorf("missing key %q", k)
		}
	}
}

func TestFormatting(t *testing.T) {
	en, fi := For("en"), For("fi")
	d := domain.MustDate("2026-03-05")
	if en.Date(d) != "5 Mar 2026" || fi.Date(d) != "5.3.2026" || en.Date(domain.Date{}) != "–" {
		t.Errorf("dates %q %q", en.Date(d), fi.Date(d))
	}
	at := time.Date(2026, 3, 5, 12, 30, 0, 0, time.UTC)
	if got := fi.DateTime(at, time.UTC); got != "5.3.2026 klo 12.30" {
		t.Errorf("fi date and time %q", got)
	}
	cases := map[int][2]string{0: {"due today", "erääntyy tänään"}, 1: {"due tomorrow", "erääntyy huomenna"},
		5: {"due in 5 days", "erääntyy 5 päivän päästä"}, -1: {"1 day overdue", "1 päivä myöhässä"}, -3: {"3 days overdue", "3 päivää myöhässä"}}
	for n, want := range cases {
		if en.DueIn(n) != want[0] || fi.DueIn(n) != want[1] {
			t.Errorf("%d: %q %q", n, en.DueIn(n), fi.DueIn(n))
		}
	}
	if en.DueText(d, true, d) != "Returned" || fi.DueText(d.AddDays(2), false, d) != "erääntyy 2 päivän päästä" {
		t.Error("due texts")
	}
	if en.LoanDays(1) != "1 day" || fi.LoanDays(14) != "14 päivää" {
		t.Error("loan periods")
	}
	if en.Step(0) != "on the due date" || fi.Step(2) != "2 päivää ennen" || en.Step(-7) != "7 days overdue" {
		t.Error("steps")
	}
	if fi.State(domain.LoanOverdue) != "Myöhässä" || en.Availability(domain.Available) != "Available" ||
		fi.Condition(domain.ConditionDamaged) != "Vaurioitunut" || fi.ItemStatus(domain.StatusRetired) != "Poistettu käytöstä" {
		t.Error("names")
	}
	if For("sv").Lang != "en" || en.T("no.such.key") != "no.such.key" {
		t.Error("fallbacks")
	}
}

func TestPick(t *testing.T) {
	for header, want := range map[string]string{"fi-FI,fi;q=0.9,en;q=0.8": "fi", "sv-SE, en-GB;q=0.8": "en", "": "fi", "de": "fi"} {
		if got := Pick(header, "fi"); got != want {
			t.Errorf("%q: %s", header, got)
		}
	}
}

// TestColumnNamesAreDistinct makes sure that the importer can tell the columns apart in both languages.
func TestColumnNamesAreDistinct(t *testing.T) {
	seen := map[string]string{}
	for k, v := range en {
		if !strings.HasPrefix(k, "col.") {
			continue
		}
		for _, name := range []string{strings.ToLower(v), strings.ToLower(fi[k])} {
			if other, ok := seen[name]; ok && other != k {
				// The same word may name the same column in both languages, but not two columns.
				if !sameMeaning(other, k) {
					t.Errorf("%q names both %s and %s", name, other, k)
				}
			}
			seen[name] = k
		}
	}
}

// sameMeaning lists column pairs that never appear in the same file.
func sameMeaning(a, b string) bool {
	pairs := map[string]string{"col.checkout_note": "col.notes", "col.returned_at": "col.updated_at", "col.open_loans": "col.availability"}
	return pairs[a] == b || pairs[b] == a
}
