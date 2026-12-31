package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

// errPending reports that the merge gate cannot decide yet because a
// required check has not completed; the summary has already been printed.
var errPending = errors.New("gate pending")

// Expectation names the origin of a required check: the job named Job in
// the workflow file Workflow. A check with Workflow and Job "-" is posted by
// the controller app instead of a workflow job.
type Expectation struct {
	Check, Workflow, Job string
	MaySkip              bool
}

// ParseExpectations reads lines of the form
// "<check name>\t<workflow path>\t<job name>[\tmay-skip]". The fields are
// separated by tabs because check names contain spaces. Text after a "#"
// and blank lines are ignored.
func ParseExpectations(r io.Reader) ([]Expectation, error) {
	var out []Expectation
	seen := map[string]bool{}
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line, _, _ := strings.Cut(sc.Text(), "#")
		line = strings.TrimRight(line, " \t")
		if strings.TrimSpace(line) == "" {
			continue
		}
		f := strings.Split(line, "\t")
		for i := range f {
			f[i] = strings.TrimSpace(f[i])
		}
		if len(f) < 3 || len(f) > 4 || f[0] == "" || f[1] == "" || f[2] == "" {
			return nil, fmt.Errorf("line %d: want \"<check>\\t<workflow>\\t<job>[\\tmay-skip]\"", n)
		}
		e := Expectation{Check: f[0], Workflow: f[1], Job: f[2]}
		if len(f) == 4 {
			if f[3] != "may-skip" {
				return nil, fmt.Errorf("line %d: unknown option %q", n, f[3])
			}
			e.MaySkip = true
		}
		switch {
		case e.Workflow == "-" || e.Job == "-":
			if e.Workflow != "-" || e.Job != "-" || e.MaySkip {
				return nil, fmt.Errorf("line %d: a check of the controller app has workflow \"-\", job \"-\" and no option", n)
			}
		case !strings.HasPrefix(e.Workflow, ".github/workflows/"):
			return nil, fmt.Errorf("line %d: workflow %q is not below .github/workflows/", n, e.Workflow)
		}
		if seen[e.Check] {
			return nil, fmt.Errorf("line %d: check %q listed twice", n, e.Check)
		}
		seen[e.Check] = true
		out = append(out, e)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, errors.New("no expectations")
	}
	return out, nil
}

