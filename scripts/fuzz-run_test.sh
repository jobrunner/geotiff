#!/usr/bin/env bash
# Self-test of scripts/fuzz-run.sh, one CI fuzz job, together with the
# evaluation of the run by qa fuzz:
#
#   bash scripts/fuzz-run_test.sh
#
# In a temporary module, with a key pair generated for the test (not the
# recipient of .github/quality/fuzz-recipient.pem):
#
#   - a target that passes leaves the exit status 0, prints the summary
#     "outcome=ok" and no bundle;
#   - a target that panics leaves only the encrypted bundle crash.cms as
#     an artifact. Its output, the output of qa fuzz and the gate report
#     never contain the panic message, the file name of the reproducer or
#     its SHA-256, only the opaque identifier crash-1. The bundle decrypts
#     with the test key and holds the reproducer, the full log and a
#     manifest that maps crash-1 to the path and the SHA-256;
#   - a failed encryption (a recipient key that cannot encrypt) prints
#     bundle=failed, and qa fuzz adds the item bundle_failed;
#   - FuzzX runs alone next to FuzzXY, and a target of an external test
#     package (package probe_test) runs;
#   - a committed reproducer that still fails is a crash as well, but is
#     not collected again;
#   - the deadline race of the fuzz engine (a recorded log replayed by a
#     stand-in for go test) exits with status 0 and the summary
#     "outcome=ok ... note=engine_deadline", and qa fuzz passes; a log
#     that breaks one of its conditions, or a new input file next to it,
#     stays a crash;
#   - invalid arguments, a missing and an invalid recipient certificate and
#     a certificate other than the pinned one stop the script before go
#     test runs, and qa fuzz then reports an infrastructure error. The
#     test pins its own certificate through FUZZ_RECIPIENT_SHA256.
set -uo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
root=$(cd "$here/.." && pwd)
script="$here/fuzz-run.sh"
marker=FUZZ-PANIC-MARKER-7c1e93

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

total=0
failed=0

fail() {
	failed=$((failed + 1))
	echo "FAIL: $*"
}

# check <name> <condition...>: one assertion.
check() {
	local name=$1
	shift
	total=$((total + 1))
	"$@" || fail "$name"
}

go -C "$root/tools/qa" build -o "$tmp/qa" . || {
	echo "cannot build tools/qa"
	exit 1
}
openssl req -x509 -newkey rsa:2048 -nodes -keyout "$tmp/key.pem" -out "$tmp/cert.pem" \
	-subj /CN=fuzz-run-test -days 1 >/dev/null 2>&1 || {
	echo "cannot create the test key pair"
	exit 1
}
cert=$tmp/cert.pem
# fingerprint <certificate>: the SHA-256 fingerprint as lowercase hex.
fingerprint() {
	local f
	f=$(openssl x509 -in "$1" -noout -fingerprint -sha256)
	f=${f#*=}
	printf '%s' "${f//:/}" | tr 'A-F' 'a-f'
}
# The test recipient stands in for the pinned one.
FUZZ_RECIPIENT_SHA256=$(fingerprint "$cert")
export FUZZ_RECIPIENT_SHA256
sha=0123456789abcdef0123456789abcdef01234567

mod="$tmp/mod"
mkdir -p "$mod/probe"
printf 'module example.com/fuzzprobe\n\ngo 1.26\n' >"$mod/go.mod"
printf 'package fuzzprobe\n' >"$mod/root.go"
cat >"$mod/root_fuzz_test.go" <<'EOF'
package fuzzprobe

import "testing"

func FuzzQuiet(f *testing.F) {
	f.Add([]byte("a"))
	f.Fuzz(func(t *testing.T, data []byte) {})
}

func FuzzX(f *testing.F) {
	f.Fuzz(func(t *testing.T, data []byte) {})
}

func FuzzXY(f *testing.F) {
	f.Fuzz(func(t *testing.T, data []byte) {})
}
EOF
mkdir -p "$mod/probe"
cat >"$mod/probe/external_fuzz_test.go" <<'EOF'
package probe_test

import "testing"

func FuzzExternal(f *testing.F) {
	f.Fuzz(func(t *testing.T, data []byte) {})
}
EOF
printf 'package probe\n' >"$mod/probe/probe.go"
cat >"$mod/probe/probe_fuzz_test.go" <<EOF
package probe

import "testing"

func FuzzPanic(f *testing.F) {
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 3 && data[0] == 'x' {
			panic("$marker")
		}
	})
}
EOF
git -C "$mod" init -q
git -C "$mod" add -A
git -C "$mod" -c user.name=t -c user.email=t@example.com -c commit.gpgsign=false commit -q -m init

