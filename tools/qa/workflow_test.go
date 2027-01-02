package main

import (
	"crypto/sha256"
	"encoding/pem"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// indent returns the number of leading spaces of a line.
func indent(l string) int { return len(l) - len(strings.TrimLeft(l, " ")) }

// block returns the lines after lines[i] that are indented deeper than
// lines[i] itself or are blank, that is the YAML value nested below it.
// A nested key whose own indentation is minIndent or less ends the block.
func block(lines []string, i, minIndent int) []string {
	var out []string
	for _, l := range lines[i+1:] {
		if strings.TrimSpace(l) != "" && indent(l) <= minIndent {
			break
		}
		out = append(out, l)
	}
	return out
}

// TestPolicyWorkflowInvariants is a tripwire against accidental regressions
// in the privileged policy workflow, not a security boundary: it reads the
// workflow files as plain text. The boundary is the binding of the app
// secrets to the environment ci-controller and the integration_id of the
// required check.
func TestPolicyWorkflowInvariants(t *testing.T) {
	data, err := os.ReadFile("../../.github/workflows/policy.yml")
	if err != nil {
		t.Fatal(err)
	}
	policy := string(data)
	lines := strings.Split(policy, "\n")

	// The last entry keeps the lookup of pull requests by head commit
	// restricted to pull requests into main.
	for _, want := range []string{"permissions: {}", "environment: ci-controller", `.base.ref == "main"`} {
		if !strings.Contains(policy, want) {
			t.Errorf("policy.yml: %q is missing", want)
		}
	}
	// Runs for the same head commit run one after another, whichever
	// event started them. A running evaluation is not cancelled: a
	// cancelled job would complete the check run as "evaluator cancelled"
	// and turn the status of the pull request red.
	if !strings.Contains(policy, "group: policy-${{ github.event.pull_request.head.sha || github.event.workflow_run.head_sha }}") {
		t.Error("policy.yml: the concurrency group is not the head commit")
	}
	if err := cancelInProgressFalse(policy); err != "" {
		t.Errorf("policy.yml: %s", err)
	}
	if strings.Contains(policy, "ref: ${{ github.event.pull_request.head") {
		t.Error("policy.yml: a ref points to the pull request head")
	}
	if strings.Contains(policy, "github.head_ref") {
		t.Error("policy.yml: uses github.head_ref")
	}

	checkouts := 0
	for i, l := range lines {
		trimmed := strings.TrimSpace(l)
		if strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.Contains(l, "actions/checkout") {
			checkouts++
			// The step is the item that starts at the "- " before "uses:"
			// or at "uses:" itself; its keys are nested deeper than "- ".
			step := indent(l)
			if strings.HasPrefix(trimmed, "uses:") && i > 0 && strings.HasPrefix(strings.TrimSpace(lines[i-1]), "- ") {
				step = indent(lines[i-1])
			}
			for _, s := range append([]string{l}, block(lines, i, step)...) {
				if strings.Contains(strings.ToLower(s), "head") {
					t.Errorf("policy.yml: the checkout refers to the head: %q", strings.TrimSpace(s))
				}
			}
		}
		if strings.Contains(l, "FETCH_HEAD") &&
			!strings.Contains(l, "git rev-parse") && !strings.Contains(l, "git diff") && !strings.Contains(l, "git merge-base") {
			t.Errorf("policy.yml: FETCH_HEAD outside git rev-parse, git diff or git merge-base: %q", trimmed)
		}
		if strings.HasPrefix(trimmed, "run:") || strings.HasPrefix(trimmed, "- run:") {
			body := strings.Join(append([]string{l}, block(lines, i, indent(l))...), "\n")
			if !strings.Contains(body, "set -euo pipefail") {
				t.Errorf("policy.yml: run at line %d lacks set -euo pipefail", i+1)
			}
			if strings.Contains(body, "${{") {
				t.Errorf("policy.yml: run at line %d expands an expression; pass it through env", i+1)
			}
		}
	}
	if checkouts != 1 {
		t.Errorf("policy.yml: %d checkouts, want 1", checkouts)
	}

	data, err = os.ReadFile("../../.github/workflows/policy-trigger.yml")
	if err != nil {
		t.Fatal(err)
	}
	trigger := string(data)
	for _, bad := range []string{"secrets.", "environment:", "actions/checkout"} {
		if strings.Contains(trigger, bad) {
			t.Errorf("policy-trigger.yml: contains %q", bad)
		}
	}
	if !strings.Contains(trigger, "permissions: {}") {
		t.Error("policy-trigger.yml: \"permissions: {}\" is missing")
	}
}

// cancelInProgressFalse returns a description of the problem unless the
// text has at least one cancel-in-progress key outside comments and every
// such key has exactly the value false.
func cancelInProgressFalse(text string) string {
	found := 0
	for i, l := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(l)
		key, value, ok := strings.Cut(trimmed, ":")
		if !ok || strings.TrimPrefix(key, "- ") != "cancel-in-progress" {
			continue
		}
		found++
		if v, _, _ := strings.Cut(value, " #"); strings.TrimSpace(v) != "false" {
			return fmt.Sprintf("cancel-in-progress at line %d is %q, want false", i+1, strings.TrimSpace(v))
		}
	}
	if found == 0 {
		return "no cancel-in-progress key"
	}
	return ""
}

