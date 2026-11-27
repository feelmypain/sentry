<p align="center">
  <img src="docs/icon.png" alt="Sentry" width="140">
</p>

<h1 align="center">Sentry</h1>

<p align="center">
  Autonomous security testing console built in Go and Next.js.
</p>

<p align="center">
  <img src="https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white" alt="Go 1.26">
  <img src="https://img.shields.io/badge/Next.js-16-000000?logo=nextdotjs&logoColor=white" alt="Next.js 16">
  <img src="https://img.shields.io/badge/PostgreSQL-16-4169E1?logo=postgresql&logoColor=white" alt="PostgreSQL 16">
  <img src="https://img.shields.io/badge/Docker-Compose-2496ED?logo=docker&logoColor=white" alt="Docker Compose">
  <img src="https://img.shields.io/badge/License-AGPL--3.0-blue.svg" alt="AGPL-3.0">
</p>

---

Sentry runs LLM-driven reconnaissance, threat modeling, asset discovery, vulnerability verification, and retesting inside a single Go binary with an embedded web console. Assets, findings, coverage ledgers, traffic captures, tool runs, and agent sessions are stored in PostgreSQL and SQLite, and a configurable approval layer checks tool calls before they run.

## Interface

| Overview | Tasks |
| :---: | :---: |
| ![Overview](screenshots/dashboard.png) | ![Tasks](screenshots/tasks.png) |

| Task sessions | Exploration graph |
| :---: | :---: |
| ![Task sessions](screenshots/sessions.png) | ![Exploration graph](screenshots/graph.png) |

| Findings | Assets |
| :---: | :---: |
| ![Findings](screenshots/findings.png) | ![Assets](screenshots/assets.png) |

| Asset coverage graph | Users & access |
| :---: | :---: |
| ![Asset coverage graph](screenshots/assets_test.png) | ![Users & access](screenshots/users.png) |

| Traffic capture | Interactive chat |
| :---: | :---: |
| ![Traffic capture](screenshots/traffic.png) | ![Interactive chat](screenshots/chat.png) |

| Agents | Models |
| :---: | :---: |
| ![Agents](screenshots/agents.png) | ![Models](screenshots/llm.png) |

| Guardrail approvals | Live logs |
| :---: | :---: |
| ![Guardrail approvals](screenshots/intercept.png) | ![Live logs](screenshots/logs.png) |

## Features

- **Multi-agent execution loop**: A goal decomposer splits a target scope into verifiable goals, an event-driven planner dispatches scoped intents, and dynamically scaled workers execute tools, record facts, and prove findings. Large tool outputs spill to disk automatically while keeping a bounded preview in context.
- **Dual-graph data model**: Separates shared target inventory (`root_domain`, `subdomain`, `ip`, `service`, `app`, `endpoint`) from per-task exploration graphs (`goal`, `intent`, `fact`, `finding`, `hint`), linked by anchors for lineage and coverage tracking.
- **Threat modeling and coverage ledgers**: Agents maintain a versioned per-task target threat model (`save_threat_model`, `amend_threat_model`) and a risk-class coverage ledger (`record_coverage`, `update_coverage`) recording tested, untested, and out-of-scope attack classes, visible under each task's **Threat & Coverage** tab.
- **Verified findings, CVSS 3.1, and deduplication**: Structured finding records include automatic CVSS 3.1 base scoring, CWE/CVE normalization, confidence and counterevidence gates, server-side deduplication against existing task findings, standalone finding retests, and bound HTTP traffic evidence.
- **Structured report exports**: Export task findings and coverage attestations as OASIS SARIF 2.1.0 (with CWE-to-STRIDE tags), standalone PDF, formula-safe CSV (CWE-1236 protected), JSON, or Markdown bundles with traffic evidence.
- **Guardrails, approvals, and test objects**: Match tool calls and target assets against allow, deny, or manual-approval rules with optional LLM-assisted review and execution audit trails. A task test-object registry (`register_test_object`) lets approval checks distinguish teardown of agent-created test records from production target state.
- **Traffic proxy, repeater, and sitemap**: Built-in MITM proxy (`:8788`) captures HTTP exchanges into a searchable SQLite FTS5 index with content-addressed body storage, endpoint sitemap grouping (`traffic_sitemap`), and raw HTTP replay (`traffic_repeat`) with cross-host credential guards.
- **Model pools, failover, and cost telemetry**: Configure Anthropic and OpenAI-compatible profiles with priority-ordered failover chains, circuit-breaker cooldowns, per-chunk stream idle timeouts, per-task overrides, prompt cache hit-rate tracking, and estimated USD cost accounting.
- **User management and access control**: Owner and standard accounts with 12 granular permissions, immediate `token_version` session revocation, login rate limiting, persistent admin audit logs, per-user default model profiles, concurrency quotas, isolated workspaces (`data/users/<username>`), and read-only admin workspace inspection under **Platform > Users & Access**.
- **Skills, custom tools, and MCP**: Ships 15 methodology playbooks under `skills/` (web, API, GraphQL, OAuth, access control, BaaS/cloud, LLM apps, threat modeling, counterevidence, and severity calibration), custom command/script/HTTP tools, ScopeSentry asset sync, and lazy skill-gated Streamable HTTP / SSE / stdio MCP servers.
- **Notifications**: Push real-time or digest finding alerts to webhooks, email, DingTalk, Feishu, WeCom, or Telegram with severity and scope filters, credential masking, SSRF protection, and delivery retry tracking.

