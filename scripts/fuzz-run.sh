#!/usr/bin/env bash
# One fuzz job of CI (.github/workflows/ci.yml and fuzz.yml): fuzzes one
# target of the module in the current directory and records the run.
#
#   scripts/fuzz-run.sh <package> <target> <fuzztime> <outdir> <recipient.pem>
#
# <package> is the directory of the package relative to the module root,
# "." for the root package, and <target> a fuzz target in it, as
# scripts/fuzz-targets.sh lists them. <fuzztime> is a duration of hours,
# minutes and seconds such as 30s or 1h30m. <recipient.pem> is the
# certificate the crash bundle is encrypted to
# (.github/quality/fuzz-recipient.pem in CI).
#
# A crashing input can be security relevant, and the output of go test can
# carry input bytes in a panic message or a stack trace. The artifacts and
# logs of a public repository are public, so the output of go test never
# reaches the job log: the script prints the go test command and one
# summary line only,
#
#   fuzz <package> <target>: outcome=<ok|crash|infrastructure> reproducers=<crash-1,...|none|unknown> artifact=<name|none> bundle=<encrypted|none|failed>[ note=engine_deadline]
#
# note=engine_deadline marks the deadline race of the fuzz engine of Go
# (engine_deadline below, docs/ci-policy.md, Fuzzing): go test failed the
# target only because the engine reported its own deadline. The run is
# ok, the script exits with status 0 and writes no bundle; fuzz.exit
# keeps the status 1 of go test, and qa fuzz applies the same test.
#
# A minimised crashing input is a few bytes, so even its hash, and the
# file name go test derives from it, could be reversed: the summary names
# the new inputs by opaque identifiers of the run, crash-1, crash-2 in the
# order of the log, then in the order of their paths. Their paths and
# SHA-256 are only in the manifest of the encrypted bundle.
#
# and writes to <outdir>:
#
#   fuzz.log     the output of go test -fuzz
#   fuzz.exit    the exit status of go test, written once go test returned;
#                its absence means the run did not finish
#   reproducers/ the failing inputs that go test wrote during this run, at
#                <package>/testdata/fuzz/<target>/<hash>, the path at which
#                a fix commits them as a regression test; committed
#                inputs are not copied
#   crash.cms    only after a failed run: a tar of reproducers/, fuzz.log
#                and manifest.json, encrypted with CMS (AES-256-GCM) to
#                the recipient; the only file CI uploads besides the gate
#                report, as the artifact fuzz-crash-<package>-<target>
#
#   crash-ids    the identifiers of the summary (crash-1,crash-2 or none,
#                or unknown when the new inputs could not be listed),
#                which qa fuzz -ids takes over, so that the gate report
#                and the manifest number the inputs alike
#
# The SHA-256 fingerprint of the recipient certificate must equal
# recipient_sha256 below. Rotating the key replaces both the certificate
# file and this constant; both are control surfaces. Only the self-test
# overrides the constant, through FUZZ_RECIPIENT_SHA256.
#
# qa fuzz evaluates fuzz.log and fuzz.exit. The script exits with the
# status of go test, or 0 after the deadline race of the fuzz engine.
# Invalid arguments and a missing, invalid, expired or unexpected
# recipient certificate exit with status 2 before go test runs, so that qa fuzz reports an infrastructure error; a failed
# encryption exits with status 2 as well, after the summary line with
# bundle=failed.
set -uo pipefail

if [ "$#" -ne 5 ]; then
	echo "usage: $0 <package> <target> <fuzztime> <outdir> <recipient.pem>" >&2
	exit 2
fi
pkg=$1 target=$2 fuzztime=$3 out=$4 recipient=$5

# The fingerprint of .github/quality/fuzz-recipient.pem.
recipient_sha256=${FUZZ_RECIPIENT_SHA256:-7804e8c918dab564cda8dd30793368a363d0828a6b61330daa38b0d77619090d}

if ! [[ "$target" =~ ^Fuzz[A-Za-z0-9_]*$ ]]; then
	echo "$0: not the name of a fuzz target: $target" >&2
	exit 2
fi
if [ "$pkg" != . ] && { ! [[ "$pkg" =~ ^[A-Za-z0-9_~+-][A-Za-z0-9._~+/-]*$ ]] || [[ "/$pkg/" == */../* || "/$pkg/" == */./* || "$pkg" == */ ]]; }; then
	echo "$0: not a package directory relative to the module root: $pkg" >&2
	exit 2
