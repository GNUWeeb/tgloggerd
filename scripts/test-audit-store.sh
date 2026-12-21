#!/usr/bin/env bash
# SPDX-License-Identifier: GPL-2.0-or-later
# Test of scripts/audit_store.py's size checks: a tiny store in a temporary
# directory and a rows file, then the summary counts and the lists.
#   - a good blob, matching its row;
#   - a real empty file (named by the digest of empty content): not broken;
#   - an empty blob whose row says it has bytes: "empty";
#   - a blob smaller than its row's file_size: "short";
#   - a blob larger than its row's file_size: fine (file_size is Telegram's
#     size at first sight, never updated);
#   - a row with file_size 0 (unknown): no size check;
#   - a row with on_disk = 1 and no blob: "missing", as before.
# It also checks that a rows file of 4 columns (no file_size) still loads.
# Nothing outside the temporary directory is touched. Exit 0 when all pass.
#
# Usage: scripts/test-audit-store.sh
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
WORK=$(mktemp -d "${TMPDIR:-/tmp}/audit-store-test.XXXXXX")
trap 'rm -rf "${WORK:?}"' EXIT
S="$WORK/store"
fails=0

ok() { printf '  ok:   %s\n' "$1"; }
bad() { printf '  FAIL: %s\n' "$1"; fails=$((fails + 1)); }
check() { if [ "$2" = "$3" ]; then ok "$1"; else bad "$1 (got '$2', want '$3')"; fi; }

# put <bytes> <ext>: write a blob named by the digest of <bytes>; prints the
# digest. put_as <digest> <ext> <bytes>: write <bytes> under another digest.
put_as() {
	local sha=$1 ext=$2 data=$3 d
	d="$S/${sha:0:2}/${sha:2:2}/${sha:4:2}/${sha:6:2}/${sha:8:2}"
	mkdir -p "$d"
	printf '%s' "$data" >"$d/$sha${ext:+.$ext}"
}
sha_of() { printf '%s' "$1" | sha256sum | cut -d' ' -f1; }

good=$(sha_of "good bytes"); put_as "$good" jpg "good bytes"
empty_ok=$(sha_of ""); put_as "$empty_ok" txt ""
emptied=$(sha_of "these bytes were lost"); put_as "$emptied" jpg ""
short=$(sha_of "a longer file than this"); put_as "$short" mp4 "a longer"
longer=$(sha_of "longer than recorded"); put_as "$longer" png "longer than recorded"
unknown=$(sha_of "size unknown"); put_as "$unknown" webp "size unknown"
missing=$(sha_of "never stored")

# id, sha256 hex, ext, on_disk, file_size (as the SELECT gives them)
cat >"$WORK/rows.tsv" <<EOF
1	$good	jpg	1	10
2	$empty_ok	txt	1	0
3	$emptied	jpg	1	21
4	$short	mp4	1	23
5	$longer	png	1	5
6	$unknown	webp	1	0
7	$missing	gif	1	12
EOF

echo "== 5-column rows"
out=$(python3 -I "$ROOT/scripts/audit_store.py" --rows "$WORK/rows.tsv" \
	--store "$S" --list-dir "$WORK/lists")
check "empty blobs counted" "$(sed -n 's/^empty blobs *\([0-9]*\).*/\1/p' <<<"$out")" 1
check "short blobs counted" "$(sed -n 's/^short blobs *\([0-9]*\).*/\1/p' <<<"$out")" 1
check "missing blobs counted" "$(sed -n 's/^missing blobs *\([0-9]*\).*/\1/p' <<<"$out")" 1
check "no orphans" "$(sed -n 's/^orphan blobs *\([0-9]*\).*/\1/p' <<<"$out")" 0
check "empty-blob.tsv names row 3" "$(tail -n +2 "$WORK/lists/empty-blob.tsv" | cut -f2)" 3
check "short-blob.tsv: row 4, 8 of 23 bytes" \
	"$(tail -n +2 "$WORK/lists/short-blob.tsv" | cut -f2-4 | tr '\t' ' ')" "8 23 4"
check "the real empty file is not listed" \
	"$(grep -c "$empty_ok" "$WORK/lists/empty-blob.tsv" || true)" 0

echo "== 4-column rows (before file_size was read)"
cut -f1-4 "$WORK/rows.tsv" >"$WORK/rows4.tsv"
out4=$(python3 -I "$ROOT/scripts/audit_store.py" --rows "$WORK/rows4.tsv" \
	--store "$S")
check "empty blobs still counted" "$(sed -n 's/^empty blobs *\([0-9]*\).*/\1/p' <<<"$out4")" 1
check "no size check without file_size" "$(sed -n 's/^short blobs *\([0-9]*\).*/\1/p' <<<"$out4")" 0

echo "== the SELECT reads file_size"
python3 -I "$ROOT/scripts/audit_store.py" --print-sql | grep -q "file_size" \
	&& ok "file_size is in the SELECT" || bad "file_size is not in the SELECT"

if [ "$fails" -ne 0 ]; then
	echo "$fails check(s) failed"
	exit 1
fi
echo "all checks passed"