## Installation

### Prerequisites

| Deployment path | Required | Optional |
| --- | --- | --- |
| **Docker (recommended)** | Docker Engine 24+ and Docker Compose v2 | Prebuilt multi-arch image (`ghcr.io/feelmypain/sentry:latest`, `amd64`/`arm64`) |
| **Prebuilt binary** | PostgreSQL 16+ | Chromium / Playwright CLI for browser-based skills |
| **Build from source** | PostgreSQL 16+, Go 1.26+, Node.js 22+ | `rsync`, `zip` (for `./build.sh --release`) |

You also need at least one LLM provider (Anthropic, OpenAI, an OpenAI/Anthropic-compatible endpoint, or a local keyless Ollama instance), passed via environment variables or configured in the web console under **Platform > Models**.

### Option 1: Docker Compose with prebuilt image (recommended)

Multi-arch images (`linux/amd64`, `linux/arm64`) are published to GitHub Container Registry at `ghcr.io/feelmypain/sentry:latest` (plus `main`, `sha-*`, and `v*` release tags). You can deploy without cloning or building from source:

```bash
mkdir sentry && cd sentry
curl -fsSLO https://raw.githubusercontent.com/feelmypain/sentry/main/docker-compose.yml
curl -fsSLO https://raw.githubusercontent.com/feelmypain/sentry/main/.env.example
cp .env.example .env
# Edit .env and set POSTGRES_PASSWORD (plus optional LLM keys)
docker compose up -d
```

Verify startup:

```bash
docker compose ps
curl -fsS http://localhost:8787/api/ready
```

The container image bundles the Go binary, embedded web console, built-in playbooks (`/app/skills`), Playwright Chromium, and standard recon CLI tools. `./data` (signing key, SQLite traffic index, workspaces) is bind-mounted so state persists across upgrades; uncomment `./skills:/app/skills` in `docker-compose.yml` only if you want to override the bundled playbooks locally.

To build the image locally instead of pulling from GHCR:

```bash
git clone https://github.com/feelmypain/sentry.git
cd sentry
cp .env.example .env
docker compose up -d --build
```

Standalone `docker run` against an existing PostgreSQL instance:

```bash
docker run -d --name sentry \
  -p 8787:8787 -p 127.0.0.1:8788:8788 \
  --add-host=host.docker.internal:host-gateway \
  -e SENTRY_PG_DSN="postgres://sentry:change-me@host.docker.internal:5432/sentry?sslmode=disable" \
  -v "$(pwd)/data:/app/data" \
  --restart unless-stopped \
  ghcr.io/feelmypain/sentry:latest
```

To use a host-local Ollama server from Docker, set `SENTRY_LLM_PROVIDER=ollama`, `SENTRY_LLM_BASE_URL=http://host.docker.internal:11434/v1`, and `SENTRY_LLM_PRIVATE_ENDPOINTS=host.docker.internal:11434`.

### Option 2: Interactive installer

```bash
git clone https://github.com/feelmypain/sentry.git
cd sentry
./install.sh
```

The installer walks through either path:
- **1) All-in-Docker**: checks for Docker (offers installation on Linux), generates `.env` with a random or custom `POSTGRES_PASSWORD` and optional `ANTHROPIC_API_KEY`, pulls `ghcr.io/feelmypain/sentry:latest` (or builds locally if `SENTRY_IMAGE` is blank), and starts PostgreSQL + Sentry on `http://localhost:8787`.
- **2) Local single-binary build**: connects to an existing PostgreSQL instance or starts a `postgres:16-alpine` container, writes `config.json`, compiles the embedded UI + Go binary, and starts `./sentry`.

