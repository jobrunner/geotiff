package main

import (
	"bytes"
	"fmt"
	"io"
	"strings"
)

// Change is one entry of git diff --name-status. Status is one of A C D M
// R T; for R and C, OldPath is the source and Path the destination.
type Change struct {
	Status        byte
	Path, OldPath string
}

// ParseNameStatus reads the output of git diff --name-status -z: NUL
// separated fields, a status followed by one path, or by two paths for
// renames and copies. The similarity score of R and C is dropped. An
// unknown status is an error.
func ParseNameStatus(r io.Reader) ([]Change, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, nil
	}
	data, ok := bytes.CutSuffix(data, []byte{0})
	if !ok {
		return nil, fmt.Errorf("name-status input is not NUL terminated")
	}
	fields := strings.Split(string(data), "\x00")
	var out []Change
	for i := 0; i < len(fields); {
		status := fields[i]
		i++
		if status == "" || !strings.ContainsRune("ACDMRT", rune(status[0])) {
			return nil, fmt.Errorf("unknown change status %q", status)
		}
		c := Change{Status: status[0]}
		paths := 1
		if c.Status == 'R' || c.Status == 'C' {
			paths = 2
		}
		if i+paths > len(fields) {
			return nil, fmt.Errorf("status %q lacks a path", status)
		}
		if paths == 2 {
			c.OldPath = fields[i]
			i++
		}
		c.Path = fields[i]
		i++
		out = append(out, c)
	}
	return out, nil
}
