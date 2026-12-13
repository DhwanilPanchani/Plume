#!/usr/bin/env bash
# Run the Go test suite against the PROJECT-LOCAL Postgres (envs/pg, 127.0.0.1:54329), never whatever .env points at.
# The integration tests create and drop scratch databases, so they must not run against a hosted database.
# Credentials: .env.localpg (gitignored, mode 600), loaded by scripts/localpg.sh.
# usage: scripts/test.sh [go test args]   (default: ./...)
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"; cd "$ROOT"
source scripts/localpg.sh
scripts/pg.sh status >/dev/null 2>&1 || scripts/pg.sh start >/dev/null
echo "tests target: local Postgres ${PLUME_DB_HOST}:${PLUME_DB_PORT} (not .env)" >&2
exec go test "${@:-./...}"
