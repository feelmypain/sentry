#!/usr/bin/env bash
# =============================================================================
# Sentry password reset script
#
# Updates (or creates) a user's bcrypt password hash in app_users (default username: Sentry,
# role 'owner' for Sentry / 'user' otherwise; existing role is preserved on conflict) and
# keeps settings['auth.password_hash'] in sync when resetting Sentry. Uses pgcrypto to
# generate the bcrypt hash inside PostgreSQL — fully compatible with golang.org/x/crypto/bcrypt.
#
# Two deployments:
#   local (default) -- connect to the database directly with psql on the host. Connection info is taken in this priority:
#                    command-line args > --dsn/$SENTRY_PG_DSN > database.* in config.json
#   docker          -- run psql inside the postgres container via `docker compose exec` (or `docker exec`)
#                    (compose does not expose 5432 to the host by default, so go through the container).
#
# Usage examples:
#   ./reset-password.sh                          # local, reset 'Sentry', auto-read config.json/env, prompt for password
#   ./reset-password.sh -u alice -p 'NewPass!'   # local, reset user 'alice' with the given password
#   ./reset-password.sh -p 'NewPass!'            # local, reset 'Sentry' with the given password
#   ./reset-password.sh --dsn postgres://u:p@h:5432/sentry
#   ./reset-password.sh -H 127.0.0.1 -P 5433 -U sentry -W pass -d sentry
#   ./reset-password.sh -m docker                # docker deployment (reads POSTGRES_* from .env)
#   ./reset-password.sh -m docker -c pg_container_name --exec docker
#
# Security: the target username and new password are passed via environment variables + psql \getenv
# (never entering process argv) and auto-escaped with :'var' (SQL-injection safe); the database
# password is passed via PGPASSWORD, likewise never in argv.
# =============================================================================
set -euo pipefail

PASS_KEY="auth.password_hash"
BCRYPT_COST=10

MODE=""            # local | docker (empty = auto-detect)
DSN=""
HOST="" PORT="" USER="" DBPASS="" DBNAME="" SSLMODE=""
CONFIG=""
CONTAINER=""       # postgres service/container name in docker mode (default postgres)
EXEC_KIND=""       # compose | docker (which exec to use in docker mode; empty = auto)
TARGET_USER="Sentry"
NEWPASS=""
ASSUME_YES=0

die() { echo "error: $*" >&2; exit 1; }
info() { echo "- $*" >&2; }

usage() { sed -n '2,28p' "$0" | sed 's/^# \{0,1\}//'; exit 0; }

# ---- argument parsing -----------------------------------------------------
while [[ $# -gt 0 ]]; do
  case "$1" in
    -m|--mode)        MODE="${2:-}"; shift 2 ;;
    --dsn)            DSN="${2:-}"; shift 2 ;;
    -H|--host)        HOST="${2:-}"; shift 2 ;;
    -P|--port)        PORT="${2:-}"; shift 2 ;;
    -U|--user)        USER="${2:-}"; shift 2 ;;
    -W|--db-password) DBPASS="${2:-}"; shift 2 ;;
    -d|--dbname)      DBNAME="${2:-}"; shift 2 ;;
    --sslmode)        SSLMODE="${2:-}"; shift 2 ;;
    --config)         CONFIG="${2:-}"; shift 2 ;;
    -c|--container)   CONTAINER="${2:-}"; shift 2 ;;
    --exec)           EXEC_KIND="${2:-}"; shift 2 ;;
    -u|--username)    TARGET_USER="${2:-}"; shift 2 ;;
    -p|--new-password) NEWPASS="${2:-}"; shift 2 ;;
    -y|--yes)         ASSUME_YES=1; shift ;;
    -h|--help)        usage ;;
    *) die "unknown argument: $1 (-h for usage)" ;;
  esac
done

[[ -n "$TARGET_USER" ]] || die "the username cannot be empty"

# ---- read database.* from config.json (local mode only, and only when no connection was given explicitly) -----
# Prefer python3 for parsing (robust); fall back to grep when python3 is missing (config.json has tidy per-field entries).
read_config_json() {
  local path="$1"
  [[ -f "$path" ]] || return 1
  if command -v python3 >/dev/null 2>&1; then
    python3 - "$path" <<'PY'
import json, sys
try:
    d = json.load(open(sys.argv[1])).get("database", {})
except Exception:
    sys.exit(1)
# supports either a direct dsn or individual fields
if d.get("dsn"):
    print("DSN\t" + d["dsn"]); sys.exit(0)
for k in ("host","port","user","password","dbname","sslmode"):
    if d.get(k) is not None:
        print(k.upper() + "\t" + str(d[k]))
PY
  else
    # minimal fallback: grep per key (values are strings or numbers)
    local k
    for k in host port user password dbname sslmode; do
      local v
      v=$(grep -oE "\"$k\"[[:space:]]*:[[:space:]]*(\"[^\"]*\"|[0-9]+)" "$path" 2>/dev/null \
            | head -1 | sed -E "s/.*:[[:space:]]*//; s/^\"//; s/\"$//") || true
      [[ -n "$v" ]] && echo -e "${k^^}\t$v"
    done
  fi
}

