package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Package is a package of the module as the selection sees it.
type Package struct {
	// Dir is relative to the module root; "." is the root package.
	Dir string
	// Deps are the module-internal directories the package imports, from
	// its own files and from its in-package and external tests.
	Deps []string
	// TestdataRefs are the cleaned, module-relative paths of the string
	// literals in the package's test files that contain "testdata". A glob
	// pattern is cut to the directory before its first pattern segment.
	TestdataRefs []string
}

// Decision explains what one changed path contributes to the selection.
type Decision struct {
	Path     string   `json:"path"`
	Status   string   `json:"status"`
	Action   string   `json:"action"` // full, select or skip
	Reason   string   `json:"reason"`
	Packages []string `json:"packages,omitempty"`
}

// Selection is the result of Select and the content of the -out file of
// qa select.
type Selection struct {
	SchemaVersion int        `json:"schema_version"`
	Full          bool       `json:"full"`
	Packages      []string   `json:"packages"`
	Decisions     []Decision `json:"decisions"`
}

// Select decides which of mutationPkgs to mutation test for changes. Every
// changed path, and for renames and copies the old path as well, yields
// one decision; a path that needs a complete run sets Full, which selects
// all of mutationPkgs. pkgs holds every package of the module, including
// those that are not mutation tested.
func Select(changes []Change, pkgs map[string]Package, mutationPkgs []string, rules []Rule) Selection {
	sel := Selection{SchemaVersion: 1, Packages: []string{}}
	inScope := map[string]bool{}
	for _, p := range mutationPkgs {
		inScope[p] = true
	}
	chosen := map[string]bool{}
	for _, c := range changes {
		paths := []string{c.Path}
		if c.OldPath != "" {
			paths = append(paths, c.OldPath)
		}
		for _, p := range paths {
			for _, d := range decide(string(c.Status), p, pkgs, inScope, rules) {
				if d.Action == "full" {
					sel.Full = true
				}
				for _, pkg := range d.Packages {
					chosen[pkg] = true
				}
				sel.Decisions = append(sel.Decisions, d)
			}
		}
	}
	if sel.Full {
		sel.Packages = slices.Clone(mutationPkgs)
	} else {
		for pkg := range chosen {
			sel.Packages = append(sel.Packages, pkg)
		}
	}
	slices.Sort(sel.Packages)
	sel.Packages = slices.Compact(sel.Packages)
	return sel
}

// decide returns the decision for one path, followed by decisions for the
// reverse dependencies that a changed source file pulls in.
func decide(status, p string, pkgs map[string]Package, inScope map[string]bool, rules []Rule) []Decision {
	d := Decision{Path: p, Status: status}
	for _, r := range rules {
		if !matchGlob(r.Pattern, p) {
			continue
		}
		d.Action, d.Reason = r.Action, "rule_"+r.Action
		return []Decision{d}
	}
	dir := path.Dir(p)
	var direct, reverse []string
	switch {
	case hasSegment(p, "testdata"):
		d.Reason = "fixture_consumer"
		direct = fixtureConsumers(p, pkgs)
		if len(direct) == 0 {
			d.Action, d.Reason = "full", "fixture_unowned"
			return []Decision{d}
		}
	case strings.HasSuffix(p, "_test.go") && pkgs[dir].Dir != "":
		d.Reason = "test_changed"
		direct = []string{dir}
	case strings.HasSuffix(p, ".go") && pkgs[dir].Dir != "":
		d.Reason = "source_changed"
		direct = []string{dir}
		reverse = reverseClosure(dir, pkgs)
	case strings.HasSuffix(p, ".go"):
		d.Action, d.Reason = "full", "unknown_package"
		return []Decision{d}
	default:
		d.Action, d.Reason = "full", "unknown_path"
		return []Decision{d}
	}
	out := []Decision{scoped(d, direct, inScope)}
	if len(reverse) > 0 {
		r := scoped(Decision{Path: p, Status: status, Reason: "reverse_dependency"}, reverse, inScope)
		if r.Action == "select" {
			out = append(out, r)
		}
	}
	return out
}

// scoped limits d to the packages in inScope. A decision without any
// package left becomes a skip.
func scoped(d Decision, pkgs []string, inScope map[string]bool) Decision {
	for _, p := range pkgs {
		if inScope[p] {
			d.Packages = append(d.Packages, p)
		}
	}
	if len(d.Packages) == 0 {
		d.Action, d.Reason = "skip", "not_mutation_package"
		return d
	}
	d.Action = "select"
	return d
}

