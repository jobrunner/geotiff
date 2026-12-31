package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeGo stands in for go: go version prints FAKE_GO, go run (gremlins
// unleash) writes a valid report to the file after -o.
const fakeGo = `#!/bin/sh
if [ "$1" = version ]; then
	echo "go version $FAKE_GO linux/amd64"
	exit 0
fi
while [ $# -gt 0 ]; do
	if [ "$1" = -o ]; then
		echo '{"test_efficacy": 80, "mutations_coverage": 90}' > "$2"
	fi
	shift
done
`

// scriptMeta runs scripts/mutation.sh (or script) for codec with the floors
// line and the environment env, gremlins replaced by fakeGo, and returns
// the metadata it wrote.
func scriptMeta(t *testing.T, script, floors string, env ...string) MutationMeta {
	t.Helper()
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq is not installed")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(fakeGo), 0o755); err != nil { //nolint:gosec // G306: the stand-in must be executable
		t.Fatal(err)
	}
	baseline := filepath.Join(dir, "mutation.txt")
	if err := os.WriteFile(baseline, []byte(floors+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The run happens outside the checkout; GIT_DIR lets it name the
	// commit.
	gitDir, err := exec.Command("git", "rev-parse", "--absolute-git-dir").Output()
	if err != nil {
		t.Skipf("not in a git checkout: %v", err)
	}
	cmd := exec.Command("bash", script, "codec") //nolint:gosec // G204: the script under test
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"MUTATION_BASELINE="+baseline, "FAKE_GO=go1.26.0", "MEM_LIMIT_MB=0", "GIT_DIR="+strings.TrimSpace(string(gitDir)))
	cmd.Env = append(cmd.Env, env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("mutation.sh: %v\n%s", err, out)
	}
	m, err := readMutationMeta(filepath.Join(dir, metaName("codec")), "codec")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// TestMutationConfigHash checks that config_sha256 covers the measurement
// method only: floors and the Go patch version keep measurements
// comparable; the script, the gremlins version, the Go minor version and
// the gremlins flags do not.
func TestMutationConfigHash(t *testing.T) {
	script, err := filepath.Abs("../../scripts/mutation.sh")
	if err != nil {
		t.Fatal(err)
	}
	ref := scriptMeta(t, script, "codec 82 70")
	if !ref.Complete || ref.Category != categoryQualityRegression || ref.GremlinsVersion != "v0.6.0" {
		t.Errorf("metadata %+v, want a complete measurement with gremlins v0.6.0", ref)
	}
	same := map[string]MutationMeta{
		"raised floors":  scriptMeta(t, script, "codec 85 74"),
		"no thresholds":  scriptMeta(t, script, "codec 82 70", "NO_THRESHOLDS=1"),
		"go patch":       scriptMeta(t, script, "codec 82 70", "FAKE_GO=go1.26.12"),
		"go pre-release": scriptMeta(t, script, "codec 82 70", "FAKE_GO=go1.26rc1"),
	}
	for name, m := range same {
		if m.ConfigSHA256 != ref.ConfigSHA256 {
			t.Errorf("%s: config_sha256 changed", name)
		}
	}
	changed, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "mutation.sh")
	if err := os.WriteFile(other, append(changed, "# changed\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	differ := map[string]MutationMeta{
		"gremlins version": scriptMeta(t, script, "codec 82 70", "GREMLINS_VERSION=v0.5.1"),
		"go minor":         scriptMeta(t, script, "codec 82 70", "FAKE_GO=go1.27.0"),
		"workers":          scriptMeta(t, script, "codec 82 70", "WORKERS=8"),
		"memory limit":     scriptMeta(t, script, "codec 82 70", "MEM_LIMIT_MB=2048"),
		"script":           scriptMeta(t, other, "codec 82 70"),
	}
	for name, m := range differ {
		if m.ConfigSHA256 == ref.ConfigSHA256 {
			t.Errorf("%s: config_sha256 unchanged", name)
		}
	}
	// --config-sha256 prints the value the run records.
	cmd := exec.Command("bash", script, "--config-sha256", "codec") //nolint:gosec // G204: the script under test
	cmd.Dir = t.TempDir()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(fakeGo), 0o755); err != nil { //nolint:gosec // G306: the stand-in must be executable
		t.Fatal(err)
	}
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "FAKE_GO=go1.26.3", "MEM_LIMIT_MB=0")
	out, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(out)) != ref.ConfigSHA256 {
		t.Errorf("--config-sha256: %q, %v, want %s", out, err, ref.ConfigSHA256)
	}
}
