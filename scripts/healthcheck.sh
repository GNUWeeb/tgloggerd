#!/usr/bin/env bash
# SPDX-License-Identifier: GPL-2.0-or-later
#
# Container healthcheck of the daemon and webapi services
# (docker-compose.yml). Docker runs it inside the service's container,
# where the service's settings are in the environment; it uses only the
# image's bash and wget, and puts no secret on a command line.
#
# A healthcheck only marks the container healthy or unhealthy: nothing
# restarts or stops a container because of it. scripts/monitor.py reads
# the state and alerts.
#
#   daemon  The daemon's internal API (TG_API_LISTEN) answers. The check
#           sends no key, so the answer is the API's 401: a key would
#           have to be derived from WEB_APP_KEY on a command line. That
#           the TDLib client is logged in is scripts/monitor.py's
#           "tdlib" check. With the API off (TG_API_LISTEN empty) there
#           is nothing to ask, and the check passes.
#   webapi  GET /api/health answers 200: the service runs and both of
#           its database pools answer.
#
# Usage: scripts/healthcheck.sh <daemon|webapi>
set -u

# local_host <listen host>: the address to reach a listener bound to
# it from inside the container.
local_host() {
	case "$1" in
	"" | 0.0.0.0 | "[::]" | "::") echo 127.0.0.1 ;;
	\[*) echo "$1" ;;
	*:*) echo "[$1]" ;;
	*) echo "$1" ;;
	esac
}

case "${1:-}" in
daemon)
	listen=${TG_API_LISTEN:-}
	if [ -z "$listen" ]; then
		echo "internal API off (TG_API_LISTEN empty)"
		exit 0
	fi
	port=${listen##*:}
	host=$(local_host "${listen%:*}")
	# wget exits 6 on an authentication failure, here the API's 401;
	# 4 when nothing listens, 8 on any other error status (503 while
	# the daemon stops).
	wget -q -T 5 -t 1 -O /dev/null "http://$host:$port/v1/status"
	rc=$?
	if [ "$rc" = 6 ]; then
		echo "internal API answers"
		exit 0
	fi
	echo "internal API at $host:$port: no answer (wget exit $rc)"
	exit 1
	;;
webapi)
	port=${WEBAPI_LISTEN_PORT:-8081}
	host=$(local_host "${WEBAPI_LISTEN_ADDR:-127.0.0.1}")
	wget -q -T 10 -t 1 -O /dev/null "http://$host:$port/api/health"
	rc=$?
	if [ "$rc" = 0 ]; then
		echo "/api/health ok"
		exit 0
	fi
	echo "/api/health at $host:$port: not ok (wget exit $rc)"
	exit 1
	;;
*)
	echo "usage: $0 <daemon|webapi>" >&2
	exit 2
	;;
esac
