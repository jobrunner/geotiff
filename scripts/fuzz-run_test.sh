#!/usr/bin/env bash
# Self-test of scripts/fuzz-run.sh, one CI fuzz leg, together with the
# evaluation of the run by qa fuzz:
#
#   bash scripts/fuzz-run_test.sh
#
# In a temporary module, a target that passes leaves the log, the exit
# status 0 and no reproducer. A target that panics leaves its exit status
# and the new failing input under reproducers/<package>/testdata/fuzz/,
# where it would be committed, and qa fuzz reports it as a crash. Invalid
# arguments are rejected before go test runs.
set -uo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
root=$(cd "$here/.." && pwd)
script="$here/fuzz-run.sh"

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
cat >"$mod/probe/probe_fuzz_test.go" <<'EOF'
package probe

import "testing"

func FuzzPanic(f *testing.F) {
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 3 && data[0] == 'x' {
			panic("intentional panic")
		}
	})
}
EOF
git -C "$mod" init -q
git -C "$mod" add -A
git -C "$mod" -c user.name=t -c user.email=t@example.com -c commit.gpgsign=false commit -q -m init

# A target that passes.
out="$tmp/out-quiet"
(cd "$mod" && bash "$script" . FuzzQuiet 2s "$out" >/dev/null 2>&1)
status=$?
check "passing target: exit status $status, want 0" test "$status" -eq 0
check "passing target: exit file" test "$(cat "$out/fuzz.exit" 2>/dev/null)" = 0
check "passing target: log" grep -q '^ok' "$out/fuzz.log"
check "passing target: no reproducer" test -z "$(find "$out/reproducers" -type f 2>/dev/null)"
"$tmp/qa" fuzz -package . -target FuzzQuiet -log "$out/fuzz.log" -exit "$out/fuzz.exit" >/dev/null 2>&1
status=$?
check "passing target: qa fuzz exit status $status, want 0" test "$status" -eq 0

# A target that panics.
out="$tmp/out-panic"
(cd "$mod" && bash "$script" probe FuzzPanic 30s "$out" >/dev/null 2>&1)
status=$?
check "panicking target: exit status $status, want 1" test "$status" -eq 1
check "panicking target: exit file" test "$(cat "$out/fuzz.exit" 2>/dev/null)" = 1
repro=$(cd "$out/reproducers" 2>/dev/null && find . -type f | sed 's|^\./||')
check "panicking target: reproducer '$repro'" grep -Eqx 'probe/testdata/fuzz/FuzzPanic/[0-9a-f]+' <<<"$repro"
check "panicking target: reproducer content" grep -q '^go test fuzz v1' "$out/reproducers/$repro"
"$tmp/qa" fuzz -package probe -target FuzzPanic -log "$out/fuzz.log" -exit "$out/fuzz.exit" \
	-report "$tmp/report-fuzz.json" -commit 0123456789abcdef0123456789abcdef01234567 >/dev/null 2>&1
status=$?
check "panicking target: qa fuzz exit status $status, want 1" test "$status" -eq 1
check "panicking target: report" grep -q "\"file\": \"$repro\"" "$tmp/report-fuzz.json"
check "panicking target: category" grep -q '"category": "security"' "$tmp/report-fuzz.json"

# A committed reproducer is not collected again: only new inputs are.
git -C "$mod" add -A
git -C "$mod" -c user.name=t -c user.email=t@example.com -c commit.gpgsign=false commit -q -m repro
out="$tmp/out-corpus"
(cd "$mod" && bash "$script" probe FuzzPanic 2s "$out" >/dev/null 2>&1)
status=$?
check "committed reproducer: exit status $status, want 1" test "$status" -eq 1
check "committed reproducer: not collected" test -z "$(find "$out/reproducers" -type f 2>/dev/null)"

# Invalid arguments: status 2 before go test runs, so no exit file.
for args in "codec Fuzz.* 2s" "../x FuzzX 2s" "/x FuzzX 2s" "codec FuzzX 2m;id" "codec FuzzX 1000x"; do
	out="$tmp/out-invalid"
	rm -rf "$out"
	# shellcheck disable=SC2086 # the arguments are split on purpose
	(cd "$mod" && bash "$script" $args "$out" >/dev/null 2>&1)
	status=$?
	check "invalid arguments '$args': exit status $status, want 2" test "$status" -eq 2
	check "invalid arguments '$args': exit file written" test ! -e "$out/fuzz.exit"
done

if [ "$failed" -ne 0 ]; then
	echo "not ok $((total - failed))/$total"
	exit 1
fi
echo "ok $total/$total"
