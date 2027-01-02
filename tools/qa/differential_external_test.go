package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// events builds the go test -json output of a run of the external tests.
// Each line is "<action> <test> [<output>]"; a test of "-" is the package.
func events(t *testing.T, lines ...string) string {
	t.Helper()
	var b strings.Builder
	for _, l := range lines {
		f := strings.SplitN(l, " ", 3)
		ev := map[string]string{"Action": f[0], "Package": "github.com/jobrunner/geotiff"}
		if f[1] != "-" {
			ev["Test"] = f[1]
		}
		if len(f) == 3 {
			ev["Output"] = strings.ReplaceAll(f[2], `\n`, "\n")
		}
		data, err := json.Marshal(ev)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(data)
		b.WriteByte('\n')
	}
	return b.String()
}

// marker is the output line of a deviation as the tests of the library
// print it.
func marker(file, kase, field, expected, actual string) string {
	return markerLine(deviationMarker, file, kase, field, expected, actual)
}

// infraMarker is the output line of an infrastructure problem.
func infraMarker(file, field, expected, actual string) string {
	return markerLine(infrastructureMarker, file, "", field, expected, actual)
}

func markerLine(prefix, file, kase, field, expected, actual string) string {
	data, _ := json.Marshal(map[string]string{"file": file, "case": kase, "field": field, "expected": expected, "actual": actual})
	return "    external_test.go:42: " + prefix + string(data) + `\n`
}

