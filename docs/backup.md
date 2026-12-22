<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

# Backups

`scripts/backup.sh` writes one backup set a day for a running
deployment, and `scripts/backup-restore-test.sh` restores a set into a
throwaway MySQL to check it.

## What a set holds

| Path in the set           | What                                       |
|---------------------------|--------------------------------------------|
| `MANIFEST`                | start and end time, checkout, sha256 sums  |
| `mysql.sql.zst`           | `mysqldump --single-transaction`, all schemas |
| `tdlib/td.binlog`         | TDLib's session: auth keys, update state   |
| `secrets.tar.zst`         | `.env` and the files in `env/`             |

Left out on purpose:

- The blob store. Files of messages that still exist can be fetched
  from Telegram again; files of deleted messages are lost with the disk.
- OpenSearch. Its indices are rebuilt from MySQL (see Restoring).
- TDLib's `db.sqlite`. It is a cache of chats and messages; TDLib
  builds a fresh one from Telegram when it is missing.

`td.binlog` and the env files are credentials. Keep the set readable by
its owner only, and encrypt it before it leaves the host.

## Setup

1. A btrfs subvolume for the sets, and a directory for its snapshots
   on the same file system, e.g. `@dumps` and `.snapshots` at the top
   of a backup volume.
2. A dump account with `SELECT, SHOW VIEW, TRIGGER, EVENT` on the
   schemas and the global `FLUSH_TABLES`, bound to one address on the
   compose network, and its client option file, mode 600:

   ```ini
   [client]
   user=backup
   password=...
   host=mysql
   ```

3. A btrbk configuration for the snapshots, kept inside the subvolume
   so every snapshot also holds it:

   ```
   timestamp_format        long
   snapshot_preserve_min   2d
   snapshot_preserve       3d 2w 3m 1y
   volume /srv/backup
     snapshot_dir .snapshots
     subvolume @dumps
   ```

4. A daily root cron job (btrbk needs root):

   ```
   TGL_BACKUP_DIR=/srv/backup/@dumps \
   TGL_BACKUP_BTRBK_CONF=/srv/backup/@dumps/btrbk.conf \
   TGL_BACKUP_IP=<the account's address> \
   DOCKER_HOST=<as for docker compose> \
   /path/to/checkout/scripts/backup.sh
   ```

   `scripts/backup.sh` lists every setting in its header. It exits
   non-zero, and leaves the last complete set in place, when any part
   fails; cron mails its output.

## Checking a set

```
scripts/backup-restore-test.sh /srv/backup/@dumps/current
```

It checks the sha256 sums, restores the dump into a throwaway MySQL
on an internal network, and writes `report.tsv` (rows per table, and
for tables with an `id`: the highest id, the count and an XOR of
CRC32(id) up to it) and `idcheck.sql`. Run `idcheck.sql` against the
live database to compare: rows added since the dump have higher ids, so
the counts and checksums up to each table's highest id must match
unless rows were deleted since. Tables keyed by Telegram's own ids
(users, groups, polls, communities) are the exception: a new row can
take an id below the highest one, so there the live count may only be
higher. A snapshot holds the set under the
same name: `.snapshots/@dumps.<timestamp>/current`.

## Restoring

1. Stop the stack. Never start a restored `td.binlog` while the
   original session still runs somewhere: two clients on one auth key
   can get the session revoked.
2. Unpack `secrets.tar.zst` into the checkout (`.env`, `env/`).
3. Start MySQL alone on an empty data directory; the image and
   `docker/mysql/init` create the accounts from the env files. Load
   the dump into it as root:

   ```
   zstd -dc mysql.sql.zst | docker compose exec -T mysql mysql -uroot -p
   ```

   The dump carries the server's GTID set, so load it into a fresh
   server only.
4. Put `td.binlog` alone into TDLib's database directory
   (`<TG_TDLIB_DB_DIR>/tdlib`), owned by the daemon's user, mode 600.
5. If the search engine is used (compose profile `search`), give it an
   empty data directory: `TG_OPENSEARCH_DATA_DIR`, by default
   `data/opensearch`, created and owned by uid 1000 as in
   `webapi/README`, "Running the engine". Empty it if it survived the
   loss: its index matches the lost database, not the dump.
6. Start the stack. The daemon applies any newer migrations and TDLib
   rebuilds its cache from Telegram. webapi creates the search indices
   in the empty engine and backfills them from MySQL; searches use
   MySQL until each backfill has finished (`webapi/README`, "Search
   engine"). An engine that kept an index from after the dump is
   detected by the index being ahead of the tables, and rebuilt the
   same way.
