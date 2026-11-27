---
name: api-spec-testing
description: Systematic security verification from OpenAPI, Swagger, Postman, or GraphQL specifications across endpoints, methods, and roles.
license: Apache-2.0
---

# API Specification Security Testing

Use this workflow whenever an OpenAPI/Swagger document, Postman collection, or machine-readable route list is discovered or provided.

## 1. Extract & Normalize the Surface

- Parse the spec using Python in the intent working directory rather than reading raw multi-thousand-line JSON/YAML manually.
- Enumerate every `(method, path, auth_scheme, parameters, request_body_schema, response_schema)` tuple.
- Record discovered hosts and API endpoints via `insert_assets` and cross-check live observed routes using `traffic_sitemap`.

## 2. Check Specification vs. Runtime Drift

- Compare security definitions (`securitySchemes`, per-operation `security: []`) against actual runtime enforcement.
- Test undocumented HTTP methods (e.g., `PUT`, `PATCH`, `DELETE`, `HEAD`, `OPTIONS`) on documented resource paths.
- Inspect deprecated or versioned prefixes (`/v1`, `/v2`, `/internal`, `/admin`) referenced in schemas or server URLs.

## 3. Systematic Verification Matrix

For each high-value operation group:
1. **Unauthenticated access**: Repeat a captured valid request via `traffic_repeat` with `Authorization`/`Cookie` removed.
2. **Cross-user / cross-tenant isolation**: Create or register test objects with `register_test_object` under User A, then test access/modification as User B.
3. **Schema & field boundaries**: Check read-only or privileged model properties (`role`, `owner`, `tenant_id`, `status`, `price`, `permissions`) declared in response schemas when sent in write requests.
4. **Input & state invariants**: Verify numeric bounds (negative/zero quantities), pagination/limit ceilings, and multi-step workflow ordering.

## 4. Track Coverage

Record each tested `(endpoint_group, risk_area)` in `record_coverage` so unverified API groups remain visible to the planner.

<!-- Adapted from Strix api_spec_testing methodology (Apache-2.0, Copyright 2025 OmniSecure Inc.) for Sentry. -->
