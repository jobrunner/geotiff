package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// qualityImports is the file of the architecture rules.
const qualityImports = ".github/quality/imports.txt"

// GoPackage is one package of the output of go list -json: its import
// path, the imports of its non-test files and its cgo files. Test imports
// are not part of it: the rules govern the library code, and tests may
// import freely, for example os/exec to run a reference tool.
type GoPackage struct {
	ImportPath string
	Imports    []string
	CgoFiles   []string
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
	Module  string
	Allow   []ImportEdge
	Deny    []ImportDeny
	DenyCgo bool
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
// "deny-cgo # <reason>". from, to, pkg and the except patterns are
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
			case "deny-cgo":
				if len(f) != 1 {
					return errors.New("want \"deny-cgo\"")
				}
				key = "deny-cgo"
				cfg.DenyCgo = true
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
// violations, sorted by package and then in the order of the imports:
// cgo_forbidden for a package with cgo files or an import of "C" when the
// rules have deny-cgo, import_denied for an import that a deny-import
// line forbids and import_not_allowed for an import of another package
// of the module that no allow line permits. Packages outside the module
// are skipped; parseGoList rejects them. Path is the module-relative
// package and Detail the import, module-relative when it is internal, or
// the cgo files.
func EvaluateImports(pkgs []GoPackage, cfg ImportRules) []Finding {
	sorted := slices.SortedFunc(slices.Values(pkgs), func(a, b GoPackage) int { return strings.Compare(a.ImportPath, b.ImportPath) })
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
		}
		for _, imp := range p.Imports {
			to, internal := relPackage(imp, cfg.Module)
			detail := imp
			if internal {
				detail = to
			}
			if slices.ContainsFunc(cfg.Deny, func(d ImportDeny) bool { return d.denies(from, imp) }) {
				f("import_denied", detail)
			}
			if internal && !slices.ContainsFunc(cfg.Allow, func(e ImportEdge) bool { return matchPackage(e.From, from) && matchPackage(e.To, to) }) {
				f("import_not_allowed", detail)
			}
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
	ImportPath string
	ForTest    string
	Module     *struct{ Path string }
	Imports    []string
	CgoFiles   []string
	Incomplete bool
	Error      *struct{ Err string }
	DepsErrors []struct{ Err string }
}

// parseGoList reads the concatenated JSON objects of go list -json. A
// package that go list could not load, a test variant, a package outside
// module and an empty list are errors, so that a failed go list never
// passes. A package listed more than once, as when the lists of several
// GOOS values are concatenated, is merged: its imports and cgo files are
// the union of all entries.
func parseGoList(r io.Reader, module string) ([]GoPackage, error) {
	byPath := map[string]*GoPackage{}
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
		case p.ForTest != "" || strings.ContainsAny(p.ImportPath, " ["):
			return nil, fmt.Errorf("go list output: %s is a test variant; list without -test", p.ImportPath)
		case p.Module != nil && p.Module.Path != module:
			return nil, fmt.Errorf("go list output: package %s is in module %s, not %s", p.ImportPath, p.Module.Path, module)
		}
		if _, ok := relPackage(p.ImportPath, module); !ok {
			return nil, fmt.Errorf("go list output: package %s is outside module %s", p.ImportPath, module)
		}
		g, ok := byPath[p.ImportPath]
		if !ok {
			g = &GoPackage{ImportPath: p.ImportPath}
			byPath[p.ImportPath] = g
		}
		g.Imports = slices.Compact(slices.Sorted(slices.Values(append(g.Imports, p.Imports...))))
		g.CgoFiles = slices.Compact(slices.Sorted(slices.Values(append(g.CgoFiles, p.CgoFiles...))))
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
	findings := EvaluateImports(pkgs, cfg)
	for _, f := range findings {
		it := Item{Package: f.Path, Name: f.Detail, Reason: f.Reason}
		switch f.Reason {
		case "import_not_allowed":
			it.Expected = "an allow line for " + f.Path + " -> " + f.Detail
		case "import_denied":
			it.Expected = "no import of " + f.Detail
		case "cgo_forbidden":
			it.Expected = "no cgo"
		}
		rep.add(it)
		fmt.Printf("FAIL %s: %s %s\n", f.Path, f.Reason, f.Detail)
	}
	if len(findings) > 0 {
		return errGate
	}
	fmt.Printf("ok: %d packages follow %s\n", len(pkgs), filepath.Base(*config))
	return nil
}
