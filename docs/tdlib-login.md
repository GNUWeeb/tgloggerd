<!-- SPDX-License-Identifier: GPL-2.0-or-later -->

# Logging in again when TDLib lost its session

The daemon logs Telegram through one TDLib session. While that session
is not logged in, nothing is logged, and the daemon cannot log in by
itself: someone with the account's phone, and its two-step
verification password, has to answer its prompts.

## The alert

`scripts/monitor.py` asks the daemon's `GET /v1/status`
([internal-api.md](internal-api.md)) every run and alerts after two
runs in a row in which `tdlib` is not `ready`:

    tdlib: TDLib client waiting since 2026-12-01 04:10 (not logged in,
    or not connected yet): nothing is logged; see docs/tdlib-login.md

- `waiting`: the client is not authorized. Either it cannot reach
  Telegram (check the host's network; it carries on by itself once it
  can), or the session is gone and the daemon waits at a login prompt.
- `closing`: the client logged out or closed. This happens when the
  session was terminated, for example from another device's list of
  active sessions: TDLib then deletes its session files, and the
  daemon stops logging. If the state stays `closing`, restart the
  service (`docker compose restart tgloggerd`); it then waits at the
  login prompt (`waiting`).
- No answer from `/v1/status`: the daemon is not running, is still
  building or migrating at start, or its internal API is off. See the
  containers check and `docker logs tgloggerd`.

Which one it is shows in the daemon's log; a prompt is its last line:

    docker logs --tail 20 tgloggerd

    Enter phone number:

The prompts are `Enter phone number:`, `Enter authentication code:`,
`Enter password:` (two-step verification), and `Enter first name:` /
`Enter last name:` for an account that does not exist yet. Waiting
without any prompt is a login step the daemon does not handle yet (an
email address or an email code, a confirmation from another device);
it cannot be answered here, and needs a change to the daemon's login
handler.

## Logging in

The service keeps a terminal for exactly this (`stdin_open` and `tty`
in `docker-compose.yml`). Attach to the running service and answer
the prompt it waits at:

    docker attach tgloggerd

The prompt was printed before you attached, so the screen may stay
empty: type the answer (the phone number in international format,
`+62...`) and press Enter. The next prompt appears. Answer the code
Telegram sends to the account's other sessions or by SMS, then the
two-step verification password if one is set. Detach with
**Ctrl-P Ctrl-Q**; Ctrl-C would stop the daemon.

Within a few seconds the log shows the daemon working again, and the
next monitor run reports `recovered: tdlib`. Messages missed during the
outage come back only in part: the daemon catches up recent chats
after it logs in, and older gaps fill in as readers open those chats
in the web.

Do not run `docker compose run --rm tgloggerd` while the service is
running: TDLib's files are locked by the running daemon and the
service's network address is taken. That command (README) is for the
first login, before the service was ever started. To use it anyway,
`docker compose stop tgloggerd` first, log in, leave it with Ctrl-C,
and `docker compose up -d tgloggerd`.

### When it goes wrong

- A mistyped answer prints `Authentication error: ...` and the prompt
  is not shown again. Restart the service and attach again:
  `docker compose restart tgloggerd`, then `docker attach tgloggerd`.
- After several failed attempts Telegram makes the account wait
  before the next one; the error says how long.
- The new login appears in the account's list of active sessions. Do
  not terminate the old entry of this logger there while it still
  works; terminating the current one logs the daemon out again.

## Restoring a session instead

A backup of `td.binlog` from before the loss holds the session itself
(docs/backup.md). It helps only when the files were lost or damaged
and the session was not terminated: a terminated session is dead on
Telegram's side, and no copy brings it back. To restore one, follow
"Restoring" in [backup.md](backup.md), steps 1 and 4: stop the daemon,
put `td.binlog` back into `<TG_TDLIB_DB_DIR>/tdlib` (mode 600, owned
by the daemon's user), start it. Never start a restored `td.binlog`
while the same session runs anywhere else.

If `td.binlog` was deleted while the daemon still runs, do not restart
it: the running process still has the file open. Copy it back from
`/proc/<pid>/fd/` of the daemon process first (as root on the host,
`ls -l /proc/<pid>/fd | grep td.binlog`).
