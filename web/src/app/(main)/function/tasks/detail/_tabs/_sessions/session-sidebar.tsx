"use client";

import * as React from "react";

import {
  ChevronDownIcon,
  CircleCheckIcon,
  CircleSlashIcon,
  CircleXIcon,
  ClockIcon,
  Loader2Icon,
  PauseIcon,
  PlusIcon,
  RotateCwIcon,
  ShieldAlertIcon,
  Trash2Icon,
  WifiOffIcon,
  ZapOffIcon,
} from "lucide-react";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { ScrollArea } from "@/components/ui/scroll-area";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { fmtTokens } from "@/lib/format";
import { MOCK } from "@/lib/mock/enabled";
import type { Session, SessionStatus, TokenTotal } from "@/lib/types";
import { cn } from "@/lib/utils";

import { LivenessBadge, LivenessSpinner } from "./liveness-badge";
import { keyForSession, roleMeta, type SessionMetaEntry, type SessionStore } from "./session-helpers";

// statusIcon maps a session status to its icon. Worker terminal states are
// distinct & color-coded: done (green check circle) / cancel-stop (amber slash circle) / error (red x circle) /
// steps exhausted (violet). running = blue spinner, pending (unclaimed) = gray clock.
export function statusIcon(status: SessionStatus) {
  switch (status) {
    case "running": // running
      return <Loader2Icon className="size-3.5 animate-spin text-blue-500" />;
    case "paused":
      return <PauseIcon className="size-3.5 text-amber-500" />;
    case "pending": // unclaimed (open intent)
      return <ClockIcon className="size-3.5 text-muted-foreground" />;
    case "done": // done
      return <CircleCheckIcon className="size-3.5 text-emerald-500" />;
    case "stopped": // canceled/stopped (terminated by planner)
      return <CircleSlashIcon className="size-3.5 text-amber-500" />;
    case "blocked": // error
      return <CircleXIcon className="size-3.5 text-red-500" />;
    case "exhausted": // steps exhausted (hit max_turns)
      return <ZapOffIcon className="size-3.5 text-violet-500" />;
    case "deleted": // user soft-delete
      return <CircleSlashIcon className="size-3.5 text-muted-foreground" />;
  }
}

export const TokenMetrics = React.forwardRef<
  HTMLSpanElement,
  React.ComponentPropsWithoutRef<"span"> & {
    input: number;
    cache: number;
    output: number;
    labels?: "short" | "long";
  }
>(({ input, cache, output, labels = "short", className, ...props }, ref) => {
  const names = labels === "short" ? ["in", "cache", "out"] : ["input", "cache", "output"];
  const values = [input, cache, output];
  return (
    <span
      ref={ref}
      className={cn("inline-flex min-w-0 flex-wrap items-center gap-1 text-muted-foreground", className)}
      {...props}
    >
      {values.map((value, index) => (
        <React.Fragment key={names[index]}>
          <span>{names[index]}</span>
          <Badge variant="secondary" className="h-5 px-1.5 font-mono tabular-nums">
            {fmtTokens(value)}
          </Badge>
        </React.Fragment>
      ))}
    </span>
  );
});
TokenMetrics.displayName = "TokenMetrics";

