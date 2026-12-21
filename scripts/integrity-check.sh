#!/usr/bin/env bash
# SPDX-License-Identifier: GPL-2.0-or-later
#
# Runs the database integrity checks (scripts/integrity-check.sql)
# against a running deployment and reports what changed since the last
# run. For a weekly cron job or scripts/monitor.py's "integrity" hook
# (TGL_MONITOR_INTEGRITY_HOURS), and by hand after a restore or after a
# migration that turns foreign_key_checks off.
#
# Each check counts violations of an invariant the code relies on and
# no constraint enforces; 0 is clean. Some counters are not 0 for rows
# written before a fix, so the report is about changes: a counter that
# moved, or a check that took over 3 times as long as last time (a plan
# that went bad as the tables grew).
#
# The checks run in a mysql client container on the compose network,
# as the account named in TGL_INTEGRITY_DB_CNF, a client option file
# ([client] user, password, host) mounted read-only and never printed.
# The account needs SELECT on the logger's schema and nothing else:
#
#   CREATE USER 'tgl_integrity'@'10.0.88.%' IDENTIFIED BY '...'
#     WITH MAX_USER_CONNECTIONS 1;
#   GRANT SELECT ON tgloggerd.* TO 'tgl_integrity'@'10.0.88.%';
#
# The whole run is one read-only transaction; every statement stops at
# max_execution_time, and the run itself at TGL_INTEGRITY_TIMEOUT.
#
# Results: <dir>/last.tsv holds the last run, one line per counter
# (time, name, value, ms of the check it belongs to); every run is also
# appended to <dir>/history.tsv. Nothing is written to the database.
#
# Settings (environment):
#   TGL_INTEGRITY_DIR        where the results go; default
#                            ~/.local/state/tgloggerd-integrity
#   TGL_INTEGRITY_DB_CNF     default env/integrity-db.cnf in the checkout
#   TGL_INTEGRITY_SCHEMA     default tgloggerd
#   TGL_INTEGRITY_NETWORK    default tgloggerd_tgnet
#   TGL_INTEGRITY_IP         an address on that network for the client
#                            container, when the account is bound to one
#   TGL_INTEGRITY_MYSQL_IMAGE default the server's image
#                            (docker-compose.yml)
#   TGL_INTEGRITY_TIMEOUT    seconds for the whole run; default 1200
#   DOCKER_HOST              as for docker compose
#
# Usage: scripts/integrity-check.sh [--no-save]
#   --no-save  compare with the last run but keep it as the baseline
#
# Exit status: 0 nothing changed (or the first run, which only records),
# 1 something changed (the report is on stdout), 2 the run failed.
set -euo pipefail
umask 077

ROOT=$(cd "$(dirname "$0")/.." && pwd)
DIR=${TGL_INTEGRITY_DIR:-$HOME/.local/state/tgloggerd-integrity}
CNF=${TGL_INTEGRITY_DB_CNF:-$ROOT/env/integrity-db.cnf}
SCHEMA=${TGL_INTEGRITY_SCHEMA:-tgloggerd}
NETWORK=${TGL_INTEGRITY_NETWORK:-tgloggerd_tgnet}
CLIENT_IP=${TGL_INTEGRITY_IP:-}
IMAGE=${TGL_INTEGRITY_MYSQL_IMAGE:-mysql:9.7.4.1@sha256:c9a3824e69ce61f18b2573ec26639904bd83e772e922439523729983d0d12330}
TIMEOUT=${TGL_INTEGRITY_TIMEOUT:-1200}
SQL=$ROOT/scripts/integrity-check.sql
SAVE=1

die() { echo "integrity-check: $*" >&2; exit 2; }

case "${1:-}" in
"") ;;
--no-save) SAVE=0 ;;
*) die "usage: $0 [--no-save]" ;;
esac

[ -r "$CNF" ] || die "cannot read $CNF"
[ -r "$SQL" ] || die "cannot read $SQL"
mkdir -p "$DIR" || die "cannot create $DIR"

ip_opt=()
[ -z "$CLIENT_IP" ] || ip_opt=(--ip "$CLIENT_IP")

# A name of its own, so a run that times out can be removed: stopping
# the docker client alone would leave the container running.
NAME="tgld-integrity-$$"
OUT="$DIR/.run.$$"
cleanup() {
	docker rm -f -v "$NAME" >/dev/null 2>&1 || true
	rm -f "${OUT:?}" "${OUT:?}.err"
}
trap cleanup EXIT

rc=0
timeout "$TIMEOUT" nice -n 10 docker run --rm -i --name "$NAME" \
	--network "$NETWORK" "${ip_opt[@]}" \
	--user "$(stat -c %u:%g "$CNF")" \
	--read-only --cap-drop ALL --security-opt no-new-privileges:true \
	-v "$CNF:/run/integrity-db.cnf:ro" "$IMAGE" \
	mysql --defaults-extra-file=/run/integrity-db.cnf \
	--batch --skip-column-names --raw --connect-timeout=10 "$SCHEMA" \
	<"$SQL" >"$OUT" 2>"$OUT.err" || rc=$?
if [ "$rc" != 0 ]; then
	msg=$(tail -n 1 "$OUT.err" 2>/dev/null) || msg=
	[ "$rc" != 124 ] || msg="timed out after ${TIMEOUT}s"
	die "the checks failed (exit $rc): ${msg:-no message}"
fi

# Name/value rows, each check's closed by "=ms"; give every counter
# its check's time.
now=$(date +%Y-%m-%dT%H:%M:%S%:z)
new=$(awk -F'\t' -v now="$now" '
	$1 == "=ms" { for (i = 0; i < n; i++) print now "\t" buf[i] "\t" $2; n = 0; next }
	NF == 2 && $2 ~ /^[0-9]+$/ { buf[n++] = $1 "\t" $2; next }
	{ bad = 1 }
	END { if (bad || n) exit 1 }' "$OUT") || die "unexpected output from the checks"
[ -n "$new" ] || die "the checks gave no result"

report=""
if [ -r "$DIR/last.tsv" ]; then
	report=$(awk -F'\t' '
		NR == FNR { v[$2] = $3; ms[$2] = $4; next }
		!($2 in v) { print $2 ": new check, " $3; next }
		$3 != v[$2] { print $2 ": " v[$2] " -> " $3 }
		# A check slower than 3 times last time and over 2 s, once
		# per check (its counters share the time).
		$4 > 2000 && $4 > 3 * ms[$2] && !seen[$4, ms[$2]]++ {
			print $2 ": its check took " $4 " ms, last time " ms[$2] " ms"
		}' "$DIR/last.tsv" - <<<"$new")
	first=0
else
	first=1
fi

if [ "$SAVE" = 1 ]; then
	printf '%s\n' "$new" >>"$DIR/history.tsv"
	printf '%s\n' "$new" >"$DIR/last.tsv.tmp"
	mv "$DIR/last.tsv.tmp" "$DIR/last.tsv"
fi

if [ "$first" = 1 ]; then
	echo "first run, recorded as the baseline:"
	awk -F'\t' '{ print $2 " = " $3 " (" $4 " ms)" }' <<<"$new"
	exit 0
fi
if [ -n "$report" ]; then
	printf '%s\n' "$report"
	exit 1
fi
exit 0
