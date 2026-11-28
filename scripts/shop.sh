#!/usr/bin/env bash
# Start the sample shop (http://127.0.0.1:3000) for the current flagtop project.
#   ./scripts/shop.sh           write examples/shop/config.js, start the shop
#   ./scripts/shop.sh --stop    stop it
# It uses the project from .flagtop.env / FLAGSMITH_PROJECT / flagtop's settings.
set -euo pipefail
cd "$(dirname "$0")/.."
PORT=${SHOP_PORT:-3000}
if [ "${1:-}" = "--stop" ]; then docker compose --profile shop stop shop; exit 0; fi
if [ -f .flagtop.env ] && [ -z "${FLAGSMITH_API_KEY:-}" ]; then set -a; . ./.flagtop.env; set +a; fi
FT=${FLAGTOP_BIN:-$(command -v flagtop || echo ./bin/flagtop)}
[ -x "$FT" ] || command -v "$FT" >/dev/null || { go build -o ./bin/flagtop . && FT=./bin/flagtop; }
"$FT" shop-config
SHOP_PORT=$PORT docker compose --profile shop up -d shop
echo "shop: http://127.0.0.1:$PORT   (flip a flag in flagtop; the page updates within a few seconds)"
echo "      flags used in its code: flagtop refs --code examples/shop"
