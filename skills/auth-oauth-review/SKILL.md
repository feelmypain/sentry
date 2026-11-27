---
name: auth-oauth-review
description: Security audit checklist for session lifecycle, JWT validation, OAuth 2.0/OIDC (RFC 9700), SSO account linking, and Auth0 flows.
license: Apache-2.0
---

# Authentication, Session, JWT & OAuth Review

Use this checklist when auditing login, password reset, MFA, JWT tokens, OAuth 2.0 / OIDC, or external identity provider integrations.

## 1. Session & Credential Lifecycle

- Verify session invalidation on **logout**, **password change**, **password reset**, **account disable**, and **role downgrade** (replay an old captured token via `traffic_repeat`).
- Check login, password reset, OTP/MFA, and signup endpoints for rate limiting, lockout behavior, account enumeration differentials, and reset-token single-use/expiration enforcement.
- Audit cookie attributes (`HttpOnly`, `Secure`, `SameSite`, `Domain`, `Path`) and verify session fixation protection on login.

## 2. JWT & Token Validation

- Decode observed tokens to inspect header (`alg`, `kid`, `jku`, `x5u`) and claims (`iss`, `aud`, `sub`, `exp`, `nbf`, `scope`, `role`).
- Verify the server enforces an explicit allowed algorithm list, validates signature on every endpoint (including WebSocket/SSE and secondary microservices), rejects expired tokens, and checks `iss`/`aud` claims strictly.
- Check whether `kid` or key-lookup parameters are strictly whitelisted against known key IDs.

## 3. OAuth 2.0 / OIDC (RFC 9700)

- **Redirect URI validation**: Confirm exact-match registration (no open substring, wildcard subdomain, path traversal, or scheme mismatches).
- **CSRF & session binding**: Confirm `state` (and OIDC `nonce`) is unpredictable, bound to the user's browser session, and invalidated on first use.
- **PKCE**: Verify authorization code flows enforce `S256` PKCE and bind `code_verifier` on token exchange.
- **Account linking & email verification**: Verify third-party IdP login never auto-merges into an existing local account solely on an unverified email claim.
- **Auth0 / IdP tenants**: Check allowed callback/logout URLs, silent-auth origins, audience enforcement on resource APIs, and custom claim namespaces.

## 4. Evidence & Coverage

Use `traffic_search` / `traffic_get` to bind baseline and proof exchanges to `report_finding`, and log verified controls via `record_coverage`.

<!-- Adapted from Strix authentication/OAuth/Auth0 playbooks (Apache-2.0, Copyright 2025 OmniSecure Inc.) for Sentry. -->
