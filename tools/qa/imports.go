package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// qualityImports is the file of the architecture rules.
const qualityImports = ".github/quality/imports.txt"

// GoPackage is one package of the output of go list -json: its import
// path, the imports of its non-test files and its cgo files. Test imports
// are not part of it: the rules govern the library code, and tests may
// import freely, for example os/exec to run a reference tool. Ignored
// are the non-test Go files that build constraints exclude, with their
// imports, and NativeFiles the assembly, C, C++, Objective-C, Fortran,
// header, SWIG and object files, whether a build includes them or not.
type GoPackage struct {
	ImportPath  string
	Imports     []string
	CgoFiles    []string
	Ignored     []IgnoredFile
	NativeFiles []string
}

// IgnoredFile is a Go file that the build constraints of the go list run
// exclude, such as crs_plan9.go on linux, a file with //go:build cgo
// under CGO_ENABLED=0 or one with //go:build ignore, and its imports.
// BuildIgnore marks a file whose constraint is exactly //go:build ignore,
// a program such as a generator that is never part of the package.
type IgnoredFile struct {
	Name        string
	Imports     []string
	BuildIgnore bool
}

// ImportEdge permits the packages matching From to import the packages
// matching To. Both are package patterns.
type ImportEdge struct{ From, To string }

// ImportDeny forbids the packages matching Pkg, except those matching
// one of Except, to import a package matching Import. Pkg and Except are
// package patterns; Import is a pattern of full import paths.
type ImportDeny struct {
	Pkg, Import string
	Except      []string
}

// ImportRules holds .github/quality/imports.txt. Module is the module
// path that makes an import internal and that package patterns are
// relative to; it comes from the command line, not from the file.
type ImportRules struct {
	Module     string
	Allow      []ImportEdge
	Deny       []ImportDeny
	DenyCgo    bool
	DenyNative bool
}

// key returns the canonical text of the rule, without its reason; the
// except patterns are sorted.
func (d ImportDeny) key() string {
	s := "deny-import " + d.Pkg + " " + d.Import
	if len(d.Except) > 0 {
		s += " except " + strings.Join(slices.Sorted(slices.Values(d.Except)), " ")
	}
	return s
}

func (e ImportEdge) key() string { return "allow " + e.From + " -> " + e.To }

// ruleSets returns as relaxing the canonical rules whose addition widens the gate,
// the allow lines, and tightening those whose addition narrows it, the
// deny lines.
func (c ImportRules) ruleSets() (relaxing, tightening map[string]bool) {
	relaxing, tightening = map[string]bool{}, map[string]bool{}
	for _, e := range c.Allow {
		relaxing[e.key()] = true
	}
	for _, d := range c.Deny {
		tightening[d.key()] = true
	}
	if c.DenyCgo {
		tightening["deny-cgo"] = true
	}
	if c.DenyNative {
		tightening["deny-native"] = true
	}
	return relaxing, tightening
}

// validPattern reports whether p is a slash-separated pattern of clean
// path segments, each a valid path.Match pattern or "**", without empty,
// "." or ".." segments.
func validPattern(p string) bool {
	if p == "" || path.Clean(p) != p || path.IsAbs(p) {
		return false
	}
	for _, s := range strings.Split(p, "/") {
		if s == "." || s == ".." {
			return false
		}
		if s == "**" {
			continue
		}
		if strings.Contains(s, "**") {
			return false
		}
		if _, err := path.Match(s, ""); err != nil {
			return false
		}
	}
	return true
}

// validPackagePattern reports whether p is a package pattern: "." for the
// root package or a valid pattern of module-relative paths.
func validPackagePattern(p string) bool { return p == "." || validPattern(p) }

// matchPackage reports whether the module-relative package pkg matches
// pattern. The root package "." matches only "." and "**". Otherwise
// the pattern is matched segment by segment as by matchGlob, where "**"
// stands for zero or more segments and a trailing "/**" for every
// package below a directory, not the directory itself.
func matchPackage(pattern, pkg string) bool {
	if pkg == "." || pattern == "." {
		return pattern == pkg || pattern == "**"
	}
	return matchSegments(strings.Split(pattern, "/"), strings.Split(pkg, "/"))
}

// readImportRules reads imports.txt.
func readImportRules(p string) (ImportRules, error) {
	f, err := os.Open(p) //nolint:gosec // G304: reading the rules named on the command line is the purpose
	if err != nil {
		return ImportRules{}, err
	}
	defer func() { _ = f.Close() }()
	return parseImportRules(p, f)
}

