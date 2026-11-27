---
name: severity-calibration
description: Qualitative severity and CVSS 3.1 calibration rubric to prevent severity inflation and keep ratings grounded in proven impact.
license: Apache-2.0
---

# Severity Calibration & CVSS 3.1 Rubric

Use this rubric before calling `report_finding` or updating finding severity.

## Core Principles

1. **Rate what you proved, not the worst case you imagine.** Base CVSS 3.1 metrics and severity strictly on verified impact and demonstrated preconditions.
2. **Never rate Critical or High on unproven chains.** Do not escalate a Low/Medium weakness based on hypothetical second-stage issues that were not demonstrated.
3. **Account for real preconditions.** Required privileges (`PR:L` / `PR:H`), user interaction (`UI:R`), non-default configuration, or network adjacency (`AV:A` / `AV:L`) must be reflected in the CVSS vector.
4. **Downgrade constrained findings instead of deleting them.** If a real weakness is mitigated to Low or Info by defense-in-depth controls, document the mitigating control in `counterevidence` and assign the calibrated lower rating.

## Qualitative Bands

| Severity | CVSS 3.1 | Typical Proven Impact |
| :--- | :--- | :--- |
| **Critical** | 9.0–10.0 | Unauthenticated remote code execution, full cross-tenant compromise, or direct bypass of primary authentication yielding admin/all-data access. |
| **High** | 7.0–8.9 | Authenticated privilege escalation to admin, cross-user read/write of sensitive data (BOLA/IDOR), account takeover with low friction, or internal network access to sensitive services. |
| **Medium** | 4.0–6.9 | Scoped cross-user exposure, state-changing CSRF on sensitive actions, stored/reflected client-side script execution with realistic trigger, or privilege boundary bypass limited to narrow functionality. |
| **Low** | 0.1–3.9 | Hard-to-exploit weaknesses, self-only impact, open redirects without token theft, verbose error disclosures without secrets, or partial bypasses constrained by compensating controls. |
| **Info** | 0.0 | Defense-in-depth hardening recommendations (missing headers, cookie flags without exploit path, version banners). |

## CVSS 3.1 Checklist

Provide `cvss_breakdown` (`AV`, `AC`, `PR`, `UI`, `S`, `C`, `I`, `A`) in `report_finding` whenever possible so Sentry computes the canonical vector and score deterministically:
- `S:C` (Scope Changed) applies only when the vulnerable component impacts a *different* security authority (e.g., server bug executing in a victim's browser origin, or container escape to host).
- `C:H` / `I:H` / `A:H` require total or critical loss of confidentiality, integrity, or availability, not exposure of a single non-sensitive field.

<!-- Adapted from Strix severity calibration methodology (Apache-2.0, Copyright 2025 OmniSecure Inc.) for Sentry. -->
