package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
	"strings"
	"time"
)

type rulesetFile struct {
	// VersionID is the approved version of the ruleset in the desired
	// state; it is not part of the ruleset body.
	VersionID *int64 `json:"version_id"`
	// UpdatedAt is the updated_at of the approved ruleset in want and of
	// the live ruleset in got; it is not part of the ruleset body.
	UpdatedAt   string        `json:"updated_at"`
	Name        string        `json:"name"`
	Target      string        `json:"target"`
	Enforcement string        `json:"enforcement"`
	Conditions  any           `json:"conditions"`
	Bypass      []any         `json:"bypass_actors"`
	Rules       []rulesetRule `json:"rules"`
}

type rulesetRule struct {
	Type       string         `json:"type"`
	Parameters map[string]any `json:"parameters"`
}

func parseRuleset(b []byte) (*rulesetFile, error) {
	var d rulesetFile
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

// checkIntegration is the integration_id of a required status check as a
// number, or false when it is missing.
func checkIntegration(c map[string]any) (float64, bool) {
	v, ok := c["integration_id"].(float64)
	return v, ok
}

// checkMap groups the required status checks by context. The entries of one
// context are kept together so that duplicates are not masked.
func checkMap(params map[string]any) (map[string][]map[string]any, error) {
	list, _ := params["required_status_checks"].([]any)
	out := map[string][]map[string]any{}
	for _, e := range list {
		m, ok := e.(map[string]any)
		ctx, _ := m["context"].(string)
		if !ok || ctx == "" {
			return nil, errors.New("required_status_checks: entry without context")
		}
		out[ctx] = append(out[ctx], m)
	}
	return out, nil
}

// bypassCovered is the note printed when the token cannot read
// bypass_actors and the named checks stand in for it.
func bypassCovered(checks string) string {
	return "bypass_actors not readable with this token; covered by the " + checks
}

// rulesetVersion is one entry of GET /repos/OWNER/REPO/rulesets/ID/history.
type rulesetVersion struct {
	VersionID int64  `json:"version_id"`
	UpdatedAt string `json:"updated_at"`
	Actor     struct {
		ID   int64  `json:"id"`
		Type string `json:"type"`
	} `json:"actor"`
}

// updatedTolerance is how much later than the recorded version the live
// ruleset's updated_at may be. In the fixtures the ruleset's updated_at lies
// 0.202 s (live.json, version 61174415) and 0.125 s (got.json, version
// 60479821) before the updated_at of its history entry; the tolerance covers
// such an offset in the other direction with ample margin, while any later
// edit made by hand is seconds or more apart.
const updatedTolerance = time.Second

// RulesetCheck compares the desired state of a repository ruleset (want)
// with the ruleset as returned by the GitHub API (got) and, when want
// records them, with the updated_at of got and the version history of the
// ruleset. It returns the differences as sorted, readable lines (none means
// no drift) and informational notes.
//
// Body: name, target, enforcement, conditions and bypass_actors must be
// equal. For every rule of want, got must have a rule of the same type whose
// parameters named in want are equal; required status checks are compared
// as a set by context, including their integration_id. Fields and
// parameters that want does not mention are ignored, because GitHub adds
// fields over time (ids, timestamps, new parameter defaults). version_id and
// updated_at are not part of the body.
//
// updated_at: when want records an updated_at, the updated_at of got must
// parse as RFC 3339 and denote exactly the same instant. GitHub sets a new
// updated_at with every change of the ruleset, so any other value, earlier
// or later, is drift. Both values come from the same endpoint; there is no
// tolerance.
//
// History: history is the JSON array of GET .../rulesets/ID/history. It may
// only be given when want records a version_id, and it is required then
// unless want also records an updated_at. It must be non-empty, version_id
// and updated_at must strictly decrease along the array, and it must contain
// the recorded version; otherwise RulesetCheck returns an error, never a
// success. Every version with a version_id greater than the recorded one, or
// listed before it, is drift. The updated_at of got must not be later than
// that of the recorded version by more than updatedTolerance.
//
// GitHub omits bypass_actors for a token that cannot edit the ruleset. A
// got ruleset without the key is not drift by itself when the updated_at
// check and, if given, the history check found no change: any change of the
// bypass actors sets a new updated_at and creates a version. RulesetCheck
// then returns a note instead, but only when there are no other
// differences. A got with null bypass_actors, a got that is
// not a ruleset, or a missing key without such a clean check is drift.
func RulesetCheck(want, got, history []byte) (diffs, notes []string, err error) {
	w, g, err := parseRulesets(want, got)
	if err != nil {
		return nil, nil, err
	}
	var wantAt time.Time
	if w.UpdatedAt != "" {
		if wantAt, err = time.Parse(time.RFC3339Nano, w.UpdatedAt); err != nil {
			return nil, nil, fmt.Errorf("want: updated_at: %w", err)
		}
	}
	switch {
	case w.VersionID != nil && history == nil && w.UpdatedAt == "":
		return nil, nil, errors.New("want records version_id but no updated_at; the history is required")
	case w.VersionID == nil && history != nil:
		return nil, nil, errors.New("history given but want records no version_id")
	}
	diffs, err = bodyDrift(w, g)
	if err != nil {
		return nil, nil, err
	}
	var covered []string
	clean := true
	if w.UpdatedAt != "" {
		at, perr := time.Parse(time.RFC3339Nano, g.UpdatedAt)
		switch {
		case perr != nil:
			diffs = append(diffs, "ruleset updated_at missing or invalid")
			clean = false
		case !at.Equal(wantAt):
			diffs = append(diffs, fmt.Sprintf("ruleset updated_at %s differs from the recorded %s", g.UpdatedAt, w.UpdatedAt))
			clean = false
		}
		covered = append(covered, "updated_at")
	}
	if history != nil {
		vd, recordedAt, err := versionDrift(*w.VersionID, history)
		if err != nil {
			return nil, nil, err
		}
		at, perr := time.Parse(time.RFC3339Nano, g.UpdatedAt)
		switch {
		case perr != nil:
			vd = append(vd, "ruleset updated_at missing or invalid")
		case at.After(recordedAt.Add(updatedTolerance)):
			vd = append(vd, fmt.Sprintf("ruleset updated at %s after recorded version %d", g.UpdatedAt, *w.VersionID))
		}
		diffs = append(diffs, vd...)
		clean = clean && len(vd) == 0
		covered = append(covered, "version")
	}
	if g.Bypass == nil {
		var keys map[string]json.RawMessage
		if err := json.Unmarshal(got, &keys); err != nil {
			return nil, nil, fmt.Errorf("got: %w", err)
		}
		_, present := keys["bypass_actors"]
		_, isRuleset := keys["rules"]
		switch {
		case !present && isRuleset && clean && len(covered) > 0:
			// The note only accompanies a match; with other differences
			// the run fails anyway and the note would read as a cause.
			if len(diffs) > 0 {
				break
			}
			if len(covered) == 1 {
				notes = append(notes, bypassCovered(covered[0]+" check"))
			} else {
				notes = append(notes, bypassCovered(strings.Join(covered, " and ")+" checks"))
			}
		default:
			diffs = append(diffs, "bypass_actors missing")
		}
	}
	slices.Sort(diffs)
	// Both checks report a missing updated_at in got with the same line.
	return slices.Compact(diffs), notes, nil
}

// versionDrift validates the history and reports every version newer than
// the recorded one. It returns the updated_at of the recorded version.
func versionDrift(recorded int64, history []byte) ([]string, time.Time, error) {
	var h []rulesetVersion
	if err := json.Unmarshal(history, &h); err != nil {
		return nil, time.Time{}, fmt.Errorf("history: %w", err)
	}
	if len(h) == 0 {
		return nil, time.Time{}, errors.New("history: empty")
	}
	var diffs []string
	var recordedAt, prevAt time.Time
	found := false
	for i, v := range h {
		if v.VersionID == 0 {
			return nil, time.Time{}, errors.New("history: entry without version_id")
		}
		at, err := time.Parse(time.RFC3339Nano, v.UpdatedAt)
		if err != nil {
			return nil, time.Time{}, fmt.Errorf("history: version %d: updated_at: %w", v.VersionID, err)
		}
		if i > 0 && (v.VersionID >= h[i-1].VersionID || !at.Before(prevAt)) {
			return nil, time.Time{}, fmt.Errorf("history: version %d: version_id and updated_at do not strictly decrease", v.VersionID)
		}
		prevAt = at
		switch {
		case v.VersionID == recorded:
			found, recordedAt = true, at
		case v.VersionID > recorded || !found:
			diffs = append(diffs, fmt.Sprintf("ruleset changed since version %d (version %d by %s %d at %s)",
				recorded, v.VersionID, v.Actor.Type, v.Actor.ID, v.UpdatedAt))
		}
	}
	if !found {
		return nil, time.Time{}, fmt.Errorf("history: recorded version %d not found", recorded)
	}
	return diffs, recordedAt, nil
}

func parseRulesets(want, got []byte) (w, g *rulesetFile, err error) {
	w, err = parseRuleset(want)
	if err != nil {
		return nil, nil, fmt.Errorf("want: %w", err)
	}
	if w.Bypass == nil {
		w.Bypass = []any{}
	}
	if w.Name == "" || w.Target == "" || w.Rules == nil {
		return nil, nil, errors.New("want: name, target and rules are required")
	}
	g, err = parseRuleset(got)
	if err != nil {
		return nil, nil, fmt.Errorf("got: %w", err)
	}
	return w, g, nil
}

// bodyDrift compares the ruleset bodies except for a missing or null
// bypass_actors in got, which RulesetCheck judges.
func bodyDrift(w, g *rulesetFile) ([]string, error) {
	diffs := []string{}
	if w.Name != g.Name {
		diffs = append(diffs, "name differs")
	}
	if w.Target != g.Target {
		diffs = append(diffs, "target differs")
	}
	if w.Enforcement != g.Enforcement {
		diffs = append(diffs, "enforcement differs")
	}
	if !reflect.DeepEqual(w.Conditions, g.Conditions) {
		diffs = append(diffs, "conditions differ")
	}
	if g.Bypass != nil && !reflect.DeepEqual(w.Bypass, g.Bypass) {
		diffs = append(diffs, "bypass_actors differ")
	}

	// A rule type must occur once: with a duplicate, the first entry could
	// hide a weaker second one.
	gotRules := map[string]rulesetRule{}
	for _, r := range g.Rules {
		if _, dup := gotRules[r.Type]; dup {
			diffs = append(diffs, "duplicate rule "+r.Type)
			continue
		}
		gotRules[r.Type] = r
	}
	wantTypes := map[string]bool{}
	for _, wr := range w.Rules {
		if wantTypes[wr.Type] {
			return nil, fmt.Errorf("want: duplicate rule %s", wr.Type)
		}
		wantTypes[wr.Type] = true
		gr, ok := gotRules[wr.Type]
		if !ok {
			diffs = append(diffs, "missing rule "+wr.Type)
			continue
		}
		for k, wv := range wr.Parameters {
			if k == "required_status_checks" {
				continue
			}
			if !paramEqual(wv, gr.Parameters[k]) {
				diffs = append(diffs, fmt.Sprintf("rule %s: parameter %s differs", wr.Type, k))
			}
		}
		if _, ok := wr.Parameters["required_status_checks"]; ok {
			cd, err := checkDrift(wr.Parameters, gr.Parameters)
			if err != nil {
				return nil, err
			}
			diffs = append(diffs, cd...)
		}
	}
	for t := range gotRules {
		if !wantTypes[t] {
			diffs = append(diffs, "unexpected rule "+t)
		}
	}
	slices.Sort(diffs)
	return diffs, nil
}

// paramEqual compares two parameter values. A list of scalars, such as
// allowed_merge_methods, is a set: its order carries no meaning and GitHub
// does not keep it stable. Everything else is compared as decoded JSON.
func paramEqual(a, b any) bool {
	la, aok := a.([]any)
	lb, bok := b.([]any)
	if !aok || !bok {
		return reflect.DeepEqual(a, b)
	}
	if len(la) != len(lb) {
		return false
	}
	for _, l := range [][]any{la, lb} {
		for _, e := range l {
			switch e.(type) {
			case map[string]any, []any:
				return reflect.DeepEqual(la, lb)
			}
		}
	}
	key := func(l []any) []string {
		out := make([]string, len(l))
		for i, e := range l {
			out[i] = fmt.Sprintf("%T:%v", e, e)
		}
		slices.Sort(out)
		return out
	}
	return slices.Equal(key(la), key(lb))
}

func checkDrift(want, got map[string]any) ([]string, error) {
	wc, err := checkMap(want)
	if err != nil {
		return nil, fmt.Errorf("want: %w", err)
	}
	gc, err := checkMap(got)
	if err != nil {
		return nil, fmt.Errorf("got: %w", err)
	}
	var diffs []string
	for ctx, ws := range wc {
		if len(ws) > 1 {
			return nil, fmt.Errorf("want: duplicate required check %s", ctx)
		}
		w := ws[0]
		gs, ok := gc[ctx]
		if !ok {
			diffs = append(diffs, "missing required check "+ctx)
			continue
		}
		if len(gs) > 1 {
			diffs = append(diffs, "duplicate required check "+ctx)
		}
		wid, wok := checkIntegration(w)
		for _, g := range gs {
			gid, gok := checkIntegration(g)
			if wok && (!gok || wid != gid) {
				diffs = append(diffs, fmt.Sprintf("check %s not bound to integration %.0f", ctx, wid))
				break
			}
		}
	}
	for ctx := range gc {
		if _, ok := wc[ctx]; !ok {
			diffs = append(diffs, "unexpected required check "+ctx)
		}
	}
	return diffs, nil
}

// runRuleset writes the result to stdout: notes first, then either
// "ruleset matches" or the differences.
func runRuleset(args []string, stdout io.Writer) (err error) {
	fs := flag.NewFlagSet("ruleset", flag.ContinueOnError)
	rep := newGateReport("ruleset", categoryPolicy, "")
	rep.register(fs)
	want := fs.String("want", "", "desired ruleset as JSON (required)")
	got := fs.String("got", "", "live ruleset as JSON from gh api repos/OWNER/REPO/rulesets/ID (required)")
	history := fs.String("history", "", "version history as a JSON array from gh api repos/OWNER/REPO/rulesets/ID/history (required when want records version_id but no updated_at)")
	if err := rep.parse(fs, args); err != nil {
		return err
	}
	defer func() { err = rep.finish(err) }()
	if fs.NArg() > 0 {
		return fmt.Errorf("ruleset: unexpected arguments %q", fs.Args())
	}
	if *want == "" || *got == "" {
		return errors.New("ruleset: -want and -got are required")
	}
	wb, err := os.ReadFile(*want) //nolint:gosec // G304: reading the file named on the command line is the purpose
	if err != nil {
		return err
	}
	gb, err := os.ReadFile(*got) //nolint:gosec // G304: reading the file named on the command line is the purpose
	if err != nil {
		return err
	}
	var hb []byte
	if *history != "" {
		b, err := os.ReadFile(*history) //nolint:gosec // G304: reading the file named on the command line is the purpose
		if err != nil {
			return err
		}
		// An empty file stays non-nil so that it fails as invalid JSON.
		hb = append([]byte{}, bytes.TrimSpace(b)...)
	}
	diffs, notes, err := RulesetCheck(bytes.TrimSpace(wb), bytes.TrimSpace(gb), hb)
	if err != nil {
		return fmt.Errorf("ruleset: %w", err)
	}
	for _, n := range notes {
		if _, err := fmt.Fprintln(stdout, n); err != nil {
			return err
		}
	}
	if len(diffs) == 0 {
		_, err := fmt.Fprintln(stdout, "ruleset matches")
		return err
	}
	for _, d := range diffs {
		if _, err := fmt.Fprintln(stdout, d); err != nil {
			return err
		}
		rep.add(Item{Reason: "ruleset_drift", Actual: d})
	}
	return errGate
}
