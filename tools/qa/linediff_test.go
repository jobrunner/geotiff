package main

import (
	"slices"
	"strings"
	"testing"
)

// lcsLength returns the length of a longest common subsequence of a and b
// by dynamic programming, as a reference for keptLines.
func lcsLength(a, b []string) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for i := range a {
		for j := range b {
			switch {
			case a[i] == b[j]:
				cur[j+1] = prev[j] + 1
			case prev[j+1] >= cur[j]:
				cur[j+1] = prev[j+1]
			default:
				cur[j+1] = cur[j]
			}
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

// isSubsequence reports whether sub occurs in a in order.
func isSubsequence(sub, a []string) bool {
	i := 0
	for _, l := range a {
		if i < len(sub) && sub[i] == l {
			i++
		}
	}
	return i == len(sub)
}

func split(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, " ")
}

func TestKeptLines(t *testing.T) {
	tests := []struct {
		name string
		a, b string
		want []bool // nil: only check that the kept lines form a longest common subsequence
	}{
		{"identical", "a b c", "a b c", []bool{true, true, true}},
		{"both_empty", "", "", []bool{}},
		{"base_empty", "", "a b", []bool{false, false}},
		{"head_empty", "a b", "", []bool{}},
		{"insert", "a c", "a b c", []bool{true, false, true}},
		{"insert_front", "b c", "a b c", []bool{false, true, true}},
		{"insert_back", "a b", "a b c", []bool{true, true, false}},
		{"delete", "a b c", "a c", []bool{true, true}},
		{"replace", "a b c", "a x c", []bool{true, false, true}},
		{"move_down", "m f1 f2 f3 g1 g2 g3", "f1 f2 f3 m g1 g2 g3", []bool{true, true, true, false, true, true, true}},
		{"move_up", "f1 f2 f3 m g1 g2 g3", "m f1 f2 f3 g1 g2 g3", []bool{false, true, true, true, true, true, true}},
		{"repeated_added", "x x", "x x x", nil},
		{"repeated_removed", "x y x y x", "x x", []bool{true, true}},
		{"repeated_interleaved", "a x b x c x", "x a x b x c", nil},
		{"disjoint", "a b c", "x y z", []bool{false, false, false}},
		{"swap", "a b", "b a", nil},
		{"long", "a b c d e f g h i j", "a x c d y f g z i j q", []bool{true, false, true, true, false, true, true, false, true, true, false}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, b := split(tt.a), split(tt.b)
			got := keptLines(a, b)
			if len(got) != len(b) {
				t.Fatalf("got %d marks for %d lines", len(got), len(b))
			}
			if tt.want != nil && !slices.Equal(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
			var kept []string
			for i, k := range got {
				if k {
					kept = append(kept, b[i])
				}
			}
			if !isSubsequence(kept, a) {
				t.Errorf("kept lines %v are not a subsequence of %v", kept, a)
			}
			if n := lcsLength(a, b); len(kept) != n {
				t.Errorf("kept %d lines, longest common subsequence has %d", len(kept), n)
			}
		})
	}
}

// TestKeptLinesExhaustive compares keptLines with the reference on every
// pair of short sequences over a two-letter alphabet.
func TestKeptLinesExhaustive(t *testing.T) {
	var seqs [][]string
	for n := 0; n <= 5; n++ {
		for bits := range 1 << n {
			s := make([]string, n)
			for i := range s {
				s[i] = string(rune('a' + bits>>i&1))
			}
			seqs = append(seqs, s)
		}
	}
	for _, a := range seqs {
		for _, b := range seqs {
			got := keptLines(a, b)
			var kept []string
			for i, k := range got {
				if k {
					kept = append(kept, b[i])
				}
			}
			if !isSubsequence(kept, a) || len(kept) != lcsLength(a, b) {
				t.Fatalf("keptLines(%v, %v) = %v", a, b, got)
			}
		}
	}
}

// TestMatchLines checks that matchLines pairs every kept head line with an
// equal base line, in increasing order on both sides.
func TestMatchLines(t *testing.T) {
	a := split("p a x b x c q")
	b := split("x a p b x c q z")
	got := matchLines(a, b)
	if len(got) != len(b) {
		t.Fatalf("got %d entries for %d lines", len(got), len(b))
	}
	last, kept := -1, 0
	for i, j := range got {
		if j < 0 {
			continue
		}
		kept++
		if j <= last || a[j] != b[i] {
			t.Fatalf("entry %d -> %d invalid in %v", i, j, got)
		}
		last = j
	}
	if kept != lcsLength(a, b) {
		t.Errorf("matched %d lines, longest common subsequence has %d", kept, lcsLength(a, b))
	}
	if !slices.Equal(matchLines(split("a b"), split("a b")), []int{0, 1}) {
		t.Error("identical sequences must match one to one")
	}
}
