package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Surface assigns a kind of control surface to a glob of repository paths.
type Surface struct{ Kind, Pattern string }

var surfaceKinds = map[string]bool{
	"quality": true, "workflow": true, "qa_tool": true, "script": true, "lint": true,
	"selection": true, "policy": true, "build": true, "fixtures": true,
}

// ParseSurfaces reads lines of the form "<kind> <glob>". Text after a "#"
// and blank lines are ignored. An unknown kind is an error.
func ParseSurfaces(r io.Reader) ([]Surface, error) {
	var out []Surface
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line, _, _ := strings.Cut(sc.Text(), "#")
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if len(f) != 2 || !surfaceKinds[f[0]] {
			return nil, fmt.Errorf("line %d: want \"<kind> <glob>\" with a known kind", n)
		}
		out = append(out, Surface{Kind: f[0], Pattern: f[1]})
	}
	return out, sc.Err()
}

// ModeFunc returns the git file mode of path at the revision rev, such as
// "100644" or "120000" for a symbolic link.
type ModeFunc func(rev, path string) (string, error)

// ReadFunc returns the content of path at the revision rev.
type ReadFunc func(rev, path string) ([]byte, error)

// PolicyReport is the machine readable result of qa policy.
type PolicyReport struct {
	SchemaVersion int       `json:"schema_version"`
	BaseSHA       string    `json:"base_sha"`
	HeadSHA       string    `json:"head_sha"`
	Findings      []Finding `json:"findings"`
	AuthorizedBy  []string  `json:"authorized_by"`
	Conclusion    string    `json:"conclusion"`
}

var exceptionRE = regexp.MustCompile(`//\s*nolint|#nosec|//gosec:disable|//lint:ignore`)

// skipRE allows white space around the method name; gofmt removes it, but
// the policy does not rely on formatted code.
var skipRE = regexp.MustCompile(`\.\s*(Skip|Skipf|SkipNow)\s*\(`)

func surfaceKind(surfaces []Surface, p string) string {
	for _, s := range surfaces {
		if matchGlob(s.Pattern, p) {
			return s.Kind
		}
	}
	return ""
}

// side is one path of a change together with the effective status it has
// on that side: 'A' for the destination of a rename or copy, 'D' for the
// source of a rename, 'M' for the source of a copy.
type side struct {
	path   string
	status byte
}

// EvaluatePolicy classifies the changes against the control surfaces.
// Quality baselines are compared semantically, other surfaces are reported
// as changed, and lines that add a lint or test exception to a Go file or
// a replace, exclude, retract, toolchain, godebug or tool directive to a
// go.mod file are found by comparing the lines of both revisions. A nil base or head
// content stands for a file that does not exist there.
func EvaluatePolicy(changes []Change, read ReadFunc, mode ModeFunc, surfaces []Surface, base, head string) ([]Finding, error) {
	var out []Finding
	for _, c := range changes {
		var sides []side
		switch c.Status {
		case 'R':
			sides = []side{{c.OldPath, 'D'}, {c.Path, 'A'}}
		case 'C':
			sides = []side{{c.OldPath, 'M'}, {c.Path, 'A'}}
		default:
			sides = []side{{c.Path, c.Status}}
		}
		for i, s := range sides {
			kind := surfaceKind(surfaces, s.path)
			switch {
			case kind == "quality":
				if c.Status == 'C' && i == 0 {
					continue // the source of a copy is unchanged
				}
				var b, h []byte
				var err error
				if s.status != 'A' {
					if b, err = read(base, s.path); err != nil {
						return nil, err
					}
				}
				if s.status != 'D' {
					if h, err = read(head, s.path); err != nil {
						return nil, err
					}
				}
				fs, err := QualityDiff(s.path, b, h)
				if err != nil {
					return nil, err
				}
				out = append(out, fs...)
			case kind == "fixtures":
				if s.status != 'A' {
					out = append(out, Finding{Path: s.path, Kind: kind, Reason: "fixture_changed", Detail: string(c.Status), NeedsAuth: true})
				}
			case kind != "":
				out = append(out, Finding{Path: s.path, Kind: kind, Reason: "control_surface_changed", Detail: kind, NeedsAuth: true})
			}
		}
		bf, err := benchWorkloadFindings(c, read, base, head)
		if err != nil {
			return nil, err
		}
		out = append(out, bf...)
		if c.Status == 'D' {
			continue
		}
		m, err := mode(head, c.Path)
		if err != nil {
			return nil, err
		}
		if m == "120000" {
			target, err := read(head, c.Path)
			if err != nil {
				return nil, err
			}
			out = append(out, Finding{Path: c.Path, Kind: "symlink", Reason: "symlink_changed", Detail: strings.TrimSpace(string(target)), NeedsAuth: true})
			continue // a link has no lines to scan
		}
		var check func(lines []string) []bool
		switch {
		case strings.HasSuffix(c.Path, ".go"):
			check = goExceptions(strings.HasSuffix(c.Path, "_test.go"))
		case path.Base(c.Path) == "go.mod":
			check = goModExceptions
		default:
			continue
		}
		fs, err := exceptionFindings(c, read, base, head, check)
		if err != nil {
			return nil, err
		}
		out = append(out, fs...)
	}
	return out, nil
}