// parseImportRules parses lines "allow <from> -> <to> # <reason>",
// "deny-import <pkg> <import> [except <pkg>...] # <reason>" and
// "deny-cgo # <reason>" and "deny-native # <reason>". from, to, pkg and the except patterns are
// package patterns (validPackagePattern); import is a pattern of full
// import paths. Every line needs a reason; blank lines and lines of only
// a comment are ignored. An unknown key, a malformed line or pattern, a
// repeated rule and a repeated except pattern are errors. name appears
// in error messages.
func parseImportRules(name string, r io.Reader) (ImportRules, error) {
	var cfg ImportRules
	seen := map[string]bool{}
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line, reason, _ := strings.Cut(sc.Text(), "#")
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		err := func() error {
			if strings.TrimSpace(reason) == "" {
				return errors.New("want a reason after \"#\"")
			}
			var key string
			switch f[0] {
			case "allow":
				if len(f) != 4 || f[2] != "->" {
					return errors.New("want \"allow <from> -> <to>\"")
				}
				for _, p := range []string{f[1], f[3]} {
					if !validPackagePattern(p) {
						return fmt.Errorf("package pattern %q is not \".\" or a clean module-relative pattern", p)
					}
				}
				e := ImportEdge{From: f[1], To: f[3]}
				key = e.key()
				cfg.Allow = append(cfg.Allow, e)
			case "deny-import":
				if len(f) < 3 || (len(f) > 3 && (f[3] != "except" || len(f) == 4)) {
					return errors.New("want \"deny-import <pkg> <import> [except <pkg>...]\"")
				}
				d := ImportDeny{Pkg: f[1], Import: f[2]}
				if len(f) > 4 {
					d.Except = f[4:]
				}
				for _, p := range append([]string{d.Pkg}, d.Except...) {
					if !validPackagePattern(p) {
						return fmt.Errorf("package pattern %q is not \".\" or a clean module-relative pattern", p)
					}
				}
				if !validPattern(d.Import) {
					return fmt.Errorf("import pattern %q is not a clean import path pattern", d.Import)
				}
				if s := slices.Sorted(slices.Values(d.Except)); len(slices.Compact(s)) != len(d.Except) {
					return errors.New("an except pattern is repeated")
				}
				key = d.key()
				cfg.Deny = append(cfg.Deny, d)
			case "deny-cgo", "deny-native":
				if len(f) != 1 {
					return fmt.Errorf("want \"%s\"", f[0])
				}
				key = f[0]
				cfg.DenyCgo = cfg.DenyCgo || f[0] == "deny-cgo"
				cfg.DenyNative = cfg.DenyNative || f[0] == "deny-native"
			default:
				return fmt.Errorf("unknown key %q", f[0])
			}
			if seen[key] {
				return fmt.Errorf("rule %q repeated", key)
			}
			seen[key] = true
			return nil
		}()
		if err != nil {
			return cfg, fmt.Errorf("%s:%d: %w", name, n, err)
		}
	}
	return cfg, sc.Err()
}

// relPackage returns the import path p relative to module, "." for the
// module itself, and whether p lies in the module.
func relPackage(p, module string) (string, bool) {
	if p == module {
		return ".", true
	}
	rel, ok := strings.CutPrefix(p, module+"/")
	return rel, ok && rel != ""
}

