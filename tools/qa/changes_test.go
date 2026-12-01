package main

import (
	"slices"
	"strings"
	"testing"
)

func TestParseNameStatus(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    []Change
		wantErr bool
	}{
		{"modified", "M\x00a.go\x00", []Change{{'M', "a.go", ""}}, false},
		{"renamed", "R100\x00old/x.go\x00new/x.go\x00", []Change{{'R', "new/x.go", "old/x.go"}}, false},
		{"copied", "C075\x00a/x.go\x00b/x.go\x00", []Change{{'C', "b/x.go", "a/x.go"}}, false},
		{"deleted", "D\x00t_test.go\x00", []Change{{'D', "t_test.go", ""}}, false},
		{"several", "A\x00a\x00T\x00b\x00M\x00c\x00", []Change{{'A', "a", ""}, {'T', "b", ""}, {'M', "c", ""}}, false},
		{"unknown status", "X\x00a\x00", nil, true},
		{"missing path", "M\x00", nil, true},
		{"missing new path", "R100\x00old\x00", nil, true},
		{"empty", "", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseNameStatus(strings.NewReader(tt.in))
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}
