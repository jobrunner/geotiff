package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func readTestFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// rulesetDoc decodes a ruleset into a generic document, so that tests derive
// their inputs from the realistic fixture by manipulation.
func rulesetDoc(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func encodeDoc(t *testing.T, m map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func ruleOf(t *testing.T, m map[string]any, typ string) map[string]any {
	t.Helper()
	for _, r := range m["rules"].([]any) {
		if rm := r.(map[string]any); rm["type"] == typ {
			return rm
		}
	}
	t.Fatalf("no rule %s", typ)
	return nil
}

func checksOf(t *testing.T, m map[string]any) map[string]any {
	return ruleOf(t, m, "required_status_checks")["parameters"].(map[string]any)
}

func dropRule(m map[string]any, typ string) {
	var keep []any
	for _, r := range m["rules"].([]any) {
		if r.(map[string]any)["type"] != typ {
			keep = append(keep, r)
		}
	}
	m["rules"] = keep
}

// wantFixture is testdata/ruleset/want.json, a copy of the recorded
// ruleset that the tests of RulesetCheck use, so that they do not depend on
// the shipped .github/policy/ruleset.json.
const wantFixture = "testdata/ruleset/want.json"

// unversioned returns the ruleset fixture want without version_id.
func unversioned(t *testing.T, want []byte) []byte {
	t.Helper()
	m := rulesetDoc(t, want)
	delete(m, "version_id")
	return encodeDoc(t, m)
}

// bodyDiffs compares the ruleset bodies only: RulesetCheck without
// version_id and without history.
func bodyDiffs(t *testing.T, want, got []byte) ([]string, error) {
	t.Helper()
	d, _, err := RulesetCheck(unversioned(t, want), got, nil)
	return d, err
}

func TestRulesetBody(t *testing.T) {
	want := readTestFile(t, wantFixture)
	// live.json is the live ruleset with every check bound; got.json is an
	// older live ruleset without integration binding and without policy.
	live := readTestFile(t, "testdata/ruleset/live.json")
	unbound := readTestFile(t, "testdata/ruleset/got.json")

	mutate := func(f func(m map[string]any)) func(t *testing.T) []byte {
		return func(t *testing.T) []byte {
			m := rulesetDoc(t, live)
			f(m)
			return encodeDoc(t, m)
		}
	}

	tests := []struct {
		name string
		got  func(t *testing.T) []byte
		diff []string
	}{
		{"equal", mutate(func(map[string]any) {}), nil},
		{"live metadata and unknown fields are ignored", mutate(func(m map[string]any) {
			m["id"] = 1
			m["updated_at"] = "x"
			ruleOf(t, m, "pull_request")["parameters"].(map[string]any)["new_field"] = true
		}), nil},
		{"missing check", mutate(func(m map[string]any) {
			p := checksOf(t, m)
			var keep []any
			for _, c := range p["required_status_checks"].([]any) {
				if c.(map[string]any)["context"] != "coverage" {
					keep = append(keep, c)
				}
			}
			p["required_status_checks"] = keep
		}), []string{"missing required check coverage"}},
		{"check without integration", mutate(func(m map[string]any) {
			for _, c := range checksOf(t, m)["required_status_checks"].([]any) {
				if c.(map[string]any)["context"] == "zizmor" {
					delete(c.(map[string]any), "integration_id")
				}
			}
		}), []string{"check zizmor not bound to integration 15368"}},
		{"check bound to another integration", mutate(func(m map[string]any) {
			for _, c := range checksOf(t, m)["required_status_checks"].([]any) {
				if c.(map[string]any)["context"] == "zizmor" {
					c.(map[string]any)["integration_id"] = float64(7)
				}
			}
		}), []string{"check zizmor not bound to integration 15368"}},
		{"unexpected check", mutate(func(m map[string]any) {
			p := checksOf(t, m)
			p["required_status_checks"] = append(p["required_status_checks"].([]any),
				map[string]any{"context": "extra", "integration_id": float64(15368)})
		}), []string{"unexpected required check extra"}},
		{"bypass actors", mutate(func(m map[string]any) {
			m["bypass_actors"] = []any{map[string]any{"actor_id": 5, "actor_type": "RepositoryRole", "bypass_mode": "always"}}
		}), []string{"bypass_actors differ"}},
		{"bypass actors key missing", mutate(func(m map[string]any) { delete(m, "bypass_actors") }), []string{"bypass_actors missing"}},
		{"bypass actors null", mutate(func(m map[string]any) { m["bypass_actors"] = nil }), []string{"bypass_actors missing"}},
		{"strict policy off", mutate(func(m map[string]any) {
			checksOf(t, m)["strict_required_status_checks_policy"] = false
		}), []string{"rule required_status_checks: parameter strict_required_status_checks_policy differs"}},
		{"approval count", mutate(func(m map[string]any) {
			ruleOf(t, m, "pull_request")["parameters"].(map[string]any)["required_approving_review_count"] = float64(1)
		}), []string{"rule pull_request: parameter required_approving_review_count differs"}},
		{"enforcement", mutate(func(m map[string]any) { m["enforcement"] = "evaluate" }), []string{"enforcement differs"}},
		{"name", mutate(func(m map[string]any) { m["name"] = "x" }), []string{"name differs"}},
		{"target", mutate(func(m map[string]any) { m["target"] = "tag" }), []string{"target differs"}},
		{"conditions", mutate(func(m map[string]any) {
			m["conditions"] = map[string]any{"ref_name": map[string]any{"include": []any{"refs/heads/x"}, "exclude": []any{}}}
		}), []string{"conditions differ"}},
		{"duplicate check hides unbound entry", mutate(func(m map[string]any) {
			p := checksOf(t, m)
			p["required_status_checks"] = append([]any{map[string]any{"context": "coverage"}}, p["required_status_checks"].([]any)...)
		}), []string{"check coverage not bound to integration 15368", "duplicate required check coverage"}},
		{"duplicate rule", mutate(func(m map[string]any) {
			m["rules"] = append(m["rules"].([]any), map[string]any{"type": "deletion"})
		}), []string{"duplicate rule deletion"}},
		{"missing rule", mutate(func(m map[string]any) { dropRule(m, "deletion") }), []string{"missing rule deletion"}},
		{"unexpected rule", mutate(func(m map[string]any) {
			m["rules"] = append(m["rules"].([]any), map[string]any{"type": "required_signatures"})
		}), []string{"unexpected rule required_signatures"}},
		{"several differences are sorted", mutate(func(m map[string]any) {
			dropRule(m, "deletion")
			m["enforcement"] = "disabled"
		}), []string{"enforcement differs", "missing rule deletion"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := bodyDiffs(t, want, tt.got(t))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.diff) && (len(got) != 0 || len(tt.diff) != 0) {
				t.Errorf("differences = %q, want %q", got, tt.diff)
			}
		})
	}

	t.Run("older live ruleset without integration binding", func(t *testing.T) {
		got, err := bodyDiffs(t, want, unbound)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 16 || got[0] != "check SBOM not bound to integration 15368" || got[15] != "missing required check policy" {
			t.Errorf("differences = %q", got)
		}
	})
}

func TestRulesetInvalidJSON(t *testing.T) {
	ok := readTestFile(t, "testdata/ruleset/got.json")
	if _, _, err := RulesetCheck([]byte("{"), ok, nil); err == nil {
		t.Error("invalid want: no error")
	}
	if _, err := bodyDiffs(t, readTestFile(t, wantFixture), []byte("not json")); err == nil {
		t.Error("invalid got: no error")
	}
}

// TestShippedRuleset is the only test bound to the shipped
// .github/policy/ruleset.json. It pins it to the owner snapshot in
// testdata/ruleset/shipped (live.json and history.json, refreshed with every
// approved ruleset change, see docs/ci-policy.md): the updated_at of the
// snapshot, 17 required checks,
// policy and merge-gate bound to the controller app (6026593) and every other check to
// GitHub Actions (15368). The other ruleset tests use the frozen fixtures
// want.json, live.json, got.json and history.json in testdata/ruleset.
func TestShippedRuleset(t *testing.T) {
	m := rulesetDoc(t, readTestFile(t, "../../.github/policy/ruleset.json"))
	cs := checksOf(t, m)["required_status_checks"].([]any)
	live := rulesetDoc(t, readTestFile(t, "testdata/ruleset/shipped/live.json"))
	var wantCtx []string
	for _, c := range checksOf(t, live)["required_status_checks"].([]any) {
		wantCtx = append(wantCtx, c.(map[string]any)["context"].(string))
	}
	if len(wantCtx) != 17 || len(cs) != 17 {
		t.Fatalf("checks: shipped %d, live %d, want 17", len(cs), len(wantCtx))
	}
	have := map[string]bool{}
	for _, c := range cs {
		cm := c.(map[string]any)
		ctx := cm["context"].(string)
		wantID := float64(15368)
		if ctx == "policy" || ctx == "merge-gate" {
			wantID = 6026593
		}
		if cm["integration_id"] != wantID {
			t.Errorf("%v: integration_id = %v, want %.0f", ctx, cm["integration_id"], wantID)
		}
		have[ctx] = true
	}
	for _, c := range wantCtx {
		if !have[c] {
			t.Errorf("shipped ruleset lacks check %s", c)
		}
	}
	for _, c := range []string{"policy", "merge-gate"} {
		if !have[c] {
			t.Errorf("shipped ruleset lacks the %s check", c)
		}
	}
	snapshot := rulesetDoc(t, readTestFile(t, "testdata/ruleset/shipped/live.json"))
	if at, ok := m["updated_at"].(string); !ok || at == "" || at != snapshot["updated_at"] {
		t.Errorf("shipped ruleset: updated_at = %v, want the snapshot's %v", m["updated_at"], snapshot["updated_at"])
	}
	for _, k := range []string{"id", "created_at", "_links", "node_id", "source", "source_type", "current_user_can_bypass"} {
		if _, ok := m[k]; ok {
			t.Errorf("shipped ruleset contains %s", k)
		}
	}
	if d, n, err := RulesetCheck(readTestFile(t, "../../.github/policy/ruleset.json"), readTestFile(t, "testdata/ruleset/shipped/live.json"), readTestFile(t, "testdata/ruleset/shipped/history.json")); err != nil || len(d) != 0 || len(n) != 0 {
		t.Errorf("shipped ruleset against live snapshot: %q, %q, %v", d, n, err)
	}
	// The daily job checks without the history, which its token cannot read.
	if d, n, err := RulesetCheck(readTestFile(t, "../../.github/policy/ruleset.json"), readTestFile(t, "testdata/ruleset/shipped/live.json"), nil); err != nil || len(d) != 0 || len(n) != 0 {
		t.Errorf("shipped ruleset against live snapshot without history: %q, %q, %v", d, n, err)
	}
}

func TestRunRuleset(t *testing.T) {
	want := wantFixture
	history := "testdata/ruleset/history.json"
	var out bytes.Buffer
	if err := runRuleset([]string{"-want", want, "-got", "testdata/ruleset/live.json", "-history", history}, &out); err != nil {
		t.Errorf("matching: %v", err)
	}
	if out.String() != "ruleset matches\n" {
		t.Errorf("matching: output %q", out.String())
	}
	out.Reset()
	if err := runRuleset([]string{"-want", want, "-got", "testdata/ruleset/got.json", "-history", history}, &out); err != errGate {
		t.Errorf("drift: err = %v, want errGate", err)
	}
	if lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n"); len(lines) != 16 || lines[0] != "check SBOM not bound to integration 15368" {
		t.Errorf("drift: output %q", out.String())
	}
	out.Reset()
	if err := runRuleset([]string{"-want", want}, &out); err == nil || err == errGate {
		t.Errorf("missing -got: err = %v", err)
	}
	if err := runRuleset([]string{"-want", want, "-got", "nonexistent.json"}, &out); err == nil || err == errGate {
		t.Errorf("unreadable: err = %v", err)
	}
	if out.Len() != 0 {
		t.Errorf("errors: output %q", out.String())
	}
}