# A target that passes.
out="$tmp/out-quiet"
(cd "$mod" && bash "$script" . FuzzQuiet 2s "$out" "$cert" >"$tmp/quiet.txt" 2>&1)
status=$?
check "passing target: exit status $status, want 0" test "$status" -eq 0
check "passing target: exit file" test "$(cat "$out/fuzz.exit" 2>/dev/null)" = 0
check "passing target: log" grep -q '^ok' "$out/fuzz.log"
check "passing target: summary" grep -q 'outcome=ok' "$tmp/quiet.txt"
check "passing target: no log output" test "$(grep -c 'PASS' "$tmp/quiet.txt")" -eq 0
check "passing target: no bundle" test ! -e "$out/crash.cms"
"$tmp/qa" fuzz -package . -target FuzzQuiet -log "$out/fuzz.log" -exit "$out/fuzz.exit" -bundle "$out/crash.cms" >/dev/null 2>&1
status=$?
check "passing target: qa fuzz exit status $status, want 0" test "$status" -eq 0

# Anchoring and external test packages.
for args in ". FuzzX" "probe FuzzExternal"; do
	out="$tmp/out-pass"
	# shellcheck disable=SC2086 # the arguments are split on purpose
	(cd "$mod" && bash "$script" $args 1s "$out" "$cert" >"$tmp/pass.txt" 2>&1)
	status=$?
	check "'$args': exit status $status, want 0" test "$status" -eq 0
	check "'$args': summary" grep -q "^fuzz $args: outcome=ok reproducers=none artifact=none bundle=none\$" "$tmp/pass.txt"
done

# The pinned certificate of the repository passes without the override.
out="$tmp/out-pinned"
(cd "$mod" && env -u FUZZ_RECIPIENT_SHA256 bash "$script" . FuzzX 1s "$out" "$root/.github/quality/fuzz-recipient.pem" >/dev/null 2>&1)
status=$?
check "pinned certificate: exit status $status, want 0" test "$status" -eq 0

# A target that panics.
out="$tmp/out-panic"
(cd "$mod" && bash "$script" probe FuzzPanic 30s "$out" "$cert" >"$tmp/panic.txt" 2>&1)
status=$?
check "panicking target: exit status $status, want 1" test "$status" -eq 1
check "panicking target: exit file" test "$(cat "$out/fuzz.exit" 2>/dev/null)" = 1
check "panicking target: the output carries the panic message" test "$(grep -c "$marker" "$tmp/panic.txt")" -eq 0
check "panicking target: the output carries a stack trace" test "$(grep -c 'goroutine' "$tmp/panic.txt")" -eq 0
check "panicking target: summary" grep -q '^fuzz probe FuzzPanic: outcome=crash reproducers=crash-1 artifact=fuzz-crash-probe-FuzzPanic bundle=encrypted$' "$tmp/panic.txt"
check "panicking target: bundle" test -s "$out/crash.cms"
check "panicking target: no plaintext bundle left" test ! -e "$out/bundle.tar"
check "panicking target: the bundle is encrypted" test "$(grep -c "$marker" "$out/crash.cms")" -eq 0
plain="$tmp/plain"
mkdir -p "$plain"
openssl cms -decrypt -binary -inform DER -inkey "$tmp/key.pem" -in "$out/crash.cms" 2>/dev/null | tar -x -C "$plain"
check "panicking target: the bundle decrypts" test -s "$plain/manifest.json"
repro=$(cd "$plain/reproducers" 2>/dev/null && find . -type f | sed 's|^\./||')
check "panicking target: reproducer '$repro'" grep -Eqx 'probe/testdata/fuzz/FuzzPanic/[0-9a-f]+' <<<"$repro"
check "panicking target: reproducer content" grep -q '^go test fuzz v1' "$plain/reproducers/$repro"
check "panicking target: full log in the bundle" grep -q "$marker" "$plain/fuzz.log"
want=$(openssl dgst -sha256 -r "$plain/reproducers/$repro" | cut -d' ' -f1)
file=$(basename "$repro")
for field in '"target": "FuzzPanic"' '"package": "probe"' '"fuzztime": "30s"' '"exit_status": 1' "\"commit\": \"$(git -C "$mod" rev-parse HEAD)\"" '"go_version": "go1.' \
	"{\"id\": \"crash-1\", \"path\": \"$repro\", \"sha256\": \"$want\"}"; do
	check "panicking target: manifest field $field" grep -qF "$field" "$plain/manifest.json"
