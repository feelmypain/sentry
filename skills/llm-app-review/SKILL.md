---
name: llm-app-review
description: Security assessment checklist for LLM-powered and agentic applications covering prompt boundaries, tool authorization, RAG isolation, and output handling.
license: Apache-2.0
---

# LLM & Agentic Application Security Review

Use this checklist when auditing chatbots, RAG pipelines, copilot features, MCP integrations, or autonomous agent workflows (OWASP LLM Top 10).

## 1. Trust Boundaries & Data Isolation

- **Indirect Input Isolation**: Identify every untrusted data source concatenated into prompts (uploaded files, web pages, emails, tickets, database records, RAG chunks, tool outputs).
- **Multi-Tenant RAG / Memory Scoping**: Verify vector search and memory retrieval filter strictly by the caller's tenant/user identity *before* context assembly.
- **Secret & System-Context Exposure**: Check whether API keys, internal credentials, or cross-user records are injected into model context or tool environments accessible to user prompts.

## 2. Tool Calling & Excessive Agency

- Audit every tool exposed to the model: verify server-side authorization checks the **authenticated user's permissions** on every tool execution rather than trusting model-supplied parameters (`user_id`, `tenant_id`, file paths, URLs).
- Check whether destructive or high-impact tools require explicit human confirmation or policy guardrails.
- Verify MCP / plugin integrations enforce strict allowlists, input validation, and sandboxing.

## 3. Output Handling & Resource Controls

- Check where model outputs are rendered (HTML/Markdown sanitization against client-side script execution) or passed downstream (SQL, shell, template engines, HTTP clients).
- Verify per-user rate limits, token/turn caps, and recursion limits against unbounded resource consumption.

## 4. Severity Calibration

Focus findings on concrete security impact (unauthorized data access, cross-tenant leakage, unauthorized tool action, downstream injection) rather than benign prompt text echoing.

<!-- Adapted from Strix llm-applications & agentic-system-security playbooks (Apache-2.0, Copyright 2025 OmniSecure Inc.) for Sentry. -->
