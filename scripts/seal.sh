#!/usr/bin/env bash
# seal.sh encrypts a directory for the private triage (G5): the output of a
# scheduled run that may describe a crash, a hang or another failure of the
# library on a hostile input, which must never be public.
#
#   bash scripts/seal.sh <recipient.pem> <out.cms> <dir>
#
# It packs <dir> into a tar archive and encrypts it with openssl cms
# (AES-256-GCM, DER) to <recipient.pem>, the same scheme as the crash
# bundles of scripts/fuzz-run.sh (.github/quality/fuzz-recipient.pem in
# CI). The certificate must be valid and its SHA-256 fingerprint must equal
# recipient_sha256 below, the value scripts/fuzz-run.sh pins as well; the
# tripwire in tools/qa checks both against the certificate. The unencrypted
# archive is removed in every case.
#
# Exit status: 0 after writing <out.cms>, 2 on any error, in which case
# <out.cms> does not exist.
set -uo pipefail

if [ $# -ne 3 ]; then
	echo "usage: $0 <recipient.pem> <out.cms> <dir>" >&2
	exit 2
fi
recipient=$1 out=$2 dir=$3

# The fingerprint of .github/quality/fuzz-recipient.pem.
recipient_sha256=${FUZZ_RECIPIENT_SHA256:-7804e8c918dab564cda8dd30793368a363d0828a6b61330daa38b0d77619090d}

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
if [ ! -d "$dir" ]; then
	echo "$0: $dir is not a directory" >&2
	exit 2
fi

rm -f "$out"
tar=$(mktemp) || exit 2
trap 'rm -f "$tar"' EXIT
if ! tar -cf "$tar" -C "$dir" . 2>/dev/null ||
	! openssl cms -encrypt -binary -aes-256-gcm -outform DER -in "$tar" -out "$out" "$recipient" 2>/dev/null; then
	echo "$0: cannot encrypt $dir" >&2
	rm -f "$out"
	exit 2
fi