func TestEvaluateExternalEvents(t *testing.T) {
	passed := []string{
		"run TestExternalCorpus", "output TestExternalCorpus     external_test.go:80: 400 files: 380 identical\\n",
		"pass TestExternalCorpus",
		"run TestExtendedCorpus", "run TestExtendedCorpus/ext000", "pass TestExtendedCorpus/ext000", "pass TestExtendedCorpus",
		"pass -",
	}
	for _, c := range []struct {
		name  string
		lines []string
		want  []ExternalFinding
		err   string
	}{
		{name: "passed", lines: passed},
		{
			name: "deviation",
			lines: []string{
				"run TestExternalCorpus", "pass TestExternalCorpus",
				"run TestExtendedCorpus", "run TestExtendedCorpus/ext001",
				"output TestExtendedCorpus/ext001 " + marker("extended/ext001.tif", "ext001.tif", "sha256", "aa", "bb"),
				"fail TestExtendedCorpus/ext001", "fail TestExtendedCorpus", "fail -",
			},
			want: []ExternalFinding{{Test: "TestExtendedCorpus/ext001", Reason: "reference_mismatch", File: "extended/ext001.tif",
				Case: "ext001.tif", Field: "sha256", Expected: "aa", Actual: "bb"}},
		},
		{
			name: "marker split across output events",
			lines: []string{
				"run TestExternalCorpus",
				"output TestExternalCorpus     external_test.go:9: " + deviationMarker + `{"file":"testdata/external/a.tif",`,
				`output TestExternalCorpus "case":"a.tif","field":"checksum band 1","expected":"1","actual":"2"}\n`,
				"fail TestExternalCorpus",
				"run TestExtendedCorpus", "pass TestExtendedCorpus", "fail -",
			},
			want: []ExternalFinding{{Test: "TestExternalCorpus", Reason: "reference_mismatch", File: "testdata/external/a.tif",
				Case: "a.tif", Field: "checksum band 1", Expected: "1", Actual: "2"}},
		},
		{
			name: "failure without a marker",
			lines: []string{
				"run TestExternalCorpus", "pass TestExternalCorpus",
				"run TestExtendedCorpus", "run TestExtendedCorpus/ext002",
				"output TestExtendedCorpus/ext002 === RUN   TestExtendedCorpus/ext002\\n",
				"output TestExtendedCorpus/ext002     extended_test.go:50: open: unexpected EOF\\n",
				"output TestExtendedCorpus/ext002 --- FAIL: TestExtendedCorpus/ext002 (0.00s)\\n",
				"fail TestExtendedCorpus/ext002", "fail TestExtendedCorpus", "fail -",
			},
			want: []ExternalFinding{{Test: "TestExtendedCorpus/ext002", Reason: "test_failed", Actual: "extended_test.go:50: open: unexpected EOF", Private: true}},
		},
		{
			name: "panic and timeout",
			lines: []string{
				"run TestExternalCorpus", "output TestExternalCorpus panic: runtime error: index out of range [recovered]\\n", "fail TestExternalCorpus",
				"run TestExtendedCorpus", "run TestExtendedCorpus/ext003",
				"output TestExtendedCorpus/ext003 panic: test timed out after 45m0s\\n", "fail TestExtendedCorpus/ext003", "fail TestExtendedCorpus", "fail -",
			},
			want: []ExternalFinding{
				{Test: "TestExternalCorpus", Reason: "test_panicked", Actual: "panic: runtime error: index out of range [recovered]", Private: true},
				{Test: "TestExtendedCorpus/ext003", Reason: "test_timed_out", Actual: "panic: test timed out after 45m0s", Private: true},
			},
		},
		{
			name: "panic after a deviation",
			lines: []string{
				"run TestExternalCorpus", "pass TestExternalCorpus",
				"run TestExtendedCorpus", "run TestExtendedCorpus/a",
				"output TestExtendedCorpus/a " + marker("extended/a.tif", "a.tif", "overviews", "2", "1"),
				"output TestExtendedCorpus/a panic: assignment to entry in nil map\\n",
				"fail TestExtendedCorpus/a", "fail TestExtendedCorpus", "fail -",
			},
			want: []ExternalFinding{
				{Test: "TestExtendedCorpus/a", Reason: "reference_mismatch", File: "extended/a.tif", Case: "a.tif", Field: "overviews", Expected: "2", Actual: "1", Private: true},
				{Test: "TestExtendedCorpus/a", Reason: "test_panicked", Actual: "panic: assignment to entry in nil map", Private: true},
			},
		},
		{
			name: "package-level crash",
			lines: []string{
				"run TestExternalCorpus", "fail TestExternalCorpus",
				"run TestExtendedCorpus", "pass TestExtendedCorpus",
				"output - fatal error: concurrent map writes\\n", "fail -",
			},
			want: []ExternalFinding{
				{Test: "TestExternalCorpus", Reason: "test_failed", Actual: "(no output)", Private: true},
				{Test: "(package)", Reason: "test_panicked", Actual: "fatal error: concurrent map writes", Private: true},
			},
		},
		{
			name: "skipped test",
			lines: []string{
				"run TestExternalCorpus", "output TestExternalCorpus     external_test.go:30: gdalinfo not installed\\n", "skip TestExternalCorpus",
				"run TestExtendedCorpus", "pass TestExtendedCorpus", "pass -",
			},
			err: "TestExternalCorpus was skipped: external_test.go:30: gdalinfo not installed",
		},
		{
			name: "infrastructure markers",
			lines: []string{
				"run TestExternalCorpus",
				"output TestExternalCorpus " + infraMarker("testdata/external/a.tif", "outcome", "identical", "skip:gdal_failed"),
				"output TestExternalCorpus " + infraMarker("", "reference", "available", "gdalinfo not installed"),
				"fail TestExternalCorpus",
				"run TestExtendedCorpus", "pass TestExtendedCorpus", "fail -",
			},
			want: []ExternalFinding{
				{Test: "TestExternalCorpus", Reason: "outcome_changed", File: "testdata/external/a.tif", Field: "outcome", Expected: "identical", Actual: "skip:gdal_failed"},
				{Test: "TestExternalCorpus", Reason: "reference_unavailable", Field: "reference", Expected: "available", Actual: "gdalinfo not installed"},
			},
		},
		{
			name:  "missing test",
			lines: []string{"run TestExternalCorpus", "pass TestExternalCorpus", "pass -"},
			err:   "TestExtendedCorpus did not run",
		},
		{
			name:  "run cut short",
			lines: []string{"run TestExternalCorpus", "pass TestExternalCorpus", "run TestExtendedCorpus", "pass TestExtendedCorpus"},
			err:   "go test did not report a result for the package",
		},
		{
			name:  "no events",
			lines: nil,
			err:   "go test did not report a result for the package",
		},
		{
			name: "package failed without a failed test",
			lines: []string{
				"run TestExternalCorpus", "pass TestExternalCorpus", "run TestExtendedCorpus", "pass TestExtendedCorpus",
				"output - exit status 1\\n", "fail -",
			},
			err: "the package failed without a failed test",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := EvaluateExternalEvents(strings.NewReader(events(t, c.lines...)), externalTests)
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("error %v, want %q", err, c.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("findings\n%+v\nwant\n%+v", got, c.want)
			}
		})
	}
	if _, err := EvaluateExternalEvents(strings.NewReader("not json\n"), externalTests); err == nil {
		t.Error("malformed events accepted")
	}
}

