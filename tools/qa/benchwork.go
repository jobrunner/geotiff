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
// both. The bodies are compared as printed by go/printer without comments
// and blank lines, so that a change of comments or layout is no workload
// change. A change outside the function body, for example of a helper or
// of the test data it reads, is not detected.
func changedWorkloads(base, head string) ([]string, error) {
	b, err := benchBodies(base)
	if err != nil {
		return nil, err
	}
	h, err := benchBodies(head)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, n := range slices.Sorted(maps.Keys(h)) {
		if old, ok := b[n]; ok && old != h[n] {
			out = append(out, n)
		}
	}
	return out, nil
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
			if err := addBenchBodies(out, lp.ImportPath, filepath.Join(lp.Dir, name)); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// addBenchBodies parses the test file path of the package pkg and adds the
// bodies of its benchmark functions to bodies.
func addBenchBodies(bodies map[string]string, pkg, path string) error {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
	if err != nil {
		return err
	}
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || !isBenchmark(fn) {
			continue
		}
		var b bytes.Buffer
		if err := printer.Fprint(&b, fset, fn.Body); err != nil {
			return fmt.Errorf("%s: %s: %w", path, fn.Name.Name, err)
		}
		bodies[pkg+"/"+fn.Name.Name] = normaliseBody(b.String())
	}
	return nil
}

// isBenchmark reports whether fn has the form go test runs as a benchmark:
// func BenchmarkXxx(b *testing.B), where Xxx does not start with a lower
// case letter.
func isBenchmark(fn *ast.FuncDecl) bool {
	rest, ok := strings.CutPrefix(fn.Name.Name, "Benchmark")
	if !ok || fn.Recv != nil || fn.Body == nil {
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
	sel, ok := star.X.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "B"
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
