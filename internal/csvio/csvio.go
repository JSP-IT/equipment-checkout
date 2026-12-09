// Package csvio reads and writes the CSV files of the register so that Excel opens them right with Finnish and
// English settings, and so that the exported files can be imported again.
package csvio

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// bom is the UTF-8 byte order mark: Excel needs it to read the characters right.
var bom = string(rune(0xFEFF))

// NewWriter starts a CSV file in a language: Finnish files use semicolons (as Excel expects with Finnish
// settings), English ones commas. Lines end in CRLF.
func NewWriter(w io.Writer, lang string) (*csv.Writer, error) {
	if _, err := io.WriteString(w, bom); err != nil {
		return nil, err
	}
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	if lang == "fi" {
		cw.Comma = ';'
	}
	return cw, nil
}

// SafeCell prefixes a value that a spreadsheet would run as a formula with an apostrophe.
func SafeCell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

// unsafe reverses SafeCell on import, so that an exported "'-5 dB" comes back as "-5 dB".
func unsafe(s string) string {
	if len(s) > 1 && s[0] == '\'' && strings.ContainsRune("=+-@\t\r", rune(s[1])) {
		return s[1:]
	}
	return s
}

// Limits of an imported file.
const (
	MaxRows    = 5000
	MaxColumns = 50
)

// Table is a parsed CSV file: the header row and the data rows, every row as long as the header.
type Table struct {
	Header []string
	Rows   [][]string
}

// ErrEmpty is returned for a file without a header row.
var ErrEmpty = errors.New("the file is empty")

// Read parses a CSV file: UTF-8 with or without a byte order mark, separated by commas, semicolons or tabs
// (whichever the header row has most of), at most MaxRows data rows. Values are trimmed, empty lines skipped.
func Read(r io.Reader) (Table, error) {
	br := bufio.NewReader(r)
	if b, err := br.Peek(3); err == nil && string(b) == bom {
		br.Discard(3)
	}
	data, err := io.ReadAll(br)
	if err != nil {
		return Table{}, err
	}
	if !utf8.Valid(data) {
		return Table{}, errors.New("the file is not UTF-8 text: save it as \"CSV UTF-8\"")
	}
	first, _, _ := bytes.Cut(data, []byte("\n"))
	comma := ','
	best := bytes.Count(first, []byte(","))
	for _, c := range []rune{';', '\t'} {
		if n := bytes.Count(first, []byte(string(c))); n > best {
			comma, best = c, n
		}
	}
	cr := csv.NewReader(bytes.NewReader(data))
	cr.Comma = comma
	cr.FieldsPerRecord = -1
	var t Table
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Table{}, fmt.Errorf("line %d: %w", lineOf(err), errors.Unwrap(err))
		}
		empty := true
		for i := range rec {
			rec[i] = strings.TrimSpace(unsafe(strings.TrimSpace(rec[i])))
			empty = empty && rec[i] == ""
		}
		if empty {
			continue
		}
		if t.Header == nil {
			if len(rec) > MaxColumns {
				return Table{}, fmt.Errorf("at most %d columns", MaxColumns)
			}
			t.Header = rec
			continue
		}
		if len(t.Rows) == MaxRows {
			return Table{}, fmt.Errorf("at most %d rows", MaxRows)
		}
		row := make([]string, len(t.Header))
		copy(row, rec)
		t.Rows = append(t.Rows, row)
	}
	if t.Header == nil {
		return Table{}, ErrEmpty
	}
	return t, nil
}

func lineOf(err error) int {
	var pe *csv.ParseError
	if errors.As(err, &pe) {
		return pe.Line
	}
	return 0
}

// Columns finds the columns of a table by name: names maps every accepted header (in lower case) to a column
// key. It returns the index of each key found, and the headers it did not recognise.
func (t Table) Columns(names map[string]string) (map[string]int, []string) {
	idx := map[string]int{}
	var unknown []string
	for i, h := range t.Header {
		key, ok := names[strings.ToLower(strings.TrimSpace(h))]
		if !ok {
			unknown = append(unknown, h)
			continue
		}
		if _, dup := idx[key]; !dup {
			idx[key] = i
		}
	}
	return idx, unknown
}