func TestCancelInProgressFalse(t *testing.T) {
	for name, text := range map[string]string{
		"false":                  "concurrency:\n  group: x\n  cancel-in-progress: false\n",
		"false with comment":     "  cancel-in-progress: false # see above\n",
		"several keys all false": "  cancel-in-progress: false\n      cancel-in-progress: false\n",
	} {
		if err := cancelInProgressFalse(text); err != "" {
			t.Errorf("%s: %s", name, err)
		}
	}
	for name, text := range map[string]string{
		"true":                  "  cancel-in-progress: true\n",
		"expression":            "  cancel-in-progress: ${{ true }}\n",
		"false only in comment": "# cancel-in-progress: false\n  cancel-in-progress: true\n",
		"only a comment":        "concurrency:\n  # cancel-in-progress: false\n",
		"one of two true":       "  cancel-in-progress: false\n  cancel-in-progress: true\n",
		"no key":                "concurrency:\n  group: x\n",
		"empty value":           "  cancel-in-progress:\n",
	} {
		if err := cancelInProgressFalse(text); err == "" {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestReleaseSecretsInEnvironment is a tripwire: every job that reads the
// release app secrets must run in the environment release, whose deployment
// branches are restricted to main, so that a pull request branch cannot read
// them. It reads the workflow files as plain text.
func TestReleaseSecretsInEnvironment(t *testing.T) {
	files, err := filepath.Glob("../../.github/workflows/*.yml")
	if err != nil || len(files) == 0 {
		t.Fatalf("no workflow files found: %v", err)
	}
	found := 0
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Base(f)
		if strings.Contains(string(data), "secrets.RELEASE_PLEASE_APP_ID") {
			t.Errorf("%s: references the unused secret RELEASE_PLEASE_APP_ID", name)
		}
		lines := strings.Split(string(data), "\n")
		for i, l := range lines {
			if l != "jobs:" {
				continue
			}
			// Jobs are the keys one level below "jobs:".
			var job string
			var body []string
			flush := func() {
				text := strings.Join(body, "\n")
				if job == "" || !strings.Contains(text, "secrets.RELEASE_PLEASE_APP_") {
					return
				}
				found++
				has := false
				for _, b := range body {
					if indent(b) == 4 && strings.TrimSpace(b) == "environment: release" {
						has = true
					}
				}
				if !has {
					t.Errorf("%s: job %s reads secrets.RELEASE_PLEASE_APP_* without environment: release", name, job)
				}
			}
			for _, b := range block(lines, i, 0) {
				if indent(b) == 2 && strings.HasSuffix(strings.TrimSpace(b), ":") && !strings.HasPrefix(strings.TrimSpace(b), "#") {
					flush()
					job, body = strings.TrimSuffix(strings.TrimSpace(b), ":"), nil
					continue
				}
				body = append(body, b)
			}
			flush()
		}
	}
	if found == 0 {
		t.Error("no job reads secrets.RELEASE_PLEASE_APP_*; the test no longer checks anything")
	}
}

// TestGateTripwire checks that the jobs which run tests of the pull request
// before they evaluate a gate end with a step that fails when the run
// changed a tracked file of the gates. It reads the workflow files as
// plain text.
func TestGateTripwire(t *testing.T) {
	const tripwire = "git diff --exit-code -- .github/quality tools/qa scripts Makefile"
	for file, job := range map[string]string{"ci.yml": "coverage", "bench.yml": "bench"} {
		data, err := os.ReadFile("../../.github/workflows/" + file)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(string(data), "\n")
		var steps [][]string
		for i, l := range lines {
			if l != "  "+job+":" {
				continue
			}
			for _, b := range block(lines, i, 2) {
				if strings.HasPrefix(b, "      - ") {
					steps = append(steps, nil)
				}
				if len(steps) > 0 {
					steps[len(steps)-1] = append(steps[len(steps)-1], b)
				}
			}
		}
		if len(steps) == 0 {
			t.Errorf("%s: job %s has no steps", file, job)
			continue
		}
		last := strings.Join(steps[len(steps)-1], "\n")
		if !strings.Contains(last, tripwire) || !strings.Contains(last, "set -euo pipefail") || strings.Contains(last, "if:") {
			t.Errorf("%s: the last step of job %s is not the tripwire:\n%s", file, job, last)
		}
	}
}

// TestPolicyDriftWorkflow is a tripwire: the drift run compares the live
// ruleset with the recorded one by its updated_at and must not fetch the
// version history, which the app token cannot read (HTTP 403). It reads the
// workflow file as plain text.
func TestPolicyDriftWorkflow(t *testing.T) {
	data, err := os.ReadFile("../../.github/workflows/policy-drift.yml")
	if err != nil {
		t.Fatal(err)
	}
	drift := string(data)
	for _, want := range []string{
		"permissions: {}",
		`gh api "repos/${REPO}/rulesets/${RULESET_ID}" > "$RUNNER_TEMP/got.json"`,
		`-got "$RUNNER_TEMP/got.json"`,
		// Exit status 2 is an input or usage error, not a list of
		// differences; the summary must not present it as drift.
		`elif [ "$status" -eq 1 ]; then`,
		"qa ruleset failed with exit status",
	} {
		if !strings.Contains(drift, want) {
			t.Errorf("policy-drift.yml: %q is missing", want)
		}
	}
	for _, unwanted := range []string{"/history", "-history"} {
		if strings.Contains(drift, unwanted) {
			t.Errorf("policy-drift.yml: %q present; the app token cannot read the history", unwanted)
		}
	}
	lines := strings.Split(drift, "\n")
	for i, l := range lines {
		trimmed := strings.TrimSpace(l)
		if !strings.HasPrefix(trimmed, "run:") && !strings.HasPrefix(trimmed, "- run:") {
			continue
		}
		body := strings.Join(append([]string{l}, block(lines, i, indent(l))...), "\n")
		if !strings.Contains(body, "set -euo pipefail") {
			t.Errorf("policy-drift.yml: run at line %d lacks set -euo pipefail", i+1)
		}
		if strings.Contains(body, "${{") {
			t.Errorf("policy-drift.yml: run at line %d expands an expression; pass it through env", i+1)
		}
	}
}

// TestMergeGateWorkflowInvariants is a tripwire against accidental
// regressions in the privileged merge gate workflow, like
// TestPolicyWorkflowInvariants. It reads the workflow file as plain text.
func TestMergeGateWorkflowInvariants(t *testing.T) {
	data, err := os.ReadFile("../../.github/workflows/merge-gate.yml")
	if err != nil {
		t.Fatal(err)
	}
	gate := string(data)
	lines := strings.Split(gate, "\n")

	for _, want := range []string{
		"permissions: {}",
		"environment: ci-controller",
		`.base.ref == "main"`,
		// One evaluation per head commit; a running one is not cancelled.
		"group: merge-gate-${{ matrix.head }}",
		"cancel-in-progress: false",
		// workflow_dispatch names the head commit it expects.
		"INPUT_HEAD: ${{ inputs.head }}",
		`[ "$head" = "$INPUT_HEAD" ]`,
		// After a review, Policy runs with the head commit of main; every
		// open pull request into main is evaluated then. Any other run at
		// the head commit of main selects nothing.
		`if [ "$RUN_NAME" = "Policy" ] && [ "$RUN_EVENT" = "workflow_run" ]; then`,
		`"repos/${REPO}/pulls?state=open&base=main&per_page=100"`,
		`elif [ "$RUN_HEAD" = "$main" ]; then`,
		// The pre-check reads the pull_request runs of the head commit and
		// the merge-gate check runs, the expectations and the jq program
		// from the main checkout, and evaluates when it fails.
		`"repos/${REPO}/actions/runs?head_sha=${1}&event=pull_request&per_page=100"`,
		`"repos/${REPO}/commits/${1}/check-runs?check_name=merge-gate&app_id=${CONTROLLER_APP_ID}&filter=all&per_page=100"`,
		`--rawfile expect "$GITHUB_WORKSPACE/.github/policy/required-checks.txt"`,
		`-f "$GITHUB_WORKSPACE/tools/qa/mergegate-precheck.jq"`,
		`if decision=$(precheck "$RUN_HEAD") && [[ "$decision" =~ $decision_re ]]; then`,
		`echo "::warning::The pre-check failed or gave no valid decision; evaluating ${RUN_HEAD}."`,
		// The newest merge-gate check run of the head commit is updated.
		// GitHub does not reopen a completed check run: a final result
		// updates it in place, a pending result creates a new check run
		// next to it. A new check run is also created when there is none.
		"| sort_by(.started_at, .id) | last | select(. != null) | [.id, .status] | @tsv')",
		`echo "prior=${prior}" >> "$GITHUB_OUTPUT"`,
		`if [ "$status" = "completed" ]; then`,
		`elif [ "$CONCLUSION" != "pending" ]; then` + "\n" + `            target="$PRIOR_ID"`,
		`created=$(gh api -X POST "repos/${REPO}/check-runs" --input "$dir/check-new.json"`,
		`got=$(gh api -X PATCH "repos/${REPO}/check-runs/${target}" --input "$dir/check.json"`,
		// Fallback: a completed check run that does not accept the final
		// result, the ambiguous failure or the evaluator error is replaced
		// by a new completed check run, verified by status, conclusion and
		// app, so that a stale success never stays the newest one.
		"--jq '[.id, .status, (.conclusion // \"none\"), .app.id] | @tsv')",
		`if ! [[ "$target" =~ ^[1-9][0-9]*$ ]] || [ "$new_app" != "$CONTROLLER_APP_ID" ]; then`,
		`if [ "$got" != "$want" ] && [ -z "$CHECK_ID" ]; then` + "\n" +
			`              echo "::warning::Check run ${target} did not accept the result; a new check run is created."` + "\n" +
			`              create_check "$dir/check.json"`,
		`created=$(gh api -X POST "repos/${REPO}/check-runs" --input "$RUNNER_TEMP/check-ambiguous-new.json"`,
		`created=$(gh api -X POST "repos/${REPO}/check-runs" --input "$RUNNER_TEMP/check-error-new.json"`,
		// The ambiguous result and the error path complete the check run in
		// use or, failing that, the newest one, even if it is completed.
		"CHECK_ID: ${{ steps.check.outputs.id || steps.check.outputs.prior }}",
		"CHECK_ID: ${{ steps.update.outputs.id || steps.check.outputs.id || steps.check.outputs.prior }}",
		"if: (failure() || cancelled()) && (steps.update.outputs.id != '' || steps.check.outputs.id != '' || steps.check.outputs.prior != '')",
		// The state set is checked in the response.
		`if [ "$got" != "$want" ]; then`,
		// Several open pull requests with the head commit fail the check.
		`title: "ambiguous pull request"`,
		"if: steps.pr.outputs.mode == 'evaluate' || steps.pr.outputs.mode == 'ambiguous'",
		// Only pull_request runs are read.
		`select(.event == "pull_request") | .id`,
		"workflows: [CI, Security, Commit Lint, Mutation Testing, Benchmarks, Policy]",
		`CONTROLLER_APP_ID: "6026593"`,
		"jobs?filter=all",
		"-controller-app \"$CONTROLLER_APP_ID\"",
		`-expect "$GITHUB_WORKSPACE/.github/policy/required-checks.txt"`,
		"3) echo \"conclusion=pending\"",
	} {
		if !strings.Contains(gate, want) {
			t.Errorf("merge-gate.yml: %q is missing", want)
		}
	}
	if err := cancelInProgressFalse(gate); err != "" {
		t.Errorf("merge-gate.yml: %s", err)
	}
	// Only workflow_run and workflow_dispatch start the gate; the head
	// commit is never fetched.
	for _, bad := range []string{
		"pull_request_target", "pull_request:", "push:", "github.head_ref", "git fetch", "FETCH_HEAD", "refs/pull/", `.event == "push"`, "cancel-in-progress: true",
		// A run at the head commit of main no longer selects every pull
		// request.
		`|| [ "$RUN_HEAD" = "$main" ]`,
		// The check run is no longer taken over only while in progress.
		`select(. != null and .status != "completed")`,
		// A completed check run is never reopened.
		"check-reopen.json", `status: "in_progress", details_url: $url, output: {title: "Evaluating`,
	} {
		if strings.Contains(gate, bad) {
			t.Errorf("merge-gate.yml: contains %q", bad)
		}
	}
	// The job select runs without the controller key, with read
	// permissions only, and checks out only the expectations and the
	// pre-check of main.
	selectJob := false
	for i, l := range lines {
		if l != "  select:" {
			continue
		}
		selectJob = true
		body := strings.Join(block(lines, i, 2), "\n")
		for _, bad := range []string{"secrets.", "environment:", ": write"} {
			if strings.Contains(body, bad) {
				t.Errorf("merge-gate.yml: job select contains %q", bad)
			}
		}
		for _, want := range []string{
			"actions: read", "checks: read", "contents: read", "pull-requests: read",
			"sparse-checkout: |\n            .github/policy/required-checks.txt\n            tools/qa/mergegate-precheck.jq\n",
			"sparse-checkout-cone-mode: false",
			// A failed checkout leaves the files missing; the pre-check
			// then fails and the head commit is evaluated.
			"continue-on-error: true",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("merge-gate.yml: job select lacks %q", want)
			}
		}
		if n := strings.Count(body, "actions/checkout"); n != 1 {
			t.Errorf("merge-gate.yml: job select has %d checkouts, want 1", n)
		}
	}
	if !selectJob {
		t.Error("merge-gate.yml: no job select")
	}

	checkouts := 0
	for i, l := range lines {
		trimmed := strings.TrimSpace(l)
		if strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.Contains(l, "actions/checkout") {
			checkouts++
			step := indent(l)
			if strings.HasPrefix(trimmed, "uses:") && i > 0 && strings.HasPrefix(strings.TrimSpace(lines[i-1]), "- ") {
				step = indent(lines[i-1])
			}
			body := append([]string{l}, block(lines, i, step)...)
			hasMain := false
			for _, s := range body {
				if strings.Contains(strings.ToLower(s), "head") || strings.Contains(s, "workflow_run") {
					t.Errorf("merge-gate.yml: the checkout refers to the head: %q", strings.TrimSpace(s))
				}
				if strings.TrimSpace(s) == "ref: main" {
					hasMain = true
				}
			}
			if !hasMain {
				t.Error("merge-gate.yml: the checkout is not ref: main")
			}
			if !slices.ContainsFunc(body, func(s string) bool { return strings.TrimSpace(s) == "persist-credentials: false" }) {
				t.Error("merge-gate.yml: the checkout persists credentials")
			}
		}
		if strings.HasPrefix(trimmed, "run:") || strings.HasPrefix(trimmed, "- run:") {
			body := strings.Join(append([]string{l}, block(lines, i, indent(l))...), "\n")
			if !strings.Contains(body, "set -euo pipefail") {
				t.Errorf("merge-gate.yml: run at line %d lacks set -euo pipefail", i+1)
			}
			if strings.Contains(body, "${{") {
				t.Errorf("merge-gate.yml: run at line %d expands an expression; pass it through env", i+1)
			}
		}
	}
	if checkouts != 2 {
		t.Errorf("merge-gate.yml: %d checkouts, want 2 (select and evaluate)", checkouts)
	}
}

// TestRequiredWorkflowsOnlyForMain checks that every workflow listed in
// .github/policy/required-checks.txt runs on pull_request only for pull
// requests into main. The merge gate counts the newest pull_request run of
// a head commit; a pull request from the same head into another branch
// must not start a newer run. It reads the workflow files as plain text.
func TestRequiredWorkflowsOnlyForMain(t *testing.T) {
	exps := readExpectations(t, "../../.github/policy/required-checks.txt")
	seen := map[string]bool{}
	for _, e := range exps {
		if e.Workflow == "-" || seen[e.Workflow] {
			continue
		}
		seen[e.Workflow] = true
		data, err := os.ReadFile(filepath.Join("../..", e.Workflow))
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(string(data), "\n")
		found := false
		for i, l := range lines {
			if l != "on:" {
				continue
			}
			for j, b := range block(lines, i, 0) {
				if b != "  pull_request:" {
					continue
				}
				found = true
				var body []string
				for _, c := range block(lines, i+1+j, 2) {
					if strings.TrimSpace(c) != "" && !strings.HasPrefix(strings.TrimSpace(c), "#") {
						body = append(body, strings.TrimSpace(c))
					}
				}
				if !slices.Equal(body, []string{"branches: [main]"}) {
					t.Errorf("%s: pull_request is filtered by %q, want only \"branches: [main]\"", e.Workflow, body)
				}
			}
		}
		if !found {
			t.Errorf("%s: no pull_request trigger", e.Workflow)
		}
	}
	if len(seen) == 0 {
		t.Error("no workflow in required-checks.txt; the test no longer checks anything")
	}
}

// jobSteps returns the steps of job in a workflow file, each as its lines.
func jobSteps(t *testing.T, file, job string) [][]string {
	t.Helper()
	data, err := os.ReadFile("../../.github/workflows/" + file)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(data), "\n")
	var steps [][]string
	for i, l := range lines {
		if l != "  "+job+":" {
			continue
		}
		for _, b := range block(lines, i, 2) {
			if strings.HasPrefix(b, "      - ") {
				steps = append(steps, nil)
			}
			if len(steps) > 0 {
				steps[len(steps)-1] = append(steps[len(steps)-1], b)
			}
		}
	}
	if len(steps) == 0 {
		t.Fatalf("%s: job %s has no steps", file, job)
	}
	return steps
}

