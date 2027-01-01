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
// that the tests of the library do not import.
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
		wantErr    bool
	}{
		{"present", "tolerance crs projected_m 0.001 # reason\n", false},
		{"missing", "tolerance crs geographic_deg 1e-8 # reason\n", true},
		{"repeated", "tolerance crs projected_m 0.001 # r\ntolerance crs projected_m 0.002 # r\n", true},
		{"negative", "tolerance crs projected_m -0.001 # r\n", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := parseTolerance([]byte(c.data), "crs", "projected_m")
			if (err != nil) != c.wantErr || (err == nil && got != 0.001) {
				t.Errorf("got %v, %v; want 0.001, error %v", got, err, c.wantErr)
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