func hasSegment(p, seg string) bool {
	return slices.Contains(strings.Split(p, "/"), seg)
}

// fixtureConsumers returns the packages whose tests read the fixture at
// p, and the package that owns the testdata directory p is in. A
// directory that is not a package owns nothing.
func fixtureConsumers(p string, pkgs map[string]Package) []string {
	var out []string
	for dir, pkg := range pkgs {
		for _, ref := range pkg.TestdataRefs {
			if isPathPrefix(ref, p) || isPathPrefix(p, ref) {
				out = append(out, dir)
				break
			}
		}
	}
	segs := strings.Split(p, "/")
	owner := path.Join(segs[:slices.Index(segs, "testdata")]...)
	if owner == "" {
		owner = "."
	}
	if _, ok := pkgs[owner]; ok {
		out = append(out, owner)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// isPathPrefix reports whether dir is p or a parent directory of p. The
// module root "." is a parent of every path.
func isPathPrefix(dir, p string) bool {
	return dir == "." || dir == p || strings.HasPrefix(p, dir+"/")
}

// reverseClosure returns the packages that depend on dir directly or
// transitively, not including dir itself.
func reverseClosure(dir string, pkgs map[string]Package) []string {
	seen := map[string]bool{dir: true}
	queue := []string{dir}
	var out []string
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for d, pkg := range pkgs {
			if !seen[d] && slices.Contains(pkg.Deps, cur) {
				seen[d] = true
				out = append(out, d)
				queue = append(queue, d)
			}
		}
	}
	slices.Sort(out)
	return out
}

// listedPackage is the part of go list -json that LoadPackages reads.
type listedPackage struct {
	Dir          string
	ImportPath   string
	Imports      []string
	TestImports  []string
	XTestImports []string
	TestGoFiles  []string
	XTestGoFiles []string
	Module       struct{ Path, Dir string }
}

// LoadPackages returns the packages of the module in moduleDir, keyed by
// their directory relative to the module root. It runs go list and parses
// the test files for string literals that name testdata.
func LoadPackages(moduleDir string) (map[string]Package, error) {
	cmd := exec.CommandContext(context.Background(), "go", "list", "-json", "./...") //nolint:gosec // G204: the arguments are fixed
	cmd.Dir = moduleDir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list in %s: %w: %s", moduleDir, err, strings.TrimSpace(stderr.String()))
	}
	var listed []listedPackage
	dec := json.NewDecoder(bytes.NewReader(stdout))
	for {
		var lp listedPackage
		if err := dec.Decode(&lp); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("go list in %s: %w", moduleDir, err)
		}
		listed = append(listed, lp)
	}
	pkgs := map[string]Package{}
	for _, lp := range listed {
		root := lp.Module.Dir
		dir, err := filepath.Rel(root, lp.Dir)
		if err != nil {
			return nil, err
		}
		dir = filepath.ToSlash(dir)
		pkg := Package{Dir: dir}
		for _, imp := range slices.Concat(lp.Imports, lp.TestImports, lp.XTestImports) {
			rel, ok := strings.CutPrefix(imp, lp.Module.Path)
			switch {
			case !ok || (rel != "" && !strings.HasPrefix(rel, "/")):
				continue
			case rel == "":
				rel = "."
			default:
				rel = rel[1:]
			}
			if rel != dir {
				pkg.Deps = append(pkg.Deps, rel)
			}
		}
		slices.Sort(pkg.Deps)
		pkg.Deps = slices.Compact(pkg.Deps)
		for _, f := range slices.Concat(lp.TestGoFiles, lp.XTestGoFiles) {
			refs, err := testdataLiterals(filepath.Join(lp.Dir, f), dir)
			if err != nil {
				return nil, err
			}
			pkg.TestdataRefs = append(pkg.TestdataRefs, refs...)
		}
		slices.Sort(pkg.TestdataRefs)
		pkg.TestdataRefs = slices.Compact(pkg.TestdataRefs)
		pkgs[dir] = pkg
	}
	return pkgs, nil
}

