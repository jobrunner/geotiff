package main

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// skipEvents returns the go test -json events of one package run in
// which test skips itself with the message msg, followed by the package
// result. An empty msg stands for t.SkipNow, which logs nothing.
func skipEvents(pkg, test, msg string) string {
	var b strings.Builder
	w := func(action, test, output string) {
		b.WriteString(`{"Action":"` + action + `","Package":"` + pkg + `"`)
		if test != "" {
			b.WriteString(`,"Test":"` + test + `"`)
		}
		if output != "" {
			b.WriteString(`,"Output":` + jsonString(output))
		}
		b.WriteString("}\n")
	}
	w("start", "", "")
	w("run", test, "")
	w("output", test, "=== RUN   "+test+"\n")
	if msg != "" {
		w("output", test, "    x_test.go:12: "+msg+"\n")
	}
	w("output", test, "--- SKIP: "+test+" (0.00s)\n")
	w("skip", test, "")
	w("output", "", "ok  \t"+pkg+"\t0.01s\n")
	w("pass", "", "")
	return b.String()
}

func jsonString(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\t", `\t`)
	return `"` + r.Replace(s) + `"`
}

func mustSkipRules(t *testing.T, s string) []SkipRule {
	t.Helper()
	rules, err := parseSkipRules("skips.txt", strings.NewReader(s))
	if err != nil {
		t.Fatal(err)
	}
	return rules
}

func mustTestEvents(t *testing.T, s string) []TestEvent {
	t.Helper()
	ev, err := parseTestEvents(strings.NewReader(s))
	if err != nil {
		t.Fatal(err)
	}
	return ev
}

