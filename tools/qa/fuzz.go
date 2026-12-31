package main

import (
	"bufio"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// fuzzTargetRE matches the name of a Go fuzz target.
var fuzzTargetRE = regexp.MustCompile(`^Fuzz[A-Za-z0-9_]*$`)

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
// the output of qa fuzz quotes the log: an item names the reproducer and
// its SHA-256 only. The log itself travels in the encrypted bundle of
// scripts/fuzz-run.sh.
func runFuzz(args []string) (err error) {
	flags := flag.NewFlagSet("fuzz", flag.ContinueOnError)
	rep := newGateReport("fuzz", categorySecurity, "")
	rep.register(flags)
	pkg := flags.String("package", "", "package directory relative to the module root, . for the root package (required)")
	target := flags.String("target", "", "name of the fuzz target (required)")
	fuzztime := flags.String("fuzztime", "", "the -fuzztime of the run, for the reproduce command")
	logFile := flags.String("log", "", "output of go test -fuzz (required)")
	exitFile := flags.String("exit", "", "file with the exit status of go test -fuzz, written once go test returned (required)")
	reproducers := flags.String("reproducers", "", "directory with the new failing inputs at their paths relative to the repository root, for their SHA-256")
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
	if it.File != "" && *reproducers != "" {
		data, rerr := os.ReadFile(filepath.Join(*reproducers, filepath.FromSlash(it.File)))
		switch {
		case rerr == nil:
			it.Actual = fmt.Sprintf("sha256:%x", sha256.Sum256(data))
		case !errors.Is(rerr, fs.ErrNotExist):
			return fmt.Errorf("fuzz: %w", rerr)
		}
	}
	where, sum := it.File, it.Actual
	if where == "" {
		where = "no reproducer file"
	}
	if sum == "" {
		sum = "no hash"
	}
	fmt.Printf("FAIL %s %s: %s (%s, %s)\n", *pkg, *target, it.Reason, where, sum)
	rep.add(it)
	return errGate
}

// fuzzFailure finds the failure of target in the log of go test -fuzz. The
// reason is crash for an input that the fuzzer found and wrote to
// testdata/fuzz/<target>/ and corpus_failure for an entry of the seed
// corpus, a committed reproducer or an f.Add value, that fails. The file
// of the item is the reproducer relative to the repository root, when
// there is one. The failure message is not taken over: it can carry input
// bytes. ok is false when the log holds no failure of target.
func fuzzFailure(log, pkg, target string) (it Item, ok bool) {
	q := regexp.QuoteMeta(target)
	failRE := regexp.MustCompile(`^--- FAIL: ` + q + ` \(`)
	writtenRE := regexp.MustCompile(`^\s*Failing input written to (testdata/fuzz/` + q + `/[0-9A-Za-z]+)\s*$`)
	corpusRE := regexp.MustCompile(`^failure while testing seed corpus entry: ` + q + `/(\S+)$`)

	it = Item{Package: pkg, Name: target, Reason: "crash", Expected: "no failure"}
	corpus := false
	sc := bufio.NewScanner(strings.NewReader(log))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case failRE.MatchString(line):
			ok = true
		case corpusRE.MatchString(line):
			corpus = true
			if name := corpusRE.FindStringSubmatch(line)[1]; regexp.MustCompile(`^[0-9A-Za-z]+$`).MatchString(name) {
				it.File = path.Join(pkg, "testdata/fuzz", target, name)
			}
		case writtenRE.MatchString(line):
			it.File = path.Join(pkg, writtenRE.FindStringSubmatch(line)[1])
		}
	}
	if corpus {
		it.Reason = "corpus_failure"
	}
	return it, ok
}
