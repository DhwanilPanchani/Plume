#!/usr/bin/env bash
# Project-local PostgreSQL 18 + PostGIS (conda-forge env in envs/pg, cluster in data/pgdata, localhost:54329 only).
# usage: scripts/pg.sh init|start|stop|status|psql
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"; PGBIN="$ROOT/envs/pg/bin"; PGDATA="$ROOT/data/pgdata"; PORT=54329
envget() { grep -E "^$1=" "$ROOT/.env" | head -1 | cut -d= -f2-; }
case "${1:-}" in
  init)
    [ -d "$PGDATA" ] && { echo "already initialised"; exit 0; }
    # secrets: generated into .env (gitignored), never echoed
    touch "$ROOT/.env"; [ -n "$(tail -c1 "$ROOT/.env")" ] && echo >> "$ROOT/.env"
    for k in PLUME_DB_ADMIN_PASSWORD PLUME_DB_APP_PASSWORD; do
      grep -q "^$k=" "$ROOT/.env" || echo "$k=$(openssl rand -hex 24)" >> "$ROOT/.env"
    done
    for kv in PLUME_DB_HOST=127.0.0.1 PLUME_DB_PORT=$PORT PLUME_DB_NAME=plume; do grep -q "^${kv%%=*}=" "$ROOT/.env" || echo "$kv" >> "$ROOT/.env"; done
    umask 077; envget PLUME_DB_ADMIN_PASSWORD > "$ROOT/data/.pwfile"
    "$PGBIN/initdb" -D "$PGDATA" -U plume_admin --auth=scram-sha-256 --pwfile="$ROOT/data/.pwfile" -E UTF8 --locale=en_US.UTF-8 >/dev/null
    rm -f "$ROOT/data/.pwfile"
    cat >> "$PGDATA/postgresql.conf" <<CONF
port = $PORT
listen_addresses = '127.0.0.1'
unix_socket_directories = ''
shared_buffers = 256MB
max_connections = 40
CONF
    echo "initialised $PGDATA" ;;
  start)  "$PGBIN/pg_ctl" -D "$PGDATA" -l "$ROOT/data/pg.log" -w start ;;
  stop)   "$PGBIN/pg_ctl" -D "$PGDATA" -m fast stop ;;
  status) "$PGBIN/pg_ctl" -D "$PGDATA" status ;;
  psql)   shift; PGPASSWORD="$(envget PLUME_DB_ADMIN_PASSWORD)" "$PGBIN/psql" -h 127.0.0.1 -p $PORT -U plume_admin "${@:--d plume}" ;;
  *) echo "usage: $0 init|start|stop|status|psql"; exit 2 ;;
esac