fi
if ! [[ "$fuzztime" =~ ^([0-9]{1,5}h)?([0-9]{1,5}m)?([0-9]{1,5}s)?$ ]] || [ -z "$fuzztime" ]; then
	echo "$0: invalid duration: $fuzztime" >&2
	exit 2
fi
if ! openssl x509 -in "$recipient" -noout -checkend 0 >/dev/null 2>&1; then
	echo "$0: the recipient certificate $recipient is missing, invalid or expired" >&2
	exit 2
fi
fingerprint=$(openssl x509 -in "$recipient" -noout -fingerprint -sha256 2>/dev/null) || fingerprint=""
fingerprint=${fingerprint#*=}
fingerprint=$(printf '%s' "${fingerprint//:/}" | tr 'A-F' 'a-f')
if [ "$fingerprint" != "$recipient_sha256" ]; then
	echo "$0: the recipient certificate $recipient is not the expected one (SHA-256 fingerprint $fingerprint)" >&2
	exit 2
fi

mkdir -p "$out" || exit 2
rm -rf "$out/fuzz.log" "$out/fuzz.exit" "$out/crash-ids" "$out/reproducers" "$out/manifest.json" "$out/bundle.tar" "$out/crash.cms"

dir=$pkg
arg=./$pkg
name=${pkg//\//-}
if [ "$pkg" = . ]; then
	arg=.
	name=root
fi
artifact=fuzz-crash-$name-$target
corpus="$dir/testdata/fuzz/$target"

echo "go test -run='^\$' -fuzz='^$target\$' -fuzztime=$fuzztime $arg"
go test -run='^$' -fuzz="^$target\$" -fuzztime="$fuzztime" "$arg" </dev/null >"$out/fuzz.log" 2>&1
status=$?
echo "$status" >"$out/fuzz.exit"

# New failing inputs: the files in the corpus directory that git does not
# track. The cache of generated inputs lives in GOCACHE, not here. A
# failure to list them fails the job even if go test passed.
new=()
listed=true
if [ -d "$corpus" ]; then
	if ! git ls-files -z --others -- "$corpus" >"$out/new-inputs.z" 2>/dev/null; then
		echo "$0: cannot list the new inputs of $target" >&2
		[ "$status" -ne 0 ] || status=2
		listed=false
	fi
	while IFS= read -r -d '' f; do
		new+=("$f")
	done <"$out/new-inputs.z"
	rm -f "$out/new-inputs.z"
fi
# Their order: as the log names them, then the others by path.
ordered=()
while IFS= read -r rel; do
	f=$rel
	[ "$pkg" = . ] || f=$pkg/$rel
	for n in "${new[@]}"; do
		if [ "$n" = "$f" ]; then
			ordered+=("$f")
			break
		fi
	done
done < <(sed -nE "s#^[[:space:]]*Failing input written to (testdata/fuzz/$target/[0-9A-Za-z]+)[[:space:]]*\$#\1#p" "$out/fuzz.log")
for n in "${new[@]}"; do
	seen=false
	for o in "${ordered[@]}"; do
		[ "$o" = "$n" ] && seen=true
	done
	$seen || ordered+=("$n")
done
# summary_ids are printed; manifest_entries, with the paths and hashes,
# go only into the encrypted manifest. Errors are reported without the
# path, which names the hash of the input.
summary_ids=()
manifest_entries=()
for f in "${ordered[@]}"; do
	id=crash-$((${#summary_ids[@]} + 1))
	if ! mkdir -p "$out/reproducers/$(dirname "$f")" 2>/dev/null ||
		! cp "$f" "$out/reproducers/$f" 2>/dev/null ||
		! h=$(openssl dgst -sha256 -r "$f" 2>/dev/null | cut -d' ' -f1) || [ -z "$h" ]; then
		echo "$0: cannot collect a new input of $target" >&2
		[ "$status" -ne 0 ] || status=2
		h=unknown
	fi
	summary_ids+=("$id")
	manifest_entries+=("{\"id\": \"$id\", \"path\": \"$f\", \"sha256\": \"$h\"}")
done
summary_list=none
if ! $listed; then
	summary_list=unknown
elif [ "${#summary_ids[@]}" -gt 0 ]; then
	summary_list=$(
		IFS=,
		echo "${summary_ids[*]}"
	)
fi
echo "$summary_list" >"$out/crash-ids"

# engine_deadline: whether the failed run shows only the deadline race of
# the fuzz engine of Go 1.26 (internal/fuzz/fuzz.go:107, :112, :129 and
# :228, context.go:561-571, testing/fuzz.go:371; docs/ci-policy.md,
# Fuzzing): go test exited with status 1 and left no new input; the log
# holds exactly one line with "--- FAIL", that of the target, with an
# elapsed time of at least the fuzz time less one second; the next
# non-blank line is exactly "    context deadline exceeded", followed only
# by blank lines, FAIL, "exit status 1" and the FAIL line of the package;
# and no line holds crash text. qa fuzz applies the same test (engineDeadline).
engine_deadline() {
	local log=$out/fuzz.log line n elapsed secs frac budget
	[ "$status" -eq 1 ] && $listed && [ "${#new[@]}" -eq 0 ] || return 1
	if grep -Eiq 'failing input written|failure while testing seed corpus entry|panic|fatal error|test timed out|sigquit|test killed|goroutine |hung or terminated|minimizing' "$log"; then
		return 1
	fi
	[ "$(grep -c -e '--- FAIL' "$log")" -eq 1 ] || return 1
	line=$(grep -n -E "^--- FAIL: $target \\([0-9]+\\.[0-9]+s\\)\$" "$log") || return 1
	n=${line%%:*}
	awk -v n="$n" '
		NR <= n || $0 ~ /^[[:space:]]*$/ { next }
		!seen && $0 == "    context deadline exceeded" { seen = 1; next }
		!seen || $0 !~ /^(FAIL|exit status 1|FAIL\t[^[:space:]]+\t[0-9]+\.[0-9]+s)$/ { bad = 1; exit }
		END { exit !(seen && !bad) }
	' "$log" || return 1
	elapsed=${line##*(}
	elapsed=${elapsed%s)}
	secs=${elapsed%%.*}
	frac=${elapsed#*.}00
	[[ "$fuzztime" =~ ^(([0-9]+)h)?(([0-9]+)m)?(([0-9]+)s)?$ ]] || return 1
	budget=$((10#${BASH_REMATCH[2]:-0} * 3600 + 10#${BASH_REMATCH[4]:-0} * 60 + 10#${BASH_REMATCH[6]:-0}))
	[ "$((10#$secs * 100 + 10#${frac:0:2}))" -ge "$(((budget - 1) * 100))" ]
}

note=""
if [ "$status" -eq 0 ]; then
	outcome=ok
elif engine_deadline; then
	outcome=ok
	note=engine_deadline
	status=0
elif grep -Eq "^--- FAIL: $target \\(" "$out/fuzz.log"; then
	outcome=crash
else
	outcome=infrastructure
fi

if [ "$status" -ne 0 ]; then
	commit=$(git rev-parse HEAD 2>/dev/null) || commit=""
	[[ "$commit" =~ ^[0-9a-f]{40}$ ]] || commit=unknown
	goversion=$(go env GOVERSION 2>/dev/null) || goversion=""
	[[ "$goversion" =~ ^go[0-9A-Za-z.+-]+$ ]] || goversion=unknown
	manifest_list=""
	for e in "${manifest_entries[@]}"; do
		manifest_list+="${manifest_list:+, }$e"
	done
	cat >"$out/manifest.json" <<EOF
{
  "target": "$target",
  "package": "$pkg",
  "commit": "$commit",
  "go_version": "$goversion",
  "fuzztime": "$fuzztime",
  "exit_status": $status,
  "outcome": "$outcome",
  "reproducers": [$manifest_list]
}
EOF
	members=(manifest.json fuzz.log)
	[ -d "$out/reproducers" ] && members+=(reproducers)
	bundle=encrypted
	if ! tar -cf "$out/bundle.tar" -C "$out" "${members[@]}" 2>/dev/null ||
		! openssl cms -encrypt -binary -aes-256-gcm -outform DER \
			-in "$out/bundle.tar" -out "$out/crash.cms" "$recipient" 2>/dev/null; then
		echo "$0: cannot encrypt the crash bundle; the reproducers and the log are lost" >&2
		rm -f "$out/crash.cms"
		bundle=failed
		artifact=none
	fi
	rm -f "$out/bundle.tar"
else
	artifact=none
	bundle=none
fi

echo "fuzz $pkg $target: outcome=$outcome reproducers=$summary_list artifact=$artifact bundle=$bundle${note:+ note=$note}"
[ "$bundle" != failed ] || exit 2
exit "$status"
