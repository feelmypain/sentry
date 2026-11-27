---
name: framework-web-review
description: Architecture-specific security checklist for Next.js, Spring Boot, FastAPI, Django, and NestJS web applications.
license: Apache-2.0
---

# Modern Web Framework Security Review

Load this checklist when fingerprinting identifies Next.js, Spring Boot, FastAPI, Django, or NestJS.

## Next.js (App Router & Pages Router)

- **Middleware vs. Server Auth**: Verify authorization is enforced inside Server Actions, Route Handlers, and Data Access Layers — not solely in edge middleware.
- **Server Actions & RSC**: Audit exported server actions for missing session/tenant checks and accidental serialization of sensitive fields into RSC payloads or `__NEXT_DATA__`.
- **Image/Proxy & Redirects**: Check `next.config` `remotePatterns`, rewrites, and open redirects on auth callback routes.

## Spring Boot

- **Actuator Exposure**: Check `/actuator/*` endpoints (`/env`, `/heapdump`, `/mappings`, `/beans`, `/health`) on both main and management ports.
- **Security Filter & Path Matching**: Verify Spring Security matchers align with controller path normalization (trailing slash, matrix variables, forwarded headers) and that `permitAll()` rules are not overly broad.
- **Binding & Serialization**: Check `@RequestBody` / `@ModelAttribute` DTO isolation and `@PreAuthorize` coverage on service methods.

## FastAPI / Django / NestJS

- **FastAPI**: Verify `Depends(...)` auth dependencies are attached at router or endpoint level, `response_model` strips private ORM fields, and `/docs` / `/openapi.json` exposure matches policy.
- **Django**: Check `DEBUG`, `ALLOWED_HOSTS`, CSRF middleware exemptions (`@csrf_exempt`), DRF `permission_classes` / `get_queryset()` tenant scoping, and template auto-escaping.
- **NestJS**: Verify global vs route-level `@UseGuards(...)`, `ValidationPipe({ whitelist: true, forbidNonWhitelisted: true })`, and interceptor/exception filter error hygiene.

## Verification

Cross-check live behavior with `traffic_sitemap` and `traffic_repeat`, and log per-framework checks via `record_coverage`.

<!-- Adapted from Strix framework playbooks (Apache-2.0, Copyright 2025 OmniSecure Inc.) for Sentry. -->
