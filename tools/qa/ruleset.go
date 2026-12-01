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
)

type rulesetFile struct {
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

// RulesetDrift compares the desired state of a repository ruleset (want)
// with the ruleset as returned by the GitHub API (got) and returns the
// differences as sorted, readable lines; none means no drift.
//
// Name, target, enforcement, conditions and bypass_actors must be equal;
// a got without bypass_actors, or with null, is drift.
// For every rule of want, got must have a rule of the same type whose
// parameters named in want are equal; required status checks are compared
// as a set by context, including their integration_id. Fields and
// parameters that want does not mention are ignored, because GitHub adds
// fields over time (ids, timestamps, new parameter defaults).
func RulesetDrift(want, got []byte) ([]string, error) {
	w, err := parseRuleset(want)
	if err != nil {
		return nil, fmt.Errorf("want: %w", err)
	}
	if w.Bypass == nil {
		w.Bypass = []any{}
	}
	if w.Name == "" || w.Target == "" || w.Rules == nil {
		return nil, errors.New("want: name, target and rules are required")
	}
	g, err := parseRuleset(got)
	if err != nil {
		return nil, fmt.Errorf("got: %w", err)
	}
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
	// A missing or null bypass_actors is not read as an empty list: the
	// live ruleset always carries the field, so its absence is a change.
	switch {
	case g.Bypass == nil:
		diffs = append(diffs, "bypass_actors missing")
	case !reflect.DeepEqual(w.Bypass, g.Bypass):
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

// runRuleset writes the result to stdout.
func runRuleset(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("ruleset", flag.ContinueOnError)
	want := fs.String("want", "", "desired ruleset as JSON (required)")
	got := fs.String("got", "", "live ruleset as JSON from gh api repos/OWNER/REPO/rulesets/ID (required)")
	if err := fs.Parse(args); err != nil {
		return err
	}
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
	diffs, err := RulesetDrift(bytes.TrimSpace(wb), bytes.TrimSpace(gb))
	if err != nil {
		return fmt.Errorf("ruleset: %w", err)
	}
	if len(diffs) == 0 {
		_, err := fmt.Fprintln(stdout, "ruleset matches")
		return err
	}
	for _, d := range diffs {
		if _, err := fmt.Fprintln(stdout, d); err != nil {
			return err
		}
	}
	return errGate
}