func TestRulesetWantErrors(t *testing.T) {
	live := readTestFile(t, "testdata/ruleset/got.json")
	shipped := rulesetDoc(t, unversioned(t, readTestFile(t, wantFixture)))
	withChecks := func(extra any) []byte {
		m := rulesetDoc(t, encodeDoc(t, shipped))
		p := checksOf(t, m)
		p["required_status_checks"] = append(p["required_status_checks"].([]any), extra)
		return encodeDoc(t, m)
	}
	dupRule := rulesetDoc(t, encodeDoc(t, shipped))
	dupRule["rules"] = append(dupRule["rules"].([]any), map[string]any{"type": "deletion"})
	tests := map[string][]byte{
		"empty object":     []byte("{}"),
		"null":             []byte("null"),
		"no rules":         []byte(`{"name":"x","target":"branch"}`),
		"non-object check": withChecks("coverage"),
		"duplicate check":  withChecks(map[string]any{"context": "coverage", "integration_id": 15368}),
		"duplicate rule":   encodeDoc(t, dupRule),
	}
	for name, want := range tests {
		t.Run(name, func(t *testing.T) {
			if d, _, err := RulesetCheck(want, live, nil); err == nil {
				t.Errorf("no error, differences %q", d)
			}
		})
	}
}

func TestParamEqual(t *testing.T) {
	if !paramEqual([]any{"merge", "squash"}, []any{"squash", "merge"}) {
		t.Error("scalar lists in another order differ")
	}
	if paramEqual([]any{"merge"}, []any{"merge", "squash"}) {
		t.Error("lists of different length are equal")
	}
	if paramEqual([]any{"merge", "merge"}, []any{"merge", "squash"}) {
		t.Error("different multisets are equal")
	}
	if paramEqual([]any{"1"}, []any{1.0}) {
		t.Error(`["1"] equals [1]`)
	}
	if paramEqual([]any{true}, []any{"true"}) {
		t.Error(`[true] equals ["true"]`)
	}
	if paramEqual([]any{nil}, []any{"<nil>"}) {
		t.Error(`[null] equals ["<nil>"]`)
	}
	if paramEqual([]any{map[string]any{"a": 1.0}}, []any{map[string]any{"a": 2.0}}) {
		t.Error("different objects are equal")
	}
}

