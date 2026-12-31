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
#     an artifact. Its output and the output of qa fuzz never contain the
#     panic message. The bundle decrypts with the test key and holds the
#     new reproducer, whose SHA-256 the summary names, the full log and a
#     manifest;
#   - a committed reproducer that still fails is a crash as well, but is
#     not collected again;
#   - invalid arguments, a missing and an invalid recipient certificate
#     stop the script before go test runs, and qa fuzz then reports an
#     infrastructure error.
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
"$tmp/qa" fuzz -package . -target FuzzQuiet -log "$out/fuzz.log" -exit "$out/fuzz.exit" -reproducers "$out/reproducers" >/dev/null 2>&1
status=$?
check "passing target: qa fuzz exit status $status, want 0" test "$status" -eq 0

# A target that panics.
out="$tmp/out-panic"
(cd "$mod" && bash "$script" probe FuzzPanic 30s "$out" "$cert" >"$tmp/panic.txt" 2>&1)
status=$?
check "panicking target: exit status $status, want 1" test "$status" -eq 1
check "panicking target: exit file" test "$(cat "$out/fuzz.exit" 2>/dev/null)" = 1
check "panicking target: the output carries the panic message" test "$(grep -c "$marker" "$tmp/panic.txt")" -eq 0
check "panicking target: the output carries a stack trace" test "$(grep -c 'goroutine' "$tmp/panic.txt")" -eq 0
check "panicking target: summary" grep -Eq 'fuzz probe FuzzPanic: outcome=crash reproducer-sha256=[0-9a-f]{64} artifact=fuzz-crash-probe-FuzzPanic$' "$tmp/panic.txt"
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
check "panicking target: summary hash" grep -q "reproducer-sha256=$want" "$tmp/panic.txt"
for field in '"target": "FuzzPanic"' '"package": "probe"' '"fuzztime": "30s"' '"exit_status": 1' "\"commit\": \"$(git -C "$mod" rev-parse HEAD)\"" '"go_version": "go1.' "\"sha256\": \"$want\""; do
	check "panicking target: manifest field $field" grep -qF "$field" "$plain/manifest.json"
done
"$tmp/qa" fuzz -package probe -target FuzzPanic -log "$out/fuzz.log" -exit "$out/fuzz.exit" -reproducers "$out/reproducers" \
	-report "$tmp/report-fuzz.json" -commit "$sha" >"$tmp/qa.txt" 2>&1
status=$?
check "panicking target: qa fuzz exit status $status, want 1" test "$status" -eq 1
check "panicking target: report file" grep -q "\"file\": \"$repro\"" "$tmp/report-fuzz.json"
check "panicking target: report hash" grep -q "\"actual\": \"sha256:$want\"" "$tmp/report-fuzz.json"
check "panicking target: category" grep -q '"category": "security"' "$tmp/report-fuzz.json"
check "panicking target: the report carries the panic message" test "$(grep -c "$marker" "$tmp/report-fuzz.json")" -eq 0
check "panicking target: qa fuzz prints the panic message" test "$(grep -c "$marker" "$tmp/qa.txt")" -eq 0

# A committed reproducer is a crash, but not collected again.
git -C "$mod" add -A
git -C "$mod" -c user.name=t -c user.email=t@example.com -c commit.gpgsign=false commit -q -m repro
out="$tmp/out-corpus"
(cd "$mod" && bash "$script" probe FuzzPanic 2s "$out" "$cert" >"$tmp/corpus.txt" 2>&1)
status=$?
check "committed reproducer: exit status $status, want 1" test "$status" -eq 1
check "committed reproducer: not collected" test -z "$(find "$out/reproducers" -type f 2>/dev/null)"
check "committed reproducer: summary" grep -q 'outcome=crash reproducer-sha256=none' "$tmp/corpus.txt"
check "committed reproducer: the output carries the panic message" test "$(grep -c "$marker" "$tmp/corpus.txt")" -eq 0
check "committed reproducer: bundle" test -s "$out/crash.cms"

# Invalid arguments and recipients: status 2 before go test runs, so no
# exit file, and qa fuzz reports an infrastructure error.
printf 'not a certificate\n' >"$tmp/invalid.pem"
for args in "codec Fuzz.* 2s OUT $cert" "../x FuzzX 2s OUT $cert" "/x FuzzX 2s OUT $cert" \
	"codec FuzzX 2m;id OUT $cert" "codec FuzzX 1000x OUT $cert" \
	"probe FuzzPanic 2s OUT $tmp/missing.pem" "probe FuzzPanic 2s OUT $tmp/invalid.pem"; do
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
