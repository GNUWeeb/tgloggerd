#!/usr/bin/env bash
#
# Health checks of a running deployment, for a cron job every few
# minutes, with alerts to a Telegram chat through the Bot API.
#
# Each check passes or fails with a one-line reason. A check that fails
# on two runs in a row raises an alert; it is repeated every
# TGL_MONITOR_REPEAT_HOURS while it lasts, and a recovery is announced.
# Once a day, at TGL_MONITOR_DIGEST_HOUR, a short "all well" (or "still
# failing") digest proves that the monitor itself runs.
#
# Checks:
#   containers  every compose service's container is running (and
#               healthy where it has a healthcheck), and none restarted
#               since the last run
#   mysql       the server answers (mysqladmin ping)
#   search      OpenSearch's cluster health is green or yellow
#   webapi      /api/health answers ok on the compose network
#   public      TGL_MONITOR_PUBLIC_URL answers 200 through the proxy
#   logging     the daemon recorded something in the last
#               TGL_MONITOR_IDLE_MINUTES
#   store       the janitor's last sweep found no blob missing and no
#               publish failed
#   disk        no watched file system is above TGL_MONITOR_DISK_PCT
#   backup      the last backup set and its snapshot are under 26 hours
#               old (when TGL_MONITOR_BACKUP_DIR is set)
#
# Settings come from env/monitor.env in the checkout (mode 600, git-
# ignored), which must hold the two secrets; the rest are optional:
#   TGL_MONITOR_BOT_TOKEN    the bot's token; the bot must be in the chat
#   TGL_MONITOR_CHAT_ID      the chat to post to
#   TGL_MONITOR_PUBLIC_URL   default https://tgd.gnuweeb.org/api/health
#   TGL_MONITOR_DISKS        file systems to watch, space separated
#   TGL_MONITOR_DISK_PCT     default 85
#   TGL_MONITOR_IDLE_MINUTES default 30
#   TGL_MONITOR_BACKUP_DIR   the backup set's directory (its current/)
#   TGL_MONITOR_SNAPSHOT_DIR where btrbk keeps the snapshots
#   TGL_MONITOR_REPEAT_HOURS default 6
#   TGL_MONITOR_DIGEST_HOUR  default 9 (local time)
#   TGL_MONITOR_STATE_DIR    default ~/.local/state/tgloggerd-monitor
#   TGL_MONITOR_SEND         "print" prints the messages instead of
#                            sending them (for testing; state is kept)
#   DOCKER_HOST              as for docker compose
#
# The token is passed to curl in a config read from stdin, never on the
# command line, and is never printed.
#
# Usage: scripts/monitor.sh [--dry-run]
#   --dry-run  run the checks and print what would be sent; no state is
#              written and nothing is sent
set -uo pipefail
umask 077

ROOT=$(cd "$(dirname "$0")/.." && pwd)
CONF=${TGL_MONITOR_CONF:-$ROOT/env/monitor.env}
DRY=0
[ "${1:-}" = --dry-run ] && DRY=1

if [ -r "$CONF" ]; then
	set -a
	# shellcheck disable=SC1090
	. "$CONF"
	set +a
elif [ "$DRY" = 0 ] && [ "${TGL_MONITOR_SEND:-}" != print ]; then
	echo "monitor: cannot read $CONF" >&2
	exit 1
fi

