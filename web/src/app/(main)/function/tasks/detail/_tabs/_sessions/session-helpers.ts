import { BrainIcon, HistoryIcon, RadioIcon, UserIcon } from "lucide-react";

import type { Activity, Session, SessionStatus, TaskLLMResolution, TaskNode, TaskStatus } from "@/lib/types";

export const PAGE = 200; // history page size
export const SYSTEM_SCAN_PAGE = 500; // generic activity pages scanned to recover sparse system audit events
export const MAX_KEEP = 4000; // per-session in-memory cap; older pages re-fetched on scroll-up
export const STREAM_WINDOW_MS = 5000; // "live" = activity seen within this window
export const MAX_WORKER_MESSAGE_CHARS = 4000;

export function isTerminalTaskStatus(status?: TaskStatus): boolean {
  return status === "done" || status === "failed" || status === "timeout";
}

// resolutionLabel names the LLM a session runs on. The badge shows this alone and
// keeps the model id in its tooltip. Env-backed configs can arrive without a name,
// so fall back to the model id rather than rendering an empty badge.
export function resolutionLabel(r: TaskLLMResolution): string {
  return r.name || r.model || "Unnamed config";
}

export function newWorkerMessageRequestID(): string {
  return (
    globalThis.crypto?.randomUUID?.() ??
    `worker-message-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 12)}`
  );
}

export function workerMessageCharCount(value: string): number {
  return Array.from(value).length;
}

// One session's lazily-loaded, reverse-paginated cache. `lastTs`/`unread` are kept
// live even for sessions that were never opened, so the list shows liveness + unread
// without holding their full history.
export type SessionState = {
  items: Activity[];
  loaded: boolean;
  loading: boolean;
  loadingMore: boolean;
  hasMore: boolean; // older history remains above the loaded window
  earliestSeq: number; // earliest loaded id — reverse-pagination anchor
  unread: number;
  lastTs: string; // most-recent activity time (drives live badge; updated even when unloaded)
  error?: string;
};

export type SessionStore = Record<string, SessionState>;

export type SessionMetaEntry = {
  title: string;
  json: unknown;
  deleted: boolean;
  deleteReason: string;
};

export function emptyState(): SessionState {
  return {
    items: [],
    loaded: false,
    loading: false,
    loadingMore: false,
    hasMore: false,
    earliestSeq: 0,
    unread: 0,
    lastTs: "",
  };
}

// sessionKeyOf routes an activity to its stable session key. worker="planner" covers
// BOTH the Goal Agent's round-0 decomposition and the Planner (single Plan session).
export function sessionKeyOf(a: Activity): string {
  if (a.worker === "system" || a.kind === "llm_switch" || a.kind === "llm_failover") return "system";
  if (a.worker === "mainagent") return `main:${a.main_seg ?? 0}`; // one key per conversation segment
  if (a.worker === "planner") return "plan";
  if (a.intent_id) return `intent:${a.intent_id}`;
  return "unknown";
}

// mergeBySeq unions two activity lists by seq (dedup) in ascending seq order. Every
// data source — latest page, older page, SSE compensation, live tail — goes through
// this, so history responses can never clobber live records received meanwhile.
export function mergeBySeq(current: Activity[], incoming: Activity[]): Activity[] {
  if (!incoming.length) return current;
  const bySeq = new Map<number, Activity>();
  for (const a of current) bySeq.set(a.seq, a);
  for (const a of incoming) bySeq.set(a.seq, a);
  return [...bySeq.values()].sort((p, q) => p.seq - q.seq);
}

