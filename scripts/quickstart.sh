#!/usr/bin/env bash
# One command from zero to a self-hosted Flagsmith with demo flags:
#   ./scripts/quickstart.sh
# Starts Flagsmith (Postgres + 1 app container), creates a local admin,
# organisation, project and API key, seeds demo flags and writes .flagtop.env.
# Then:  source .flagtop.env && flagtop
set -euo pipefail
cd "$(dirname "$0")/.."
URL=${FLAGSMITH_URL:-http://localhost:8000}
B=$URL/api/v1
EMAIL=${ADMIN_EMAIL:-admin@flagtop.local}
PW=${ADMIN_PASSWORD:-$(head -c 18 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 20)Aa1!}
json() { python3 -c "import json,sys; print(json.load(sys.stdin)$1)"; }

echo "› starting Flagsmith (docker compose up -d)…"
docker compose up -d >/dev/null
printf "› waiting for the API"
for _ in $(seq 1 120); do
  curl -sf -o /dev/null "$URL/health/liveness/" && break
  printf "."; sleep 2
done
echo

if [ -f .flagtop.env ] && grep -q FLAGSMITH_API_KEY .flagtop.env; then
  echo "› .flagtop.env already exists, reusing it"
  # shellcheck disable=SC1091
  source .flagtop.env
else
  echo "› creating admin user, organisation, project and API key"
  curl -sf -X POST "$B/auth/users/" -H 'Content-Type: application/json' \
    -d "{\"email\":\"$EMAIL\",\"password\":\"$PW\",\"re_password\":\"$PW\",\"first_name\":\"Admin\",\"last_name\":\"Local\"}" >/dev/null ||
    { echo "  could not create $EMAIL (already exists?). Set ADMIN_EMAIL/ADMIN_PASSWORD or delete .flagtop.env"; exit 1; }
  TOK=$(curl -sf -X POST "$B/auth/login/" -H 'Content-Type: application/json' \
    -d "{\"email\":\"$EMAIL\",\"password\":\"$PW\"}" | json '["key"]')
  H="Authorization: Token $TOK"
  ORG=$(curl -sf -X POST "$B/organisations/" -H "$H" -H 'Content-Type: application/json' -d '{"name":"Demo Org"}' | json '["id"]')
  curl -sf -X POST "$B/projects/" -H "$H" -H 'Content-Type: application/json' -d "{\"name\":\"Demo Project\",\"organisation\":$ORG}" >/dev/null
  KEY=$(curl -sf -X POST "$B/organisations/$ORG/master-api-keys/" -H "$H" -H 'Content-Type: application/json' \
    -d '{"name":"flagtop","is_admin":true}' | json '["key"]')
  umask 077
  cat > .flagtop.env <<ENV
export FLAGSMITH_API_URL=$URL
export FLAGSMITH_API_KEY=$KEY
export FLAGSMITH_PROJECT="Demo Project"
# web UI login: $EMAIL / $PW
ENV
  # shellcheck disable=SC1091
  source .flagtop.env
fi

FT=${FLAGTOP_BIN:-}
if [ -z "$FT" ]; then
  if command -v flagtop >/dev/null; then FT=flagtop; else
    echo "› building flagtop"; go build -o ./bin/flagtop . && FT=./bin/flagtop; fi
fi
echo "› seeding demo flags (self-hosted writes take ~1s each)…"
"$FT" seed
./scripts/backdate-demo.sh
echo
echo "Done. Web UI: $URL   (login in .flagtop.env)"
echo "Run:  source .flagtop.env && $FT"
echo "Let Claude Code / Codex use it:  $FT skill install"