func TestEvaluateSkips(t *testing.T) {
	root, lerc := testModule, testModule+"/lerc"
	tests := []struct {
		name   string
		events string
		rules  string
		want   []SkipFinding
	}{
		{name: "no_skip", events: strings.Replace(skipEvents(root, "TestA", "x"), `"Action":"skip","Package":"`+root+`","Test"`, `"Action":"pass","Package":"`+root+`","Test"`, 1),
			rules: "", want: nil},
		{name: "listed_skip", events: skipEvents(lerc, "TestBitFlips", "slow"), rules: "lerc TestBitFlips # slow in short mode\n",
			want: []SkipFinding{{Package: "lerc", Test: "TestBitFlips", Message: "slow", Allowed: true}}},
		{name: "unlisted_skip", events: skipEvents(lerc, "TestBitFlips", "slow"), rules: "lerc TestOther # a\n",
			want: []SkipFinding{{Package: "lerc", Test: "TestBitFlips", Message: "slow"}}},
		{name: "root_package", events: skipEvents(root, "TestExternalCorpus", "gdalinfo not installed"), rules: ". TestExternalCorpus # no GDAL in CI\n",
			want: []SkipFinding{{Package: ".", Test: "TestExternalCorpus", Message: "gdalinfo not installed", Allowed: true}}},
		{name: "other_package_same_test", events: skipEvents(lerc, "TestExternalCorpus", "x"), rules: ". TestExternalCorpus # a\n",
			want: []SkipFinding{{Package: "lerc", Test: "TestExternalCorpus", Message: "x"}}},
		{name: "subtest_exact", events: skipEvents(root, "TestA/case_1", "not on 386"), rules: ". TestA # a\n",
			want: []SkipFinding{{Package: ".", Test: "TestA/case_1", Message: "not on 386"}}},
		{name: "subtest_listed", events: skipEvents(root, "TestA/case_1", "not on 386"), rules: ". TestA/case_1 # a\n",
			want: []SkipFinding{{Package: ".", Test: "TestA/case_1", Message: "not on 386", Allowed: true}}},
		{name: "skip_now", events: skipEvents(root, "TestA", ""), rules: "",
			want: []SkipFinding{{Package: ".", Test: "TestA", Message: "(no message)"}}},
		{name: "package_without_tests", events: `{"Action":"start","Package":"` + testModule + `/cmd/geotiffinfo"}` + "\n" +
			`{"Action":"output","Package":"` + testModule + `/cmd/geotiffinfo","Output":"?   \tx\t[no test files]\n"}` + "\n" +
			`{"Action":"skip","Package":"` + testModule + `/cmd/geotiffinfo"}` + "\n", rules: "", want: nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := EvaluateSkips(mustTestEvents(t, tc.events), mustSkipRules(t, tc.rules), testModule)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("got %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

// TestPlatformSkipFinding checks that a skip that only one platform takes,
// such as a test that skips itself on windows, is reported like any
// other: the rules do not know platforms, and an unlisted skip fails the
// run of that platform.
func TestPlatformSkipFinding(t *testing.T) {
	ev := skipEvents(testModule+"/source", "TestRangeReader", "not supported on windows")
	got, err := EvaluateSkips(mustTestEvents(t, ev), mustSkipRules(t, "lerc TestBitFlips # slow\n"), testModule)
	if err != nil {
		t.Fatal(err)
	}
	want := []SkipFinding{{Package: "source", Test: "TestRangeReader", Message: "not supported on windows"}}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// TestEvaluateSkipsOrder checks that the findings are sorted by package
// and test, whatever the order of the events of parallel packages.
func TestEvaluateSkipsOrder(t *testing.T) {
	ev := skipEvents(testModule+"/tile", "TestB", "b") + skipEvents(testModule+"/tile", "TestA", "a") + skipEvents(testModule, "TestC", "c")
	got, err := EvaluateSkips(mustTestEvents(t, ev), nil, testModule)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range got {
		names = append(names, f.Package+" "+f.Test)
	}
	if want := []string{". TestC", "tile TestA", "tile TestB"}; !slices.Equal(names, want) {
		t.Errorf("order %q, want %q", names, want)
	}
}

// TestEvaluateSkipsInputErrors checks the runs whose skips cannot be
// known: they are errors, never a pass.
func TestEvaluateSkipsInputErrors(t *testing.T) {
	cut := strings.TrimSuffix(skipEvents(testModule, "TestA", "x"), `{"Action":"pass","Package":"`+testModule+`"}`+"\n")
	for name, ev := range map[string]string{
		"no_events":      "",
		"no_result":      cut,
		"foreign_module": skipEvents("example.com/other", "TestA", "x"),
		"no_package":     `{"Action":"skip","Test":"TestA"}` + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := EvaluateSkips(mustTestEvents(t, ev), nil, testModule); err == nil {
				t.Errorf("got %+v, want an error", got)
			}
		})
	}
}

func TestParseTestEventsMalformed(t *testing.T) {
	for name, s := range map[string]string{
		"not_json":  "ok  \tgithub.com/jobrunner/geotiff\t0.1s\n",
		"truncated": `{"Action":"skip","Package":"x"`,
		"array":     `[]`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseTestEvents(strings.NewReader(s)); err == nil {
				t.Error("want an error")
			}
		})
	}
}

func TestParseSkipRules(t *testing.T) {
	rules := mustSkipRules(t, "# comment\n\n. TestExternalCorpus # no GDAL\nlerc TestBitFlips # slow\nexamples/pointserver TestTreeSpecies/x # data\n")
	want := []SkipRule{{Package: ".", Test: "TestExternalCorpus"}, {Package: "lerc", Test: "TestBitFlips"}, {Package: "examples/pointserver", Test: "TestTreeSpecies/x"}}
	if !slices.Equal(rules, want) {
		t.Errorf("got %+v, want %+v", rules, want)
	}
	for name, s := range map[string]string{
		"no_reason":     "lerc TestBitFlips\n",
		"empty_reason":  "lerc TestBitFlips #  \n",
		"one_field":     "lerc # a\n",
		"three_fields":  "lerc TestBitFlips extra # a\n",
		"glob_package":  "lerc/** TestBitFlips # a\n",
		"glob_test":     "lerc TestBit* # a\n",
		"unclean":       "./lerc TestBitFlips # a\n",
		"absolute":      "/lerc TestBitFlips # a\n",
		"import_path":   "github.com/jobrunner/geotiff/lerc/../x TestA # a\n",
		"not_a_test":    "lerc BitFlips # a\n",
		"benchmark":     "lerc BenchmarkDecode # a\n",
		"repeated":      "lerc TestBitFlips # a\nlerc TestBitFlips # b\n",
		"empty_subtest": "lerc TestBitFlips/ # a\n",
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := parseSkipRules("skips.txt", strings.NewReader(s)); err == nil {
				t.Errorf("got %+v, want an error", got)
			}
		})
	}
}