const uploadArtifact = "uses: actions/upload-artifact@cf430e030ddbb5b0abf93d22962f4752f3646cd9 # v7.0.2"

// TestReportUploads is a tripwire: every job that runs a gate of qa writes
// its gate report and uploads it even when the job fails, and a missing
// report fails the upload. In the privileged jobs the upload is the last
// step, after the step that completes the check run after an error, so
// that a failed upload cannot change the check run. In the jobs with a
// gate file tripwire, the tripwire stays last. It reads the workflow files
// as plain text.
func TestReportUploads(t *testing.T) {
	for _, c := range []struct {
		file, job, gate string
		// call is the text that passes -report and -commit to qa; it may
		// go through make.
		call []string
		cond string
		// path is the exact path line of the upload.
		path string
		// last: the upload is the last step; otherwise the gate file
		// tripwire is.
		last bool
	}{
		{"ci.yml", "coverage", "coverage", []string{`make coverage QA_REPORT="$PWD/report-coverage.json"`}, "if: always()", "path: report-coverage.json", false},
		{"bench.yml", "bench", "bench", []string{`QA_REPORT="$PWD/report-bench.json"`}, "if: always()", "path: report-bench.json", false},
		{"mutation.yml", "select", "select", []string{`-report "$PWD/report-select.json"`, `-commit "$commit"`}, "if: always()", "path: report-select.json", true},
		{"mutation.yml", "pr", "mutdiff", []string{`-report "$PWD/report-mutdiff.json"`, `-commit "$head"`}, "if: always()", "path: report-mutdiff.json", true},
		{"mutation.yml", "ratchet", "mutation", []string{`QA_REPORT="$PWD/report-mutation.json"`}, "if: always()", "path: report-mutation.json", true},
		{"policy.yml", "evaluate", "policy", []string{`-report "$dir/report-policy.json"`, `-commit "$HEAD_SHA"`}, "if: always() && steps.pr.outputs.mode == 'evaluate'", "path: ${{ runner.temp }}/policy/report-policy.json", true},
		{"merge-gate.yml", "evaluate", "mergegate", []string{`-report "$dir/report-mergegate.json"`, `-commit "$HEAD_SHA"`}, "if: always() && steps.pr.outputs.mode == 'evaluate'", "path: ${{ runner.temp }}/merge-gate/report-mergegate.json", true},
		{"policy-drift.yml", "drift", "ruleset", []string{`-report "$RUNNER_TEMP/report-ruleset.json"`, `-commit "$commit"`}, "if: always()", "path: ${{ runner.temp }}/report-ruleset.json", true},
		{"ci.yml", "fuzz-run", "fuzz", []string{`-report "$RUNNER_TEMP/fuzz/report-fuzz.json" -commit "$commit"`}, "if: always()", "path: ${{ runner.temp }}/fuzz/report-fuzz.json", true},
		{"fuzz.yml", "fuzz", "fuzz", []string{`-report "$RUNNER_TEMP/fuzz/report-fuzz.json" -commit "$commit"`}, "if: always()", "path: ${{ runner.temp }}/fuzz/report-fuzz.json", true},
		{"ci.yml", "differential", "differential", []string{`-report "$RUNNER_TEMP/report-differential.json" -commit "$GITHUB_SHA"`}, "if: always()", "path: ${{ steps.paths.outputs.temp }}/report-differential.json", true},
		{"ci.yml", "architecture", "architecture", []string{`-report "$RUNNER_TEMP/report-architecture.json" -commit "$GITHUB_SHA"`}, "if: always()", "path: ${{ runner.temp }}/report-architecture.json", true},
		{"differential.yml", "external", "differential", []string{`-report "$RUNNER_TEMP/report-differential.json" -commit "$GITHUB_SHA"`}, "if: always()", "path: ${{ steps.paths.outputs.temp }}/report-differential.json", true},
	} {
		steps := jobSteps(t, c.file, c.job)
		var all []string
		upload := -1
		for i, s := range steps {
			text := strings.Join(s, "\n")
			all = append(all, text)
			if strings.Contains(text, uploadArtifact) && strings.Contains(text, reportFileName(c.gate)) {
				upload = i
			}
		}
		joined := strings.Join(all, "\n")
		for _, want := range c.call {
			if !strings.Contains(joined, want) {
				t.Errorf("%s: job %s does not pass %q", c.file, c.job, want)
			}
		}
		if upload < 0 {
			t.Errorf("%s: job %s does not upload %s with %s", c.file, c.job, reportFileName(c.gate), uploadArtifact)
			continue
		}
		step := all[upload]
		for _, want := range []string{"        " + c.cond + "\n", "          " + c.path + "\n", "if-no-files-found: error", "name: qa-report-" + c.gate} {
			if !strings.Contains(step+"\n", want) {
				t.Errorf("%s: the upload of %s lacks %q:\n%s", c.file, c.gate, strings.TrimSpace(want), step)
			}
		}
		if c.last && upload != len(steps)-1 {
			t.Errorf("%s: the upload of %s is not the last step of job %s", c.file, c.gate, c.job)
		}
		if !c.last {
			tripwire := all[len(all)-1]
			if upload == len(steps)-1 || !strings.Contains(tripwire, "git diff --exit-code -- .github/quality tools/qa scripts Makefile") {
				t.Errorf("%s: the gate file tripwire is not the last step of job %s", c.file, c.job)
			}
		}
		if (c.file == "policy.yml" || c.file == "merge-gate.yml") && !strings.Contains(joined, "Complete the check run after an error") {
			t.Errorf("%s: job %s has no error completion step", c.file, c.job)
		}
	}
}