### Option 3: Prebuilt release binary

Download the archive and `SHA256SUMS` for your platform from [Releases](https://github.com/feelmypain/sentry/releases), verify the checksum, and extract `sentry`, `start.sh` (`start.bat` on Windows), `skills/`, and `config.example.json`:

```bash
sha256sum -c SHA256SUMS --ignore-missing
unzip sentry-*-linux-amd64.zip
cd sentry-*-linux-amd64
cp config.example.json config.json
# Edit PostgreSQL credentials in config.json
./start.sh
```

Start Sentry through `start.sh` (or `start.bat`) rather than calling `./sentry` directly. The supervisor script handles restart exit code `75` used by the in-app updater and automatic rollback. Run in the background with:

```bash
nohup ./start.sh >sentry.log 2>&1 &
```

### Option 4: Build from source

```bash
git clone https://github.com/feelmypain/sentry.git
cd sentry
cp config.example.json config.json
# Edit PostgreSQL credentials in config.json

# 1. Build the static web console
cd web && npm ci && npm run build:static && cd ..

# 2. Copy static assets for embedding
mkdir -p server/webui/dist
rsync -a --delete web/out/ server/webui/dist/

# 3. Compile the single binary with embedded UI
CGO_ENABLED=0 go build -tags embedui -o sentry ./cmd/sentry
./start.sh
```

To build cross-platform release archives into `dist/`:

```bash
./build.sh --release
```

## First-run setup

1. **Create the owner password**: Open `http://localhost:8787`. On first launch, Sentry redirects to `/setup` to create a password (at least 8 characters) for the default `Sentry` owner account, then redirects to `/login`.
2. **Add and test an LLM profile**: Open **Platform > Models**, click **Add profile**, pick the wire format (`anthropic`, `openai`, `openai-responses`, or `ollama`), enter the base URL, API key (not needed for `ollama`), and model ID, and click **Test** before activating it. Add additional profiles with descending priorities to configure automatic failover.
3. **Review guardrails**: Open **Guardrails > Rules** to inspect built-in allow/deny rules (including destructive HTTP/CLI safeguards) and optionally enable LLM-assisted fallback review under **Guardrails > Approvals**.
4. **Run your first task**: Open **Operations > Tasks**, click **New task**, enter the authorized target scope (domains, URLs, IPs, or CIDRs) and assessment objective, and start the task. Track sessions, exploration graph, findings, and the **Threat & Coverage** ledger from the task detail page.
5. **Traffic proxy and team access (optional)**:
   - Enable **Capture HTTP traffic** under **Platform > Settings > General** to route agent HTTP requests through the local MITM proxy (`:8788`), populate the FTS5 traffic index, and enable `traffic_repeat` and `traffic_sitemap`.
   - Create additional accounts with scoped RBAC permissions, per-user default models, concurrency limits, and isolated workspaces (`data/users/<username>`) under **Platform > Users & Access**.

## Updating

Database migrations run idempotently on startup (`db/schema.sql`), preserving PostgreSQL volumes, `./data`, and `./skills`. Back up `./data` and PostgreSQL before upgrading.

- **In-app update**: Open **Platform > Settings > Updates** to check GitHub for new releases. Sentry downloads the archive, verifies `SHA256SUMS`, smoke-tests the binary, and restarts through `start.sh`. Three consecutive boot failures roll back to `sentry.old`.
- **Update script**: Run `./update.sh` to pull the latest source and update either the Docker deployment or local binary.
- **Manual Docker update**:
  ```bash
  docker compose pull sentry && docker compose up -d sentry
  # Or, if building locally from source:
  git pull && docker compose up -d --build sentry
  ```

## Configuration

### Database

Configure PostgreSQL in `config.json` (or override via `SENTRY_PG_DSN`):

```json
{
  "database": {
    "host": "127.0.0.1",
    "port": 5432,
    "user": "sentry",
    "password": "change-me",
    "dbname": "sentry",
    "sslmode": "disable"
  }
}
```

### Environment variables

| Variable | Purpose |
| --- | --- |
| `SENTRY_PG_DSN` | PostgreSQL connection string (takes priority over `config.json`) |
| `SENTRY_CONFIG` | Path to `config.json` (default: `./config.json`) |
| `SENTRY_SKILL_DIR` | Skills directory override (default: `./skills` next to the binary) |
| `ANTHROPIC_API_KEY` / `OPENAI_API_KEY` | Seed provider API keys if no profile is configured in the DB yet |
| `SENTRY_LLM_PROVIDER` / `SENTRY_LLM_MODEL` | Default provider format (`anthropic`, `openai`, `openai-responses`, `ollama`) and model override on startup |
| `SENTRY_LLM_BASE_URL` / `SENTRY_LLM_PROXY` | Custom API endpoint and outbound proxy for LLM requests |
| `SENTRY_LLM_PRIVATE_ENDPOINTS` | Comma-separated `host:port` allow-list for private/loopback LLM endpoints (e.g. `host.docker.internal:11434`) |
| `SENTRY_NOISE_PROFILE` | Target egress governor profile (`off`, `quiet`, `balanced`, `aggressive`) |
| `SENTRY_TARGET_USER_AGENT` | Optional default `User-Agent` header injected on target-facing egress requests |
| `SENTRY_IMAGE` | Docker Compose image override (default: `ghcr.io/feelmypain/sentry:latest`; clear and pass `--build` to build locally) |
| `SENTRY_NOTIFY_ALLOW_LOCAL` | Set to `1` to allow notification delivery to loopback / link-local addresses |

### Runtime flags

Pass flags through `start.sh` verbatim:

```bash
./start.sh -addr :8787 -proxy 127.0.0.1:8788 -data ./data
```

### Password reset

Reset any account password directly in PostgreSQL (local or Docker):

```bash
./reset-password.sh -u Sentry
./reset-password.sh -m docker -u analyst
```

### Reverse proxy (HTTPS + SSE)

The web UI, REST API, and SSE streams all share port `:8787` on the same origin. Disable proxy buffering so live log and activity streams reach the browser immediately:

```nginx
server {
    listen 443 ssl;
    server_name sentry.example.com;

    location / {
        proxy_pass http://127.0.0.1:8787;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-Proto $scheme;

        proxy_buffering off;
        proxy_cache off;
        proxy_read_timeout 3600s;
        proxy_http_version 1.1;
        proxy_set_header Connection "";
    }
}
```

## Architecture

Sentry runs as a single Go binary (`net/http` + embedded Next.js static export) backed by PostgreSQL for graph, assessment, and user state, plus SQLite FTS5 for MITM traffic indexing.

```mermaid
flowchart TB
  subgraph FE["Web Console (Next.js 16 + shadcn/ui, embedded via go:embed)"]
    UI["Operations / Activity / Guardrails / Platform"]
  end
  subgraph SRV["server (Go net/http)"]
    API["REST /api/* + JWT + RBAC + SSE"]
    ENG["Engine scheduling and scaling loop"]
    MGR["Manager (task, engine, store lifecycle)"]
  end
  subgraph AG["agent"]
    GO["goals: goal decomposition and scope parsing"]
    PL["planner: event-driven intent dispatch"]
    WK["worker xN: intent execution and dedupe"]
    MA["mainagent: interactive chat and steering"]
  end
  subgraph DB["PostgreSQL"]
    AGRAPH["Asset graph: assets, companies, task_scope"]
    EGRAPH["Exploration: nodes, edges, findings, threat models, coverage"]
  end
  subgraph SUB["Subsystems"]
    PROXY["MITM proxy, repeater, sitemap (SQLite FTS5 + blobs)"]
    GUARD["guard / intercept: approval gate + test objects"]
    ENR["enrich: async DNS and HTTP enrichment"]
    EXT["MCP, skills, reports (SARIF/PDF), cost telemetry, notify"]
  end

  UI -->|HTTP / SSE| API
  API --> MGR --> ENG
  ENG --> PL
  ENG --> WK
  API --> MA
  API --> GO
  PL --> DB
  WK --> DB
  MA --> DB
  GO --> DB
  WK --> PROXY
  WK --> GUARD
  WK --> ENR
  PL -.-> EXT
  WK -.-> EXT
  MA -.-> EXT
```

### Dual-graph model

The asset graph tracks discovered infrastructure across tasks, while each task maintains its own exploration graph of goals, intents, facts, and findings. Anchors connect exploration nodes to concrete assets so Sentry can compute test coverage and render asset lineage.

```mermaid
flowchart LR
  subgraph EG["Exploration graph (per task)"]
    direction TB
    G["goal"]
    I1["intent A"]
    F1["fact"]
    I2["intent B"]
    FD["finding"]
    G -->|spawns| I1
    I1 -->|yields| F1
    F1 -->|derived_from| I2
    I2 -->|proves| FD
  end
  subgraph AG["Asset graph (shared inventory)"]
    direction TB
    RD["root_domain"]
    SD["subdomain"]
    SV["service"]
    EP["endpoint"]
    RD --> SD --> SV --> EP
  end
  I1 -. anchor .-> SD
  F1 -. anchor .-> SV
  I2 -. anchor .-> EP
  FD -. anchor .-> EP
```

### Closed-loop execution

Graph writes wake the planner, which reads coverage, threat model, and frontier state, dispatches new intents when uncovered paths exist, and uses a task-scoped shared todolist to sequence multi-step chains across wakes. Workers claim one intent at a time, run tools through the guardrail gate and capture proxy, inspect peer worker traces when needed (`search_all_worker_traces`, `get_worker_trace`), and write facts, assets, coverage entries, and deduplicated findings back to PostgreSQL.

```mermaid
sequenceDiagram
  autonumber
  participant EV as Graph change trigger
  participant P as Planner
  participant FR as Intent queue
  participant W as Worker
  participant PX as Capture proxy
  participant DB as PostgreSQL

  EV-->>P: wake
  P->>DB: read graph overview, threat model, and coverage
  P->>FR: dispatch 0..N intents with asset anchors
  W->>FR: claim next open intent
  W->>DB: load anchored asset context
  W->>PX: run tools through guardrail and MITM proxy
  PX-->>W: audited HTTP / command output
  W->>DB: record facts, assets, coverage, and findings
  DB-->>EV: trigger next planning round
```

## Repository layout

| Path | Responsibility |
| --- | --- |
| `cmd/sentry` | Binary entry point, CLI flags, startup wiring |
| `server` | HTTP API, JWT auth, RBAC, SSE streams, engine scheduling, admin and management handlers |
| `agent` | Goal decomposer, planner, worker, retester, chat agent, finding dedupe, and tool wrappers |
| `db` | PostgreSQL schema, queries, dual-graph storage, coverage ledger, threat models, and archives |
| `traffic` | MITM proxy, SQLite FTS5 index, content-addressed blobs, HTTP repeater, and sitemap |
| `report` | CVSS 3.1 calculator, CWE-to-STRIDE mapping, SARIF 2.1.0, PDF, CSV, JSON, and Markdown exports |
| `guard` / `intercept` | Command and asset guardrail rules, approval workflow, and LLM-assisted judge |
| `llmpool` / `llmrec` | Provider failover pool, circuit breakers, call capture, and USD cost estimation |
| `sidequestion` | Standalone `/btw` context-snapshot Q&A service |
| `notify` / `enrich` / `mcphttp` / `evidence` | Finding push channels, DNS/HTTP enrichment, MCP client, and bound evidence storage |
| `skills` | Built-in security assessment playbooks loaded on demand by agents |
| `web` | Next.js 16 + shadcn/ui console exported statically into `server/webui/dist` |

## Local development

```bash
# Starts Go backend (:8787), MITM proxy (:8788), and Next.js dev server (:3000)
./dev.sh
```

Individual commands:

```bash
# Backend only
go run ./cmd/sentry -addr :8787 -proxy 127.0.0.1:8788

# Frontend with /api rewrite to :8787
cd web && npm run dev

# Frontend with in-browser mock dataset (no backend required)
cd web && NEXT_PUBLIC_MOCK=1 npm run dev

# Verification
go vet ./... && go test -race ./...
cd web && npx tsc --noEmit && npx biome lint --diagnostic-level=error && npm test
```

## License and authorized use

Sentry is licensed under the **GNU Affero General Public License v3.0 (AGPL-3.0)** and is derived from ARTEX (AGPL-3.0). See [LICENSE](LICENSE) for full terms and [NOTICE](NOTICE) for upstream and third-party attributions (ARTEX under AGPL-3.0, security methodology playbooks adapted from Strix under Apache-2.0, and the web dashboard scaffold in [web/LICENSE](web/LICENSE) under MIT).

Run Sentry only against systems and networks you own or have explicit written authorization to test. You are responsible for complying with applicable laws and organizational security policies. This software is provided as-is without warranty of any kind.