PUBLIC_URL=${TGL_MONITOR_PUBLIC_URL:-https://tgd.gnuweeb.org/api/health}
DISKS=${TGL_MONITOR_DISKS:-}
DISK_PCT=${TGL_MONITOR_DISK_PCT:-85}
IDLE_MIN=${TGL_MONITOR_IDLE_MINUTES:-30}
BACKUP_DIR=${TGL_MONITOR_BACKUP_DIR:-}
SNAP_DIR=${TGL_MONITOR_SNAPSHOT_DIR:-}
REPEAT_H=${TGL_MONITOR_REPEAT_HOURS:-6}
DIGEST_H=${TGL_MONITOR_DIGEST_HOUR:-9}
STATE=${TGL_MONITOR_STATE_DIR:-$HOME/.local/state/tgloggerd-monitor}
NET=${TGL_MONITOR_NETWORK:-tgloggerd_tgnet}
CURL_IMAGE=${TGL_MONITOR_CURL_IMAGE:-curlimages/curl:8.11.1}
HOST=$(hostname)
NOW=$(date +%s)

exec 9>"${TMPDIR:-/tmp}/tgloggerd-monitor.lock"
flock -n 9 || exit 0

declare -A RESULT
fail() { RESULT[$1]="$2"; }
pass() { RESULT[$1]=""; }

cd "$ROOT" || exit 1

# containers: running, healthy, not restarted since the last run.
check_containers() {
	local problems=() svc line name state health restarts prev
	local services
	services=$(docker compose config --services 2>/dev/null) || {
		fail containers "docker compose config failed"
		return
	}
	for svc in $services; do
		line=$(docker compose ps -a --format \
			'{{.Name}} {{.State}} {{.Health}}' "$svc" 2>/dev/null | head -n 1)
		if [ -z "$line" ]; then
			problems+=("$svc: no container")
			continue
		fi
		read -r name state health <<<"$line"
		if [ "$state" != running ]; then
			problems+=("$name: $state")
		elif [ -n "$health" ] && [ "$health" != healthy ] &&
			[ "$health" != starting ]; then
			problems+=("$name: $health")
		fi
		restarts=$(docker inspect -f '{{.RestartCount}}' "$name" 2>/dev/null || echo 0)
		prev=$(cat "$STATE/restarts.$name" 2>/dev/null || echo "$restarts")
		if [ "$restarts" -gt "$prev" ]; then
			problems+=("$name: restarted $((restarts - prev))x")
		fi
		[ "$DRY" = 1 ] || echo "$restarts" >"$STATE/restarts.$name"
	done
	if [ ${#problems[@]} -gt 0 ]; then
		fail containers "$(printf '%s; ' "${problems[@]}" | sed 's/; $//')"
	else
		pass containers
	fi
}

check_mysql() {
	if docker exec tgloggerd-mysql mysqladmin ping >/dev/null 2>&1; then
		pass mysql
	else
		fail mysql "mysqladmin ping failed"
	fi
}

net_get() {
	docker run --rm --network "$NET" "$CURL_IMAGE" -fsS --max-time 10 "$1" 2>/dev/null
}

check_search() {
	local status
	status=$(net_get 'http://opensearch:9200/_cluster/health' |
		jq -r .status 2>/dev/null)
	case $status in
	green | yellow) pass search ;;
	"") fail search "no answer from OpenSearch" ;;
	*) fail search "cluster health $status" ;;
	esac
}

check_webapi() {
	local s
	s=$(net_get 'http://webapi:8081/api/health' | jq -r .status 2>/dev/null)
	if [ "$s" = ok ]; then pass webapi; else fail webapi "/api/health: ${s:-no answer}"; fi
}

check_public() {
	local code
	code=$(curl -s -o /dev/null -w '%{http_code}' --max-time 20 "$PUBLIC_URL")
	if [ "$code" = 200 ]; then pass public; else fail public "$PUBLIC_URL answered $code"; fi
}

check_logging() {
	local n
	n=$(docker logs --since "${IDLE_MIN}m" tgloggerd 2>&1 |
		grep -cE 'Stored |Linked |Recorded ')
	if [ "$n" -gt 0 ]; then
		pass logging
	else
		fail logging "nothing recorded in the last ${IDLE_MIN} min"
	fi
}

check_store() {
	local line missing failed
	line=$(docker logs --since 30m tgloggerd 2>&1 | grep 'storage: sweep done' | tail -n 1)
	if [ -z "$line" ]; then
		pass store
		return
	fi
	missing=$(sed -n 's/.*blobs missing \([0-9]*\).*/\1/p' <<<"$line")
	failed=$(sed -n 's/.*failed \([0-9]*\)$/\1/p' <<<"$line")
	if [ "${missing:-0}" -gt 0 ] || [ "${failed:-0}" -gt 0 ]; then
		fail store "last sweep: blobs missing ${missing:-?}, publishes failed ${failed:-?}"
	else
		pass store
	fi
}

