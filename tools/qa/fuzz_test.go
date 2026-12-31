package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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

// fuzzRepro is the content of the reproducers that runFuzzCase writes,
// and fuzzReproSHA its SHA-256.
const (
	fuzzRepro    = "go test fuzz v1\n[]byte(\"xxxx\")\n"
	fuzzReproSHA = "sha256:b3dab02ddf6758a32b5466cddf9924d42bf52aacde9ed1bec5813c58f8637c53"
)

// runFuzzCase writes the log and the exit status file (each only when not
// "-") and the reproducers at the given paths below the reproducer
// directory, and runs qa fuzz for pkg and target with a report.
func runFuzzCase(t *testing.T, pkg, target, log, exit string, repros ...string) (Report, error) {
	t.Helper()
	dir := t.TempDir()
	if log != "-" {
		writeFiles(t, dir, "fuzz.log", log)
	}
	if exit != "-" {
		writeFiles(t, dir, "fuzz.exit", exit)
	}
	for _, r := range repros {
		p := filepath.Join(dir, "reproducers", filepath.FromSlash(r))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(fuzzRepro), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rp := filepath.Join(dir, "report.json")
	err := runFuzz([]string{"-package", pkg, "-target", target, "-fuzztime", "30s",
		"-log", filepath.Join(dir, "fuzz.log"), "-exit", filepath.Join(dir, "fuzz.exit"),
		"-reproducers", filepath.Join(dir, "reproducers"),
		"-report", rp, "-commit", testSHA})
	return readGateReport(t, rp), err
}

func TestFuzzReproSHA(t *testing.T) {
	if got := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(fuzzRepro))); got != fuzzReproSHA {
		t.Fatalf("fuzzReproSHA is %s", got)
	}
}

func TestFuzzPassed(t *testing.T) {
	r, err := runFuzzCase(t, "codec", "FuzzLZW", fuzzLogPass, "0\n")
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
// category security. The item names the reproducer and its SHA-256, but
// never the failure message or the stack trace of the log, which can
// carry input bytes (G5).
func TestFuzzFailed(t *testing.T) {
	const lzw = "codec/testdata/fuzz/FuzzLZW/1a4feb8ad1fe53b6"
	for _, tt := range []struct {
		name, pkg, log string
		repros         []string
		want           Item
	}{
		{"crash", "codec", fuzzLogCrash, []string{lzw}, Item{Package: "codec", File: lzw,
			Name: "FuzzLZW", Reason: "crash", Expected: "no failure", Actual: fuzzReproSHA}},
		{"crash_without_reproducer_file", "codec", fuzzLogCrash, nil, Item{Package: "codec", File: lzw,
			Name: "FuzzLZW", Reason: "crash", Expected: "no failure"}},
		{"crash_root", ".", strings.ReplaceAll(fuzzLogCrash, "geotiff/codec", "geotiff"),
			[]string{"testdata/fuzz/FuzzLZW/1a4feb8ad1fe53b6"}, Item{Package: ".",
				File: "testdata/fuzz/FuzzLZW/1a4feb8ad1fe53b6", Name: "FuzzLZW", Reason: "crash", Expected: "no failure",
				Actual: fuzzReproSHA}},
		{"crash_nested", "internal/ccitt", fuzzLogCrash, []string{"internal/ccitt/testdata/fuzz/FuzzLZW/1a4feb8ad1fe53b6"},
			Item{Package: "internal/ccitt", File: "internal/ccitt/testdata/fuzz/FuzzLZW/1a4feb8ad1fe53b6",
				Name: "FuzzLZW", Reason: "crash", Expected: "no failure", Actual: fuzzReproSHA}},
		{"hung", "codec", fuzzLogHung, []string{"codec/testdata/fuzz/FuzzLZW/77aa00ff"}, Item{Package: "codec",
			File: "codec/testdata/fuzz/FuzzLZW/77aa00ff", Name: "FuzzLZW", Reason: "crash", Expected: "no failure",
			Actual: fuzzReproSHA}},
		{"corpus", "codec", fuzzLogCorpus, nil, Item{Package: "codec", File: lzw,
			Name: "FuzzLZW", Reason: "corpus_failure", Expected: "no failure"}},
		{"seed", "codec", fuzzLogSeed, nil, Item{Package: "codec", Name: "FuzzLZW", Reason: "corpus_failure",
			Expected: "no failure"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r, err := runFuzzCase(t, tt.pkg, "FuzzLZW", tt.log, "1\n", tt.repros...)
			if !errors.Is(err, errGate) {
				t.Fatalf("error %v, want the gate to fail", err)
			}
			if r.Status != statusFailed || r.Category != categorySecurity || !r.Complete {
				t.Errorf("status %s category %s complete %v", r.Status, r.Category, r.Complete)
			}
			if len(r.Items) != 1 || r.Items[0] != tt.want {
				t.Errorf("items %+v, want %+v", r.Items, tt.want)
			}
			data, _ := json.Marshal(r)
			for _, secret := range []string{"panic", "index out of range", "boom", "decoded 3 bytes", "hung", "goroutine", "xxxx"} {
				if strings.Contains(string(data), secret) {
					t.Errorf("the report carries %q from the log or the input: %s", secret, data)
				}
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
			r, err := runFuzzCase(t, "codec", "FuzzLZW", tt.log, tt.exit)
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
			r, err := runFuzzCase(t, tt.pkg, tt.target, fuzzLogPass, "0\n")
			if err == nil || errors.Is(err, errGate) {
				t.Fatalf("error %v", err)
			}
			if r.Status != statusError {
				t.Errorf("status %s", r.Status)
			}
		})
	}
}
