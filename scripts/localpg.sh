# Sourced (not run) by scripts that must use the PROJECT-LOCAL Postgres (envs/pg): test.sh, demo.sh, backfill_phase2.sh.
# Convention: .env = whatever REMOTE target is configured (e.g. Neon); .env.localpg = the local Postgres passwords, always.
# Real environment variables take precedence over .env in config.Load, so exporting these redirects every bin/* the caller runs.
_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]:-$0}")/.." && pwd)"   # bash and zsh
[ -f "$_ROOT/.env.localpg" ] || { echo "missing .env.localpg (local Postgres passwords); create it with: scripts/pg.sh init (new cluster) -- see CLAUDE.md" >&2; return 2 2>/dev/null || exit 2; }
_pw() { grep -E "^$1=" "$_ROOT/.env.localpg" | head -1 | cut -d= -f2-; }
export PLUME_DB_HOST=127.0.0.1 PLUME_DB_PORT=54329 PLUME_DB_NAME=plume
export PLUME_DB_ADMIN_USER=plume_admin PLUME_DB_APP_USER=plume_app PLUME_DB_SSLMODE=prefer
PLUME_DB_ADMIN_PASSWORD="$(_pw PLUME_DB_ADMIN_PASSWORD)"; PLUME_DB_APP_PASSWORD="$(_pw PLUME_DB_APP_PASSWORD)"
export PLUME_DB_ADMIN_PASSWORD PLUME_DB_APP_PASSWORD
[ -n "$PLUME_DB_ADMIN_PASSWORD" ] && [ -n "$PLUME_DB_APP_PASSWORD" ] || { echo ".env.localpg must define PLUME_DB_ADMIN_PASSWORD and PLUME_DB_APP_PASSWORD" >&2; return 2 2>/dev/null || exit 2; }
unset -f _pw