// externalRun prepares the inputs of qa differential -mode external in a
// temporary directory: a checkout with one external file, an extended
// corpus with seed 7 and one case, versions that match the reference
// environment, and the events of the run.
type externalRun struct {
	dir, want, extended, versions, env, events, copies, private, plainOK, report string
}

func newExternalRun(t *testing.T, eventLines ...string) externalRun {
	t.Helper()
	dir := t.TempDir()
	r := externalRun{dir: dir, want: filepath.Join(dir, "repo"), extended: filepath.Join(dir, "extended"),
		versions: filepath.Join(dir, "versions.json"), env: filepath.Join(dir, "reference-env.txt"),
		events: filepath.Join(dir, "events.json"), copies: filepath.Join(dir, "inputs"), private: filepath.Join(dir, "private"),
		plainOK: filepath.Join(dir, "plain-ok"), report: filepath.Join(dir, "report-differential.json")}
	writeTree(t, r.want, "testdata/external/gdal/a.tif", "external input")
	writeTree(t, r.extended, "manifest.json", `{"seed": 7, "extended": true, "cases": [{"file": "ext000.tif"}]}`)
	writeTree(t, r.extended, "ext000.tif", "extended input")
	writeTree(t, dir, "versions.json", `{"gdal":"3.13.2","proj":"9.8.1","python":"3.14.4","pylerc":"4.3.1","libtiff":"4.7.0"}`)
	writeTree(t, dir, "reference-env.txt", "image x@sha256:00\ngdal 3.13.2\nproj 9.8.1\npython 3.14.4\npylerc 4.3.1\nlibtiff 4.7.0\n")
	writeTree(t, dir, "events.json", events(t, eventLines...))
	return r
}

func (r externalRun) args(extra ...string) []string {
	return append([]string{"-mode", "external", "-want", r.want, "-events", r.events, "-extended", r.extended, "-seed", "7",
		"-versions", r.versions, "-expect-env", r.env, "-copy-inputs", r.copies, "-private-dir", r.private, "-plain-ok", r.plainOK,
		"-report", r.report, "-commit", strings.Repeat("a", 40)}, extra...)
}

