package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// qualitySkips is the file of the permitted test skips.
const qualitySkips = ".github/quality/skips.txt"

// TestEvent is one event of go test -json. An event without Test belongs
// to the package; its final Action pass, fail or skip is the result of
// the package, and skip there means that the package has no tests.
type TestEvent struct {
	Action  string
	Package string
	Test    string
	Output  string
}

// SkipRule permits the test Test of the package Package to skip itself.
// Package is module-relative, "." for the root package; Test is the full
// name of a test, subtest, example or fuzz target, without patterns.
type SkipRule struct{ Package, Test string }

func (r SkipRule) key() string { return r.Package + " " + r.Test }

// SkipFinding is one skipped test of a run: its module-relative package,
// its full name, the first line of its skip message and whether a rule
// permits the skip.
type SkipFinding struct {
	Package, Test, Message string
	Allowed                bool
}

// skipTestRE is the name of a test, subtest, example or fuzz target: no
// white space, no empty subtest name and no "*", so that a rule names
// exactly one test.
var skipTestRE = regexp.MustCompile(`^(Test|Example|Fuzz)[^\s/*]*(/[^\s/*]+)*$`)

// readSkipRules reads skips.txt.
func readSkipRules(p string) ([]SkipRule, error) {
	f, err := os.Open(p) //nolint:gosec // G304: reading the rules named on the command line is the purpose
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return parseSkipRules(p, f)
}

// parseSkipRules parses lines "<package> <test> # <reason>". The reason
// is required; blank lines and lines that hold only a comment are
// ignored. A package is "." or a clean module-relative path, a test a
// full test name; neither may be a pattern, and a rule may not repeat.
func parseSkipRules(name string, r io.Reader) ([]SkipRule, error) {
	var rules []SkipRule
	seen := map[string]bool{}
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line, reason, _ := strings.Cut(sc.Text(), "#")
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		err := func() error {
			switch {
			case strings.TrimSpace(reason) == "":
				return errors.New("want a reason after \"#\"")
			case len(f) != 2:
				return errors.New("want \"<package> <test> # <reason>\"")
			case f[0] != "." && (!validPattern(f[0]) || strings.ContainsAny(f[0], "*?[\\")):
				return fmt.Errorf("package %q is not \".\" or a clean module-relative path", f[0])
			case !skipTestRE.MatchString(f[1]):
				return fmt.Errorf("test %q is not the full name of a test, example or fuzz target", f[1])
			}
			rule := SkipRule{Package: f[0], Test: f[1]}
			if seen[rule.key()] {
				return fmt.Errorf("rule %q repeated", rule.key())
			}
			seen[rule.key()] = true
			rules = append(rules, rule)
			return nil
		}()
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %w", name, n, err)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return rules, nil
}

// parseTestEvents reads the output of go test -json: one JSON object per
// line. Any other text, such as the plain output of a build failure that
// went to the same file, is an error.
func parseTestEvents(r io.Reader) ([]TestEvent, error) {
	var out []TestEvent
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), 16<<20)
	for n := 1; sc.Scan(); n++ {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var ev TestEvent
		dec := json.NewDecoder(bytes.NewReader(line))
		if err := dec.Decode(&ev); err != nil {
			return nil, fmt.Errorf("test events: line %d: %w", n, err)
		}
		if dec.More() {
			return nil, fmt.Errorf("test events: line %d: more than one JSON value", n)
		}
		out = append(out, ev)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("test events: %w", err)
	}
	return out, nil
}

// skipMessageRE is a line that t.Skip logs: the file and line of the call,
// then the message.
var skipMessageRE = regexp.MustCompile(`^\s+\S+\.go:\d+: (.*)$`)

