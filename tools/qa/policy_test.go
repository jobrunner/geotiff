package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const testSurfaces = `
# comment
quality   .github/quality/coverage.txt
quality   .github/quality/mutation.txt
quality   .github/quality/bench.txt
selection .github/quality/mutation-select.txt
workflow  .github/workflows/**
qa_tool   tools/qa/**
script    scripts/**
fixtures  testdata/**
fixtures  **/testdata/**
`

func memRead(files map[string]string) ReadFunc {
	return func(rev, path string) ([]byte, error) {
		v, ok := files[rev+":"+path]
		if !ok {
			return nil, errors.New("missing " + rev + ":" + path)
		}
		return []byte(v), nil
	}
}

func TestParseSurfaces(t *testing.T) {
	s, err := ParseSurfaces(strings.NewReader(testSurfaces))
	if err != nil || len(s) != 9 || s[0] != (Surface{"quality", ".github/quality/coverage.txt"}) {
		t.Fatalf("got %v, %v", s, err)
	}
	for _, bad := range []string{"bogus x\n", "quality\n", "quality a b\n"} {
		if _, err := ParseSurfaces(strings.NewReader(bad)); err == nil {
			t.Errorf("%q: want error", bad)
		}
	}
}

func TestEvaluatePolicy(t *testing.T) {
	surfaces, _ := ParseSurfaces(strings.NewReader(testSurfaces))
	mut := func(v string) string { return "codec " + v + "\n" }
	tests := []struct {
		name    string
		changes []Change
		files   map[string]string
		reasons []string
		auth    bool
		wantErr bool
	}{
		{"code_only", []Change{{'M', "codec/lzw.go", ""}},
			map[string]string{"B:codec/lzw.go": "x := 1\n", "H:codec/lzw.go": "x := 2\n"}, nil, false, false},
		{"floor_raised", []Change{{'M', ".github/quality/mutation.txt", ""}},
			map[string]string{"B:.github/quality/mutation.txt": mut("80 70"), "H:.github/quality/mutation.txt": mut("81 70")},
			[]string{"floor_raised"}, false, false},
		{"floor_lowered", []Change{{'M', ".github/quality/mutation.txt", ""}},
			map[string]string{"B:.github/quality/mutation.txt": mut("80 70"), "H:.github/quality/mutation.txt": mut("79 70")},
			[]string{"floor_lowered"}, true, false},
		{"workflow_changed", []Change{{'M', ".github/workflows/policy.yml", ""}},
			map[string]string{"B:.github/workflows/policy.yml": "a\n", "H:.github/workflows/policy.yml": "b\n"},
			[]string{"control_surface_changed"}, true, false},
		{"workflow_added", []Change{{'A', ".github/workflows/x.yml", ""}},
			map[string]string{"H:.github/workflows/x.yml": "b\n"}, []string{"control_surface_changed"}, true, false},
		{"qa_tool", []Change{{'M', "tools/qa/select.go", ""}},
			map[string]string{"B:tools/qa/select.go": "a\n", "H:tools/qa/select.go": "b\n"},
			[]string{"control_surface_changed"}, true, false},
		{"fixture_added", []Change{{'A', "testdata/gdal/new.tif", ""}},
			map[string]string{"H:testdata/gdal/new.tif": "b"}, nil, false, false},
		{"fixture_deleted", []Change{{'D', "lerc/testdata/gen/a.lerc2", ""}},
			map[string]string{"B:lerc/testdata/gen/a.lerc2": "b"}, []string{"fixture_changed"}, true, false},
		{"nolint_added", []Change{{'M', "codec/lzw.go", ""}},
			map[string]string{"B:codec/lzw.go": "x := y\n", "H:codec/lzw.go": "x := y //nolint:gosec\n"},
			[]string{"exception_added"}, true, false},
		{"skip_added", []Change{{'M', "tile/tile_test.go", ""}},
			map[string]string{"B:tile/tile_test.go": "a\n", "H:tile/tile_test.go": "a\n\tt.Skip(\"flaky\")\n"},
			[]string{"exception_added"}, true, false},
		{"skip_in_non_test", []Change{{'M', "tile/tile.go", ""}},
			map[string]string{"B:tile/tile.go": "a\n", "H:tile/tile.go": "a\n\tt.Skip(\"flaky\")\n"}, nil, false, false},
		{"nolint_kept", []Change{{'M', "codec/lzw.go", ""}},
			map[string]string{"B:codec/lzw.go": "x := y //nolint:gosec\n", "H:codec/lzw.go": "x := y //nolint:gosec\nz := 1\n"},
			nil, false, false},
		{"nosec_and_gosec_added", []Change{{'A', "a.go", ""}},
			map[string]string{"H:a.go": "a := 1 // #nosec G104\nb := 2 //gosec:disable G104\n"},
			[]string{"exception_added", "exception_added"}, true, false},
		{"rename_out_of_surface", []Change{{'R', "mutation.sh", "scripts/mutation.sh"}},
			map[string]string{"B:scripts/mutation.sh": "a\n", "H:mutation.sh": "a\n"},
			[]string{"control_surface_changed"}, true, false},
		{"rename_quality", []Change{{'R', "x.txt", ".github/quality/coverage.txt"}},
			map[string]string{"B:.github/quality/coverage.txt": "a 1\n", "H:x.txt": "a 1\n"},
			[]string{"file_removed"}, true, false},
		{"read_error", []Change{{'M', "codec/lzw.go", ""}}, map[string]string{}, nil, false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := EvaluatePolicy(tt.changes, memRead(tt.files), surfaces, "B", "H")
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v", err)
			}
			if tt.wantErr {
				return
			}
			var reasons []string
			auth := false
			for _, f := range got {
				reasons = append(reasons, f.Reason)
				auth = auth || f.NeedsAuth
			}
			if !slices.Equal(reasons, tt.reasons) || auth != tt.auth {
				t.Errorf("reasons %v auth %v, want %v %v (%+v)", reasons, auth, tt.reasons, tt.auth, got)
			}
		})
	}
}