done
check "panicking target: identifiers for qa fuzz" test "$(cat "$out/crash-ids")" = crash-1
"$tmp/qa" fuzz -package probe -target FuzzPanic -log "$out/fuzz.log" -exit "$out/fuzz.exit" -bundle "$out/crash.cms" \
	-ids "$out/crash-ids" -report "$tmp/report-fuzz.json" -commit "$sha" >"$tmp/qa.txt" 2>&1
status=$?
check "panicking target: qa fuzz exit status $status, want 1" test "$status" -eq 1
check "panicking target: report identifier" grep -q '"actual": "crash-1"' "$tmp/report-fuzz.json"
check "panicking target: report items" test "$(grep -c '"reason"' "$tmp/report-fuzz.json")" -eq 1
for public in "$tmp/panic.txt" "$tmp/qa.txt" "$tmp/report-fuzz.json"; do
	for secret in "$marker" "$file" "$want" goroutine testdata/fuzz; do
		check "panicking target: $(basename "$public") carries '$secret'" test "$(grep -c -- "$secret" "$public")" -eq 0
	done
done
check "panicking target: category" grep -q '"category": "security"' "$tmp/report-fuzz.json"

# A recipient whose key cannot encrypt (Ed25519): the bundle fails, the
# summary says so, and qa fuzz adds bundle_failed next to the crash.
openssl req -x509 -newkey ed25519 -nodes -keyout "$tmp/ed.key" -out "$tmp/ed.pem" -subj /CN=ed -days 1 >/dev/null 2>&1
rm -rf "$mod/probe/testdata"
out="$tmp/out-nobundle"
(cd "$mod" && FUZZ_RECIPIENT_SHA256=$(fingerprint "$tmp/ed.pem") bash "$script" probe FuzzPanic 30s "$out" "$tmp/ed.pem" >"$tmp/nobundle.txt" 2>&1)
status=$?
check "failed bundle: exit status $status, want 2" test "$status" -eq 2
check "failed bundle: exit file" test "$(cat "$out/fuzz.exit" 2>/dev/null)" = 1
check "failed bundle: summary" grep -q '^fuzz probe FuzzPanic: outcome=crash reproducers=crash-1 artifact=none bundle=failed$' "$tmp/nobundle.txt"
check "failed bundle: no bundle" test ! -e "$out/crash.cms"
check "failed bundle: no plaintext bundle" test ! -e "$out/bundle.tar"
check "failed bundle: the output carries the panic message" test "$(grep -c "$marker" "$tmp/nobundle.txt")" -eq 0
"$tmp/qa" fuzz -package probe -target FuzzPanic -log "$out/fuzz.log" -exit "$out/fuzz.exit" -bundle "$out/crash.cms" \
	-report "$tmp/report-nobundle.json" -commit "$sha" >/dev/null 2>&1
status=$?
check "failed bundle: qa fuzz exit status $status, want 1" test "$status" -eq 1
check "failed bundle: bundle_failed item" grep -q '"reason": "bundle_failed"' "$tmp/report-nobundle.json"
check "failed bundle: crash item" grep -q '"reason": "crash"' "$tmp/report-nobundle.json"
rm -rf "$mod/probe/testdata"
cp -R "$plain/reproducers/probe/testdata" "$mod/probe/testdata"

# A committed reproducer is a crash, but not collected again.
git -C "$mod" add -A
git -C "$mod" -c user.name=t -c user.email=t@example.com -c commit.gpgsign=false commit -q -m repro
out="$tmp/out-corpus"
(cd "$mod" && bash "$script" probe FuzzPanic 2s "$out" "$cert" >"$tmp/corpus.txt" 2>&1)
status=$?
check "committed reproducer: exit status $status, want 1" test "$status" -eq 1
check "committed reproducer: not collected" test -z "$(find "$out/reproducers" -type f 2>/dev/null)"
check "committed reproducer: summary" grep -q 'outcome=crash reproducers=none artifact=fuzz-crash-probe-FuzzPanic bundle=encrypted$' "$tmp/corpus.txt"
check "committed reproducer: the output carries the panic message" test "$(grep -c "$marker" "$tmp/corpus.txt")" -eq 0
check "committed reproducer: bundle" test -s "$out/crash.cms"

