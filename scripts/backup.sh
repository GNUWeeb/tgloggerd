#!/usr/bin/env bash
# SPDX-License-Identifier: GPL-2.0-or-later
#
# Daily backup of a running deployment, for a cron job: dumps the
# MySQL schemas, copies TDLib's session and the secret env files into
# one set, and then lets btrbk snapshot the directory that holds it.
#
# The set is written to <backup dir>/.incoming and only replaces
# <backup dir>/current once every part of it is complete and checked,
# so a snapshot never holds a half-written set:
#
#   current/MANIFEST              what is in the set, with sha256 sums
#   current/mysql.sql.zst       mysqldump --single-transaction of all
#                                 the schemas, one consistent snapshot
#   current/tdlib/td.binlog       TDLib's session
#   current/secrets.tar.zst       .env and the files in env/
#
# The blob store is not included: stored files of live messages can be
# fetched from Telegram again. OpenSearch is not included either: its
# index is rebuilt from MySQL. Nor is TDLib's db.sqlite: td.binlog holds
# the session (auth keys, update state), and TDLib builds a fresh
# db.sqlite from Telegram when it is missing. td.binlog and the env
# files are credentials: keep the set private, and encrypt it before
# it leaves the host. Never start a restored td.binlog while the
# original session runs: two clients on one auth key can get the
# session revoked.
#
# The dump runs in a mysql client container on the compose network, as
# the account named in TGL_BACKUP_DB_CNF, a client option file
# ([client] user, password, host). The account needs SELECT, SHOW
# VIEW, TRIGGER and EVENT on the schemas, plus FLUSH_TABLES: with GTIDs
# on, mysqldump flushes the tables before its consistent snapshot. The
# file is mounted read-only into the container and never printed.
#
# Settings (environment):
#   TGL_BACKUP_CHECKOUT    the deployment's checkout; default the one
#                          holding this script
#   TGL_BACKUP_DIR         where the set goes; required. Put it on a
#                          btrfs subvolume to snapshot it.
#   TGL_BACKUP_BTRBK_CONF  btrbk configuration to run once the set is
#                          in place (needs root); unset skips btrbk.
#   TGL_BACKUP_DB_CNF      default env/backup-db.cnf in the checkout
#   TGL_BACKUP_SCHEMAS     default "tgloggerd tgloggerd_web"
#   TGL_BACKUP_NETWORK     default tgloggerd_tgnet
#   TGL_BACKUP_IP          an address on that network for the client
#                          container, when the account is bound to one
#   TGL_BACKUP_MYSQL_IMAGE default the server's image (docker-compose.yml)
#   DOCKER_HOST            as for docker compose
#
# TDLib's database directory is <TG_TDLIB_DB_DIR>/tdlib, with
# TG_TDLIB_DB_DIR read from .env as docker-compose.yml does (default
# data/users).
#
# Run as root when btrbk runs: the set's files then take the owner of
# TGL_BACKUP_DIR. Exits non-zero, leaving current/ as it was, when any
# part fails.
#
# Usage: TGL_BACKUP_DIR=/srv/backup/@dumps scripts/backup.sh
set -euo pipefail
umask 077

ROOT=${TGL_BACKUP_CHECKOUT:-$(cd "$(dirname "$0")/.." && pwd)}
DEST=${TGL_BACKUP_DIR:?set TGL_BACKUP_DIR to the backup directory}
CNF=${TGL_BACKUP_DB_CNF:-$ROOT/env/backup-db.cnf}
SCHEMAS=${TGL_BACKUP_SCHEMAS:-tgloggerd tgloggerd_web}
NETWORK=${TGL_BACKUP_NETWORK:-tgloggerd_tgnet}
IMAGE=${TGL_BACKUP_MYSQL_IMAGE:-mysql:9.7.4.1@sha256:c9a3824e69ce61f18b2573ec26639904bd83e772e922439523729983d0d12330}
BTRBK_CONF=${TGL_BACKUP_BTRBK_CONF:-}
CLIENT_IP=${TGL_BACKUP_IP:-}

log() { printf '%s %s\n' "$(date +%Y-%m-%dT%H:%M:%S%:z)" "$*"; }
die() { log "error: $*" >&2; exit 1; }

[ -d "$DEST" ] || die "no directory $DEST"
[ -r "$CNF" ] || die "cannot read $CNF"
if [ -n "$BTRBK_CONF" ]; then
	[ "$(id -u)" = 0 ] || die "btrbk needs root"
	[ -r "$BTRBK_CONF" ] || die "cannot read $BTRBK_CONF"
fi

# TG_TDLIB_DB_DIR as compose reads it: relative to the checkout.
tdlib_db_dir=$(sed -n 's/^TG_TDLIB_DB_DIR=//p' "$ROOT/.env" 2>/dev/null |
	tail -n 1)
