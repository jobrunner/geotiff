// Command qa evaluates the measurements of the CI quality gates of geotiff:
// coverage, mutation testing, benchmarks, fuzzing, the comparison with the
// reference implementations and breaking change markers. It is a separate
// module so that it is not part of the published library.
//
//	qa breaking < messages
//	qa coverage -profile coverage.out -baseline .github/quality/coverage.txt [-update]
//	qa differential -want DIR -got DIR -config FILE -versions FILE -expect-env FILE
//	qa differential -mode external -want DIR -events FILE -extended DIR -seed N -versions FILE -expect-env FILE [-copy-inputs DIR]
//	qa differential -mode external -not-run STEP
//	qa fuzz -package DIR -target NAME -log FILE -exit FILE [-bundle FILE] [-ids FILE] [-fuzztime D]
//	qa imports -config .github/quality/imports.txt -list FILE [-module PATH]
//	qa mutation -baseline .github/quality/mutation.txt -reports DIR -sha SHA [-history DIR] [-confirm 3] -margin N
//	qa mutation-diff -mutants FILE -package DIR -base SHA -head SHA [-repo DIR] [-equivalent .github/quality/mutation-equivalent.txt]
//	qa listed -baseline .github/quality/mutation.txt -packages "$(go list ./...)"
//	qa skips -allow .github/quality/skips.txt -json FILE [-module PATH]
//	qa select -changes FILE [-rules .github/quality/mutation-select.txt] [-baseline .github/quality/mutation.txt] [-module DIR] -out FILE
//	qa policy -base SHA -head SHA -changes FILE -surfaces FILE -authorizers FILE -reviews FILE -out FILE [-repo DIR]
//	qa ruleset -want FILE -got FILE [-history FILE]
//	qa mergegate -expect FILE -head SHA -runs FILE -jobs FILE -checks FILE -controller-app ID
//	qa bench -base bench-base.txt -head bench-head.txt -config .github/quality/bench.txt [-workload FILE]
//	qa benchwork -base REV [-repo DIR] [-out FILE]
//	qa report check -dir DIR [-expect policy,mergegate,select,coverage,bench,mutation,mutdiff,ruleset,fuzz]
//
// Each subcommand documents its flags with -h. A gate that fails exits with
// status 1; a usage or input error exits with status 2. qa mergegate exits
// with status 3 when it cannot decide yet because a required check is
// still pending.
//
// Every command except qa report and qa benchwork also takes -report FILE -commit SHA and
// then writes a machine-readable report of its result to FILE, as described
// in docs/qa-report-schema.md. qa report check finds missing and invalid
// reports.
package main

import (
	"errors"
	"fmt"
	"os"
)

// errGate reports that a measurement is below its gate; the message has
// already been printed.
var errGate = errors.New("gate failed")

var commands = map[string]func(args []string) error{
	"bench":         runBench,
	"benchwork":     runBenchWork,
	"breaking":      runBreaking,
	"coverage":      runCoverage,
	"differential":  runDifferential,
	"fuzz":          runFuzz,
	"imports":       runImports,
	"listed":        runListed,
	"mergegate":     func(args []string) error { return runMergeGate(args, os.Stdout) },
	"mutation":      runMutation,
	"mutation-diff": func(args []string) error { return runMutDiff(args, os.Stdout) },
	"policy":        func(args []string) error { return runPolicy(args, os.Stdout) },
	"report":        runReport,
	"ruleset":       func(args []string) error { return runRuleset(args, os.Stdout) },
	"select":        runSelect,
	"skips":         runSkips,
}

func main() {
	if len(os.Args) < 2 || commands[os.Args[1]] == nil {
		fmt.Fprintln(os.Stderr, "usage: qa bench|benchwork|breaking|coverage|differential|fuzz|imports|listed|mergegate|mutation|mutation-diff|policy|report|ruleset|select|skips [flags]")
		os.Exit(2)
	}
	err := commands[os.Args[1]](os.Args[2:])
	switch {
	case err == nil:
	case errors.Is(err, errGate):
		os.Exit(1)
	case errors.Is(err, errPending):
		os.Exit(3)
	default:
		fmt.Fprintln(os.Stderr, "qa:", err)
		os.Exit(2)
	}
}