// EvaluateImports checks the packages against the rules and returns the
// findings, sorted by package and then in the order of the imports:
//
//   - cgo_forbidden for a package with cgo files or an import of "C",
//     also in an ignored file, when the rules have deny-cgo;
//   - native_code_forbidden for each native file when the rules have
//     deny-native;
//   - import_denied for an import that a deny-import line forbids, also
//     in an ignored file;
//   - import_not_allowed for an import of another package of the module
//     that no allow line permits, also in an ignored file;
//   - import_target_unlisted for an import of a path inside the module
//     that is not a listed package, such as a directory below testdata,
//     also in an ignored file;
//   - stale_rule, last and not blocking, for an allow line whose from or
//     to pattern and a deny-import line whose pattern matches no listed
//     package.
//
// The rules apply to every non-test file regardless of build
// constraints, except that allow and import_target_unlisted skip the
// files with //go:build ignore. Packages outside the module are
// skipped; parseGoList rejects them. Path is the module-relative package,
// empty for stale_rule, and Detail the import, module-relative when it is
// internal, followed by " in <file>" for an ignored file, the file, or
// the rule.
func EvaluateImports(pkgs []GoPackage, cfg ImportRules) []Finding {
	sorted := slices.SortedFunc(slices.Values(pkgs), func(a, b GoPackage) int { return strings.Compare(a.ImportPath, b.ImportPath) })
	listed := map[string]bool{}
	for _, p := range sorted {
		if rel, ok := relPackage(p.ImportPath, cfg.Module); ok {
			listed[rel] = true
		}
	}
	var out []Finding
	for _, p := range sorted {
		from, ok := relPackage(p.ImportPath, cfg.Module)
		if !ok {
			continue
		}
		f := func(reason, detail string) {
			out = append(out, Finding{Path: from, Kind: "import", Reason: reason, Detail: detail})
		}
		if cfg.DenyCgo {
			switch {
			case len(p.CgoFiles) > 0:
				f("cgo_forbidden", strings.Join(p.CgoFiles, " "))
			case slices.Contains(p.Imports, "C"):
				f("cgo_forbidden", "C")
			}
			for _, ig := range p.Ignored {
				if slices.Contains(ig.Imports, "C") {
					f("cgo_forbidden", ig.Name)
				}
			}
		}
		if cfg.DenyNative {
			for _, n := range p.NativeFiles {
				f("native_code_forbidden", n)
			}
		}
		denied := func(imp string) bool {
			return slices.ContainsFunc(cfg.Deny, func(d ImportDeny) bool { return d.denies(from, imp) })
		}
		check := func(imp, suffix string, graph bool) {
			to, internal := relPackage(imp, cfg.Module)
			detail := imp
			if internal {
				detail = to
			}
			detail += suffix
			if denied(imp) {
				f("import_denied", detail)
			}
			if !internal || !graph {
				return
			}
			if !slices.ContainsFunc(cfg.Allow, func(e ImportEdge) bool { return matchPackage(e.From, from) && matchPackage(e.To, to) }) {
				f("import_not_allowed", detail)
			}
			if !listed[to] {
				f("import_target_unlisted", detail)
			}
		}
		for _, imp := range p.Imports {
			check(imp, "", true)
		}
		for _, ig := range p.Ignored {
			for _, imp := range ig.Imports {
				check(imp, " in "+ig.Name, !ig.BuildIgnore)
			}
		}
	}
	anyListed := func(pattern string, except []string) bool {
		for pkg := range listed {
			if matchPackage(pattern, pkg) && !slices.ContainsFunc(except, func(e string) bool { return matchPackage(e, pkg) }) {
				return true
			}
		}
		return false
	}
	for _, e := range cfg.Allow {
		if !anyListed(e.From, nil) || !anyListed(e.To, nil) {
			out = append(out, Finding{Kind: "import", Reason: "stale_rule", Detail: e.key()})
		}
	}
	for _, d := range cfg.Deny {
		if !anyListed(d.Pkg, d.Except) {
			out = append(out, Finding{Kind: "import", Reason: "stale_rule", Detail: d.key()})
		}
	}
	return out
}

// denies reports whether the rule forbids the module-relative package pkg
// to import the full import path imp.
func (d ImportDeny) denies(pkg, imp string) bool {
	if !matchPackage(d.Pkg, pkg) || !matchSegments(strings.Split(d.Import, "/"), strings.Split(imp, "/")) {
		return false
	}
	return !slices.ContainsFunc(d.Except, func(e string) bool { return matchPackage(e, pkg) })
}

// goListPackage holds the fields of go list -json that qa reads.
type goListPackage struct {
	Dir               string
	ImportPath        string
	ForTest           string
	Module            *struct{ Path, Dir string }
	Imports           []string
	CgoFiles          []string
	IgnoredGoFiles    []string
	IgnoredOtherFiles []string
	SFiles            []string
	SysoFiles         []string
	CFiles            []string
	CXXFiles          []string
	MFiles            []string
	FFiles            []string
	HFiles            []string
	SwigFiles         []string
	SwigCXXFiles      []string
	Incomplete        bool
	Error             *struct{ Err string }
	DepsErrors        []struct{ Err string }
}

// nativeExts are the extensions of the files that go list reports as
// SFiles, SysoFiles, CFiles, CXXFiles, MFiles, FFiles, HFiles, SwigFiles
// and SwigCXXFiles; an ignored file with one of them is native as well.
var nativeExts = []string{
	".s", ".S", ".sx", ".syso", ".c", ".cc", ".cpp", ".cxx", ".m",
	".f", ".F", ".for", ".f90", ".h", ".hh", ".hpp", ".hxx", ".swig", ".swigcxx",
}

