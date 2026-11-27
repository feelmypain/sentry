---
name: graphql-review
description: Security review checklist for GraphQL endpoints covering schema exposure, per-field authorization, batching, depth limits, and federation.
license: Apache-2.0
---

# GraphQL Security Review

Use this playbook whenever `/graphql`, `/gql`, `/api/graphql`, or GraphQL queries appear in `traffic_sitemap` or application assets.

## 1. Schema & Endpoint Discovery

- Check whether introspection (`__schema`, `__type`) is enabled for unauthenticated or low-privileged users.
- If introspection is disabled, inspect client bundles and captured traffic (`traffic_search`) for persisted queries, operation names, and field suggestion errors.
- Test GET vs POST support and content-type handling (`application/json`, `application/x-www-form-urlencoded`, multipart uploads) for CSRF exposure on mutations.

## 2. Authorization & Object-Level Boundaries

- Audit authorization at **every resolver level**, not just top-level queries:
  - Nested object edges (e.g., `user.organization.billing`, `node(id: ...)` Relay lookups).
  - Mutations and subscriptions that accept foreign IDs or privileged input fields.
  - Federated subgraphs / internal resolvers that may assume upstream gateway authentication.
- Test role matrices cleanly with `traffic_repeat` using registered test objects (`register_test_object`).

## 3. Resource & Abuse Controls

- Check query depth limits, query complexity/cost caps, alias batching limits, and array-batching caps (verify whether rate limits count HTTP requests vs batched GraphQL operations).
- Check error responses for stack traces, database errors, or internal resolver details.

## 4. Reporting & Coverage

Record verified schema/resolver checks via `record_coverage` and calibrate severity against proven data or state impact (introspection alone is typically Info/Low unless paired with proven unauthorized access).

<!-- Adapted from Strix GraphQL playbook (Apache-2.0, Copyright 2025 OmniSecure Inc.) for Sentry. -->