func (r externalRun) readReport(t *testing.T) Report {
	t.Helper()
	data, err := os.ReadFile(r.report)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := decodeReport(data)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func TestDifferentialExternal(t *testing.T) {
	t.Run("passed", func(t *testing.T) {
		r := newExternalRun(t, "run TestExternalCorpus", "pass TestExternalCorpus", "run TestExtendedCorpus", "pass TestExtendedCorpus", "pass -")
		if err := runDifferential(r.args()); err != nil {
			t.Fatal(err)
		}
		rep := r.readReport(t)
		if rep.Status != statusPassed || rep.Mode != "external" || rep.Category != categoryCode || len(rep.Items) != 0 {
			t.Errorf("report %+v", rep)
		}
		if !strings.Contains(rep.Reproduce, "--seed 7") {
			t.Errorf("reproduce %q lacks the seed", rep.Reproduce)
		}
		if _, err := os.Stat(r.copies); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("inputs copied after a passed run: %v", err)
		}
	})

	t.Run("deviations", func(t *testing.T) {
		r := newExternalRun(t)
		writeTree(t, r.dir, "events.json", events(t,
			"run TestExternalCorpus",
			"output TestExternalCorpus "+marker("testdata/external/gdal/a.tif", "a.tif", "checksum band 1", "1", "2"),
			"output TestExternalCorpus "+marker("testdata/external/../../secret", "x", "checksum band 1", "1", "2"),
			"output TestExternalCorpus "+marker("/etc/passwd", "y", "checksum band 1", "1", "2"),
			"output TestExternalCorpus "+marker("extended/../repo/testdata/external/gdal/a.tif", "z", "checksum band 1", "1", "2"),
			"fail TestExternalCorpus",
			"run TestExtendedCorpus", "run TestExtendedCorpus/ext000",
			"output TestExtendedCorpus/ext000 "+marker("extended/ext000.tif", "ext000.tif", "sha256", "aa", "bb"),
			"fail TestExtendedCorpus/ext000", "fail TestExtendedCorpus", "fail -"))
		if err := runDifferential(r.args()); !errors.Is(err, errGate) {
			t.Fatalf("error %v, want the gate to fail", err)
		}
		rep := r.readReport(t)
		if rep.Status != statusFailed || rep.Category != categoryCode || rep.Mode != "external" {
			t.Errorf("report %+v", rep)
		}
		var files []string
		for _, it := range rep.Items {
			files = append(files, it.File)
			if it.Reason != "reference_mismatch" {
				t.Errorf("item %+v", it)
			}
		}
		want := []string{"testdata/external/gdal/a.tif", "testdata/external/../../secret", "/etc/passwd",
			"extended/../repo/testdata/external/gdal/a.tif", "extended/ext000.tif"}
		if !slices.Equal(files, want) {
			t.Errorf("files %q, want %q", files, want)
		}
		if rep.Items[4].Name != "TestExtendedCorpus/ext000 ext000.tif sha256" || rep.Items[4].Expected != "aa" || rep.Items[4].Actual != "bb" {
			t.Errorf("extended item %+v", rep.Items[4])
		}
		// Only the inputs inside the external corpus and the extended
		// corpus are copied.
		for rel, content := range map[string]string{"testdata/external/gdal/a.tif": "external input", "extended/ext000.tif": "extended input"} {
			got, err := os.ReadFile(filepath.Join(r.copies, filepath.FromSlash(rel)))
			if err != nil || string(got) != content {
				t.Errorf("copy of %s: %q, %v", rel, got, err)
			}
		}
		var copied []string
		_ = filepath.WalkDir(r.copies, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				rel, _ := filepath.Rel(r.copies, p)
				copied = append(copied, filepath.ToSlash(rel))
			}
			return nil
		})
		if !slices.Equal(copied, []string{"extended/ext000.tif", "testdata/external/gdal/a.tif"}) {
			t.Errorf("copied %q", copied)
		}
		if !slices.Contains(rep.Artifacts, "inputs") || !slices.Contains(rep.Artifacts, "events.json") {
			t.Errorf("artifacts %q", rep.Artifacts)
		}
		// Reference mismatches alone may be published in plain.
		if _, err := os.Stat(r.plainOK); err != nil {
			t.Errorf("no plain-ok after reference mismatches only: %v", err)
		}
		if _, err := os.Stat(r.private); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("private directory written without a sensitive finding: %v", err)
		}
	})

	t.Run("sensitive findings are sealed", func(t *testing.T) {
		r := newExternalRun(t)
		writeTree(t, r.dir, "events.json", events(t,
			"run TestExternalCorpus",
			"output TestExternalCorpus "+marker("testdata/external/gdal/a.tif", "a.tif", "read", "readable (GDAL reads it)", "geotiff: invalid strip offset 123"),
			"output TestExternalCorpus "+marker("testdata/external/gdal/b.tif", "b.tif", "checksum band 1", "1", "2"),
			"fail TestExternalCorpus",
			"run TestExtendedCorpus", "run TestExtendedCorpus/ext000",
			"output TestExtendedCorpus/ext000 panic: runtime error: slice bounds out of range\\n",
			"output TestExtendedCorpus/ext000 goroutine 7 [running]: geotiff.decodeStrip(...) extended/ext000.tif\\n",
			"fail TestExtendedCorpus/ext000", "fail TestExtendedCorpus", "fail -"))
		writeTree(t, r.want, "testdata/external/gdal/b.tif", "plain input")
		out := captureStdout(t, func() {
			if err := runDifferential(r.args()); !errors.Is(err, errGate) {
				t.Fatalf("error %v", err)
			}
		})
		rep := r.readReport(t)
		if rep.Status != statusFailed || rep.Category != categorySecurity {
			t.Errorf("status %s category %s, want failed security", rep.Status, rep.Category)
		}
		data, _ := os.ReadFile(r.report)
		for _, secret := range []string{"a.tif", "invalid strip offset", "panic:", "goroutine", "decodeStrip", "ext000"} {
			if strings.Contains(string(data), secret) {
				t.Errorf("the report quotes %q:\n%s", secret, data)
			}
			if strings.Contains(out, secret) {
				t.Errorf("the output quotes %q:\n%s", secret, out)
			}
		}
		var names []string
		for _, it := range rep.Items {
			names = append(names, it.Name+" "+it.Reason)
		}
		// The panic makes every deviation of the run private, also the
		// plain mismatch of b.tif in another test.
		want := []string{"finding-1 library_error", "finding-2 reference_mismatch", "finding-3 test_panicked"}
		if !slices.Equal(names, want) {
			t.Errorf("items %q, want %q", names, want)
		}
		if _, err := os.Stat(r.plainOK); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("plain-ok written for a run with a sensitive finding: %v", err)
		}
		// The private manifest maps the identifiers to the details and
		// holds the input of the library error.
		pm, err := os.ReadFile(filepath.Join(r.private, "findings.json"))
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range []string{`"id": "finding-1"`, "invalid strip offset", `"id": "finding-2"`, "slice bounds out of range"} {
			if !strings.Contains(string(pm), s) {
				t.Errorf("the private manifest lacks %q:\n%s", s, pm)
			}
		}
		if got, err := os.ReadFile(filepath.Join(r.private, "inputs/testdata/external/gdal/a.tif")); err != nil || string(got) != "external input" {
			t.Errorf("private input: %q, %v", got, err)
		}
		// No input is copied in plain.
		if _, err := os.Stat(filepath.Join(r.copies, "testdata/external/gdal/a.tif")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the input of a library error is copied in plain: %v", err)
		}
	})

	t.Run("deviation then panic is sealed", func(t *testing.T) {
		r := newExternalRun(t)
		writeTree(t, r.dir, "events.json", events(t,
			"run TestExternalCorpus", "pass TestExternalCorpus",
			"run TestExtendedCorpus", "run TestExtendedCorpus/a",
			"output TestExtendedCorpus/a "+marker("extended/ext000.tif", "ext000.tif", "overviews", "2", "1"),
			"output TestExtendedCorpus/a panic: assignment to entry in nil map\\n",
			"output TestExtendedCorpus/a goroutine 9 [running]:\\n",
			"fail TestExtendedCorpus/a", "fail TestExtendedCorpus", "fail -"))
		if err := runDifferential(r.args()); !errors.Is(err, errGate) {
			t.Fatalf("error %v", err)
		}
		rep := r.readReport(t)
		if rep.Category != categorySecurity {
			t.Errorf("category %s, want security", rep.Category)
		}
		// The deviation of the crashed subtest is private as well.
		for _, it := range rep.Items {
			if it.File != "" || !strings.HasPrefix(it.Name, "finding-") {
				t.Errorf("public item next to a crash of the same test: %+v", it)
			}
		}
		if _, err := os.Stat(r.plainOK); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("plain-ok written for a run with a panic: %v", err)
		}
	})

	t.Run("crash text anywhere blocks plain-ok", func(t *testing.T) {
		// A crash line that no test owns and the classification would not
		// see still keeps the events private.
		r := newExternalRun(t)
		writeTree(t, r.dir, "events.json", events(t,
			"run TestExternalCorpus", "pass TestExternalCorpus", "run TestExtendedCorpus", "pass TestExtendedCorpus",
			"output - test timed out while cleaning up\\n", "pass -"))
		_ = runDifferential(r.args())
		if _, err := os.Stat(r.plainOK); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("plain-ok written although the events hold crash text: %v", err)
		}
	})

	t.Run("evaluation error writes no plain-ok", func(t *testing.T) {
		r := newExternalRun(t, "run TestExternalCorpus", "output TestExternalCorpus still running\\n")
		if err := runDifferential(r.args()); err == nil || errors.Is(err, errGate) {
			t.Fatalf("error %v", err)
		}
		if _, err := os.Stat(r.plainOK); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("plain-ok written after an evaluation error: %v", err)
		}
	})

	t.Run("symbolic link input is not copied", func(t *testing.T) {
		r := newExternalRun(t)
		link := filepath.Join(r.want, "testdata/external/gdal/link.tif")
		if err := os.Symlink(filepath.Join(r.dir, "versions.json"), link); err != nil {
			t.Fatal(err)
		}
		writeTree(t, r.dir, "events.json", events(t,
			"run TestExternalCorpus", "output TestExternalCorpus "+marker("testdata/external/gdal/link.tif", "link.tif", "checksum band 1", "1", "2"),
			"fail TestExternalCorpus", "run TestExtendedCorpus", "pass TestExtendedCorpus", "fail -"))
		if err := runDifferential(r.args()); !errors.Is(err, errGate) {
			t.Fatalf("error %v", err)
		}
		if _, err := os.Lstat(filepath.Join(r.copies, "testdata/external/gdal/link.tif")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("link copied: %v", err)
		}
	})

	t.Run("infrastructure category", func(t *testing.T) {
		r := newExternalRun(t)
		writeTree(t, r.dir, "events.json", events(t,
			"run TestExternalCorpus", "output TestExternalCorpus "+infraMarker("testdata/external/gdal/a.tif", "outcome", "identical", "lossy"),
			"fail TestExternalCorpus", "run TestExtendedCorpus", "pass TestExtendedCorpus", "fail -"))
		if err := runDifferential(r.args()); !errors.Is(err, errGate) {
			t.Fatalf("error %v", err)
		}
		rep := r.readReport(t)
		if rep.Status != statusFailed || rep.Category != categoryInfrastructure || len(rep.Items) != 1 || rep.Items[0].Reason != "outcome_changed" {
			t.Errorf("report %+v", rep)
		}
		// A deviation next to it makes the category code.
		writeTree(t, r.dir, "events.json", events(t,
			"run TestExternalCorpus", "output TestExternalCorpus "+infraMarker("testdata/external/gdal/a.tif", "outcome", "identical", "lossy"),
			"output TestExternalCorpus "+marker("testdata/external/gdal/b.tif", "b.tif", "checksum band 1", "1", "2"),
			"fail TestExternalCorpus", "run TestExtendedCorpus", "pass TestExtendedCorpus", "fail -"))
		_ = runDifferential(r.args())
		if rep := r.readReport(t); rep.Category != categoryCode {
			t.Errorf("category %s with a deviation, want code", rep.Category)
		}
	})

	t.Run("symbolic link directory is not followed", func(t *testing.T) {
		r := newExternalRun(t)
		outside := filepath.Join(r.dir, "outside")
		writeTree(t, outside, "secret.tif", "outside the corpus")
		if err := os.Symlink(outside, filepath.Join(r.want, "testdata/external/linked")); err != nil {
			t.Fatal(err)
		}
		writeTree(t, r.dir, "events.json", events(t,
			"run TestExternalCorpus", "output TestExternalCorpus "+marker("testdata/external/linked/secret.tif", "secret.tif", "checksum band 1", "1", "2"),
			"fail TestExternalCorpus", "run TestExtendedCorpus", "pass TestExtendedCorpus", "fail -"))
		if err := runDifferential(r.args()); !errors.Is(err, errGate) {
			t.Fatalf("error %v", err)
		}
		if _, err := os.Lstat(filepath.Join(r.copies, "testdata/external/linked/secret.tif")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("file behind a linked directory copied: %v", err)
		}
	})

	infra := func(name, want string, modify func(r *externalRun) []string) {
		t.Run(name, func(t *testing.T) {
			r := newExternalRun(t, "run TestExternalCorpus", "pass TestExternalCorpus", "run TestExtendedCorpus", "pass TestExtendedCorpus", "pass -")
			args := modify(&r)
			err := runDifferential(args)
			if err == nil || errors.Is(err, errGate) || !strings.Contains(err.Error(), want) {
				t.Fatalf("error %v, want an evaluation error with %q", err, want)
			}
			rep := r.readReport(t)
			if rep.Status != statusError || rep.Category != categoryInfrastructure || rep.Mode != "external" {
				t.Errorf("report %+v", rep)
			}
		})
	}
	infra("tool version differs", "proj 9.7.0, want 9.8.1", func(r *externalRun) []string {
		writeTree(t, r.dir, "versions.json", `{"gdal":"3.13.2","proj":"9.7.0","python":"3.14.4","pylerc":"4.3.1","libtiff":"4.7.0"}`)
		return r.args()
	})
	infra("versions missing", "versions.json", func(r *externalRun) []string {
		_ = os.Remove(r.versions)
		return r.args()
	})
	infra("events missing", "events.json", func(r *externalRun) []string {
		_ = os.Remove(r.events)
		return r.args()
	})
	infra("test skipped", "TestExtendedCorpus was skipped", func(r *externalRun) []string {
		writeTree(t, r.dir, "events.json", events(t, "run TestExternalCorpus", "pass TestExternalCorpus", "run TestExtendedCorpus", "skip TestExtendedCorpus", "pass -"))
		return r.args()
	})
	infra("extended manifest missing", "manifest.json", func(r *externalRun) []string {
		_ = os.Remove(filepath.Join(r.extended, "manifest.json"))
		return r.args()
	})
	infra("seed differs", "seed 7, the extended corpus has seed 8", func(r *externalRun) []string {
		writeTree(t, r.extended, "manifest.json", `{"seed": 8, "extended": true, "cases": [{"file": "ext000.tif"}]}`)
		return r.args()
	})
	infra("extended corpus empty", "no cases", func(r *externalRun) []string {
		writeTree(t, r.extended, "manifest.json", `{"seed": 7, "extended": true, "cases": []}`)
		return r.args()
	})
	infra("seed malformed", "-seed", func(r *externalRun) []string {
		return append(r.args(), "-seed", "7x")
	})
	infra("private directory missing", "-private-dir", func(r *externalRun) []string {
		args := r.args()
		for i, a := range args {
			if a == "-private-dir" {
				args = append(args[:i], args[i+2:]...)
				break
			}
		}
		return args
	})
	infra("regeneration flag in external mode", "-got", func(r *externalRun) []string {
		return append(r.args(), "-got", r.dir)
	})

	t.Run("unknown mode", func(t *testing.T) {
		r := newExternalRun(t)
		args := r.args()
		args[1] = "weekly"
		if err := runDifferential(args); err == nil || errors.Is(err, errGate) {
			t.Fatalf("error %v", err)
		}
	})
}

