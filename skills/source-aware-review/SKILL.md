---
name: source-aware-review
description: Whitebox and diff-based source code review methodology covering taint boundaries, safe-sibling rules, and per-instance verification.
license: Apache-2.0
---

# Source-Aware Whitebox Security Review

Apply these rules whenever target source code, repositories, or PR diffs are accessible in the workspace.

## Core Whitebox Invariants

1. **Never let a safe sibling close an unsafe sibling.** Finding one parameterized query, one authorized controller, or one escaped template does NOT prove other call sites of the same helper or pattern are safe. Enumerate every call site with `rg`.
2. **Do not collapse distinct vulnerable call sites blindly.** Group findings only when they share the exact same root cause and single fix point; separate issues requiring distinct fixes remain distinct findings.
3. **Trace trust boundaries end-to-end.** Follow untrusted input from HTTP/RPC/queue/file entry points through middleware, deserialization, business logic, and data/command sinks (`SQL`, `exec`, `template`, `filesystem`, `HTTP client`, `deserializer`).
4. **Verify runtime reachability.** Confirm via configuration, routing tables, or live testing (`traffic_repeat` / `Bash`) that a static code weakness is actually reachable and not dead code or blocked by an upstream guard.

## Structured Review Sequence

1. Map routes, middleware chains, auth decorators/guards, and serialization layers; record architecture in `save_threat_model` / `amend_threat_model`.
2. Enumerate security-sensitive sinks and trust-boundary crossings across the repo.
3. For each candidate weakness, run a negative-control check and counterevidence review (check upstream validators, framework defaults, and deployment configs).
4. Record both verified findings (`report_finding` with `file:line`, `cwe`, `cvss_breakdown`, `remediation`) and verified safe controls (`record_coverage` with `file:line` evidence).

<!-- Adapted from Strix source-aware discovery methodology (Apache-2.0, Copyright 2025 OmniSecure Inc.) for Sentry. -->
