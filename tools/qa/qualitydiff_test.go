package main

import (
	"slices"
	"strings"
	"testing"
)

func TestQualityDiff(t *testing.T) {
	const (
		cov = ".github/quality/coverage.txt"
		mut = ".github/quality/mutation.txt"
		ben = ".github/quality/bench.txt"
		dif = ".github/quality/differential.txt"
		imp = ".github/quality/imports.txt"
		skp = ".github/quality/skips.txt"
	)
	tests := []struct {
		name         string
		path         string
		base, head   string
		nilBase      bool
		nilHead      bool
		wantReasons  []string
		wantDetails  []string
		wantNeedAuth []bool
	}{
		{name: "identical", path: mut, base: "codec 82 70\n", head: "codec 82 70\n"},
		{name: "floor raised", path: mut, base: "codec 82 70\n", head: "codec 83 70\n",
			wantReasons: []string{"floor_raised"}, wantDetails: []string{"codec efficacy 82 -> 83"}, wantNeedAuth: []bool{false}},
		{name: "floor lowered", path: mut, base: "codec 82 70\n", head: "codec 81 70\n",
			wantReasons: []string{"floor_lowered"}, wantDetails: []string{"codec efficacy 82 -> 81"}, wantNeedAuth: []bool{true}},
		{name: "one up one down", path: mut, base: "codec 82 70\n", head: "codec 83 69\n",
			wantReasons:  []string{"floor_raised", "floor_lowered"},
			wantDetails:  []string{"codec efficacy 82 -> 83", "codec mutant-coverage 70 -> 69"},
			wantNeedAuth: []bool{false, true}},
		{name: "package removed", path: mut, base: "codec 82 70\ncrs 85 92\n", head: "crs 85 92\n",
			wantReasons: []string{"package_removed"}, wantDetails: []string{"codec"}, wantNeedAuth: []bool{true}},
		{name: "package added", path: mut, base: "codec 82 70\n", head: "codec 82 70\nnewpkg 60 60\n",
			wantReasons: []string{"package_added"}, wantDetails: []string{"newpkg"}, wantNeedAuth: []bool{true}},
		{name: "coverage package added", path: cov, base: "lerc 96.7\n", head: "lerc 96.7\nnewpkg 10\n",
			wantReasons: []string{"package_added"}, wantDetails: []string{"newpkg"}, wantNeedAuth: []bool{true}},
		{name: "coverage raised", path: cov, base: "lerc 96.7\n", head: "lerc 96.8\n",
			wantReasons: []string{"floor_raised"}, wantDetails: []string{"lerc coverage 96.7 -> 96.8"}, wantNeedAuth: []bool{false}},
		{name: "coverage lowered", path: cov, base: "lerc 96.7\n", head: "lerc 96.6\n",
			wantReasons: []string{"floor_lowered"}, wantDetails: []string{"lerc coverage 96.7 -> 96.6"}, wantNeedAuth: []bool{true}},
		{name: "path is cleaned", path: "./.github/quality/../quality/coverage.txt", base: "lerc 96.7\n", head: "lerc 96.6\n",
			wantReasons: []string{"floor_lowered"}, wantDetails: []string{"lerc coverage 96.7 -> 96.6"}, wantNeedAuth: []bool{true}},
		{name: "bytes tolerance widened", path: ben, base: "bytes-tolerance-pct 1\n", head: "bytes-tolerance-pct 2\n",
			wantReasons: []string{"tolerance_widened"}, wantDetails: []string{"bytes-tolerance-pct 1 -> 2"}, wantNeedAuth: []bool{true}},
		{name: "time tolerance widened", path: ben, base: "time-tolerance-pct 12\n", head: "time-tolerance-pct 15\n",
			wantReasons: []string{"tolerance_widened"}, wantDetails: []string{"time-tolerance-pct 12 -> 15"}, wantNeedAuth: []bool{true}},
		{name: "tolerance narrowed", path: ben, base: "bytes-tolerance-pct 2\n", head: "bytes-tolerance-pct 1\n",
			wantReasons: []string{"tolerance_narrowed"}, wantDetails: []string{"bytes-tolerance-pct 2 -> 1"}, wantNeedAuth: []bool{false}},
		{name: "exclusion added", path: ben, base: "exclude a\n", head: "exclude a\nexclude b\n",
			wantReasons: []string{"exclusion_added"}, wantDetails: []string{"b"}, wantNeedAuth: []bool{true}},
		{name: "exclusion removed", path: ben, base: "exclude a\nexclude b\n", head: "exclude a\n",
			wantReasons: []string{"exclusion_removed"}, wantDetails: []string{"b"}, wantNeedAuth: []bool{false}},
		{name: "time blocking disabled", path: ben, base: "time-blocking true\n", head: "time-blocking false\n",
			wantReasons: []string{"time_blocking_disabled"}, wantDetails: []string{"time-blocking true -> false"}, wantNeedAuth: []bool{true}},
		{name: "time blocking enabled", path: ben, base: "time-blocking false\n", head: "time-blocking true\n",
			wantReasons: []string{"time_blocking_enabled"}, wantDetails: []string{"time-blocking false -> true"}, wantNeedAuth: []bool{false}},
		{name: "time method changed", path: ben, base: "time-method tolerance\n", head: "time-method mann-whitney\ntime-alpha 0.05\ntime-min-rounds 10\n",
			wantReasons:  []string{"time_method_changed", "tolerance_narrowed", "tolerance_narrowed"},
			wantDetails:  []string{"time-method tolerance -> mann-whitney", "time-alpha 0 -> 0.05", "time-min-rounds 0 -> 10"},
			wantNeedAuth: []bool{true, false, false}},
		{name: "time method default", path: ben, base: "time-blocking true\n", head: "time-method tolerance\ntime-blocking true\n",
			wantReasons: []string{"comment_only"}, wantDetails: []string{""}, wantNeedAuth: []bool{false}},
		{name: "time alpha lowered", path: ben, base: mwBench("0.05", "5", "10"), head: mwBench("0.01", "5", "10"),
			wantReasons: []string{"tolerance_widened"}, wantDetails: []string{"time-alpha 0.05 -> 0.01"}, wantNeedAuth: []bool{true}},
		{name: "time alpha raised", path: ben, base: mwBench("0.01", "5", "10"), head: mwBench("0.05", "5", "10"),
			wantReasons: []string{"tolerance_narrowed"}, wantDetails: []string{"time-alpha 0.01 -> 0.05"}, wantNeedAuth: []bool{false}},
		{name: "time min effect widened", path: ben, base: mwBench("0.05", "5", "10"), head: mwBench("0.05", "8", "10"),
			wantReasons: []string{"tolerance_widened"}, wantDetails: []string{"time-min-effect-pct 5 -> 8"}, wantNeedAuth: []bool{true}},
		{name: "time min rounds lowered", path: ben, base: mwBench("0.05", "5", "10"), head: mwBench("0.05", "5", "5"),
			wantReasons: []string{"tolerance_widened"}, wantDetails: []string{"time-min-rounds 10 -> 5"}, wantNeedAuth: []bool{true}},
		{name: "comment only", path: mut, base: "# a\ncodec 82 70\n", head: "# b\ncodec 82 70\n",
			wantReasons: []string{"comment_only"}, wantDetails: []string{""}, wantNeedAuth: []bool{false}},
		{name: "comment only bench", path: ben, base: "# a\nexclude x\n", head: "exclude x\n",
			wantReasons: []string{"comment_only"}, wantDetails: []string{""}, wantNeedAuth: []bool{false}},
		{name: "file added", path: ben, nilBase: true, head: "exclude x\n",
			wantReasons: []string{"file_added"}, wantDetails: []string{ben}, wantNeedAuth: []bool{false}},
		{name: "file removed", path: cov, base: "lerc 96.7\n", nilHead: true,
			wantReasons: []string{"file_removed"}, wantDetails: []string{cov}, wantNeedAuth: []bool{true}},
		{name: "differential_tolerance_widened", path: dif, base: "tolerance crs projected_m 0.001 # a\n", head: "tolerance crs projected_m 0.002 # a\n",
			wantReasons: []string{"tolerance_widened"}, wantDetails: []string{"crs projected_m 0.001 -> 0.002"}, wantNeedAuth: []bool{true}},
		{name: "differential_tolerance_tightened", path: dif, base: "tolerance crs projected_m 0.002 # a\n", head: "tolerance crs projected_m 0.001 # a\n",
			wantReasons: []string{"tolerance_narrowed"}, wantDetails: []string{"crs projected_m 0.002 -> 0.001"}, wantNeedAuth: []bool{false}},
		{name: "differential_tolerance_removed", path: dif, base: "tolerance crs projected_m 0.001 # a\ntolerance lerc max_error 0 # b\n", head: "tolerance lerc max_error 0 # b\n",
			wantReasons: []string{"tolerance_removed"}, wantDetails: []string{"crs projected_m 0.001"}, wantNeedAuth: []bool{false}},
		{name: "differential_tolerance_added", path: dif, base: "tolerance lerc max_error 0 # b\n", head: "tolerance jpeg max_sample_delta 1 # a\ntolerance lerc max_error 0 # b\n",
			wantReasons: []string{"tolerance_added"}, wantDetails: []string{"jpeg max_sample_delta 1"}, wantNeedAuth: []bool{true}},
		{name: "differential_unreferenced_added", path: dif, base: "unreferenced a/testdata/x sha256:0000000000000000000000000000000000000000000000000000000000000000 # a\n", head: "unreferenced a/testdata/x sha256:0000000000000000000000000000000000000000000000000000000000000000 # a\nunreferenced lerc/testdata/gdal/b.tif sha256:1111111111111111111111111111111111111111111111111111111111111111 # b\n",
			wantReasons: []string{"exclusion_added"}, wantDetails: []string{"lerc/testdata/gdal/b.tif sha256:1111111111111111111111111111111111111111111111111111111111111111"}, wantNeedAuth: []bool{true}},
		{name: "differential_unreferenced_hash_changed", path: dif, base: "unreferenced a/testdata/x sha256:0000000000000000000000000000000000000000000000000000000000000000 # a\n", head: "unreferenced a/testdata/x sha256:1111111111111111111111111111111111111111111111111111111111111111 # a\n",
			wantReasons: []string{"exclusion_added"}, wantDetails: []string{"a/testdata/x sha256:1111111111111111111111111111111111111111111111111111111111111111"}, wantNeedAuth: []bool{true}},
		{name: "differential_unreferenced_removed", path: dif, base: "unreferenced a/testdata/x sha256:0000000000000000000000000000000000000000000000000000000000000000 # a\nunreferenced b/testdata/y sha256:1111111111111111111111111111111111111111111111111111111111111111 # b\n", head: "unreferenced b/testdata/y sha256:1111111111111111111111111111111111111111111111111111111111111111 # b\n",
			wantReasons: []string{"exclusion_removed"}, wantDetails: []string{"a/testdata/x sha256:0000000000000000000000000000000000000000000000000000000000000000"}, wantNeedAuth: []bool{false}},
		{name: "differential_reason_only", path: dif, base: "tolerance crs projected_m 0.001 # a\n", head: "tolerance crs projected_m 1e-3 # a millimetre\n",
			wantReasons: []string{"comment_only"}, wantDetails: []string{""}, wantNeedAuth: []bool{false}},
		{name: "differential_file_added", path: dif, nilBase: true, head: "tolerance crs projected_m 0.001 # a\n",
			wantReasons: []string{"file_added"}, wantDetails: []string{dif}, wantNeedAuth: []bool{true}},
		{name: "differential_file_removed", path: dif, base: "tolerance crs projected_m 0.001 # a\n", nilHead: true,
			wantReasons: []string{"file_removed"}, wantDetails: []string{dif}, wantNeedAuth: []bool{true}},
		{name: "imports_allow_added", path: imp, base: "allow . -> crs # a\n", head: "allow . -> crs # a\nallow crs -> lerc # b\n",
			wantReasons: []string{"rule_relaxed"}, wantDetails: []string{"allow crs -> lerc"}, wantNeedAuth: []bool{true}},
		{name: "imports_allow_removed", path: imp, base: "allow . -> crs # a\nallow crs -> lerc # b\n", head: "allow . -> crs # a\n",
			wantReasons: []string{"rule_tightened"}, wantDetails: []string{"allow crs -> lerc"}, wantNeedAuth: []bool{false}},
		{name: "imports_deny_removed", path: imp, base: "deny-import ** unsafe # a\ndeny-import ** C # b\n", head: "deny-import ** C # b\n",
			wantReasons: []string{"rule_relaxed"}, wantDetails: []string{"deny-import ** unsafe"}, wantNeedAuth: []bool{true}},
		{name: "imports_deny_added", path: imp, base: "deny-import ** C # b\n", head: "deny-import ** C # b\ndeny-import ** unsafe # a\n",
			wantReasons: []string{"rule_tightened"}, wantDetails: []string{"deny-import ** unsafe"}, wantNeedAuth: []bool{false}},
		{name: "imports_except_added", path: imp, base: "deny-import ** os/exec except cmd/** # a\n", head: "deny-import ** os/exec except cmd/** tile # a\n",
			wantReasons:  []string{"rule_relaxed", "rule_tightened"},
			wantDetails:  []string{"deny-import ** os/exec except cmd/**", "deny-import ** os/exec except cmd/** tile"},
			wantNeedAuth: []bool{true, false}},
		{name: "imports_except_order", path: imp, base: "deny-import ** os/exec except cmd/** examples/** # a\n", head: "deny-import ** os/exec except examples/** cmd/** # a\n",
			wantReasons: []string{"comment_only"}, wantDetails: []string{""}, wantNeedAuth: []bool{false}},
		{name: "imports_deny_cgo_removed", path: imp, base: "deny-cgo # a\nallow . -> crs # b\n", head: "allow . -> crs # b\n",
			wantReasons: []string{"rule_relaxed"}, wantDetails: []string{"deny-cgo"}, wantNeedAuth: []bool{true}},
		{name: "imports_deny_cgo_added", path: imp, base: "allow . -> crs # b\n", head: "deny-cgo # a\nallow . -> crs # b\n",
			wantReasons: []string{"rule_tightened"}, wantDetails: []string{"deny-cgo"}, wantNeedAuth: []bool{false}},
		{name: "imports_deny_native_removed", path: imp, base: "deny-native # a\nallow . -> crs # b\n", head: "allow . -> crs # b\n",
			wantReasons: []string{"rule_relaxed"}, wantDetails: []string{"deny-native"}, wantNeedAuth: []bool{true}},
		{name: "imports_deny_native_added", path: imp, base: "allow . -> crs # b\n", head: "deny-native # a\nallow . -> crs # b\n",
			wantReasons: []string{"rule_tightened"}, wantDetails: []string{"deny-native"}, wantNeedAuth: []bool{false}},
		{name: "imports_reason_only", path: imp, base: "allow . -> crs # a\n", head: "allow  .  ->  crs # a reason\n",
			wantReasons: []string{"comment_only"}, wantDetails: []string{""}, wantNeedAuth: []bool{false}},
		{name: "imports_reordered", path: imp, base: "allow . -> crs # a\nallow . -> codec # b\n", head: "allow . -> codec # b\nallow . -> crs # a\n",
			wantReasons: []string{"comment_only"}, wantDetails: []string{""}, wantNeedAuth: []bool{false}},
		{name: "imports_file_added", path: imp, nilBase: true, head: "allow . -> crs # a\n",
			wantReasons: []string{"file_added"}, wantDetails: []string{imp}, wantNeedAuth: []bool{true}},
		{name: "imports_file_removed", path: imp, base: "allow . -> crs # a\n", nilHead: true,
			wantReasons: []string{"file_removed"}, wantDetails: []string{imp}, wantNeedAuth: []bool{true}},
		{name: "skips_added", path: skp, base: "lerc TestBitFlips # a\n", head: "lerc TestBitFlips # a\n. TestExternalCorpus # b\n",
			wantReasons: []string{"exclusion_added"}, wantDetails: []string{". TestExternalCorpus"}, wantNeedAuth: []bool{true}},
		{name: "skips_removed", path: skp, base: "lerc TestBitFlips # a\n. TestExternalCorpus # b\n", head: "lerc TestBitFlips # a\n",
			wantReasons: []string{"exclusion_removed"}, wantDetails: []string{". TestExternalCorpus"}, wantNeedAuth: []bool{false}},
		{name: "skips_changed", path: skp, base: "lerc TestBitFlips # a\n", head: "lerc TestBitFlips/x # a\n",
			wantReasons: []string{"exclusion_added", "exclusion_removed"}, wantDetails: []string{"lerc TestBitFlips/x", "lerc TestBitFlips"}, wantNeedAuth: []bool{true, false}},
		{name: "skips_reason_only", path: skp, base: "lerc TestBitFlips # a\n. TestA # b\n", head: ". TestA  # b\nlerc  TestBitFlips # slow in short mode\n",
			wantReasons: []string{"comment_only"}, wantDetails: []string{""}, wantNeedAuth: []bool{false}},
		{name: "skips_file_added", path: skp, nilBase: true, head: "lerc TestBitFlips # a\n",
			wantReasons: []string{"file_added"}, wantDetails: []string{skp}, wantNeedAuth: []bool{true}},
		{name: "skips_file_removed", path: skp, base: "lerc TestBitFlips # a\n", nilHead: true,
			wantReasons: []string{"file_removed"}, wantDetails: []string{skp}, wantNeedAuth: []bool{true}},
		{name: "order by package then column", path: mut, base: "b 50 50\na 50 50\n", head: "b 49 49\na 49 49\n",
			wantReasons:  []string{"floor_lowered", "floor_lowered", "floor_lowered", "floor_lowered"},
			wantDetails:  []string{"a efficacy 50 -> 49", "a mutant-coverage 50 -> 49", "b efficacy 50 -> 49", "b mutant-coverage 50 -> 49"},
			wantNeedAuth: []bool{true, true, true, true}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var base, head []byte
			if !tc.nilBase {
				base = []byte(tc.base)
			}
			if !tc.nilHead {
				head = []byte(tc.head)
			}
			got, err := QualityDiff(tc.path, base, head)
			if err != nil {
				t.Fatal(err)
			}
			var reasons, details []string
			var auth []bool
			for _, f := range got {
				if f.Kind != "quality" || !strings.HasPrefix(f.Path, ".github/quality/") {
					t.Errorf("finding %+v: want kind quality and a cleaned path", f)
				}
				reasons = append(reasons, f.Reason)
				details = append(details, f.Detail)
				auth = append(auth, f.NeedsAuth)
			}
			if !slices.Equal(reasons, tc.wantReasons) || !slices.Equal(details, tc.wantDetails) || !slices.Equal(auth, tc.wantNeedAuth) {
				t.Errorf("got reasons %v details %q auth %v\nwant reasons %v details %q auth %v",
					reasons, details, auth, tc.wantReasons, tc.wantDetails, tc.wantNeedAuth)
			}
		})
	}
}

