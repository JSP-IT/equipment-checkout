package csvio

import (
	"bytes"
	"strings"
	"testing"
)

func TestWriteAndReadAgain(t *testing.T) {
	for _, lang := range []string{"en", "fi"} {
		var buf bytes.Buffer
		w, err := NewWriter(&buf, lang)
		if err != nil {
			t.Fatal(err)
		}
		rows := [][]string{{"Asset tag", "Name", "Notes"}, {"AV-01", "Projektori; full HD", "=HYPERLINK(\"x\")"}, {"AV-02", "Kaiutin", "-5 dB, \"loud\""}}
		for _, r := range rows {
			safe := make([]string, len(r))
			for i, c := range r {
				safe[i] = SafeCell(c)
			}
			w.Write(safe)
		}
		w.Flush()
		out := buf.String()
		if !strings.HasPrefix(out, bom) || !strings.Contains(out, "\r\n") {
			t.Errorf("%s: no byte order mark or CRLF", lang)
		}
		if sep := map[string]string{"en": "Asset tag,Name", "fi": "Asset tag;Name"}[lang]; !strings.Contains(out, sep) {
			t.Errorf("%s: separator: %q", lang, out)
		}
		if strings.Contains(out, ",=HYPERLINK") || strings.Contains(out, ";=HYPERLINK") {
			t.Errorf("%s: a formula is not neutralised: %q", lang, out)
		}
		table, err := Read(strings.NewReader(out))
		if err != nil {
			t.Fatal(err)
		}
		if len(table.Rows) != 2 || table.Rows[0][2] != rows[1][2] || table.Rows[1][2] != rows[2][2] || table.Rows[0][1] != rows[1][1] {
			t.Errorf("%s: read back %q", lang, table.Rows)
		}
	}
}

func TestReadDetectsTheSeparatorAndSkipsEmptyLines(t *testing.T) {
	for name, in := range map[string]string{
		"tabs":       "Name\tGroup\nAino Laine\tSales\n",
		"semicolons": "Name;Group\r\n\r\nAino Laine;Sales\r\n",
		"short row":  "Name,Group\nAino Laine\n",
	} {
		table, err := Read(strings.NewReader(in))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(table.Header) != 2 || len(table.Rows) != 1 || table.Rows[0][0] != "Aino Laine" || len(table.Rows[0]) != 2 {
			t.Errorf("%s: %q %q", name, table.Header, table.Rows)
		}
	}
}

func TestReadRefusesBadFiles(t *testing.T) {
	if _, err := Read(strings.NewReader("")); err != ErrEmpty {
		t.Errorf("empty file: %v", err)
	}
	if _, err := Read(strings.NewReader("Name\n\xff\xfe\n")); err == nil {
		t.Error("a file that is not UTF-8 was read")
	}
	if _, err := Read(strings.NewReader("Name\n\"open quote\n")); err == nil {
		t.Error("a broken quote was read")
	}
	var many strings.Builder
	many.WriteString("Name\n")
	for i := 0; i <= MaxRows; i++ {
		many.WriteString("x\n")
	}
	if _, err := Read(strings.NewReader(many.String())); err == nil {
		t.Error("too many rows were read")
	}
}

func TestColumnsInEitherCase(t *testing.T) {
	table := Table{Header: []string{"NAME", "Ryhmä", "Unknown"}}
	idx, unknown := table.Columns(map[string]string{"name": "name", "ryhmä": "group"})
	if idx["name"] != 0 || idx["group"] != 1 || len(unknown) != 1 || unknown[0] != "Unknown" {
		t.Errorf("columns %v, unknown %v", idx, unknown)
	}
}