// ignoredFiles parses the imports of the ignored non-test Go files of p
// in its directory, whatever their build constraints, and returns them
// with the ignored native files. A file that cannot be read or parsed is
// an error.
func ignoredFiles(p goListPackage) ([]IgnoredFile, []string, error) {
	var out []IgnoredFile
	var native []string
	for _, name := range p.IgnoredGoFiles {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		if name != filepath.Base(name) || strings.ContainsAny(name, `/\`) {
			return nil, nil, fmt.Errorf("package %s: ignored file %q is not a base name", p.ImportPath, name)
		}
		if !filepath.IsAbs(p.Dir) {
			return nil, nil, fmt.Errorf("package %s: ignored file %s without an absolute Dir", p.ImportPath, name)
		}
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(p.Dir, name), nil, parser.ImportsOnly|parser.ParseComments)
		if err != nil {
			return nil, nil, fmt.Errorf("package %s: ignored file: %w", p.ImportPath, err)
		}
		ig := IgnoredFile{Name: name, BuildIgnore: buildIgnore(file)}
		for _, spec := range file.Imports {
			imp, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return nil, nil, fmt.Errorf("package %s: ignored file %s: import %s: %w", p.ImportPath, name, spec.Path.Value, err)
			}
			ig.Imports = append(ig.Imports, imp)
		}
		out = append(out, ig)
	}
	for _, name := range p.IgnoredOtherFiles {
		if slices.Contains(nativeExts, filepath.Ext(name)) {
			native = append(native, name)
		}
	}
	return out, native, nil
}

// buildIgnore reports whether the build constraint of file, a
// //go:build line before the package clause, is exactly the tag ignore.
func buildIgnore(file *ast.File) bool {
	for _, g := range file.Comments {
		if g.Pos() >= file.Package {
			break
		}
		for _, c := range g.List {
			if !constraint.IsGoBuild(c.Text) {
				continue
			}
			expr, err := constraint.Parse(c.Text)
			if err != nil {
				return false
			}
			tag, ok := expr.(*constraint.TagExpr)
			return ok && tag.Tag == "ignore"
		}
	}
	return false
}

// insideDir reports whether the absolute path p is dir or lies below it.
func insideDir(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// parseGoList reads the concatenated JSON objects of go list -json. A
// package that go list could not load, a test variant, a package outside
// module and an empty list are errors, so that a failed go list never
// passes. A package with a Dir needs the Dir of its module, the same
// absolute path for every package, and its Dir must lie inside it; the
// ignored Go files are read from there (ignoredFiles). A package listed more than once, as when the
// lists of several GOOS values are concatenated, is merged: its imports,
// cgo files, ignored files and native files are the union of all entries.
func parseGoList(r io.Reader, module string) ([]GoPackage, error) {
	byPath := map[string]*GoPackage{}
	root := ""
	dec := json.NewDecoder(r)
	for {
		var p goListPackage
		if err := dec.Decode(&p); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("go list output: %w", err)
		}
		switch {
		case p.ImportPath == "":
			return nil, errors.New("go list output: a package without ImportPath")
		case p.Error != nil:
			return nil, fmt.Errorf("go list output: package %s: %s", p.ImportPath, p.Error.Err)
		case len(p.DepsErrors) > 0:
			return nil, fmt.Errorf("go list output: package %s: dependency error: %s", p.ImportPath, p.DepsErrors[0].Err)
		case p.Incomplete:
			return nil, fmt.Errorf("go list output: package %s is incomplete", p.ImportPath)
		case p.ForTest != "" || strings.ContainsAny(p.ImportPath, " [") || strings.HasSuffix(p.ImportPath, ".test"):
			return nil, fmt.Errorf("go list output: %s is a test variant; list without -test", p.ImportPath)
		case p.Module != nil && p.Module.Path != module:
			return nil, fmt.Errorf("go list output: package %s is in module %s, not %s", p.ImportPath, p.Module.Path, module)
		}
		if _, ok := relPackage(p.ImportPath, module); !ok {
			return nil, fmt.Errorf("go list output: package %s is outside module %s", p.ImportPath, module)
		}
		if p.Dir != "" {
			switch {
			case p.Module == nil || !filepath.IsAbs(p.Module.Dir):
				return nil, fmt.Errorf("go list output: package %s has a Dir but no absolute module Dir", p.ImportPath)
			case root != "" && filepath.Clean(p.Module.Dir) != root:
				return nil, fmt.Errorf("go list output: package %s is in module directory %s, not %s", p.ImportPath, p.Module.Dir, root)
			case !filepath.IsAbs(p.Dir) || !insideDir(filepath.Clean(p.Module.Dir), filepath.Clean(p.Dir)):
				return nil, fmt.Errorf("go list output: directory %s of package %s is outside the module directory %s", p.Dir, p.ImportPath, p.Module.Dir)
			}
			root = filepath.Clean(p.Module.Dir)
		}
		g, ok := byPath[p.ImportPath]
		if !ok {
			g = &GoPackage{ImportPath: p.ImportPath}
			byPath[p.ImportPath] = g
		}
		g.Imports = slices.Compact(slices.Sorted(slices.Values(append(g.Imports, p.Imports...))))
		g.CgoFiles = slices.Compact(slices.Sorted(slices.Values(append(g.CgoFiles, p.CgoFiles...))))
		ignored, native, err := ignoredFiles(p)
		if err != nil {
			return nil, fmt.Errorf("go list output: %w", err)
		}
		for _, ig := range ignored {
			if !slices.ContainsFunc(g.Ignored, func(x IgnoredFile) bool { return x.Name == ig.Name }) {
				g.Ignored = append(g.Ignored, ig)
			}
		}
		for _, l := range [][]string{native, p.SFiles, p.SysoFiles, p.CFiles, p.CXXFiles, p.MFiles, p.FFiles, p.HFiles, p.SwigFiles, p.SwigCXXFiles} {
			g.NativeFiles = append(g.NativeFiles, l...)
		}
		g.NativeFiles = slices.Compact(slices.Sorted(slices.Values(g.NativeFiles)))
	}
	if len(byPath) == 0 {
		return nil, errors.New("go list output is empty; did go list fail?")
	}
	var out []GoPackage
	for _, k := range slices.Sorted(maps.Keys(byPath)) {
		out = append(out, *byPath[k])
	}
	return out, nil
}

// runImports is qa imports: it checks the imports of the packages that go
// list -json wrote to -list against the rules in -config.
func runImports(args []string) (err error) {
	fs := flag.NewFlagSet("imports", flag.ContinueOnError)
	rep := newGateReport("architecture", categoryCode,
		`CGO_ENABLED=1 go list -json ./... > "$PWD/packages.json" && go -C tools/qa run . imports -config "$PWD/.github/quality/imports.txt" -list "$PWD/packages.json"`)
	rep.register(fs)
	config := fs.String("config", "", "architecture rules (.github/quality/imports.txt, required)")
	list := fs.String("list", "", "output of go list -json ./... of the module (required)")
	module := fs.String("module", "github.com/jobrunner/geotiff", "module path")
	if err := rep.parse(fs, args); err != nil {
		return err
	}
	defer func() { err = rep.finish(err) }()
	switch {
	case fs.NArg() > 0:
		return fmt.Errorf("imports: unexpected arguments %q", fs.Args())
	case *config == "" || *list == "":
		return errors.New("imports: -config and -list are required")
	}
	cfg, err := readImportRules(*config)
	if err != nil {
		return err
	}
	rep.artifact(filepath.Base(*config))
	cfg.Module = *module
	data, err := os.ReadFile(*list)
	if err != nil {
		return err
	}
	pkgs, err := parseGoList(bytes.NewReader(data), *module)
	if err != nil {
		return err
	}
	rep.artifact(filepath.Base(*list))
	failed := false
	for _, f := range EvaluateImports(pkgs, cfg) {
		it := Item{Package: f.Path, Name: f.Detail, Reason: f.Reason}
		switch f.Reason {
		case "import_not_allowed":
			it.Expected = "an allow line for " + f.Path + " -> " + f.Detail
		case "import_denied":
			it.Expected = "no such import"
		case "cgo_forbidden":
			it.Expected = "no cgo"
		case "native_code_forbidden":
			it.Expected = "no native code"
		case "import_target_unlisted":
			it.Expected = "an import of a package that go list lists"
		case "stale_rule":
			rep.add(it)
			fmt.Printf("note: %s matches no package\n", f.Detail)
			continue
		}
		rep.add(it)
		failed = true
		fmt.Printf("FAIL %s: %s %s\n", f.Path, f.Reason, f.Detail)
	}
	if failed {
		return errGate
	}
	fmt.Printf("ok: %d packages follow %s\n", len(pkgs), filepath.Base(*config))
	return nil
}
