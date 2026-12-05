package main

import (
	"bufio"
	"fmt"
	"io"
	"path"
	"strings"
)

// Rule is one line of a selection rules file: an action, "full" or
// "skip", and a glob for repository paths.
type Rule struct{ Action, Pattern string }

// ParseRules reads lines of the form "<full|skip> <glob>". Text after a
// "#" and blank lines are ignored. Callers apply the first rule that
// matches a path.
func ParseRules(r io.Reader) ([]Rule, error) {
	var rules []Rule
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line, _, _ := strings.Cut(sc.Text(), "#")
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 2 || (fields[0] != "full" && fields[0] != "skip") {
			return nil, fmt.Errorf("line %d: want \"full|skip <glob>\"", n)
		}
		rules = append(rules, Rule{Action: fields[0], Pattern: fields[1]})
	}
	return rules, sc.Err()
}

// matchGlob reports whether the slash separated path p matches pattern. A
// pattern without "/" matches the base name only. Otherwise the pattern
// is matched segment by segment with path.Match; a "**" segment stands
// for zero or more directories, and a trailing "/**" for everything below
// a directory.
func matchGlob(pattern, p string) bool {
	if !strings.Contains(pattern, "/") {
		ok, err := path.Match(pattern, path.Base(p))
		return err == nil && ok
	}
	return matchSegments(strings.Split(pattern, "/"), strings.Split(p, "/"))
}

func matchSegments(pat, segs []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			if len(pat) == 1 {
				return len(segs) > 0
			}
			for i := 0; i <= len(segs); i++ {
				if matchSegments(pat[1:], segs[i:]) {
					return true
				}
			}
			return false
		}
		if len(segs) == 0 {
			return false
		}
		if ok, err := path.Match(pat[0], segs[0]); err != nil || !ok {
			return false
		}
		pat, segs = pat[1:], segs[1:]
	}
	return len(segs) == 0
}
