#!/usr/bin/env bash
# Sentry update script: ① Docker update (pull new image and rebuild)  ② local build update (rebuild the binary)
# Counterpart to install.sh: install handles the first deployment, update handles upgrading to a new version.
# DB migrations need no manual steps — sentry idempotently re-runs schema.sql on every startup (including ADD COLUMN/CREATE
# INDEX IF NOT EXISTS), so "restart = migrate". Data (the pgdata volume, ./data, ./skills) is unaffected.
set -euo pipefail
cd "$(cd "$(dirname "$0")" && pwd)"

info(){ printf '\033[36m[*]\033[0m %s\n' "$*"; }
ok(){   printf '\033[32m[+]\033[0m %s\n' "$*"; }
warn(){ printf '\033[33m[!]\033[0m %s\n' "$*"; }
die(){  printf '\033[31m[x]\033[0m %s\n' "$*" >&2; exit 1; }
ask(){  local p="$1" d="${2:-}" a; read -rp "$p${d:+ [$d]}: " a; echo "${a:-$d}"; }

# -- Optional: sync the repo to the latest code (compose/scripts/local build sources all rely on this) ------
sync_repo(){
  [ -d .git ] && command -v git >/dev/null 2>&1 || { warn "not a git working copy, skipping git pull"; return; }
  [ "$(ask 'Pull the latest code (git pull --ff-only)? (y/n)' y)" = y ] || return
  if ! git pull --ff-only; then
    warn "git pull could not fast-forward (local changes or diverged branch) — resolve it manually and retry; using the current code this time"
  fi
}

# -- ① Docker update ---------------------------------
update_docker(){
  command -v docker >/dev/null 2>&1 && docker compose version >/dev/null 2>&1 \
    || die "docker / docker compose not detected, please deploy with ./install.sh first"
  [ -f .env ] || die ".env not found, please run ./install.sh to complete the first deployment"

  # Optional: switch to a specific prebuilt image (leave blank to reuse SENTRY_IMAGE from .env or rebuild locally)
  local img; img="$(grep -E '^SENTRY_IMAGE=' .env 2>/dev/null | tail -n1 | cut -d= -f2- || true)"
  local next_img; next_img="$(ask 'Container image override (Enter to keep current / build from source)' "$img")"
  if [ "$next_img" != "$img" ]; then
    if grep -q '^SENTRY_IMAGE=' .env; then
      sed -i.bak "s|^SENTRY_IMAGE=.*|SENTRY_IMAGE=${next_img}|" .env && rm -f .env.bak
    else
      printf '\nSENTRY_IMAGE=%s\n' "$next_img" >> .env
    fi
    img="$next_img"
    ok "SENTRY_IMAGE updated"
  fi

  # Only touch sentry: postgres is pinned to 16-alpine and needn't be upgraded along with it.
  if [ -n "$img" ]; then
    info "pulling the new image (${img})…"
    docker compose pull sentry
    info "recreating sentry (schema migrates automatically on restart)…"
    docker compose up -d sentry
  else
    info "rebuilding sentry from source (schema migrates automatically on restart)…"
    docker compose up -d --build sentry
  fi
  ok "update done → http://localhost:8787"
  info "view logs: docker compose logs -f sentry"
  info "clean up old images (optional): docker image prune -f"
}

# -- ② local build update --------------------------
update_local(){
  command -v go >/dev/null 2>&1 || die "Go not detected (>=1.26): https://go.dev/dl/"
  [ -f config.json ] || warn "config.json not found — if this is a first deployment, use ./install.sh instead"
  ok "Go: $(go version)"

  if command -v npm >/dev/null 2>&1; then
    info "rebuilding the frontend static output…"
    ( cd web && npm ci && npm run build:static )
    rm -rf server/webui/dist && cp -r web/out server/webui/dist
    info "recompiling the embedded single binary…"
    CGO_ENABLED=0 go build -tags embedui -trimpath -o sentry ./cmd/sentry
  else
    warn "npm not detected: building a backend **without the embedded frontend** (run npm run dev separately for the frontend)"
    CGO_ENABLED=0 go build -o sentry ./cmd/sentry
  fi
  ok "build done → ./sentry"
  warn "please restart the running sentry process to take effect (it migrates the schema automatically on restart)"
}

echo "=============================="
echo "  Sentry update"
echo "  1) Docker update (pull new image and rebuild)"
echo "  2) local update (go recompile)"
echo "=============================="
case "$(ask 'Choose' 1)" in
  1) sync_repo; update_docker ;;
  2) sync_repo; update_local ;;
  *) die "invalid choice" ;;
esac
