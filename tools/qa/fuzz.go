package main

import (
	"bufio"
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

// fuzzFileLineRE matches the location prefix go test puts before a
// failure message, such as "testing.go:1927: ".
var fuzzFileLineRE = regexp.MustCompile(`^[\w.-]+\.go:\d+: `)

// runFuzz evaluates one run of go test -fuzz for one target: the log it
// wrote and its exit status, which the CI step records in a file once go
// test returns. A failure of the target, a new crashing input or a corpus
// entry that fails, fails the gate with the category security. A run
// without an exit status (timed out, cancelled or never started), one
// that failed without a failure of the target (a build or setup error, or
// the timeout of go test) and one that ran no fuzz target are errors with
// the category infrastructure, never a pass.
func runFuzz(args []string) (err error) {
	flags := flag.NewFlagSet("fuzz", flag.ContinueOnError)
	rep := newGateReport("fuzz", categorySecurity, "")
	rep.register(flags)
	pkg := flags.String("package", "", "package directory relative to the module root, . for the root package (required)")
	target := flags.String("target", "", "name of the fuzz target (required)")
	fuzztime := flags.String("fuzztime", "", "the -fuzztime of the run, for the reproduce command")
	logFile := flags.String("log", "", "output of go test -fuzz (required)")
	exitFile := flags.String("exit", "", "file with the exit status of go test -fuzz, written once go test returned (required)")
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
	rep.artifact(filepath.Base(*logFile))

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
	where := it.File
	if where == "" {
		where = "no reproducer file"
	}
	fmt.Printf("FAIL %s %s: %s (%s): %s\n", *pkg, *target, it.Reason, where, it.Actual)
	rep.add(it)
	return errGate
}

// fuzzFailure finds the failure of target in the log of go test -fuzz. The
// reason is crash for an input that the fuzzer found and wrote to
// testdata/fuzz/<target>/ and corpus_failure for an entry of the seed
// corpus, a committed reproducer or an f.Add value, that fails. The file
// of the item is the reproducer relative to the repository root, when
// there is one. ok is false when the log holds no failure of target.
func fuzzFailure(log, pkg, target string) (it Item, ok bool) {
	q := regexp.QuoteMeta(target)
	failRE := regexp.MustCompile(`^--- FAIL: ` + q + ` \(`)
	writtenRE := regexp.MustCompile(`^\s*Failing input written to (testdata/fuzz/` + q + `/[0-9A-Za-z]+)\s*$`)
	corpusRE := regexp.MustCompile(`^failure while testing seed corpus entry: ` + q + `/(\S+)$`)

	it = Item{Package: pkg, Name: target, Reason: "crash", Expected: "no failure"}
	corpus := false
	inFailure := false
	sc := bufio.NewScanner(strings.NewReader(log))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case failRE.MatchString(line):
			ok, inFailure = true, true
		case corpusRE.MatchString(line):
			corpus = true
			if name := corpusRE.FindStringSubmatch(line)[1]; regexp.MustCompile(`^[0-9A-Za-z]+$`).MatchString(name) {
				it.File = path.Join(pkg, "testdata/fuzz", target, name)
			}
		case writtenRE.MatchString(line):
			it.File = path.Join(pkg, writtenRE.FindStringSubmatch(line)[1])
		case inFailure && it.Actual == "":
			msg := strings.TrimSpace(line)
			if msg == "" || strings.HasPrefix(msg, "--- FAIL: ") {
				continue
			}
			if !strings.HasPrefix(line, " ") {
				inFailure = false
				continue
			}
			it.Actual = fuzzFileLineRE.ReplaceAllString(msg, "")
		}
	}
	if corpus {
		it.Reason = "corpus_failure"
	}
	return it, ok
}
