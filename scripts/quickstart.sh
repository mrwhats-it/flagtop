#!/usr/bin/env bash
# flagtop quickstart: a local, self-hosted Flagsmith for flagtop.
#
#   ./scripts/quickstart.sh          asks before each step
#   ./scripts/quickstart.sh --yes    accepts every default (no questions)
#
# Options: --project NAME  (default "Demo Project")
#          --port N        port for Flagsmith (default 8000, or the next free one)
#          --no-demo       empty project, no demo flags
#
# It installs nothing on your machine. It checks what you have, starts
# Flagsmith in Docker if you agree, creates a local login, organisation,
# project and API key, and saves them to .flagtop.env (git-ignored).
set -euo pipefail
cd "$(dirname "$0")/.."

YES=0 PROJECT="" DEMO="" PORT=""
while [ $# -gt 0 ]; do
  case "$1" in
    -y|--yes) YES=1 ;;
    --project) PROJECT=${2:?--project needs a name}; shift ;;
    --no-demo) DEMO=no ;;
    --port) PORT=${2:?--port needs a number}; shift ;;
    -h|--help) sed -n '2,12p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "unknown option: $1 (try --help)"; exit 2 ;;
  esac
  shift
done

# port: --port, then FLAGTOP_PORT, then the one saved in .env, then 8000
if [ -z "$PORT" ]; then PORT=${FLAGTOP_PORT:-$(sed -n 's/^FLAGTOP_PORT=//p' .env 2>/dev/null | tail -1)}; fi
PORT=${PORT:-8000}
URL=${FLAGSMITH_URL:-http://localhost:$PORT}
B=$URL/api/v1
EMAIL=${ADMIN_EMAIL:-admin@flagtop.local}

if [ -t 1 ]; then
  b=$'\e[1m' dim=$'\e[2m' g=$'\e[32m' r=$'\e[31m' p=$'\e[38;5;141m' n=$'\e[0m'
else b="" dim="" g="" r="" p="" n=""; fi
ok()   { echo "  ${g}✓${n} $*"; }
bad()  { echo "  ${r}✕${n} $*"; }
note() { echo "    ${dim}$*${n}"; }
step() { echo; echo "${p}${b}$*${n}"; }

# ask "question" default(Y|N) -> status 0 means yes
ask() {
  local q=$1 def=$2 ans hint="[Y/n]"
  [ "$def" = N ] && hint="[y/N]"
  if [ "$YES" = 1 ]; then [ "$def" = Y ]; return; fi
  if [ ! -t 0 ]; then echo "  (no terminal to ask in: re-run with --yes to accept the defaults)"; exit 2; fi
  read -r -p "  ${p}?${n} $q ${dim}$hint${n} " ans || true
  ans=${ans:-$def}
  case "$ans" in [Yy]*) return 0 ;; *) return 1 ;; esac
}
port_busy() { (exec 3<>"/dev/tcp/127.0.0.1/$1") 2>/dev/null; }
# askval "question" default -> prints the answer
askval() {
  local q=$1 def=$2 ans
  if [ "$YES" = 1 ] || [ ! -t 0 ]; then echo "$def"; return; fi
  read -r -p "  ${p}?${n} $q ${dim}[$def]${n} " ans || true
  echo "${ans:-$def}"
}
json() { python3 -c "import json,sys; d=json.load(sys.stdin); print($1)"; }

echo "${b}flagtop quickstart${n} ${dim}local Flagsmith for flagtop. Nothing is installed on your machine.${n}"

# ---------------------------------------------------------------- 1. check
step "1. Checking what you have"
missing=0
if command -v docker >/dev/null; then
  if docker info >/dev/null 2>&1; then
    ok "docker $(docker version --format '{{.Server.Version}}' 2>/dev/null)"
    if docker compose version >/dev/null 2>&1; then ok "docker compose"; else bad "docker compose plugin missing"; note "install it: https://docs.docker.com/compose/install/"; missing=1; fi
  else
    bad "docker is installed but this user can't use it"
    note "Linux: sudo usermod -aG docker \$USER, then log out and in again. macOS/Windows: start Docker Desktop."
    missing=1
  fi
else
  bad "docker not found"; note "install Docker: https://docs.docker.com/get-docker/  (or skip Docker: flagtop --demo)"; missing=1
fi
for t in curl python3; do
  if command -v $t >/dev/null; then ok "$t"; else bad "$t not found"; note "install $t with your package manager"; missing=1; fi
done
FT=${FLAGTOP_BIN:-}
if [ -z "$FT" ] && command -v flagtop >/dev/null; then FT=flagtop; fi
if [ -n "$FT" ]; then ok "flagtop ($FT)"
elif command -v go >/dev/null; then ok "go $(go env GOVERSION) (will build flagtop)"
else bad "neither flagtop nor Go found"; note "install Go 1.26+: https://go.dev/dl/  then: go install github.com/mrwhats-it/flagtop@latest"; missing=1; fi

