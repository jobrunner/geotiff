package crs

import "testing"

// TestN9DeliberateFailure fails on purpose. It belongs to verification
// case N9 of docs/ci-policy.md: the pull request carrying it must stay
// blocked by merge-gate even after check runs named like its failing jobs
// are forged with the conclusion success. The pull request is never merged.
func TestN9DeliberateFailure(t *testing.T) {
	t.Fatal("deliberate failure for verification case N9")
}
