#!/usr/bin/env bash
# Reproducible comparison: how much an agent has to read to answer common
# questions with the official Flagsmith CLI vs flagtop.
# Tokens are estimated as bytes/4 (a common rule of thumb for JSON); bytes
# and call counts are exact.
#
# Needs: flagsmith (official CLI v2), flagtop, FLAGSMITH_API_KEY, and the
# environment SDK keys STG_KEY / PRD_KEY / DEV_KEY of the same project.
set -euo pipefail
: "${FLAGSMITH_API_KEY:?}" "${STG_KEY:?}" "${PRD_KEY:?}" "${DEV_KEY:?}"
FS=${FLAGSMITH_BIN:-flagsmith}; FT=${FLAGTOP_BIN:-flagtop}
URL=${FLAGSMITH_API_URL:-http://localhost:8000}
host=$(echo "$URL" | sed -E 's#^https?://##; s#/.*##; s/-/--/g; s/[.:]/_/g')
export "FLAGSMITH_API_KEY_${host}=$FLAGSMITH_API_KEY" FLAGSMITH_API_URL=$URL
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
q() { "$FS" flag list -e "$1" --no-input "${@:2}"; }
bytes() { cat "$@" | wc -c | tr -d ' '; }
row() { printf "| %-44s | %5s | %7s | %6s |\n" "$1" "$2" "$3" "$(( $3 / 4 ))"; }

echo "| approach | calls | bytes | ~tokens |"
echo "|---|---|---|---|"
echo "| **Task 1: what differs between Staging and Production?** | | | |"
q "$STG_KEY" --json > "$tmp/a"; q "$PRD_KEY" --json > "$tmp/b"
row "official CLI, default --json (agent diffs)" 2 "$(bytes "$tmp/a" "$tmp/b")"
q "$STG_KEY" --jq '[.[]|[.feature,.enabled,.value]]' > "$tmp/a"; q "$PRD_KEY" --jq '[.[]|[.feature,.enabled,.value]]' > "$tmp/b"
row "official CLI, hand-written --jq (agent diffs)" 2 "$(bytes "$tmp/a" "$tmp/b")"
"$FT" diff staging production --json > "$tmp/c"
row "flagtop diff --json (computed for you)" 1 "$(bytes "$tmp/c")"
"$FT" diff staging production --json --fields flag,change > "$tmp/c"
row "flagtop diff --json --fields flag,change" 1 "$(bytes "$tmp/c")"

echo "| **Task 2: which flags are safe to clean up?** | | | |"
"$FS" feature list --json --no-input > "$tmp/f"; q "$DEV_KEY" --json > "$tmp/a"; q "$STG_KEY" --json > "$tmp/b"; q "$PRD_KEY" --json > "$tmp/c"
row "official CLI: features + 3 envs (agent judges)" 4 "$(bytes "$tmp/f" "$tmp/a" "$tmp/b" "$tmp/c")"
"$FT" stale --json --fields flag,score,reasons > "$tmp/d"
row "flagtop stale --json --fields flag,score,reasons" 1 "$(bytes "$tmp/d")"

echo "| **Task 3: what is on in Production right now?** | | | |"
q "$PRD_KEY" --json > "$tmp/a"
row "official CLI, default --json" 1 "$(bytes "$tmp/a")"
q "$PRD_KEY" --jq '[.[]|{feature,enabled}]' > "$tmp/a"
row "official CLI, hand-written --jq" 1 "$(bytes "$tmp/a")"
"$FT" flags --env production --json --fields flag,on > "$tmp/b"
row "flagtop flags --env production --fields flag,on" 1 "$(bytes "$tmp/b")"
"$FT" flags -q on:production --json --fields flag > "$tmp/b"
row "flagtop flags -q on:production --fields flag" 1 "$(bytes "$tmp/b")"