func TestExceptionDetail(t *testing.T) {
	surfaces, _ := ParseSurfaces(strings.NewReader(testSurfaces))
	got, err := EvaluatePolicy([]Change{{'M', "a.go", ""}},
		memRead(map[string]string{"B:a.go": "", "H:a.go": "\t x := y //nolint:gosec  \n"}), surfaces, "B", "H")
	if err != nil || len(got) != 1 || got[0].Detail != "x := y //nolint:gosec" || got[0].Kind != "exception" {
		t.Fatalf("%+v %v", got, err)
	}
}

func gitCmd(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func gitRev(t *testing.T, dir string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func TestRunPolicyGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not in PATH")
	}
	for _, tc := range []struct {
		name, head string
		wantGate   bool
		conclusion string
		reason     string
	}{
		{"lowered", "codec 79 70\n", true, "failure", "floor_lowered"},
		{"raised", "codec 81 70\n", false, "success", "floor_raised"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			gitCmd(t, dir, "init", "-q")
			file := filepath.Join(dir, ".github/quality/mutation.txt")
			if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
				t.Fatal(err)
			}
			write := func(p, s string) {
				if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			write(file, "codec 80 70\n")
			gitCmd(t, dir, "add", ".")
			gitCmd(t, dir, "commit", "-q", "-m", "a")
			base := gitRev(t, dir)
			write(file, tc.head)
			gitCmd(t, dir, "commit", "-q", "-am", "b")
			head := gitRev(t, dir)

			changes := filepath.Join(dir, "..", filepath.Base(dir)+".changes")
			write(changes, "M\x00.github/quality/mutation.txt\x00")
			surf := filepath.Join(t.TempDir(), "surfaces.txt")
			write(surf, testSurfaces)
			out := filepath.Join(t.TempDir(), "report.json")

			err := runPolicy([]string{"-repo", dir, "-base", base, "-head", head, "-changes", changes, "-surfaces", surf, "-out", out})
			if tc.wantGate != errors.Is(err, errGate) || (!tc.wantGate && err != nil) {
				t.Fatalf("err = %v", err)
			}
			data, rerr := os.ReadFile(out) //nolint:gosec // G304: path built by the test
			if rerr != nil {
				t.Fatal(rerr)
			}
			var rep PolicyReport
			if err := json.Unmarshal(data, &rep); err != nil {
				t.Fatal(err)
			}
			if rep.Conclusion != tc.conclusion || len(rep.Findings) != 1 || rep.Findings[0].Reason != tc.reason ||
				rep.SchemaVersion != 1 || rep.BaseSHA != base || rep.HeadSHA != head {
				t.Errorf("%+v", rep)
			}
			if !strings.Contains(string(data), `"authorized_by": []`) {
				t.Errorf("authorized_by not []: %s", data)
			}
		})
	}
}

func TestRunPolicyErrors(t *testing.T) {
	err := runPolicy([]string{"-base", "a"})
	if err == nil || errors.Is(err, errGate) {
		t.Errorf("want usage error, got %v", err)
	}
	err = runPolicy([]string{"-base", "a", "-head", "b", "-changes", "/nonexistent", "-surfaces", "/nonexistent", "-out", "/nonexistent/x"})
	if err == nil || errors.Is(err, errGate) {
		t.Errorf("want read error, got %v", err)
	}
}
