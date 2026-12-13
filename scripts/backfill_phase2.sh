#!/usr/bin/env bash
# Backfill the three Phase-0 windows through the production pipeline (needs scripts/pg.sh start).
set -u; cd "$(dirname "$0")/.."
source scripts/localpg.sh || exit 2   # local Postgres, whatever .env points at
for w in "2021-08-06 2021-08-19" "2022-09-06 2022-09-19" "2023-08-17 2023-08-30"; do
  set -- $w
  echo "=== backfill $1 .. $2 ==="; bin/ingest backfill --start "$1" --end "$2" --force --max-download-mb 2000; echo "exit $?"
done
echo "ALL DONE"
