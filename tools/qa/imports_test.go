package main

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const testModule = "github.com/jobrunner/geotiff"

// testImportRules is a rule set in the shape of the planned imports.txt.
const testImportRules = `# test rules
allow . -> codec # a
allow . -> crs # a
allow . -> source # a
allow codec -> internal/ccitt # a
allow codec -> lerc # a
allow tile -> . # a
allow tile -> crs # a
allow cmd/** -> . # a
allow cmd/** -> source # a
deny-import ** C # a
deny-import ** unsafe # a
deny-import ** os/exec except cmd/** examples/** # a
deny-cgo # a
`

func mustImportRules(t *testing.T, s string) ImportRules {
	t.Helper()
	cfg, err := parseImportRules("imports.txt", strings.NewReader(s))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Module = testModule
	return cfg
}

// pkg returns a package of the test module; rel "." is the root, and an
// import that starts with "./" is internal.
func pkg(rel string, imports ...string) GoPackage {
	p := GoPackage{ImportPath: testModule}
	if rel != "." {
		p.ImportPath += "/" + rel
	}
	for _, i := range imports {
		switch {
		case i == "./":
			p.Imports = append(p.Imports, testModule)
		case strings.HasPrefix(i, "./"):
			p.Imports = append(p.Imports, testModule+"/"+i[2:])
		default:
			p.Imports = append(p.Imports, i)
		}
	}
	return p
}