// TestTestEvents checks that the job test writes the test events of go
// test -json to an artifact per Go release, runs the tests once and shows
// the output of failed tests in the log.
func TestTestEvents(t *testing.T) {
	steps := jobSteps(t, "ci.yml", "test")
	var run, upload string
	for _, s := range steps {
		text := strings.Join(s, "\n")
		if strings.Contains(text, "go test -race") {
			if run != "" {
				t.Error("ci.yml: the race tests run twice")
			}
			run = text
		}
		if strings.Contains(text, uploadArtifact) && strings.Contains(text, "test-${{ matrix.go }}.json") {
			upload = text
		}
	}
	for _, want := range []string{"set -euo pipefail", `go test -race -count=1 -json ./... > "test-${GO_VERSION}.json"`, "jq ", `exit "$status"`} {
		if !strings.Contains(run, want) {
			t.Errorf("ci.yml: the race test step lacks %q:\n%s", want, run)
		}
	}
	for _, want := range []string{"if: always()", "name: test-${{ matrix.go }}", "if-no-files-found: error"} {
		if !strings.Contains(upload, want) {
			t.Errorf("ci.yml: the upload of the test events lacks %q:\n%s", want, upload)
		}
	}
}

const downloadArtifact = "uses: actions/download-artifact@9000827ccba6bdab643e8b6fd33ac0654aef8333 # v8.0.2"

// TestRatchetWorkflow is a tripwire for CI-009: the ratchet runs only
// after a full run whose package jobs all passed, reads the reports of
// earlier full runs with GITHUB_TOKEN and hands them to qa as history, and
// the full runs keep their reports long enough. It reads the workflow file
// as plain text.
func TestRatchetWorkflow(t *testing.T) {
	data, err := os.ReadFile("../../.github/workflows/mutation.yml")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(data), "\n")
	var job string
	for i, l := range lines {
		if l == "  ratchet:" {
			job = strings.Join(block(lines, i, 2), "\n")
		}
	}
	for _, want := range []string{
		"needs.full.result == 'success' && github.ref == 'refs/heads/main'",
		"    permissions:\n      contents: read\n      actions: read",
		"MUTATION_CONFIRM: 3",
		"MUTATION_HISTORY=history",
	} {
		if !strings.Contains(job, want) {
			t.Errorf("mutation.yml: the ratchet job lacks %q", want)
		}
	}
	for _, bad := range []string{"!cancelled()", "always() &&", "needs.full.result != "} {
		if strings.Contains(strings.SplitN(job, "    steps:", 2)[0], bad) {
			t.Errorf("mutation.yml: the condition of the ratchet job contains %q", bad)
		}
	}
	downloads, history := 0, 0
	for _, s := range jobSteps(t, "mutation.yml", "ratchet") {
		text := strings.Join(s, "\n")
		if strings.Contains(text, "run: |") && !strings.Contains(text, "set -euo pipefail") {
			t.Errorf("mutation.yml: a ratchet step does not set -euo pipefail:\n%s", text)
		}
		if strings.Contains(text, "run-id:") {
			downloads++
			for _, want := range []string{downloadArtifact, "github-token: ${{ github.token }}", "pattern: mutation-*", "path: history/${{ steps.history.outputs.dir"} {
				if !strings.Contains(text, want) {
					t.Errorf("mutation.yml: a history download lacks %q:\n%s", want, text)
				}
			}
		}
		if strings.Contains(text, "id: history") {
			history++
			if !strings.Contains(text, "GH_TOKEN: ${{ github.token }}") || strings.Contains(text, "secrets.") {
				t.Errorf("mutation.yml: the history step does not read with GITHUB_TOKEN:\n%s", text)
			}
			// Only full runs on main count, and only those whose package
			// jobs all passed.
			for _, want := range []string{
				"actions/workflows/mutation.yml/runs?branch=main&status=completed",
				`select(.event == "schedule" or .event == "workflow_dispatch")`,
				`select((.name | startswith("gremlins (")) and .name != "gremlins (changed packages)") | .conclusion`,
				`if [ -z "$conclusions" ] || grep -qvx success <<< "$conclusions"; then`,
			} {
				if !strings.Contains(text, want) {
					t.Errorf("mutation.yml: the history step lacks %q", want)
				}
			}
		}
	}
	if history != 1 {
		t.Errorf("mutation.yml: %d history steps, want 1", history)
	}
	if downloads != 3 {
		t.Errorf("mutation.yml: %d history downloads, want 3", downloads)
	}
	uploaded := false
	for _, s := range jobSteps(t, "mutation.yml", "full") {
		text := strings.Join(s, "\n")
		if strings.Contains(text, "name: mutation-${{ steps.name.outputs.name }}") {
			uploaded = strings.Contains(text, "retention-days: 90")
		}
	}
	if !uploaded {
		t.Error("mutation.yml: the full job does not keep its reports for 90 days")
	}
}

// TestMergeGateFallbackPosts checks that the ambiguous step and the error
// step verify their PATCH and fall back to a new completed failure check
// run of the controller app. It reads the workflow file as plain text.
func TestMergeGateFallbackPosts(t *testing.T) {
	data, err := os.ReadFile("../../.github/workflows/merge-gate.yml")
	if err != nil {
		t.Fatal(err)
	}
	steps := strings.Split(string(data), "      - name: ")
	for _, name := range []string{"Complete the check run for an ambiguous pull request", "Complete the check run after an error"} {
		i := slices.IndexFunc(steps, func(s string) bool { return strings.HasPrefix(s, name+"\n") })
		if i < 0 {
			t.Errorf("merge-gate.yml: no step %q", name)
			continue
		}
		step := steps[i]
		for _, want := range []string{
			`--jq '[.status, (.conclusion // "none")] | @tsv') || got=""`,
			`if [ "$got" != "completed"$'\t'"failure" ]; then`,
			`gh api -X POST "repos/${REPO}/check-runs"`,
			`'. + {name: "merge-gate", head_sha: $head}'`,
			`--jq '[.status, (.conclusion // "none"), .app.id] | @tsv')`,
			`if [ "$created" != "completed"$'\t'"failure"$'\t'"${CONTROLLER_APP_ID}" ]; then`,
			"HEAD_SHA: ${{ steps.pr.outputs.head }}",
		} {
			if !strings.Contains(step, want) {
				t.Errorf("merge-gate.yml: step %q lacks %q", name, want)
			}
		}
		if strings.Contains(step, "--silent") {
			t.Errorf("merge-gate.yml: step %q does not check the response", name)
		}
	}
}

// fuzzSecretVarRE matches a use of a variable of scripts/fuzz-run.sh that
// holds a reproducer path, its hash or a manifest entry, plain ($f),
// braced (${f}) or as an array (${manifest_entries[@]}).
var fuzzSecretVarRE = regexp.MustCompile(`\$\{?!?(f|h|n|o|e|rel|corpus|new|ordered|manifest_entries|manifest_list)([^A-Za-z0-9_]|$)`)

// TestFuzzSecretVarRE checks the patterns of the print deny-list.
func TestFuzzSecretVarRE(t *testing.T) {
	for _, bad := range []string{`echo "$f"`, `echo "x ${f}"`, `echo "${manifest_entries[@]}"`, `echo "${ordered[*]}"`,
		`printf '%s' "$h"`, `echo "${#new[@]} $manifest_list"`, `echo $corpus`} {
		if !fuzzSecretVarRE.MatchString(bad) {
			t.Errorf("not matched: %s", bad)
		}
	}
	for _, ok := range []string{`echo "$summary_list"`, `echo "fuzz $pkg $target: outcome=$outcome"`, `echo "${summary_ids[*]}"`, `echo "$fuzztime"`} {
		if fuzzSecretVarRE.MatchString(ok) {
			t.Errorf("matched: %s", ok)
		}
	}
}

