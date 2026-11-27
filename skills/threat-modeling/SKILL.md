---
name: threat-modeling
description: Build and maintain a shared target threat model covering actors, trust boundaries, attack surface, and severity calibration.
license: Apache-2.0
---

# Target Threat Modeling Workflow

Maintain a shared per-task threat model so the planner and all concurrent workers operate from the same architectural understanding.

## When to Create & Update

- **Planner / Recon start**: Call `get_threat_model` first. Once initial endpoints, roles, and tech stack are known, call `save_threat_model` with all four required sections.
- **Concurrent workers**: Never overwrite the baseline threat model directly. When you discover a new trust boundary, role, tenant invariant, internal service, or mitigating control, call `amend_threat_model` with a concise, factual note.
- **Reconciliation**: Periodically fold accumulated amendments into the canonical document with `save_threat_model`.

## Required Sections

`save_threat_model` enforces these four Markdown headings:

1. **`## Overview`**: System purpose, primary stack (frameworks, auth provider, data stores, proxies), and deployment topology.
2. **`## Trust Boundaries`**: Actors/roles (anonymous, standard user, tenant admin, system admin, service accounts), tenant isolation invariants, and a Mermaid diagram showing where untrusted input crosses trust zones.
3. **`## Attack Surface`**: Ranked inventory of entry points (public web/API routes, auth/OAuth flows, file uploads, webhooks, GraphQL/RPC, background jobs, admin interfaces) cross-referenced with `traffic_sitemap` and assets.
4. **`## Severity Calibration`**: Target-specific definitions of high-value assets (secrets, PII, financial/billing state, cross-tenant boundaries) and known non-issues or accepted risks.

## Best Practices

- Keep entries concrete: cite real hosts, route prefixes, role names, and observed headers rather than generic boilerplate.
- Pair threat-model updates with `record_coverage` entries so every identified high-risk surface is systematically verified.

<!-- Adapted from Strix threat modeling workflow (Apache-2.0, Copyright 2025 OmniSecure Inc.) for Sentry. -->
