package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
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
deny-native # a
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

// modulePackages lists the packages of the test module without imports,
// so that every internal import target of a test case is listed.
func modulePackages() []GoPackage {
	var out []GoPackage
	for _, p := range []string{".", "codec", "crs", "source", "internal/ccitt", "lerc", "tile", "cmd/geotiffinfo", "examples/pointserver"} {
		out = append(out, pkg(p))
	}
	return out
}

// withoutStale drops the stale_rule findings.
func withoutStale(fs []Finding) []Finding {
	return slices.DeleteFunc(fs, func(f Finding) bool { return f.Reason == "stale_rule" })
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
		{"import_target_unlisted", []GoPackage{pkg(".", "./testdata/helper")},
			[]Finding{
				{Path: ".", Kind: "import", Reason: "import_not_allowed", Detail: "testdata/helper"},
				{Path: ".", Kind: "import", Reason: "import_target_unlisted", Detail: "testdata/helper"},
			}},
		{"import_target_unlisted_allowed", []GoPackage{pkg("tile", "./_internal")},
			[]Finding{
				{Path: "tile", Kind: "import", Reason: "import_not_allowed", Detail: "_internal"},
				{Path: "tile", Kind: "import", Reason: "import_target_unlisted", Detail: "_internal"},
			}},
		{"ignored_unsafe", []GoPackage{{ImportPath: testModule + "/crs", Ignored: []IgnoredFile{{Name: "crs_plan9.go", Imports: []string{"math", "unsafe"}}}}},
			[]Finding{{Path: "crs", Kind: "import", Reason: "import_denied", Detail: "unsafe in crs_plan9.go"}}},
		{"ignored_C", []GoPackage{{ImportPath: testModule + "/lerc", Ignored: []IgnoredFile{{Name: "lerc_cgo.go", Imports: []string{"C"}}}}},
			[]Finding{
				{Path: "lerc", Kind: "import", Reason: "cgo_forbidden", Detail: "lerc_cgo.go"},
				{Path: "lerc", Kind: "import", Reason: "import_denied", Detail: "C in lerc_cgo.go"},
			}},
		{"ignored_internal_edge", []GoPackage{{ImportPath: testModule + "/crs", Ignored: []IgnoredFile{{Name: "x.go", Imports: []string{testModule, testModule + "/testdata/h"}}}}},
			[]Finding{
				{Path: "crs", Kind: "import", Reason: "import_not_allowed", Detail: ". in x.go"},
				{Path: "crs", Kind: "import", Reason: "import_not_allowed", Detail: "testdata/h in x.go"},
				{Path: "crs", Kind: "import", Reason: "import_target_unlisted", Detail: "testdata/h in x.go"},
			}},
		{"build_ignore_edge_not_checked", []GoPackage{{ImportPath: testModule + "/crs", Ignored: []IgnoredFile{{Name: "gen.go", Imports: []string{testModule, "unsafe"}, BuildIgnore: true}}}},
			[]Finding{{Path: "crs", Kind: "import", Reason: "import_denied", Detail: "unsafe in gen.go"}}},
		{"native_code", []GoPackage{{ImportPath: testModule + "/codec", NativeFiles: []string{"a_amd64.s", "blob.syso"}}},
			[]Finding{
				{Path: "codec", Kind: "import", Reason: "native_code_forbidden", Detail: "a_amd64.s"},
				{Path: "codec", Kind: "import", Reason: "native_code_forbidden", Detail: "blob.syso"},
			}},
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
			got := withoutStale(EvaluateImports(append(tc.pkgs, modulePackages()...), cfg))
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
	if len(cfg.Allow) != 9 || len(cfg.Deny) != 3 || !cfg.DenyCgo || !cfg.DenyNative {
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
		"native_fields":      "deny-native all # a\n",
		"native_repeated":    "deny-native # a\ndeny-native # b\n",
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
	"Module": {"Path": "github.com/jobrunner/geotiff", "Main": true, "Dir": "/src/geotiff"},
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
		"empty":               "",
		"truncated":           `{"ImportPath": "github.com/jobrunner/geotiff"`,
		"not_json":            "github.com/jobrunner/geotiff\n",
		"package_error":       `{"ImportPath": "github.com/jobrunner/geotiff", "Error": {"Err": "no Go files"}}`,
		"deps_error":          `{"ImportPath": "github.com/jobrunner/geotiff", "DepsErrors": [{"Err": "cycle"}]}`,
		"incomplete":          `{"ImportPath": "github.com/jobrunner/geotiff", "Incomplete": true}`,
		"outside_module":      `{"ImportPath": "github.com/jobrunner/geotiffx"}`,
		"other_module":        `{"ImportPath": "github.com/jobrunner/geotiff/x", "Module": {"Path": "github.com/jobrunner/geotiff/x"}}`,
		"test_variant":        `{"ImportPath": "github.com/jobrunner/geotiff [github.com/jobrunner/geotiff.test]", "ForTest": "github.com/jobrunner/geotiff"}`,
		"test_binary":         `{"ImportPath": "github.com/jobrunner/geotiff/crs.test"}`,
		"ignored_no_dir":      `{"ImportPath": "github.com/jobrunner/geotiff/crs", "IgnoredGoFiles": ["x.go"]}`,
		"ignored_path":        `{"ImportPath": "github.com/jobrunner/geotiff/crs", "Dir": "/tmp", "IgnoredGoFiles": ["../x.go"]}`,
		"ignored_absent":      `{"ImportPath": "github.com/jobrunner/geotiff/crs", "Dir": "/nonexistent-qa-dir/crs", "Module": {"Path": "github.com/jobrunner/geotiff", "Dir": "/nonexistent-qa-dir"}, "IgnoredGoFiles": ["x.go"]}`,
		"dir_no_module":       `{"ImportPath": "github.com/jobrunner/geotiff/crs", "Dir": "/src/geotiff/crs"}`,
		"dir_outside":         `{"ImportPath": "github.com/jobrunner/geotiff/crs", "Dir": "/elsewhere/crs", "Module": {"Path": "github.com/jobrunner/geotiff", "Dir": "/src/geotiff"}}`,
		"dir_sibling":         `{"ImportPath": "github.com/jobrunner/geotiff/crs", "Dir": "/src/geotiff2/crs", "Module": {"Path": "github.com/jobrunner/geotiff", "Dir": "/src/geotiff"}}`,
		"dir_relative":        `{"ImportPath": "github.com/jobrunner/geotiff/crs", "Dir": "crs", "Module": {"Path": "github.com/jobrunner/geotiff", "Dir": "/src/geotiff"}}`,
		"module_dir_relative": `{"ImportPath": "github.com/jobrunner/geotiff/crs", "Dir": "/src/geotiff/crs", "Module": {"Path": "github.com/jobrunner/geotiff", "Dir": "src"}}`,
		"module_dirs_differ": `{"ImportPath": "github.com/jobrunner/geotiff", "Dir": "/src/geotiff", "Module": {"Path": "github.com/jobrunner/geotiff", "Dir": "/src/geotiff"}}
{"ImportPath": "github.com/jobrunner/geotiff/crs", "Dir": "/other/crs", "Module": {"Path": "github.com/jobrunner/geotiff", "Dir": "/other"}}`,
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
	f := writeFiles(t, dir, "imports.txt", "allow . -> crs # a\ndeny-import ** unsafe # b\ndeny-cgo # c\n", "packages.json", goListOutput)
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
		{Package: "crs", Name: "unsafe", Reason: "import_denied", Expected: "no such import"},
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

// TestEvaluateImportsStale checks that an allow or deny-import line that
// matches no listed package is a stale_rule, last and without a package.
func TestEvaluateImportsStale(t *testing.T) {
	cfg := mustImportRules(t, "allow . -> crs # a\nallow . -> gone # b\nallow old/** -> . # c\ndeny-import ** unsafe # d\ndeny-import cmd/** os/exec # e\ndeny-import ** os/exec except crs . # f\n")
	got := EvaluateImports([]GoPackage{pkg(".", "./crs"), pkg("crs")}, cfg)
	want := []Finding{
		{Kind: "import", Reason: "stale_rule", Detail: "allow . -> gone"},
		{Kind: "import", Reason: "stale_rule", Detail: "allow old/** -> ."},
		{Kind: "import", Reason: "stale_rule", Detail: "deny-import cmd/** os/exec"},
		{Kind: "import", Reason: "stale_rule", Detail: "deny-import ** os/exec except . crs"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}

// TestRunImportsStaleNotBlocking checks that a stale rule is reported but
// does not fail the gate.
func TestRunImportsStaleNotBlocking(t *testing.T) {
	dir := t.TempDir()
	f := writeFiles(t, dir, "imports.txt", "allow . -> crs # a\nallow . -> gone # b\n", "packages.json", goListOutput)
	rp := filepath.Join(dir, "report.json")
	if err := runImports([]string{"-config", f[0], "-list", f[1], "-report", rp, "-commit", testSHA}); err != nil {
		t.Fatal(err)
	}
	r := wantReport(t, rp, "architecture", statusPassed, categoryCode)
	if want := []Item{{Name: "allow . -> gone", Reason: "stale_rule"}}; !slices.Equal(r.Items, want) {
		t.Errorf("items %+v, want %+v", r.Items, want)
	}
}

// TestImportsBuildConstraints reproduces the files that a go list run
// does not build: crs_plan9.go with import "unsafe", a file with
// //go:build cgo and import "C" under CGO_ENABLED=0, a file with
// //go:build ignore, assembly and an object file. go list reports them
// as ignored or native files, and qa imports finds each of them.
func TestImportsBuildConstraints(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	files := map[string]string{
		"go.mod":             "module example.org/m\n\ngo 1.24\n",
		"crs/crs.go":         "package crs\n",
		"crs/crs_plan9.go":   "package crs\n\nimport _ \"unsafe\"\n",
		"crs/crs_windows.go": "package crs\n\nimport _ \"example.org/m/lerc\"\n",
		"crs/crs_test.go":    "package crs\n",
		"lerc/lerc.go":       "package lerc\n",
		"lerc/lerc_cgo.go":   "//go:build cgo\n\npackage lerc\n\n// int x;\nimport \"C\"\n",
		"lerc/gen.go":        "//go:build ignore\n\npackage main\n\nimport (\n\t_ \"example.org/m/codec\"\n\t_ \"os/exec\"\n)\n",
		"codec/codec.go":     "package codec\n",
		"codec/a_amd64.s":    "",
		"codec/a_amd64.go":   "package codec\n\nfunc f()\n",
		"codec/blob.syso":    "",
		"codec/x_windows.s":  "",
	}
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(context.Background(), goBin, "list", "-e", "-json", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH=amd64", "GOWORK=off", "GOFLAGS=")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	pkgs, err := parseGoList(bytes.NewReader(out), "example.org/m")
	if err != nil {
		t.Fatal(err)
	}
	cfg := mustImportRules(t, "deny-import ** unsafe # a\ndeny-import ** os/exec # b\ndeny-cgo # c\ndeny-native # d\n")
	cfg.Module = "example.org/m"
	got := withoutStale(EvaluateImports(pkgs, cfg))
	want := []Finding{
		{Path: "codec", Kind: "import", Reason: "native_code_forbidden", Detail: "a_amd64.s"},
		{Path: "codec", Kind: "import", Reason: "native_code_forbidden", Detail: "blob.syso"},
		{Path: "codec", Kind: "import", Reason: "native_code_forbidden", Detail: "x_windows.s"},
		{Path: "crs", Kind: "import", Reason: "import_denied", Detail: "unsafe in crs_plan9.go"},
		{Path: "crs", Kind: "import", Reason: "import_not_allowed", Detail: "lerc in crs_windows.go"},
		{Path: "lerc", Kind: "import", Reason: "cgo_forbidden", Detail: "lerc_cgo.go"},
		{Path: "lerc", Kind: "import", Reason: "import_denied", Detail: "os/exec in gen.go"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}
