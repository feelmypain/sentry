---
name: baas-cloud-review
description: Security posture checklist for Supabase, Firebase, AWS, and Kubernetes environments covering RLS, storage, IAM, and RBAC boundaries.
license: Apache-2.0
---

# BaaS & Cloud Security Posture Review

Use this checklist when targets integrate Supabase, Firebase, AWS, or Kubernetes infrastructure.

## Supabase

- **Row-Level Security (RLS)**: Verify RLS is enabled on every exposed `public` schema table and audit `SELECT`/`INSERT`/`UPDATE`/`DELETE` policies with both `anon` and authenticated user JWTs.
- **PostgREST & RPC**: Inspect exposed PostgREST OpenAPI definitions and `SECURITY DEFINER` RPC functions for missing tenant/role checks.
- **Storage & Edge Functions**: Audit bucket policies for cross-user object reads/writes and check Edge Functions for JWT verification and `service_role` key isolation.

## Firebase

- **Firestore / RTDB Rules**: Verify rules enforce `request.auth != null`, ownership checks (`resource.data.owner == request.auth.uid`), and write-field whitelists (`request.resource.data.keys()`).
- **Storage & Cloud Functions**: Audit Cloud Storage access rules and callable/HTTP Cloud Functions for auth context verification.

## AWS & Kubernetes

- **Cloud Metadata & Storage**: Check IMDSv2 enforcement where applicable, S3/GCS bucket ACLs and signed-URL scoping, and least-privilege IAM roles (no wildcard `iam:*` / `sts:AssumeRole` trust gaps).
- **Kubernetes**: Review namespace isolation, ServiceAccount token auto-mounting, ClusterRole/RoleBinding over-privileging, NetworkPolicies, and exposed kubelet/dashboard/metrics endpoints.

## Reporting

Distinguish intentionally public client keys (e.g., Supabase `anon` key or Firebase web config) from real authorization failures; only report findings with verified unauthorized data or state access.

<!-- Adapted from Strix BaaS/cloud playbooks (Apache-2.0, Copyright 2025 OmniSecure Inc.) for Sentry. -->