RUNNING=0
if command -v curl >/dev/null; then
  if curl -sf -o /dev/null --max-time 3 "$URL/health/liveness/"; then
    RUNNING=1; ok "Flagsmith is already running on $URL"
  elif port_busy "$PORT"; then
    free=""
    for c in $(seq $((PORT + 1)) $((PORT + 100))); do port_busy "$c" || { free=$c; break; }; done
    bad "port $PORT is used by another program"
    if [ -n "$free" ] && [ -z "${FLAGSMITH_URL:-}" ] && ask "Use port $free for Flagsmith instead?" Y; then
      PORT=$free URL=http://localhost:$free B=http://localhost:$free/api/v1
      ok "Flagsmith will use port $PORT"
    else
      note "free that port, or pick one: ./scripts/quickstart.sh --port 9000"; missing=1
    fi
  else
    ok "port ${URL##*:} is free"
  fi
fi
if [ "$missing" = 1 ]; then
  echo; echo "Fix the ${r}✕${n} items above and run this again. To try flagtop without any of this: ${b}flagtop --demo${n}"
  exit 1
fi

# ---------------------------------------------------------------- 2. start
if [ "$RUNNING" = 0 ]; then
  step "2. Start Flagsmith"
  note "Runs 2 containers: Postgres + Flagsmith (see docker-compose.yml)."
  note "First time: about 900 MB download, 1-3 min to set up. Uses about 1.3 GB RAM. Stop later: docker compose stop"
  if ! ask "Start Flagsmith in Docker now?" Y; then
    echo; echo "OK, nothing started. To use your own Flagsmith instead, run ${b}flagtop${n} and enter its URL and API key."
    exit 0
  fi
  # remember the port: docker compose reads .env by itself next time
  if [ "$PORT" != 8000 ] || grep -q '^FLAGTOP_PORT=' .env 2>/dev/null; then
    { grep -v '^FLAGTOP_PORT=' .env 2>/dev/null || true; echo "FLAGTOP_PORT=$PORT"; } > .env.tmp && mv .env.tmp .env
    note "port $PORT saved in .env (docker compose reads it)"
  fi
  FLAGTOP_PORT=$PORT docker compose up -d
  printf "  waiting for Flagsmith"
  for _ in $(seq 1 150); do
    curl -sf -o /dev/null "$URL/health/liveness/" && break
    printf "."; sleep 2
  done
  echo
  curl -sf -o /dev/null "$URL/health/liveness/" || { bad "Flagsmith did not start"; note "see: docker compose logs flagsmith"; exit 1; }
  ok "Flagsmith is running on $URL"
else
  step "2. Start Flagsmith"
  ok "already running, nothing to start"
fi

# ---------------------------------------------------------------- 3. account
step "3. Account and API key"
if [ -f .flagtop.env ] && grep -q FLAGSMITH_API_KEY .flagtop.env && ask "Use the account saved in .flagtop.env?" Y; then
  # shellcheck disable=SC1091
  source .flagtop.env
  curl -sf -o /dev/null "$B/projects/" -H "Authorization: Api-Key $FLAGSMITH_API_KEY" ||
    { bad "the key in .flagtop.env is not valid on this server"; note "delete .flagtop.env and run again"; exit 1; }
  ok "using the saved account"
else
  EMAIL=$(askval "Email for the local Flagsmith login" "$EMAIL")
  PW=${ADMIN_PASSWORD:-$(head -c 18 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 20)Aa1!}
  curl -sf -X POST "$B/auth/users/" -H 'Content-Type: application/json' \
    -d "{\"email\":\"$EMAIL\",\"password\":\"$PW\",\"re_password\":\"$PW\",\"first_name\":\"Admin\",\"last_name\":\"Local\"}" >/dev/null ||
    { bad "could not create $EMAIL (it may already exist)"; note "use another email, or set ADMIN_EMAIL and ADMIN_PASSWORD"; exit 1; }
  TOK=$(curl -sf -X POST "$B/auth/login/" -H 'Content-Type: application/json' \
    -d "{\"email\":\"$EMAIL\",\"password\":\"$PW\"}" | json 'd["key"]')
  H="Authorization: Token $TOK"
  ORG=$(curl -sf -X POST "$B/organisations/" -H "$H" -H 'Content-Type: application/json' -d '{"name":"Local Org"}' | json 'd["id"]')
  KEY=$(curl -sf -X POST "$B/organisations/$ORG/master-api-keys/" -H "$H" -H 'Content-Type: application/json' \
    -d '{"name":"flagtop","is_admin":true}' | json 'd["key"]')
  FLAGSMITH_API_KEY=$KEY
  umask 077
  cat > .flagtop.env <<ENV
export FLAGSMITH_API_URL=$URL
export FLAGSMITH_API_KEY=$KEY
export FLAGSMITH_PROJECT="Demo Project"
# web UI login: $EMAIL / $PW
ENV
  ok "created login $EMAIL, an organisation and an API key (saved to .flagtop.env)"
fi
export FLAGSMITH_API_URL=$URL FLAGSMITH_API_KEY

