#!/usr/bin/env bash
# Sentry install script: ① all-in-Docker  ② local build and run
set -euo pipefail
cd "$(cd "$(dirname "$0")" && pwd)"

info(){ printf '\033[36m[*]\033[0m %s\n' "$*"; }
ok(){   printf '\033[32m[+]\033[0m %s\n' "$*"; }
warn(){ printf '\033[33m[!]\033[0m %s\n' "$*"; }
die(){  printf '\033[31m[x]\033[0m %s\n' "$*" >&2; exit 1; }
ask(){  local p="$1" d="${2:-}" a; read -rp "$p${d:+ [$d]}: " a; echo "${a:-$d}"; }
rand(){ head -c 18 /dev/urandom | base64 | tr -dc 'A-Za-z0-9' | head -c 24; }

# -- docker environment detection / auto-install ----------------
ensure_docker(){
  if command -v docker >/dev/null 2>&1 && docker compose version >/dev/null 2>&1; then
    ok "docker and docker compose detected"; return
  fi
  warn "docker / docker compose not detected"
  case "$(uname -s)" in
    Linux)
      if [ "$(ask 'Auto-install Docker? (y/n)' y)" = y ]; then
        curl -fsSL https://get.docker.com | sh
        sudo usermod -aG docker "$USER" || true
        ok "Docker installed (the group change needs a re-login to use it without sudo)"
      else
        die "please install docker yourself and retry"
      fi ;;
    Darwin) die "on macOS, install Docker Desktop: https://www.docker.com/products/docker-desktop/" ;;
    *)      die "please install docker yourself and retry" ;;
  esac
}

# -- ① all-in-Docker ---------------------------------
install_docker(){
  ensure_docker
  if [ ! -f .env ]; then
    cp .env.example .env 2>/dev/null || true
    local pw key
    pw="$(ask 'Postgres password (Enter for a random one)' "$(rand)")"
    key="$(ask 'ANTHROPIC_API_KEY (may be left empty, set later in the UI)' '')"
    sed -i.bak "s|^POSTGRES_PASSWORD=.*|POSTGRES_PASSWORD=${pw}|" .env
    sed -i.bak "s|^ANTHROPIC_API_KEY=.*|ANTHROPIC_API_KEY=${key}|" .env
    rm -f .env.bak
    ok ".env generated (POSTGRES_PASSWORD set)"
  else
    info "reusing the existing .env"
  fi
  local img=""
  img="$(grep -E '^SENTRY_IMAGE=' .env 2>/dev/null | tail -n1 | cut -d= -f2- || true)"
  if [ -n "$img" ]; then
    info "pulling image (${img}) and starting…"
    docker compose pull
    docker compose up -d
  else
    info "building Sentry image and starting…"
    docker compose up -d --build
  fi
  ok "started → http://localhost:8787"
  info "view logs: docker compose logs -f sentry"
}

# -- ② local build and run --------------------------
install_local(){
  echo "Database setup:"
  echo "  1) connect an existing PostgreSQL"
  echo "  2) start a PostgreSQL with Docker (requires docker)"
  case "$(ask 'Choose' 1)" in
    2)
      ensure_docker
      local pw; pw="$(ask 'Postgres password (Enter for a random one)' "$(rand)")"
      docker run -d --name sentry-pg -p 5432:5432 \
        -e POSTGRES_USER=sentry -e POSTGRES_PASSWORD="$pw" -e POSTGRES_DB=sentry \
        -v sentry-pg:/var/lib/postgresql/data postgres:16-alpine
      DB_HOST=127.0.0.1 DB_PORT=5432 DB_USER=sentry DB_PASS="$pw" DB_NAME=sentry DB_SSL=disable ;;
    *)
      DB_HOST="$(ask 'Database host' 127.0.0.1)"
      DB_PORT="$(ask 'Port' 5432)"
      DB_USER="$(ask 'User' sentry)"
      DB_PASS="$(ask 'Password' '')"
      DB_NAME="$(ask 'Database name' sentry)"
      DB_SSL="$(ask 'sslmode (disable/require)' disable)" ;;
  esac

  # generate config.json
  cat > config.json <<JSON
{
  "database": {
    "host": "${DB_HOST}",
    "port": ${DB_PORT},
    "user": "${DB_USER}",
    "password": "${DB_PASS}",
    "dbname": "${DB_NAME}",
    "sslmode": "${DB_SSL}"
  }
}
JSON
  ok "config.json generated"

  # check the go environment
  command -v go >/dev/null 2>&1 || die "Go not detected, please install Go (>=1.26) first: https://go.dev/dl/"
  ok "Go: $(go version)"

  # embedding the frontend requires node to produce the static output
  if command -v npm >/dev/null 2>&1; then
    info "building the frontend static output…"
    ( cd web && npm ci && npm run build:static )
    rm -rf server/webui/dist && cp -r web/out server/webui/dist
    info "building the embedded single binary…"
    CGO_ENABLED=0 go build -tags embedui -trimpath -o sentry ./cmd/sentry
  else
    warn "npm not detected: will build a backend **without the embedded frontend** (run npm run dev separately for the frontend)"
    CGO_ENABLED=0 go build -o sentry ./cmd/sentry
  fi
  ok "build done → ./sentry"

  info "starting… (Ctrl-C to exit)"
  ./sentry
}

echo "=============================="
echo "  Sentry install"
echo "  1) all-in-Docker install"
echo "  2) local run (go build)"
echo "=============================="
case "$(ask 'Choose' 1)" in
  1) install_docker ;;
  2) install_local ;;
  *) die "invalid choice" ;;
esac