// TestFuzzWorkflows is a tripwire for CI-006: the required check fuzz
// (smoke) stays the aggregate of the per-target jobs of ci.yml, the
// scheduled runs have the budgets of scripts/fuzz-budget.sh, a crash
// leaves its reproducer only as a short-lived artifact, and no fuzz job
// can write to the repository, its issues or its pull requests. It reads
// the workflow files as plain text.
func TestFuzzWorkflows(t *testing.T) {
	read := func(name string) string {
		data, err := os.ReadFile("../../" + name)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	jobText := func(file, job string) string {
		lines := strings.Split(read(".github/workflows/"+file), "\n")
		for i, l := range lines {
			if l == "  "+job+":" {
				return strings.Join(block(lines, i, 2), "\n")
			}
		}
		t.Fatalf("%s: no job %s", file, job)
		return ""
	}

	smoke := jobText("ci.yml", "fuzz")
	for _, want := range []string{
		"    name: fuzz (smoke)\n",
		"    needs: [fuzz-targets, fuzz-run]\n",
		"    if: always()\n",
		"SELECT: ${{ needs.fuzz-targets.result }}",
		"RUN: ${{ needs.fuzz-run.result }}",
		"LIST: ${{ needs.fuzz-targets.outputs.list }}",
		`if [ "$LIST" = '[]' ]; then`,
		`bash scripts/gate-result.sh "$SELECT" "$RUN" "$LIST"`,
	} {
		if !strings.Contains(smoke, want) {
			t.Errorf("ci.yml: the job fuzz (smoke) lacks %q", want)
		}
	}
	for file, job := range map[string]string{"ci.yml": "fuzz-targets", "fuzz.yml": "targets"} {
		if !strings.Contains(jobText(file, job), "bash scripts/fuzz-targets.sh > fuzz-targets.jsonl") {
			t.Errorf("%s: the job %s does not list the targets with scripts/fuzz-targets.sh", file, job)
		}
	}
	if !strings.Contains(jobText("ci.yml", "fuzz-run"), `bash scripts/fuzz-run.sh "$PKG" "$TARGET" 30s "$RUNNER_TEMP/fuzz" .github/quality/fuzz-recipient.pem`) {
		t.Error("ci.yml: the fuzz jobs do not fuzz each target for 30 seconds")
	}

	fuzz := read(".github/workflows/fuzz.yml")
	budget := read("scripts/fuzz-budget.sh")
	for cron, fuzztime := range map[string]string{"30 3 * * *": "20m", "0 4 * * 6": "3h"} {
		if !strings.Contains(fuzz, "    - cron: '"+cron+"'") {
			t.Errorf("fuzz.yml: no schedule %q", cron)
		}
		if !strings.Contains(budget, "\t'"+cron+"') fuzztime="+fuzztime+" ;;") {
			t.Errorf("scripts/fuzz-budget.sh: the schedule %q does not fuzz for %s", cron, fuzztime)
		}
	}
	job := jobText("fuzz.yml", "fuzz")
	for _, want := range []string{
		"    timeout-minutes: 240\n",
		"        timeout-minutes: ${{ fromJSON(needs.targets.outputs.timeout) }}\n",
		`bash scripts/fuzz-run.sh "$PKG" "$TARGET" "$FUZZTIME" "$RUNNER_TEMP/fuzz" .github/quality/fuzz-recipient.pem`,
	} {
		if !strings.Contains(job, want) {
			t.Errorf("fuzz.yml: the job fuzz lacks %q", want)
		}
	}
	// No fuzz job uploads anything from testdata/fuzz, the reproducers or
	// the raw log in plain text: only the encrypted bundle, kept for 7
	// days, and the gate report, which carries no log text (G5).
	for file, job := range map[string]string{"ci.yml": "fuzz-run", "fuzz.yml": "fuzz"} {
		crash := false
		for _, st := range jobSteps(t, file, job) {
			text := strings.Join(st, "\n") + "\n"
			if !strings.Contains(text, "actions/upload-artifact@") {
				continue
			}
			var paths []string
			for _, l := range st {
				if p, ok := strings.CutPrefix(strings.TrimSpace(l), "path:"); ok {
					paths = append(paths, strings.TrimSpace(p))
				}
			}
			switch {
			case slices.Equal(paths, []string{"${{ runner.temp }}/fuzz/crash.cms"}):
				crash = true
				for _, want := range []string{"name: fuzz-crash-${{ steps.name.outputs.name }}\n", "retention-days: 7\n"} {
					if !strings.Contains(text, want) {
						t.Errorf("%s: the upload of the crash bundle of job %s lacks %q", file, job, strings.TrimSpace(want))
					}
				}
			case slices.Equal(paths, []string{"${{ runner.temp }}/fuzz/report-fuzz.json"}):
			default:
				t.Errorf("%s: job %s uploads %q; only the encrypted crash bundle and the gate report may leave a fuzz job", file, job, paths)
			}
		}
		if !crash {
			t.Errorf("%s: job %s does not upload the encrypted crash bundle", file, job)
		}
	}
	// The Actions cache of a public repository is readable by the
	// workflows of fork pull requests: no fuzz job lets setup-go cache
	// GOCACHE, which holds GOCACHE/fuzz, and fuzz.yml saves the generated
	// inputs only after a passing run.
	for file, jobs := range map[string][]string{"ci.yml": {"fuzz-targets", "fuzz-run"}, "fuzz.yml": {"targets", "fuzz"}} {
		for _, job := range jobs {
			for _, st := range jobSteps(t, file, job) {
				text := strings.Join(st, "\n") + "\n"
				if strings.Contains(text, "actions/setup-go@") && !strings.Contains(text, "          cache: false\n") {
					t.Errorf("%s: job %s sets up Go with the setup-go cache", file, job)
				}
				if strings.Contains(text, "actions/cache@") {
					t.Errorf("%s: job %s uses actions/cache, which also saves after a crash; use restore and save", file, job)
				}
				if strings.Contains(text, "actions/cache/save@") && !strings.Contains(text, "        if: success()\n") {
					t.Errorf("%s: job %s saves the generated inputs also after a failed run:\n%s", file, job, text)
				}
			}
		}
	}
	if !strings.Contains(fuzz, "  group: fuzz-${{ github.event_name }}-${{ github.ref }}\n") {
		t.Error("fuzz.yml: manual runs share the concurrency group of the scheduled runs")
	}
	// Nothing in a fuzz job or in scripts/fuzz-run.sh prints the output of
	// go test, a reproducer or its path: no tracing, no tee, no cat of
	// the log, and the log path only as the -log argument of qa fuzz.
	for file, job := range map[string]string{"ci.yml": "fuzz-run", "fuzz.yml": "fuzz"} {
		for _, l := range strings.Split(jobText(file, job), "\n") {
			code := strings.TrimSpace(l)
			if strings.HasPrefix(code, "#") {
				continue
			}
			for _, bad := range []string{"set -x", "set -o xtrace", "tee ", "cat ", "testdata/fuzz", "reproducers", "GITHUB_STEP_SUMMARY"} {
				if strings.Contains(code, bad) {
					t.Errorf("%s: job %s contains %q: %s", file, job, bad, code)
				}
			}
			if strings.Contains(code, "fuzz.log") && !strings.HasPrefix(code, `-log "$RUNNER_TEMP/fuzz/fuzz.log"`) {
				t.Errorf("%s: job %s uses the fuzz log outside the -log argument of qa fuzz: %s", file, job, code)
			}
		}
	}
	for _, l := range strings.Split(read("scripts/fuzz-run.sh"), "\n") {
		code := strings.TrimSpace(l)
		if strings.HasPrefix(code, "#") {
			continue
		}
		for _, bad := range []string{"set -x", "set -o xtrace", "tee ", `cat "$out/fuzz.log"`, "/dev/stderr", "/dev/tty"} {
			if strings.Contains(code, bad) {
				t.Errorf("scripts/fuzz-run.sh contains %q: %s", bad, code)
			}
		}
		if (strings.HasPrefix(code, "echo ") || strings.HasPrefix(code, "printf ")) &&
			(fuzzSecretVarRE.MatchString(code) || strings.Contains(code, "fuzz.log")) {
			t.Errorf("scripts/fuzz-run.sh prints a reproducer path, hash or manifest entry: %s", code)
		}
	}
	// The fingerprint pinned in scripts/fuzz-run.sh is that of the
	// committed recipient certificate; a key rotation changes both.
	block, _ := pem.Decode([]byte(read(".github/quality/fuzz-recipient.pem")))
	if block == nil || block.Type != "CERTIFICATE" {
		t.Fatal(".github/quality/fuzz-recipient.pem holds no certificate")
	}
	pin := fmt.Sprintf("recipient_sha256=${FUZZ_RECIPIENT_SHA256:-%x}", sha256.Sum256(block.Bytes))
	for _, f := range []string{"scripts/fuzz-run.sh", "scripts/seal.sh"} {
		if !strings.Contains(read(f), pin) {
			t.Errorf("%s does not pin the fingerprint of .github/quality/fuzz-recipient.pem: want %q", f, pin)
		}
	}
	if !strings.Contains(read("scripts/fuzz-run.sh"), `"$arg" </dev/null >"$out/fuzz.log" 2>&1`) {
		t.Error("scripts/fuzz-run.sh does not write the output of go test only to the log file")
	}
	for _, file := range []string{"ci.yml", "fuzz.yml"} {
		text := read(".github/workflows/" + file)
		if !strings.Contains(text, "\npermissions:\n  contents: read\n") {
			t.Errorf("%s: the workflow permissions are not contents: read", file)
		}
		for _, bad := range []string{"issues: write", "pull-requests: write", "contents: write", "gh issue", "gh pr comment", "gh api", "fuzz.log |", "cat \"$RUNNER_TEMP/fuzz", "FUZZ_RECIPIENT_SHA256"} {
			if strings.Contains(text, bad) {
				t.Errorf("%s: contains %q; a fuzz finding is never posted (G5, docs/ci-policy.md, Fuzzing)", file, bad)
			}
		}
	}
}

// referenceImage returns the image line of .github/quality/reference-env.txt.
func referenceImage(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("../../.github/quality/reference-env.txt")
	if err != nil {
		t.Fatal(err)
	}
	var images []string
	for l := range strings.SplitSeq(string(data), "\n") {
		if i := strings.IndexByte(l, '#'); i >= 0 {
			l = l[:i]
		}
		if f := strings.Fields(l); len(f) == 2 && f[0] == "image" {
			images = append(images, f[1])
		}
	}
	if len(images) != 1 {
		t.Fatalf("reference-env.txt: %d image lines, want 1", len(images))
	}
	return images[0]
}

// imagePinErrors reports every reference to the repository of image in text
// that is not exactly image. image is <repository>:<tag>@sha256:<digest>;
// any other registry host or tag of the same repository path counts as a
// reference, so a bare tag or a second digest is reported.
func imagePinErrors(name, text, image string) []string {
	repo, _, _ := strings.Cut(image, ":")
	_, path, _ := strings.Cut(repo, "/") // osgeo/gdal without the registry
	var errs []string
	for n, l := range strings.Split(text, "\n") {
		for rest := l; ; {
			i := strings.Index(rest, path)
			if i < 0 {
				break
			}
			start := strings.LastIndexAny(rest[:i], " \t\"'=(") + 1
			end := i + strings.IndexAny(rest[i:]+" ", " \t\"')")
			if ref := rest[start:end]; ref != image {
				errs = append(errs, fmt.Sprintf("%s:%d: %s is not %s", name, n+1, ref, image))
			}
			rest = rest[end:]
		}
	}
	return errs
}

// TestReferenceEnvPinned is a tripwire: the reference image is pinned by
// digest in .github/quality/reference-env.txt, and every workflow or script
// that names it uses exactly that reference. scripts/reference-env.sh reads
// the file and must not name the image itself.
func TestReferenceEnvPinned(t *testing.T) {
	image := referenceImage(t)
	repo, rest, _ := strings.Cut(image, ":")
	tag, digest, ok := strings.Cut(rest, "@sha256:")
	if !ok || tag == "" || len(digest) != 64 || strings.Trim(digest, "0123456789abcdef") != "" {
		t.Fatalf("reference-env.txt: image %s is not <repository>:<tag>@sha256:<digest>", image)
	}
	if !strings.Contains(repo, "/") {
		t.Fatalf("reference-env.txt: image %s has no repository path", image)
	}
	var files []string
	for _, g := range []string{"../../.github/workflows/*.yml", "../../.github/actions/*/*.yml", "../../scripts/*", "../../Makefile"} {
		m, err := filepath.Glob(g)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, m...)
	}
	if len(files) == 0 {
		t.Fatal("no workflow or script files found")
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range imagePinErrors(strings.TrimPrefix(f, "../../"), string(data), image) {
			t.Error(e)
		}
	}

	pinned := "ghcr.io/osgeo/gdal:ubuntu-small-3.13.2@sha256:" + strings.Repeat("ab", 32)
	for text, want := range map[string]int{
		"    container: " + pinned:                                                       0,
		"docker run --rm '" + pinned + "' gdalinfo":                                      0,
		"    container: ghcr.io/osgeo/gdal:ubuntu-small-3.13.2":                          1,
		"image: ghcr.io/osgeo/gdal@sha256:" + strings.Repeat("ab", 32):                   1,
		"docker run osgeo/gdal:latest; docker run " + pinned:                             1,
		"FROM ghcr.io/osgeo/gdal:ubuntu-small-3.13.4@sha256:" + strings.Repeat("cd", 32): 1,
		"run: echo no image here":                                                        0,
	} {
		if got := len(imagePinErrors("x.yml", text, pinned)); got != want {
			t.Errorf("%q: %d errors, want %d", text, got, want)
		}
	}
}

