package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Commits and configurations of the measurements in the tests.
const (
	shaA    = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	shaB    = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	shaC    = "cccccccccccccccccccccccccccccccccccccccc"
	shaD    = "dddddddddddddddddddddddddddddddddddddddd"
	config1 = "1111111111111111111111111111111111111111111111111111111111111111"
	config2 = "2222222222222222222222222222222222222222222222222222222222222222"
)

// meas describes the files of one package in one run. A zero meta writes
// no metadata file; noReport writes no gremlins report.
type meas struct {
	eff, mcov float64
	meta      *MutationMeta
	noReport  bool
}

// okMeta is the metadata of a complete measurement at sha with config1.
func okMeta(sha string) *MutationMeta {
	return &MutationMeta{CommitSHA: sha, GremlinsVersion: "v0.6.0", ConfigSHA256: config1, Complete: true, Category: categoryQualityRegression}
}

func writeMeas(t *testing.T, dir, pkg string, m meas) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if !m.noReport {
		data := []byte(`{"test_efficacy": ` + ftoa(m.eff) + `, "mutations_coverage": ` + ftoa(m.mcov) + `}`)
		if err := os.WriteFile(filepath.Join(dir, reportName(pkg)), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if m.meta != nil {
		meta := *m.meta
		meta.Package = pkg
		data, err := json.Marshal(meta)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, metaName(pkg)), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// histDir returns the directory of an earlier run in the history.
func histDir(root string, id int, sha string) string {
	return filepath.Join(root, strconv.Itoa(id)+"-"+sha)
}

// confirmCase runs the confirmed ratchet of codec with floors 70/60 on a
// current run at shaA and earlier runs 30 (shaB), 20 (shaC), 10 (shaD).
func confirmCase(t *testing.T, current meas, history ...meas) ([]Entry, []failure, bool) {
	t.Helper()
	root := t.TempDir()
	cur := filepath.Join(root, "current")
	writeMeas(t, cur, "codec", current)
	hroot := filepath.Join(root, "history")
	if err := os.MkdirAll(hroot, 0o755); err != nil {
		t.Fatal(err)
	}
	ids := []int{30, 20, 10}
	shas := []string{shaB, shaC, shaD}
	for i, h := range history {
		writeMeas(t, histDir(hroot, ids[i], shas[i]), "codec", h)
	}
	runs, err := readHistory(hroot)
	if err != nil {
		t.Fatal(err)
	}
	base := []Entry{{Pkg: "codec", Values: []float64{70, 60}}}
	out, notes, infra, err := ratchetConfirmed(base, cur, shaA, runs, 3, 0)
	if err != nil {
		t.Fatal(err)
	}
	return out, notes, infra
}

func wantFloors(t *testing.T, got []Entry, eff, mcov float64) {
	t.Helper()
	if got[0].Values[0] != eff || got[0].Values[1] != mcov {
		t.Errorf("floors %v, want [%v %v]", got[0].Values, eff, mcov)
	}
}

func wantReason(t *testing.T, notes []failure, reason string) {
	t.Helper()
	for _, n := range notes {
		if n.item.Reason == reason {
			return
		}
	}
	t.Errorf("notes %+v, want one with reason %s", notes, reason)
}

func TestConfirmedRaiseUnstable(t *testing.T) {
	// 82/80/83 → 80: the minimum of the three measurements.
	got, notes, infra := confirmCase(t,
		meas{eff: 83.4, mcov: 75.2, meta: okMeta(shaA)},
		meas{eff: 80.9, mcov: 74.1, meta: okMeta(shaB)},
		meas{eff: 82.5, mcov: 76.9, meta: okMeta(shaC)})
	wantFloors(t, got, 80, 74)
	if len(notes) != 0 || infra {
		t.Errorf("notes %+v, infrastructure %v", notes, infra)
	}
}

func TestConfirmedTwoMeasurementsOnly(t *testing.T) {
	got, notes, infra := confirmCase(t,
		meas{eff: 83, mcov: 75, meta: okMeta(shaA)},
		meas{eff: 82, mcov: 75, meta: okMeta(shaB)})
	wantFloors(t, got, 70, 60)
	wantReason(t, notes, "unconfirmed")
	if infra {
		t.Error("missing history marked as infrastructure failure")
	}
}

func TestConfirmedWouldLower(t *testing.T) {
	got, _, _ := confirmCase(t,
		meas{eff: 65, mcov: 90, meta: okMeta(shaA)},
		meas{eff: 64, mcov: 91, meta: okMeta(shaB)},
		meas{eff: 66, mcov: 92, meta: okMeta(shaC)})
	// The efficacy stays, the mutator coverage rises to 90.
	wantFloors(t, got, 70, 90)
}

func TestConfirmedMissingReport(t *testing.T) {
	t.Run("current", func(t *testing.T) {
		got, notes, infra := confirmCase(t,
			meas{noReport: true},
			meas{eff: 90, mcov: 90, meta: okMeta(shaB)},
			meas{eff: 90, mcov: 90, meta: okMeta(shaC)})
		wantFloors(t, got, 70, 60)
		wantReason(t, notes, "no_report")
		if !infra {
			t.Error("missing current report not marked as infrastructure failure")
		}
	})
	t.Run("current with metadata", func(t *testing.T) {
		got, notes, _ := confirmCase(t,
			meas{noReport: true, meta: okMeta(shaA)},
			meas{eff: 90, mcov: 90, meta: okMeta(shaB)},
			meas{eff: 90, mcov: 90, meta: okMeta(shaC)})
		wantFloors(t, got, 70, 60)
		wantReason(t, notes, "no_report")
	})
	t.Run("history", func(t *testing.T) {
		got, notes, infra := confirmCase(t,
			meas{eff: 90, mcov: 90, meta: okMeta(shaA)},
			meas{noReport: true},
			meas{eff: 90, mcov: 90, meta: okMeta(shaC)})
		wantFloors(t, got, 70, 60)
		wantReason(t, notes, "unconfirmed")
		if infra || !strings.Contains(notes[0].msg, "run 30: no report") {
			t.Errorf("notes %+v, infrastructure %v", notes, infra)
		}
	})
}

func TestConfirmedWrongSHA(t *testing.T) {
	t.Run("current", func(t *testing.T) {
		got, notes, infra := confirmCase(t,
			meas{eff: 90, mcov: 90, meta: okMeta(shaB)},
			meas{eff: 90, mcov: 90, meta: okMeta(shaB)},
			meas{eff: 90, mcov: 90, meta: okMeta(shaC)})
		wantFloors(t, got, 70, 60)
		wantReason(t, notes, "wrong_sha")
		if !infra {
			t.Error("current report of another commit not marked as infrastructure failure")
		}
	})
	t.Run("history", func(t *testing.T) {
		// The report of run 20 names the commit of run 30.
		got, notes, _ := confirmCase(t,
			meas{eff: 90, mcov: 90, meta: okMeta(shaA)},
			meas{eff: 90, mcov: 90, meta: okMeta(shaB)},
			meas{eff: 90, mcov: 90, meta: okMeta(shaB)})
		wantFloors(t, got, 70, 60)
		if !strings.Contains(notes[0].msg, "run 20: commit "+shaB) {
			t.Errorf("notes %+v", notes)
		}
	})
}

func TestConfirmedIncomplete(t *testing.T) {
	incomplete := func(sha string) *MutationMeta {
		m := okMeta(sha)
		m.Complete, m.Category = false, categoryInfrastructure
		return m
	}
	got, notes, infra := confirmCase(t,
		meas{noReport: true, meta: incomplete(shaA)},
		meas{eff: 90, mcov: 90, meta: okMeta(shaB)},
		meas{eff: 90, mcov: 90, meta: okMeta(shaC)})
	wantFloors(t, got, 70, 60)
	wantReason(t, notes, "incomplete")
	if !infra {
		t.Error("incomplete current measurement not marked as infrastructure failure")
	}

	// An incomplete earlier run is skipped; the older one confirms.
	got, notes, _ = confirmCase(t,
		meas{eff: 90, mcov: 90, meta: okMeta(shaA)},
		meas{eff: 85, mcov: 85, meta: incomplete(shaB)},
		meas{eff: 88, mcov: 89, meta: okMeta(shaC)},
		meas{eff: 87, mcov: 91, meta: okMeta(shaD)})
	wantFloors(t, got, 87, 89)
	if len(notes) != 0 {
		t.Errorf("notes %+v, want none after a confirmed raise", notes)
	}
}

func TestConfirmedConfigChangedResetsHistory(t *testing.T) {
	other := func(sha string) *MutationMeta {
		m := okMeta(sha)
		m.ConfigSHA256 = config2
		return m
	}
	got, notes, infra := confirmCase(t,
		meas{eff: 90, mcov: 90, meta: other(shaA)},
		meas{eff: 90, mcov: 90, meta: okMeta(shaB)},
		meas{eff: 90, mcov: 90, meta: okMeta(shaC)},
		meas{eff: 90, mcov: 90, meta: okMeta(shaD)})
	wantFloors(t, got, 70, 60)
	wantReason(t, notes, "unconfirmed")
	if infra || !strings.Contains(notes[0].msg, "configuration changed") {
		t.Errorf("notes %+v, infrastructure %v", notes, infra)
	}
}

func TestConfirmedBootstrap(t *testing.T) {
	// Earlier runs from before scripts/mutation.sh wrote metadata.
	got, notes, infra := confirmCase(t,
		meas{eff: 90, mcov: 90, meta: okMeta(shaA)},
		meas{eff: 90, mcov: 90},
		meas{eff: 90, mcov: 90},
		meas{eff: 90, mcov: 90})
	wantFloors(t, got, 70, 60)
	wantReason(t, notes, "unconfirmed")
	if infra || !strings.Contains(notes[0].msg, "1 of 3") || !strings.Contains(notes[0].msg, "no metadata") {
		t.Errorf("notes %+v, infrastructure %v", notes, infra)
	}
}

func TestConfirmedOne(t *testing.T) {
	root := t.TempDir()
	writeMeas(t, root, "codec", meas{eff: 90.5, mcov: 80.5, meta: okMeta(shaA)})
	got, notes, _, err := ratchetConfirmed([]Entry{{Pkg: "codec", Values: []float64{82, 58}}}, root, shaA, nil, 1, 2)
	if err != nil || len(notes) != 0 {
		t.Fatalf("notes %+v, error %v", notes, err)
	}
	wantFloors(t, got, 88, 78)
}

func TestConfirmedInvalidReport(t *testing.T) {
	got, notes, infra := confirmCase(t,
		meas{eff: 120, mcov: 80, meta: okMeta(shaA)},
		meas{eff: 90, mcov: 90, meta: okMeta(shaB)},
		meas{eff: 90, mcov: 90, meta: okMeta(shaC)})
	wantFloors(t, got, 70, 60)
	wantReason(t, notes, "invalid_report")
	if !infra {
		t.Error("invalid current report not marked as infrastructure failure")
	}
}

func TestConfirmedInvalidMetadata(t *testing.T) {
	for name, meta := range map[string]string{
		"not json":                  "{",
		"short sha":                 `{"package":"codec","commit_sha":"abc","gremlins_version":"v0.6.0","config_sha256":"` + config1 + `","complete":true,"category":"quality_regression"}`,
		"short config":              `{"package":"codec","commit_sha":"` + shaA + `","gremlins_version":"v0.6.0","config_sha256":"11","complete":true,"category":"quality_regression"}`,
		"no version":                `{"package":"codec","commit_sha":"` + shaA + `","gremlins_version":"","config_sha256":"` + config1 + `","complete":true,"category":"quality_regression"}`,
		"bad category":              `{"package":"codec","commit_sha":"` + shaA + `","gremlins_version":"v0.6.0","config_sha256":"` + config1 + `","complete":true,"category":"policy"}`,
		"incomplete quality result": `{"package":"codec","commit_sha":"` + shaA + `","gremlins_version":"v0.6.0","config_sha256":"` + config1 + `","complete":false,"category":"quality_regression"}`,
		"complete infrastructure":   `{"package":"codec","commit_sha":"` + shaA + `","gremlins_version":"v0.6.0","config_sha256":"` + config1 + `","complete":true,"category":"infrastructure"}`,
		"other package":             `{"package":"crs","commit_sha":"` + shaA + `","gremlins_version":"v0.6.0","config_sha256":"` + config1 + `","complete":true,"category":"quality_regression"}`,
	} {
		root := t.TempDir()
		writeMeas(t, root, "codec", meas{eff: 90, mcov: 90})
		if err := os.WriteFile(filepath.Join(root, metaName("codec")), []byte(meta), 0o600); err != nil {
			t.Fatal(err)
		}
		got, notes, infra, err := ratchetConfirmed([]Entry{{Pkg: "codec", Values: []float64{82, 58}}}, root, shaA, nil, 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		if got[0].Values[0] != 82 || len(notes) != 1 || notes[0].item.Reason != "invalid_metadata" || !infra {
			t.Errorf("%s: floors %v, notes %+v, infrastructure %v", name, got[0].Values, notes, infra)
		}
	}
}

func TestConfirmedUnknownPackage(t *testing.T) {
	root := t.TempDir()
	writeMeas(t, root, "codec", meas{eff: 90, mcov: 80, meta: okMeta(shaA)})
	writeMeas(t, root, "sidecar", meas{eff: 90, mcov: 80, meta: okMeta(shaA)})
	_, _, _, err := ratchetConfirmed([]Entry{{Pkg: "codec", Values: []float64{82, 58}}}, root, shaA, nil, 1, 0)
	if err == nil || !strings.Contains(err.Error(), "mutation-sidecar") {
		t.Errorf("report without baseline entry: error %v", err)
	}
	// A package that left the baseline may still appear in the history.
	hroot := t.TempDir()
	writeMeas(t, histDir(hroot, 5, shaB), "sidecar", meas{eff: 90, mcov: 80, meta: okMeta(shaB)})
	runs, err := readHistory(hroot)
	if err != nil {
		t.Fatal(err)
	}
	cur := t.TempDir()
	writeMeas(t, cur, "codec", meas{eff: 90, mcov: 80, meta: okMeta(shaA)})
	if _, _, _, err := ratchetConfirmed([]Entry{{Pkg: "codec", Values: []float64{82, 58}}}, cur, shaA, runs, 3, 0); err != nil {
		t.Errorf("history with a removed package: %v", err)
	}
}

func TestConfirmedRejectsWrongValueCount(t *testing.T) {
	root := t.TempDir()
	writeMeas(t, root, "codec", meas{eff: 90, mcov: 80, meta: okMeta(shaA)})
	if _, _, _, err := ratchetConfirmed([]Entry{{Pkg: "codec", Values: []float64{82}}}, root, shaA, nil, 1, 0); err == nil || !strings.Contains(err.Error(), "codec") {
		t.Errorf("entry with one value: error %v, want one naming codec", err)
	}
}

func TestReadHistory(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"9-" + shaB, "100-" + shaC, "20-" + shaB} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	runs, err := readHistory(root)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, r := range runs {
		ids = append(ids, r.ID)
	}
	if len(runs) != 3 || ids[0] != 100 || ids[1] != 20 || ids[2] != 9 || runs[0].SHA != shaC {
		t.Errorf("runs %+v, want newest first", runs)
	}
	if runs, err := readHistory(""); err != nil || runs != nil {
		t.Errorf("no history: %v, %v", runs, err)
	}
	for _, bad := range []string{"latest", "12-abc", "12-" + strings.ToUpper(shaB), "-" + shaB} {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, bad), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := readHistory(dir); err == nil {
			t.Errorf("history directory %q accepted", bad)
		}
	}
	file := t.TempDir()
	if err := os.WriteFile(filepath.Join(file, "notes.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readHistory(file); err == nil {
		t.Error("file in the history directory accepted")
	}
	if _, err := readHistory(filepath.Join(file, "missing")); err == nil {
		t.Error("missing history directory accepted")
	}
}

func TestMutationRejectsInvalidFlags(t *testing.T) {
	p := filepath.Join(t.TempDir(), "m.txt")
	if err := os.WriteFile(p, []byte("codec 82 58\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ok := []string{"-baseline", p, "-reports", t.TempDir(), "-sha", shaA}
	for name, extra := range map[string][]string{
		"margin NaN":   {"-margin", "NaN"},
		"margin -1":    {"-margin", "-1"},
		"margin +Inf":  {"-margin", "+Inf"},
		"no margin":    {},
		"confirm 0":    {"-margin", "0", "-confirm", "0"},
		"short sha":    {"-margin", "0", "-sha", "abc"},
		"bad history":  {"-margin", "0", "-history", filepath.Join(t.TempDir(), "missing")},
		"no sha given": {"-margin", "0", "-sha", ""},
	} {
		if err := runMutation(append(cloneArgs(ok), extra...)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if got, _ := os.ReadFile(p); string(got) != "codec 82 58\n" {
		t.Errorf("baseline changed to %q", got)
	}
}

// cloneArgs returns a copy of s, so that appending does not share storage.
func cloneArgs(s []string) []string { return append([]string(nil), s...) }

func TestRunMutationConfirmed(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "mutation.txt")
	if err := os.WriteFile(base, []byte("# floors\ncodec 70 60\ncrs 80 80\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cur := filepath.Join(root, "reports")
	hroot := filepath.Join(root, "history")
	writeMeas(t, cur, "codec", meas{eff: 83.4, mcov: 75.2, meta: okMeta(shaA)})
	writeMeas(t, cur, "crs", meas{eff: 90, mcov: 90, meta: okMeta(shaA)})
	writeMeas(t, histDir(hroot, 30, shaB), "codec", meas{eff: 80.9, mcov: 74.1, meta: okMeta(shaB)})
	writeMeas(t, histDir(hroot, 30, shaB), "crs", meas{eff: 90, mcov: 90})
	writeMeas(t, histDir(hroot, 20, shaC), "codec", meas{eff: 82.5, mcov: 76.9, meta: okMeta(shaC)})
	writeMeas(t, histDir(hroot, 20, shaC), "crs", meas{eff: 90, mcov: 90})
	rp := filepath.Join(root, "report.json")
	if err := runMutation([]string{"-baseline", base, "-reports", cur, "-history", hroot, "-sha", shaA, "-margin", "0", "-report", rp, "-commit", testSHA}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(base)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "# floors\n") || !strings.Contains(string(got), "codec  80.0  74.0") || !strings.Contains(string(got), "crs    80.0  80.0") {
		t.Errorf("baseline\n%s", got)
	}
	r := wantReport(t, rp, "mutation", statusPassed, categoryQualityRegression)
	if !r.Complete || len(r.Items) != 1 || r.Items[0].Package != "crs" || r.Items[0].Reason != "unconfirmed" {
		t.Errorf("report %+v", r)
	}
}

// TestConfirmedBootstrapRealHistory uses the history as the first ratchet
// with metadata finds it: the reports of the scheduled runs of December
// 2026, which have no metadata files.
func TestConfirmedBootstrapRealHistory(t *testing.T) {
	report, err := os.ReadFile("testdata/mutation-codec.json")
	if err != nil {
		t.Fatal(err)
	}
	hroot := t.TempDir()
	for _, d := range []string{
		"52278622460-0f4d05639f25339b09f3edfa058346916703eddd",
		"50775468850-0f4d05639f25339b09f3edfa058346916703eddd",
		"49359414819-0a38bb1ad5358c2475d96d503c65031df33d3009",
	} {
		if err := os.MkdirAll(filepath.Join(hroot, d), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(hroot, d, "mutation-codec.json"), report, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cur := t.TempDir()
	if err := os.WriteFile(filepath.Join(cur, "mutation-codec.json"), report, 0o600); err != nil {
		t.Fatal(err)
	}
	writeMeas(t, cur, "codec", meas{noReport: true, meta: okMeta(shaA)})
	runs, err := readHistory(hroot)
	if err != nil {
		t.Fatal(err)
	}
	got, notes, infra, err := ratchetConfirmed([]Entry{{Pkg: "codec", Values: []float64{70, 60}}}, cur, shaA, runs, 3, 0)
	if err != nil {
		t.Fatal(err)
	}
	wantFloors(t, got, 70, 60)
	if infra || len(notes) != 2 {
		t.Fatalf("notes %+v, infrastructure %v", notes, infra)
	}
	want := "codec: 1 of 3 comparable measurements (run 52278622460: no metadata; run 50775468850: no metadata; run 49359414819: no metadata), floors unchanged"
	if notes[0].msg != want {
		t.Errorf("note %q, want %q", notes[0].msg, want)
	}
	if !strings.Contains(notes[1].msg, "0 of 3 earlier runs have metadata") || notes[1].item.Reason != "" {
		t.Errorf("bootstrap note %+v", notes[1])
	}
}