tdlib_db_dir=${tdlib_db_dir:-./data/users}
case $tdlib_db_dir in
/*) ;;
*) tdlib_db_dir=$ROOT/$tdlib_db_dir ;;
esac
TDLIB=$tdlib_db_dir/tdlib
[ -f "$TDLIB/td.binlog" ] || die "no td.binlog in $TDLIB"

exec 9>"$DEST/.lock"
flock -n 9 || die "another backup is running in $DEST"

INC=$DEST/.incoming
rm -rf -- "${INC:?}"
mkdir -p "$INC/tdlib"
trap 'rm -rf -- "${INC:?}"' EXIT

started=$(date +%Y-%m-%dT%H:%M:%S%:z)
log "backup to $DEST started"

# mysqldump in a client container; the option file is mounted, and the
# container runs as the file's owner so a mode 600 file can be read.
cnf_owner=$(stat -c %u:%g "$CNF")
ip_opt=()
[ -n "$CLIENT_IP" ] && ip_opt=(--ip "$CLIENT_IP")
out=$INC/mysql.sql.zst
log "dumping $SCHEMAS"
# One run for all schemas: one snapshot, and one GTID set that a fresh
# server takes once (per-schema dumps would each try to set it). The
# warning that the dump holds the whole server's GTID set is expected.
# shellcheck disable=SC2086 # the schemas are a word list
nice -n 10 docker run --rm --network "$NETWORK" "${ip_opt[@]}" \
	--user "$cnf_owner" \
	-v "$CNF:/run/backup-db.cnf:ro" "$IMAGE" \
	mysqldump --defaults-extra-file=/run/backup-db.cnf \
	--single-transaction --quick --routines --events --triggers \
	--skip-masking-policies --no-tablespaces --hex-blob \
	--default-character-set=utf8mb4 --databases $SCHEMAS \
	2> >(grep -v 'A partial dump from a server that has GTIDs' >&2) |
	nice -n 10 zstd -q -T2 -10 -o "$out"
# mysqldump ends a complete dump with this comment.
zstd -dc "$out" | tail -n 1 | grep -q '^-- Dump completed' ||
	die "the dump is incomplete"

# TDLib's session. td.binlog only grows by appending, so a copy is a
# clean prefix of it, and TDLib drops an incomplete last event when it
# loads one. Where the file system can, a clone next to it is taken
# first, a point-in-time copy made at once.
log "copying TDLib's session"
snap=$TDLIB/.td.binlog.backup
rm -f -- "$snap"
if cp --reflink=always -- "$TDLIB/td.binlog" "$snap" 2>/dev/null; then
	cp -- "$snap" "$INC/tdlib/td.binlog"
	rm -f -- "$snap"
else
	cp -- "$TDLIB/td.binlog" "$INC/tdlib/td.binlog"
fi

# The secrets: .env and every env file but the examples.
log "copying the env files"
(cd "$ROOT" && find .env env -maxdepth 1 -type f \
	! -name '*.example' ! -name README -print0 |
	sort -z | tar --null -T - -cf -) |
	zstd -q -o "$INC/secrets.tar.zst"

{
	echo "started: $started"
	echo "finished: $(date +%Y-%m-%dT%H:%M:%S%:z)"
	echo "host: $(hostname)"
	echo "checkout: $(git -C "$ROOT" rev-parse HEAD 2>/dev/null || echo ?)"
	echo "mysql image: $IMAGE"
	echo "schemas: $SCHEMAS"
	echo "tdlib: $TDLIB"
	echo "files:"
	(cd "$INC" && find . -type f ! -name MANIFEST -printf '%P\n' |
		sort | xargs -d '\n' sha256sum | sed 's/^/  /')
	echo "sizes:"
	(cd "$INC" && find . -type f ! -name MANIFEST -printf '  %s %P\n' |
		sort -k2)
} >"$INC/MANIFEST"

if [ "$(id -u)" = 0 ]; then
	chown -R --reference="$DEST" -- "$INC"
fi
chmod -R go-rwx -- "$INC"

# Swap the complete set in; the old one is in the last snapshot.
rm -rf -- "${DEST:?}/.previous"
if [ -d "$DEST/current" ]; then
	mv -- "$DEST/current" "$DEST/.previous"
fi
mv -- "$INC" "$DEST/current"
trap - EXIT
rm -rf -- "${DEST:?}/.previous"
sync -f "$DEST/current/MANIFEST"
log "set complete: $(du -sh "$DEST/current" | cut -f1)"

if [ -n "$BTRBK_CONF" ]; then
	log "running btrbk"
	btrbk -q -c "$BTRBK_CONF" run
	log "btrbk done"
fi
