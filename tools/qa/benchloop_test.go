package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// benchProblems reports the benchmarks of a parsed test file whose body,
// including b.Run closures, calls neither b.Loop nor b.RunParallel, or uses
// b.N. With a b.N loop, set-up inside the timed region is divided by N and
// truncated, so that allocs/op depends on the iteration count.
func benchProblems(f *ast.File) []string {
	var out []string
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Body == nil || !strings.HasPrefix(fn.Name.Name, "Benchmark") {
			continue
		}
		bs := benchParams(fn.Type, nil)
		loop, n := false, false
		ast.Inspect(fn.Body, func(node ast.Node) bool {
			switch node := node.(type) {
			case *ast.FuncLit:
				bs = benchParams(node.Type, bs)
			case *ast.SelectorExpr:
				switch node.Sel.Name {
				case "Loop", "RunParallel":
					loop = true
				case "N":
					if id, ok := node.X.(*ast.Ident); ok && bs[id.Name] {
						n = true
					}
				}
			}
			return true
		})
		if !loop {
			out = append(out, fn.Name.Name+" uses neither b.Loop nor b.RunParallel")
		}
		if n {
			out = append(out, fn.Name.Name+" uses b.N")
		}
	}
	return out
}

// benchParams adds the names of the *testing.B parameters of ft to names.
func benchParams(ft *ast.FuncType, names map[string]bool) map[string]bool {
	if names == nil {
		names = map[string]bool{}
	}
	for _, field := range ft.Params.List {
		star, ok := field.Type.(*ast.StarExpr)
		if !ok {
			continue
		}
		sel, ok := star.X.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "B" {
			continue
		}
		if pkg, ok := sel.X.(*ast.Ident); !ok || pkg.Name != "testing" {
			continue
		}
		for _, name := range field.Names {
			names[name.Name] = true
		}
	}
	return names
}

// TestBenchmarksUseLoop checks every benchmark of the main module.
func TestBenchmarksUseLoop(t *testing.T) {
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	files := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && (d.Name() == "tools" || d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		files++
		for _, problem := range benchProblems(f) {
			t.Errorf("%s: %s", path, problem)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files == 0 {
		t.Fatal("no test files found")
	}
}

func TestBenchProblems(t *testing.T) {
	const src = `package p

import "testing"

func BenchmarkOld(b *testing.B) {
	for i := 0; i < b.N; i++ {
	}
}

func BenchmarkLoop(b *testing.B) {
	for b.Loop() {
	}
}

func BenchmarkSub(b *testing.B) {
	b.Run("x", func(b *testing.B) {
		for b.Loop() {
		}
	})
}

func BenchmarkParallel(b *testing.B) {
	b.RunParallel(func(pb *testing.PB) {})
}

func BenchmarkLoopAndN(b *testing.B) {
	for b.Loop() {
	}
	b.ReportMetric(float64(b.N), "n")
}

func BenchmarkSubN(t *testing.B) {
	t.Run("x", func(sub *testing.B) {
		for sub.Loop() {
			_ = sub.N
		}
	})
}

func helper(b *testing.B) {}
`
	f, err := parser.ParseFile(token.NewFileSet(), "x_test.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"BenchmarkOld uses neither b.Loop nor b.RunParallel",
		"BenchmarkOld uses b.N",
		"BenchmarkLoopAndN uses b.N",
		"BenchmarkSubN uses b.N",
	}
	if got := benchProblems(f); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
