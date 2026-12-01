package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// Entry is one line of a baseline file: a package, relative to the module
// root ("." for the root package), and its minimum values.
type Entry struct {
	Pkg    string
	Values []float64
}

// readBaseline reads a baseline file under .github/quality. header holds
// the leading comment lines unchanged; the other lines are
// "<package> <value>..." with the same number of values each, and blank
// lines are ignored.
func readBaseline(path string) (header string, entries []Entry, err error) {
	f, err := os.Open(path) //nolint:gosec // G304: reading the baseline named on the command line is the purpose
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = f.Close() }()
	return parseBaseline(path, f)
}

// parseBaseline parses the format of readBaseline from r; name appears in
// error messages.
func parseBaseline(name string, r io.Reader) (header string, entries []Entry, err error) {
	var hdr strings.Builder
	seen := map[string]bool{}
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		if strings.HasPrefix(line, "#") {
			if len(entries) == 0 {
				hdr.WriteString(line + "\n")
			}
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) < 2 {
			return "", nil, fmt.Errorf("%s:%d: want a package and at least one value", name, n)
		}
		if seen[fields[0]] {
			return "", nil, fmt.Errorf("%s:%d: package %s listed twice", name, n, fields[0])
		}
		seen[fields[0]] = true
		e := Entry{Pkg: fields[0]}
		for _, s := range fields[1:] {
			v, err := strconv.ParseFloat(s, 64)
			if err != nil {
				return "", nil, fmt.Errorf("%s:%d: %w", name, n, err)
			}
			// A NaN floor would make every comparison false and disable
			// the gate; floors are percentages.
			if !(v >= 0 && v <= 100) {
				return "", nil, fmt.Errorf("%s:%d: %s is not a percentage between 0 and 100", name, n, s)
			}
			e.Values = append(e.Values, v)
		}
		if len(entries) > 0 && len(e.Values) != len(entries[0].Values) {
			return "", nil, fmt.Errorf("%s:%d: want %d values", name, n, len(entries[0].Values))
		}
		entries = append(entries, e)
	}
	return hdr.String(), entries, sc.Err()
}

// writeBaseline writes header and entries in the format readBaseline
// reads: the package padded to a common width, each value with one
// decimal.
func writeBaseline(path, header string, entries []Entry) error {
	width := 0
	for _, e := range entries {
		width = max(width, len(e.Pkg))
	}
	var b strings.Builder
	b.WriteString(header)
	for _, e := range entries {
		fmt.Fprintf(&b, "%-*s", width, e.Pkg)
		for _, v := range e.Values {
			fmt.Fprintf(&b, " %5.1f", v)
		}
		b.WriteString("\n")
	}
	return os.WriteFile(path, []byte(b.String()), 0o600)
}