// mwBench returns a bench.txt with the significance test and the given
// time-alpha, time-min-effect-pct and time-min-rounds.
func mwBench(alpha, effect, rounds string) string {
	return "time-method mann-whitney\ntime-alpha " + alpha + "\ntime-min-effect-pct " + effect + "\ntime-min-rounds " + rounds + "\n"
}

// TestQualityDiffDifferentialAddedInvalid checks that an added
// differential.txt is parsed: an unparseable file is an error, not a
// finding.
func TestQualityDiffDifferentialAddedInvalid(t *testing.T) {
	if got, err := QualityDiff(".github/quality/differential.txt", nil, []byte("bogus\n")); err == nil {
		t.Errorf("got %+v, want an error", got)
	}
}

// TestQualityDiffImportsAddedInvalid checks that an added imports.txt is
// parsed: an unparseable file is an error, not a finding.
func TestQualityDiffImportsAddedInvalid(t *testing.T) {
	if got, err := QualityDiff(".github/quality/imports.txt", nil, []byte("allow . -> crs\n")); err == nil {
		t.Errorf("got %+v, want an error", got)
	}
}

// TestQualityDiffSkipsAddedInvalid checks that an added skips.txt is
// parsed: an unparseable file is an error, not a finding.
func TestQualityDiffSkipsAddedInvalid(t *testing.T) {
	if got, err := QualityDiff(".github/quality/skips.txt", nil, []byte("lerc TestBitFlips\n")); err == nil {
		t.Errorf("got %+v, want an error", got)
	}
}