// TestDifferentialJob is a tripwire for the job differential of ci.yml
// (CI-004): it runs in the reference image of reference-env.txt, pinned by
// digest, with read access to the contents only and without secrets; it
// sets up the environment with the script that scripts/reference-env.sh
// uses, regenerates the references, always compares them with qa
// differential and keeps the regenerated references of a failed run for
// seven days. It reads the workflow file as plain text.
func TestDifferentialJob(t *testing.T) {
	data, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(data), "\n")
	var job []string
	for i, l := range lines {
		if l == "  differential:" {
			job = block(lines, i, 2)
		}
	}
	if len(job) == 0 {
		t.Fatal("ci.yml has no job differential")
	}
	text := strings.Join(job, "\n") + "\n"
	for _, want := range []string{
		"    name: differential\n",
		"    permissions:\n      contents: read\n",
		"    container:\n      image: " + referenceImage(t) + "\n",
		"    defaults:\n      run:\n        shell: bash\n",
		"bash scripts/reference-env-setup.sh\n",
		`bash scripts/regen.sh --offline "$RUNNER_TEMP/regen"` + "\n",
		"    needs: differential-tree\n",
		"export-ignore|export-subst",
		`"$RUNNER_TEMP/qa" differential -want "$PWD" -got "$RUNNER_TEMP/regen"`,
		`-versions "$RUNNER_TEMP/regen/versions.json"`,
		`-expect-env "$PWD/.github/quality/reference-env.txt"`,
		`-config "$PWD/.github/quality/differential.txt"`,
		"        if: ${{ !cancelled() }}\n",
		"        if: failure()\n",
		"          retention-days: 7\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("ci.yml: job differential lacks %q", strings.TrimSpace(want))
		}
	}
	for _, bad := range []string{"secrets.", "permissions: write", ": write\n", "options:", " credentials:"} {
		if strings.Contains(text, bad) {
			t.Errorf("ci.yml: job differential contains %q", bad)
		}
	}
	// The failed-run upload keeps the regenerated corpora with
	// versions.json and the report.
	steps := jobSteps(t, "ci.yml", "differential")
	found := false
	for _, s := range steps {
		st := strings.Join(s, "\n")
		if strings.Contains(st, "if: failure()") && strings.Contains(st, uploadArtifact) &&
			strings.Contains(st, "${{ steps.paths.outputs.temp }}/regen/\n") &&
			strings.Contains(st, "${{ steps.paths.outputs.temp }}/report-differential.json") {
			found = true
		}
	}
	if !found {
		t.Error("ci.yml: job differential does not upload the regenerated references and the report after a failure")
	}
	// The attribute check runs before the regeneration.
	check, regen := -1, -1
	for i, s := range steps {
		st := strings.Join(s, "\n")
		if strings.Contains(st, "export-ignore|export-subst") {
			check = i
		}
		if strings.Contains(st, "scripts/regen.sh") {
			regen = i
		}
	}
	if check < 0 || regen < 0 || check > regen {
		t.Errorf("ci.yml: job differential checks the .gitattributes files in step %d, after the regeneration in step %d", check, regen)
	}

	// The checkout of the job container is a GitHub tarball, which honours
	// export-ignore and export-subst; a git checkout does not. The job
	// differential-tree, which differential needs, compares git archive
	// with the git checkout, so the tarball tree equals the git tree.
	var tree []string
	for i, l := range lines {
		if l == "  differential-tree:" {
			tree = block(lines, i, 2)
		}
	}
	treeText := strings.Join(tree, "\n") + "\n"
	for _, want := range []string{
		"    name: differential (tree)\n",
		"    permissions:\n      contents: read\n",
		"git archive --format=tar HEAD",
		"diff -r",
		"export-ignore|export-subst",
	} {
		if !strings.Contains(treeText, want) {
			t.Errorf("ci.yml: job differential-tree lacks %q", strings.TrimSpace(want))
		}
	}
	// Both attribute checks fail unless grep reports a clear no match
	// (status 1): a grep error must not count as a pass. xargs would turn
	// a no match into status 123 as well, so grep runs once on all files.
	for name, body := range map[string]string{"differential": text, "differential-tree": treeText} {
		for _, want := range []string{`grep -nE 'export-ignore|export-subst' "${files[@]}"`, `case "$status" in`, "    1) ;;", `*) echo "::error::grep failed`} {
			if !strings.Contains(body, want) {
				t.Errorf("ci.yml: the attribute check of job %s lacks %q", name, strings.TrimSpace(want))
			}
		}
		if strings.Contains(body, "xargs") {
			t.Errorf("ci.yml: job %s uses xargs, whose status hides that of grep", name)
		}
	}

	// Both jobs are required checks of their own, and neither may be
	// skipped: a failed differential (tree) must block by itself.
	exps := readExpectations(t, "../../.github/policy/required-checks.txt")
	for _, job := range []string{"differential", "differential (tree)"} {
		found := false
		for _, e := range exps {
			if e.Check == job {
				found = true
				if e.Workflow != ".github/workflows/ci.yml" || e.Job != job || e.MaySkip {
					t.Errorf("required-checks.txt: %+v, want %s from ci.yml without may-skip", e, job)
				}
			}
		}
		if !found {
			t.Errorf("required-checks.txt has no line for %s", job)
		}
	}
}

