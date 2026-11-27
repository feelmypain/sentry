"use client";

import * as React from "react";

import { ClockIcon, Loader2Icon } from "lucide-react";

import { fmtDuration, STREAM_WINDOW_MS } from "./session-helpers";

// useRecentLive returns true while `lastTs` is within `windowMs` of now, using a
// single expiring setTimeout instead of a repeating interval. When idle or stale,
// zero timers run.
export function useRecentLive(lastTs?: string, windowMs = STREAM_WINDOW_MS): boolean {
  const [recent, setRecent] = React.useState(false);

  React.useEffect(() => {
    if (!lastTs) {
      setRecent(false);
      return;
    }
    const parsed = Date.parse(lastTs);
    if (!Number.isFinite(parsed) || parsed <= 0) {
      setRecent(false);
      return;
    }
    const remaining = windowMs - (Date.now() - parsed);
    if (remaining <= 0) {
      setRecent(false);
      return;
    }
    setRecent(true);
    const timer = setTimeout(() => setRecent(false), remaining + 50);
    return () => clearTimeout(timer);
  }, [lastTs, windowMs]);

  return recent;
}

export function LivenessBadge({
  live,
  lastTs,
  windowMs = STREAM_WINDOW_MS,
}: {
  live?: boolean;
  lastTs?: string;
  windowMs?: number;
}) {
  const recent = useRecentLive(live === undefined ? lastTs : undefined, windowMs);
  const active = live ?? recent;
  if (!active) return null;
  return (
    <span className="inline-flex items-center gap-1 rounded bg-blue-500/15 px-1.5 py-0.5 text-[10px] font-medium text-blue-600 dark:text-blue-400">
      <span className="size-1 animate-pulse rounded-full bg-blue-500" />
      Live
    </span>
  );
}

export function LivenessSpinner({
  live,
  lastTs,
  windowMs = STREAM_WINDOW_MS,
}: {
  live?: boolean;
  lastTs?: string;
  windowMs?: number;
}) {
  const recent = useRecentLive(live === undefined ? lastTs : undefined, windowMs);
  const active = live ?? recent;
  if (!active) return <span className="size-3.5 shrink-0" />;
  return <Loader2Icon className="size-3.5 animate-spin text-blue-500" />;
}

// RelativeTick isolates the 1.5s liveness tick strictly inside this tiny leaf
// component so live run-duration updates never re-render the parent SessionsTab.
export function RelativeTick({
  startMs,
  endMs,
  live,
  lastTs,
}: {
  startMs: number;
  endMs: number;
  live?: boolean;
  lastTs?: string;
}) {
  const recent = useRecentLive(live === undefined ? lastTs : undefined);
  const active = live ?? recent;
  const [now, setNow] = React.useState(() => Date.now());

  React.useEffect(() => {
    if (!active) return;
    setNow(Date.now());
    const sync = () => {
      if (typeof document !== "undefined" && document.hidden) return;
      setNow(Date.now());
    };
    const timer = setInterval(sync, 1500);
    if (typeof document !== "undefined") {
      document.addEventListener("visibilitychange", sync);
    }
    return () => {
      clearInterval(timer);
      if (typeof document !== "undefined") {
        document.removeEventListener("visibilitychange", sync);
      }
    };
  }, [active]);

  const elapsed = Math.max(0, (active ? now : endMs) - startMs);

  return (
    <span className="inline-flex items-center gap-1 tabular-nums" title="Run duration (first step → last step)">
      <ClockIcon className="size-3" />
      {fmtDuration(elapsed)}
    </span>
  );
}
