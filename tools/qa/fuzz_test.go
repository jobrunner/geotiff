package main

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// Logs of go test -fuzz, shortened from real runs.
const (
	fuzzLogPass = "fuzz: elapsed: 0s, gathering baseline coverage: 0/12 completed\n" +
		"fuzz: elapsed: 30s, execs: 123456 (4115/sec), new interesting: 3 (total: 15)\n" +
		"PASS\nok  \tgithub.com/jobrunner/geotiff/codec\t30.412s\n"
	fuzzLogCrash = "warning: starting with empty corpus\n" +
		"fuzz: minimizing 43-byte failing input file\n" +
		"--- FAIL: FuzzLZW (0.06s)\n" +
		"    --- FAIL: FuzzLZW (0.00s)\n" +
		"        testing.go:1927: panic: runtime error: index out of range [4] with length 4\n" +
		"            goroutine 499 [running]:\n" +
		"            runtime/debug.Stack()\n" +
		"    \n" +
		"    Failing input written to testdata/fuzz/FuzzLZW/1a4feb8ad1fe53b6\n" +
		"    To re-run:\n" +
		"    go test -run=FuzzLZW/1a4feb8ad1fe53b6\n" +
		"FAIL\nexit status 1\nFAIL\tgithub.com/jobrunner/geotiff/codec\t0.313s\n"
	fuzzLogCorpus = "fuzz: elapsed: 0s, gathering baseline coverage: 0/3 completed\n" +
		"failure while testing seed corpus entry: FuzzLZW/1a4feb8ad1fe53b6\n" +
		"--- FAIL: FuzzLZW (0.01s)\n" +
		"    --- FAIL: FuzzLZW (0.00s)\n" +
		"        lzw_fuzz_test.go:31: decoded 3 bytes, want 4\n" +
		"    \n" +
		"FAIL\nexit status 1\nFAIL\tgithub.com/jobrunner/geotiff/codec\t0.161s\n"
	fuzzLogSeed = "failure while testing seed corpus entry: FuzzLZW/seed#0\n" +
		"--- FAIL: FuzzLZW (0.01s)\n" +
		"    --- FAIL: FuzzLZW (0.00s)\n" +
		"        testing.go:1927: panic: boom\n" +
		"FAIL\nexit status 1\nFAIL\tgithub.com/jobrunner/geotiff/codec\t0.161s\n"
	fuzzLogHung = "--- FAIL: FuzzLZW (12.31s)\n" +
		"    fuzzing process hung or terminated unexpectedly: exit status 2\n" +
		"    Failing input written to testdata/fuzz/FuzzLZW/77aa00ff\n" +
		"    To re-run:\n" +
		"    go test -run=FuzzLZW/77aa00ff\n" +
		"FAIL\nexit status 1\nFAIL\tgithub.com/jobrunner/geotiff/codec\t12.5s\n"
	fuzzLogBuild = "# github.com/jobrunner/geotiff/codec\n" +
		"lzw_fuzz_test.go:2:9: expected ')', found '{'\n" +
		"FAIL\tgithub.com/jobrunner/geotiff/codec [setup failed]\n"
	fuzzLogTimeout = "panic: test timed out after 10m0s\n" +
		"\trunning tests:\n\t\tFuzzLZW (10m0s)\n" +
		"FAIL\tgithub.com/jobrunner/geotiff/codec\t600.02s\n"
	fuzzLogOtherTarget = "--- FAIL: FuzzLZWOther (0.01s)\n" +
		"    Failing input written to testdata/fuzz/FuzzLZWOther/00\n" +
		"FAIL\nexit status 1\nFAIL\tgithub.com/jobrunner/geotiff/codec\t0.1s\n"
	fuzzLogNoTarget = "testing: warning: no fuzz tests to fuzz\nPASS\nok  \tgithub.com/jobrunner/geotiff/codec\t0.01s\n"
)

