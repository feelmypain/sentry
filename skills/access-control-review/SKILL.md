---
name: access-control-review
description: Audit object-level (IDOR/BOLA), function-level (BFLA), multi-tenant, mass-assignment, and business-logic authorization invariants.
license: Apache-2.0
---

# Access Control & Business Logic Review

Verify authorization boundaries systematically using a **Subject × Object × Action** matrix.

## 1. Map Subjects, Objects & Actions

- Enumerate every role/account available in scope (anonymous, user A, user B, org admin, platform owner) and register test-owned identifiers via `register_test_object`.
- List primary resource types (users, tasks, orders, files, exports, invitations, API keys, webhooks) and every state-changing or data-reading action.

## 2. Object-Level Authorization (IDOR / BOLA)

- Replay captured requests via `traffic_repeat` swapping User A's resource IDs (numeric IDs, UUIDs, slugs, composite keys, base64/Relay global IDs) into User B's session.
- Check secondary surfaces beyond primary `GET`: `PATCH`/`PUT`/`DELETE`, bulk endpoints, export/download URLs, nested sub-resources (`/orgs/{a}/items/{b}`), WebSocket/SSE subscriptions, and GraphQL node resolvers.
- Watch for partial leaks: response status differences, error message differences, or metadata exposure even when full body access is blocked.

## 3. Function-Level Authorization (BFLA)

- Test administrative or privileged routes with a lower-privileged session across all HTTP verbs.
- Check route normalization consistency between reverse proxies and backend routers (trailing slashes, case sensitivity, method override headers).

## 4. Mass Assignment & Business Logic

- Compare fields returned in `GET` responses against fields accepted in `POST`/`PATCH` bodies (e.g., `role`, `is_admin`, `tenant_id`, `verified`, `balance`, `plan`).
- Audit multi-step workflows (checkout, approval, redemption, quota enforcement) for skipped steps, parameter reuse, negative/overflow amounts, and concurrent race conditions using bounded async scripts.

## 5. Validation & False-Positive Control

- Always run a positive control (User A accessing User A's object) and negative control (User B accessing User A's object) and verify whether the object is intentionally public or shared.
- Record verified boundaries with `record_coverage` and proven violations with `report_finding` including `counterevidence`.

<!-- Adapted from Strix access-control playbooks (Apache-2.0, Copyright 2025 OmniSecure Inc.) for Sentry. -->
