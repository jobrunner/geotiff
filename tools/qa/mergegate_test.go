package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// The fixtures in testdata/mergegate are API responses for the head commit
// of pull request #28, fetched with gh api --paginate --slurp and trimmed
// to the fields the merge gate reads.
const (
	mgHead       = "73c61f98c308447fa7dfaaec26fcde941aa94d97"
	mgController = 6026593
	mgActions    = 15368
)

func TestParseExpectations(t *testing.T) {
	in := "# comment\n" +
		"\n" +
		"test (Go 1.26.x)\t.github/workflows/ci.yml\ttest (Go 1.26.x)\n" +
		"rebased\t.github/workflows/commitlint.yml\trebased\tmay-skip # trailing comment\n" +
		"policy\t-\t-\n"
	got, err := ParseExpectations(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	want := []Expectation{
		{Check: "test (Go 1.26.x)", Workflow: ".github/workflows/ci.yml", Job: "test (Go 1.26.x)"},
		{Check: "rebased", Workflow: ".github/workflows/commitlint.yml", Job: "rebased", MaySkip: true},
		{Check: "policy", Workflow: "-", Job: "-"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}

	for name, bad := range map[string]string{
		"spaces instead of tabs": "coverage .github/workflows/ci.yml coverage\n",
		"two fields":             "coverage\t.github/workflows/ci.yml\n",
		"five fields":            "coverage\t.github/workflows/ci.yml\tcoverage\tmay-skip\tx\n",
		"unknown option":         "coverage\t.github/workflows/ci.yml\tcoverage\toptional\n",
		"empty field":            "coverage\t\tcoverage\n",
		"not a workflow path":    "coverage\tci.yml\tcoverage\n",
		"half app check":         "policy\t-\tevaluate policy\n",
		"app check may skip":     "policy\t-\t-\tmay-skip\n",
		"duplicate check":        "coverage\t.github/workflows/ci.yml\tcoverage\ncoverage\t.github/workflows/ci.yml\tcoverage\n",
		"empty file":             "# nothing\n",
	} {
		if _, err := ParseExpectations(strings.NewReader(bad)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// matrixRefRE matches a matrix expression in a job name.
var matrixRefRE = regexp.MustCompile(`\$\{\{\s*matrix\.([A-Za-z0-9_-]+)\s*\}\}`)

// workflowJobNames returns the names under which the jobs of a workflow
// file appear, reading it as plain text: the name: of each job, or its key
// when it has none. A matrix expression in a name is expanded with the
// values of an inline list of that matrix key; a name whose matrix values
// are not listed inline is returned unexpanded.
func workflowJobNames(data []byte) []string {
	lines := strings.Split(string(data), "\n")
	var names []string
	for i, l := range lines {
		if l != "jobs:" {
			continue
		}
		var key, name string
		matrix := map[string][]string{}
		inMatrix := false
		flush := func() {
			if key == "" {
				return
			}
			n := name
			if n == "" {
				n = key
			}
			expanded := []string{n}
			for _, m := range matrixRefRE.FindAllStringSubmatch(n, -1) {
				vals, ok := matrix[m[1]]
				if !ok {
					continue
				}
				var next []string
				for _, e := range expanded {
					for _, v := range vals {
						next = append(next, strings.Replace(e, m[0], v, 1))
					}
				}
				expanded = next
			}
			names = append(names, expanded...)
		}
		for _, b := range block(lines, i, 0) {
			trimmed := strings.TrimSpace(b)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			switch {
			case indent(b) == 2 && strings.HasSuffix(trimmed, ":"):
				flush()
				key, name, matrix, inMatrix = strings.TrimSuffix(trimmed, ":"), "", map[string][]string{}, false
			case indent(b) == 4 && strings.HasPrefix(trimmed, "name:"):
				name = strings.Trim(strings.TrimSpace(strings.TrimPrefix(trimmed, "name:")), `'"`)
			case indent(b) == 6 && trimmed == "matrix:":
				inMatrix = true
			case indent(b) <= 6:
				inMatrix = false
			case inMatrix && indent(b) == 8:
				k, v, ok := strings.Cut(trimmed, ":")
				v = strings.TrimSpace(v)
				if ok && strings.HasPrefix(v, "[") && strings.HasSuffix(v, "]") {
					var vals []string
					for _, s := range strings.Split(strings.Trim(v, "[]"), ",") {
						vals = append(vals, strings.Trim(strings.TrimSpace(s), `'"`))
					}
					matrix[k] = vals
				}
			}
		}
		flush()
	}
	return names
}

// checkExpectedJobs reports every expectation whose job name is not the
// name of a job in its workflow file, which read returns.
func checkExpectedJobs(exps []Expectation, read func(workflow string) ([]byte, error)) []error {
	var errs []error
	for _, e := range exps {
		if e.Workflow == "-" {
			continue
		}
		data, err := read(e.Workflow)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !slices.Contains(workflowJobNames(data), e.Job) {
			errs = append(errs, fmt.Errorf("%s: no job named %q in %s", e.Check, e.Job, e.Workflow))
		}
	}
	return errs
}

func readExpectations(t *testing.T, path string) []Expectation {
	t.Helper()
	exps, err := ParseExpectations(bytes.NewReader(readTestFile(t, path)))
	if err != nil {
		t.Fatal(err)
	}
	return exps
}

func TestRequiredChecksMatchWorkflows(t *testing.T) {
	exps := readExpectations(t, "../../.github/policy/required-checks.txt")
	repo := func(w string) ([]byte, error) { return os.ReadFile(filepath.Join("../..", w)) }
	for _, err := range checkExpectedJobs(exps, repo) {
		t.Error(err)
	}

	// Negative case: a fixture workflow whose job names differ. It is not
	// stored below a .github/workflows directory, so that no scanner takes
	// it for a workflow of this repository.
	bad := readExpectations(t, "testdata/mergegate/mismatch/required-checks.txt")
	fixture := func(w string) ([]byte, error) {
		if w != ".github/workflows/ci.yml" {
			return nil, fmt.Errorf("unexpected workflow %s", w)
		}
		return os.ReadFile("testdata/mergegate/mismatch/ci.yml")
	}
	errs := checkExpectedJobs(bad, fixture)
	var msgs []string
	for _, err := range errs {
		msgs = append(msgs, err.Error())
	}
	want := []string{
		`test (Go 1.28.x): no job named "test (Go 1.28.x)" in .github/workflows/ci.yml`,
		`coverage: no job named "coverage" in .github/workflows/ci.yml`,
	}
	if !slices.Equal(msgs, want) {
		t.Errorf("got %q, want %q", msgs, want)
	}
}

// awaitingRuleset are the checks whose line in required-checks.txt comes
// before their entry in the ruleset. A new required check takes two pull
// requests: the first adds the job and the line, the second records the
// ruleset change of the owner in ruleset.json and removes the check from
// this list (docs/ci-policy.md, Origin rule).
var awaitingRuleset = map[string]bool{"architecture": true}

// TestRequiredChecksMatchRuleset keeps required-checks.txt and the required
// status checks of the recorded ruleset in step: every required check needs
// an expected origin, and the integration of each check fits its origin.
// merge-gate itself is required by the ruleset but has no expectation. A
// check of awaitingRuleset must have a line and must not be required yet.
func TestRequiredChecksMatchRuleset(t *testing.T) {
	exps := readExpectations(t, "../../.github/policy/required-checks.txt")
	var rs struct {
		Rules []struct {
			Type       string `json:"type"`
			Parameters struct {
				Checks []struct {
					Context       string `json:"context"`
					IntegrationID int64  `json:"integration_id"`
				} `json:"required_status_checks"`
			} `json:"parameters"`
		} `json:"rules"`
	}
	if err := json.Unmarshal(readTestFile(t, "../../.github/policy/ruleset.json"), &rs); err != nil {
		t.Fatal(err)
	}
	required := map[string]int64{}
	for _, r := range rs.Rules {
		if r.Type == "required_status_checks" {
			for _, c := range r.Parameters.Checks {
				required[c.Context] = c.IntegrationID
			}
		}
	}
	if len(required) == 0 {
		t.Fatal("ruleset.json has no required status checks")
	}
	seen := map[string]bool{}
	for _, e := range exps {
		seen[e.Check] = true
		id, ok := required[e.Check]
		want := int64(mgActions)
		if e.Workflow == "-" {
			want = mgController
		}
		switch {
		case awaitingRuleset[e.Check]:
			if ok {
				t.Errorf("%s: required by ruleset.json; remove it from awaitingRuleset", e.Check)
			}
		case !ok:
			t.Errorf("%s: expected origin, but not a required check of ruleset.json", e.Check)
		case id != want:
			t.Errorf("%s: integration_id %d in ruleset.json, want %d", e.Check, id, want)
		}
	}
	for c := range required {
		if !seen[c] && c != "merge-gate" {
			t.Errorf("%s: required by ruleset.json, but no line in required-checks.txt", c)
		}
	}
	for c := range awaitingRuleset {
		if !seen[c] {
			t.Errorf("%s: awaits the ruleset, but has no line in required-checks.txt", c)
		}
	}
}

type gateInputs struct {
	runs   []Run
	jobs   []Job
	checks []CheckRun
}

func loadGateInputs(t *testing.T) gateInputs {
	t.Helper()
	runs, err := ParseRuns(bytes.NewReader(readTestFile(t, "testdata/mergegate/runs.json")))
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := ParseJobs(bytes.NewReader(readTestFile(t, "testdata/mergegate/jobs.json")))
	if err != nil {
		t.Fatal(err)
	}
	checks, err := ParseCheckRuns(bytes.NewReader(readTestFile(t, "testdata/mergegate/checks.json")))
	if err != nil {
		t.Fatal(err)
	}
	return gateInputs{runs, jobs, checks}
}

// The files in testdata/mergegate are recorded API responses, except the
// jobs named differential (check runs 152623160964 and 152623093283),
// differential (tree) (check runs 152623160965 and 152623093284) and
// architecture (check runs 152623160966 and 152623093285) in jobs.json:
// they are synthetic, added when these jobs became required checks, so
// that every line of required-checks.txt has a job.
func TestParseGateInputs(t *testing.T) {
	in := loadGateInputs(t)
	if len(in.runs) != 10 || len(in.jobs) != 45 || len(in.checks) != 1 {
		t.Fatalf("got %d runs, %d jobs, %d check runs", len(in.runs), len(in.jobs), len(in.checks))
	}
	wantRun := Run{ID: 49567368214, Path: ".github/workflows/ci.yml", Event: "pull_request", HeadSHA: mgHead, Attempt: 1, Status: "completed", Conclusion: "success"}
	if in.runs[0] != wantRun {
		t.Errorf("run: got %+v, want %+v", in.runs[0], wantRun)
	}
	wantJob := Job{RunID: 49567368214, Attempt: 1, Name: "SBOM", Status: "completed", Conclusion: "success", CheckRunURL: "https://api.github.com/repos/jobrunner/geotiff/check-runs/152623160283"}
	if in.jobs[0] != wantJob {
		t.Errorf("job: got %+v, want %+v", in.jobs[0], wantJob)
	}
	wantCheck := CheckRun{ID: 152623761039, Name: "policy", Status: "completed", Conclusion: "success", AppID: mgController, HeadSHA: mgHead, StartedAt: time.Date(2026, 12, 15, 14, 48, 32, 0, time.UTC)}
	if in.checks[0] != wantCheck {
		t.Errorf("check run: got %+v, want %+v", in.checks[0], wantCheck)
	}

	for name, bad := range map[string]string{
		"runs not an array":   `{"workflow_runs": []}`,
		"jobs not an array":   `{"jobs": []}`,
		"checks not an array": `{"check_runs": []}`,
	} {
		var err error
		switch {
		case strings.HasPrefix(name, "runs"):
			_, err = ParseRuns(strings.NewReader(bad))
		case strings.HasPrefix(name, "jobs"):
			_, err = ParseJobs(strings.NewReader(bad))
		default:
			_, err = ParseCheckRuns(strings.NewReader(bad))
		}
		if err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// setJob changes the conclusion of the job name in the run id.
func (g *gateInputs) setJob(t *testing.T, run int64, name, status, conclusion string) {
	t.Helper()
	for i, j := range g.jobs {
		if j.RunID == run && j.Name == name {
			g.jobs[i].Status, g.jobs[i].Conclusion = status, conclusion
			return
		}
	}
	t.Fatalf("no job %s in run %d", name, run)
}

func (g *gateInputs) setRun(t *testing.T, id int64, status, conclusion string) {
	t.Helper()
	for i, r := range g.runs {
		if r.ID == id {
			g.runs[i].Status, g.runs[i].Conclusion = status, conclusion
			return
		}
	}
	t.Fatalf("no run %d", id)
}

func (g *gateInputs) setRunAttempt(t *testing.T, id int64, attempt int) {
	t.Helper()
	for i, r := range g.runs {
		if r.ID == id {
			g.runs[i].Attempt = attempt
			return
		}
	}
	t.Fatalf("no run %d", id)
}

func (g *gateInputs) dropJob(run int64, name string) {
	g.jobs = slices.DeleteFunc(g.jobs, func(j Job) bool { return j.RunID == run && j.Name == name })
}

// The run ids of the fixture.
const (
	ciPR         = 49567368214
	ciPush       = 49567350312
	commitlintPR = 49567368175
)

func TestMergeGate(t *testing.T) {
	exps := readExpectations(t, "../../.github/policy/required-checks.txt")
	forged := CheckRun{ID: 152623999999, Name: "coverage", Status: "completed", Conclusion: "success", AppID: mgActions, HeadSHA: mgHead, StartedAt: time.Date(2026, 12, 15, 15, 0, 0, 0, time.UTC)}

	cases := []struct {
		name   string
		exps   []Expectation
		modify func(t *testing.T, g *gateInputs)
		want   string
		line   string // a line of the result that must be present
	}{
		{name: "all_green", want: "success", line: "coverage: success (job coverage, run 49567368214 attempt 1)"},
		{
			name: "forged_check_run_without_job",
			modify: func(t *testing.T, g *gateInputs) {
				g.dropJob(ciPR, "coverage")
				g.setRun(t, ciPR, "in_progress", "")
				g.checks = append(g.checks, forged)
			},
			want: "pending",
			line: "coverage: pending (run 49567368214 attempt 1 of .github/workflows/ci.yml lists no job coverage yet)",
		},
		{
			name: "forged_check_run_without_job_completed_run",
			modify: func(_ *testing.T, g *gateInputs) {
				g.dropJob(ciPR, "coverage")
				g.checks = append(g.checks, forged)
			},
			want: "failure",
			line: "coverage: failure (run 49567368214 attempt 1 of .github/workflows/ci.yml completed without job coverage)",
		},
		{
			name: "forged_check_run_and_failed_job",
			modify: func(t *testing.T, g *gateInputs) {
				g.setJob(t, ciPR, "coverage", "completed", "failure")
				g.checks = append(g.checks, forged)
			},
			want: "failure",
			line: "coverage: failure (job coverage, run 49567368214 attempt 1: failure)",
		},
		{
			name: "job_in_other_workflow_path",
			modify: func(_ *testing.T, g *gateInputs) {
				g.dropJob(ciPR, "coverage")
				g.runs = append(g.runs, Run{ID: 49567399999, Path: ".github/workflows/fake.yml", Event: "pull_request", HeadSHA: mgHead, Attempt: 1, Status: "completed", Conclusion: "success"})
				g.jobs = append(g.jobs, Job{RunID: 49567399999, Attempt: 1, Name: "coverage", Status: "completed", Conclusion: "success"})
			},
			want: "failure",
			line: "coverage: failure (run 49567368214 attempt 1 of .github/workflows/ci.yml completed without job coverage)",
		},
		{
			// A push of the head commit to a new branch starts a newer push
			// run, in which a job can pass that failed for the pull request.
			name: "newer_push_run_does_not_override",
			modify: func(t *testing.T, g *gateInputs) {
				g.setJob(t, ciPR, "coverage", "completed", "failure")
				g.runs = append(g.runs, Run{ID: 49567399999, Path: ".github/workflows/ci.yml", Event: "push", HeadSHA: mgHead, Attempt: 1, Status: "completed", Conclusion: "success"})
				g.jobs = append(g.jobs, Job{RunID: 49567399999, Attempt: 1, Name: "coverage", Status: "completed", Conclusion: "success"})
			},
			want: "failure",
			line: "coverage: failure (job coverage, run 49567368214 attempt 1: failure)",
		},
		{
			name: "push_run_ignored",
			modify: func(t *testing.T, g *gateInputs) {
				g.setJob(t, ciPush, "coverage", "completed", "failure")
			},
			want: "success",
		},
		{
			name: "push_runs_only",
			modify: func(_ *testing.T, g *gateInputs) {
				g.runs = slices.DeleteFunc(g.runs, func(r Run) bool { return r.Event == "pull_request" })
			},
			want: "pending",
			line: "coverage: pending (no pull_request run of .github/workflows/ci.yml at the head)",
		},
		{
			name: "job_in_run_of_other_event",
			modify: func(_ *testing.T, g *gateInputs) {
				g.runs = slices.DeleteFunc(g.runs, func(r Run) bool { return r.Path == ".github/workflows/bench.yml" })
				g.runs = append(g.runs, Run{ID: 49567399999, Path: ".github/workflows/bench.yml", Event: "workflow_dispatch", HeadSHA: mgHead, Attempt: 1, Status: "completed", Conclusion: "success"})
				g.jobs = append(g.jobs, Job{RunID: 49567399999, Attempt: 1, Name: "benchmarks", Status: "completed", Conclusion: "success"})
			},
			want: "pending",
			line: "benchmarks: pending (no pull_request run of .github/workflows/bench.yml at the head)",
		},
		{
			name: "newer_pull_request_run_without_job_in_progress",
			modify: func(_ *testing.T, g *gateInputs) {
				g.runs = append(g.runs, Run{ID: 49567399999, Path: ".github/workflows/ci.yml", Event: "pull_request", HeadSHA: mgHead, Attempt: 1, Status: "queued"})
			},
			want: "pending",
			line: "coverage: pending (run 49567399999 attempt 1 of .github/workflows/ci.yml lists no job coverage yet)",
		},
		{
			name: "newer_pull_request_run_without_job_completed",
			modify: func(_ *testing.T, g *gateInputs) {
				g.runs = append(g.runs, Run{ID: 49567399999, Path: ".github/workflows/ci.yml", Event: "pull_request", HeadSHA: mgHead, Attempt: 1, Status: "completed", Conclusion: "success"})
			},
			want: "failure",
			line: "coverage: failure (run 49567399999 attempt 1 of .github/workflows/ci.yml completed without job coverage)",
		},
		{
			name: "stale_sha",
			modify: func(_ *testing.T, g *gateInputs) {
				for i := range g.runs {
					if g.runs[i].Path == ".github/workflows/ci.yml" {
						g.runs[i].HeadSHA = "0000000000000000000000000000000000000001"
					}
				}
			},
			want: "pending",
			line: "coverage: pending (no pull_request run of .github/workflows/ci.yml at the head)",
		},
		{
			name: "rerun_latest_attempt_wins",
			modify: func(t *testing.T, g *gateInputs) {
				g.setJob(t, ciPR, "coverage", "completed", "failure")
				g.setRunAttempt(t, ciPR, 2)
				g.jobs = append(g.jobs, Job{RunID: ciPR, Attempt: 2, Name: "coverage", Status: "completed", Conclusion: "success"})
			},
			want: "success",
			line: "coverage: success (job coverage, run 49567368214 attempt 2)",
		},
		{
			name: "rerun_latest_attempt_wins_reversed",
			modify: func(t *testing.T, g *gateInputs) {
				g.setRunAttempt(t, ciPR, 2)
				g.jobs = append(g.jobs, Job{RunID: ciPR, Attempt: 2, Name: "coverage", Status: "completed", Conclusion: "failure"})
			},
			want: "failure",
			line: "coverage: failure (job coverage, run 49567368214 attempt 2: failure)",
		},
		{
			name: "rerun_in_progress",
			modify: func(t *testing.T, g *gateInputs) {
				g.setRunAttempt(t, ciPR, 2)
				g.setRun(t, ciPR, "in_progress", "")
				g.jobs = append(g.jobs, Job{RunID: ciPR, Attempt: 2, Name: "coverage", Status: "in_progress"})
			},
			want: "pending",
			line: "coverage: pending (job coverage, run 49567368214 attempt 2: in_progress)",
		},
		{
			// The new attempt has started, but does not list the job yet;
			// the earlier attempt does not decide meanwhile.
			name: "rerun_started_job_not_listed",
			modify: func(t *testing.T, g *gateInputs) {
				g.setJob(t, ciPR, "coverage", "completed", "failure")
				g.setRunAttempt(t, ciPR, 2)
				g.setRun(t, ciPR, "in_progress", "")
			},
			want: "pending",
			line: "coverage: pending (run 49567368214 attempt 2 of .github/workflows/ci.yml lists no job coverage yet)",
		},
		{
			name: "required_job_never_ran",
			modify: func(_ *testing.T, g *gateInputs) {
				g.runs = slices.DeleteFunc(g.runs, func(r Run) bool { return r.Path == ".github/workflows/bench.yml" })
			},
			want: "pending",
			line: "benchmarks: pending (no pull_request run of .github/workflows/bench.yml at the head)",
		},
		{
			name: "skipped_without_may_skip",
			modify: func(t *testing.T, g *gateInputs) {
				g.setJob(t, commitlintPR, "rebased", "completed", "skipped")
			},
			want: "failure",
			line: "rebased: failure (job rebased, run 49567368175 attempt 1: skipped)",
		},
		{
			name: "skipped_with_may_skip",
			exps: []Expectation{{Check: "rebased", Workflow: ".github/workflows/commitlint.yml", Job: "rebased", MaySkip: true}},
			modify: func(t *testing.T, g *gateInputs) {
				g.setJob(t, commitlintPR, "rebased", "completed", "skipped")
			},
			want: "success",
			line: "rebased: success (job rebased, run 49567368175 attempt 1: skipped)",
		},
		{
			name: "cancelled",
			modify: func(t *testing.T, g *gateInputs) {
				g.setJob(t, ciPR, "SBOM", "completed", "cancelled")
			},
			want: "failure",
			line: "SBOM: failure (job SBOM, run 49567368214 attempt 1: cancelled)",
		},
		{
			name: "timed_out",
			modify: func(t *testing.T, g *gateInputs) {
				g.setJob(t, ciPR, "SBOM", "completed", "timed_out")
			},
			want: "failure",
		},
		{
			name: "failure_wins_over_pending",
			modify: func(t *testing.T, g *gateInputs) {
				g.setJob(t, ciPR, "SBOM", "completed", "failure")
				g.setJob(t, ciPR, "coverage", "queued", "")
			},
			want: "failure",
		},
		{
			name: "policy_from_wrong_app",
			modify: func(_ *testing.T, g *gateInputs) {
				g.checks[0].AppID = mgActions
			},
			want: "pending",
			line: "policy: pending (no check run policy of app 6026593 at the head)",
		},
		{
			name: "policy_failure",
			modify: func(_ *testing.T, g *gateInputs) {
				g.checks[0].Conclusion = "failure"
			},
			want: "failure",
			line: "policy: failure (check run 152623761039: failure)",
		},
		{
			name: "policy_in_progress",
			modify: func(_ *testing.T, g *gateInputs) {
				g.checks[0].Status, g.checks[0].Conclusion = "in_progress", ""
			},
			want: "pending",
			line: "policy: pending (check run 152623761039: in_progress)",
		},
		{
			name: "policy_newest_wins",
			modify: func(_ *testing.T, g *gateInputs) {
				older := g.checks[0]
				older.ID, older.Conclusion = 152623000001, "failure"
				older.StartedAt = older.StartedAt.Add(-time.Minute)
				g.checks = append(g.checks, older)
			},
			want: "success",
			line: "policy: success (check run 152623761039)",
		},
		{
			name: "policy_at_other_commit",
			modify: func(_ *testing.T, g *gateInputs) {
				g.checks[0].HeadSHA = "0000000000000000000000000000000000000001"
			},
			want: "pending",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			g := loadGateInputs(t)
			if c.modify != nil {
				c.modify(t, &g)
			}
			e := exps
			if c.exps != nil {
				e = c.exps
			}
			got := EvaluateMergeGate(e, mgHead, g.runs, g.jobs, g.checks, mgController)
			if got.Conclusion != c.want {
				t.Errorf("conclusion %s, want %s\n%s", got.Conclusion, c.want, strings.Join(got.Lines, "\n"))
			}
			if len(got.Lines) != len(e) {
				t.Errorf("%d lines for %d expectations", len(got.Lines), len(e))
			}
			if c.line != "" && !slices.Contains(got.Lines, c.line) {
				t.Errorf("line %q missing in\n%s", c.line, strings.Join(got.Lines, "\n"))
			}
		})
	}
}

func writeGateInputs(t *testing.T, dir string, g gateInputs) (runs, jobs, checks string) {
	t.Helper()
	write := func(name string, v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	type rawRun struct {
		ID         int64  `json:"id"`
		Path       string `json:"path"`
		Event      string `json:"event"`
		HeadSHA    string `json:"head_sha"`
		Attempt    int    `json:"run_attempt"`
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
	}
	rr := []rawRun{}
	for _, r := range g.runs {
		rr = append(rr, rawRun(r))
	}
	type rawJob struct {
		RunID      int64  `json:"run_id"`
		Attempt    int    `json:"run_attempt"`
		Name       string `json:"name"`
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
	}
	rj := []rawJob{}
	for _, j := range g.jobs {
		rj = append(rj, rawJob{j.RunID, j.Attempt, j.Name, j.Status, j.Conclusion})
	}
	rc := []map[string]any{}
	for _, c := range g.checks {
		rc = append(rc, map[string]any{"id": c.ID, "name": c.Name, "status": c.Status, "conclusion": c.Conclusion,
			"head_sha": c.HeadSHA, "started_at": c.StartedAt, "app": map[string]any{"id": c.AppID}})
	}
	return write("runs.json", []any{map[string]any{"workflow_runs": rr}}),
		write("jobs.json", []any{map[string]any{"jobs": rj}}),
		write("checks.json", []any{map[string]any{"check_runs": rc}})
}

func TestRunMergeGate(t *testing.T) {
	expect := "../../.github/policy/required-checks.txt"
	for _, c := range []struct {
		name    string
		modify  func(g *gateInputs)
		wantErr error
		want    string
	}{
		{name: "success", want: "Conclusion: success"},
		{name: "failure", modify: func(g *gateInputs) { g.jobs[0].Conclusion = "failure" }, wantErr: errGate, want: "Conclusion: failure"},
		{name: "pending", modify: func(g *gateInputs) { g.checks = nil }, wantErr: errPending, want: "Conclusion: pending"},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := loadGateInputs(t)
			if c.modify != nil {
				c.modify(&g)
			}
			runs, jobs, checks := writeGateInputs(t, t.TempDir(), g)
			var out bytes.Buffer
			err := runMergeGate([]string{"-expect", expect, "-head", mgHead, "-runs", runs, "-jobs", jobs, "-checks", checks, "-controller-app", "6026593"}, &out)
			if !errors.Is(err, c.wantErr) {
				t.Fatalf("error %v, want %v", err, c.wantErr)
			}
			if !strings.Contains(out.String(), c.want) || !strings.Contains(out.String(), "## Merge gate") ||
				!strings.Contains(out.String(), "- policy: ") {
				t.Errorf("summary lacks %q:\n%s", c.want, out.String())
			}
		})
	}

	g := loadGateInputs(t)
	runs, jobs, checks := writeGateInputs(t, t.TempDir(), g)
	for name, args := range map[string][]string{
		"head not hex":       {"-expect", expect, "-head", "HEAD", "-runs", runs, "-jobs", jobs, "-checks", checks, "-controller-app", "6026593"},
		"app id missing":     {"-expect", expect, "-head", mgHead, "-runs", runs, "-jobs", jobs, "-checks", checks},
		"runs missing":       {"-expect", expect, "-head", mgHead, "-jobs", jobs, "-checks", checks, "-controller-app", "6026593"},
		"extra argument":     {"-expect", expect, "-head", mgHead, "-runs", runs, "-jobs", jobs, "-checks", checks, "-controller-app", "6026593", "x"},
		"unreadable runs":    {"-expect", expect, "-head", mgHead, "-runs", runs + ".missing", "-jobs", jobs, "-checks", checks, "-controller-app", "6026593"},
		"jobs are not jobs":  {"-expect", expect, "-head", mgHead, "-runs", runs, "-jobs", expect, "-checks", checks, "-controller-app", "6026593"},
		"expect not tabbed":  {"-expect", runs, "-head", mgHead, "-runs", runs, "-jobs", jobs, "-checks", checks, "-controller-app", "6026593"},
		"checks are invalid": {"-expect", expect, "-head", mgHead, "-runs", runs, "-jobs", jobs, "-checks", expect, "-controller-app", "6026593"},
	} {
		var out bytes.Buffer
		err := runMergeGate(args, &out)
		if err == nil || errors.Is(err, errGate) || errors.Is(err, errPending) {
			t.Errorf("%s: error %v, want an input error", name, err)
		}
	}
}