# The deadline race of the fuzz engine (docs/ci-policy.md, Fuzzing). A
# stand-in for go replays a recorded log for go test and passes every
# other command to the real go.
realgo=$(command -v go)
mkdir -p "$tmp/fakego"
cat >"$tmp/fakego/go" <<EOF
#!/usr/bin/env bash
if [ "\$1" = test ]; then
	cat "\$FAKE_GO_LOG"
	[ -z "\${FAKE_GO_NEW:-}" ] || printf 'go test fuzz v1\n[]byte("x")\n' >"\$FAKE_GO_NEW"
	exit 1
fi
exec "$realgo" "\$@"
EOF
realgit=$(command -v git)
cat >"$tmp/fakego/git" <<EOF
#!/usr/bin/env bash
if [ -n "\${FAKE_GIT_FAIL:-}" ] && [ "\$1" = ls-files ]; then
	exit 128
fi
exec "$realgit" "\$@"
EOF
chmod +x "$tmp/fakego/go" "$tmp/fakego/git"
# deadline_log <elapsed> [<lines after the context error>]: a log of the
# deadline race, shortened from a real run.
deadline_log() {
	printf 'fuzz: elapsed: 0s, gathering baseline coverage: 0/1 completed\n'
	printf 'fuzz: elapsed: 27s, execs: 110034 (4075/sec), new interesting: 0 (total: 1)\n'
	printf -- '--- FAIL: FuzzX (%s)\n    context deadline exceeded\n%b' "$1" "${2:-}"
	printf 'FAIL\nexit status 1\nFAIL\texample.com/fuzzprobe\t30.412s\n'
}
# fake_run <name> <log> [<new input>]: runs the script for FuzzX with the
# recorded log, writing the output to $tmp/<name>.txt and the files to
# $tmp/out-<name>; with <new input>, the stand-in also writes that file.
# With FAKE_GIT_FAIL set, listing the new inputs fails.
fake_run() {
	rm -rf "$tmp/out-$1" "$mod/testdata"
	mkdir -p "$mod/testdata/fuzz/FuzzX"
	(cd "$mod" && PATH="$tmp/fakego:$PATH" FAKE_GO_LOG="$2" FAKE_GO_NEW="${3:-}" FAKE_GIT_FAIL="${FAKE_GIT_FAIL:-}" \
		bash "$script" . FuzzX 30s "$tmp/out-$1" "$cert" >"$tmp/$1.txt" 2>&1)
}
deadline_log 30.03s >"$tmp/deadline.log"
fake_run deadline "$tmp/deadline.log"
status=$?
out="$tmp/out-deadline"
check "engine deadline: exit status $status, want 0" test "$status" -eq 0
check "engine deadline: exit file" test "$(cat "$out/fuzz.exit" 2>/dev/null)" = 1
check "engine deadline: summary" grep -q '^fuzz \. FuzzX: outcome=ok reproducers=none artifact=none bundle=none note=engine_deadline$' "$tmp/deadline.txt"
check "engine deadline: no log output" test "$(grep -c 'context deadline' "$tmp/deadline.txt")" -eq 0
check "engine deadline: no bundle" test ! -e "$out/crash.cms"
"$tmp/qa" fuzz -package . -target FuzzX -fuzztime 30s -log "$out/fuzz.log" -exit "$out/fuzz.exit" -bundle "$out/crash.cms" \
	-ids "$out/crash-ids" -report "$tmp/report-deadline.json" -commit "$sha" >/dev/null 2>&1
status=$?
check "engine deadline: qa fuzz exit status $status, want 0" test "$status" -eq 0
check "engine deadline: report note" grep -q '"reason": "engine_deadline"' "$tmp/report-deadline.json"
check "engine deadline: report status" grep -q '"status": "passed"' "$tmp/report-deadline.json"

