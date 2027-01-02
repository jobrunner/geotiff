package main

import (
	"bytes"
	"fmt"
	"maps"
	"math"
	"path"
	"slices"
	"strconv"
)

// Finding is one classified change of a policy-relevant file. Kind names
// the class of file, Reason the change, and NeedsAuth whether the change
// weakens a gate and therefore needs an authorization.
type Finding struct {
	Path      string `json:"path"`
	Kind      string `json:"kind"`
	Reason    string `json:"reason"`
	Detail    string `json:"detail"`
	NeedsAuth bool   `json:"needs_auth"`
}

const (
	qualityCoverage = ".github/quality/coverage.txt"
	qualityMutation = ".github/quality/mutation.txt"
	qualityBench    = ".github/quality/bench.txt"
	qualityDiff     = ".github/quality/differential.txt"
)

// QualityDiff compares the base and head content of one quality baseline
// semantically. p is the repository-relative path and selects the parser.
// A nil side means the file does not exist there: an added file yields
// file_added, a deleted one file_removed. file_added needs an
// authorization only for differential.txt, whose first version brings the
// tolerances and the unreferenced fixtures, for imports.txt, whose first
// version brings the allowed imports, and for skips.txt, whose first
// version brings the permitted skips; these files are parsed when they
// are added. Content that differs only in comments yields one
// comment_only; identical content yields nothing.
func QualityDiff(p string, base, head []byte) ([]Finding, error) {
	p = path.Clean(p)
	var cols []string
	switch p {
	case qualityCoverage:
		cols = []string{"coverage"}
	case qualityMutation:
		cols = []string{"efficacy", "mutant-coverage"}
	case qualityBench, qualityDiff, qualityImports, qualitySkips:
	default:
		return nil, fmt.Errorf("%s is not a quality baseline", p)
	}
	f := func(reason, detail string, auth bool) Finding {
		return Finding{Path: p, Kind: "quality", Reason: reason, Detail: detail, NeedsAuth: auth}
	}
	switch {
	case base == nil && head == nil:
		return nil, nil
	case base == nil && p == qualityDiff:
		if _, err := parseDifferentialConfig("head "+p, bytes.NewReader(head)); err != nil {
			return nil, err
		}
		return []Finding{f("file_added", p, true)}, nil
	case base == nil && p == qualityImports:
		if _, err := parseImportRules("head "+p, bytes.NewReader(head)); err != nil {
			return nil, err
		}
		return []Finding{f("file_added", p, true)}, nil
	case base == nil && p == qualitySkips:
		if _, err := parseSkipRules("head "+p, bytes.NewReader(head)); err != nil {
			return nil, err
		}
		return []Finding{f("file_added", p, true)}, nil
	case base == nil:
		return []Finding{f("file_added", p, false)}, nil
	case head == nil:
		return []Finding{f("file_removed", p, true)}, nil
	}
	var out []Finding
	var err error
	switch p {
	case qualityBench:
		out, err = diffBenchConfig(p, base, head, f)
	case qualityDiff:
		out, err = diffDifferentialConfig(p, base, head, f)
	case qualityImports:
		out, err = diffImportRules(p, base, head, f)
	case qualitySkips:
		out, err = diffSkipRules(p, base, head, f)
	default:
		out, err = diffBaseline(p, cols, base, head, f)
	}
	if err != nil {
		return nil, err
	}
	if len(out) == 0 && !bytes.Equal(base, head) {
		out = append(out, f("comment_only", "", false))
	}
	return out, nil
}

