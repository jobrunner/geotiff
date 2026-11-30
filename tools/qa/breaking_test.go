package main

import "testing"

func TestHasBreakingMarker(t *testing.T) {
	tests := []struct {
		msg  string
		want bool
	}{
		{"feat!: drop Foo", true},
		{"refactor(crs)!: rename X", true},
		{"fix: x\n\nBREAKING CHANGE: y", true},
		{"fix: x\n\nBREAKING-CHANGE: y", true},
		{"fix: x\n\nbody\n\nRefs: #1\nBREAKING CHANGE: y", true},
		{"feat: add !important", false},
		{"docs: mention BREAKING CHANGE: in prose", false},
		{"fix: x\n\nthe BREAKING CHANGE: footer is not at the start", false},
		{"BREAKING CHANGE: in the subject", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := hasBreakingMarker(tt.msg); got != tt.want {
			t.Errorf("hasBreakingMarker(%q) = %v, want %v", tt.msg, got, tt.want)
		}
	}
}