func TestReportMode(t *testing.T) {
	r := validReport()
	r.Gate, r.Category, r.Mode = "differential", categoryCode, "external"
	data, err := encodeReport(r)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"mode": "external"`) {
		t.Errorf("mode not encoded:\n%s", data)
	}
	if _, err := decodeReport(data); err != nil {
		t.Fatal(err)
	}
	// The field is omitted without a mode, so the reports of the other
	// gates keep their form.
	if data, err := encodeReport(validReport()); err != nil || strings.Contains(string(data), "mode") {
		t.Errorf("report without mode: %s, %v", data, err)
	}
	for name, modify := range map[string]func(r *Report){
		"mode of another gate": func(r *Report) { r.Gate = "coverage" },
		"unknown mode":         func(r *Report) { r.Mode = "weekly" },
	} {
		bad := r
		modify(&bad)
		if err := validateReport(bad); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// captureStdout returns what f prints on standard output.
func captureStdout(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	done := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	defer func() { os.Stdout = old }()
	f()
	_ = w.Close()
	os.Stdout = old
	return <-done
}

// TestExternalEventsRealRuns evaluates the events of real go test -json
// runs of toy tests in a temporary module: a goroutine panic and the
// timeout of go test leave the running test without a final event, and a
// deviation printed before the crash stays private.
func TestExternalEventsRealRuns(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs toy modules")
	}
	const dev = `t.Error("` + deviationMarker + `{\"file\":\"extended/a.tif\",\"case\":\"a.tif\",\"field\":\"sha256\",\"expected\":\"aa\",\"actual\":\"bb\"}")`
	for _, c := range []struct {
		name, body string
		args       []string
		want       []string // reason and private flag of each finding
	}{
		{
			name: "goroutine panic",
			body: `func TestExternalCorpus(t *testing.T) { go func() { panic("boom") }(); time.Sleep(5 * time.Second) }
func TestExtendedCorpus(t *testing.T) {}`,
			want: []string{"test_panicked true"},
		},
		{
			name: "go test timeout",
			body: `func TestExternalCorpus(t *testing.T) {}
func TestExtendedCorpus(t *testing.T) { t.Run("a", func(t *testing.T) { time.Sleep(30 * time.Second) }) }`,
			args: []string{"-timeout", "2s"},
			want: []string{"test_timed_out true"},
		},
		{
			name: "subtest deviation then panic",
			body: `func TestExternalCorpus(t *testing.T) {}
func TestExtendedCorpus(t *testing.T) {
	t.Run("a", func(t *testing.T) { ` + dev + ` })
	t.Run("b", func(t *testing.T) { ` + dev + `; panic("boom") })
}`,
			want: []string{"test_panicked true", "reference_mismatch true", "reference_mismatch true"},
		},
		{
			name: "deviation then goroutine panic",
			body: `func TestExternalCorpus(t *testing.T) {}
func TestExtendedCorpus(t *testing.T) {
	t.Run("a", func(t *testing.T) { ` + dev + `; go func() { panic("boom") }(); time.Sleep(5 * time.Second) })
}`,
			want: []string{"reference_mismatch true", "test_panicked true"},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			writeTree(t, dir, "go.mod", "module toy\n\ngo 1.21\n")
			writeTree(t, dir, "toy_test.go", "package toy\n\nimport (\n\t\"testing\"\n\t\"time\"\n)\n\nvar _ = time.Second\n\n"+c.body+"\n")
			cmd := exec.Command("go", append([]string{"test", "-json", "-count=1"}, append(c.args, ".")...)...)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "GOFLAGS=", "GOTOOLCHAIN=local", "GOWORK=off")
			out, _ := cmd.Output()
			got, err := EvaluateExternalEvents(bytes.NewReader(out), externalTests)
			if err != nil {
				t.Fatalf("error %v, want the crash findings\n%s", err, out)
			}
			var reasons []string
			for _, f := range got {
				reasons = append(reasons, fmt.Sprintf("%s %t", f.Reason, f.Private))
			}
			if !slices.Equal(reasons, c.want) {
				t.Errorf("findings %q, want %q\n%s", reasons, c.want, out)
			}
			if !eventsShowCrash(out) {
				t.Error("the plain-ok guard misses the crash")
			}
		})
	}
}

// TestCrashText checks the crash patterns, among them a goroutine dump
// that follows two finished tests.
func TestCrashText(t *testing.T) {
	for line, want := range map[string]string{
		"panic: boom":                             "test_panicked",
		"fatal error: concurrent map writes":      "test_panicked",
		"goroutine 7 [running]:":                  "test_panicked",
		"panic: test timed out after 30m0s":       "test_timed_out",
		"*** Test killed with quit: ran too long": "test_timed_out",
		"SIGQUIT: quit":                           "test_timed_out",
		"the goroutine 7 [running] count":         "",
		"ok  toy 0.1s":                            "",
	} {
		var b strings.Builder
		b.WriteString(line + "\n")
		if got, _ := crashLine(&b); got != want {
			t.Errorf("%q: %q, want %q", line, got, want)
		}
	}
	got, err := EvaluateExternalEvents(strings.NewReader(events(t,
		"run TestExternalCorpus", "pass TestExternalCorpus", "run TestExtendedCorpus", "pass TestExtendedCorpus",
		"output - goroutine 7 [running]:\\n", "output - main.leak()\\n", "fail -")), externalTests)
	if err != nil || len(got) != 1 || got[0].Reason != "test_panicked" || !got[0].Private {
		t.Errorf("goroutine dump after the tests: %+v, %v", got, err)
	}
}

// TestDifferentialExternalNotRun: when a step before the tests failed,
// qa differential -mode external -not-run STEP writes an error report
// with the category infrastructure that names the step and reads no
// other input; an invalid step name and -not-run with other inputs or
// without -mode external are usage errors.
func TestDifferentialExternalNotRun(t *testing.T) {
	dir := t.TempDir()
	rp := filepath.Join(dir, "report.json")
	err := runDifferential([]string{"-mode", "external", "-not-run", "seed", "-report", rp, "-commit", testSHA})
	if err == nil || errors.Is(err, errGate) || !strings.Contains(err.Error(), "the step seed failed") {
		t.Fatalf("error %v, want an error naming the step", err)
	}
	rep := readGateReport(t, rp)
	if rep.Status != statusError || rep.Category != categoryInfrastructure || rep.Mode != "external" || rep.Complete ||
		len(rep.Items) != 1 || rep.Items[0].Reason != "evaluation_error" || !strings.Contains(rep.Items[0].Actual, "the step seed failed") {
		t.Errorf("report %+v", rep)
	}
	if !strings.Contains(rep.Reproduce, "sh testdata/fetch.sh") || !strings.Contains(rep.Reproduce, "--seed <seed>") ||
		!strings.Contains(rep.Reproduce, "TestExternalCorpus|TestExtendedCorpus") {
		t.Errorf("reproduce %q, want the command of the external run", rep.Reproduce)
	}
	for _, args := range [][]string{
		{"-mode", "external", "-not-run", "Seed; rm"},
		{"-mode", "external", "-not-run", ""},
		{"-not-run", "seed"},
		{"-mode", "external", "-not-run", "seed", "-events", filepath.Join(dir, "events.json")},
	} {
		err := runDifferential(append(args, "-report", rp, "-commit", testSHA))
		if err == nil || strings.Contains(err.Error(), "the step seed failed") {
			t.Errorf("%q: error %v, want a usage error", args, err)
		}
	}
}
