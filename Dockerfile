# syntax=docker/dockerfile:1
#
# Multi-stage build: compiles the Next.js static console and Go binary natively on
# $BUILDPLATFORM (no QEMU compilation on multi-arch builds), then packages the stripped
# single binary into a runtime image with Playwright and common CLI tools.
#
# Prebuilt multi-arch image:
#   docker pull ghcr.io/feelmypain/sentry:latest
#
# Local build:
#   docker build -t sentry:local .
#   # or: docker compose up -d --build

FROM --platform=$BUILDPLATFORM node:22-bookworm-slim AS web-builder
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN HUSKY=0 npm ci
COPY web/ ./
RUN npm run build:static

FROM --platform=$BUILDPLATFORM golang:1.26-bookworm AS go-builder
ARG TARGETOS=linux
ARG TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . ./
COPY --from=web-builder /src/web/out ./server/webui/dist
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build \
      -tags embedui \
      -trimpath \
      -ldflags "-s -w -buildid= -X main.version=${VERSION#v}" \
      -o /out/sentry \
      ./cmd/sentry

FROM python:3.12-slim-bookworm AS runtime
# Common tools: ripgrep / curl / vim, plus recon staples (add/remove as needed).
# Install Node 22.x from NodeSource: Debian bookworm ships Node 18, while Playwright requires >=20.
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates ripgrep curl wget vim git jq unzip \
      dnsutils iputils-ping netcat-openbsd inetutils-telnet whois nmap \
    && curl -fsSL https://deb.nodesource.com/setup_22.x | bash - \
    && apt-get install -y --no-install-recommends nodejs \
    && rm -rf /var/lib/apt/lists/*
# Preinstall Playwright MCP and CLI globally plus Chromium dependencies so browser
# automation works without runtime downloads.
RUN npm install -g @playwright/mcp@latest @playwright/cli@latest playwright@latest \
    && playwright-cli --help \
    && playwright install --with-deps chromium \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /app
COPY --from=go-builder /out/sentry /app/sentry
# Supervisor entry point: handles restart exit code 75 for in-app updates/rollbacks
# and forwards SIGTERM to sentry for graceful shutdown.
COPY start.sh /app/start.sh
RUN chmod +x /app/sentry /app/start.sh
COPY skills/ /app/skills/
# data/ (SQLite + jwt.key + user workspaces) persistence point
VOLUME ["/app/data"]
EXPOSE 8787 8788
LABEL org.opencontainers.image.title="Sentry" \
      org.opencontainers.image.description="Autonomous security testing console built in Go and Next.js" \
      org.opencontainers.image.source="https://github.com/feelmypain/sentry" \
      org.opencontainers.image.url="https://github.com/feelmypain/sentry" \
      org.opencontainers.image.licenses="AGPL-3.0-only"
HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 \
  CMD curl -fsS http://127.0.0.1:8787/api/ready >/dev/null || exit 1
ENTRYPOINT ["/app/start.sh"]
CMD ["-addr", ":8787", "-proxy", ":8788"]