func TestEvaluateImports(t *testing.T) {
	cgo := pkg("codec", "fmt")
	cgo.CgoFiles = []string{"zlib_cgo.go"}
	tests := []struct {
		name string
		pkgs []GoPackage
		want []Finding
	}{
		{"allowed_edge", []GoPackage{pkg("tile", "./crs", "fmt")}, nil},
		{"root_edges", []GoPackage{pkg(".", "./codec", "./crs", "./source", "io")}, nil},
		{"forbidden_edge", []GoPackage{pkg("crs", "./", "math")},
			[]Finding{{Path: "crs", Kind: "import", Reason: "import_not_allowed", Detail: "."}}},
		{"import_C", []GoPackage{pkg("lerc", "C", "fmt")},
			[]Finding{
				{Path: "lerc", Kind: "import", Reason: "cgo_forbidden", Detail: "C"},
				{Path: "lerc", Kind: "import", Reason: "import_denied", Detail: "C"},
			}},
		{"cgo_files", []GoPackage{cgo},
			[]Finding{{Path: "codec", Kind: "import", Reason: "cgo_forbidden", Detail: "zlib_cgo.go"}}},
		{"unsafe_in_library", []GoPackage{pkg("codec", "unsafe")},
			[]Finding{{Path: "codec", Kind: "import", Reason: "import_denied", Detail: "unsafe"}}},
		{"os_exec_in_library", []GoPackage{pkg(".", "os/exec")},
			[]Finding{{Path: ".", Kind: "import", Reason: "import_denied", Detail: "os/exec"}}},
		{"os_exec_in_cmd", []GoPackage{pkg("cmd/geotiffinfo", "./", "./source", "os/exec")}, nil},
		{"os_exec_in_examples", []GoPackage{pkg("examples/pointserver", "os/exec")}, nil},
		{"unsafe_in_cmd", []GoPackage{pkg("cmd/geotiffinfo", "unsafe")},
			[]Finding{{Path: "cmd/geotiffinfo", Kind: "import", Reason: "import_denied", Detail: "unsafe"}}},
		{"unknown_package", []GoPackage{pkg("newpkg", "./crs", "./lerc", "fmt")},
			[]Finding{
				{Path: "newpkg", Kind: "import", Reason: "import_not_allowed", Detail: "crs"},
				{Path: "newpkg", Kind: "import", Reason: "import_not_allowed", Detail: "lerc"},
			}},
		{"unknown_package_without_internal_edges", []GoPackage{pkg("newpkg", "fmt", "math")}, nil},
		{"cmd_glob_does_not_cover_examples", []GoPackage{pkg("examples/pointserver", "./")},
			[]Finding{{Path: "examples/pointserver", Kind: "import", Reason: "import_not_allowed", Detail: "."}}},
		{"sorted_by_package", []GoPackage{pkg("source", "./crs"), pkg("crs", "./source")},
			[]Finding{
				{Path: "crs", Kind: "import", Reason: "import_not_allowed", Detail: "source"},
				{Path: "source", Kind: "import", Reason: "import_not_allowed", Detail: "crs"},
			}},
	}
	cfg := mustImportRules(t, testImportRules)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := EvaluateImports(tc.pkgs, cfg)
			if !slices.Equal(got, tc.want) {
				t.Errorf("got %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

// TestEvaluateImportsWithoutDenyCgo checks that import "C" is not a
// cgo_forbidden finding without deny-cgo; deny-import C still applies.
func TestEvaluateImportsWithoutDenyCgo(t *testing.T) {
	cfg := mustImportRules(t, "deny-import ** C # a\n")
	got := EvaluateImports([]GoPackage{pkg("lerc", "C")}, cfg)
	want := []Finding{{Path: "lerc", Kind: "import", Reason: "import_denied", Detail: "C"}}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestMatchPackage(t *testing.T) {
	for _, tc := range []struct {
		pattern, pkg string
		want         bool
	}{
		{".", ".", true},
		{".", "crs", false},
		{"**", ".", true},
		{"**", "internal/ccitt", true},
		{"*", ".", false},
		{"*", "crs", true},
		{"*", "internal/ccitt", false},
		{"crs", "crs", true},
		{"crs", "x/crs", false},
		{"cmd/**", "cmd", false},
		{"cmd/**", "cmd/geotiffinfo", true},
		{"cmd/**", "cmd/a/b", true},
		{"internal/*", "internal/ccitt", true},
	} {
		if got := matchPackage(tc.pattern, tc.pkg); got != tc.want {
			t.Errorf("matchPackage(%q, %q) = %v, want %v", tc.pattern, tc.pkg, got, tc.want)
		}
	}
}

func TestParseImportRules(t *testing.T) {
	cfg := mustImportRules(t, testImportRules)
	if len(cfg.Allow) != 9 || len(cfg.Deny) != 3 || !cfg.DenyCgo {
		t.Fatalf("got %+v", cfg)
	}
	if d := cfg.Deny[2]; d.Pkg != "**" || d.Import != "os/exec" || !slices.Equal(d.Except, []string{"cmd/**", "examples/**"}) {
		t.Errorf("deny %+v", d)
	}
	if a := cfg.Allow[0]; a != (ImportEdge{From: ".", To: "codec"}) {
		t.Errorf("allow %+v", a)
	}
}

func TestParseImportRulesErrors(t *testing.T) {
	for name, s := range map[string]string{
		"no_reason":          "allow . -> crs\n",
		"empty_reason":       "allow . -> crs #  \n",
		"unknown_key":        "exclude crs # a\n",
		"allow_no_arrow":     "allow . crs # a\n",
		"allow_fields":       "allow . -> crs lerc # a\n",
		"allow_repeated":     "allow . -> crs # a\nallow . -> crs # b\n",
		"deny_fields":        "deny-import ** # a\n",
		"deny_empty_except":  "deny-import ** os/exec except # a\n",
		"deny_no_except_kw":  "deny-import ** os/exec cmd/** # a\n",
		"deny_repeated":      "deny-import ** unsafe # a\ndeny-import ** unsafe # b\n",
		"except_repeated":    "deny-import ** os/exec except cmd/** cmd/** # a\n",
		"cgo_fields":         "deny-cgo yes # a\n",
		"cgo_repeated":       "deny-cgo # a\ndeny-cgo # b\n",
		"absolute":           "allow /crs -> lerc # a\n",
		"dot_dot":            "allow ../crs -> lerc # a\n",
		"unclean":            "allow crs/ -> lerc # a\n",
		"inner_dot":          "allow ./crs -> lerc # a\n",
		"bad_glob":           "allow cr[s -> lerc # a\n",
		"partial_double":     "allow cmd/a** -> . # a\n",
		"import_dot":         "deny-import ** . # a\n",
		"import_bad_glob":    "deny-import ** os/[exec # a\n",
		"except_bad_pattern": "deny-import ** os/exec except ../x # a\n",
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := parseImportRules("imports.txt", strings.NewReader(s)); err == nil {
				t.Errorf("got %+v, want an error", got)
			}
		})
	}
}

// goListOutput is the shape of go list -json ./...: one object after the
// other, with fields that qa ignores.
const goListOutput = `{
	"Dir": "/src/geotiff",
	"ImportPath": "github.com/jobrunner/geotiff",
	"Name": "geotiff",
	"Module": {"Path": "github.com/jobrunner/geotiff", "Main": true},
	"GoFiles": ["tiff.go"],
	"Imports": ["fmt", "github.com/jobrunner/geotiff/crs"],
	"TestImports": ["os/exec"],
	"XTestImports": ["github.com/jobrunner/geotiff/tile"]
}
{
	"ImportPath": "github.com/jobrunner/geotiff/crs",
	"Module": {"Path": "github.com/jobrunner/geotiff"},
	"Imports": ["math"]
}
`

func TestParseGoList(t *testing.T) {
	got, err := parseGoList(strings.NewReader(goListOutput), testModule)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ImportPath != testModule || !slices.Equal(got[0].Imports, []string{"fmt", testModule + "/crs"}) {
		t.Errorf("got %+v", got)
	}
}

// TestParseGoListMerges checks that the lists of several go list runs,
// for example one per GOOS, can be concatenated: the imports and cgo
// files of a package are merged.
func TestParseGoListMerges(t *testing.T) {
	in := `{"ImportPath": "github.com/jobrunner/geotiff/source", "Imports": ["net/http"]}
{"ImportPath": "github.com/jobrunner/geotiff/source", "Imports": ["net/http", "syscall"], "CgoFiles": ["a.go"]}`
	got, err := parseGoList(strings.NewReader(in), testModule)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !slices.Equal(got[0].Imports, []string{"net/http", "syscall"}) || !slices.Equal(got[0].CgoFiles, []string{"a.go"}) {
		t.Errorf("got %+v", got)
	}
}

func TestParseGoListErrors(t *testing.T) {
	for name, s := range map[string]string{
		"empty":          "",
		"truncated":      `{"ImportPath": "github.com/jobrunner/geotiff"`,
		"not_json":       "github.com/jobrunner/geotiff\n",
		"package_error":  `{"ImportPath": "github.com/jobrunner/geotiff", "Error": {"Err": "no Go files"}}`,
		"deps_error":     `{"ImportPath": "github.com/jobrunner/geotiff", "DepsErrors": [{"Err": "cycle"}]}`,
		"incomplete":     `{"ImportPath": "github.com/jobrunner/geotiff", "Incomplete": true}`,
		"outside_module": `{"ImportPath": "github.com/jobrunner/geotiffx"}`,
		"other_module":   `{"ImportPath": "github.com/jobrunner/geotiff/x", "Module": {"Path": "github.com/jobrunner/geotiff/x"}}`,
		"test_variant":   `{"ImportPath": "github.com/jobrunner/geotiff [github.com/jobrunner/geotiff.test]", "ForTest": "github.com/jobrunner/geotiff"}`,
		"no_import_path": `{"Imports": ["fmt"]}`,
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := parseGoList(strings.NewReader(s), testModule); err == nil {
				t.Errorf("got %+v, want an error", got)
			}
		})
	}
}