// exceptionFindings yields exception_added for every line of the head
// that is new and that check marks. check receives all lines of the head
// and returns one mark per line. A marked line is new unless the line
// diff between the base and the head keeps it and its neighbours are
// unchanged: the line before and the line after it in the head must equal
// the lines before and after its counterpart in the base, where the start
// and the end of the file count as equal. A marked line that moves, or a
// line next to it that is edited, therefore counts as added. Lines are
// compared byte for byte; a carriage return before the line feed is part
// of the line.
func exceptionFindings(c Change, read ReadFunc, base, head string, check func(lines []string) []bool) ([]Finding, error) {
	var b []byte
	if c.Status != 'A' {
		old := c.Path
		if c.Status == 'R' || c.Status == 'C' {
			old = c.OldPath
		}
		var err error
		if b, err = read(base, old); err != nil {
			return nil, err
		}
	}
	h, err := read(head, c.Path)
	if err != nil {
		return nil, err
	}
	baseLines := strings.Split(string(b), "\n")
	lines := strings.Split(string(h), "\n")
	match := matchLines(baseLines, lines)
	marked := check(lines)
	var out []Finding
	for i, l := range lines {
		if marked[i] && !unchangedInPlace(baseLines, lines, i, match[i]) {
			out = append(out, Finding{Path: c.Path, Kind: "exception", Reason: "exception_added", Detail: strings.TrimSpace(l), NeedsAuth: true})
		}
	}
	return out, nil
}

// unchangedInPlace reports whether line i of the head, paired with line j
// of the base (-1 for none), has the same neighbours on both sides. A
// missing neighbour at the start or the end of a file equals only another
// missing neighbour.
func unchangedInPlace(base, head []string, i, j int) bool {
	if j < 0 {
		return false
	}
	before := (i == 0) == (j == 0) && (i == 0 || head[i-1] == base[j-1])
	last, baseLast := i == len(head)-1, j == len(base)-1
	after := last == baseLast && (last || head[i+1] == base[j+1])
	return before && after
}

// goExceptions marks the lines of a Go file that disable a linter or, in a
// test file, skip a test.
func goExceptions(isTest bool) func(lines []string) []bool {
	return func(lines []string) []bool {
		out := make([]bool, len(lines))
		for i, l := range lines {
			out[i] = exceptionRE.MatchString(l) || (isTest && skipRE.MatchString(l))
		}
		return out
	}
}

// goModDirectives are the go.mod directives that change which code or
// toolchain is built, or how it behaves, beyond a version requirement. The
// ignore directive removes directories from package patterns such as ./...,
// so tests, coverage and mutation would skip them.
var goModDirectives = map[string]bool{
	"replace": true, "exclude": true, "retract": true, "toolchain": true, "godebug": true, "tool": true, "ignore": true,
}

// goModBlocks are the directives whose block form "<directive> (" marks
// every line up to the closing ")".
var goModBlocks = map[string]bool{"replace": true, "exclude": true, "godebug": true, "tool": true, "ignore": true}

// goModExceptions marks the lines of a go.mod file that start with one of
// goModDirectives, and the lines inside a block of goModBlocks. Changes of
// require and go lines stay unmarked.
func goModExceptions(lines []string) []bool {
	out := make([]bool, len(lines))
	inBlock := false
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if inBlock {
			if t == ")" {
				inBlock = false
				continue
			}
			out[i] = true
			continue
		}
		f := strings.Fields(t)
		if len(f) == 0 {
			continue
		}
		directive, open := strings.CutSuffix(f[0], "(")
		out[i] = goModDirectives[directive]
		if goModBlocks[directive] && (open || (len(f) > 1 && strings.HasPrefix(f[1], "("))) {
			inBlock = true
		}
	}
	return out
}

func gitShow(repo string) ReadFunc {
	return func(rev, p string) ([]byte, error) {
		cmd := exec.CommandContext(context.Background(), "git", "-C", repo, "show", rev+":"+p) //nolint:gosec // G204: revisions and paths come from the CI workflow and the diff
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("git show %s:%s: %w: %s", rev, p, err, strings.TrimSpace(stderr.String()))
		}
		if out == nil {
			out = []byte{}
		}
		return out, nil
	}
}

var hexRE = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

func gitMode(repo string) ModeFunc {
	return func(rev, p string) (string, error) {
		cmd := exec.CommandContext(context.Background(), "git", "-C", repo, "ls-tree", "-z", rev, "--", p) //nolint:gosec // G204: revisions are validated hex, paths come from the diff
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			return "", fmt.Errorf("git ls-tree %s %s: %w: %s", rev, p, err, strings.TrimSpace(stderr.String()))
		}
		m, _, ok := strings.Cut(string(out), " ")
		if !ok || m == "" {
			return "", fmt.Errorf("git ls-tree %s %s: no entry", rev, p)
		}
		return m, nil
	}
}

func escapeCell(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "|", `\|`)
	return strings.NewReplacer("\r", " ", "\n", " ").Replace(s)
}