// testdataLiterals returns the string literals of the Go file that contain
// "testdata", resolved against pkgDir (relative to the module root) and
// cleaned. A literal that is a glob pattern is cut to the directory before
// its first pattern segment, see globPrefix. Literals that leave the
// module are dropped.
func testdataLiterals(file, pkgDir string) ([]string, error) {
	f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
	if err != nil {
		return nil, err
	}
	var out []string
	ast.Inspect(f, func(n ast.Node) bool {
		lit, ok := n.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		s, err := strconv.Unquote(lit.Value)
		if err != nil || !strings.Contains(s, "testdata") || path.IsAbs(s) {
			return true
		}
		ref := path.Join(pkgDir, globPrefix(filepath.ToSlash(s)))
		if ref != ".." && !strings.HasPrefix(ref, "../") {
			out = append(out, ref)
		}
		return true
	})
	return out, nil
}

// globPrefix cuts the slash-separated path p before its first segment
// that contains one of the glob metacharacters "*", "?" and "[", and
// returns the cleaned segments before it, "." for none. If ".." segments
// after the cut climb above the cut, the prefix climbs as far, so that
// "testdata/*/../../x" yields ".". A path without a pattern segment is
// returned unchanged. Every match of the pattern lies below the prefix, so
// a changed fixture below it selects the package that reads the pattern.
func globPrefix(p string) string {
	segs := strings.Split(p, "/")
	for i, s := range segs {
		if !strings.ContainsAny(s, "*?[") {
			continue
		}
		depth, lowest := 0, 0
		for _, t := range segs[i:] {
			switch t {
			case "..":
				depth--
			case ".", "":
			default:
				depth++
			}
			lowest = min(lowest, depth)
		}
		return path.Join(append(slices.Clone(segs[:i]), strings.Repeat("../", -lowest), ".")...)
	}
	return p
}

// runSelect writes the mutation packages to test for a set of changed
// paths: one package per line on stdout, the selection as JSON to -out
// and a decision table in Markdown to stderr.
func runSelect(args []string) (err error) {
	fs := flag.NewFlagSet("select", flag.ContinueOnError)
	rep := newGateReport("select", categoryQualityRegression, "make mutation-changed")
	rep.register(fs)
	changes := fs.String("changes", "", "git diff --name-status -z output (required)")
	rules := fs.String("rules", ".github/quality/mutation-select.txt", "selection rules file")
	baseline := fs.String("baseline", ".github/quality/mutation.txt", "baseline file; its packages are mutation tested")
	module := fs.String("module", ".", "module directory")
	out := fs.String("out", "", "file for the selection as JSON (required)")
	if err := rep.parse(fs, args); err != nil {
		return err
	}
	defer func() { err = rep.finish(err) }()
	if *changes == "" || *out == "" {
		return errors.New("select: -changes and -out are required")
	}
	rep.artifact(filepath.Base(*out))
	cf, err := os.Open(*changes) //nolint:gosec // G304: reading the changes file named on the command line is the purpose
	if err != nil {
		return err
	}
	defer func() { _ = cf.Close() }()
	cs, err := ParseNameStatus(cf)
	if err != nil {
		return fmt.Errorf("%s: %w", *changes, err)
	}
	rf, err := os.Open(*rules) //nolint:gosec // G304: reading the rules file named on the command line is the purpose
	if err != nil {
		return err
	}
	defer func() { _ = rf.Close() }()
	rs, err := ParseRules(rf)
	if err != nil {
		return fmt.Errorf("%s: %w", *rules, err)
	}
	_, base, err := readBaseline(*baseline)
	if err != nil {
		return err
	}
	mutationPkgs := make([]string, len(base))
	for i, e := range base {
		mutationPkgs[i] = e.Pkg
	}
	pkgs, err := LoadPackages(*module)
	if err != nil {
		return err
	}
	sel := Select(cs, pkgs, mutationPkgs, rs)
	data, err := json.MarshalIndent(sel, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(*out, append(data, '\n'), 0o600); err != nil {
		return err
	}
	for _, p := range sel.Packages {
		fmt.Println(p)
	}
	fmt.Fprintln(os.Stderr, "| path | status | action | reason | packages |")
	fmt.Fprintln(os.Stderr, "|---|---|---|---|---|")
	for _, d := range sel.Decisions {
		fmt.Fprintf(os.Stderr, "| %s | %s | %s | %s | %s |\n", d.Path, d.Status, d.Action, d.Reason, strings.Join(d.Packages, " "))
	}
	return nil
}