func TestQualityDiffErrors(t *testing.T) {
	tests := []struct {
		name, path, base, head string
	}{
		{"unparseable_head", ".github/quality/mutation.txt", "codec 75.0 70\n", "codec 75,0 70\n"},
		{"unparseable_base", ".github/quality/coverage.txt", "lerc x\n", "lerc 90\n"},
		{"bench unknown key", ".github/quality/bench.txt", "exclude a\n", "bogus 1\n"},
		{"differential unparseable head", ".github/quality/differential.txt", "tolerance crs projected_m 1 # a\n", "tolerance crs projected_m x # a\n"},
		{"differential glob", ".github/quality/differential.txt", "tolerance crs projected_m 1 # a\n", "unreferenced lerc/testdata/gdal/** sha256:0000000000000000000000000000000000000000000000000000000000000000 # a\n"},
		{"differential unknown key", ".github/quality/differential.txt", "tolerance crs projected_m 1 # a\n", "exclude a # a\n"},
		{"differential unparseable base", ".github/quality/differential.txt", "tolerance crs projected_m 1\n", "tolerance crs projected_m 1 # a\n"},
		{"imports unparseable head", ".github/quality/imports.txt", "allow . -> crs # a\n", "allow . crs # a\n"},
		{"imports unparseable base", ".github/quality/imports.txt", "allow . -> crs\n", "allow . -> crs # a\n"},
		{"imports unknown key", ".github/quality/imports.txt", "allow . -> crs # a\n", "allow-all # a\n"},
		{"skips unparseable head", ".github/quality/skips.txt", "lerc TestBitFlips # a\n", "lerc TestBitFlips\n"},
		{"skips unparseable base", ".github/quality/skips.txt", "lerc TestBit* # a\n", "lerc TestBitFlips # a\n"},
		{"unknown path", "README.md", "a\n", "b\n"},
		{"quality dir other file", ".github/quality/other.txt", "a 1\n", "a 2\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := QualityDiff(tc.path, []byte(tc.base), []byte(tc.head)); err == nil {
				t.Errorf("got %+v, want an error", got)
			}
		})
	}
}
