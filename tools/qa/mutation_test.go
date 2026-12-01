package main

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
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

func writeReport(t *testing.T, dir, pkg string, eff, mcov float64) {
	t.Helper()
	data := []byte(`{"test_efficacy": ` + ftoa(eff) + `, "mutations_coverage": ` + ftoa(mcov) + `}`)
	if err := os.WriteFile(filepath.Join(dir, reportName(pkg)), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRatchetMissingReport(t *testing.T) {
	dir := t.TempDir()
	writeReport(t, dir, "codec", 90.5, 80.5)
	base := []Entry{{Pkg: "codec", Values: []float64{82, 58}}, {Pkg: "crs", Values: []float64{83, 90}}}
	got, warnings, err := ratchetAll(base, dir, 2)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Values[0] != 88 || got[0].Values[1] != 78 {
		t.Errorf("codec %v, want [88 78]", got[0].Values)
	}
	if got[1].Values[0] != 83 || got[1].Values[1] != 90 {
		t.Errorf("crs %v, want unchanged [83 90]", got[1].Values)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "crs") {
		t.Errorf("warnings %q, want one for crs", warnings)
	}
}

func TestMutationUnknownPackage(t *testing.T) {
	dir := t.TempDir()
	writeReport(t, dir, "codec", 90, 80)
	writeReport(t, dir, "sidecar", 90, 80)
	if _, _, err := ratchetAll([]Entry{{Pkg: "codec", Values: []float64{82, 58}}}, dir, 2); err == nil || !strings.Contains(err.Error(), "mutation-sidecar.json") {
		t.Errorf("report without baseline entry: error %v", err)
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

func TestRatchetRejectsWrongValueCount(t *testing.T) {
	dir := t.TempDir()
	writeReport(t, dir, "codec", 90, 80)
	if _, _, err := ratchetAll([]Entry{{Pkg: "codec", Values: []float64{82}}}, dir, 0); err == nil || !strings.Contains(err.Error(), "codec") {
		t.Errorf("entry with one value: error %v, want one naming codec", err)
	}
}

func TestMutationRejectsInvalidMargin(t *testing.T) {
	p := filepath.Join(t.TempDir(), "m.txt")
	os.WriteFile(p, []byte("codec 82 58\n"), 0o644)
	for _, m := range []string{"NaN", "-1", "+Inf"} {
		if err := runMutation([]string{"-baseline", p, "-reports", t.TempDir(), "-margin", m}); err == nil {
			t.Errorf("-margin %s: no error", m)
		}
	}
	if got, _ := os.ReadFile(p); string(got) != "codec 82 58\n" {
		t.Errorf("baseline changed to %q", got)
	}
}

func TestRatchetIgnoresInvalidReport(t *testing.T) {
	dir := t.TempDir()
	writeReport(t, dir, "codec", 120, 80)
	writeReport(t, dir, "crs", 90, -1)
	base := []Entry{{Pkg: "codec", Values: []float64{82, 58}}, {Pkg: "crs", Values: []float64{83, 90}}}
	got, warnings, err := ratchetAll(base, dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	for i, e := range got {
		if e.Values[0] != base[i].Values[0] || e.Values[1] != base[i].Values[1] {
			t.Errorf("%s: floors %v, want unchanged %v", e.Pkg, e.Values, base[i].Values)
		}
	}
	if len(warnings) != 2 {
		t.Errorf("warnings %q, want two", warnings)
	}
}

func TestListedRejectsEmptyPackageList(t *testing.T) {
	p := filepath.Join(t.TempDir(), "m.txt")
	os.WriteFile(p, []byte("codec 82 58\n"), 0o644)
	if err := runListed([]string{"-baseline", p, "-packages", ""}); err == nil {
		t.Error("empty package list: no error")
	}
}