// Run is a workflow run of GET /repos/{o}/{r}/actions/runs. Attempt is the
// latest attempt of the run.
type Run struct {
	ID         int64  `json:"id"`
	Path       string `json:"path"`
	Event      string `json:"event"`
	HeadSHA    string `json:"head_sha"`
	Attempt    int    `json:"run_attempt"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
}

// Job is a job of GET /repos/{o}/{r}/actions/runs/{id}/jobs?filter=all,
// which lists the jobs of every attempt of the run.
type Job struct {
	RunID       int64  `json:"run_id"`
	Attempt     int    `json:"run_attempt"`
	Name        string `json:"name"`
	Status      string `json:"status"`
	Conclusion  string `json:"conclusion"`
	CheckRunURL string `json:"check_run_url"`
}

// CheckRun is a check run of GET /repos/{o}/{r}/commits/{sha}/check-runs.
// AppID is the id of the app that created it.
type CheckRun struct {
	ID         int64
	Name       string
	Status     string
	Conclusion string
	AppID      int64
	HeadSHA    string
	StartedAt  time.Time
}

// GateResult is the outcome of the merge gate: Conclusion is success,
// failure or pending, and Lines has one line per expectation.
type GateResult struct {
	Conclusion string
	Lines      []string
	// States holds the state of each expectation, in the order of the
	// expectations.
	States []ExpectationState
}

// ExpectationState is the evaluated state of one expectation. Missing
// marks a completed run without the expected job.
type ExpectationState struct {
	Expectation
	State, Reason string
	Missing       bool
}

// decodePages decodes the output of gh api --paginate --slurp: a JSON array
// of response pages. Several such arrays may follow each other, as when the
// jobs of several runs are fetched one after another; an empty array stands
// for no pages. Input without any array is an error.
func decodePages[P any](r io.Reader) ([]P, error) {
	dec := json.NewDecoder(r)
	var out []P
	arrays := 0
	for {
		var pages []P
		err := dec.Decode(&pages)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("want JSON arrays of response pages: %w", err)
		}
		arrays++
		out = append(out, pages...)
	}
	if arrays == 0 {
		return nil, errors.New("no JSON array of response pages")
	}
	return out, nil
}

// ParseRuns reads the pages of GET /repos/{o}/{r}/actions/runs.
func ParseRuns(r io.Reader) ([]Run, error) {
	type page struct {
		Runs *[]Run `json:"workflow_runs"`
	}
	pages, err := decodePages[page](r)
	if err != nil {
		return nil, err
	}
	var out []Run
	for _, p := range pages {
		if p.Runs == nil {
			return nil, errors.New("a page has no workflow_runs")
		}
		out = append(out, *p.Runs...)
	}
	return out, nil
}

// ParseJobs reads the pages of GET /repos/{o}/{r}/actions/runs/{id}/jobs,
// for one or several runs.
func ParseJobs(r io.Reader) ([]Job, error) {
	type page struct {
		Jobs *[]Job `json:"jobs"`
	}
	pages, err := decodePages[page](r)
	if err != nil {
		return nil, err
	}
	var out []Job
	for _, p := range pages {
		if p.Jobs == nil {
			return nil, errors.New("a page has no jobs")
		}
		out = append(out, *p.Jobs...)
	}
	return out, nil
}

// ParseCheckRuns reads the pages of GET
// /repos/{o}/{r}/commits/{sha}/check-runs.
func ParseCheckRuns(r io.Reader) ([]CheckRun, error) {
	type raw struct {
		ID         int64     `json:"id"`
		Name       string    `json:"name"`
		Status     string    `json:"status"`
		Conclusion string    `json:"conclusion"`
		HeadSHA    string    `json:"head_sha"`
		StartedAt  time.Time `json:"started_at"`
		App        *struct {
			ID int64 `json:"id"`
		} `json:"app"`
	}
	type page struct {
		CheckRuns *[]raw `json:"check_runs"`
	}
	pages, err := decodePages[page](r)
	if err != nil {
		return nil, err
	}
	var out []CheckRun
	for _, p := range pages {
		if p.CheckRuns == nil {
			return nil, errors.New("a page has no check_runs")
		}
		for _, c := range *p.CheckRuns {
			cr := CheckRun{ID: c.ID, Name: c.Name, Status: c.Status, Conclusion: c.Conclusion, HeadSHA: c.HeadSHA, StartedAt: c.StartedAt}
			if c.App != nil {
				cr.AppID = c.App.ID
			}
			out = append(out, cr)
		}
	}
	return out, nil
}

// Gate states of a single expectation, ordered by precedence.
const (
	stateSuccess = iota
	statePending
	stateFailure
)

var stateNames = [...]string{"success", "pending", "failure"}

// EvaluateMergeGate decides whether the required checks of the head commit
// passed, counting only results of their expected origin.
//
// A workflow check counts only through the newest run of the workflow file
// Workflow at the head commit started by the event pull_request: the run
// with the highest id, and of equal ids the highest attempt. Only that run
// is judged. Runs of other events, such as a push of the head commit to
// another branch, are ignored, and check runs are not read for these
// checks, so a check run with the same name posted through the API, by
// any app, has no effect.
//
// In that run, the job named Job of the highest attempt counts. A
// successful job passes, a skipped one only with MaySkip; a job that has
// not completed is pending; every other conclusion fails. A run without
// the job is pending while it has not completed, and fails once it has
// completed. While a new attempt of the run is in progress, a job of an
// earlier attempt does not decide. No pull_request run at all is pending.
//
// A check of the controller app (Workflow "-") counts through the newest
// check run of that name at the head commit created by controllerAppID.
//
// The result is failure if one expectation fails, otherwise pending if one
// is pending, otherwise success.
func EvaluateMergeGate(exp []Expectation, head string, runs []Run, jobs []Job, checks []CheckRun, controllerAppID int64) GateResult {
	overall := stateSuccess
	var lines []string
	var states []ExpectationState
	for _, e := range exp {
		var st int
		var reason string
		missing := false
		if e.Workflow == "-" {
			st, reason = appCheckState(e, head, checks, controllerAppID)
		} else {
			st, reason, missing = jobState(e, head, runs, jobs)
		}
		overall = max(overall, st)
		lines = append(lines, fmt.Sprintf("%s: %s (%s)", e.Check, stateNames[st], reason))
		states = append(states, ExpectationState{Expectation: e, State: stateNames[st], Reason: reason, Missing: missing})
	}
	return GateResult{Conclusion: stateNames[overall], Lines: lines, States: states}
}

func jobState(e Expectation, head string, runs []Run, jobs []Job) (state int, reason string, missing bool) {
	var run *Run
	for i := range runs {
		r := &runs[i]
		if r.HeadSHA != head || r.Event != "pull_request" || r.Path != e.Workflow {
			continue
		}
		if run == nil || r.ID > run.ID || r.ID == run.ID && r.Attempt > run.Attempt {
			run = r
		}
	}
	if run == nil {
		return statePending, fmt.Sprintf("no pull_request run of %s at the head", e.Workflow), false
	}
	var best *Job
	for i := range jobs {
		j := &jobs[i]
		if j.RunID != run.ID || j.Name != e.Job {
			continue
		}
		switch {
		case best == nil, j.Attempt > best.Attempt:
			best = j
		case j.Attempt == best.Attempt && jobRank(*j, e) > jobRank(*best, e):
			// Two jobs of one attempt under the same name: the worse counts.
			best = j
		}
	}
	running := run.Status != "completed"
	if best == nil || running && best.Attempt < run.Attempt {
		if running {
			return statePending, fmt.Sprintf("run %d attempt %d of %s lists no job %s yet", run.ID, run.Attempt, e.Workflow, e.Job), false
		}
		return stateFailure, fmt.Sprintf("run %d attempt %d of %s completed without job %s", run.ID, run.Attempt, e.Workflow, e.Job), true
	}
	where := fmt.Sprintf("job %s, run %d attempt %d", best.Name, best.RunID, best.Attempt)
	switch st := jobRank(*best, e); {
	case best.Status != "completed":
		return st, where + ": " + best.Status, false
	case best.Conclusion == "success":
		return st, where, false
	default:
		return st, where + ": " + best.Conclusion, false
	}
}

// jobRank is the gate state of a single job.
func jobRank(j Job, e Expectation) int {
	switch {
	case j.Status != "completed":
		return statePending
	case j.Conclusion == "success", j.Conclusion == "skipped" && e.MaySkip:
		return stateSuccess
	default:
		return stateFailure
	}
}

func appCheckState(e Expectation, head string, checks []CheckRun, app int64) (int, string) {
	var best *CheckRun
	for i := range checks {
		c := &checks[i]
		if c.Name != e.Check || c.HeadSHA != head || c.AppID != app {
			continue
		}
		if best == nil || c.StartedAt.After(best.StartedAt) || c.StartedAt.Equal(best.StartedAt) && c.ID > best.ID {
			best = c
		}
	}
	switch {
	case best == nil:
		return statePending, fmt.Sprintf("no check run %s of app %d at the head", e.Check, app)
	case best.Status != "completed":
		return statePending, fmt.Sprintf("check run %d: %s", best.ID, best.Status)
	case best.Conclusion == "success":
		return stateSuccess, fmt.Sprintf("check run %d", best.ID)
	default:
		return stateFailure, fmt.Sprintf("check run %d: %s", best.ID, best.Conclusion)
	}
}

func mergeGateMarkdown(head string, r GateResult) string {
	var b strings.Builder
	b.WriteString("## Merge gate\n\n")
	fmt.Fprintf(&b, "head: %s\n\n", head)
	for _, l := range r.Lines {
		fmt.Fprintf(&b, "- %s\n", strings.NewReplacer("\r", " ", "\n", " ").Replace(l))
	}
	fmt.Fprintf(&b, "\nConclusion: %s\n", r.Conclusion)
	return b.String()
}

func parseFile[T any](name string, parse func(io.Reader) (T, error)) (T, error) {
	f, err := os.Open(name) //nolint:gosec // G304: reading the input file named on the command line is the purpose
	if err != nil {
		var zero T
		return zero, err
	}
	defer func() { _ = f.Close() }()
	v, err := parse(f)
	if err != nil {
		return v, fmt.Errorf("%s: %w", name, err)
	}
	return v, nil
}

// runMergeGate writes the summary as Markdown to stdout. It returns errGate
// for the conclusion failure and errPending for pending.
func runMergeGate(args []string, stdout io.Writer) (err error) {
	fs := flag.NewFlagSet("mergegate", flag.ContinueOnError)
	rep := newGateReport("mergegate", categoryPolicy, "")
	rep.register(fs)
	expect := fs.String("expect", "", "expected origins of the required checks, taken from main (required)")
	head := fs.String("head", "", "head commit of the pull request (required)")
	runsFile := fs.String("runs", "", "workflow runs of the head commit from gh api --paginate --slurp (required)")
	jobsFile := fs.String("jobs", "", "jobs of these runs with filter=all from gh api --paginate --slurp (required)")
	checksFile := fs.String("checks", "", "check runs of the head commit from gh api --paginate --slurp (required)")
	app := fs.String("controller-app", "", "app id of the controller app (required)")
	if err := rep.parse(fs, args); err != nil {
		return err
	}
	if rep.enabled() && rep.commit != *head {
		return errors.New("mergegate: -commit must be the -head commit")
	}
	defer func() { err = rep.finish(err) }()
	if fs.NArg() > 0 {
		return fmt.Errorf("mergegate: unexpected arguments %q", fs.Args())
	}
	if *expect == "" || *runsFile == "" || *jobsFile == "" || *checksFile == "" || *app == "" {
		return errors.New("mergegate: -expect, -head, -runs, -jobs, -checks and -controller-app are required")
	}
	if !hexRE.MatchString(*head) {
		return errors.New("mergegate: -head must be a full lowercase hex commit id")
	}
	appID, err := strconv.ParseInt(*app, 10, 64)
	if err != nil || appID <= 0 {
		return errors.New("mergegate: -controller-app must be a positive integer")
	}
	exps, err := parseFile(*expect, ParseExpectations)
	if err != nil {
		return err
	}
	runs, err := parseFile(*runsFile, ParseRuns)
	if err != nil {
		return err
	}
	jobs, err := parseFile(*jobsFile, ParseJobs)
	if err != nil {
		return err
	}
	checks, err := parseFile(*checksFile, ParseCheckRuns)
	if err != nil {
		return err
	}
	res := EvaluateMergeGate(exps, *head, runs, jobs, checks, appID)
	if _, err := io.WriteString(stdout, mergeGateMarkdown(*head, res)); err != nil {
		return err
	}
	reportMergeGate(rep, res)
	switch res.Conclusion {
	case "failure":
		return errGate
	case "pending":
		return errPending
	}
	return nil
}

// reportMergeGate adds an item for each expectation that did not pass. A
// failure only because expected jobs are missing from completed runs is
// an infrastructure failure; any other failure is a policy failure.
func reportMergeGate(rep *gateReport, res GateResult) {
	failed, missing := 0, 0
	for _, s := range res.States {
		reason := ""
		switch {
		case s.State == stateNames[stateSuccess]:
			continue
		case s.Missing:
			reason, missing = "job_missing", missing+1
		case s.State == stateNames[stateFailure]:
			reason = "check_failed"
		default:
			reason = "check_pending"
		}
		if s.State == stateNames[stateFailure] {
			failed++
		}
		it := Item{Reason: reason, Expected: s.Check + ": success", Actual: fmt.Sprintf("%s: %s (%s)", s.Check, s.State, s.Reason)}
		if s.Workflow != "-" {
			it.File = s.Workflow
		}
		rep.add(it)
	}
	if failed > 0 && failed == missing {
		rep.setCategory(categoryInfrastructure)
	}
}