func diffBaseline(p string, cols []string, base, head []byte, f func(reason, detail string, auth bool) Finding) ([]Finding, error) {
	_, be, err := parseBaseline("base "+p, bytes.NewReader(base))
	if err != nil {
		return nil, err
	}
	_, he, err := parseBaseline("head "+p, bytes.NewReader(head))
	if err != nil {
		return nil, err
	}
	bm, hm := map[string][]float64{}, map[string][]float64{}
	for _, e := range be {
		bm[e.Pkg] = e.Values
	}
	for _, e := range he {
		hm[e.Pkg] = e.Values
	}
	pkgs := slices.Sorted(maps.Keys(bm))
	for k := range hm {
		if _, ok := bm[k]; !ok {
			pkgs = append(pkgs, k)
		}
	}
	slices.Sort(pkgs)
	var out []Finding
	for _, pkg := range pkgs {
		bv, inBase := bm[pkg]
		hv, inHead := hm[pkg]
		switch {
		case !inHead:
			out = append(out, f("package_removed", pkg, true))
			continue
		case !inBase:
			out = append(out, f("package_added", pkg, true))
			continue
		}
		if len(bv) != len(hv) {
			return nil, fmt.Errorf("%s: package %s has %d values in base and %d in head", p, pkg, len(bv), len(hv))
		}
		for i := range bv {
			col := strconv.Itoa(i + 1)
			if i < len(cols) {
				col = cols[i]
			}
			detail := fmt.Sprintf("%s %s %g -> %g", pkg, col, bv[i], hv[i])
			switch {
			case hv[i] < bv[i]:
				out = append(out, f("floor_lowered", detail, true))
			case hv[i] > bv[i]:
				out = append(out, f("floor_raised", detail, false))
			}
		}
	}
	return out, nil
}

func diffBenchConfig(p string, base, head []byte, f func(reason, detail string, auth bool) Finding) ([]Finding, error) {
	bc, err := parseBenchConfig("base "+p, bytes.NewReader(base))
	if err != nil {
		return nil, err
	}
	hc, err := parseBenchConfig("head "+p, bytes.NewReader(head))
	if err != nil {
		return nil, err
	}
	var out []Finding
	// tol compares b and h, where a larger value is the wider gate; keys
	// whose smaller value is the wider gate pass negated values.
	tol := func(key string, b, h float64) {
		detail := fmt.Sprintf("%s %g -> %g", key, math.Abs(b), math.Abs(h))
		switch {
		case h > b:
			out = append(out, f("tolerance_widened", detail, true))
		case h < b:
			out = append(out, f("tolerance_narrowed", detail, false))
		}
	}
	tol("bytes-tolerance-pct", bc.BytesTolerancePct, hc.BytesTolerancePct)
	tol("time-tolerance-pct", bc.TimeTolerancePct, hc.TimeTolerancePct)
	// A switch of the time method changes what the gate measures; neither
	// direction is plainly stricter, so both need an authorization.
	if bm, hm := timeMethod(bc), timeMethod(hc); bm != hm {
		out = append(out, f("time_method_changed", fmt.Sprintf("time-method %s -> %s", bm, hm), true))
	}
	// A smaller time-alpha or time-min-rounds makes the significance test
	// fail less often or accept fewer rounds: both widen the gate.
	tol("time-alpha", -bc.TimeAlpha, -hc.TimeAlpha)
	tol("time-min-effect-pct", bc.TimeMinEffectPct, hc.TimeMinEffectPct)
	tol("time-min-rounds", -float64(bc.TimeMinRounds), -float64(hc.TimeMinRounds))
	switch {
	case bc.TimeBlocking && !hc.TimeBlocking:
		out = append(out, f("time_blocking_disabled", "time-blocking true -> false", true))
	case !bc.TimeBlocking && hc.TimeBlocking:
		out = append(out, f("time_blocking_enabled", "time-blocking false -> true", false))
	}
	for _, x := range slices.Compact(slices.Sorted(slices.Values(hc.Exclude))) {
		if !slices.Contains(bc.Exclude, x) {
			out = append(out, f("exclusion_added", x, true))
		}
	}
	for _, x := range slices.Compact(slices.Sorted(slices.Values(bc.Exclude))) {
		if !slices.Contains(hc.Exclude, x) {
			out = append(out, f("exclusion_removed", x, false))
		}
	}
	return out, nil
}

