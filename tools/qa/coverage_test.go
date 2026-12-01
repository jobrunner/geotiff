package main

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestParseProfilePackages(t *testing.T) {
	f, err := os.Open("testdata/cover-small.out")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got, err := parseProfile(f, "github.com/jobrunner/geotiff")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Counts{
		".":              {Covered: 3, Total: 6},
		"codec":          {Covered: 4, Total: 5},
		"internal/ccitt": {Covered: 2, Total: 2},
	}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: got %+v, want %+v", k, got[k], v)
		}
	}
}

func TestParseProfileDedup(t *testing.T) {
	// The block x.go:14.2,15.3 appears twice, once uncovered and once
	// covered: it counts once, as covered.
	p := "mode: set\ngithub.com/m/x.go:14.2,15.3 1 0\ngithub.com/m/x.go:14.2,15.3 1 3\n"
	got, err := parseProfile(strings.NewReader(p), "github.com/m")
	if err != nil {
		t.Fatal(err)
	}
	if got["."] != (Counts{Covered: 1, Total: 1}) {
		t.Errorf("got %+v, want {1 1}", got["."])
	}
}

func TestParseProfileErrors(t *testing.T) {
	for _, p := range []string{
		"",
		"mode: set\ngithub.com/m/x.go:1.1,2.2 1\n",
		"mode: set\ngithub.com/m/x.go:1.1,2.2 a 1\n",
		"mode: set\nother.org/x.go:1.1,2.2 1 1\n",
	} {
		if _, err := parseProfile(strings.NewReader(p), "github.com/m"); err == nil {
			t.Errorf("parseProfile(%q): no error", p)
		}
	}
}

func TestPercentTruncates(t *testing.T) {
	for _, tt := range []struct {
		c    Counts
		want float64
	}{
		{Counts{2, 3}, 66.6},
		{Counts{5103, 5941}, 85.8},
		{Counts{1, 1}, 100},
		{Counts{0, 0}, 100},
	} {
		if got := percent(tt.c); got != tt.want {
			t.Errorf("percent(%+v) = %v, want %v", tt.c, got, tt.want)
		}
	}
}

func TestCoverageCheck(t *testing.T) {
	base := []Entry{{Pkg: "codec", Values: []float64{75.0}}}
	if fails := checkCoverage(base, map[string]Counts{"codec": {749, 1000}}, nil); len(fails) != 1 ||
		!strings.Contains(fails[0], "codec") || !strings.Contains(fails[0], "74.9") || !strings.Contains(fails[0], "75.0") {
		t.Errorf("74.9 below 75.0: failures %q", fails)
	}
	if fails := checkCoverage(base, map[string]Counts{"codec": {750, 1000}}, nil); len(fails) != 0 {
		t.Errorf("75.0 at 75.0: failures %q", fails)
	}
}

func TestCoverageUnknownPackage(t *testing.T) {
	base := []Entry{{Pkg: "codec", Values: []float64{75.0}}}
	fails := checkCoverage(base, map[string]Counts{"codec": {800, 1000}, "sidecar": {1, 2}}, nil)
	if len(fails) != 1 || !strings.Contains(fails[0], "sidecar") {
		t.Errorf("measured package without baseline: failures %q", fails)
	}
	fails = checkCoverage(append(base, Entry{Pkg: "crs", Values: []float64{80}}), map[string]Counts{"codec": {800, 1000}}, nil)
	if len(fails) != 1 || !strings.Contains(fails[0], "crs") {
		t.Errorf("baseline without measurement: failures %q", fails)
	}
}

func TestCoverageUpdateNeverLowers(t *testing.T) {
	base := []Entry{{Pkg: "codec", Values: []float64{80.0}}, {Pkg: "crs", Values: []float64{80.0}}}
	got := raiseCoverage(base, map[string]Counts{"codec": {790, 1000}, "crs": {813, 1000}})
	if got[0].Values[0] != 80.0 || got[1].Values[0] != 81.3 {
		t.Errorf("raised %+v, want codec 80.0 and crs 81.3", got)
	}
	if base[1].Values[0] != 80.0 {
		t.Errorf("raiseCoverage modified its input")
	}
}

func TestCoverageUntestedPackage(t *testing.T) {
	// raster has no test files, so the profile has no entry for it; cmd/x
	// is not gated.
	base := []Entry{{Pkg: "codec", Values: []float64{75.0}}}
	all := []string{"codec", "raster", "cmd/x", "examples/y"}
	fails := checkCoverage(base, map[string]Counts{"codec": {800, 1000}}, all)
	if len(fails) != 1 || !strings.Contains(fails[0], "raster") || !strings.Contains(fails[0], "not measured") {
		t.Errorf("failures %q, want one for raster", fails)
	}
}

func TestRelativePackages(t *testing.T) {
	got, err := relativePackages("github.com/m github.com/m/codec\ngithub.com/m/internal/ccitt", "github.com/m")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{".", "codec", "internal/ccitt"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if _, err := relativePackages("other.org/x", "github.com/m"); err == nil {
		t.Error("package outside the module: no error")
	}
}

func TestGatedRoots(t *testing.T) {
	for pkg, want := range map[string]bool{"cmd": false, "examples": false, "cmd/x": false, "examples/y": false, "cmdline": true, ".": true, "codec": true} {
		if got := gated(pkg); got != want {
			t.Errorf("gated(%q) = %v, want %v", pkg, got, want)
		}
	}
}

func TestZeroStatementPackage(t *testing.T) {
	// decl has tests but only declarations: go test -coverprofile writes no
	// block for it, so it is missing from the profile.
	measured := map[string]Counts{"codec": {800, 1000}}
	addTested(measured, []string{"codec", "decl"})
	if c, ok := measured["decl"]; !ok || c != (Counts{}) {
		t.Fatalf("decl: %+v, %v; want an empty measurement", c, ok)
	}
	if got := measured["codec"]; got != (Counts{800, 1000}) {
		t.Errorf("codec changed to %+v", got)
	}
	base := []Entry{{Pkg: "codec", Values: []float64{75}}, {Pkg: "decl", Values: []float64{100}}}
	if fails := checkCoverage(base, measured, []string{"codec", "decl"}); len(fails) != 0 {
		t.Errorf("failures %q, want none", fails)
	}
}
