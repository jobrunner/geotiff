package main

import (
	"os"
	"slices"
	"testing"
)

func TestSelect(t *testing.T) {
	pkgs := map[string]Package{
		".":     {Dir: ".", Deps: []string{"codec", "tile"}},
		"codec": {Dir: "codec", Deps: []string{".", "lerc"}, TestdataRefs: []string{"testdata/gdal"}},
		"lerc":  {Dir: "lerc"},
		"tile":  {Dir: "tile", Deps: []string{"."}, TestdataRefs: []string{"testdata/gdal"}},
		"cmd/x": {Dir: "cmd/x", Deps: []string{"."}},
		"glob":  {Dir: "glob", TestdataRefs: []string{"lerc/testdata/gdal"}},
	}
	mutationPkgs := []string{".", "codec", "glob", "lerc", "tile"}
	f, err := os.Open("../../.github/quality/mutation-select.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	rules, err := ParseRules(f)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name     string
		changes  []Change
		packages []string
		full     bool
		reason   string
	}{
		{"test_only", []Change{{'M', "lerc/x_test.go", ""}}, []string{"lerc"}, false, "test_changed"},
		{"source_reverse", []Change{{'M', "lerc/x.go", ""}}, []string{".", "codec", "lerc", "tile"}, false, "source_changed"},
		{"fixture_consumers", []Change{{'M', "testdata/gdal/a.tif", ""}}, []string{".", "codec", "tile"}, false, "fixture_consumer"},
		{"fixture_own_package", []Change{{'A', "lerc/testdata/gen/z.lerc2", ""}}, []string{"lerc"}, false, "fixture_consumer"},
		{"glob_fixture_consumer", []Change{{'M', "lerc/testdata/gdal/x.tif", ""}}, []string{"glob", "lerc"}, false, "fixture_consumer"},
		{"fixture_unowned", []Change{{'M', "foo/testdata/q.bin", ""}}, mutationPkgs, true, "fixture_unowned"},
		{"go_mod", []Change{{'M', "go.mod", ""}}, mutationPkgs, true, "rule_full"},
		{"qa_tool", []Change{{'M', "tools/qa/bench.go", ""}}, mutationPkgs, true, "rule_full"},
		{"docs_only", []Change{{'M', "README.md", ""}}, []string{}, false, "rule_skip"},
		{"mutation_equivalents", []Change{{'M', ".github/quality/mutation-equivalent.txt", ""}}, []string{}, false, "rule_skip"},
		{"pointserver_data", []Change{{'M', "examples/pointserver/data/fetch-tree-species.sh", ""}}, []string{}, false, "rule_skip"},
		{"pointserver_web", []Change{{'M', "examples/pointserver/web/index.html", ""}}, []string{}, false, "rule_skip"},
		{"deleted_test", []Change{{'D', "codec/c_test.go", ""}}, []string{"codec"}, false, "test_changed"},
		{"rename_across_packages", []Change{{'R', "testdata/gdal/x", "lerc/testdata/x"}}, []string{".", "codec", "lerc", "tile"}, false, "fixture_consumer"},
		{"not_mutation_package", []Change{{'M', "cmd/x/main.go", ""}}, []string{}, false, "not_mutation_package"},
		{"unknown_path", []Change{{'A', "weird.cfg", ""}}, mutationPkgs, true, "unknown_path"},
		{"unknown_package", []Change{{'A', "newpkg/x.go", ""}}, mutationPkgs, true, "unknown_package"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sel := Select(tt.changes, pkgs, mutationPkgs, rules)
			if sel.SchemaVersion != 1 {
				t.Errorf("schema version %d, want 1", sel.SchemaVersion)
			}
			if len(sel.Decisions) < 1 {
				t.Fatal("no decisions")
			}
			if sel.Packages == nil || !slices.Equal(sel.Packages, tt.packages) {
				t.Errorf("packages %v, want %v", sel.Packages, tt.packages)
			}
			if sel.Full != tt.full {
				t.Errorf("full %v, want %v", sel.Full, tt.full)
			}
			if got := sel.Decisions[0].Reason; got != tt.reason {
				t.Errorf("first reason %q, want %q", got, tt.reason)
			}
		})
	}
}