// diffDifferentialConfig compares two versions of differential.txt. A
// larger or new tolerance widens the gate, as does a new unreferenced
// path or a new hash for a listed path; both need an authorization. A
// smaller or removed tolerance and a removed path do not: the evaluator
// and the tests fail without a tolerance they need.
func diffDifferentialConfig(p string, base, head []byte, f func(reason, detail string, auth bool) Finding) ([]Finding, error) {
	bc, err := parseDifferentialConfig("base "+p, bytes.NewReader(base))
	if err != nil {
		return nil, err
	}
	hc, err := parseDifferentialConfig("head "+p, bytes.NewReader(head))
	if err != nil {
		return nil, err
	}
	var out []Finding
	for _, k := range unionKeys(bc.Tolerances, hc.Tolerances) {
		b, inBase := bc.Tolerances[k]
		h, inHead := hc.Tolerances[k]
		switch {
		case !inHead:
			out = append(out, f("tolerance_removed", fmt.Sprintf("%s %g", k, b), false))
		case !inBase:
			out = append(out, f("tolerance_added", fmt.Sprintf("%s %g", k, h), true))
		case h > b:
			out = append(out, f("tolerance_widened", fmt.Sprintf("%s %g -> %g", k, b, h), true))
		case h < b:
			out = append(out, f("tolerance_narrowed", fmt.Sprintf("%s %g -> %g", k, b, h), false))
		}
	}
	for _, p := range slices.Sorted(maps.Keys(hc.Unreferenced)) {
		if b, ok := bc.Unreferenced[p]; !ok || b != hc.Unreferenced[p] {
			out = append(out, f("exclusion_added", p+" sha256:"+hc.Unreferenced[p], true))
		}
	}
	for _, p := range slices.Sorted(maps.Keys(bc.Unreferenced)) {
		if _, ok := hc.Unreferenced[p]; !ok {
			out = append(out, f("exclusion_removed", p+" sha256:"+bc.Unreferenced[p], false))
		}
	}
	return out, nil
}

// diffImportRules compares two versions of imports.txt rule by rule. An
// added allow line and a removed deny-import or deny-cgo line widen the
// gate (rule_relaxed, with an authorization); the opposite narrows it
// (rule_tightened). A changed line counts as the removal of the old rule
// and the addition of the new one, so a changed deny-import line needs
// an authorization even when its new except list is shorter. Reasons and
// the order of the lines and of the except patterns do not count.
func diffImportRules(p string, base, head []byte, f func(reason, detail string, auth bool) Finding) ([]Finding, error) {
	bc, err := parseImportRules("base "+p, bytes.NewReader(base))
	if err != nil {
		return nil, err
	}
	hc, err := parseImportRules("head "+p, bytes.NewReader(head))
	if err != nil {
		return nil, err
	}
	bRelax, bTight := bc.ruleSets()
	hRelax, hTight := hc.ruleSets()
	var out []Finding
	for _, k := range unionKeys(bRelax, hRelax) {
		switch {
		case !bRelax[k]:
			out = append(out, f("rule_relaxed", k, true))
		case !hRelax[k]:
			out = append(out, f("rule_tightened", k, false))
		}
	}
	for _, k := range unionKeys(bTight, hTight) {
		switch {
		case !hTight[k]:
			out = append(out, f("rule_relaxed", k, true))
		case !bTight[k]:
			out = append(out, f("rule_tightened", k, false))
		}
	}
	return out, nil
}

// diffSkipRules compares two versions of skips.txt. A new rule permits a
// test to skip itself and needs an authorization (exclusion_added); a
// removed rule does not (exclusion_removed). A changed rule counts as the
// removal of the old one and the addition of the new one. Reasons and the
// order of the lines do not count.
func diffSkipRules(p string, base, head []byte, f func(reason, detail string, auth bool) Finding) ([]Finding, error) {
	br, err := parseSkipRules("base "+p, bytes.NewReader(base))
	if err != nil {
		return nil, err
	}
	hr, err := parseSkipRules("head "+p, bytes.NewReader(head))
	if err != nil {
		return nil, err
	}
	keys := func(rules []SkipRule) map[string]bool {
		m := map[string]bool{}
		for _, r := range rules {
			m[r.key()] = true
		}
		return m
	}
	bk, hk := keys(br), keys(hr)
	var out []Finding
	for _, k := range slices.Sorted(maps.Keys(hk)) {
		if !bk[k] {
			out = append(out, f("exclusion_added", k, true))
		}
	}
	for _, k := range slices.Sorted(maps.Keys(bk)) {
		if !hk[k] {
			out = append(out, f("exclusion_removed", k, false))
		}
	}
	return out, nil
}

// timeMethod returns the time method of c; an absent time-method key means
// tolerance.
func timeMethod(c BenchConfig) string {
	if c.TimeMethod == "" {
		return timeTolerance
	}
	return c.TimeMethod
}
