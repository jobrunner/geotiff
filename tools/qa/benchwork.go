package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"io"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// benchSourceBodies parses the Go source src (name appears in error
// messages) and returns the body of each of its benchmark functions, keyed
// by function name. A body is printed by go/printer without comments and
// normalised by normaliseBody, so that a change of comments or layout
// leaves it unchanged. qa benchwork and qa policy share this comparison.
func benchSourceBodies(name string, src []byte) (map[string]string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	testing := testingName(f)
	out := map[string]string{}
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || !isBenchmark(fn, testing) {
			continue
		}
		var b bytes.Buffer
		if err := printer.Fprint(&b, fset, fn.Body); err != nil {
			return nil, fmt.Errorf("%s: %s: %w", name, fn.Name.Name, err)
		}
		out[fn.Name.Name] = normaliseBody(b.String())
	}
	return out, nil
}

// diffBenchBodies compares benchmark bodies keyed by name and returns the
// sorted names present on both sides with different bodies and the sorted
// names present in base only.
func diffBenchBodies(base, head map[string]string) (changed, removed []string) {
	for _, n := range slices.Sorted(maps.Keys(base)) {
		h, ok := head[n]
		switch {
		case !ok:
			removed = append(removed, n)
		case h != base[n]:
			changed = append(changed, n)
		}
	}
	return changed, removed
}

// testingName returns the name under which the file f refers to the
// package testing: "testing", its import alias, "." for a dot import, or
// "" if f does not import it.
func testingName(f *ast.File) string {
	for _, imp := range f.Imports {
		if imp.Path.Value != `"testing"` {
			continue
		}
		if imp.Name != nil {
			return imp.Name.Name
		}
		return "testing"
	}
	return ""
}