func TestSelectDecisionPerPath(t *testing.T) {
	pkgs := map[string]Package{"lerc": {Dir: "lerc"}, "cmd/x": {Dir: "cmd/x"}}
	rules := []Rule{{"skip", "*.md"}}
	sel := Select([]Change{{'R', "cmd/x/a.go", "lerc/a.go"}, {'M', "README.md", ""}}, pkgs, []string{"lerc"}, rules)
	var paths []string
	for _, d := range sel.Decisions {
		paths = append(paths, d.Path)
	}
	want := []string{"cmd/x/a.go", "lerc/a.go", "README.md"}
	if !slices.Equal(paths, want) {
		t.Fatalf("decision paths %v, want %v", paths, want)
	}
	if d := sel.Decisions[0]; d.Action != "skip" || d.Reason != "not_mutation_package" || d.Status != "R" {
		t.Errorf("first decision %+v", d)
	}
	if d := sel.Decisions[1]; d.Action != "select" || !slices.Equal(d.Packages, []string{"lerc"}) {
		t.Errorf("second decision %+v", d)
	}
	if !slices.Equal(sel.Packages, []string{"lerc"}) {
		t.Errorf("packages %v, want [lerc]", sel.Packages)
	}
}

func TestLoadPackages(t *testing.T) {
	pkgs, err := LoadPackages("testdata/select")
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"a", "b", "c"} {
		if pkgs[dir].Dir != dir {
			t.Errorf("package %q missing or has Dir %q", dir, pkgs[dir].Dir)
		}
	}
	if got := pkgs["b"].Deps; !slices.Equal(got, []string{"a"}) {
		t.Errorf("b deps %v, want [a]", got)
	}
	if got, want := pkgs["c"].TestdataRefs, []string{"a/testdata/f.bin", "a/testdata/sub", "c"}; !slices.Equal(got, want) {
		t.Errorf("c testdata refs %v, want %v", got, want)
	}
	if got, want := pkgs["."].TestdataRefs, []string{"."}; !slices.Equal(got, want) {
		t.Errorf("root testdata refs %v, want %v", got, want)
	}
	if len(pkgs["a"].Deps) != 0 || len(pkgs["a"].TestdataRefs) != 0 {
		t.Errorf("a = %+v, want no deps and refs", pkgs["a"])
	}
}

func TestGlobPrefix(t *testing.T) {
	tests := []struct{ in, want string }{
		{"testdata/a.tif", "testdata/a.tif"},
		{"../lerc/testdata/gdal/*.tif", "../lerc/testdata/gdal"},
		{"testdata/gen/*.lerc2", "testdata/gen"},
		{"testdata/x?/a.bin", "testdata"},
		{"testdata/[ab]/c", "testdata"},
		{"testdata/*/fixed/a.bin", "testdata"},
		{"*/testdata/a", "."},
		{"testdata/*/../../x", "."},
		{"testdata/gen/*/../a", "testdata/gen"},
		{"testdata/*/../../../lerc/testdata/x", ".."},
	}
	for _, tt := range tests {
		if got := globPrefix(tt.in); got != tt.want {
			t.Errorf("globPrefix(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// TestFixtureConsumersRootRef checks that a reference cut to the module
// root selects its package for a fixture anywhere in the module.
func TestFixtureConsumersRootRef(t *testing.T) {
	pkgs := map[string]Package{
		".":    {Dir: ".", TestdataRefs: []string{"."}},
		"lerc": {Dir: "lerc"},
	}
	if got, want := fixtureConsumers("foo/testdata/q.bin", pkgs), []string{"."}; !slices.Equal(got, want) {
		t.Errorf("consumers %v, want %v", got, want)
	}
	if got, want := fixtureConsumers("lerc/testdata/gdal/x.tif", pkgs), []string{".", "lerc"}; !slices.Equal(got, want) {
		t.Errorf("consumers %v, want %v", got, want)
	}
}