func TestRunSkips(t *testing.T) {
	dir := t.TempDir()
	ev := skipEvents(testModule+"/lerc", "TestBitFlips", "slow") + skipEvents(testModule, "TestExternalCorpus", "gdalinfo not installed")
	f := writeFiles(t, dir, "skips.txt", "lerc TestBitFlips # slow in short mode\n. TestGone # c\n", "events.json", ev)
	rp := filepath.Join(dir, "report.json")
	err := runSkips([]string{"-allow", f[0], "-json", f[1], "-report", rp, "-commit", testSHA})
	if !errors.Is(err, errGate) {
		t.Fatalf("error %v, want errGate", err)
	}
	r := wantReport(t, rp, "platform", statusFailed, categoryPolicy)
	want := []Item{
		{Package: ".", Name: "TestExternalCorpus", Reason: "skip_not_allowed", Expected: `a line ". TestExternalCorpus # <reason>" in skips.txt`, Actual: "gdalinfo not installed"},
		{Package: "lerc", Name: "TestBitFlips", Reason: "skip_allowed", Actual: "slow"},
	}
	if !slices.Equal(r.Items, want) {
		t.Errorf("items %+v\nwant %+v", r.Items, want)
	}
	if !slices.Equal(r.Artifacts, []string{"skips.txt", "events.json"}) || !r.Complete {
		t.Errorf("report %+v", r)
	}

	f = writeFiles(t, dir, "skips.txt", "lerc TestBitFlips # slow in short mode\n. TestExternalCorpus # no GDAL on the runners\n")
	if err := runSkips([]string{"-allow", f[0], "-json", filepath.Join(dir, "events.json"), "-report", rp, "-commit", testSHA}); err != nil {
		t.Fatal(err)
	}
	r = wantReport(t, rp, "platform", statusPassed, categoryPolicy)
	if got := reasons(r); !slices.Equal(got, []string{"skip_allowed", "skip_allowed"}) {
		t.Errorf("reasons %q", got)
	}
}

func TestRunSkipsErrors(t *testing.T) {
	dir := t.TempDir()
	ev := skipEvents(testModule+"/lerc", "TestBitFlips", "slow")
	f := writeFiles(t, dir, "skips.txt", "lerc TestBitFlips # a\n", "events.json", ev, "bad.txt", "lerc TestBitFlips\n",
		"empty.json", "", "malformed.json", "FAIL\tgithub.com/jobrunner/geotiff [build failed]\n")
	for name, args := range map[string][]string{
		"no_allow":       {"-json", f[1]},
		"no_json":        {"-allow", f[0]},
		"missing_allow":  {"-allow", filepath.Join(dir, "absent.txt"), "-json", f[1]},
		"missing_json":   {"-allow", f[0], "-json", filepath.Join(dir, "absent.json")},
		"bad_allow":      {"-allow", f[2], "-json", f[1]},
		"empty_json":     {"-allow", f[0], "-json", f[3]},
		"malformed_json": {"-allow", f[0], "-json", f[4]},
		"arguments":      {"-allow", f[0], "-json", f[1], "extra"},
	} {
		t.Run(name, func(t *testing.T) {
			rp := filepath.Join(t.TempDir(), "report.json")
			err := runSkips(append([]string{"-report", rp, "-commit", testSHA}, args...))
			if err == nil || errors.Is(err, errGate) {
				t.Fatalf("error %v, want an input error", err)
			}
			wantReport(t, rp, "platform", statusError, categoryInfrastructure)
		})
	}
}
