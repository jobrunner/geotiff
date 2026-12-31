package main

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
)

func TestParseGremlinsReport(t *testing.T) {
	r, err := readMutationReport("testdata/mutation-codec.json")
	if err != nil {
		t.Fatal(err)
	}
	if r.TestEfficacy != 82.48945147679325 || r.MutationsCoverage != 70.74626865671641 {
		t.Errorf("report %+v, want 82.48945147679325 and 70.74626865671641", r)
	}
}

func TestRatchetRaises(t *testing.T) {
	got := ratchetMutation(Entry{Pkg: "crs", Values: []float64{70, 69}}, MutationReport{TestEfficacy: 75.9, MutationsCoverage: 71.2}, 2)
	if got.Values[0] != 73 || got.Values[1] != 69 {
		t.Errorf("got %v, want [73 69]", got.Values)
	}
}

func TestRatchetNeverLowers(t *testing.T) {
	old := Entry{Pkg: "crs", Values: []float64{70, 69}}
	got := ratchetMutation(old, MutationReport{TestEfficacy: 60, MutationsCoverage: 60}, 2)
	if got.Values[0] != 70 || got.Values[1] != 69 {
		t.Errorf("got %v, want [70 69]", got.Values)
	}
	if old.Values[0] != 70 {
		t.Errorf("ratchetMutation modified its input")
	}
}

func TestReportName(t *testing.T) {
	for pkg, want := range map[string]string{".": "mutation-root.json", "internal/ccitt": "mutation-internal-ccitt.json", "codec": "mutation-codec.json"} {
		if got := reportName(pkg); got != want {
			t.Errorf("reportName(%q) = %q, want %q", pkg, got, want)
		}
	}
}

func ftoa(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func TestMissingPackages(t *testing.T) {
	base := []Entry{{Pkg: ".", Values: []float64{68, 67}}, {Pkg: "codec", Values: []float64{82, 58}}}
	got := missingPackages([]string{".", "codec", "raster", "cmd/geotiffinfo", "examples/pointserver"}, base)
	if !slices.Equal(got, []string{"raster"}) {
		t.Errorf("got %q, want [raster]", got)
	}
}

func TestListedRejectsEmptyPackageList(t *testing.T) {
	p := filepath.Join(t.TempDir(), "m.txt")
	os.WriteFile(p, []byte("codec 82 58\n"), 0o644)
	if err := runListed([]string{"-baseline", p, "-packages", ""}); err == nil {
		t.Error("empty package list: no error")
	}
}