// fmtDuration renders an elapsed milliseconds span compactly (90s → 1m30s).
export function fmtDuration(ms: number): string {
  const s = Math.floor(ms / 1000);
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m${String(s % 60).padStart(2, "0")}s`;
  const h = Math.floor(m / 60);
  return `${h}h${String(m % 60).padStart(2, "0")}m`;
}

export const roleMeta = {
  mainagent: { label: "Main Agent", icon: UserIcon },
  planner: { label: "Planner", icon: BrainIcon },
  worker: { label: "Workers", icon: RadioIcon },
  system: { label: "System audit", icon: HistoryIcon },
} as const;

// A main-agent session is one resettable conversation segment. Segment 0 is the
// original session; "New session" creates further segments (seq 1,2,…) so the agent
// starts on a clean transcript while the task's graph/assets/goal stay shared.
export const mainSessionId = (seg: number) => `s-main-${seg}`;
export const mainSessionKey = (seg: number) => `main:${seg}`;
export const mainSessionTitle = (seg: number) => `Main Agent · Session #${seg + 1}`;
export const MAIN_ID = mainSessionId(0);
export const MAIN_SESSION: Session = {
  id: MAIN_ID,
  role: "mainagent",
  title: mainSessionTitle(0),
  status: "running",
  live: true,
  last_activity: "",
  seg: 0,
};

export const PLANNER_ID = "s-planner";
export const PLANNER_SESSION: Session = {
  id: PLANNER_ID,
  role: "planner",
  title: "Planner · situational assessment",
  status: "running",
  live: true,
  last_activity: "",
};

export const SYSTEM_ID = "s-system";
export const SYSTEM_SESSION: Session = {
  id: SYSTEM_ID,
  role: "system",
  title: "System events · LLM failover",
  status: "done",
  live: false,
  last_activity: "",
};

// keyForSession maps a UI Session → its stable store key (main:<seg> | plan | intent:<id>).
export function keyForSession(s: Session): string {
  if (s.role === "mainagent") return `main:${s.seg ?? 0}`;
  if (s.role === "planner") return "plan";
  if (s.role === "system") return "system";
  return `intent:${s.intent_id}`;
}

// Map an exploration intent (TaskNode) state → a session status the UI renders.
export function intentStatus(state: string): SessionStatus {
  switch (state) {
    case "done":
      return "done";
    case "blocked":
      return "blocked";
    case "exhausted":
      return "exhausted";
    case "stopped":
      return "stopped";
    case "paused":
      return "paused";
    case "open": // unclaimed, distinct from running
      return "pending";
    case "deleted": // user soft-delete
      return "deleted";
    default: // running
      return "running";
  }
}

// Derive worker sessions from running/open intents — there is no backend
// sessions endpoint, so intents (≈ worker units) are the closest real source.
export function intentToSession(n: TaskNode): Session {
  const label = (n.payload ?? "").trim();
  const state = intentStatus(n.state);
  return {
    id: n.id,
    role: "worker",
    title: label || `Intent ${n.id}`,
    status: state,
    live: !n.inherited && state === "running",
    last_activity: n.ts,
    intent_id: n.id,
    source_task_id: n.source_task_id,
    inherited: n.inherited,
  };
}

export function truncateWorkerAssetLabel(value: string, maxChars = 30): string {
  const chars = Array.from(value.trim());
  if (chars.length <= maxChars) return chars.join("");
  return `${chars.slice(0, Math.max(0, maxChars - 1)).join("")}…`;
}

export function isRecentTimestamp(ts?: string, windowMs = STREAM_WINDOW_MS): boolean {
  if (!ts) return false;
  const parsed = Date.parse(ts);
  return parsed > 0 && Date.now() - parsed < windowMs;
}

export function computeActivityBounds(activity: Activity[]): { min: number; max: number } | null {
  let min = Infinity;
  let max = 0;
  for (const a of activity) {
    const t = Date.parse(a.ts);
    if (!Number.isFinite(t)) continue;
    if (t < min) min = t;
    if (t > max) max = t;
  }
  if (!Number.isFinite(min) || max === 0) return null;
  return { min, max };
}

// startVisibilityPoll runs a promise-returning poll on an interval with an
// in-flight guard and automatic pause when document.hidden is true. Returning
// to a visible tab triggers an immediate catch-up fetch.
export function startVisibilityPoll(
  task: (isAlive: () => boolean) => Promise<unknown>,
  intervalMs: number,
  immediate = true,
): () => void {
  let disposed = false;
  let inFlight = false;
  const isAlive = () => !disposed;

  const run = () => {
    if (disposed || inFlight) return;
    if (typeof document !== "undefined" && document.hidden) return;
    inFlight = true;
    void Promise.resolve()
      .then(() => task(isAlive))
      .catch(() => {
        // Polling is best-effort; callers handle errors internally and the next interval retries.
      })
      .finally(() => {
        inFlight = false;
      });
  };

  const onVisibilityChange = () => {
    if (typeof document !== "undefined" && !document.hidden) run();
  };

  if (immediate) run();
  const timer = setInterval(run, intervalMs);
  if (typeof document !== "undefined") {
    document.addEventListener("visibilitychange", onVisibilityChange);
  }

  return () => {
    disposed = true;
    clearInterval(timer);
    if (typeof document !== "undefined") {
      document.removeEventListener("visibilitychange", onVisibilityChange);
    }
  };
}
