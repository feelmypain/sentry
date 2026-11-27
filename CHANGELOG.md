# Changelog

All notable changes to Sentry are documented in this file, based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [Unreleased]

### Platform & UI
- Built the Sentry security testing console in Go 1.26 and Next.js 16 (React 19 + shadcn/ui), embedded into a single binary via `go:embed` (derived from ARTEX under AGPL-3.0; see [NOTICE](NOTICE)).
- Redesigned navigation, task views, findings detail, traffic inspector, and dark/light theming across all 32 pages.

### Users, RBAC & Isolation
- Added multi-user accounts (`owner` and standard users) with 12 granular RBAC permissions, immediate `token_version` session revocation, login rate limiting, persistent admin audit logs, per-user default LLM profiles, concurrency caps, isolated per-user workspaces (`data/users/<username>`), and read-only admin workspace inspection under **Platform > Users & Access**.

### AI Agents, Assessment & Reporting
- Added versioned per-task target threat models (`save_threat_model`, `amend_threat_model`), risk-class coverage ledgers (`record_coverage`, `update_coverage`), and the task **Threat & Coverage** UI tab.
- Added automatic CVSS 3.1 base scoring, CWE/CVE normalization, CWE-to-STRIDE mapping, confidence/counterevidence gates, and pre-insert finding deduplication.
- Added OASIS SARIF 2.1.0, pure-Go PDF, and CWE-1236 formula-safe CSV exports alongside JSON and Markdown bundles with bound HTTP traffic evidence.
- Added task test-object registration (`register_test_object`) integrated into the guardrail approval judge, plus `traffic_repeat` (with cross-host credential guard) and `traffic_sitemap`.
- Added USD cost estimation, prompt cache hit-rate telemetry, per-chunk stream idle timeout (`120s`), generic tool-output disk spilling, live dynamic worker scaling, lazy skill-gated MCP connections, and 15 built-in assessment playbooks under `skills/` (including 12 adapted from Strix under Apache-2.0).

### Packaging & Self-Update
- Added a self-contained multi-stage `Dockerfile` (`node:22` → `golang:1.26` → `python:3.12`) and GitHub Actions release pipeline publishing 5-platform archives, `SHA256SUMS`, and multi-arch GHCR images (`ghcr.io/feelmypain/sentry`).
- Added configurable GitHub release repository support under **Platform > Settings > Updates** (defaulting to `feelmypain/sentry`).