func TestRulesetCheck(t *testing.T) {
	want := readTestFile(t, wantFixture)
	live := readTestFile(t, "testdata/ruleset/live.json")
	history := readTestFile(t, "testdata/ruleset/history.json")

	if v := rulesetDoc(t, want)["version_id"]; v != float64(61174415) {
		t.Fatalf("want fixture: version_id = %v, want 61174415", v)
	}
	withoutBypass := func() []byte {
		m := rulesetDoc(t, live)
		delete(m, "bypass_actors")
		return encodeDoc(t, m)
	}()
	withBypass := func() []byte {
		m := rulesetDoc(t, live)
		m["bypass_actors"] = []any{map[string]any{"actor_id": 5, "actor_type": "RepositoryRole", "bypass_mode": "always"}}
		return encodeDoc(t, m)
	}()
	newer := historyNewer(t, history)
	withoutRecorded := func() []byte {
		var h []any
		if err := json.Unmarshal(history, &h); err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(h[1:])
		if err != nil {
			t.Fatal(err)
		}
		return b
	}()
	unversionedWant := unversioned(t, want)
	// historyWith decodes the history fixture, lets f change it and encodes it.
	historyWith := func(f func(h []any) []any) []byte {
		var h []any
		if err := json.Unmarshal(history, &h); err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(f(h))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	entry := func(id float64, at string) map[string]any {
		return map[string]any{"version_id": id, "updated_at": at, "actor": map[string]any{"id": 42, "type": "Integration"}}
	}
	// The recorded version first, a newer one after it: order alone would
	// hide the newer version.
	newerAfterRecorded := historyWith(func(h []any) []any {
		return append([]any{h[0], entry(61200000, "2026-12-06T09:00:00.000+01:00")}, h[1:]...)
	})
	idsNotDecreasing := historyWith(func(h []any) []any {
		h[1].(map[string]any)["version_id"] = float64(61174416)
		return h
	})
	timesNotDecreasing := historyWith(func(h []any) []any {
		h[1].(map[string]any)["updated_at"] = "2026-12-06T00:00:00.000+01:00"
		return h
	})
	badTime := historyWith(func(h []any) []any {
		h[2].(map[string]any)["updated_at"] = "yesterday"
		return h
	})
	gotUpdated := func(at any) []byte {
		m := rulesetDoc(t, live)
		if at == nil {
			delete(m, "updated_at")
		} else {
			m["updated_at"] = at
		}
		return encodeDoc(t, m)
	}
	const changed = "ruleset changed since version 61174415 (version 61200000 by Integration 42 at 2026-12-06T09:00:00.000+01:00)"
	const covered = "bypass_actors not readable with this token; covered by the version check"

	tests := []struct {
		name    string
		want    []byte
		got     []byte
		history []byte
		diffs   []string
		notes   []string
		err     bool
	}{
		{name: "history at the recorded version", want: want, got: live, history: history},
		{name: "newer version", want: want, got: live, history: newer, diffs: []string{changed}},
		{name: "recorded version missing", want: want, got: live, history: withoutRecorded, err: true},
		{name: "empty history", want: want, got: live, history: []byte("[]"), err: true},
		{name: "invalid history", want: want, got: live, history: []byte("{"), err: true},
		{name: "history object", want: want, got: live, history: []byte(`{"version_id":61174415}`), err: true},
		{name: "history entry without version", want: want, got: live, history: []byte(`[{"updated_at":"x"}]`), err: true},
		{name: "history required with version_id", want: want, got: live, err: true},
		{name: "newer version after the recorded one", want: want, got: live, history: newerAfterRecorded, err: true},
		{name: "version ids not decreasing", want: want, got: live, history: idsNotDecreasing, err: true},
		{name: "times not decreasing", want: want, got: live, history: timesNotDecreasing, err: true},
		{name: "invalid time in history", want: want, got: live, history: badTime, err: true},
		{name: "ruleset updated after the recorded version", want: want, got: gotUpdated("2026-12-05T01:44:15.000+01:00"), history: history,
			diffs: []string{"ruleset updated at 2026-12-05T01:44:15.000+01:00 after recorded version 61174415"}},
		{name: "ruleset updated within the tolerance", want: want, got: gotUpdated("2026-12-05T01:44:14.300+01:00"), history: history},
		{name: "ruleset updated_at missing", want: want, got: gotUpdated(nil), history: history,
			diffs: []string{"ruleset updated_at missing or invalid"}},
		{name: "ruleset updated after the recorded version, bypass not readable", want: want, got: func() []byte {
			m := rulesetDoc(t, live)
			m["updated_at"] = "2026-12-05T02:00:00+01:00"
			delete(m, "bypass_actors")
			return encodeDoc(t, m)
		}(), history: history, diffs: []string{"bypass_actors missing", "ruleset updated at 2026-12-05T02:00:00+01:00 after recorded version 61174415"}},
		{name: "history without recorded version_id", want: unversionedWant, got: live, history: history, err: true},
		{name: "no version_id and no history", want: unversionedWant, got: live},
		{name: "bypass not readable, version check ok", want: want, got: withoutBypass, history: history, notes: []string{covered}},
		{name: "bypass not readable, newer version", want: want, got: withoutBypass, history: newer, diffs: []string{"bypass_actors missing", changed}},
		{name: "bypass not readable, no history", want: unversionedWant, got: withoutBypass, diffs: []string{"bypass_actors missing"}},
		{name: "bypass actor added", want: want, got: withBypass, history: history, diffs: []string{"bypass_actors differ"}},
		{name: "bypass null", want: want, got: func() []byte {
			m := rulesetDoc(t, live)
			m["bypass_actors"] = nil
			return encodeDoc(t, m)
		}(), history: history, diffs: []string{"bypass_actors missing"}},
	}
	t.Run("got is not a ruleset", func(t *testing.T) {
		diffs, notes, err := RulesetCheck(want, []byte(`{"message":"Not Found","status":"404"}`), history)
		if err != nil {
			t.Fatal(err)
		}
		if len(notes) != 0 || !slices.Contains(diffs, "bypass_actors missing") {
			t.Errorf("differences %q, notes %q", diffs, notes)
		}
	})
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			diffs, notes, err := RulesetCheck(tt.want, tt.got, tt.history)
			if tt.err {
				if err == nil {
					t.Errorf("no error, differences %q, notes %q", diffs, notes)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(diffs, tt.diffs) {
				t.Errorf("differences = %q, want %q", diffs, tt.diffs)
			}
			if !slices.Equal(notes, tt.notes) {
				t.Errorf("notes = %q, want %q", notes, tt.notes)
			}
		})
	}
}