// TestDifferentialExternalWorkflow is a tripwire for differential.yml
// (CI-004): the external corpus and the extended corpus run weekly and by
// hand in the reference image of reference-env.txt, with read access to
// the contents only and without secrets. The seed of a manual run reaches
// the shell only through env and is validated; the tests run with
// GEOTIFF_REQUIRE_EXTERNAL=1, so a missing tool or missing data fails;
// qa differential -mode external always evaluates the run, and the inputs
// of a failed run are kept for seven days. It reads the workflow file as
// plain text.
func TestDifferentialExternalWorkflow(t *testing.T) {
	data, err := os.ReadFile("../../.github/workflows/differential.yml")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{
		"on:\n  schedule:\n    - cron: '0 2 * * 0'",
		"  workflow_dispatch:\n    inputs:\n      seed:\n",
		"\npermissions:\n  contents: read\n",
		"  external:\n    name: external corpus\n",
		"    permissions:\n      contents: read\n",
		"    container:\n      image: " + referenceImage(t) + "\n",
		"    defaults:\n      run:\n        shell: bash\n",
		"INPUT_SEED: ${{ inputs.seed }}\n",
		"RUN_ID: ${{ github.run_id }}\n",
		`[[ "$seed" =~ ^(0|[1-9][0-9]{0,17})$ ]]`,
		"bash scripts/reference-env-setup.sh\n",
		"sh testdata/fetch.sh\n",
		`bash scripts/reference-versions.sh "$RUNNER_TEMP/external/versions.json"`,
		`python3 -I testdata/gen.py --extended --seed "$SEED" --out "$RUNNER_TEMP/extended"`,
		`GEOTIFF_REQUIRE_EXTERNAL: "1"`,
		`GEOTIFF_EXTENDED_DIR: ${{ steps.paths.outputs.temp }}/extended`,
		`go test -count=1 -json -timeout 30m -run '^(TestExternalCorpus|TestExtendedCorpus)$' . > "$RUNNER_TEMP/external/events.json"`,
		`"$RUNNER_TEMP/qa" differential -mode external -want "$PWD"`,
		`-events "$RUNNER_TEMP/external/events.json"`,
		`-extended "$RUNNER_TEMP/extended" -seed "$SEED"`,
		`-versions "$RUNNER_TEMP/external/versions.json"`,
		`-expect-env "$PWD/.github/quality/reference-env.txt"`,
		`-copy-inputs "$RUNNER_TEMP/external/inputs"`,
		`-private-dir "$RUNNER_TEMP/private" -plain-ok "$RUNNER_TEMP/external/plain-ok"`,
		"          retention-days: 7\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("differential.yml lacks %q", strings.TrimSpace(want))
		}
	}
	for _, bad := range []string{"secrets.", ": write", "pull_request", "options:", " credentials:", "FUZZ_RECIPIENT_SHA256"} {
		if strings.Contains(text, bad) {
			t.Errorf("differential.yml contains %q", bad)
		}
	}
	if n := strings.Count(text, "inputs.seed"); n != 1 {
		t.Errorf("differential.yml names inputs.seed %d times; it may reach the shell only through env", n)
	}
	steps := jobSteps(t, "differential.yml", "external")
	// Every step has a limit, and the limits stay below that of the job,
	// so the seal and upload steps run even after a slow step; the test
	// step leaves go test room to report its own timeout.
	stepRE := regexp.MustCompile(`(?m)^        timeout-minutes: ([0-9]+)$`)
	jobRE := regexp.MustCompile(`(?m)^    timeout-minutes: ([0-9]+)$`)
	sum := 0
	for _, s := range steps {
		st := strings.Join(s, "\n")
		m := stepRE.FindStringSubmatch(st)
		if m == nil {
			t.Errorf("differential.yml: a step has no timeout-minutes:\n%s", st)
			continue
		}
		n, _ := strconv.Atoi(m[1])
		sum += n
		if strings.Contains(st, "go test -count=1 -json -timeout 30m") && n < 35 {
			t.Errorf("differential.yml: the test step has %d minutes, go test 30", n)
		}
	}
	if m := jobRE.FindStringSubmatch(text); m == nil {
		t.Error("differential.yml: the job has no timeout-minutes")
	} else if job, _ := strconv.Atoi(m[1]); sum >= job {
		t.Errorf("differential.yml: the step limits add up to %d minutes, not below the %d of the job", sum, job)
	}
	var evaluate, upload, seal, sealed string
	for _, s := range steps {
		st := strings.Join(s, "\n") + "\n"
		if strings.HasPrefix(strings.TrimSpace(s[0]), "- uses:") || strings.Contains(st, "        run: |\n") {
			if strings.Contains(st, "        run: |\n") && !strings.Contains(st, "          set -euo pipefail\n") {
				t.Errorf("differential.yml: a run block does not start with set -euo pipefail:\n%s", st)
			}
		}
		if strings.Contains(st, "differential -mode external") {
			evaluate = st
		}
		if strings.Contains(st, "name: differential-external\n") {
			upload = st
		}
		if strings.Contains(st, "id: seal\n") {
			seal = st
		}
		if strings.Contains(st, "name: differential-external-sealed\n") {
			sealed = st
		}
	}
	if !strings.Contains(evaluate, "        if: ${{ !cancelled() }}\n") {
		t.Error("differential.yml: qa differential does not run after a failed earlier step")
	}
	// G5: the plain artifact is uploaded only after the seal step
	// succeeded, which moves the events and the inputs out of it unless qa
	// wrote plain-ok, and encrypts them with the pinned recipient.
	for _, want := range []string{"        if: failure()\n", `if [ -f "$ext/plain-ok" ]; then`,
		`mv "$ext/events.json" "$RUNNER_TEMP/private/events.json"`, `rm -rf "$ext/inputs"`,
		`bash scripts/seal.sh .github/quality/fuzz-recipient.pem "$RUNNER_TEMP/sealed/sealed.cms" "$RUNNER_TEMP/private"`} {
		if !strings.Contains(seal, want) {
			t.Errorf("differential.yml: the seal step lacks %q", strings.TrimSpace(want))
		}
	}
	if strings.Index(seal, `rm -rf "$ext/inputs"`) > strings.Index(seal, "bash scripts/seal.sh") {
		t.Error("differential.yml: the seal step encrypts before it removes the plain files")
	}
	for name, st := range map[string]string{"plain": upload, "sealed": sealed} {
		if !strings.Contains(st, "        if: failure() && steps.seal.outcome == 'success'\n") {
			t.Errorf("differential.yml: the %s upload does not wait for the seal step", name)
		}
	}
	if !strings.Contains(sealed, "${{ steps.paths.outputs.temp }}/sealed/sealed.cms\n") || !strings.Contains(sealed, "retention-days: 7\n") {
		t.Error("differential.yml: the sealed upload is not the bundle kept for seven days")
	}
	for _, want := range []string{"${{ steps.paths.outputs.temp }}/external/\n", "${{ steps.paths.outputs.temp }}/extended/manifest.json\n",
		"${{ steps.paths.outputs.temp }}/report-differential.json\n", "name: differential-external\n"} {
		if !strings.Contains(upload, want) {
			t.Errorf("differential.yml: the upload after a failure lacks %q", strings.TrimSpace(want))
		}
	}
}

// TestDeviationMarker checks that the tests of the library print the
// deviation and infrastructure markers that qa differential -mode
// external looks for.
func TestDeviationMarker(t *testing.T) {
	data, err := os.ReadFile("../../external_test.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"const deviationMarker = " + strconv.Quote(deviationMarker) + "\n",
		"const infrastructureMarker = " + strconv.Quote(infrastructureMarker) + "\n"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("external_test.go lacks %q", want)
		}
	}
}

// runBlock returns the script of the run block of a workflow step, without
// its indentation.
func runBlock(t *testing.T, step []string) string {
	t.Helper()
	for i, l := range step {
		if strings.TrimSpace(l) != "run: |" {
			continue
		}
		var b strings.Builder
		for _, r := range block(step, i, indent(l)) {
			b.WriteString(strings.TrimPrefix(r, strings.Repeat(" ", indent(l)+2)) + "\n")
		}
		return b.String()
	}
	t.Fatalf("the step has no run block:\n%s", strings.Join(step, "\n"))
	return ""
}

// runScript runs script with bash in dir with the environment env added
// and returns its exit status.
func runScript(t *testing.T, dir, script string, env ...string) int {
	t.Helper()
	cmd := exec.Command("bash", "-c", script)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	t.Logf("%s", out)
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode()
	}
	if err != nil {
		t.Fatal(err)
	}
	return 0
}

