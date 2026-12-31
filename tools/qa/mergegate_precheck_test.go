package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The pre-check of merge-gate.yml (job select) is the jq program
// mergegate-precheck.jq. It runs before Go is set up, so it is a jq file
// and these tests run it with the jq of the system. The CI runners have
// jq; elsewhere the tests are skipped without it.

const pcHead = "e60ec45207be6069d7e3c6d5907e60187dcb3e7e"

// pcExpect names three workflows, a check of the controller app and a
// workflow listed twice.
const pcExpect = "# comment\n" +
	"\n" +
	"test (Go 1.26.x)\t.github/workflows/ci.yml\ttest (Go 1.26.x)\n" +
	"coverage\t.github/workflows/ci.yml\tcoverage # trailing comment\n" +
	"govulncheck\t.github/workflows/security.yml\tgovulncheck\n" +
	"rebased\t.github/workflows/commitlint.yml\trebased\tmay-skip\n" +
	"policy\t-\t-\n"

type pcRun struct {
	ID         int64  `json:"id"`
	Path       string `json:"path"`
	Event      string `json:"event"`
	HeadSHA    string `json:"head_sha"`
	Attempt    int    `json:"run_attempt"`
	Status     string `json:"status"`
	Conclusion any    `json:"conclusion"`
}

type pcApp struct {
	ID int64 `json:"id"`
}

type pcCheck struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	HeadSHA    string `json:"head_sha"`
	Status     string `json:"status"`
	Conclusion any    `json:"conclusion"`
	StartedAt  string `json:"started_at"`
	App        pcApp  `json:"app"`
}

// prRun is a pull_request run at pcHead with attempt 1.
func prRun(id int64, workflow, status string, conclusion any) pcRun {
	return pcRun{ID: id, Path: ".github/workflows/" + workflow, Event: "pull_request", HeadSHA: pcHead, Attempt: 1, Status: status, Conclusion: conclusion}
}

// gateCheck is a merge-gate check run of the controller app at pcHead.
func gateCheck(id int64, started, status string, conclusion any) pcCheck {
	return pcCheck{ID: id, Name: "merge-gate", HeadSHA: pcHead, Status: status, Conclusion: conclusion, StartedAt: started, App: pcApp{ID: mgController}}
}

func requireJQ(t *testing.T) string {
	t.Helper()
	jq, err := exec.LookPath("jq")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("jq is not installed; the CI runner must provide it")
		}
		t.Skip("jq is not installed")
	}
	return jq
}