function SessionItem({
  s,
  active,
  displayTitle,
  hasPending,
  unread,
  lastTs,
  onClick,
  onCancel,
  controlling,
  deleted,
}: {
  s: Session;
  active: boolean;
  displayTitle: string;
  hasPending?: boolean;
  unread?: number;
  lastTs?: string;
  onClick: () => void;
  onCancel?: () => void;
  controlling?: boolean;
  deleted?: boolean;
}) {
  let icon: React.ReactNode;
  if (deleted) {
    icon = <Trash2Icon className="size-3.5 text-destructive" />;
  } else if (s.role === "worker") {
    icon = statusIcon(s.status);
  } else if (s.role === "planner") {
    icon = <LivenessSpinner lastTs={lastTs} />;
  } else {
    icon = <LivenessSpinner live={s.live} />;
  }

  const cancellable =
    s.role === "worker" &&
    !s.inherited &&
    !deleted &&
    // pending = unclaimed (open) intent; along with running/paused, these can be deleted.
    (s.status === "running" || s.status === "paused" || s.status === "pending");

  return (
    <div
      className={cn(
        "group/session flex w-full items-center rounded-md transition-colors",
        active ? "bg-accent text-accent-foreground" : "hover:bg-accent/50",
      )}
    >
      <button
        type="button"
        onClick={onClick}
        className="flex min-w-0 flex-1 items-center gap-1 px-2 py-1.5 text-left text-sm"
      >
        {icon}
        {s.intent_id && (
          <span className="shrink-0 rounded bg-muted px-1 py-0.5 font-mono text-[10px] tabular-nums text-muted-foreground">
            #{s.intent_id}
          </span>
        )}
        {s.inherited && s.source_task_id && (
          <Badge variant="outline" className="shrink-0">
            Source #{s.source_task_id}
          </Badge>
        )}
        <span
          className={cn("min-w-0 flex-1 truncate text-sm font-medium", deleted && "text-muted-foreground line-through")}
        >
          {displayTitle}
        </span>
        {deleted && (
          <Badge variant="outline" className="shrink-0 border-destructive/40 text-destructive">
            Deleted
          </Badge>
        )}
        {hasPending && <ShieldAlertIcon className="size-3.5 shrink-0 text-amber-500" />}
        {!active && unread ? (
          <span className="inline-flex min-w-4 items-center justify-center rounded-full bg-blue-500/15 px-1 text-[10px] font-medium tabular-nums text-blue-600 dark:text-blue-400">
            {unread > 99 ? "99+" : unread}
          </span>
        ) : null}
        {s.role === "planner" ? <LivenessBadge lastTs={lastTs} /> : <LivenessBadge live={s.live} />}
      </button>
      {cancellable && (
        <div className="flex shrink-0 items-center gap-0.5 pr-1 opacity-100 sm:opacity-0 sm:transition-opacity sm:group-hover/session:opacity-100 sm:group-focus-within/session:opacity-100">
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            onClick={onCancel}
            disabled={controlling}
            title="Delete this intent (reason required, optional soft/hard delete)"
            aria-label="Delete this intent (reason required, optional soft/hard delete)"
            className="text-destructive hover:text-destructive"
          >
            <Trash2Icon />
          </Button>
        </div>
      )}
    </div>
  );
}