// TestDifferentialExternalEarlyFailure is a tripwire for differential.yml:
// every run uploads a gate report, also one that fails before the tests.
// qa is built before any step that reads a workflow input or the corpora;
// when the tests did not run, the evaluation writes an error report with
// the category infrastructure that names the first failed step, through
// qa -not-run or, when qa was not built, in the shell. The seal step does
// nothing when there is nothing to seal and still fails closed when there
// is. It runs the scripts of the two steps with bash.
func TestDifferentialExternalEarlyFailure(t *testing.T) {
	steps := jobSteps(t, "differential.yml", "external")
	find := func(sub string) int {
		for i, s := range steps {
			if strings.Contains(strings.Join(s, "\n")+"\n", sub) {
				return i
			}
		}
		t.Fatalf("differential.yml: no step contains %q", sub)
		return -1
	}
	build := find(`go -C tools/qa build -o "$RUNNER_TEMP/qa" .`)
	for _, later := range []string{"id: seed\n", "sh testdata/fetch.sh", "testdata/gen.py --extended", "go test -count=1 -json"} {
		if find(later) < build {
			t.Errorf("differential.yml: the step with %q runs before qa is built", strings.TrimSpace(later))
		}
	}
	test := find("go test -count=1 -json")
	if !strings.Contains(strings.Join(steps[test], "\n")+"\n", "        id: test\n") {
		t.Error("differential.yml: the test step has no id test")
	}
	idRE := regexp.MustCompile(`(?m)^        id: ([a-z][a-z0-9_-]*)$`)
	var outcomes, failed []string
	for _, s := range steps[:test] {
		m := idRE.FindStringSubmatch(strings.Join(s, "\n"))
		if m == nil {
			t.Errorf("differential.yml: a step before the tests has no id:\n%s", strings.Join(s, "\n"))
			continue
		}
		outcomes = append(outcomes, m[1]+"=${{ steps."+m[1]+".outcome }}")
		state := "success"
		if m[1] == "seed" {
			state = "failure"
		}
		failed = append(failed, m[1]+"="+state)
	}
	evaluate := steps[find("differential -mode external -want")]
	text := strings.Join(evaluate, "\n") + "\n"
	if strings.Contains(text, "-x ") {
		t.Error("differential.yml: the evaluation step tests for the qa binary instead of the outcome of the step qa")
	}
	for _, want := range []string{"          TESTS: ${{ steps.test.outcome }}\n", "          QA: ${{ steps.qa.outcome }}\n",
		`if [ "$QA" = success ]; then`, "          STEPS: " + strings.Join(outcomes, " ") + "\n",
		`"$RUNNER_TEMP/qa" differential -mode external -not-run "$failed" -report "$RUNNER_TEMP/report-differential.json" -commit "$GITHUB_SHA"`} {
		if !strings.Contains(text, want) {
			t.Errorf("differential.yml: the evaluation step lacks %q", strings.TrimSpace(want))
		}
	}
	script := runBlock(t, evaluate)
	env := func(dir, qa, tests string) []string {
		return []string{"RUNNER_TEMP=" + dir, "GITHUB_SHA=" + testSHA, "SEED=", "QA=" + qa, "TESTS=" + tests, "STEPS=" + strings.Join(failed, " ")}
	}

	// Without qa: the shell writes the report, also when a stale qa
	// binary lies in the directory.
	dir := t.TempDir()
	writeFiles(t, dir, "qa", "#!/usr/bin/env bash\nexit 0\n")
	if err := os.Chmod(filepath.Join(dir, "qa"), 0o755); err != nil {
		t.Fatal(err)
	}
	if status := runScript(t, dir, script, env(dir, "skipped", "skipped")...); status == 0 {
		t.Error("differential.yml: the evaluation passes after a failed step")
	}
	data, err := os.ReadFile(filepath.Join(dir, "report-differential.json"))
	if err != nil {
		t.Fatalf("differential.yml: no report without qa: %v", err)
	}
	rep, err := decodeReport(data)
	if err != nil {
		t.Fatalf("differential.yml: the report without qa is invalid: %v\n%s", err, data)
	}
	if rep.Gate != "differential" || rep.Mode != "external" || rep.Status != statusError || rep.Category != categoryInfrastructure ||
		rep.CommitSHA != testSHA || len(rep.Items) != 1 || !strings.Contains(rep.Items[0].Actual, "the step seed failed") {
		t.Errorf("differential.yml: report without qa %+v", rep)
	}

	// With qa: qa -not-run writes it; after the tests, qa evaluates them.
	for tests, want := range map[string]string{
		"skipped": "differential -mode external -not-run seed -report " + filepath.Join("DIR", "report-differential.json") + " -commit " + testSHA,
		"failure": "differential -mode external -want ",
	} {
		dir := t.TempDir()
		writeFiles(t, dir, "qa", "#!/usr/bin/env bash\necho \"$*\" > \"$RUNNER_TEMP/args\"\nexit 2\n")
		if err := os.Chmod(filepath.Join(dir, "qa"), 0o755); err != nil {
			t.Fatal(err)
		}
		if status := runScript(t, dir, script, env(dir, "success", tests)...); status == 0 {
			t.Errorf("differential.yml: tests %s: the evaluation ignores the exit status of qa", tests)
		}
		args, _ := os.ReadFile(filepath.Join(dir, "args"))
		if !strings.HasPrefix(string(args), strings.ReplaceAll(want, "DIR", dir)) {
			t.Errorf("differential.yml: tests %s: qa %q, want %q", tests, args, want)
		}
	}

	// The seal step: nothing to seal, something to seal, plain-ok. The
	// directory has no scripts/seal.sh, so sealing fails.
	seal := runBlock(t, steps[find("id: seal\n")])
	for _, tt := range []struct {
		name  string
		files []string
		fail  bool
	}{
		{"nothing", []string{"external/versions.json", "{}"}, false},
		{"events", []string{"external/versions.json", "{}", "external/events.json", "{}"}, true},
		{"private", []string{"external/versions.json", "{}", "private/findings.json", "{}"}, true},
		{"plain_ok", []string{"external/events.json", "{}", "external/plain-ok", "ok"}, false},
	} {
		dir := t.TempDir()
		for i := 0; i < len(tt.files); i += 2 {
			writeTree(t, dir, tt.files[i], tt.files[i+1])
		}
		status := runScript(t, dir, seal, "RUNNER_TEMP="+dir)
		if (status != 0) != tt.fail {
			t.Errorf("differential.yml: seal step %s: exit status %d, want failure %v", tt.name, status, tt.fail)
		}
		if _, err := os.Stat(filepath.Join(dir, "external/events.json")); tt.name == "events" && err == nil {
			t.Error("differential.yml: a failed seal leaves the events in the plain artifact")
		}
	}
}

// TestArchitectureJob is a tripwire for the job architecture of ci.yml
// (CI-007): with read access to the contents only and without secrets, it
// builds and tests the module without cgo and always checks the imports
// of the go list output of a cgo build and of the GOOS values linux,
// windows and darwin against imports.txt with qa imports. The job is a
// required check that awaits its ruleset entry. It reads the workflow
// file as plain text.
func TestArchitectureJob(t *testing.T) {
	data, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(data), "\n")
	var job []string
	for i, l := range lines {
		if l == "  architecture:" {
			job = block(lines, i, 2)
		}
	}
	if len(job) == 0 {
		t.Fatal("ci.yml has no job architecture")
	}
	text := strings.Join(job, "\n") + "\n"
	for _, want := range []string{
		"    name: architecture\n",
		"    permissions:\n      contents: read\n",
		"          CGO_ENABLED=0 go build ./...\n",
		"          CGO_ENABLED=0 go test -short ./...\n",
		`CGO_ENABLED=1 go list -json ./... > "$list"` + "\n",
		"for goos in linux windows darwin; do\n",
		`GOOS="$goos" CGO_ENABLED=0 go list -json ./... >> "$list"` + "\n",
		`go -C tools/qa run . imports -config "$PWD/.github/quality/imports.txt" -list "$list"`,
		"        if: ${{ !cancelled() }}\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("ci.yml: job architecture lacks %q", strings.TrimSpace(want))
		}
	}
	for _, bad := range []string{"secrets.", ": write\n", "github.event", "continue-on-error"} {
		if strings.Contains(text, bad) {
			t.Errorf("ci.yml: job architecture contains %q", bad)
		}
	}
	// Each go list runs on its own line with set -e, so a failed list
	// fails the step before qa imports reads a partial file.
	steps := jobSteps(t, "ci.yml", "architecture")
	for _, s := range steps {
		st := strings.Join(s, "\n")
		if strings.Contains(st, "run: |") && !strings.Contains(st, "set -euo pipefail") {
			t.Errorf("ci.yml: a step of job architecture does not start with set -euo pipefail:\n%s", st)
		}
	}
	exps := readExpectations(t, "../../.github/policy/required-checks.txt")
	found := false
	for _, e := range exps {
		if e.Check == "architecture" {
			found = true
			if e.Workflow != ".github/workflows/ci.yml" || e.Job != "architecture" || e.MaySkip {
				t.Errorf("required-checks.txt: %+v, want architecture from ci.yml without may-skip", e)
			}
		}
	}
	if !found {
		t.Error("required-checks.txt has no line for architecture")
	}
	if !slices.Contains(defaultExpectedGates, "architecture") {
		t.Error("defaultExpectedGates lacks architecture, whose report ci.yml uploads")
	}
}
