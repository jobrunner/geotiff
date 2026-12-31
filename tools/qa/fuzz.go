package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// fuzzTargetRE matches the name of a Go fuzz target.
var fuzzTargetRE = regexp.MustCompile(`^Fuzz[A-Za-z0-9_]*$`)

// fuzzIDsRE matches the identifiers that scripts/fuzz-run.sh prints.
var fuzzIDsRE = regexp.MustCompile(`^crash-[1-9][0-9]*(,crash-[1-9][0-9]*)*$`)

// runFuzz evaluates one run of go test -fuzz for one target: the log it
// wrote and its exit status, which the CI step records in a file once go
// test returns. A failure of the target, a new crashing input or a corpus
// entry that fails, fails the gate with the category security. A run
// without an exit status (timed out, cancelled or never started), one
// that failed without a failure of the target (a build or setup error, or
// the timeout of go test) and one that ran no fuzz target are errors with
// the category infrastructure, never a pass.
//
// The log can carry input bytes in a panic message or a stack trace, and
// a crashing input can be security relevant, so neither the report nor
// the output of qa fuzz quotes the log, and a reproducer is named only
// by an opaque identifier of the run (crash-1), since even the hash of a
// minimised input of a few bytes could be reversed. The log, the
// reproducers, their file names and hashes travel only in the encrypted
// bundle of scripts/fuzz-run.sh (-bundle); a failed run whose bundle is
// missing adds the item bundle_failed, because the reproducer is lost.
func runFuzz(args []string) (err error) {
	flags := flag.NewFlagSet("fuzz", flag.ContinueOnError)
	rep := newGateReport("fuzz", categorySecurity, "")
	rep.register(flags)
	pkg := flags.String("package", "", "package directory relative to the module root, . for the root package (required)")
	target := flags.String("target", "", "name of the fuzz target (required)")
	fuzztime := flags.String("fuzztime", "", "the -fuzztime of the run, for the reproduce command")
	logFile := flags.String("log", "", "output of go test -fuzz (required)")
	exitFile := flags.String("exit", "", "file with the exit status of go test -fuzz, written once go test returned (required)")
	idsFile := flags.String("ids", "", "file with the identifiers of the new inputs that scripts/fuzz-run.sh printed (crash-ids), so that the report numbers them as the manifest does")
	bundle := flags.String("bundle", "", "the encrypted crash bundle that a failed run must leave (crash.cms of scripts/fuzz-run.sh)")
	if err := rep.parse(flags, args); err != nil {
		return err
	}
	defer func() { err = rep.finish(err) }()
	switch {
	case !fuzzTargetRE.MatchString(*target):
		return fmt.Errorf("fuzz: -target %q is not the name of a fuzz target", *target)
	case !fs.ValidPath(*pkg) || strings.HasPrefix(*pkg, "./"):
		return fmt.Errorf("fuzz: -package %q is not a directory relative to the module root", *pkg)
	case *logFile == "" || *exitFile == "":
		return errors.New("fuzz: -log and -exit are required")
	}
	pkgArg := "./" + *pkg
	if *pkg == "." {
		pkgArg = "."
	}
	reproduce := fmt.Sprintf("go test -run='^$' -fuzz='^%s$'", *target)
	if *fuzztime != "" {
		reproduce += " -fuzztime=" + *fuzztime
	}
	rep.rep.Reproduce = reproduce + " " + pkgArg

	data, rerr := os.ReadFile(*exitFile)
	if errors.Is(rerr, fs.ErrNotExist) {
		return fmt.Errorf("fuzz: %s %s did not finish: no exit status in %s (timed out, cancelled or not started)", *pkg, *target, filepath.Base(*exitFile))
	}
	if rerr != nil {
		return rerr
	}
	status, cerr := strconv.Atoi(strings.TrimSpace(string(data)))
	if cerr != nil || status < 0 {
		return fmt.Errorf("fuzz: %s does not hold an exit status: %q", filepath.Base(*exitFile), strings.TrimSpace(string(data)))
	}
	log, rerr := os.ReadFile(*logFile)
	if rerr != nil {
		return fmt.Errorf("fuzz: %w", rerr)
	}

	if status == 0 {
		if strings.Contains(string(log), "no fuzz tests to fuzz") {
			return fmt.Errorf("fuzz: %s ran no fuzz target matching %s", pkgArg, *target)
		}
		fmt.Printf("ok %s %s\n", *pkg, *target)
		return nil
	}
	it, ok := fuzzFailure(string(log), *pkg, *target)
	if !ok {
		return fmt.Errorf("fuzz: go test exited with status %d without a failure of %s; see %s (build, setup or timeout error)", status, *target, filepath.Base(*logFile))
	}
	if it.Reason == "crash" && *idsFile != "" {
		data, rerr := os.ReadFile(*idsFile)
		switch ids := strings.TrimSpace(string(data)); {
		case errors.Is(rerr, fs.ErrNotExist):
			// The script did not get that far; keep the numbering of the log.
		case rerr != nil:
			return fmt.Errorf("fuzz: %w", rerr)
		case ids == "none":
			it.Actual = "no reproducer file"
		case fuzzIDsRE.MatchString(ids):
			it.Actual = strings.ReplaceAll(ids, ",", ", ")
		default:
			return fmt.Errorf("fuzz: %s does not hold crash identifiers", filepath.Base(*idsFile))
		}
	}
	fmt.Printf("FAIL %s %s: %s (%s)\n", *pkg, *target, it.Reason, it.Actual)
	rep.add(it)
	if *bundle != "" {
		if _, serr := os.Stat(*bundle); serr != nil {
			fmt.Printf("FAIL %s %s: bundle_failed (the encrypted crash bundle is missing)\n", *pkg, *target)
			rep.add(Item{Package: *pkg, Name: *target, Reason: "bundle_failed", Expected: "the encrypted crash bundle",
				Actual: "missing; the reproducer and the log are lost"})
		}
	}
	return errGate
}

