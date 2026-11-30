package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

var (
	breakingSubject = regexp.MustCompile(`^[a-z]+(\([^)]+\))?!: `)
	breakingFooter  = regexp.MustCompile(`(?m)^BREAKING[ -]CHANGE: `)
)

// hasBreakingMarker reports whether a commit message marks a breaking change
// as defined by Conventional Commits: a "!" before the colon of the subject,
// or a BREAKING CHANGE footer at the start of a line after the subject.
func hasBreakingMarker(msg string) bool {
	subject, body, _ := strings.Cut(msg, "\n")
	return breakingSubject.MatchString(subject) || breakingFooter.MatchString(body)
}

// runBreaking reads NUL-separated commit messages (git log -z --format=%B)
// from standard input and succeeds when at least one carries a breaking
// change marker.
func runBreaking(args []string) error {
	fs := flag.NewFlagSet("breaking", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	data, err := io.ReadAll(os.Stdin)
	if err != nil {
		return err
	}
	for msg := range bytes.SplitSeq(data, []byte{0}) {
		if hasBreakingMarker(strings.TrimLeft(string(msg), "\n")) {
			fmt.Printf("breaking change marker: %s\n", firstLine(string(msg)))
			return nil
		}
	}
	fmt.Println("no commit carries a breaking change marker (type!: or BREAKING CHANGE:)")
	return errGate
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimLeft(s, "\n"), "\n")
	return line
}
