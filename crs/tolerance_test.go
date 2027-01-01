package crs

import (
	"bufio"
	"bytes"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"
)

// differentialFile holds the tolerances of the reference comparisons
// (docs/ci-policy.md, Differential testing). It is a quality file: widening
// a tolerance needs an approval.
const differentialFile = "../.github/quality/differential.txt"

// parseTolerance returns the value of the line "tolerance <domain>
// <metric> <value> # <reason>" in data. A missing or repeated line and a
// value that is not a finite, non-negative number are errors. The full
// syntax is checked by qa differential in tools/qa, a module of its own
// that the tests of the library do not import. The parser and its test
// are copied in tolerance_test.go, crs/tolerance_test.go and
// lerc/tolerance_test.go, since a test cannot import the test code of
// another package; keep the three copies equal.
func parseTolerance(data []byte, domain, metric string) (float64, error) {
	var (
		v     float64
		found bool
	)
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		line, _, _ := strings.Cut(sc.Text(), "#")
		f := strings.Fields(line)
		if len(f) != 4 || f[0] != "tolerance" || f[1] != domain || f[2] != metric {
			continue
		}
		if found {
			return 0, fmt.Errorf("tolerance %s %s repeated", domain, metric)
		}
		var err error
		v, err = strconv.ParseFloat(f[3], 64)
		if err != nil || !(v >= 0 && !math.IsInf(v, 1)) {
			return 0, fmt.Errorf("tolerance %s %s: %q is not a finite, non-negative number", domain, metric, f[3])
		}
		found = true
	}
	if err := sc.Err(); err != nil {
		return 0, err
	}
	if !found {
		return 0, fmt.Errorf("no line \"tolerance %s %s <value> # <reason>\"", domain, metric)
	}
	return v, nil
}

// differentialTolerance reads a tolerance from differentialFile and fails
// the test if the line is missing.
func differentialTolerance(t *testing.T, domain, metric string) float64 {
	t.Helper()
	data, err := os.ReadFile(differentialFile)
	if err != nil {
		t.Fatal(err)
	}
	v, err := parseTolerance(data, domain, metric)
	if err != nil {
		t.Fatalf("%s: %v", differentialFile, err)
	}
	return v
}

func TestParseTolerance(t *testing.T) {
	for _, c := range []struct {
		name, data string
		want       float64
		wantErr    bool
	}{
		{"present", "tolerance jpeg max_sample_delta 4 # reason\n", 4, false},
		{"among others", "# comment\n\ntolerance webp max_sample_delta 1 # r\ntolerance jpeg max_sample_delta 2.5 # r\n", 2.5, false},
		{"missing", "tolerance webp max_sample_delta 4 # reason\n", 0, true},
		{"only in a comment", "# tolerance jpeg max_sample_delta 4\n", 0, true},
		{"empty", "", 0, true},
		{"repeated", "tolerance jpeg max_sample_delta 4 # r\ntolerance jpeg max_sample_delta 3 # r\n", 0, true},
		{"negative", "tolerance jpeg max_sample_delta -1 # r\n", 0, true},
		{"infinite", "tolerance jpeg max_sample_delta +Inf # r\n", 0, true},
		{"not a number", "tolerance jpeg max_sample_delta NaN # r\n", 0, true},
		{"garbage", "tolerance jpeg max_sample_delta four # r\n", 0, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := parseTolerance([]byte(c.data), "jpeg", "max_sample_delta")
			if (err != nil) != c.wantErr || got != c.want {
				t.Errorf("got %v, %v; want %v, error %v", got, err, c.want, c.wantErr)
			}
		})
	}
}

// TestDifferentialTolerances checks that differentialFile has every
// tolerance the tests of this package read.
func TestDifferentialTolerances(t *testing.T) {
	for _, k := range [][2]string{{"crs", "projected_m"}, {"crs", "geographic_deg"}, {"crs", "roundtrip_deg"}} {
		differentialTolerance(t, k[0], k[1])
	}
}
