import type { PermissionKey } from "@/lib/types";

export interface PermissionDef {
  key: PermissionKey;
  label: string;
  description: string;
}

export interface PermissionGroup {
  id: string;
  label: string;
  description: string;
  items: PermissionDef[];
}

export const PERMISSION_GROUPS: readonly PermissionGroup[] = [
  {
    id: "operations",
    label: "Operations",
    description: "Run assessments, chat with agents, and triage results.",
    items: [
      {
        key: "tasks:run",
        label: "Run tasks",
        description: "Create, pause, resume, and delete tasks.",
      },
      {
        key: "chat:use",
        label: "Use chat",
        description: "Start and manage agent chat sessions.",
      },
      {
        key: "findings:manage",
        label: "Manage findings",
        description: "Review, edit, retest, and export findings.",
      },
      {
        key: "assets:manage",
        label: "Manage assets",
        description: "Add, edit, sync, and delete companies and assets.",
      },
    ],
  },
  {
    id: "workspace",
    label: "Workspace & Observability",
    description: "Work with isolated files and inspect recorded telemetry.",
    items: [
      {
        key: "workspace:write",
        label: "Edit workspace files",
        description: "Upload, edit, and delete files in the isolated workspace.",
      },
      {
        key: "traffic:view",
        label: "View traffic",
        description: "Inspect recorded HTTP traffic, tool runs, and LLM calls.",
      },
      {
        key: "logs:view",
        label: "View logs",
        description: "Read backend service logs.",
      },
    ],
  },
  {
    id: "administration",
    label: "Administration",
    description: "Configure platform models, agents, guardrails, and accounts.",
    items: [
      {
        key: "models:manage",
        label: "Manage models",
        description: "Configure LLM profiles, failover pools, and retry policies.",
      },
      {
        key: "agents:manage",
        label: "Manage agents, tools, skills & MCP",
        description: "Edit agents, custom tools, skills, and MCP servers.",
      },
      {
        key: "guardrails:manage",
        label: "Manage guardrails & alerts",
        description: "Configure intercept rules, approvals, and notifications.",
      },
      {
        key: "settings:manage",
        label: "Manage settings & updates",
        description: "Change runtime switches, proxies, and release updates.",
      },
      {
        key: "users:manage",
        label: "Manage users & permissions",
        description: "Create accounts, edit permissions, and inspect user activity.",
      },
    ],
  },
];

export const ALL_PERMISSIONS: readonly PermissionKey[] = PERMISSION_GROUPS.flatMap((group) =>
  group.items.map((item) => item.key),
);

export const DEFAULT_USER_PERMISSIONS: readonly PermissionKey[] = [
  "tasks:run",
  "chat:use",
  "findings:manage",
  "assets:manage",
  "workspace:write",
];

export const PERMISSION_LABELS: Record<string, string> = Object.fromEntries(
  PERMISSION_GROUPS.flatMap((group) => group.items.map((item) => [item.key, item.label])),
);

export interface PermissionPreset {
  id: string;
  label: string;
  permissions: readonly PermissionKey[];
}

export const PERMISSION_PRESETS: readonly PermissionPreset[] = [
  {
    id: "operator",
    label: "Standard operator",
    permissions: DEFAULT_USER_PERMISSIONS,
  },
  {
    id: "observer",
    label: "Read-only observer",
    permissions: ["traffic:view", "logs:view"],
  },
  {
    id: "admin",
    label: "Full admin",
    permissions: ALL_PERMISSIONS,
  },
];

export function formatWorkspacePath(path?: string | null): string {
  const trimmed = (path ?? "").trim();
  if (!trimmed || trimmed === "/") return "/";
  const normalized = trimmed.replace(/^\/+/, "");
  return normalized.startsWith("data/") ? normalized : `data/${normalized}`;
}