// runPrecheck runs mergegate-precheck.jq as merge-gate.yml does, with the
// given pages of runs and check runs, and returns its output and error.
func runPrecheck(t *testing.T, expect string, runPages [][]pcRun, checkPages [][]pcCheck) (string, error) {
	t.Helper()
	jq := requireJQ(t)
	dir := t.TempDir()
	type runPage struct {
		Runs []pcRun `json:"workflow_runs"`
	}
	type checkPage struct {
		Checks []pcCheck `json:"check_runs"`
	}
	rp := []runPage{}
	for _, p := range runPages {
		rp = append(rp, runPage{Runs: append([]pcRun{}, p...)})
	}
	cp := []checkPage{}
	for _, p := range checkPages {
		cp = append(cp, checkPage{Checks: append([]pcCheck{}, p...)})
	}
	write := func(name string, v any) string {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	runs := write("runs.json", rp)
	checks := write("checks.json", cp)
	exp := filepath.Join(dir, "required-checks.txt")
	if err := os.WriteFile(exp, []byte(expect), 0o600); err != nil {
		t.Fatal(err)
	}
	return precheckFiles(t, jq, exp, runs, checks)
}

func precheckFiles(t *testing.T, jq, expect, runs, checks string) (string, error) {
	t.Helper()
	cmd := exec.Command(jq, "-n", "-r",
		"--arg", "head", pcHead,
		"--argjson", "app", "6026593",
		"--rawfile", "expect", expect,
		"--slurpfile", "runs", runs,
		"--slurpfile", "checks", checks,
		"-f", "mergegate-precheck.jq")
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

func TestMergeGatePrecheck(t *testing.T) {
	const (
		ci  = ".github/workflows/ci.yml"
		sec = ".github/workflows/security.yml"
		cl  = ".github/workflows/commitlint.yml"
	)
	allDone := []pcRun{
		prRun(10, "ci.yml", "completed", "success"),
		prRun(11, "security.yml", "completed", "success"),
		prRun(12, "commitlint.yml", "completed", "success"),
	}
	with := func(base []pcRun, extra ...pcRun) []pcRun {
		return append(append([]pcRun{}, base...), extra...)
	}
	tests := []struct {
		name   string
		runs   [][]pcRun
		checks [][]pcCheck
		want   string
	}{
		{
			name: "every workflow completed",
			runs: [][]pcRun{allDone},
			want: "evaluate: every required workflow completed",
		},
		{
			name: "runs on two pages",
			runs: [][]pcRun{allDone[:1], allDone[1:]},
			want: "evaluate: every required workflow completed",
		},
		{
			name: "no runs at all",
			runs: [][]pcRun{},
			want: "skip: waiting for " + ci + ", " + cl + ", " + sec,
		},
		{
			name: "one workflow has no run yet",
			runs: [][]pcRun{allDone[:2]},
			want: "skip: waiting for " + cl,
		},
		{
			name: "one workflow in progress",
			runs: [][]pcRun{{allDone[0], allDone[1], prRun(12, "commitlint.yml", "in_progress", nil)}},
			want: "skip: waiting for " + cl,
		},
		{
			name: "one workflow queued",
			runs: [][]pcRun{{allDone[0], prRun(11, "security.yml", "queued", nil), prRun(12, "commitlint.yml", "waiting", nil)}},
			want: "skip: waiting for " + cl + ", " + sec,
		},
		{
			name: "a failure while others run",
			runs: [][]pcRun{{prRun(10, "ci.yml", "completed", "failure"), prRun(11, "security.yml", "in_progress", nil)}},
			want: "evaluate: a required workflow did not succeed",
		},
		{
			name: "cancelled while others run",
			runs: [][]pcRun{{prRun(10, "ci.yml", "completed", "cancelled"), prRun(11, "security.yml", "in_progress", nil)}},
			want: "evaluate: a required workflow did not succeed",
		},
		{
			name: "timed out while others run",
			runs: [][]pcRun{{prRun(10, "ci.yml", "completed", "timed_out")}},
			want: "evaluate: a required workflow did not succeed",
		},
		{
			// Any completed conclusion other than success, also one the
			// pre-check does not know, leads to an evaluation.
			name: "startup failure while others run",
			runs: [][]pcRun{{prRun(10, "ci.yml", "completed", "startup_failure")}},
			want: "evaluate: a required workflow did not succeed",
		},
		{
			name: "action required while others run",
			runs: [][]pcRun{{prRun(10, "ci.yml", "completed", "action_required")}},
			want: "evaluate: a required workflow did not succeed",
		},
		{
			name: "completed without conclusion",
			runs: [][]pcRun{{prRun(10, "ci.yml", "completed", nil)}},
			want: "evaluate: a required workflow did not succeed",
		},
		{
			// The newest run (highest id) counts, as in qa mergegate: an
			// older failed run is superseded by a newer running one.
			name: "older failed run, newer running run",
			runs: [][]pcRun{with(allDone[1:], prRun(9, "ci.yml", "completed", "failure"), prRun(20, "ci.yml", "in_progress", nil))},
			want: "skip: waiting for " + ci,
		},
		{
			name: "older running run, newer completed run",
			runs: [][]pcRun{with(allDone, prRun(5, "ci.yml", "in_progress", nil))},
			want: "evaluate: every required workflow completed",
		},
		{
			// A new attempt of the same run reports the status of that
			// attempt in the run itself.
			name: "re-run in progress",
			runs: [][]pcRun{{{ID: 10, Path: ci, Event: "pull_request", HeadSHA: pcHead, Attempt: 2, Status: "in_progress"}, allDone[1], allDone[2]}},
			want: "skip: waiting for " + ci,
		},
		{
			name: "runs of other events are ignored",
			runs: [][]pcRun{{
				allDone[0], allDone[1],
				{ID: 30, Path: cl, Event: "push", HeadSHA: pcHead, Attempt: 1, Status: "completed", Conclusion: "failure"},
				{ID: 31, Path: cl, Event: "pull_request_target", HeadSHA: pcHead, Attempt: 1, Status: "completed", Conclusion: "success"},
			}},
			want: "skip: waiting for " + cl,
		},
		{
			name: "runs of other head commits are ignored",
			runs: [][]pcRun{{
				allDone[0], allDone[1],
				{ID: 30, Path: cl, Event: "pull_request", HeadSHA: strings.Repeat("a", 40), Attempt: 1, Status: "completed", Conclusion: "failure"},
			}},
			want: "skip: waiting for " + cl,
		},
		{
			name: "runs of workflows that are not listed are ignored",
			runs: [][]pcRun{with(allDone[:2], prRun(40, "release.yml", "completed", "failure"))},
			want: "skip: waiting for " + cl,
		},
		{
			// Skipping would keep a merge-gate success while the newest
			// runs are pending; the gate is evaluated so that it turns
			// pending.
			name:   "merge-gate success while a workflow runs",
			runs:   [][]pcRun{allDone[:2]},
			checks: [][]pcCheck{{gateCheck(1, "2026-12-30T18:46:45Z", "completed", "success")}},
			want:   "evaluate: merge-gate is completed without the conclusion failure",
		},
		{
			name:   "merge-gate completed without conclusion while a workflow runs",
			runs:   [][]pcRun{allDone[:2]},
			checks: [][]pcCheck{{gateCheck(1, "2026-12-30T18:46:45Z", "completed", nil)}},
			want:   "evaluate: merge-gate is completed without the conclusion failure",
		},
		{
			name:   "merge-gate failure while a workflow runs",
			runs:   [][]pcRun{allDone[:2]},
			checks: [][]pcCheck{{gateCheck(1, "2026-12-30T18:46:45Z", "completed", "failure")}},
			want:   "skip: waiting for " + cl,
		},
		{
			name:   "merge-gate pending while a workflow runs",
			runs:   [][]pcRun{allDone[:2]},
			checks: [][]pcCheck{{gateCheck(1, "2026-12-30T18:46:45Z", "in_progress", nil)}},
			want:   "skip: waiting for " + cl,
		},
		{
			name: "the newest merge-gate check run counts",
			runs: [][]pcRun{allDone[:2]},
			checks: [][]pcCheck{
				{gateCheck(1, "2026-12-30T18:46:45Z", "completed", "success")},
				{gateCheck(2, "2026-12-30T19:00:00Z", "in_progress", nil)},
			},
			want: "skip: waiting for " + cl,
		},
		{
			name: "a newer merge-gate success counts",
			runs: [][]pcRun{allDone[:2]},
			checks: [][]pcCheck{{
				gateCheck(2, "2026-12-30T19:00:00Z", "completed", "success"),
				gateCheck(1, "2026-12-30T18:46:45Z", "in_progress", nil),
			}},
			want: "evaluate: merge-gate is completed without the conclusion failure",
		},
		{
			name: "merge-gate check runs of other apps, names or commits are ignored",
			runs: [][]pcRun{allDone[:2]},
			checks: [][]pcCheck{{
				{ID: 3, Name: "merge-gate", HeadSHA: pcHead, Status: "completed", Conclusion: "success", StartedAt: "2026-12-30T19:00:00Z", App: pcApp{ID: mgActions}},
				{ID: 4, Name: "policy", HeadSHA: pcHead, Status: "completed", Conclusion: "success", StartedAt: "2026-12-30T19:00:00Z", App: pcApp{ID: mgController}},
				{ID: 5, Name: "merge-gate", HeadSHA: strings.Repeat("b", 40), Status: "completed", Conclusion: "success", StartedAt: "2026-12-30T19:00:00Z", App: pcApp{ID: mgController}},
			}},
			want: "skip: waiting for " + cl,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := runPrecheck(t, pcExpect, tc.runs, tc.checks)
			if err != nil {
				t.Fatalf("jq failed: %v", err)
			}
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// The output reaches the log of the select job, which checks it against a
// pattern before use.
func TestMergeGatePrecheckOutputPattern(t *testing.T) {
	data, err := os.ReadFile("../../.github/workflows/merge-gate.yml")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`decision_re='([^']+)'`).FindSubmatch(data)
	if m == nil {
		t.Fatal("merge-gate.yml: no decision_re")
	}
	re := regexp.MustCompile(string(m[1]))
	for _, out := range []string{
		"evaluate: every required workflow completed",
		"evaluate: a required workflow did not succeed",
		"evaluate: merge-gate is completed without the conclusion failure",
		"skip: waiting for .github/workflows/ci.yml, .github/workflows/commitlint.yml",
		"skip: waiting for .github/workflows/ci.yml",
	} {
		if !re.MatchString(out) {
			t.Errorf("decision_re does not match %q", out)
		}
	}
	for _, out := range []string{
		"",
		"evaluate",
		"skip: waiting for x\n::error::y",
		"skip: ::set-output name=heads::[]",
		"maybe: later",
	} {
		if re.MatchString(out) {
			t.Errorf("decision_re matches %q", out)
		}
	}
}

func TestMergeGatePrecheckInvalidExpectations(t *testing.T) {
	for name, bad := range map[string]string{
		"two fields":       "coverage\t.github/workflows/ci.yml\n",
		"five fields":      "coverage\t.github/workflows/ci.yml\tcoverage\tmay-skip\tx\n",
		"only app checks":  "policy\t-\t-\n",
		"only comments":    "# nothing\n",
		"spaces, not tabs": "coverage .github/workflows/ci.yml coverage\n",
	} {
		t.Run(name, func(t *testing.T) {
			// A failing pre-check leads to an evaluation in merge-gate.yml.
			if out, err := runPrecheck(t, bad, nil, nil); err == nil {
				t.Errorf("no error, output %q", out)
			}
		})
	}
}

func TestMergeGatePrecheckInvalidInput(t *testing.T) {
	jq := requireJQ(t)
	dir := t.TempDir()
	exp := filepath.Join(dir, "required-checks.txt")
	if err := os.WriteFile(exp, []byte(pcExpect), 0o600); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "empty.json")
	if err := os.WriteFile(empty, []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"not JSON":           "<html>",
		"an error object":    `{"message": "Bad credentials"}`,
		"page without runs":  `[{"total_count": 0}]`,
		"runs not an array":  `[{"workflow_runs": {}}]`,
		"missing slurp file": "",
	} {
		t.Run(name, func(t *testing.T) {
			runs := filepath.Join(dir, "missing.json")
			if body != "" {
				runs = filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".json")
				if err := os.WriteFile(runs, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if out, err := precheckFiles(t, jq, exp, runs, empty); err == nil {
				t.Errorf("runs %s: no error, output %q", name, out)
			}
			if out, err := precheckFiles(t, jq, exp, empty, runs); err == nil {
				t.Errorf("checks %s: no error, output %q", name, out)
			}
		})
	}
}

// The real required-checks.txt lists five workflows.
func TestMergeGatePrecheckRequiredChecks(t *testing.T) {
	const expect = "../../.github/policy/required-checks.txt"
	data, err := os.ReadFile(expect)
	if err != nil {
		t.Fatal(err)
	}
	got, err := runPrecheck(t, string(data), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := "skip: waiting for .github/workflows/bench.yml, .github/workflows/ci.yml, .github/workflows/commitlint.yml, .github/workflows/mutation.yml, .github/workflows/security.yml"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	var done []pcRun
	for i, w := range []string{"bench.yml", "ci.yml", "commitlint.yml", "mutation.yml", "security.yml"} {
		done = append(done, prRun(int64(100+i), w, "completed", "success"))
	}
	got, err = runPrecheck(t, string(data), [][]pcRun{done}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := "evaluate: every required workflow completed"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
