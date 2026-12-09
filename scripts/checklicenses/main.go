// Command checklicenses checks the licences of the Go modules linked into the register and writes their licence
// texts to THIRD_PARTY_LICENSES.txt, which is shipped with the binaries and the container image.
//
//	go run ./scripts/checklicenses          check, and fail if THIRD_PARTY_LICENSES.txt is out of date
//	go run ./scripts/checklicenses -write   check and rewrite THIRD_PARTY_LICENSES.txt
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type module struct {
	Path    string
	Version string
	Dir     string
	Main    bool
}

type pkg struct {
	Dir    string
	Module *module
}

// allowed are the licences that let the register be distributed under MIT. Each is recognised by a phrase of its
// text.
var allowed = []struct {
	name   string
	phrase *regexp.Regexp
}{
	{"Apache-2.0", regexp.MustCompile(`Apache License,?\s+Version 2\.0`)},
	{"BSD-3-Clause", regexp.MustCompile(`Neither the names? of .* nor the names of\s+(its|their|the)\s+contributors`)},
	{"BSD-2-Clause", regexp.MustCompile(`Redistributions in binary form must reproduce the above copyright`)},
	{"MIT", regexp.MustCompile(`Permission is hereby granted, free of charge`)},
	{"ISC", regexp.MustCompile(`Permission to use, copy, modify, and(/or)? distribute this software for any`)},
}

const output = "THIRD_PARTY_LICENSES.txt"

func main() {
	write := flag.Bool("write", false, "rewrite "+output)
	flag.Parse()
	out, err := exec.Command("go", "list", "-deps", "-json", "./cmd/equipment-checkout").Output()
	if err != nil {
		fail("go list: %v", err)
	}
	mods := map[string]module{}
	pkgDirs := map[string][]string{} // the linked packages' folders of each module
	dec := json.NewDecoder(bytes.NewReader(out))
	for dec.More() {
		var p pkg
		if err := dec.Decode(&p); err != nil {
			fail("go list output: %v", err)
		}
		if p.Module != nil && !p.Module.Main {
			mods[p.Module.Path] = *p.Module
			pkgDirs[p.Module.Path] = append(pkgDirs[p.Module.Path], p.Dir)
		}
	}
	paths := make([]string, 0, len(mods))
	for p := range mods {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	var notice strings.Builder
	notice.WriteString("Equipment Checkout includes the following third-party software. Their licences follow.\n")
	notice.WriteString("The web interface also includes htmx (0BSD) and Pico CSS (MIT); their licences are in\n")
	notice.WriteString("internal/web/static/vendor/ and are served with the files.\n")
	bad := false
	for _, p := range paths {
		m := mods[p]
		file, text := licenceFile(m.Dir)
		name := classify(text)
		if name == "" {
			bad = true
			fmt.Printf("%-40s %-38s UNKNOWN (%s)\n", m.Path, m.Version, file)
			continue
		}
		fmt.Printf("%-40s %-38s %s\n", m.Path, m.Version, name)
		fmt.Fprintf(&notice, "\n%s\n%s %s (%s)\n%s\n\n%s\n", strings.Repeat("=", 78), m.Path, m.Version, name,
			strings.Repeat("=", 78), clean(text))
		// Licences of code that the module itself includes (SQLite, parts of Go, ...) and its NOTICE file, which
		// the Apache licence asks to pass on.
		extra, _ := filepath.Glob(filepath.Join(m.Dir, "LICENSE-*"))
		if _, err := os.Stat(filepath.Join(m.Dir, "NOTICE")); err == nil {
			extra = append(extra, filepath.Join(m.Dir, "NOTICE"))
		}
		// Linked packages in their own folders under a licence of their own (such as a fork of a Go package).
		for _, d := range pkgDirs[p] {
			if d == m.Dir {
				continue
			}
			for _, name := range []string{"LICENSE", "LICENSE.txt", "LICENSE.md", "COPYING"} {
				if f := filepath.Join(d, name); fileExists(f) {
					extra = append(extra, f)
					if classify(readFile(f)) == "" {
						bad = true
						fmt.Printf("%-40s %-38s UNKNOWN (%s)\n", m.Path, m.Version, rel(m.Dir, f))
					}
				}
			}
		}
		extra = unique(extra)
		for _, f := range extra {
			fmt.Fprintf(&notice, "\n--- %s: %s ---\n\n%s\n", m.Path, rel(m.Dir, f), clean(readFile(f)))
		}
	}
	if bad {
		fail("some licences are not on the allowed list")
	}
	if *write {
		if err := os.WriteFile(output, []byte(notice.String()), 0o644); err != nil {
			fail("%v", err)
		}
		fmt.Println("wrote", output)
		return
	}
	current, _ := os.ReadFile(output)
	if strings.ReplaceAll(string(current), "\r\n", "\n") != notice.String() {
		fail("%s is out of date: run go run ./scripts/checklicenses -write", output)
	}
	fmt.Println(output, "is up to date")
}

func licenceFile(dir string) (string, string) {
	for _, name := range []string{"LICENSE", "LICENSE.txt", "LICENSE.md", "LICENCE", "COPYING", "LICENSE-MIT"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err == nil {
			return name, string(b)
		}
	}
	return "no licence file", ""
}

func classify(text string) string {
	flat := strings.Join(strings.Fields(text), " ")
	for _, a := range allowed {
		if a.phrase.MatchString(flat) {
			return a.name
		}
	}
	return ""
}

func fileExists(name string) bool {
	st, err := os.Stat(name)
	return err == nil && !st.IsDir()
}

func readFile(name string) string {
	b, err := os.ReadFile(name)
	if err != nil {
		fail("%v", err)
	}
	return string(b)
}

// rel names a file by its path in its module, with forward slashes.
func rel(dir, name string) string {
	r, err := filepath.Rel(dir, name)
	if err != nil {
		return filepath.Base(name)
	}
	return filepath.ToSlash(r)
}

// unique sorts the names and drops repeats.
func unique(names []string) []string {
	sort.Strings(names)
	out := names[:0]
	for i, n := range names {
		if i == 0 || n != names[i-1] {
			out = append(out, n)
		}
	}
	return out
}

func clean(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")) }

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}
