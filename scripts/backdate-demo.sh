#!/usr/bin/env bash
# DEMO ONLY: make a freshly seeded local Flagsmith look like a months-old
# project, so `flagtop stale` has realistic data. Never run against real data.
set -euo pipefail
cd "$(dirname "$0")/.."
docker compose exec -T postgres psql -U postgres -d flagsmith -v ON_ERROR_STOP=1 <<'SQL'
UPDATE features_feature
   SET created_date = now() - ((30 + (id * 37) % 330) || ' days')::interval;
UPDATE features_featurestate fs
   SET updated_at = f.created_date + ((now() - f.created_date) * (((fs.id * 13) % 10) / 10.0) * 0.8)
  FROM features_feature f
 WHERE fs.feature_id = f.id;
SQL
echo "backdated flag timestamps (demo data only)"