check_disk() {
	local problems=() fs pct
	for fs in $DISKS; do
		pct=$(df -P "$fs" 2>/dev/null | awk 'NR == 2 { sub("%", "", $5); print $5 }')
		if [ -z "$pct" ]; then
			problems+=("$fs: not mounted")
		elif [ "$pct" -ge "$DISK_PCT" ]; then
			problems+=("$fs: ${pct}% used")
		fi
	done
	if [ ${#problems[@]} -gt 0 ]; then
		fail disk "$(printf '%s; ' "${problems[@]}" | sed 's/; $//')"
	else
		pass disk
	fi
}

check_backup() {
	[ -n "$BACKUP_DIR" ] || return
	local problems=() m age snap
	m="$BACKUP_DIR/current/MANIFEST"
	if [ ! -f "$m" ]; then
		problems+=("no backup set")
	else
		age=$(((NOW - $(stat -c %Y "$m")) / 3600))
		[ "$age" -lt 26 ] || problems+=("last set ${age} h old")
	fi
	if [ -n "$SNAP_DIR" ]; then
		snap=$(find "$SNAP_DIR" -mindepth 1 -maxdepth 1 -newermt '-26 hours' 2>/dev/null | head -n 1)
		[ -n "$snap" ] || problems+=("no snapshot in 26 h")
	fi
	if [ ${#problems[@]} -gt 0 ]; then
		fail backup "$(printf '%s; ' "${problems[@]}" | sed 's/; $//')"
	else
		pass backup
	fi
}

send() {
	if [ "$DRY" = 1 ] || [ "${TGL_MONITOR_SEND:-}" = print ]; then
		printf -- '--- would send:\n%s\n' "$1"
		return 0
	fi
	: "${TGL_MONITOR_BOT_TOKEN:?}" "${TGL_MONITOR_CHAT_ID:?}"
	printf 'url = "https://api.telegram.org/bot%s/sendMessage"\n' \
		"$TGL_MONITOR_BOT_TOKEN" |
		curl -sS --max-time 20 -o /dev/null -w '%{http_code}' -K - \
			--data-urlencode "chat_id=$TGL_MONITOR_CHAT_ID" \
			--data-urlencode "text=$1" \
			--data-urlencode "disable_web_page_preview=true" |
		grep -q '^200$'
}

mkdir -p "$STATE"
check_containers
check_mysql
check_search
check_webapi
check_public
check_logging
check_store
check_disk
check_backup

alerts=() recovered=() failing=()
for c in "${!RESULT[@]}"; do
	reason=${RESULT[$c]}
	f="$STATE/$c"
	if [ -n "$reason" ]; then
		failing+=("$c: $reason")
		# streak, first failure time, last alert time
		if [ -f "$f" ]; then
			read -r streak since last <"$f"
		else
			streak=0 since=$NOW last=0
		fi
		streak=$((streak + 1))
		if [ "$streak" -ge 2 ] && { [ "$last" = 0 ] ||
			[ $((NOW - last)) -ge $((REPEAT_H * 3600)) ]; }; then
			alerts+=("$c: $reason (since $(date -d "@$since" +%H:%M))")
			last=$NOW
		fi
		[ "$DRY" = 1 ] || echo "$streak $since $last" >"$f"
	elif [ -f "$f" ]; then
		read -r streak since last <"$f"
		[ "${last:-0}" != 0 ] && recovered+=("$c")
		[ "$DRY" = 1 ] || rm -f -- "$f"
	fi
done

msg=
if [ ${#alerts[@]} -gt 0 ]; then
	msg="tgloggerd on $HOST: PROBLEM"$'\n'"$(printf -- '- %s\n' "${alerts[@]}")"
fi
if [ ${#recovered[@]} -gt 0 ]; then
	msg+="${msg:+$'\n'}tgloggerd on $HOST: recovered: ${recovered[*]}"
fi

# The daily digest, once per day after DIGEST_H.
today=$(date +%F)
if [ "$(date +%-H)" -ge "$DIGEST_H" ] &&
	[ "$(cat "$STATE/digest" 2>/dev/null)" != "$today" ]; then
	if [ ${#failing[@]} -eq 0 ]; then
		msg+="${msg:+$'\n'}tgloggerd on $HOST: daily check, all ${#RESULT[@]} checks pass"
	else
		msg+="${msg:+$'\n'}tgloggerd on $HOST: daily check, failing:"$'\n'"$(printf -- '- %s\n' "${failing[@]}")"
	fi
	[ "$DRY" = 1 ] || echo "$today" >"$STATE/digest"
fi

if [ "$DRY" = 1 ]; then
	for c in "${!RESULT[@]}"; do
		printf '%-10s %s\n' "$c" "${RESULT[$c]:-ok}"
	done
fi
if [ -n "$msg" ]; then
	send "$msg" || {
		echo "monitor: sending the alert failed" >&2
		exit 1
	}
fi
exit 0
