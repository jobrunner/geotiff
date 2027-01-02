package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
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

func regularMode(string, string) (string, error) { return "100644", nil }

func TestSymlinks(t *testing.T) {
	surfaces, _ := ParseSurfaces(strings.NewReader(testSurfaces))
	files := map[string]string{"H:codec/impl.go": "testdata/impl.txt\n", "B:codec/impl.go": "package codec\n"}
	link := func(string, string) (string, error) { return "120000", nil }
	for _, st := range []byte{'A', 'T', 'M'} {
		got, err := EvaluatePolicy([]Change{{st, "codec/impl.go", ""}}, memRead(files), link, surfaces, "B", "H")
		if err != nil || len(got) != 1 || got[0].Reason != "symlink_changed" || got[0].Kind != "symlink" || !got[0].NeedsAuth || got[0].Detail != "testdata/impl.txt" {
			t.Errorf("%c: %+v %v", st, got, err)
		}
	}
	got, err := EvaluatePolicy([]Change{{'T', "codec/impl.go", ""}}, memRead(files), regularMode, surfaces, "B", "H")
	if err != nil || len(got) != 0 {
		t.Errorf("regular file: %+v %v", got, err)
	}
	bad := func(string, string) (string, error) { return "", errors.New("boom") }
	if _, err := EvaluatePolicy([]Change{{'A', "codec/impl.go", ""}}, memRead(files), bad, surfaces, "B", "H"); err == nil {
		t.Error("mode error: want error")
	}
	got, err = EvaluatePolicy([]Change{{'D', "codec/impl.go", ""}}, memRead(files), bad, surfaces, "B", "H")
	if err != nil || len(got) != 0 {
		t.Errorf("deleted file reads no mode: %+v %v", got, err)
	}
}

func TestLintIgnoreAdded(t *testing.T) {
	surfaces, _ := ParseSurfaces(strings.NewReader(testSurfaces))
	got, err := EvaluatePolicy([]Change{{'A', "a.go", ""}}, memRead(map[string]string{"H:a.go": "//lint:ignore SA1019 x\n"}), regularMode, surfaces, "B", "H")
	if err != nil || len(got) != 1 || got[0].Reason != "exception_added" {
		t.Errorf("%+v %v", got, err)
	}
}

