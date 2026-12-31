package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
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
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// changedWorkloads returns the sorted names of the benchmark functions
// whose body differs between the module trees base and head, in the form
// of the keys of parseBench without sub-benchmarks: import path, "/",
// function name. Only functions present in both trees are compared: a
// benchmark of one side only is new or removed, and a renamed benchmark is
// both. The bodies are compared as normalised by benchSourceBodies. A
// change outside the function body, for example of a helper or of the
// test data it reads, is not detected.
func changedWorkloads(base, head string) ([]string, error) {
	b, err := benchBodies(base)
	if err != nil {
		return nil, err
	}
	h, err := benchBodies(head)
	if err != nil {
		return nil, err
	}
	changed, _ := diffBenchBodies(b, h)
	return changed, nil
}

// benchBodies returns the normalised body of every benchmark function in
// the test files of the packages of the module in dir, as listed by go list
// (the packages scripts/bench-compare.sh benchmarks), keyed like the result
// of changedWorkloads.
func benchBodies(dir string) (map[string]string, error) {
	cmd := exec.CommandContext(context.Background(), "go", "list", "-json", "./...") //nolint:gosec // G204: the arguments are fixed
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list in %s: %w: %s", dir, err, strings.TrimSpace(stderr.String()))
	}
	out := map[string]string{}
	dec := json.NewDecoder(bytes.NewReader(stdout))
	for {
		var lp listedPackage
		if err := dec.Decode(&lp); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("go list in %s: %w", dir, err)
		}
		for _, name := range slices.Concat(lp.TestGoFiles, lp.XTestGoFiles) {
			path := filepath.Join(lp.Dir, name)
			src, err := os.ReadFile(path) //nolint:gosec // G304: the test files of the module that go list names
			if err != nil {
				return nil, err
			}
			bodies, err := benchSourceBodies(path, src)
			if err != nil {
				return nil, err
			}
			for fn, body := range bodies {
				out[lp.ImportPath+"/"+fn] = body
			}
		}
	}
	return out, nil
}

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

// diffBenchSources is diffBenchBodies for two versions of one Go source
// file; a nil source stands for a missing file without benchmarks.
func diffBenchSources(name string, base, head []byte) (changed, removed []string, err error) {
	var sides [2]map[string]string
	for i, src := range [][]byte{base, head} {
		if src == nil {
			continue
		}
		if sides[i], err = benchSourceBodies(name, src); err != nil {
			return nil, nil, err
		}
	}
	changed, removed = diffBenchBodies(sides[0], sides[1])
	return changed, removed, nil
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

// runBenchWork writes the benchmarks whose workload changed between two
// module trees, one per line, to -out or stdout.
func runBenchWork(args []string) error {
	fs := flag.NewFlagSet("benchwork", flag.ContinueOnError)
	base := fs.String("base", "", "module tree of the base (required)")
	head := fs.String("head", "", "module tree of the head (required)")
	out := fs.String("out", "", "output file (default stdout)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *base == "" || *head == "" || fs.NArg() > 0 {
		return errors.New("benchwork: -base and -head are required and no arguments are allowed")
	}
	names, err := changedWorkloads(*base, *head)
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

// benchWorkloadFindings yields bench_workload_changed, which needs an
// approval, for every benchmark function of a changed test file whose
// body changed or that was removed, as compared by diffBenchSources. A
// renamed benchmark counts as removed; a new benchmark needs no approval.
// The benchmark gate does not compare a benchmark whose workload changed
// (qa bench -workload), so the change is reviewed instead. A rename or
// copy of the file compares the old path in the base with the new path in
// the head. Files that go ignores (below testdata or a directory starting
// with "." or "_") and sources that do not parse yield nothing: such code
// runs no benchmark, and a test file that does not parse fails the build.
func benchWorkloadFindings(c Change, read ReadFunc, base, head string) ([]Finding, error) {
	if !strings.HasSuffix(c.Path, "_test.go") || goIgnored(c.Path) {
		return nil, nil
	}
	basePath := c.Path
	switch c.Status {
	case 'A', 'C':
		basePath = ""
	case 'R':
		basePath = c.OldPath
		if !strings.HasSuffix(basePath, "_test.go") || goIgnored(basePath) {
			basePath = ""
		}
	}
	var b, h []byte
	var err error
	if basePath != "" {
		if b, err = read(base, basePath); err != nil {
			return nil, err
		}
	}
	if c.Status != 'D' {
		if h, err = read(head, c.Path); err != nil {
			return nil, err
		}
	}
	changed, removed, perr := diffBenchSources(c.Path, b, h)
	if perr != nil {
		// A source that does not parse runs no benchmark, see above.
		changed, removed = nil, nil
	}
	var out []Finding
	for _, n := range changed {
		out = append(out, Finding{Path: c.Path, Kind: "benchmark", Reason: "bench_workload_changed", Detail: n + ": body changed", NeedsAuth: true})
	}
	for _, n := range removed {
		out = append(out, Finding{Path: c.Path, Kind: "benchmark", Reason: "bench_workload_changed", Detail: n + ": removed", NeedsAuth: true})
	}
	return out, nil
}

// goIgnored reports whether go ignores the slash separated path p: a
// directory on the way is named testdata or starts with "." or "_".
func goIgnored(p string) bool {
	segs := strings.Split(p, "/")
	return slices.ContainsFunc(segs[:len(segs)-1], func(d string) bool {
		return d == "testdata" || strings.HasPrefix(d, ".") || strings.HasPrefix(d, "_")
	})
}