func TestRunImports(t *testing.T) {
	dir := t.TempDir()
	f := writeFiles(t, dir, "imports.txt", testImportRules, "packages.json", goListOutput)
	rp := filepath.Join(dir, "report.json")
	if err := runImports([]string{"-config", f[0], "-list", f[1], "-report", rp, "-commit", testSHA}); err != nil {
		t.Fatal(err)
	}
	r := wantReport(t, rp, "architecture", statusPassed, categoryCode)
	if len(r.Items) != 0 || !slices.Equal(r.Artifacts, []string{"imports.txt", "packages.json"}) {
		t.Errorf("report %+v", r)
	}

	bad := strings.Replace(goListOutput, `"Imports": ["math"]`, `"Imports": ["github.com/jobrunner/geotiff", "unsafe"]`, 1)
	f = writeFiles(t, dir, "packages.json", bad)
	err := runImports([]string{"-config", filepath.Join(dir, "imports.txt"), "-list", f[0], "-report", rp, "-commit", testSHA})
	if !errors.Is(err, errGate) {
		t.Fatalf("error %v, want errGate", err)
	}
	r = wantReport(t, rp, "architecture", statusFailed, categoryCode)
	want := []Item{
		{Package: "crs", Name: ".", Reason: "import_not_allowed", Expected: "an allow line for crs -> ."},
		{Package: "crs", Name: "unsafe", Reason: "import_denied", Expected: "no import of unsafe"},
	}
	if !slices.Equal(r.Items, want) {
		t.Errorf("items %+v\nwant %+v", r.Items, want)
	}
}

func TestRunImportsErrors(t *testing.T) {
	dir := t.TempDir()
	f := writeFiles(t, dir, "imports.txt", testImportRules, "packages.json", goListOutput, "bad.txt", "bogus # a\n", "empty.json", "")
	for name, args := range map[string][]string{
		"no_config":      {"-list", f[1]},
		"no_list":        {"-config", f[0]},
		"missing_config": {"-config", filepath.Join(dir, "absent.txt"), "-list", f[1]},
		"missing_list":   {"-config", f[0], "-list", filepath.Join(dir, "absent.json")},
		"bad_config":     {"-config", f[2], "-list", f[1]},
		"empty_list":     {"-config", f[0], "-list", f[3]},
		"arguments":      {"-config", f[0], "-list", f[1], "extra"},
	} {
		t.Run(name, func(t *testing.T) {
			rp := filepath.Join(t.TempDir(), "report.json")
			err := runImports(append([]string{"-report", rp, "-commit", testSHA}, args...))
			if err == nil || errors.Is(err, errGate) {
				t.Fatalf("error %v, want an input error", err)
			}
			wantReport(t, rp, "architecture", statusError, categoryInfrastructure)
		})
	}
}
