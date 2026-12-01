package main

import (
	"strings"
	"testing"
)

func TestMatchGlob(t *testing.T) {
	tests := []struct {
		pattern, path string
		want          bool
	}{
		{"*.md", "docs/a/b.md", true},
		{"*.md", "README.md", true},
		{"*.md", "a.mdx", false},
		{"docs/**", "docs/x/y.png", true},
		{"docs/**", "docsx/y", false},
		{"docs/**", "docs", false},
		{"tools/qa/**", "tools/qa/main.go", true},
		{"**/testdata/fuzz/**", "lerc/testdata/fuzz/FuzzDecode/abc", true},
		{"**/testdata/fuzz/**", "testdata/fuzz/F/abc", true},
		{"**/testdata/fuzz/**", "lerc/testdata/gen/abc", false},
		{".github/workflows/policy*.yml", ".github/workflows/policy-trigger.yml", true},
		{".github/workflows/policy*.yml", ".github/workflows/ci.yml", false},
		{"go.mod", "go.mod", true},
		{"go.mod", "sub/go.mod", true},
		{"scripts/mutation.sh", "scripts/mutation.sh", true},
		{"scripts/mutation.sh", "x/scripts/mutation.sh", false},
	}
	for _, tt := range tests {
		if got := matchGlob(tt.pattern, tt.path); got != tt.want {
			t.Errorf("matchGlob(%q, %q) = %v, want %v", tt.pattern, tt.path, got, tt.want)
		}
	}
}

func TestParseRules(t *testing.T) {
	in := "# comment\n\nfull go.mod\nskip *.md # inline\n"
	got, err := ParseRules(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	want := []Rule{{"full", "go.mod"}, {"skip", "*.md"}}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("got %v, want %v", got, want)
	}
	for _, bad := range []string{"keep a.go\n", "full\n", "full a b\n"} {
		if _, err := ParseRules(strings.NewReader(bad)); err == nil {
			t.Errorf("ParseRules(%q) accepted bad input", bad)
		}
	}
}
