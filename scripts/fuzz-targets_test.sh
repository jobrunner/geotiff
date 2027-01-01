#!/usr/bin/env bash
# Self-test of scripts/fuzz-targets.sh, the discovery of the fuzz targets:
#
#   bash scripts/fuzz-targets_test.sh
#
# It checks the targets of this module and of a copy of the module with an
# added fuzz target, which the script finds without a change to the
# Makefile or a workflow, as are targets whose names share a prefix and a
# target of an external test package. Fuzz targets under tools/ are not
# listed. A test
# file that does not build and a module without fuzz targets fail the
# discovery.
set -uo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
root=$(cd "$here/.." && pwd)
script="$here/fuzz-targets.sh"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

total=0
failed=0

fail() {
	failed=$((failed + 1))
	echo "FAIL: $*"
}

# expect_targets <name> <dir> <want>: the script run in dir prints exactly
# the lines of want, in any order, and exits with status 0.
expect_targets() {
	local name=$1 dir=$2 want=$3 got status
	total=$((total + 1))
	got=$(cd "$dir" && bash "$script" 2>"$tmp/stderr")
	status=$?
	if [ "$status" -ne 0 ]; then
		fail "$name: exit status $status, want 0: $(cat "$tmp/stderr")"
		return
	fi
	if [ "$(sort <<<"$got")" != "$(sort <<<"$want")" ]; then
		fail "$name: got
$got
want
$want"
	fi
}

# expect_status <name> <dir> <want>: the script run in dir exits with
# status want and prints nothing on standard output.
expect_status() {
	local name=$1 dir=$2 want=$3 got status
	total=$((total + 1))
	got=$(cd "$dir" && bash "$script" 2>/dev/null)
	status=$?
	if [ "$status" -ne "$want" ]; then
		fail "$name: exit status $status, want $want"
	fi
	if [ -n "$got" ]; then
		fail "$name: output on failure: $got"
	fi
}

known='{"package":".","target":"FuzzBudget"}
{"package":".","target":"FuzzOpen"}
{"package":".","target":"FuzzGeoKeys"}
{"package":".","target":"FuzzPredictor"}
{"package":".","target":"FuzzWindow"}
{"package":"codec","target":"FuzzLZW"}
{"package":"crs","target":"FuzzCRS"}
{"package":"internal/ccitt","target":"FuzzDecode"}
{"package":"lerc","target":"FuzzDecode"}
{"package":"source","target":"FuzzRangeReader"}'

expect_targets "module" "$root" "$known"

# A copy of the tracked files of the module, with a new package that holds
# a fuzz target and a package under tools/ that holds another one.
copy="$tmp/copy"
mkdir -p "$copy"
(cd "$root" && git ls-files -z | tar --null -T - -cf -) | tar -xf - -C "$copy"
mkdir -p "$copy/probe" "$copy/tools/probe"
printf 'package probe\n' >"$copy/probe/probe.go"
cat >"$copy/probe/probe_fuzz_test.go" <<'EOF'
package probe

import "testing"

func FuzzProbe(f *testing.F) {
	f.Fuzz(func(t *testing.T, data []byte) {})
}

func FuzzX(f *testing.F) {
	f.Fuzz(func(t *testing.T, data []byte) {})
}

func FuzzXY(f *testing.F) {
	f.Fuzz(func(t *testing.T, data []byte) {})
}
EOF
cp "$copy/probe/probe.go" "$copy/tools/probe/probe.go"
cp "$copy/probe/probe_fuzz_test.go" "$copy/tools/probe/probe_fuzz_test.go"
# A target of an external test package.
cat >"$copy/probe/external_fuzz_test.go" <<'EOF'
package probe_test

import "testing"

func FuzzExternal(f *testing.F) {
	f.Fuzz(func(t *testing.T, data []byte) {})
}
EOF
expect_targets "copy with FuzzProbe" "$copy" "$known
{\"package\":\"probe\",\"target\":\"FuzzProbe\"}
{\"package\":\"probe\",\"target\":\"FuzzX\"}
{\"package\":\"probe\",\"target\":\"FuzzXY\"}
{\"package\":\"probe\",\"target\":\"FuzzExternal\"}"

# A test file that does not build: an error, not an empty or partial list.
printf 'package probe\n\nfunc broken( {\n' >"$copy/probe/broken_test.go"
expect_status "test file does not build" "$copy" 2

# A module without fuzz targets fails, so that a broken discovery never
# reads as a pass.
empty="$tmp/empty"
mkdir -p "$empty"
printf 'module example.com/empty\n\ngo 1.26\n' >"$empty/go.mod"
printf 'package empty\n' >"$empty/empty.go"
printf 'package empty\n\nimport "testing"\n\nfunc TestEmpty(t *testing.T) {}\n' >"$empty/empty_test.go"
expect_status "module without fuzz targets" "$empty" 1

if [ "$failed" -ne 0 ]; then
	echo "not ok $((total - failed))/$total"
	exit 1
fi
echo "ok $total/$total"