// isBenchmark reports whether fn has the form go test runs as a benchmark:
// func BenchmarkXxx(b *testing.B), where Xxx does not start with a lower
// case letter and testing is the name testingName returns for the file.
func isBenchmark(fn *ast.FuncDecl, testing string) bool {
	rest, ok := strings.CutPrefix(fn.Name.Name, "Benchmark")
	if !ok || fn.Recv != nil || fn.Body == nil || testing == "" || testing == "_" {
		return false
	}
	if r, _ := utf8.DecodeRuneInString(rest); rest != "" && unicode.IsLower(r) {
		return false
	}
	params := fn.Type.Params.List
	if len(params) != 1 || len(params[0].Names) > 1 {
		return false
	}
	star, ok := params[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	if testing == "." {
		id, ok := star.X.(*ast.Ident)
		return ok && id.Name == "B"
	}
	sel, ok := star.X.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "B" {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == testing
}

// normaliseBody drops blank lines and the indentation of every line.
func normaliseBody(s string) string {
	var lines []string
	for l := range strings.SplitSeq(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	return strings.Join(lines, "\n")
}

// parseWorkload reads the output of qa benchwork: one benchmark name per
// line; blank lines and lines starting with "#" are ignored.
func parseWorkload(r io.Reader) ([]string, error) {
	var out []string
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		f := strings.Fields(sc.Text())
		switch {
		case len(f) == 0 || strings.HasPrefix(f[0], "#"):
		case len(f) > 1:
			return nil, fmt.Errorf("line %d: want one benchmark name", n)
		case !strings.HasPrefix(f[0][strings.LastIndex(f[0], "/")+1:], "Benchmark"):
			return nil, fmt.Errorf("line %d: %q does not name a benchmark", n, f[0])
		default:
			out = append(out, f[0])
		}
	}
	return out, sc.Err()
}

// readWorkload reads the file named by parseWorkload's format.
func readWorkload(path string) ([]string, error) {
	f, err := os.Open(path) //nolint:gosec // G304: reading the workload file named on the command line is the purpose
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	names, err := parseWorkload(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return names, nil
}

// workloadChanged reports whether the benchmark key n, possibly of a
// sub-benchmark, belongs to one of the benchmark functions in names.
func workloadChanged(n string, names []string) bool {
	return slices.ContainsFunc(names, func(w string) bool {
		return n == w || strings.HasPrefix(n, w+"/")
	})
}

// benchChange is a benchmark function that a change of a test file
// alters: its body changed (Removed false; Path holds it in the head) or
// it is no longer in the file (Removed true).
type benchChange struct {
	Path    string
	Func    string
	Removed bool
}

// benchChanges returns the benchmark functions that the changes alter,
// as compared by benchSourceBodies and diffBenchBodies. qa policy and qa
// benchwork both call it, so that every benchmark qa bench treats as
// workload_changed also yields a policy finding. For each change, the base
// side is the base path (the old path of a rename, none for an added or
// copied file) and the head side the path in the head (none for a
// deletion); a side counts only if it is a test file that go does not
// ignore (benchFile). A side without such a file, or whose source does not
// parse, has no benchmarks, so its benchmarks of the base count as
// removed. Path of a removed benchmark is the path of the change.
func benchChanges(changes []Change, read ReadFunc, base, head string) ([]benchChange, error) {
	var out []benchChange
	for _, c := range changes {
		basePath := c.Path
		switch c.Status {
		case 'A', 'C':
			basePath = ""
		case 'R':
			basePath = c.OldPath
		}
		headPath := c.Path
		if c.Status == 'D' {
			headPath = ""
		}
		if !benchFile(basePath) {
			basePath = ""
		}
		if !benchFile(headPath) {
			headPath = ""
		}
		if basePath == "" && headPath == "" {
			continue
		}
		var sides [2]map[string]string
		for i, side := range []struct{ rev, path string }{{base, basePath}, {head, headPath}} {
			if side.path == "" {
				continue
			}
			src, err := read(side.rev, side.path)
			if err != nil {
				return nil, err
			}
			// A source that does not parse runs no benchmark.
			sides[i], _ = benchSourceBodies(side.path, src)
		}
		changed, removed := diffBenchBodies(sides[0], sides[1])
		for _, n := range changed {
			out = append(out, benchChange{Path: headPath, Func: n})
		}
		for _, n := range removed {
			out = append(out, benchChange{Path: c.Path, Func: n, Removed: true})
		}
	}
	return out, nil
}

// benchFile reports whether p is a test file that go builds: it ends in
// _test.go and no directory on the way is named testdata or starts with
// "." or "_". Build constraints and file name suffixes are not evaluated;
// the benchmark gate fails a benchmark they remove.
func benchFile(p string) bool {
	if !strings.HasSuffix(p, "_test.go") {
		return false
	}
	segs := strings.Split(p, "/")
	return !slices.ContainsFunc(segs[:len(segs)-1], func(d string) bool {
		return d == "testdata" || strings.HasPrefix(d, ".") || strings.HasPrefix(d, "_")
	})
}

// workloadKeys returns the sorted benchmarks whose body the changes alter,
// in the form of the keys of parseBench without sub-benchmarks: the
// import path of the package directory in the module module, "/", the
// function name. Removed benchmarks are left out; qa bench fails them.
func workloadKeys(changes []Change, read ReadFunc, base, head, module string) ([]string, error) {
	bcs, err := benchChanges(changes, read, base, head)
	if err != nil {
		return nil, err
	}
	keys := map[string]bool{}
	for _, bc := range bcs {
		if bc.Removed {
			continue
		}
		pkg := module
		if d := path.Dir(bc.Path); d != "." {
			pkg += "/" + d
		}
		keys[pkg+"/"+bc.Func] = true
	}
	return slices.Sorted(maps.Keys(keys)), nil
}

// benchWorkloadFindings yields bench_workload_changed, which needs an
// approval, for every benchmark function whose body the change c alters
// or that it removes, as found by benchChanges. A renamed benchmark counts
// as removed; a new benchmark needs no approval. The benchmark gate does
// not compare a benchmark whose workload changed (qa bench -workload), so
// the change is reviewed instead.
func benchWorkloadFindings(c Change, read ReadFunc, base, head string) ([]Finding, error) {
	bcs, err := benchChanges([]Change{c}, read, base, head)
	if err != nil {
		return nil, err
	}
	var out []Finding
	for _, bc := range bcs {
		detail := bc.Func + ": body changed"
		if bc.Removed {
			detail = bc.Func + ": removed"
		}
		out = append(out, Finding{Path: bc.Path, Kind: "benchmark", Reason: "bench_workload_changed", Detail: detail, NeedsAuth: true})
	}
	return out, nil
}

// worktreeRev names the working tree as a revision for worktreeRead.
const worktreeRev = ""

// worktreeRead reads the revision worktreeRev from the working tree of
// repo and every other revision with git show.
func worktreeRead(repo string) ReadFunc {
	show := gitShow(repo)
	return func(rev, p string) ([]byte, error) {
		if rev != worktreeRev {
			return show(rev, p)
		}
		return os.ReadFile(filepath.Join(repo, filepath.FromSlash(p))) //nolint:gosec // G304: a path from git diff in the repository named on the command line
	}
}

// modulePath returns the module path declared in the go.mod file data.
func modulePath(data []byte) (string, error) {
	for l := range strings.SplitSeq(string(data), "\n") {
		if f := strings.Fields(l); len(f) >= 2 && f[0] == "module" {
			return strings.Trim(f[1], `"`), nil
		}
	}
	return "", errors.New("go.mod: no module line")
}

// runBenchWork writes the benchmarks whose body changed between the
// revision -base and the working tree of -repo, one per line, to -out or
// stdout. The changes come from git diff --name-status -M, as in
// policy.yml.
func runBenchWork(args []string) error {
	fs := flag.NewFlagSet("benchwork", flag.ContinueOnError)
	base := fs.String("base", "", "base revision (required)")
	repo := fs.String("repo", ".", "git working directory; its working tree is the head")
	out := fs.String("out", "", "output file (default stdout)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *base == "" || strings.HasPrefix(*base, "-") || fs.NArg() > 0 {
		return errors.New("benchwork: -base is required and no arguments are allowed")
	}
	cmd := exec.CommandContext(context.Background(), "git", "-C", *repo, "diff", "--no-ext-diff", "--name-status", "-M", "-z", *base, "--") //nolint:gosec // G204: the base revision comes from scripts/bench-compare.sh
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	diff, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("git diff %s: %w: %s", *base, err, strings.TrimSpace(stderr.String()))
	}
	changes, err := ParseNameStatus(bytes.NewReader(diff))
	if err != nil {
		return err
	}
	gomod, err := os.ReadFile(filepath.Join(*repo, "go.mod")) //nolint:gosec // G304: go.mod of the repository named on the command line
	if err != nil {
		return err
	}
	module, err := modulePath(gomod)
	if err != nil {
		return err
	}
	names, err := workloadKeys(changes, worktreeRead(*repo), *base, worktreeRev, module)
	if err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("# Benchmarks whose function body changed (qa benchwork)\n")
	for _, n := range names {
		b.WriteString(n + "\n")
	}
	if *out == "" {
		_, err = io.WriteString(os.Stdout, b.String())
		return err
	}
	return os.WriteFile(*out, []byte(b.String()), 0o600)
}
