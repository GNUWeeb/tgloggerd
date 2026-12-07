#!/bin/bash
# SPDX-License-Identifier: GPL-2.0-or-later
#
# Checks, before a branch is merged, that the migrations it brings fit
# what the main branch already has (migrations/README, "Numbering"):
#
#   - every migration the branch adds, in migrations/ and in
#     web/migrations/, is numbered above the newest one on the main
#     branch. golang-migrate applies only versions above the one a
#     database records, so a lower number merged after a higher one is
#     skipped, silently, on every database already past it. A
#     retired number's marker (NNNNNN_retired, a file that does nothing)
#     is the exception: skipping it changes nothing;
#   - the branch deletes or renames no migration the main branch has: a
#     database at that version then has no file for it, which stops the
#     service that migrates it.
#
# It also reports, without failing, a change to a migration the main
# branch has: databases that applied it never see the change.
#
# The numbering within a tree (no gaps, no duplicates, one up and one
# down file per number) is checked by the Go tests
# (webapi/internal/testdb).
#
# Usage: scripts/check-migrations.sh [<main> [<branch>]]
#   <main> defaults to dev, <branch> to HEAD. Prints every problem and
#   exits non-zero if there is any; prints nothing when all is well.
#   Run from anywhere in the repository.
set -euo pipefail

base=${1:-dev}
head=${2:-HEAD}
cd "$(git rev-parse --show-toplevel)"

for r in "$base" "$head"; do
	git rev-parse --verify --quiet "$r^{commit}" >/dev/null || {
		echo "check-migrations: $r is not a commit" >&2
		exit 2
	}
done

problems=0
problem() {
	echo "check-migrations: $*"
	problems=$((problems + 1))
}

# The version of a migration file's path, without leading zeros.
version() {
	local n=${1##*/}
	n=${n%%_*}
	echo $((10#$n))
}

for dir in migrations web/migrations; do
	# The newest version on the main branch.
	newest=0
	while read -r f; do
		[[ ${f##*/} =~ ^[0-9]{6}_.*\.(up|down)\.sql$ ]] || continue
		v=$(version "$f")
		[ "$v" -gt "$newest" ] && newest=$v
	done < <(git ls-tree --name-only "$base" -- "$dir/")

	# What the branch changes since it left the main branch.
	while IFS=$'\t' read -r status path rest; do
		[[ ${path##*/} =~ ^[0-9]{6}_.*\.(up|down)\.sql$ ]] || continue
		case "$status" in
		A)
			v=$(version "$path")
			[[ ${path##*/} =~ ^[0-9]{6}_retired\.(up|down)\.sql$ ]] && continue
			[ "$v" -gt "$newest" ] ||
				problem "$path: numbered $v, not above $newest, the newest in $dir/ on $base; renumber it to $((newest + 1)) or above"
			;;
		D)
			problem "$path: deleted, but $base has it; databases at that version would have no file for it"
			;;
		R*)
			problem "$path: renamed to ${rest}; $base has it under the old name"
			;;
		M)
			echo "check-migrations: note: $path: changed, but $base has it; databases that applied it never see the change"
			;;
		esac
	done < <(git diff --name-status -M "$base...$head" -- "$dir/")
done

[ "$problems" -eq 0 ]