// runFuzzCase writes the log and the exit status file (each only when not
// "-") and, with bundle, an encrypted crash bundle, and runs qa fuzz for
// pkg and target with a report.
func runFuzzCase(t *testing.T, pkg, target, log, exit string, bundle bool) (Report, error) {
	t.Helper()
	dir := t.TempDir()
	if log != "-" {
		writeFiles(t, dir, "fuzz.log", log)
	}
	if exit != "-" {
		writeFiles(t, dir, "fuzz.exit", exit)
	}
	if bundle {
		writeFiles(t, dir, "crash.cms", "\x30\x80")
	}
	rp := filepath.Join(dir, "report.json")
	err := runFuzz([]string{"-package", pkg, "-target", target, "-fuzztime", "30s",
		"-log", filepath.Join(dir, "fuzz.log"), "-exit", filepath.Join(dir, "fuzz.exit"),
		"-bundle", filepath.Join(dir, "crash.cms"),
		"-report", rp, "-commit", testSHA})
	return readGateReport(t, rp), err
}

func TestFuzzPassed(t *testing.T) {
	r, err := runFuzzCase(t, "codec", "FuzzLZW", fuzzLogPass, "0\n", false)
	if err != nil {
		t.Fatalf("error %v", err)
	}
	if r.Gate != "fuzz" || r.Status != statusPassed || r.Category != categorySecurity || len(r.Items) != 0 || !r.Complete {
		t.Errorf("%+v", r)
	}
	if r.Reproduce != "go test -run='^$' -fuzz='^FuzzLZW$' -fuzztime=30s ./codec" {
		t.Errorf("reproduce %q", r.Reproduce)
	}
	if len(r.Artifacts) != 0 {
		t.Errorf("artifacts %v; the log is only in the encrypted bundle", r.Artifacts)
	}
}

// TestFuzzFailed: a failure of the target fails the gate with the
// category security. A minimised crashing input is a few bytes, so even
// its hash, and the file name go test derives from it, could be reversed:
// the item names a reproducer by an opaque identifier of the run
// (crash-1, crash-2, in the order of the log, as in the manifest of the
// encrypted bundle of scripts/fuzz-run.sh) and never quotes the failure
// message, the file name or the corpus entry (G5).
func TestFuzzFailed(t *testing.T) {
	crash := func(pkg, actual string) Item {
		return Item{Package: pkg, Name: "FuzzLZW", Reason: "crash", Expected: "no failure", Actual: actual}
	}
	corpus := Item{Package: "codec", Name: "FuzzLZW", Reason: "corpus_failure", Expected: "no failure",
		Actual: "an entry of the seed corpus fails"}
	lost := Item{Package: "codec", Name: "FuzzLZW", Reason: "bundle_failed", Expected: "the encrypted crash bundle",
		Actual: "missing; the reproducer and the log are lost"}
	twice := fuzzLogCrash + "    Failing input written to testdata/fuzz/FuzzLZW/0b0b0b0b0b0b0b0b\n"
	for _, tt := range []struct {
		name, pkg, log string
		bundle         bool
		want           []Item
	}{
		{"crash", "codec", fuzzLogCrash, true, []Item{crash("codec", "crash-1")}},
		{"crash_bundle_failed", "codec", fuzzLogCrash, false, []Item{crash("codec", "crash-1"), lost}},
		{"crash_root", ".", strings.ReplaceAll(fuzzLogCrash, "geotiff/codec", "geotiff"), true, []Item{crash(".", "crash-1")}},
		{"crash_nested", "internal/ccitt", fuzzLogCrash, true, []Item{crash("internal/ccitt", "crash-1")}},
		{"two_inputs", "codec", twice, true, []Item{crash("codec", "crash-1, crash-2")}},
		{"hung", "codec", fuzzLogHung, true, []Item{crash("codec", "crash-1")}},
		{"crash_without_input", "codec", strings.ReplaceAll(fuzzLogCrash, "Failing input written", "Input"), true,
			[]Item{crash("codec", "no reproducer file")}},
		{"corpus", "codec", fuzzLogCorpus, true, []Item{corpus}},
		{"seed", "codec", fuzzLogSeed, true, []Item{corpus}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r, err := runFuzzCase(t, tt.pkg, "FuzzLZW", tt.log, "1\n", tt.bundle)
			if !errors.Is(err, errGate) {
				t.Fatalf("error %v, want the gate to fail", err)
			}
			if r.Status != statusFailed || r.Category != categorySecurity || !r.Complete {
				t.Errorf("status %s category %s complete %v", r.Status, r.Category, r.Complete)
			}
			if !reflect.DeepEqual(r.Items, tt.want) {
				t.Errorf("items %+v, want %+v", r.Items, tt.want)
			}
			data, _ := json.Marshal(r)
			for _, secret := range []string{"panic", "index out of range", "boom", "decoded 3 bytes", "hung", "goroutine",
				"1a4feb8ad1fe53b6", "77aa00ff", "0b0b0b0b", "seed#0", "testdata/fuzz", "sha256"} {
				if strings.Contains(string(data), secret) {
					t.Errorf("the report carries %q from the log: %s", secret, data)
				}
			}
		})
	}
}