// EvaluateSkips returns every test that skipped itself in the run of
// events, sorted by package and test, with the first line of its skip
// message and whether a rule of allow names it. A package result skip,
// the mark of a package without tests, is no finding. It is an error,
// never a pass, when the run has no events, when an event has no package
// or one outside module, or when a package has no result: a run that was
// cut short may have skipped tests that the events do not show.
func EvaluateSkips(events []TestEvent, allow []SkipRule, module string) ([]SkipFinding, error) {
	if len(events) == 0 {
		return nil, errors.New("test events: no events; did go test run?")
	}
	allowed := map[string]bool{}
	for _, r := range allow {
		allowed[r.key()] = true
	}
	result := map[string]bool{}
	var pkgs []string
	lines := map[[2]string][]string{}
	var out []SkipFinding
	for _, ev := range events {
		if ev.Package == "" {
			return nil, fmt.Errorf("test events: %s event without a package", ev.Action)
		}
		pkg, ok := relPackage(ev.Package, module)
		if !ok {
			return nil, fmt.Errorf("test events: package %s is not part of the module %s", ev.Package, module)
		}
		if _, ok := result[pkg]; !ok {
			result[pkg] = false
			pkgs = append(pkgs, pkg)
		}
		k := [2]string{pkg, ev.Test}
		switch {
		case ev.Test == "" && (ev.Action == "pass" || ev.Action == "fail" || ev.Action == "skip"):
			result[pkg] = true
		case ev.Test != "" && ev.Action == "output":
			lines[k] = append(lines[k], strings.TrimRight(ev.Output, "\n"))
		case ev.Test != "" && ev.Action == "skip":
			f := SkipFinding{Package: pkg, Test: ev.Test, Message: skipMessage(lines[k]), Allowed: allowed[SkipRule{pkg, ev.Test}.key()]}
			out = append(out, f)
		}
	}
	for _, p := range pkgs {
		if !result[p] {
			return nil, fmt.Errorf("test events: no result for package %s; the run was cut short", p)
		}
	}
	slices.SortStableFunc(out, func(a, b SkipFinding) int {
		if c := strings.Compare(a.Package, b.Package); c != 0 {
			return c
		}
		return strings.Compare(a.Test, b.Test)
	})
	return out, nil
}

// skipMessage returns the message of the last line that t.Skip logged
// before "--- SKIP", or "(no message)" after t.SkipNow.
func skipMessage(lines []string) string {
	msg := "(no message)"
	for _, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "--- SKIP") {
			break
		}
		if m := skipMessageRE.FindStringSubmatch(l); m != nil {
			msg = m[1]
		}
	}
	return msg
}

func runSkips(args []string) (err error) {
	fs := flag.NewFlagSet("skips", flag.ContinueOnError)
	rep := newGateReport("platform", categoryPolicy,
		`go test -count=1 -json ./... > "$PWD/events.json"; go -C tools/qa run . skips -allow "$PWD/.github/quality/skips.txt" -json "$PWD/events.json"`)
	rep.register(fs)
	allowFile := fs.String("allow", "", "permitted skips (.github/quality/skips.txt, required)")
	events := fs.String("json", "", "output of go test -json (required)")
	module := fs.String("module", "github.com/jobrunner/geotiff", "module path")
	if err := rep.parse(fs, args); err != nil {
		return err
	}
	defer func() { err = rep.finish(err) }()
	switch {
	case fs.NArg() > 0:
		return fmt.Errorf("skips: unexpected arguments %q", fs.Args())
	case *allowFile == "" || *events == "":
		return errors.New("skips: -allow and -json are required")
	}
	rules, err := readSkipRules(*allowFile)
	if err != nil {
		return err
	}
	rep.artifact(filepath.Base(*allowFile))
	f, err := os.Open(*events)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	evs, err := parseTestEvents(f)
	if err != nil {
		return err
	}
	rep.artifact(filepath.Base(*events))
	findings, err := EvaluateSkips(evs, rules, *module)
	if err != nil {
		return err
	}
	failed := 0
	for _, s := range findings {
		it := Item{Package: s.Package, Name: s.Test, Reason: "skip_allowed", Actual: s.Message}
		if !s.Allowed {
			failed++
			it.Reason = "skip_not_allowed"
			it.Expected = fmt.Sprintf("a line %q in %s", s.Package+" "+s.Test+" # <reason>", filepath.Base(*allowFile))
			fmt.Printf("FAIL %s %s: skipped without a line in %s: %s\n", s.Package, s.Test, filepath.Base(*allowFile), s.Message)
		} else {
			fmt.Printf("skip %s %s: %s\n", s.Package, s.Test, s.Message)
		}
		rep.add(it)
	}
	if failed > 0 {
		return errGate
	}
	fmt.Printf("ok: %d skips, all listed in %s\n", len(findings), filepath.Base(*allowFile))
	return nil
}