export function SessionSidebar({
  listOpen,
  onToggleListOpen,
  activeDisplayTitle,
  hiddenUnread,
  sseLive,
  taskTokens,
  grouped,
  activeId,
  sessionMeta,
  store,
  hasPendingForSession,
  controllingIntent,
  creatingMain,
  onRequestNewMain,
  onSelectSession,
  onCancelIntent,
  intentsHasMore,
  loadingOlderIntents,
  onLoadOlderIntents,
  mainLoaded,
  hasWorkerSessions,
}: {
  listOpen: boolean;
  onToggleListOpen: () => void;
  activeDisplayTitle: string;
  hiddenUnread: number;
  sseLive: boolean;
  taskTokens: TokenTotal | null;
  grouped: {
    mainagent: Session[];
    planner: Session[];
    worker: Session[];
    system: Session[];
  };
  activeId: string;
  sessionMeta: Map<string, SessionMetaEntry>;
  store: SessionStore;
  hasPendingForSession: (s: Session) => boolean;
  controllingIntent: string | null;
  creatingMain: boolean;
  onRequestNewMain: () => void;
  onSelectSession: (s: Session) => void;
  onCancelIntent: (s: Session) => void;
  intentsHasMore: boolean;
  loadingOlderIntents: boolean;
  onLoadOlderIntents: () => void;
  mainLoaded: boolean;
  hasWorkerSessions: boolean;
}) {
  return (
    <div className="flex min-h-0 flex-col overflow-hidden rounded-lg border bg-card">
      <div className="border-b px-3 py-2">
        <div className="flex items-center justify-between gap-2">
          <button
            type="button"
            onClick={onToggleListOpen}
            aria-expanded={listOpen}
            aria-controls="session-list-panel"
            className="flex min-w-0 flex-1 items-center gap-1 text-left text-xs font-medium text-muted-foreground lg:pointer-events-none"
          >
            <ChevronDownIcon
              className={cn("size-3.5 shrink-0 transition-transform lg:hidden", !listOpen && "-rotate-90")}
            />
            <span className="shrink-0">Sessions</span>
            {!listOpen && (
              <>
                <span className="min-w-0 truncate text-foreground lg:hidden" title={activeDisplayTitle}>
                  · {activeDisplayTitle}
                </span>
                {hiddenUnread > 0 && (
                  <span className="inline-flex min-w-4 shrink-0 items-center justify-center rounded-full bg-blue-500/15 px-1 text-[10px] font-medium tabular-nums text-blue-600 lg:hidden dark:text-blue-400">
                    {hiddenUnread > 99 ? "99+" : hiddenUnread}
                  </span>
                )}
              </>
            )}
          </button>
          {!MOCK && (
            <span
              className={cn(
                "inline-flex items-center gap-1 text-[10px]",
                sseLive ? "text-emerald-500" : "text-amber-500",
              )}
              title={
                sseLive
                  ? "Live connection OK"
                  : "Live connection lost, reconnecting automatically (history still visible)"
              }
            >
              {sseLive ? (
                <>
                  <span className="size-1 animate-pulse rounded-full bg-emerald-500" />
                  Live
                </>
              ) : (
                <>
                  <WifiOffIcon className="size-3" />
                  Reconnecting
                </>
              )}
            </span>
          )}
        </div>
        {taskTokens && (
          <Tooltip>
            <TooltipTrigger asChild>
              <div className="mt-2 flex min-w-0 flex-wrap items-center gap-1 text-xs text-muted-foreground">
                <span>Task total</span>
                <span>·</span>
                <TokenMetrics
                  input={taskTokens.input_tokens}
                  cache={taskTokens.cache_read_tokens}
                  output={taskTokens.output_tokens}
                />
              </div>
            </TooltipTrigger>
            <TooltipContent>
              Input {taskTokens.input_tokens.toLocaleString()} · Output {taskTokens.output_tokens.toLocaleString()} ·
              Cache read {taskTokens.cache_read_tokens.toLocaleString()} · Cache write{" "}
              {taskTokens.cache_write_tokens.toLocaleString()}
            </TooltipContent>
          </Tooltip>
        )}
      </div>
      <ScrollArea
        id="session-list-panel"
        type="auto"
        className={cn("min-h-0 flex-1 [&_[data-slot=scroll-area-viewport]>div]:block!", !listOpen && "max-lg:hidden")}
      >
        <div className="flex w-full flex-col gap-3 p-2">
          {(["mainagent", "planner", "system", "worker"] as const).map((role) => {
            const items = grouped[role];
            if (!items.length) return null;
            const Meta = roleMeta[role];
            return (
              <div key={role} className="flex flex-col gap-0.5">
                <div className="flex items-center gap-1.5 px-2 py-1 text-xs font-medium text-muted-foreground">
                  <Meta.icon className="size-3.5" />
                  {Meta.label}
                  {role === "mainagent" && (
                    <button
                      type="button"
                      onClick={onRequestNewMain}
                      disabled={creatingMain}
                      title="New Main Agent session (clears context, task state preserved)"
                      aria-label="New Main Agent session"
                      className="ml-auto flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-muted-foreground hover:bg-accent/60 hover:text-foreground disabled:opacity-50"
                    >
                      {creatingMain ? (
                        <Loader2Icon className="size-3.5 animate-spin" />
                      ) : (
                        <PlusIcon className="size-3.5" />
                      )}
                      New
                    </button>
                  )}
                </div>
                {items.map((s) => {
                  const meta = s.role === "worker" ? sessionMeta.get(s.id) : undefined;
                  const state = store[keyForSession(s)];
                  return (
                    <SessionItem
                      key={s.id}
                      s={s}
                      active={s.id === activeId}
                      displayTitle={meta?.title ?? s.title}
                      hasPending={hasPendingForSession(s)}
                      unread={state?.unread}
                      lastTs={state?.lastTs}
                      onClick={() => onSelectSession(s)}
                      controlling={controllingIntent === s.intent_id}
                      deleted={meta?.deleted}
                      onCancel={() => onCancelIntent(s)}
                    />
                  );
                })}
                {role === "worker" && intentsHasMore && (
                  <button
                    type="button"
                    onClick={onLoadOlderIntents}
                    disabled={loadingOlderIntents}
                    className="mt-0.5 flex items-center justify-center gap-1 rounded-md px-2 py-1 text-xs text-muted-foreground hover:bg-accent/50"
                  >
                    {loadingOlderIntents ? (
                      <Loader2Icon className="size-3.5 animate-spin" />
                    ) : (
                      <RotateCwIcon className="size-3.5" />
                    )}
                    Load earlier workers
                  </button>
                )}
              </div>
            );
          })}
          {mainLoaded && !hasWorkerSessions && (
            <div className="px-2 py-1 text-xs text-muted-foreground">No worker sessions yet.</div>
          )}
        </div>
      </ScrollArea>
    </div>
  );
}
