---
name: counterevidence
description: Verification discipline for ruling out hypotheses, running negative controls, and testing counterevidence before reporting findings.
license: Apache-2.0
---

# Counterevidence & Closure Discipline

Apply this methodology before closing an intent, recording coverage outcomes, or calling `report_finding`.

## Three-State Closure Rules

Every `(surface, risk_area)` you investigate ends in one of three verifiable states via `record_coverage` / `update_coverage`:

1. **`reported`**: A finding was proven and persisted via `report_finding`.
2. **`ruled_out` / `not_applicable`**: Valid ONLY when you can cite the **exact enforcing control** (observed behavior, response status/body, or `file:line`) across every reachable path.
3. **`needs_follow_up` / `no_issue_found`**: Use `needs_follow_up` whenever testing was blocked by missing credentials, rate limits, WAF, environment failures, or unreached code paths. Never mark an untested or blocked area as `ruled_out`.

## Negative-Control Testing

When an endpoint returns an error, empty array, or `403`/`404`:
- Send a **benign baseline request** using your own authorized test object (recorded via `register_test_object`) and compare status, headers, and response body via `traffic_get` / `traffic_repeat`.
- Confirm whether the failure comes from a real authorization/validation check or simply from a malformed request, missing header, wrong content-type, or nonexistent ID.

## Mandatory Counterevidence Pass Before `report_finding`

Before submitting any finding, actively try to disprove it and record the result in `counterevidence`:
- **Preconditions**: Did the reproduction rely on credentials, roles, or headers an attacker would not possess?
- **Intended behavior**: Is the exposed data intentionally public or shared within the same tenant/workspace?
- **Compensating controls**: Does a downstream gateway, CSP, HttpOnly flag, or server-side validation prevent meaningful impact?
- **Reproducibility**: Can the issue be reproduced cleanly from a fresh request (`traffic_repeat` or standalone script) with captured traffic evidence?

Set `confidence` accurately (`high`, `medium`, `low`) and always provide `confidence_rationale` whenever confidence is not `high`.

<!-- Adapted from Strix counterevidence methodology (Apache-2.0, Copyright 2025 OmniSecure Inc.) for Sentry. -->
