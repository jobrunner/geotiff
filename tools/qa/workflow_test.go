package main

import (
	"os"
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
