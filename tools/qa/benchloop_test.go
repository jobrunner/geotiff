package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// benchesWithoutLoop returns the benchmarks of a parsed test file whose body,
// including b.Run closures, calls neither b.Loop nor b.RunParallel. With a
// b.N loop, set-up inside the timed region is divided by N and truncated, so
// that allocs/op depends on the iteration count.
func benchesWithoutLoop(f *ast.File) []string {
	var out []string
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Body == nil || !strings.HasPrefix(fn.Name.Name, "Benchmark") {
			continue
		}
		found := false
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok && (sel.Sel.Name == "Loop" || sel.Sel.Name == "RunParallel") {
				found = true
			}
			return !found
		})
		if !found {
			out = append(out, fn.Name.Name)
		}
	}
	return out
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
		for _, name := range benchesWithoutLoop(f) {
			t.Errorf("%s: %s uses neither b.Loop nor b.RunParallel", path, name)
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

func TestBenchesWithoutLoop(t *testing.T) {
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

func helper(b *testing.B) {}
`
	f, err := parser.ParseFile(token.NewFileSet(), "x_test.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := benchesWithoutLoop(f); len(got) != 1 || got[0] != "BenchmarkOld" {
		t.Errorf("got %v, want [BenchmarkOld]", got)
	}
}
