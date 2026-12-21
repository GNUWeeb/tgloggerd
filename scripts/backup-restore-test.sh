#!/usr/bin/env bash
# SPDX-License-Identifier: GPL-2.0-or-later
#
# Restore drill for a set written by scripts/backup.sh: checks the
# set's sha256 sums against its MANIFEST, restores the MySQL dump into
# a throwaway MySQL container on an internal network of its own, and
# reports, per table, the row count and, for tables with an `id`
# column, the highest id with a count and an XOR of CRC32(id) up to it.
# It also checks that the secrets archive lists its files (without
# printing them) and that td.binlog is there. td.binlog is never
# started: two clients on one auth key can get the session revoked.
#
# The report goes to <work dir>/report.tsv, and the SQL that computed
# the id checks to <work dir>/idcheck.sql: run that file against the
# live database to compare (rows added after the dump have higher ids,
# so the counts up to each table's id must match unless rows were
# deleted since).
#
# Nothing of the deployment is touched. The container, its network and
# the work directory are removed on exit, unless KEEP=1.
#
# Usage: scripts/backup-restore-test.sh <set dir> [work dir]
#   <set dir>  a set: <backup dir>/current, or the same directory in a
#              snapshot
set -euo pipefail

SET=${1:?usage: $0 <set dir> [work dir]}
WORK=${2:-$(mktemp -d "${TMPDIR:-$HOME/tmp}/backup-restore.XXXXXX")}
IMAGE=${TGL_BACKUP_MYSQL_IMAGE:-mysql:9.7.4.1@sha256:c9a3824e69ce61f18b2573ec26639904bd83e772e922439523729983d0d12330}
NAME=tgl-restore-test-$$
NET=$NAME-net
PW=$(head -c 18 /dev/urandom | base64 | tr -d '/+=')

log() { printf '%s %s\n' "$(date +%Y-%m-%dT%H:%M:%S%:z)" "$*"; }
die() { log "error: $*" >&2; exit 1; }

cleanup() {
	[ "${KEEP:-0}" = 1 ] && { log "kept: container $NAME, $WORK"; return; }
	docker rm -f -v "$NAME" >/dev/null 2>&1 || true
	docker network rm "$NET" >/dev/null 2>&1 || true
	rm -rf -- "${WORK:?}"
}
mkdir -p "$WORK"
trap cleanup EXIT

[ -f "$SET/MANIFEST" ] || die "no MANIFEST in $SET"

log "checking sha256 sums"
sed -n '/^files:$/,/^sizes:$/p' "$SET/MANIFEST" | sed '1d;$d;s/^  //' |
	(cd "$SET" && sha256sum --quiet -c -) || die "sha256 mismatch"

log "checking the secrets archive and TDLib's files"
n=$(zstd -dc "$SET/secrets.tar.zst" | tar -tf - | wc -l)
[ "$n" -gt 0 ] || die "the secrets archive is empty"
log "secrets archive: $n file(s)"
[ -s "$SET/tdlib/td.binlog" ] || die "no td.binlog"
log "td.binlog: $(stat -c %s "$SET/tdlib/td.binlog") bytes"
log "starting $IMAGE as $NAME"
docker network create --internal "$NET" >/dev/null
docker run -d --name "$NAME" --network "$NET" \
	-e MYSQL_ROOT_PASSWORD="$PW" "$IMAGE" >/dev/null
sql() { docker exec -i -e MYSQL_PWD="$PW" "$NAME" mysql -uroot "$@"; }
# The image restarts once after initialising: wait until it answers
# twice, a few seconds apart.
for _ in 1 2; do
	timeout 300 bash -c "until docker exec -e MYSQL_PWD='$PW' $NAME \
		mysql -uroot -e 'SELECT 1' >/dev/null 2>&1; do sleep 3; done" ||
		die "MySQL did not start"
	sleep 10
done

log "restoring the dump"
zstd -q -dc "$SET/mysql.sql.zst" | sql || die "restoring the dump failed"
schemas=$(sed -n 's/^schemas: //p' "$SET/MANIFEST" | sed "s/[^ ][^ ]*/'&'/g; s/ /, /g")
[ -n "$schemas" ] || die "no schemas in the MANIFEST"

log "counting rows"
# One statement per table, built from information_schema.
sql -N -e "
	SELECT CONCAT('SELECT ''', t.table_schema, ''', ''', t.table_name,
		''', COUNT(*)',
		IF(c.column_name IS NULL, ', NULL, NULL, NULL',
		   CONCAT(', MAX(id), NULL, NULL')),
		' FROM \`', t.table_schema, '\`.\`', t.table_name, '\`;')
	FROM information_schema.tables t
	LEFT JOIN information_schema.columns c
	  ON c.table_schema = t.table_schema
	 AND c.table_name = t.table_name AND c.column_name = 'id'
	WHERE t.table_schema IN ($schemas) AND t.table_type = 'BASE TABLE'
	ORDER BY t.table_schema, t.table_name" >"$WORK/count.sql"
sql -N <"$WORK/count.sql" >"$WORK/counts.tsv"

# For tables with an id: count and XOR of CRC32(id) up to the highest
# id in the dump, as SQL that can run against the live database too.
awk -F'\t' '$4 != "NULL" {
	printf "SELECT '\''%s'\'', '\''%s'\'', %s, COUNT(*), " \
	       "BIT_XOR(CRC32(id)) FROM `%s`.`%s` WHERE id <= %s;\n",
	       $1, $2, $4, $1, $2, $4 }' "$WORK/counts.tsv" >"$WORK/idcheck.sql"
sql -N <"$WORK/idcheck.sql" >"$WORK/idcheck.tsv"

{
	printf 'schema\ttable\trows\tmax_id\trows_to_max_id\txor_crc32_id\n'
	awk -F'\t' 'NR == FNR { k[$1 "\t" $2] = $4 "\t" $5; next }
		{ x = ($1 "\t" $2) in k ? k[$1 "\t" $2] : "\t";
		  m = $4 == "NULL" ? "" : $4;
		  print $1 "\t" $2 "\t" $3 "\t" m "\t" x }' \
		"$WORK/idcheck.tsv" "$WORK/counts.tsv"
} >"$WORK/report.tsv"

tables=$(($(wc -l <"$WORK/report.tsv") - 1))
rows=$(awk -F'\t' 'NR > 1 { s += $3 } END { print s + 0 }' "$WORK/report.tsv")
log "restored $tables table(s), $rows row(s); report in $WORK/report.tsv"
if [ "${KEEP:-0}" != 1 ]; then
	cp -- "$WORK/report.tsv" "$WORK/idcheck.sql" "${REPORT_DIR:-.}/"
	log "copied report.tsv and idcheck.sql to ${REPORT_DIR:-.}"
fi