apply_config_fields() {
  local line key val
  while IFS=$'\t' read -r key val; do
    [[ -z "$key" ]] && continue
    case "$key" in
      DSN)      [[ -z "$DSN" ]] && DSN="$val" ;;
      HOST)     [[ -z "$HOST" ]] && HOST="$val" ;;
      PORT)     [[ -z "$PORT" ]] && PORT="$val" ;;
      USER)     [[ -z "$USER" ]] && USER="$val" ;;
      PASSWORD) [[ -z "$DBPASS" ]] && DBPASS="$val" ;;
      DBNAME)   [[ -z "$DBNAME" ]] && DBNAME="$val" ;;
      SSLMODE)  [[ -z "$SSLMODE" ]] && SSLMODE="$val" ;;
    esac
  done
}

# ---- auto-detect mode -----------------------------------------------------
if [[ -z "$MODE" ]]; then
  if [[ -n "$DSN$HOST$USER$DBNAME" || -n "${SENTRY_PG_DSN:-}" || -f "${CONFIG:-config.json}" ]]; then
    MODE="local"
  elif command -v docker >/dev/null 2>&1 && [[ -f docker-compose.yml ]]; then
    MODE="docker"
  else
    MODE="local"
  fi
fi
info "deployment mode: $MODE"

# ---- collect the new password ---------------------------------------------
if [[ -z "$NEWPASS" ]]; then
  read -r -s -p "Enter the new password for user ${TARGET_USER}: " NEWPASS; echo >&2
  [[ -n "$NEWPASS" ]] || die "the password cannot be empty"
  read -r -s -p "Enter again to confirm: " NEWPASS2; echo >&2
  [[ "$NEWPASS" == "$NEWPASS2" ]] || die "the two entries do not match"
fi
[[ -n "$NEWPASS" ]] || die "the password cannot be empty"

# hand username and password to psql via environment variables (read by \getenv, never entering argv/ps)
export SENTRY_RESET_USER="$TARGET_USER"
export SENTRY_RESET_NEWPASS="$NEWPASS"

# generate bcrypt inside the database and upsert app_users (preserving existing role on conflict)
# while keeping settings['auth.password_hash'] in sync for Sentry; both inputs are auto-escaped with :'var'.
# CREATE EXTENSION is idempotent, and if the database role lacks permission to create extensions it errors here.
SQL=$(cat <<SQL
\\set ON_ERROR_STOP on
\\getenv reset_user SENTRY_RESET_USER
\\getenv newpw SENTRY_RESET_NEWPASS
CREATE EXTENSION IF NOT EXISTS pgcrypto;
BEGIN;
WITH hashed AS (
  SELECT :'reset_user'::text AS username,
         crypt(:'newpw', gen_salt('bf', $BCRYPT_COST)) AS hash,
         CASE WHEN :'reset_user' = 'Sentry' THEN 'owner' ELSE 'user' END AS role
),
upsert_user AS (
  INSERT INTO app_users(username, password_hash, role)
  SELECT username, hash, role FROM hashed
  ON CONFLICT (username) DO UPDATE
    SET password_hash = EXCLUDED.password_hash,
        updated_at = now()
)
INSERT INTO settings(key, value)
SELECT '$PASS_KEY', hash
FROM hashed
WHERE username = 'Sentry'
ON CONFLICT (key) DO UPDATE
  SET value = EXCLUDED.value,
      updated_at = now();
COMMIT;
SQL
)