# Logs that break one condition, and a new input file, stay crashes.
deadline_log 30.03s '    Failing input written to testdata/fuzz/FuzzX/1a4feb8ad1fe53b6\n' >"$tmp/written.log"
deadline_log 12.40s >"$tmp/early.log"
deadline_log 30.03s '--- FAIL: FuzzX (30.05s)\n    context deadline exceeded\n' >"$tmp/extra.log"
deadline_log 30.03s 'panic: boom\n' >"$tmp/panicked.log"
deadline_log 30.03s '    probe_test.go:9: other output\n' >"$tmp/trailing.log"
{
	printf 'fuzz: minimizing 43-byte failing input file\n'
	cat "$tmp/deadline.log"
} >"$tmp/minimizing.log"
for name in written early extra panicked trailing minimizing; do
	fake_run "$name" "$tmp/$name.log"
	status=$?
	check "near miss $name: exit status $status, want 1" test "$status" -eq 1
	check "near miss $name: summary" grep -q '^fuzz \. FuzzX: outcome=crash .* bundle=encrypted$' "$tmp/$name.txt"
done
fake_run newfile "$tmp/deadline.log" testdata/fuzz/FuzzX/0123abcd
status=$?
check "near miss newfile: exit status $status, want 1" test "$status" -eq 1
check "near miss newfile: summary" grep -q '^fuzz \. FuzzX: outcome=crash reproducers=crash-1 artifact=fuzz-crash-root-FuzzX bundle=encrypted$' "$tmp/newfile.txt"
# A failed listing leaves new inputs possible: crash, crash-ids unknown,
# and qa fuzz fails the gate as well.
FAKE_GIT_FAIL=1 fake_run lsfail "$tmp/deadline.log"
status=$?
out="$tmp/out-lsfail"
check "near miss lsfail: exit status $status, want 1" test "$status" -eq 1
check "near miss lsfail: summary" grep -q '^fuzz \. FuzzX: outcome=crash reproducers=unknown artifact=fuzz-crash-root-FuzzX bundle=encrypted$' "$tmp/lsfail.txt"
check "near miss lsfail: crash-ids" test "$(cat "$out/crash-ids" 2>/dev/null)" = unknown
"$tmp/qa" fuzz -package . -target FuzzX -fuzztime 30s -log "$out/fuzz.log" -exit "$out/fuzz.exit" -bundle "$out/crash.cms" \
	-ids "$out/crash-ids" -report "$tmp/report-lsfail.json" -commit "$sha" >/dev/null 2>&1
status=$?
check "near miss lsfail: qa fuzz exit status $status, want 1" test "$status" -eq 1
check "near miss lsfail: report" grep -q '"reason": "crash"' "$tmp/report-lsfail.json"
rm -rf "$mod/testdata"

# Invalid arguments and recipients: status 2 before go test runs, so no
# exit file, and qa fuzz reports an infrastructure error.
printf 'not a certificate\n' >"$tmp/invalid.pem"
for args in "codec Fuzz.* 2s OUT $cert" "../x FuzzX 2s OUT $cert" "/x FuzzX 2s OUT $cert" \
	"codec FuzzX 2m;id OUT $cert" "codec FuzzX 1000x OUT $cert" \
	"probe FuzzPanic 2s OUT $tmp/missing.pem" "probe FuzzPanic 2s OUT $tmp/invalid.pem" \
	"probe FuzzPanic 2s OUT $tmp/ed.pem"; do
	out="$tmp/out-invalid"
	rm -rf "$out"
	# shellcheck disable=SC2086 # the arguments are split on purpose
	(cd "$mod" && bash "$script" ${args/OUT/$out} >/dev/null 2>&1)
	status=$?
	check "invalid arguments '$args': exit status $status, want 2" test "$status" -eq 2
	check "invalid arguments '$args': exit file written" test ! -e "$out/fuzz.exit"
done
"$tmp/qa" fuzz -package probe -target FuzzPanic -log "$out/fuzz.log" -exit "$out/fuzz.exit" \
	-report "$tmp/report-infra.json" -commit "$sha" >/dev/null 2>&1
status=$?
check "invalid recipient: qa fuzz exit status $status, want 2" test "$status" -eq 2
check "invalid recipient: category" grep -q '"category": "infrastructure"' "$tmp/report-infra.json"

if [ "$failed" -ne 0 ]; then
	echo "not ok $((total - failed))/$total"
	exit 1
fi
echo "ok $total/$total"