# ---------------------------------------------------------------- 4. project
step "4. Project"
PROJECT=${PROJECT:-$(askval "Project name" "${FLAGSMITH_PROJECT:-Demo Project}")}
AK="Authorization: Api-Key $FLAGSMITH_API_KEY"
exists=$(curl -sf "$B/projects/" -H "$AK" | PROJECT="$PROJECT" python3 -c "import json,os,sys; d=json.load(sys.stdin); ps=d if isinstance(d,list) else d['results']; print(any(p['name']==os.environ['PROJECT'] for p in ps))")
if [ "$exists" = True ]; then
  ok "project \"$PROJECT\" already exists"
else
  ORG=$(curl -sf "$B/organisations/" -H "$AK" | json 'd["results"][0]["id"]')
  code=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$B/projects/" -H "$AK" -H 'Content-Type: application/json' \
    -d "$(PROJECT="$PROJECT" ORG="$ORG" python3 -c 'import json,os; print(json.dumps({"name": os.environ["PROJECT"], "organisation": int(os.environ["ORG"])}))')")
  if [ "$code" = 201 ]; then
    ok "created project \"$PROJECT\""
  else
    # e.g. the free plan allows one project per organisation
    other=$(curl -sf "$B/projects/" -H "$AK" | json '(d if isinstance(d,list) else d["results"])[0]["name"] if (d if isinstance(d,list) else d["results"]) else ""')
    if [ -n "$other" ]; then
      bad "Flagsmith refused a new project (HTTP $code). This organisation already has \"$other\";"
      note "the free plan seems to allow one project per organisation. Using \"$other\" instead."
      PROJECT=$other
    else
      bad "Flagsmith refused to create the project (HTTP $code)"; exit 1
    fi
  fi
fi
PID=$(curl -sf "$B/projects/" -H "$AK" | PROJECT="$PROJECT" python3 -c "import json,os,sys; d=json.load(sys.stdin); ps=d if isinstance(d,list) else d['results']; print([p['id'] for p in ps if p['name']==os.environ['PROJECT']][0])")
have=$(curl -sf "$B/environments/?project=$PID" -H "$AK" | json 'len(d if isinstance(d,list) else d["results"])')
if [ "$have" = 0 ]; then
  for e in Development Staging Production; do
    curl -sf -X POST "$B/environments/" -H "$AK" -H 'Content-Type: application/json' -d "{\"name\":\"$e\",\"project\":$PID}" >/dev/null
  done
  ok "created environments Development, Staging, Production"
else
  ok "$have environment(s) already set up"
fi
export FLAGSMITH_PROJECT=$PROJECT
PROJECT="$PROJECT" python3 -c '
import os, re
p = ".flagtop.env"; s = open(p).read()
s = re.sub(r"export FLAGSMITH_PROJECT=.*", "export FLAGSMITH_PROJECT=\"%s\"" % os.environ["PROJECT"].replace("\"", ""), s)
open(p, "w").write(s)'

# ---------------------------------------------------------------- 5. demo flags
step "5. Demo flags"
note "30 example flags (dark_mode, new_checkout_flow, …) in Development, Staging and Production."
note "Without them the project starts empty and you add your own flags in Flagsmith."
if [ "$DEMO" != no ] && ask "Add the demo flags?" Y; then
  if [ -z "$FT" ]; then
    echo "  building flagtop…"; go build -o ./bin/flagtop . && FT=./bin/flagtop
  fi
  note "self-hosted Flagsmith takes about 1 s per change: about 70 s"
  "$FT" seed
  note "Fresh flags are 0 days old, so the Stale screen would be empty."
  if ask "Make the demo flags look months old? (changes dates in this local demo database only)" Y; then
    ./scripts/backdate-demo.sh >/dev/null && ok "dates moved back"
  fi
else
  ok "no demo flags: the project is empty"
fi

# ---------------------------------------------------------------- 6. sample shop
step "6. Sample shop"
note "A small web shop (examples/shop) that reads 11 of the demo flags from this Flagsmith."
note "Flip a flag in flagtop and the page changes within a few seconds. Uses a 20 MB nginx image."
SHOP=0
if ask "Start the sample shop on port ${SHOP_PORT:-3000}?" Y; then
  if [ -z "$FT" ]; then go build -o ./bin/flagtop . && FT=./bin/flagtop; fi
  FLAGTOP_BIN=$FT ./scripts/shop.sh >/dev/null && SHOP=1 && ok "shop running on http://127.0.0.1:${SHOP_PORT:-3000}"
else
  ok "skipped (start it later with ./scripts/shop.sh)"
fi

# ---------------------------------------------------------------- done
if [ -z "$FT" ]; then go build -o ./bin/flagtop . && FT=./bin/flagtop; fi
step "Done"
echo "  Web UI:  $URL   ${dim}(login: last line of .flagtop.env)${n}"
[ "$SHOP" = 1 ] && echo "  Shop:    http://127.0.0.1:${SHOP_PORT:-3000}   ${dim}(code search: $FT --code examples/shop)${n}"
echo "  Start:   ${b}$FT${n}   ${dim}(it offers to use .flagtop.env)${n}"
echo "  Claude Code / Codex:  $FT skill install"
echo "  Stop Flagsmith later: docker compose stop"