func TestPolicyMarkdown(t *testing.T) {
	md := policyMarkdown(PolicyReport{BaseSHA: "b", HeadSHA: "h", Conclusion: "failure",
		Findings: []Finding{{Path: "a.go", Kind: "exception", Reason: "exception_added", Detail: `x |\| y\` + "\n" + `z`, NeedsAuth: true}}})
	var row string
	for _, l := range strings.Split(md, "\n") {
		if strings.HasPrefix(l, "| a.go") {
			row = l
		}
	}
	if row == "" || strings.Contains(row, "\n") || !strings.Contains(row, `x \|\\\| y\\ z`) {
		t.Errorf("row %q", row)
	}
	if !strings.HasSuffix(md, "Conclusion: failure\n") {
		t.Errorf("no conclusion: %q", md)
	}
}

func TestPolicyMarkdownAuthorized(t *testing.T) {
	for _, tc := range []struct {
		by   []string
		want string
	}{
		{nil, "Authorized by: none\n"},
		{[]string{"a", "b"}, "Authorized by: a, b\n"},
	} {
		if md := policyMarkdown(PolicyReport{AuthorizedBy: tc.by, Conclusion: "success"}); !strings.Contains(md, tc.want) {
			t.Errorf("%q lacks %q", md, tc.want)
		}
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
		{"skip_with_space", []Change{{'M', "tile/tile_test.go", ""}},
			map[string]string{"B:tile/tile_test.go": "a\n", "H:tile/tile_test.go": "a\n\tt.Skip (\"x\")\n\tt. Skipf\t(\"%d\", 1)\n\tt.SkipNow  ()\n"},
			[]string{"exception_added", "exception_added", "exception_added"}, true, false},
		{"skip_lookalike", []Change{{'M', "tile/tile_test.go", ""}},
			map[string]string{"B:tile/tile_test.go": "a\n", "H:tile/tile_test.go": "a\n\tt.Skipped()\n\tt.SkipNowish()\n"},
			nil, false, false},
		{"skip_in_non_test", []Change{{'M', "tile/tile.go", ""}},
			map[string]string{"B:tile/tile.go": "a\n", "H:tile/tile.go": "a\n\tt.Skip(\"flaky\")\n"}, nil, false, false},
		{"nolint_kept", []Change{{'M', "codec/lzw.go", ""}},
			map[string]string{"B:codec/lzw.go": "a := 0\n\nx := y //nolint:gosec\n\nz := 1\n", "H:codec/lzw.go": "a := 1\n\nx := y //nolint:gosec\n\nz := 2\nw := 3\n"},
			nil, false, false},
		{"nolint_swapped_with_next_line", []Change{{'M', "codec/lzw.go", ""}},
			map[string]string{"B:codec/lzw.go": "//nolint:gosec\nx := a()\ny := b()\n", "H:codec/lzw.go": "x := a()\n//nolint:gosec\ny := b()\n"},
			[]string{"exception_added"}, true, false},
		{"nolint_swapped_with_previous_line", []Change{{'M', "codec/lzw.go", ""}},
			map[string]string{"B:codec/lzw.go": "x := a()\n//nolint:gosec\ny := b()\n", "H:codec/lzw.go": "//nolint:gosec\nx := a()\ny := b()\n"},
			[]string{"exception_added"}, true, false},
		{"edit_next_to_nolint", []Change{{'M', "codec/lzw.go", ""}},
			map[string]string{"B:codec/lzw.go": "//nolint:gosec\nx := a()\n", "H:codec/lzw.go": "//nolint:gosec\nx := a(1)\n"},
			[]string{"exception_added"}, true, false},
		{"nolint_moved", []Change{{'M', "codec/lzw.go", ""}},
			map[string]string{
				"B:codec/lzw.go": "package codec\n\n//nolint:gosec\nfunc A() {\n\ta()\n}\n\nfunc B() {\n\tb()\n}\n",
				"H:codec/lzw.go": "package codec\n\nfunc A() {\n\ta()\n}\n\n//nolint:gosec\nfunc B() {\n\tb()\n}\n"},
			[]string{"exception_added"}, true, false},
		{"skip_moved", []Change{{'M', "tile/tile_test.go", ""}},
			map[string]string{
				"B:tile/tile_test.go": "func TestA(t *testing.T) {\n\tt.Skip(\"x\")\n\ta()\n}\n\nfunc TestB(t *testing.T) {\n\tb()\n}\n",
				"H:tile/tile_test.go": "func TestA(t *testing.T) {\n\ta()\n}\n\nfunc TestB(t *testing.T) {\n\tt.Skip(\"x\")\n\tb()\n}\n"},
			[]string{"exception_added"}, true, false},
		{"nolint_kept_crlf", []Change{{'M', "codec/lzw.go", ""}},
			map[string]string{"B:codec/lzw.go": "x := y //nolint:gosec\r\n\r\nz := 1\r\n", "H:codec/lzw.go": "x := y //nolint:gosec\r\n\r\nz := 2\r\n"},
			nil, false, false},
		{"nolint_crlf_to_lf", []Change{{'M', "codec/lzw.go", ""}},
			map[string]string{"B:codec/lzw.go": "x := y //nolint:gosec\r\n", "H:codec/lzw.go": "x := y //nolint:gosec\n"},
			[]string{"exception_added"}, true, false},
		{"nosec_and_gosec_added", []Change{{'A', "a.go", ""}},
			map[string]string{"H:a.go": "a := 1 // #nosec G104\nb := 2 //gosec:disable G104\n"},
			[]string{"exception_added", "exception_added"}, true, false},
		{"rename_out_of_surface", []Change{{'R', "mutation.sh", "scripts/mutation.sh"}},
			map[string]string{"B:scripts/mutation.sh": "a\n", "H:mutation.sh": "a\n"},
			[]string{"control_surface_changed"}, true, false},
		{"rename_quality", []Change{{'R', "x.txt", ".github/quality/coverage.txt"}},
			map[string]string{"B:.github/quality/coverage.txt": "a 1\n", "H:x.txt": "a 1\n"},
			[]string{"file_removed"}, true, false},
		{"gomod_require_bump", []Change{{'M', "go.mod", ""}},
			map[string]string{"B:go.mod": "module m\n\nrequire x.org/a v1.0.0\n", "H:go.mod": "module m\n\nrequire x.org/a v1.1.0\n"},
			nil, false, false},
		{"gomod_require_block_bump", []Change{{'M', "go.mod", ""}},
			map[string]string{"B:go.mod": "module m\n\nrequire (\n\tx.org/a v1.0.0\n)\n", "H:go.mod": "module m\n\nrequire (\n\tx.org/a v1.1.0\n\tx.org/b v0.1.0\n)\ngo 1.26\n"},
			nil, false, false},
		{"gomod_replace_added", []Change{{'M', "go.mod", ""}},
			map[string]string{"B:go.mod": "module m\n", "H:go.mod": "module m\n\nreplace x.org/a => ../a\n"},
			[]string{"exception_added"}, true, false},
		{"gomod_replace_changed", []Change{{'M', "go.mod", ""}},
			map[string]string{"B:go.mod": "module m\nreplace x.org/a => x.org/a v1.0.0\n", "H:go.mod": "module m\nreplace x.org/a => ./sub\n"},
			[]string{"exception_added"}, true, false},
		{"gomod_nested_module_replace", []Change{{'A', "sub/go.mod", ""}},
			map[string]string{"H:sub/go.mod": "module m/sub\nreplace x.org/a => ../a\n"},
			[]string{"exception_added"}, true, false},
		{"gomod_toolchain_added", []Change{{'M', "go.mod", ""}},
			map[string]string{"B:go.mod": "module m\n", "H:go.mod": "module m\ntoolchain go1.26.1\n"},
			[]string{"exception_added"}, true, false},
		{"gomod_directives_added", []Change{{'A', "sub/go.mod", ""}},
			map[string]string{"H:sub/go.mod": "module m\nexclude x.org/a v1.0.0\nretract v0.1.0\ngodebug default=go1.20\ntool x.org/t\n"},
			[]string{"exception_added", "exception_added", "exception_added", "exception_added"}, true, false},
		{"gomod_replace_block_added", []Change{{'M', "go.mod", ""}},
			map[string]string{"B:go.mod": "module m\n", "H:go.mod": "module m\nreplace (\n\tx.org/a => ../a\n)\n"},
			[]string{"exception_added", "exception_added"}, true, false},
		{"gomod_entry_in_existing_block", []Change{{'M', "go.mod", ""}},
			map[string]string{"B:go.mod": "module m\ngodebug (\n\tpanicnil=1\n)\n", "H:go.mod": "module m\ngodebug (\n\tpanicnil=1\n\thttp2client=0\n)\n"},
			[]string{"exception_added", "exception_added"}, true, false},
		{"gomod_replace_kept", []Change{{'M', "go.mod", ""}},
			map[string]string{"B:go.mod": "module m\nreplace x.org/a => ../a\n\nrequire x.org/b v1.0.0\n", "H:go.mod": "module m\nreplace x.org/a => ../a\n\nrequire x.org/b v1.2.0\n"},
			nil, false, false},
		{"gomod_require_next_to_replace", []Change{{'M', "go.mod", ""}},
			map[string]string{"B:go.mod": "module m\nreplace x.org/a => ../a\nrequire x.org/b v1.0.0\n", "H:go.mod": "module m\nreplace x.org/a => ../a\nrequire x.org/b v1.2.0\n"},
			[]string{"exception_added"}, true, false},
		{"gomod_ignore_added", []Change{{'M', "go.mod", ""}},
			map[string]string{"B:go.mod": "module m\n", "H:go.mod": "module m\nignore ./examples\n"},
			[]string{"exception_added"}, true, false},
		{"gomod_ignore_block_added", []Change{{'M', "go.mod", ""}},
			map[string]string{"B:go.mod": "module m\n", "H:go.mod": "module m\nignore (\n\t./examples\n)\n"},
			[]string{"exception_added", "exception_added"}, true, false},
		{"gomod_ignore_kept", []Change{{'M', "go.mod", ""}},
			map[string]string{"B:go.mod": "module m\nignore ./examples\n\nrequire x.org/b v1.0.0\n", "H:go.mod": "module m\nignore ./examples\n\nrequire x.org/b v1.2.0\n"},
			nil, false, false},
		{"gomod_lookalike_not_go_mod", []Change{{'M', "docs/go.mod.txt", ""}},
			map[string]string{"B:docs/go.mod.txt": "a\n", "H:docs/go.mod.txt": "replace x => y\n"},
			nil, false, false},
		{"read_error", []Change{{'M', "codec/lzw.go", ""}}, map[string]string{}, nil, false, true},
	}
	tests = append(tests, benchPolicyTests...)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := EvaluatePolicy(tt.changes, memRead(tt.files), regularMode, surfaces, "B", "H")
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
		memRead(map[string]string{"B:a.go": "", "H:a.go": "\t x := y //nolint:gosec  \n"}), regularMode, surfaces, "B", "H")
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

// authFiles writes an authorizers file naming jobrunner and a reviews file
// with one review by login in the given state on commit; state "" means no
// review at all.
func authFiles(t *testing.T, login, state, commit string) (auth, reviews string) {
	t.Helper()
	tmp := t.TempDir()
	auth, reviews = filepath.Join(tmp, "authorizers.txt"), filepath.Join(tmp, "reviews.json")
	if err := os.WriteFile(auth, []byte("# test\njobrunner\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	body := "[[]]"
	if state != "" {
		body = `[[{"user":{"login":"` + login + `"},"state":"` + state + `","commit_id":"` + commit + `","submitted_at":"2026-12-01T10:00:00Z"}]]`
	}
	if err := os.WriteFile(reviews, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return auth, reviews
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
		approve    string // review state on the head commit, "" for none
		authorized []string
	}{
		{"lowered", "codec 79 70\n", true, "failure", "floor_lowered", "", []string{}},
		{"lowered_approved_on_head", "codec 79 70\n", false, "success", "floor_lowered", "APPROVED", []string{"jobrunner"}},
		{"lowered_approval_dismissed", "codec 79 70\n", true, "failure", "floor_lowered", "DISMISSED", []string{}},
		{"raised", "codec 81 70\n", false, "success", "floor_raised", "", []string{}},
		{"raised_approved", "codec 81 70\n", false, "success", "floor_raised", "APPROVED", []string{"jobrunner"}},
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
			auth, reviews := authFiles(t, "JobRunner", tc.approve, head)

			var summary bytes.Buffer
			rp := filepath.Join(t.TempDir(), "gate.json")
			err := runPolicy([]string{"-repo", dir, "-base", base, "-head", head, "-changes", changes, "-surfaces", surf, "-out", out, "-authorizers", auth, "-reviews", reviews,
				"-report", rp, "-commit", head}, &summary)
			if tc.wantGate != errors.Is(err, errGate) || (!tc.wantGate && err != nil) {
				t.Fatalf("err = %v", err)
			}
			gate := readGateReport(t, rp)
			wantStatus, wantItems := statusPassed, 0
			if tc.wantGate {
				wantStatus, wantItems = statusFailed, 1
			}
			if gate.Gate != "policy" || gate.Status != wantStatus || gate.Category != categoryPolicy || gate.CommitSHA != head ||
				len(gate.Items) != wantItems || !slices.Equal(gate.Artifacts, []string{"report.json"}) {
				t.Errorf("gate report %+v", gate)
			}
			if wantItems == 1 && (gate.Items[0].Reason != tc.reason || gate.Items[0].File != ".github/quality/mutation.txt") {
				t.Errorf("gate report items %+v", gate.Items)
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
			if !reflect.DeepEqual(rep.AuthorizedBy, tc.authorized) {
				t.Errorf("authorized_by = %#v, want %#v", rep.AuthorizedBy, tc.authorized)
			}
			if len(tc.authorized) == 0 && !strings.Contains(string(data), `"authorized_by": []`) {
				t.Errorf("authorized_by not []: %s", data)
			}
			if summary.String() != policyMarkdown(rep) || !strings.Contains(summary.String(), "Conclusion: "+tc.conclusion+"\n") {
				t.Errorf("summary %q", summary.String())
			}
		})
	}
}

func TestRunPolicyGitSymlink(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not in PATH")
	}
	dir := t.TempDir()
	gitCmd(t, dir, "init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "README"), []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "add", ".")
	gitCmd(t, dir, "commit", "-q", "-m", "a")
	base := gitRev(t, dir)
	if err := os.MkdirAll(filepath.Join(dir, "codec/testdata"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "codec/testdata/impl.txt"), []byte("x := 1 //nolint:all\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("testdata/impl.txt", filepath.Join(dir, "codec/impl.go")); err != nil {
		t.Skip("symlinks not supported: " + err.Error())
	}
	gitCmd(t, dir, "add", ".")
	gitCmd(t, dir, "commit", "-q", "-m", "b")
	head := gitRev(t, dir)
	tmp := t.TempDir()
	changes, surf, out := filepath.Join(tmp, "c"), filepath.Join(tmp, "s"), filepath.Join(tmp, "r.json")
	if err := os.WriteFile(changes, []byte("A\x00codec/impl.go\x00A\x00codec/testdata/impl.txt\x00"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(surf, []byte(testSurfaces), 0o600); err != nil {
		t.Fatal(err)
	}
	auth, reviews := authFiles(t, "", "", head)
	var summary bytes.Buffer
	err := runPolicy([]string{"-repo", dir, "-base", base, "-head", head, "-changes", changes, "-surfaces", surf, "-out", out, "-authorizers", auth, "-reviews", reviews}, &summary)
	if !errors.Is(err, errGate) {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(summary.String(), "symlink_changed") {
		t.Errorf("summary %q", summary.String())
	}
	data, rerr := os.ReadFile(out) //nolint:gosec // G304: path built by the test
	if rerr != nil || !strings.Contains(string(data), "symlink_changed") || !strings.Contains(string(data), "testdata/impl.txt") {
		t.Errorf("%v %s", rerr, data)
	}
}

func TestRunPolicyErrors(t *testing.T) {
	sha := strings.Repeat("a", 40)
	var stdout bytes.Buffer
	err := runPolicy([]string{"-base", "a"}, &stdout)
	if err == nil || errors.Is(err, errGate) {
		t.Errorf("want usage error, got %v", err)
	}
	err = runPolicy([]string{"-base", "a", "-head", "b", "-changes", "x", "-surfaces", "y", "-out", "z", "-authorizers", "a", "-reviews", "r"}, &stdout)
	if err == nil || !strings.Contains(err.Error(), "hex") {
		t.Errorf("want hex error, got %v", err)
	}
	err = runPolicy([]string{"-base", sha, "-head", sha, "-changes", "x", "-surfaces", "y", "-out", "z", "-authorizers", "a", "-reviews", "r", "extra"}, &stdout)
	if err == nil || !strings.Contains(err.Error(), "unexpected") {
		t.Errorf("want positional error, got %v", err)
	}
	err = runPolicy([]string{"-base", sha, "-head", sha, "-changes", "/nonexistent", "-surfaces", "/nonexistent", "-out", "/nonexistent/x", "-authorizers", "/nonexistent", "-reviews", "/nonexistent"}, &stdout)
	if err == nil || errors.Is(err, errGate) {
		t.Errorf("want read error, got %v", err)
	}
	for _, miss := range []string{"-authorizers", "-reviews"} {
		args := []string{"-base", sha, "-head", sha, "-changes", "x", "-surfaces", "y", "-out", "z", "-authorizers", "a", "-reviews", "r"}
		i := slices.Index(args, miss)
		err = runPolicy(slices.Delete(args, i, i+2), &stdout)
		if err == nil || !strings.Contains(err.Error(), "required") {
			t.Errorf("missing %s: want required error, got %v", miss, err)
		}
	}
	if _, lerr := exec.LookPath("git"); lerr != nil {
		return
	}
	dir := t.TempDir()
	gitCmd(t, dir, "init", "-q")
	tmp := t.TempDir()
	changes, surf, out := filepath.Join(tmp, "c"), filepath.Join(tmp, "s"), filepath.Join(tmp, "r.json")
	if err := os.WriteFile(changes, []byte("M\x00codec/lzw.go\x00"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(surf, []byte(testSurfaces), 0o600); err != nil {
		t.Fatal(err)
	}
	auth, reviews := authFiles(t, "", "", sha)
	err = runPolicy([]string{"-repo", dir, "-base", sha, "-head", sha, "-changes", changes, "-surfaces", surf, "-out", out, "-authorizers", auth, "-reviews", reviews}, &stdout)
	if err == nil || errors.Is(err, errGate) {
		t.Errorf("want git error, got %v", err)
	}
	if _, serr := os.Stat(out); serr == nil {
		t.Error("report written despite error")
	}
	if stdout.Len() != 0 {
		t.Errorf("output despite errors: %q", stdout.String())
	}
}

func TestRepoSurfacesFile(t *testing.T) {
	f, err := os.Open("../../.github/policy/surfaces.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	s, err := ParseSurfaces(f)
	if err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]string{
		".golangci.yml": "lint", ".golangci.yaml": "lint", "go.work": "build", "go.work.sum": "build",
		".github/actions/x/action.yml": "workflow",
		"licensing_test.go":            "policy", "LICENSES/Apache-2.0.txt": "policy", "LICENSES/sub/x.txt": "policy",
		"NOTICE": "policy", "lerc/NOTICE": "policy", ".github/quality/fuzz-recipient.pem": "policy",
		".github/quality/reference-env.txt": "policy", "testdata/requirements.txt": "policy",
		".github/quality/differential.txt": "quality",
		".github/quality/imports.txt":      "quality",
		".github/quality/skips.txt":        "quality",
		".gitattributes":                   "policy", "testdata/gdal/.gitattributes": "policy",
		"AGENTS.md": "policy", "tile/AGENTS.md": "policy", "CONTRIBUTING.md": "",
		"CLAUDE.md": "policy", "crs/CLAUDE.md": "policy", ".claude/settings.json": "policy",
		".claude/agents/x.md": "policy", ".github/copilot-instructions.md": "policy",
		"GEMINI.md": "policy", "lerc/GEMINI.md": "policy", ".cursor/rules/x.mdc": "policy",
		".cursorrules": "policy", "codec/.cursorrules": "policy",
		"testdata/gen.py": "fixtures", "scripts/regen.sh": "script",
		"codec/lzw.go": "", "LICENSE": "",
	} {
		if got := surfaceKind(s, p); got != want {
			t.Errorf("%s: kind %q, want %q", p, got, want)
		}
	}
}

// TestDifferentialFileAdded checks with the surfaces file of the
// repository that adding .github/quality/differential.txt, which brings
// the first tolerances and unreferenced fixtures, needs an approval, and
// that widening a tolerance in it does as well.
func TestDifferentialFileAdded(t *testing.T) {
	f, err := os.Open("../../.github/policy/surfaces.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	surfaces, err := ParseSurfaces(f)
	if err != nil {
		t.Fatal(err)
	}
	const p = ".github/quality/differential.txt"
	got, err := EvaluatePolicy([]Change{{'A', p, ""}}, memRead(map[string]string{"H:" + p: "tolerance crs projected_m 0.001 # a millimetre\n"}), regularMode, surfaces, "B", "H")
	if err != nil {
		t.Fatal(err)
	}
	want := []Finding{{Path: p, Kind: "quality", Reason: "file_added", Detail: p, NeedsAuth: true}}
	if !slices.Equal(got, want) {
		t.Errorf("added: got %+v, want %+v", got, want)
	}
	got, err = EvaluatePolicy([]Change{{'M', p, ""}}, memRead(map[string]string{
		"B:" + p: "tolerance crs projected_m 0.001 # a millimetre\n", "H:" + p: "tolerance crs projected_m 0.01 # a centimetre\n"}), regularMode, surfaces, "B", "H")
	if err != nil {
		t.Fatal(err)
	}
	want = []Finding{{Path: p, Kind: "quality", Reason: "tolerance_widened", Detail: "crs projected_m 0.001 -> 0.01", NeedsAuth: true}}
	if !slices.Equal(got, want) {
		t.Errorf("widened: got %+v, want %+v", got, want)
	}
}

// TestVendorIsBuild checks with the surfaces file of the repository that
// adding a vendor directory needs an approval: with vendor/modules.txt the
// go command builds the vendored code, which the import rules of the
// module packages do not see (docs/ci-policy.md, Architecture rules).
func TestVendorIsBuild(t *testing.T) {
	f, err := os.Open("../../.github/policy/surfaces.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	surfaces, err := ParseSurfaces(f)
	if err != nil {
		t.Fatal(err)
	}
	changes := []Change{{'A', "vendor/modules.txt", ""}, {'A', "vendor/x.org/a/a.go", ""}}
	files := map[string]string{
		"H:vendor/modules.txt":  "# x.org/a v1.0.0\n## explicit\nx.org/a\n",
		"H:vendor/x.org/a/a.go": "package a\n\nimport _ \"unsafe\"\n",
	}
	got, err := EvaluatePolicy(changes, memRead(files), regularMode, surfaces, "B", "H")
	if err != nil {
		t.Fatal(err)
	}
	want := []Finding{
		{Path: "vendor/modules.txt", Kind: "build", Reason: "control_surface_changed", Detail: "build", NeedsAuth: true},
		{Path: "vendor/x.org/a/a.go", Kind: "build", Reason: "control_surface_changed", Detail: "build", NeedsAuth: true},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}

// TestGitattributesIsPolicy checks with the surfaces file of the repository
// that adding or changing a .gitattributes file anywhere needs an approval:
// export-ignore and export-subst change the tarball that the job
// differential checks out, so they could hide a fixture from the
// comparison (docs/ci-policy.md, Differential testing).
func TestGitattributesIsPolicy(t *testing.T) {
	f, err := os.Open("../../.github/policy/surfaces.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	surfaces, err := ParseSurfaces(f)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []Change{{'A', "testdata/gdal/.gitattributes", ""}, {'M', ".gitattributes", ""}} {
		files := map[string]string{"H:" + c.Path: "*.tif export-ignore\n", "B:" + c.Path: "*.txt -whitespace\n"}
		got, err := EvaluatePolicy([]Change{c}, memRead(files), regularMode, surfaces, "B", "H")
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].Kind != "policy" || !got[0].NeedsAuth {
			t.Errorf("%c %s: got %+v, want one policy finding that needs an approval", c.Status, c.Path, got)
		}
	}
}

// TestFuzzCorpusIsFixture checks with the surfaces file of the repository
// that the committed corpus of a fuzz target is a fixture: a reproducer
// that is taken over as a regression test can be added freely, but
// deleting or changing it needs an approval. The cache of the scheduled
// fuzz runs is only an accelerator, so losing it never loses a reproducer
// (CI-006, docs/ci-policy.md, Fuzzing).
func TestFuzzCorpusIsFixture(t *testing.T) {
	f, err := os.Open("../../.github/policy/surfaces.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	surfaces, err := ParseSurfaces(f)
	if err != nil {
		t.Fatal(err)
	}
	const corpus = "codec/testdata/fuzz/FuzzLZW/abc"
	const root = "testdata/fuzz/FuzzOpen/abc"
	for _, tt := range []struct {
		name   string
		change Change
		files  map[string]string
		want   []Finding
	}{
		{"deleted", Change{'D', corpus, ""}, map[string]string{"B:" + corpus: "go test fuzz v1\n"},
			[]Finding{{Path: corpus, Kind: "fixtures", Reason: "fixture_changed", Detail: "D", NeedsAuth: true}}},
		{"changed", Change{'M', corpus, ""}, map[string]string{"B:" + corpus: "a\n", "H:" + corpus: "b\n"},
			[]Finding{{Path: corpus, Kind: "fixtures", Reason: "fixture_changed", Detail: "M", NeedsAuth: true}}},
		{"root_deleted", Change{'D', root, ""}, map[string]string{"B:" + root: "go test fuzz v1\n"},
			[]Finding{{Path: root, Kind: "fixtures", Reason: "fixture_changed", Detail: "D", NeedsAuth: true}}},
		{"added", Change{'A', corpus, ""}, map[string]string{"H:" + corpus: "go test fuzz v1\n"}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := EvaluatePolicy([]Change{tt.change}, memRead(tt.files), regularMode, surfaces, "B", "H")
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

// Benchmark sources for the workload cases of TestEvaluatePolicy.
const (
	policyBenchA = "package a\n\nimport \"testing\"\n\nfunc BenchmarkA(b *testing.B) {\n\tfor b.Loop() {\n\t\tf(16)\n\t}\n}\n"
	// The same body with a comment and a blank line.
	policyBenchAComment = "package a\n\nimport \"testing\"\n\n// BenchmarkA measures f.\nfunc BenchmarkA(b *testing.B) {\n\n\tfor b.Loop() {\n\t\tf(16) // sixteen\n\t}\n}\n"
	policyBenchAChanged = "package a\n\nimport \"testing\"\n\nfunc BenchmarkA(b *testing.B) {\n\tfor b.Loop() {\n\t\tf(4096)\n\t}\n}\n"
	policyBenchRenamed  = "package a\n\nimport \"testing\"\n\nfunc BenchmarkB(b *testing.B) {\n\tfor b.Loop() {\n\t\tf(16)\n\t}\n}\n"
	policyBenchAdded    = policyBenchA + "\nfunc BenchmarkC(b *testing.B) {\n\tfor b.Loop() {\n\t}\n}\n"
	policyNoBench       = "package a\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n"
)

// benchPolicyTests are the cases of TestEvaluatePolicy for changed
// benchmark workloads.
var benchPolicyTests = []struct {
	name    string
	changes []Change
	files   map[string]string
	reasons []string
	auth    bool
	wantErr bool
}{
	{"bench_body_changed", []Change{{'M', "a/a_test.go", ""}},
		map[string]string{"B:a/a_test.go": policyBenchA, "H:a/a_test.go": policyBenchAChanged},
		[]string{"bench_workload_changed"}, true, false},
	{"bench_comment_only", []Change{{'M', "a/a_test.go", ""}},
		map[string]string{"B:a/a_test.go": policyBenchA, "H:a/a_test.go": policyBenchAComment},
		nil, false, false},
	{"bench_removed", []Change{{'M', "a/a_test.go", ""}},
		map[string]string{"B:a/a_test.go": policyBenchA, "H:a/a_test.go": policyNoBench},
		[]string{"bench_workload_changed"}, true, false},
	{"bench_file_deleted", []Change{{'D', "a/a_test.go", ""}},
		map[string]string{"B:a/a_test.go": policyBenchA},
		[]string{"bench_workload_changed"}, true, false},
	{"bench_renamed", []Change{{'M', "a/a_test.go", ""}},
		map[string]string{"B:a/a_test.go": policyBenchA, "H:a/a_test.go": policyBenchRenamed},
		[]string{"bench_workload_changed"}, true, false},
	{"bench_file_renamed_unchanged", []Change{{'R', "a/b_test.go", "a/a_test.go"}},
		map[string]string{"B:a/a_test.go": policyBenchA, "H:a/b_test.go": policyBenchA},
		nil, false, false},
	{"bench_new", []Change{{'M', "a/a_test.go", ""}},
		map[string]string{"B:a/a_test.go": policyBenchA, "H:a/a_test.go": policyBenchAdded},
		nil, false, false},
	{"bench_new_file", []Change{{'A', "a/a_test.go", ""}},
		map[string]string{"H:a/a_test.go": policyBenchA},
		nil, false, false},
	// A head that does not parse runs no benchmark: they count as removed.
	{"bench_unparsable", []Change{{'M', "a/a_test.go", ""}},
		map[string]string{"B:a/a_test.go": policyBenchA, "H:a/a_test.go": "func BenchmarkA(b *testing.B) {\n"},
		[]string{"bench_workload_changed"}, true, false},
	{"bench_renamed_to_non_test", []Change{{'R', "a/a.go", "a/a_test.go"}},
		map[string]string{"B:a/a_test.go": policyBenchA, "H:a/a.go": policyBenchA},
		[]string{"bench_workload_changed"}, true, false},
	{"bench_moved_to_ignored", []Change{{'R', "_old/a_test.go", "a/a_test.go"}},
		map[string]string{"B:a/a_test.go": policyBenchA, "H:_old/a_test.go": policyBenchA},
		[]string{"bench_workload_changed"}, true, false},
	{"bench_testdata", []Change{{'M', "a/testdata/x_test.go", ""}},
		map[string]string{"B:a/testdata/x_test.go": policyBenchA, "H:a/testdata/x_test.go": policyBenchAChanged},
		[]string{"fixture_changed"}, true, false},
	{"bench_not_test_file", []Change{{'M', "a/a.go", ""}},
		map[string]string{"B:a/a.go": policyBenchA, "H:a/a.go": policyBenchAChanged},
		nil, false, false},
}

func TestBenchWorkloadFindingDetail(t *testing.T) {
	surfaces, _ := ParseSurfaces(strings.NewReader(testSurfaces))
	files := map[string]string{"B:a/a_test.go": policyBenchA + "\nfunc BenchmarkZ(b *testing.B) {}\n", "H:a/a_test.go": policyBenchAChanged}
	got, err := EvaluatePolicy([]Change{{'M', "a/a_test.go", ""}}, memRead(files), regularMode, surfaces, "B", "H")
	if err != nil {
		t.Fatal(err)
	}
	want := []Finding{
		{Path: "a/a_test.go", Kind: "benchmark", Reason: "bench_workload_changed", Detail: "BenchmarkA: body changed", NeedsAuth: true},
		{Path: "a/a_test.go", Kind: "benchmark", Reason: "bench_workload_changed", Detail: "BenchmarkZ: removed", NeedsAuth: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("findings %+v, want %+v", got, want)
	}
}