# ---- execute --------------------------------------------------------------
if [[ "$MODE" == "local" ]]; then
  # connection info priority: command line > --dsn/$SENTRY_PG_DSN > config.json
  if [[ -z "$DSN" && -z "$HOST$USER$DBNAME" ]]; then
    [[ -n "${SENTRY_PG_DSN:-}" ]] && DSN="$SENTRY_PG_DSN"
  fi
  if [[ -z "$DSN" && -z "$HOST$USER$DBNAME" ]]; then
    cfg="${CONFIG:-config.json}"
    if [[ -f "$cfg" ]]; then
      info "reading the database config from $cfg"
      apply_config_fields < <(read_config_json "$cfg")
    fi
  fi

  command -v psql >/dev/null 2>&1 || die "psql not found on this machine (install postgresql-client, or use -m docker instead)"

  declare -a PSQL_ARGS=()
  if [[ -n "$DSN" ]]; then
    PSQL_ARGS=("$DSN")
    target="$DSN"
  else
    [[ -n "$USER"   ]] || die "missing database user (-U) or a valid config.json/DSN"
    [[ -n "$DBNAME" ]] || die "missing database name (-d) or a valid config.json/DSN"
    HOST="${HOST:-127.0.0.1}"; PORT="${PORT:-5432}"; SSLMODE="${SSLMODE:-disable}"
    PSQL_ARGS=(-h "$HOST" -p "$PORT" -U "$USER" -d "$DBNAME")
    [[ -n "$SSLMODE" ]] && export PGSSLMODE="$SSLMODE"
    [[ -n "$DBPASS" ]] && export PGPASSWORD="$DBPASS"
    target="$USER@$HOST:$PORT/$DBNAME"
  fi

  info "target database: $target (user: $TARGET_USER)"
  if [[ "$ASSUME_YES" -ne 1 ]]; then
    read -r -p "Confirm resetting the password for user '${TARGET_USER}' in this database? [y/N] " ans
    [[ "$ans" == "y" || "$ans" == "Y" ]] || die "cancelled"
  fi

  if ! printf '%s\n' "$SQL" | psql "${PSQL_ARGS[@]}" -v ON_ERROR_STOP=1 -q >/dev/null; then
    die "write failed. If it reports a pgcrypto permission/missing error, use a role with permission to create extensions, or run CREATE EXTENSION pgcrypto manually first."
  fi

else
  # ---- docker ----
  command -v docker >/dev/null 2>&1 || die "docker not found"
  CONTAINER="${CONTAINER:-postgres}"

  # choose the exec method: prefer docker compose exec (service name), otherwise docker exec (container name)
  if [[ -z "$EXEC_KIND" ]]; then
    if docker compose version >/dev/null 2>&1 && [[ -f docker-compose.yml ]]; then
      EXEC_KIND="compose"
    else
      EXEC_KIND="docker"
    fi
  fi

  # psql credentials inside the container: prefer the command line, then POSTGRES_* from .env, then fall back to the compose default (sentry)
  if [[ -f .env ]]; then
    # shellcheck disable=SC1091
    set -a; . ./.env; set +a
  fi
  DUSER="${USER:-${POSTGRES_USER:-sentry}}"
  DNAME="${DBNAME:-${POSTGRES_DB:-sentry}}"
  [[ -n "$DBPASS" ]] && export PGPASSWORD="$DBPASS"
  [[ -z "${PGPASSWORD:-}" && -n "${POSTGRES_PASSWORD:-}" ]] && export PGPASSWORD="$POSTGRES_PASSWORD"

  info "target: psql -U $DUSER -d $DNAME inside container $CONTAINER (exec=$EXEC_KIND, user=$TARGET_USER)"
  if [[ "$ASSUME_YES" -ne 1 ]]; then
    read -r -p "Confirm resetting the password for user '${TARGET_USER}' in this container's database? [y/N] " ans
    [[ "$ans" == "y" || "$ans" == "Y" ]] || die "cancelled"
  fi

  # -e with a name only (no value) → inherits from the current environment, so credentials never appear in the docker command argv.
  declare -a EXEC_CMD
  if [[ "$EXEC_KIND" == "compose" ]]; then
    EXEC_CMD=(docker compose exec -T -e SENTRY_RESET_USER -e SENTRY_RESET_NEWPASS -e PGPASSWORD "$CONTAINER"
              psql -U "$DUSER" -d "$DNAME" -v ON_ERROR_STOP=1 -q)
  else
    EXEC_CMD=(docker exec -i -e SENTRY_RESET_USER -e SENTRY_RESET_NEWPASS -e PGPASSWORD "$CONTAINER"
              psql -U "$DUSER" -d "$DNAME" -v ON_ERROR_STOP=1 -q)
  fi

  if ! printf '%s\n' "$SQL" | "${EXEC_CMD[@]}" >/dev/null; then
    die "write failed. Please check the container name (-c), the database account (POSTGRES_* in .env), and that the role has pgcrypto permission."
  fi
fi

unset SENTRY_RESET_USER SENTRY_RESET_NEWPASS
echo "✓ Password for user '${TARGET_USER}' has been reset. Log in with username '${TARGET_USER}' + the new password (no service restart needed)."
