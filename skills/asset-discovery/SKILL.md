---
name: asset-discovery
description: Structured external and application attack-surface discovery using DNS/TLS pivoting, HTTP fingerprinting, and traffic sitemap reconciliation.
license: Apache-2.0
---

# Attack Surface & Asset Discovery

Use this playbook during initial reconnaissance and whenever new hosts, subdomains, or services appear.

## 1. Passive & Infrastructure Pivoting

- Inspect DNS records (`dig`, `whois`), TLS certificate Subject Alternative Names (SANs), HTTP redirect targets, `robots.txt`, `sitemap.xml`, `/.well-known/*`, and CORS `Access-Control-Allow-Origin` headers.
- Extract referenced API hosts, CDNs, storage buckets, and staging/admin origins from JavaScript bundles and HTML responses.
- Keep all discovery strictly within authorized task scope and constraints.

## 2. Active Probing & Fingerprinting

- Fingerprint open services and web stacks (status codes, server headers, framework cookies, API docs, GraphQL endpoints, health/metrics paths) using bounded concurrent Python scripts or `nmap` / `curl` routed through Sentry's recording proxy so traffic is captured automatically.
- Persist every verified domain, subdomain, IP, service, and endpoint via `insert_assets` so task coverage metrics and downstream workers stay synchronized.

## 3. Traffic Sitemap Reconciliation

- Call `traffic_sitemap` periodically to inspect the full host → path tree captured through the proxy.
- Prioritize unvisited route families, authenticated vs. unauthenticated surfaces, and non-GET state-changing endpoints.
- Feed newly discovered hosts, roles, and entry points back into `amend_threat_model` and `record_fact`.

<!-- Adapted from Strix asset-discovery methodology (Apache-2.0, Copyright 2025 OmniSecure Inc.) for Sentry. -->