// fuzzFailure finds the failure of target in the log of go test -fuzz. The
// reason is crash for an input that the fuzzer found and wrote to
// testdata/fuzz/<target>/ and corpus_failure for an entry of the seed
// corpus, a committed reproducer or an f.Add value, that fails. A crash
// names its inputs crash-1, crash-2 in the order of the log, as the
// manifest of scripts/fuzz-run.sh does (qa fuzz -ids takes the list of
// the script over, which also counts inputs the log does not name); nothing of the log is taken over,
// neither the failure message nor a file name, which go test derives from
// the hash of the input. ok is false when the log holds no failure of
// target.
func fuzzFailure(log, pkg, target string) (it Item, ok bool) {
	q := regexp.QuoteMeta(target)
	failRE := regexp.MustCompile(`^--- FAIL: ` + q + ` \(`)
	writtenRE := regexp.MustCompile(`^\s*Failing input written to testdata/fuzz/` + q + `/[0-9A-Za-z]+\s*$`)
	corpusRE := regexp.MustCompile(`^failure while testing seed corpus entry: ` + q + `/\S+$`)

	it = Item{Package: pkg, Name: target, Reason: "crash", Expected: "no failure"}
	corpus := false
	var ids []string
	sc := bufio.NewScanner(strings.NewReader(log))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case failRE.MatchString(line):
			ok = true
		case corpusRE.MatchString(line):
			corpus = true
		case writtenRE.MatchString(line):
			ids = append(ids, fmt.Sprintf("crash-%d", len(ids)+1))
		}
	}
	switch {
	case corpus:
		it.Reason, it.Actual = "corpus_failure", "an entry of the seed corpus fails"
	case len(ids) > 0:
		it.Actual = strings.Join(ids, ", ")
	default:
		it.Actual = "no reproducer file"
	}
	return it, ok
}