// TestFuzzIDs: with -ids, a crash names the inputs as scripts/fuzz-run.sh
// numbered them in its manifest; a missing file keeps the numbering of
// the log, and a file with other content is an error.
func TestFuzzIDs(t *testing.T) {
	for _, tt := range []struct{ name, ids, want string }{
		{"two", "crash-1,crash-2\n", "crash-1, crash-2"},
		{"none", "none\n", "no reproducer file"},
		{"missing", "-", "crash-1"},
		{"invalid", "../x\n", ""},
		{"zero", "crash-0\n", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFiles(t, dir, "fuzz.log", fuzzLogCrash, "fuzz.exit", "1\n", "crash.cms", "x")
			if tt.ids != "-" {
				writeFiles(t, dir, "crash-ids", tt.ids)
			}
			rp := filepath.Join(dir, "report.json")
			err := runFuzz([]string{"-package", "codec", "-target", "FuzzLZW", "-log", filepath.Join(dir, "fuzz.log"),
				"-exit", filepath.Join(dir, "fuzz.exit"), "-bundle", filepath.Join(dir, "crash.cms"),
				"-ids", filepath.Join(dir, "crash-ids"), "-report", rp, "-commit", testSHA})
			r := readGateReport(t, rp)
			if tt.want == "" {
				if err == nil || errors.Is(err, errGate) || r.Status != statusError {
					t.Fatalf("error %v status %s, want an evaluation error", err, r.Status)
				}
				return
			}
			if !errors.Is(err, errGate) || len(r.Items) != 1 || r.Items[0].Actual != tt.want {
				t.Errorf("error %v items %+v, want %q", err, r.Items, tt.want)
			}
		})
	}
}

// TestFuzzInfrastructure: a run that did not finish, did not start, did
// not build or timed out is an infrastructure error, never a pass and
// never a finding of the target.
func TestFuzzInfrastructure(t *testing.T) {
	for _, tt := range []struct{ name, log, exit, want string }{
		{"no_exit_status", fuzzLogPass, "-", "did not finish"},
		{"no_log", "-", "0\n", "fuzz.log"},
		{"nothing", "-", "-", "did not finish"},
		{"build_failed", fuzzLogBuild, "1\n", "without a failure of FuzzLZW"},
		{"timeout", fuzzLogTimeout, "1\n", "without a failure of FuzzLZW"},
		{"other_target", fuzzLogOtherTarget, "1\n", "without a failure of FuzzLZW"},
		{"no_target", fuzzLogNoTarget, "0\n", "ran no fuzz target"},
		{"bad_exit_status", fuzzLogPass, "ok\n", "exit status"},
		{"negative_exit_status", fuzzLogPass, "-1\n", "exit status"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r, err := runFuzzCase(t, "codec", "FuzzLZW", tt.log, tt.exit, false)
			if err == nil || errors.Is(err, errGate) || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error %v, want an error containing %q", err, tt.want)
			}
			if r.Status != statusError || r.Category != categoryInfrastructure || r.Complete ||
				len(r.Items) != 1 || r.Items[0].Reason != "evaluation_error" {
				t.Errorf("%+v", r)
			}
		})
	}
}

func TestFuzzFlags(t *testing.T) {
	for _, tt := range []struct{ name, pkg, target string }{
		{"no_target", "codec", ""},
		{"not_a_fuzz_target", "codec", "TestLZW"},
		{"target_with_regexp", "codec", "Fuzz.*"},
		{"no_package", "", "FuzzLZW"},
		{"absolute_package", "/codec", "FuzzLZW"},
		{"package_outside", "../codec", "FuzzLZW"},
		{"package_with_dot_slash", "./codec", "FuzzLZW"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r, err := runFuzzCase(t, tt.pkg, tt.target, fuzzLogPass, "0\n", false)
			if err == nil || errors.Is(err, errGate) {
				t.Fatalf("error %v", err)
			}
			if r.Status != statusError {
				t.Errorf("status %s", r.Status)
			}
		})
	}
}
