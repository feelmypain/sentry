import {
  Activity,
  Ban,
  BellRing,
  Bot,
  Brain,
  Bug,
  ClipboardList,
  FolderOpen,
  FolderSync,
  LayoutDashboard,
  type LucideIcon,
  MessageSquare,
  Network,
  Plug,
  Radio,
  ScrollText,
  Settings2,
  ShieldAlert,
  Sparkles,
  Target,
  Terminal,
  Users,
  Wrench,
} from "lucide-react";

export type NavBadge = "new" | "soon";

export interface NavSubItem {
  id: string;
  title: string;
  url: string;
  icon?: LucideIcon;
  badge?: NavBadge;
  disabled?: boolean;
  newTab?: boolean;
  permission?: string;
}

interface NavItemBase {
  id: string;
  title: string;
  icon?: LucideIcon;
  badge?: NavBadge;
  disabled?: boolean;
  newTab?: boolean;
  permission?: string;
}

export interface NavMainLinkItem extends NavItemBase {
  url: string;
  subItems?: never;
}

export interface NavMainParentItem extends NavItemBase {
  subItems: NavSubItem[];
}

export type NavMainItem = NavMainLinkItem | NavMainParentItem;

export interface NavGroup {
  id: number;
  label?: string;
  items: NavMainItem[];
}

export interface NavTrail {
  group?: string;
  item?: { title: string; url: string };
  detail?: string;
}

export const sidebarItems: NavGroup[] = [
  {
    id: 1,
    label: "Operations",
    items: [
      { id: "dashboard", title: "Overview", url: "/dashboard", icon: LayoutDashboard },
      { id: "tasks", title: "Tasks", url: "/function/tasks", icon: Target },
      { id: "findings", title: "Findings", url: "/function/findings", icon: Bug },
      { id: "assets", title: "Assets", url: "/function/assets", icon: Network },
      { id: "chat", title: "Chat", url: "/chat", icon: MessageSquare },
    ],
  },
  {
    id: 2,
    label: "Activity",
    items: [
      { id: "traffic", title: "Traffic", url: "/function/traffic", icon: Activity, permission: "traffic:view" },
      { id: "commands", title: "Tool Runs", url: "/function/commands", icon: Terminal },
      { id: "llm-records", title: "LLM Calls", url: "/function/llm-records", icon: Radio },
      { id: "workspace", title: "Workspace", url: "/function/workspace", icon: FolderOpen },
      { id: "sync", title: "Asset Sync", url: "/function/sync", icon: FolderSync, permission: "assets:manage" },
    ],
  },
  {
    id: 3,
    label: "Guardrails",
    items: [
      { id: "approvals", title: "Approvals", url: "/system/intercept/approvals", icon: ClipboardList },
      { id: "intercept", title: "Tool Rules", url: "/system/intercept", icon: ShieldAlert },
      { id: "asset-intercept", title: "Asset Rules", url: "/system/intercept/assets", icon: Ban },
      { id: "notify", title: "Notifications", url: "/system/notify", icon: BellRing },
    ],
  },
  {
    id: 4,
    label: "Platform",
    items: [
      { id: "llm", title: "Models", url: "/system/llm", icon: Brain },
      { id: "agents", title: "Agents", url: "/system/agents", icon: Bot },
      { id: "tools", title: "Tools", url: "/system/tools", icon: Wrench },
      { id: "skills", title: "Skills", url: "/system/skills", icon: Sparkles },
      { id: "mcp", title: "MCP", url: "/system/mcp", icon: Plug },
      { id: "logs", title: "Logs", url: "/system/logs", icon: ScrollText, permission: "logs:view" },
      { id: "users", title: "Users & Access", url: "/system/users", icon: Users, permission: "users:manage" },
      { id: "settings", title: "Settings", url: "/system/settings", icon: Settings2 },
    ],
  },
];

export function normalizeNavPath(pathname: string): string {
  let decoded = pathname;
  try {
    decoded = decodeURIComponent(pathname);
  } catch {
    // Keep raw pathname when percent-encoding is malformed.
  }
  return decoded.replace(/\/+$/, "") || "/";
}

const DETAIL_TRAILS: ReadonlyArray<{ prefix: string; trail: NavTrail }> = [
  {
    prefix: "/function/tasks/",
    trail: { group: "Operations", item: { title: "Tasks", url: "/function/tasks" }, detail: "Task detail" },
  },
  {
    prefix: "/function/findings/",
    trail: { group: "Operations", item: { title: "Findings", url: "/function/findings" }, detail: "Finding detail" },
  },
  {
    prefix: "/system/agents/",
    trail: { group: "Platform", item: { title: "Agents", url: "/system/agents" }, detail: "Agent detail" },
  },
];

export function findNavTrail(pathname: string): NavTrail {
  const normalized = normalizeNavPath(pathname);

  for (const group of sidebarItems) {
    for (const item of group.items) {
      if (item.subItems) {
        const sub = item.subItems.find((s) => normalizeNavPath(s.url) === normalized);
        if (sub) {
          return { group: group.label, item: { title: sub.title, url: sub.url } };
        }
      } else if (normalizeNavPath(item.url) === normalized) {
        return { group: group.label, item: { title: item.title, url: item.url } };
      }
    }
  }

  for (const entry of DETAIL_TRAILS) {
    if (normalized.startsWith(entry.prefix)) {
      return entry.trail;
    }
  }

  return {};
}