func policyMarkdown(r PolicyReport) string {
	var b strings.Builder
	b.WriteString("## Policy check\n\n")
	fmt.Fprintf(&b, "base: %s\nhead: %s\n\n", r.BaseSHA, r.HeadSHA)
	b.WriteString("| path | kind | reason | detail | needs auth |\n|---|---|---|---|---|\n")
	for _, f := range r.Findings {
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %t |\n", escapeCell(f.Path), escapeCell(f.Kind), escapeCell(f.Reason), escapeCell(f.Detail), f.NeedsAuth)
	}
	if len(r.AuthorizedBy) == 0 {
		b.WriteString("\nAuthorized by: none\n")
	} else {
		fmt.Fprintf(&b, "\nAuthorized by: %s\n", strings.Join(r.AuthorizedBy, ", "))
	}
	fmt.Fprintf(&b, "\nConclusion: %s\n", r.Conclusion)
	return b.String()
}

// runPolicy writes the summary as Markdown to stdout.
func runPolicy(args []string, stdout io.Writer) (err error) {
	fs := flag.NewFlagSet("policy", flag.ContinueOnError)
	gate := newGateReport("policy", categoryPolicy, "")
	gate.register(fs)
	base := fs.String("base", "", "base revision (required)")
	head := fs.String("head", "", "head revision (required)")
	changes := fs.String("changes", "", "git diff --name-status -M -z output (required)")
	surfaces := fs.String("surfaces", "", "surfaces file, taken from the base revision (required)")
	authorizers := fs.String("authorizers", "", "authorizers file, taken from the base revision (required)")
	reviews := fs.String("reviews", "", "pull request reviews as JSON from gh api --paginate --slurp (required)")
	out := fs.String("out", "", "file for the report as JSON (required)")
	repo := fs.String("repo", ".", "git working directory")
	if err := gate.parse(fs, args); err != nil {
		return err
	}
	if gate.enabled() && gate.commit != *head {
		return errors.New("policy: -commit must be the -head commit")
	}
	defer func() { err = gate.finish(err) }()
	if fs.NArg() > 0 {
		return fmt.Errorf("policy: unexpected arguments %q", fs.Args())
	}
	if !hexRE.MatchString(*base) || !hexRE.MatchString(*head) {
		return errors.New("policy: -base and -head must be full lowercase hex commit ids")
	}
	if *base == "" || *head == "" || *changes == "" || *surfaces == "" || *out == "" || *authorizers == "" || *reviews == "" {
		return errors.New("policy: -base, -head, -changes, -surfaces, -authorizers, -reviews and -out are required")
	}
	cf, err := os.Open(*changes) //nolint:gosec // G304: reading the changes file named on the command line is the purpose
	if err != nil {
		return err
	}
	defer func() { _ = cf.Close() }()
	cs, err := ParseNameStatus(cf)
	if err != nil {
		return fmt.Errorf("%s: %w", *changes, err)
	}
	sf, err := os.Open(*surfaces) //nolint:gosec // G304: reading the surfaces file named on the command line is the purpose
	if err != nil {
		return err
	}
	defer func() { _ = sf.Close() }()
	ss, err := ParseSurfaces(sf)
	if err != nil {
		return fmt.Errorf("%s: %w", *surfaces, err)
	}
	af, err := os.Open(*authorizers) //nolint:gosec // G304: reading the authorizers file named on the command line is the purpose
	if err != nil {
		return err
	}
	defer func() { _ = af.Close() }()
	auth, err := ParseAuthorizers(af)
	if err != nil {
		return fmt.Errorf("%s: %w", *authorizers, err)
	}
	rf, err := os.Open(*reviews) //nolint:gosec // G304: reading the reviews file named on the command line is the purpose
	if err != nil {
		return err
	}
	defer func() { _ = rf.Close() }()
	rvs, err := ParseReviews(rf)
	if err != nil {
		return fmt.Errorf("%s: %w", *reviews, err)
	}
	findings, err := EvaluatePolicy(cs, gitShow(*repo), gitMode(*repo), ss, *base, *head)
	if err != nil {
		return err
	}
	if findings == nil {
		findings = []Finding{}
	}
	rep := PolicyReport{SchemaVersion: 1, BaseSHA: *base, HeadSHA: *head, Findings: findings, AuthorizedBy: Authorized(rvs, *head, auth), Conclusion: "success"}
	if slices.ContainsFunc(findings, func(f Finding) bool { return f.NeedsAuth }) && len(rep.AuthorizedBy) == 0 {
		rep.Conclusion = "failure"
	}
	data, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(*out, append(data, '\n'), 0o600); err != nil {
		return err
	}
	gate.artifact(filepath.Base(*out))
	if _, err := io.WriteString(stdout, policyMarkdown(rep)); err != nil {
		return err
	}
	if rep.Conclusion == "failure" {
		for _, f := range findings {
			if f.NeedsAuth {
				gate.add(Item{File: f.Path, Reason: f.Reason, Expected: "an approving review by an authorizer", Actual: f.Kind + ": " + f.Detail})
			}
		}
		return errGate
	}
	return nil
}
