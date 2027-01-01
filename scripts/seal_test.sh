#!/usr/bin/env bash
# Self-test of scripts/seal.sh:
#
#   bash scripts/seal_test.sh
#
# A directory sealed to a test certificate, pinned through
# FUZZ_RECIPIENT_SHA256, decrypts to the same files. The pinned
# certificate of the repository with the test pin, a certificate of
# another fingerprint, a missing certificate and a missing directory fail
# with status 2 and leave no output file.
set -uo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
root=$(cd "$here/.." && pwd)
script="$here/seal.sh"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

total=0
failed=0
fail() {
	failed=$((failed + 1))
	echo "FAIL: $*"
}

openssl req -x509 -newkey rsa:2048 -nodes -keyout "$tmp/key.pem" -out "$tmp/cert.pem" \
	-subj /CN=seal-test -days 1 >/dev/null 2>&1 || {
	echo "cannot create the test key pair"
	exit 1
}
fingerprint() {
	local f
	f=$(openssl x509 -in "$1" -noout -fingerprint -sha256)
	f=${f#*=}
	printf '%s' "${f//:/}" | tr 'A-F' 'a-f'
}
FUZZ_RECIPIENT_SHA256=$(fingerprint "$tmp/cert.pem")
export FUZZ_RECIPIENT_SHA256

mkdir -p "$tmp/in/inputs"
printf 'panic: boom\n' >"$tmp/in/events.json"
printf 'hostile input\n' >"$tmp/in/inputs/a.tif"

total=$((total + 1))
if ! bash "$script" "$tmp/cert.pem" "$tmp/out.cms" "$tmp/in"; then
	fail "sealing fails"
else
	mkdir -p "$tmp/plain"
	openssl cms -decrypt -binary -inform DER -inkey "$tmp/key.pem" -in "$tmp/out.cms" 2>/dev/null | tar -x -C "$tmp/plain"
	if ! diff -r "$tmp/in" "$tmp/plain" >/dev/null; then
		fail "the decrypted bundle differs from the input"
	fi
	if grep -q 'panic: boom' "$tmp/out.cms"; then
		fail "the bundle holds plain text"
	fi
fi

# expect_error <name> <args...>: status 2 and no output file.
expect_error() {
	local name=$1 status
	shift
	total=$((total + 1))
	rm -f "$tmp/err.cms"
	bash "$script" "$@" 2>/dev/null
	status=$?
	[ "$status" -eq 2 ] || fail "$name: exit status $status, want 2"
	[ ! -e "$tmp/err.cms" ] || fail "$name: output file written"
}
expect_error "repository certificate with the test pin" "$root/.github/quality/fuzz-recipient.pem" "$tmp/err.cms" "$tmp/in"
openssl req -x509 -newkey rsa:2048 -nodes -keyout "$tmp/k2.pem" -out "$tmp/other.pem" -subj /CN=other -days 1 >/dev/null 2>&1
expect_error "other certificate" "$tmp/other.pem" "$tmp/err.cms" "$tmp/in"
expect_error "missing certificate" "$tmp/missing.pem" "$tmp/err.cms" "$tmp/in"
expect_error "missing directory" "$tmp/cert.pem" "$tmp/err.cms" "$tmp/nodir"
expect_error "usage" "$tmp/cert.pem"

# The pinned certificate passes the default pin.
total=$((total + 1))
if ! env -u FUZZ_RECIPIENT_SHA256 bash "$script" "$root/.github/quality/fuzz-recipient.pem" "$tmp/pinned.cms" "$tmp/in" 2>/dev/null; then
	fail "the pinned certificate is rejected by the default pin"
fi

if [ "$failed" -ne 0 ]; then
	echo "not ok $((total - failed))/$total"
	exit 1
fi
echo "ok $total/$total"
