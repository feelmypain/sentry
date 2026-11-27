#!/usr/bin/env bash
# Development mode: run the backend (:8787) + traffic proxy (:8788) together with the frontend next dev (:3000).
# The frontend reverse-proxies /api to the backend; Ctrl-C exits everything.
#
# For the single-binary (embedded frontend) approach, see the "single binary" section of the README; this script doesn't cover it.
set -euo pipefail
cd "$(dirname "$0")"

# On exit, kill all child processes in this process group (backend + frontend).
cleanup() { kill 0 2>/dev/null || true; }
trap cleanup EXIT INT TERM

# Backend (plain go run, frontend not embedded); the number of concurrent work agents is configured under "System settings".
go run ./cmd/sentry -addr :8787 -proxy 127.0.0.1:8788 &

# Frontend hot reload (Vite/Next dev server, /api reverse-proxied to :8787).
( cd web && npm run dev ) &

echo "[dev] backend :8787 / proxy :8788 / frontend http://localhost:3000  (Ctrl-C to exit)"
wait