// withUpdatedAt returns the ruleset fixture want with updated_at set to at,
// the updated_at of the live fixture unless the test changes it.
func withUpdatedAt(t *testing.T, want []byte, at string) []byte {
	t.Helper()
	m := rulesetDoc(t, want)
	m["updated_at"] = at
	return encodeDoc(t, m)
}

// liveUpdatedAt is the updated_at of testdata/ruleset/live.json.
const liveUpdatedAt = "2026-12-05T01:44:13.197+01:00"

func TestRulesetUpdatedAt(t *testing.T) {
	want := readTestFile(t, wantFixture)
	live := readTestFile(t, "testdata/ruleset/live.json")
	history := readTestFile(t, "testdata/ruleset/history.json")
	if at := rulesetDoc(t, live)["updated_at"]; at != liveUpdatedAt {
		t.Fatalf("live fixture: updated_at = %v, want %s", at, liveUpdatedAt)
	}
	recorded := withUpdatedAt(t, want, liveUpdatedAt)
	gotWith := func(f func(m map[string]any)) []byte {
		m := rulesetDoc(t, live)
		f(m)
		return encodeDoc(t, m)
	}
	gotAt := func(at any) []byte {
		return gotWith(func(m map[string]any) {
			if at == nil {
				delete(m, "updated_at")
			} else {
				m["updated_at"] = at
			}
		})
	}
	withoutBypass := gotWith(func(m map[string]any) { delete(m, "bypass_actors") })
	const later = "2026-12-05T01:44:13.198+01:00"
	const earlier = "2026-12-04T10:00:00+01:00"
	const missing = "ruleset updated_at missing or invalid"
	updated := func(at string) string {
		return "ruleset updated_at " + at + " differs from the recorded " + liveUpdatedAt
	}
	const covered = "bypass_actors not readable with this token; covered by the updated_at check"

	tests := []struct {
		name    string
		want    []byte
		got     []byte
		history []byte
		diffs   []string
		notes   []string
		err     bool
	}{
		{name: "equal", want: recorded, got: live},
		{name: "same instant in another zone", want: recorded, got: gotAt("2026-12-05T00:44:13.197Z")},
		{name: "later", want: recorded, got: gotAt(later), diffs: []string{updated(later)}},
		{name: "earlier", want: recorded, got: gotAt(earlier), diffs: []string{updated(earlier)}},
		{name: "missing in got", want: recorded, got: gotAt(nil), diffs: []string{missing}},
		{name: "invalid in got", want: recorded, got: gotAt("yesterday"), diffs: []string{missing}},
		{name: "not a string in got", want: recorded, got: gotAt(float64(1)), err: true},
		{name: "invalid in want", want: withUpdatedAt(t, want, "x"), got: live, err: true},
		{name: "without version_id", want: withUpdatedAt(t, unversioned(t, want), liveUpdatedAt), got: gotAt(later), diffs: []string{updated(later)}},
		{name: "with history", want: recorded, got: live, history: history},
		{name: "with history, later", want: recorded, got: gotAt("2026-12-05T01:44:15.000+01:00"), history: history, diffs: []string{
			"ruleset updated at 2026-12-05T01:44:15.000+01:00 after recorded version 61174415",
			updated("2026-12-05T01:44:15.000+01:00"),
		}},
		{name: "with history, missing in got", want: recorded, got: gotAt(nil), history: history, diffs: []string{missing}},
		{name: "with history, newer version", want: recorded, got: live, history: historyNewer(t, history), diffs: []string{
			"ruleset changed since version 61174415 (version 61200000 by Integration 42 at 2026-12-06T09:00:00.000+01:00)",
		}},
		{name: "with history, invalid history", want: recorded, got: live, history: []byte("[]"), err: true},
		{name: "bypass not readable, updated_at clean", want: recorded, got: withoutBypass, notes: []string{covered}},
		{name: "bypass not readable, both checks clean", want: recorded, got: withoutBypass, history: history,
			notes: []string{"bypass_actors not readable with this token; covered by the updated_at and version checks"}},
		{name: "bypass not readable, later", want: recorded, got: gotWith(func(m map[string]any) {
			delete(m, "bypass_actors")
			m["updated_at"] = later
		}), diffs: []string{"bypass_actors missing", updated(later)}},
		{name: "bypass not readable, newer version", want: recorded, got: withoutBypass, history: historyNewer(t, history), diffs: []string{
			"bypass_actors missing",
			"ruleset changed since version 61174415 (version 61200000 by Integration 42 at 2026-12-06T09:00:00.000+01:00)",
		}},
		{name: "bypass not readable, updated_at clean, body differs", want: recorded, got: gotWith(func(m map[string]any) {
			delete(m, "bypass_actors")
			m["enforcement"] = "evaluate"
		}), diffs: []string{"enforcement differs"}},
		{name: "bypass not readable, both checks clean, body differs", want: recorded, got: gotWith(func(m map[string]any) {
			delete(m, "bypass_actors")
			dropRule(m, "deletion")
		}), history: history, diffs: []string{"missing rule deletion"}},
		{name: "bypass null, updated_at clean", want: recorded, got: gotWith(func(m map[string]any) { m["bypass_actors"] = nil }),
			diffs: []string{"bypass_actors missing"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			diffs, notes, err := RulesetCheck(tt.want, tt.got, tt.history)
			if tt.err {
				if err == nil {
					t.Errorf("no error, differences %q, notes %q", diffs, notes)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(diffs, tt.diffs) {
				t.Errorf("differences = %q, want %q", diffs, tt.diffs)
			}
			if !slices.Equal(notes, tt.notes) {
				t.Errorf("notes = %q, want %q", notes, tt.notes)
			}
		})
	}
}

// historyNewer is the history fixture with a version newer than the
// recorded one in front.
func historyNewer(t *testing.T, history []byte) []byte {
	t.Helper()
	var h []any
	if err := json.Unmarshal(history, &h); err != nil {
		t.Fatal(err)
	}
	h = append([]any{map[string]any{
		"version_id": 61200000, "updated_at": "2026-12-06T09:00:00.000+01:00",
		"actor": map[string]any{"id": 42, "type": "Integration"},
	}}, h...)
	b, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRunRulesetUpdatedAt(t *testing.T) {
	m := rulesetDoc(t, readTestFile(t, wantFixture))
	m["updated_at"] = liveUpdatedAt
	dir := t.TempDir()
	want := filepath.Join(dir, "want.json")
	if err := os.WriteFile(want, encodeDoc(t, m), 0o600); err != nil {
		t.Fatal(err)
	}
	live := rulesetDoc(t, readTestFile(t, "testdata/ruleset/live.json"))
	write := func(name string, f func(m map[string]any)) string {
		g := rulesetDoc(t, encodeDoc(t, live))
		f(g)
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, encodeDoc(t, g), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	var out bytes.Buffer
	if err := runRuleset([]string{"-want", want, "-got", "testdata/ruleset/live.json"}, &out); err != nil {
		t.Errorf("matching without -history: %v", err)
	}
	if out.String() != "ruleset matches\n" {
		t.Errorf("matching without -history: output %q", out.String())
	}
	out.Reset()
	stripped := write("stripped.json", func(m map[string]any) { delete(m, "bypass_actors") })
	if err := runRuleset([]string{"-want", want, "-got", stripped}, &out); err != nil {
		t.Errorf("bypass not readable: %v", err)
	}
	if out.String() != "bypass_actors not readable with this token; covered by the updated_at check\nruleset matches\n" {
		t.Errorf("bypass not readable: output %q", out.String())
	}
	out.Reset()
	later := write("later.json", func(m map[string]any) { m["updated_at"] = "2026-12-05T01:44:13.198+01:00" })
	if err := runRuleset([]string{"-want", want, "-got", later}, &out); err != errGate {
		t.Errorf("later: err = %v, want errGate", err)
	}
	if out.String() != "ruleset updated_at 2026-12-05T01:44:13.198+01:00 differs from the recorded 2026-12-05T01:44:13.197+01:00\n" {
		t.Errorf("later: output %q", out.String())
	}
}

func TestRunRulesetHistory(t *testing.T) {
	want := wantFixture
	live := "testdata/ruleset/live.json"
	history := "testdata/ruleset/history.json"
	var out bytes.Buffer
	if err := runRuleset([]string{"-want", want, "-got", live, "-history", history}, &out); err != nil {
		t.Errorf("matching: %v", err)
	}
	if out.String() != "ruleset matches\n" {
		t.Errorf("matching: output %q", out.String())
	}

	m := rulesetDoc(t, readTestFile(t, live))
	delete(m, "bypass_actors")
	stripped := filepath.Join(t.TempDir(), "got.json")
	if err := os.WriteFile(stripped, encodeDoc(t, m), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runRuleset([]string{"-want", want, "-got", stripped, "-history", history}, &out); err != nil {
		t.Errorf("bypass not readable: %v", err)
	}
	if out.String() != "bypass_actors not readable with this token; covered by the version check\nruleset matches\n" {
		t.Errorf("bypass not readable: output %q", out.String())
	}

	out.Reset()
	if err := runRuleset([]string{"-want", want, "-got", live}, &out); err == nil || err == errGate {
		t.Errorf("missing -history: err = %v", err)
	}
	if err := runRuleset([]string{"-want", want, "-got", live, "-history", "nonexistent.json"}, &out); err == nil || err == errGate {
		t.Errorf("unreadable history: err = %v", err)
	}
	empty := filepath.Join(t.TempDir(), "history.json")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runRuleset([]string{"-want", want, "-got", live, "-history", empty}, &out); err == nil || err == errGate {
		t.Errorf("empty history file: err = %v", err)
	}
	if out.Len() != 0 {
		t.Errorf("errors: output %q", out.String())
	}
}
