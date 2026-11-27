"use client";

import * as React from "react";

import Link from "next/link";

import {
  ArrowUpIcon,
  BugIcon,
  DownloadIcon,
  ExternalLinkIcon,
  FileIcon,
  FolderIcon,
  FolderOpenIcon,
  Loader2Icon,
  LogOutIcon,
  MessageSquareIcon,
  PauseIcon,
  PlayIcon,
  RefreshCwIcon,
  TargetIcon,
  Trash2Icon,
} from "lucide-react";
import { toast } from "sonner";

import { StatusBadge } from "@/components/status-badge";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Spinner } from "@/components/ui/spinner";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from "@/components/ui/tooltip";
import { api } from "@/lib/api";
import { fmtBytes, fmtRelTime, fmtTokens } from "@/lib/format";
import type { AdminUser, AdminUserActivity, AdminWorkspaceReadResp, Task, WorkspaceEntry } from "@/lib/types";
import { cn } from "@/lib/utils";

import { formatWorkspacePath } from "./permissions";

export interface UserActivitySheetProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  username: string | null;
  initialUser: AdminUser | null;
  onMutated: () => Promise<void> | void;
}

function taskFindingsCount(task: Task): number {
  const f = task.findings;
  if (!f) return 0;
  return (f.critical ?? 0) + (f.high ?? 0) + (f.medium ?? 0) + (f.low ?? 0);
}

function taskTokenTotal(task: Task): number {
  if (!task.tokens) return 0;
  return (task.tokens.input_tokens ?? 0) + (task.tokens.output_tokens ?? 0);
}

export function UserActivitySheet({
  open,
  onOpenChange,
  username,
  initialUser,
  onMutated,
}: UserActivitySheetProps) {
  const [activity, setActivity] = React.useState<AdminUserActivity | null>(null);
  const [loading, setLoading] = React.useState(false);
  const [error, setError] = React.useState("");
  const [controllingTaskId, setControllingTaskId] = React.useState<string | null>(null);
  const [pausingAll, setPausingAll] = React.useState(false);
  const [clearingWorkspace, setClearingWorkspace] = React.useState(false);
  const [clearConfirmOpen, setClearConfirmOpen] = React.useState(false);
  const [revokingSessions, setRevokingSessions] = React.useState(false);
  const [revokeConfirmOpen, setRevokeConfirmOpen] = React.useState(false);

  // Workspace subfolder navigation + read-only preview state
  const [wsPath, setWsPath] = React.useState("");
  const [wsEntries, setWsEntries] = React.useState<WorkspaceEntry[] | null>(null);
  const [wsLoading, setWsLoading] = React.useState(false);
  const [wsError, setWsError] = React.useState("");
  const [previewOpen, setPreviewOpen] = React.useState(false);
  const [previewPath, setPreviewPath] = React.useState("");
  const [previewData, setPreviewData] = React.useState<AdminWorkspaceReadResp | null>(null);
  const [previewLoading, setPreviewLoading] = React.useState(false);
  const [previewError, setPreviewError] = React.useState("");

  const pollInFlightRef = React.useRef(false);
  const wsPathRef = React.useRef(wsPath);
  wsPathRef.current = wsPath;

  const actionInFlight = controllingTaskId !== null || pausingAll || clearingWorkspace || revokingSessions;
  const actionInFlightRef = React.useRef(actionInFlight);
  actionInFlightRef.current = actionInFlight;

  const load = React.useCallback(
    async (opts?: { silent?: boolean }) => {
      if (!username) return;
      const silent = Boolean(opts?.silent);
      if (silent) {
        if (pollInFlightRef.current) return;
        pollInFlightRef.current = true;
      } else {
        setLoading(true);
        setError("");
      }
      try {
        const data = await api.adminUserActivity(username);
        setActivity(data);
        if (wsPathRef.current === "") {
          setWsEntries(data.workspace.entries);
        }
      } catch (err) {
        if (!silent) {
          setError((err as Error).message || "Failed to load user activity");
        }
      } finally {
        if (silent) {
          pollInFlightRef.current = false;
        } else {
          setLoading(false);
        }
      }
    },
    [username],
  );

  React.useEffect(() => {
    setWsPath("");
    setWsEntries(null);
    setWsError("");
    setPreviewOpen(false);
    setPreviewPath("");
    setPreviewData(null);
    setPreviewError("");
    setRevokeConfirmOpen(false);
    if (!open || !username) {
      if (!open) {
        setActivity(null);
        setError("");
        setClearConfirmOpen(false);
      }
      return;
    }
    void load();
  }, [open, username, load]);

  const activeUser = activity?.user ?? initialUser;
  const tasks = activity?.tasks ?? [];
  const findings = activity?.findings ?? [];
  const conversations = activity?.conversations ?? [];
  const workspace = activity?.workspace;
  const workspaceDisplayPath = formatWorkspacePath(workspace?.path ?? activeUser?.workspace_path);
  const isOwnerRoot = activeUser?.role === "owner" || workspace?.path === "/" || activeUser?.workspace_path === "/";

  const runningCount = activity
    ? tasks.filter((t) => t.status === "running" || t.status === "queued").length
    : (activeUser?.tasks_running ?? 0);
  const hasLiveActivity = runningCount > 0 || conversations.some((c) => Boolean(c.running));

  // Silently poll every 5s while the sheet is open and the user has active tasks or chats.
  React.useEffect(() => {
    if (!open || !username || !hasLiveActivity) return;
    const timer = window.setInterval(() => {
      if (document.hidden || actionInFlightRef.current) return;
      void load({ silent: true });
    }, 5000);
    return () => window.clearInterval(timer);
  }, [open, username, hasLiveActivity, load]);

  const loadWorkspaceDir = React.useCallback(
    async (targetPath: string) => {
      if (!username) return;
      setWsLoading(true);
      setWsError("");
      try {
        const res = await api.adminUserWorkspaceList(username, targetPath);
        setWsPath(res.path);
        setWsEntries(res.entries);
      } catch (err) {
        setWsError((err as Error).message || "Failed to read workspace directory");
      } finally {
        setWsLoading(false);
      }
    },
    [username],
  );

  const openFilePreview = React.useCallback(
    async (entry: WorkspaceEntry) => {
      if (!username) return;
      setPreviewPath(entry.path);
      setPreviewData(null);
      setPreviewError("");
      setPreviewOpen(true);
      setPreviewLoading(true);
      try {
        const res = await api.adminUserWorkspaceRead(username, entry.path);
        setPreviewData(res);
      } catch (err) {
        setPreviewError((err as Error).message || "Failed to read file");
      } finally {
        setPreviewLoading(false);
      }
    },
    [username],
  );

  const wsCrumbs = React.useMemo(() => {
    const parts = wsPath ? wsPath.split("/").filter(Boolean) : [];
    const list: { name: string; path: string }[] = [{ name: "Root", path: "" }];
    let acc = "";
    for (const part of parts) {
      acc = acc ? `${acc}/${part}` : part;
      list.push({ name: part, path: acc });
    }
    return list;
  }, [wsPath]);

  const wsParentPath = React.useMemo(() => {
    if (!wsPath) return "";
    const parts = wsPath.split("/").filter(Boolean);
    parts.pop();
    return parts.join("/");
  }, [wsPath]);

  const visibleWsEntries = wsEntries ?? workspace?.entries ?? [];

  const handleControlTask = async (taskId: string, action: "pause" | "resume") => {
    if (!username || controllingTaskId) return;
    setControllingTaskId(taskId);
    try {
      await api.adminControlUserTask(username, taskId, action);
      toast.success(action === "pause" ? "Task paused" : "Task resumed");
      await Promise.all([load(), Promise.resolve(onMutated())]);
    } catch (err) {
      toast.error(`Action failed: ${(err as Error).message}`);
    } finally {
      setControllingTaskId(null);
    }
  };

  const handlePauseAll = async () => {
    if (!username || pausingAll) return;
    setPausingAll(true);
    try {
      const res = await api.adminPauseAllUserTasks(username);
      toast.success(`Paused ${res.paused} running ${res.paused === 1 ? "task" : "tasks"}`);
      await Promise.all([load(), Promise.resolve(onMutated())]);
    } catch (err) {
      toast.error(`Pause failed: ${(err as Error).message}`);
    } finally {
      setPausingAll(false);
    }
  };

  const handleRevokeSessions = async () => {
    if (!username || revokingSessions) return;
    setRevokingSessions(true);
    try {
      await api.adminRevokeUserSessions(username);
      toast.success(`Revoked active sessions for "${username}"`);
      setRevokeConfirmOpen(false);
      await Promise.resolve(onMutated());
    } catch (err) {
      toast.error(`Revoke failed: ${(err as Error).message}`);
    } finally {
      setRevokingSessions(false);
    }
  };

  const handleClearWorkspace = async () => {
    if (!username || clearingWorkspace) return;
    setClearingWorkspace(true);
    try {
      await api.adminClearUserWorkspace(username);
      toast.success(`Cleared workspace for "${username}"`);
      setClearConfirmOpen(false);
      setWsPath("");
      setWsEntries([]);
      setWsError("");
      await Promise.all([load(), Promise.resolve(onMutated())]);
    } catch (err) {
      toast.error(`Clear failed: ${(err as Error).message}`);
    } finally {
      setClearingWorkspace(false);
    }
  };

  const previewFilename = previewPath.split("/").pop() || previewPath;

  return (
    <>
      <Sheet open={open} onOpenChange={onOpenChange}>
        <SheetContent side="right" className="flex flex-col gap-0 p-0 data-[side=right]:sm:max-w-2xl">
          <SheetHeader className="gap-2.5 border-border/70 border-b px-5 py-4 pr-12">
            <div className="flex flex-wrap items-center gap-2">
              <SheetTitle className="font-mono text-base">{activeUser?.username ?? username ?? "User"}</SheetTitle>
              {activeUser && (
                <>
                  <Badge variant={activeUser.role === "owner" ? "default" : "secondary"} className="capitalize">
                    {activeUser.role}
                  </Badge>
                  <span
                    className={cn(
                      "inline-flex items-center gap-1.5 rounded-md border px-2 py-0.5 font-medium text-xs",
                      activeUser.enabled
                        ? "border-emerald-500/20 bg-emerald-500/15 text-emerald-600 dark:text-emerald-400"
                        : "border-transparent bg-muted text-muted-foreground",
                    )}
                  >
                    <span
                      className={cn(
                        "size-1.5 rounded-full",
                        activeUser.enabled ? "bg-emerald-500" : "bg-muted-foreground",
                      )}
                    />
                    {activeUser.enabled ? "Active" : "Disabled"}
                  </span>
                </>
              )}
              {hasLiveActivity && (
                <span
                  className="inline-flex items-center gap-1.5 rounded-md border border-blue-500/20 bg-blue-500/10 px-2 py-0.5 font-medium text-[11px] text-blue-600 dark:text-blue-400"
                  title="Auto-refreshing every 5 seconds while tasks or chats are running"
                >
                  <span className="size-1.5 animate-pulse rounded-full bg-blue-500" />
                  Live
                </span>
              )}
            </div>

            <SheetDescription asChild>
              <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                <span className="inline-flex items-center gap-1.5 font-mono text-muted-foreground">
                  <FolderOpenIcon className="size-3.5 shrink-0" />
                  {workspaceDisplayPath}
                </span>
                <div className="flex flex-wrap items-center gap-1.5">
                  {activeUser?.enabled && (
                    <Button
                      type="button"
                      variant="outline"
                      size="xs"
                      disabled={revokingSessions}
                      onClick={() => setRevokeConfirmOpen(true)}
                    >
                      {revokingSessions ? <Loader2Icon className="animate-spin" /> : <LogOutIcon />}
                      Revoke sessions
                    </Button>
                  )}
                  {runningCount > 0 && (
                    <Button
                      type="button"
                      variant="outline"
                      size="xs"
                      disabled={pausingAll}
                      onClick={() => {
                        void handlePauseAll();
                      }}
                    >
                      {pausingAll ? <Loader2Icon className="animate-spin" /> : <PauseIcon />}
                      Pause running ({runningCount})
                    </Button>
                  )}
                  <Button
                    type="button"
                    variant="ghost"
                    size="xs"
                    disabled={loading}
                    onClick={() => {
                      void load();
                    }}
                  >
                    <RefreshCwIcon className={loading ? "animate-spin" : ""} />
                    Refresh
                  </Button>
                </div>
              </div>
            </SheetDescription>
          </SheetHeader>

          <div className="grid grid-cols-2 gap-2 border-border/70 border-b bg-muted/20 px-5 py-3 sm:grid-cols-4">
            <div className="rounded-md border border-border/60 bg-background px-3 py-2">
              <div className="text-[11px] text-muted-foreground">Tasks</div>
              <div className="mt-0.5 font-semibold text-sm tabular-nums">
                {runningCount} running / {activity ? tasks.length : (activeUser?.tasks_total ?? 0)}
              </div>
            </div>
            <div className="rounded-md border border-border/60 bg-background px-3 py-2">
              <div className="text-[11px] text-muted-foreground">Findings</div>
              <div className="mt-0.5 font-semibold text-sm tabular-nums">
                {activity ? findings.length : (activeUser?.findings_total ?? 0)}
              </div>
            </div>
            <div className="rounded-md border border-border/60 bg-background px-3 py-2">
              <div className="text-[11px] text-muted-foreground">Conversations</div>
              <div className="mt-0.5 font-semibold text-sm tabular-nums">
                {activity ? conversations.length : (activeUser?.conversations_total ?? 0)}
              </div>
            </div>
            <div className="rounded-md border border-border/60 bg-background px-3 py-2">
              <div className="text-[11px] text-muted-foreground">Workspace</div>
              <div className="mt-0.5 font-semibold text-sm tabular-nums">
                {fmtBytes(workspace?.bytes ?? activeUser?.workspace_bytes ?? 0)}
              </div>
            </div>
          </div>

          <div className="flex min-h-0 flex-1 flex-col overflow-hidden px-5 py-4">
            {loading && !activity ? (
              <div className="flex flex-1 items-center justify-center gap-2 text-muted-foreground text-sm">
                <Spinner />
                Loading activity...
              </div>
            ) : error ? (
              <div className="rounded-lg border border-destructive/30 bg-destructive/5 p-4 text-destructive text-sm">
                {error}
              </div>
            ) : (
              <Tabs defaultValue="tasks" className="flex min-h-0 flex-1 flex-col gap-3">
                <TabsList className="w-full justify-start">
                  <TabsTrigger value="tasks" className="gap-1.5">
                    <TargetIcon className="size-3.5" />
                    Tasks ({tasks.length})
                  </TabsTrigger>
                  <TabsTrigger value="findings" className="gap-1.5">
                    <BugIcon className="size-3.5" />
                    Findings ({findings.length})
                  </TabsTrigger>
                  <TabsTrigger value="conversations" className="gap-1.5">
                    <MessageSquareIcon className="size-3.5" />
                    Conversations ({conversations.length})
                  </TabsTrigger>
                  <TabsTrigger value="workspace" className="gap-1.5">
                    <FolderOpenIcon className="size-3.5" />
                    Workspace ({workspace?.files ?? 0})
                  </TabsTrigger>
                </TabsList>

                <TabsContent value="tasks" className="min-h-0 flex-1 overflow-y-auto pr-1">
                  {tasks.length === 0 ? (
                    <p className="rounded-lg border border-border/70 border-dashed p-6 text-center text-muted-foreground text-xs">
                      No tasks owned by this user.
                    </p>
                  ) : (
                    <div className="divide-y divide-border/70 rounded-lg border border-border/70">
                      {tasks.map((task) => {
                        const canPause = task.status === "running" || task.status === "queued";
                        const canResume = task.status === "paused";
                        const busy = controllingTaskId === task.id;
                        const findingCount = taskFindingsCount(task);
                        const tokens = taskTokenTotal(task);
                        return (
                          <div
                            key={task.id}
                            className="flex flex-col gap-2 p-3 sm:flex-row sm:items-center sm:justify-between"
                          >
                            <div className="min-w-0 flex-1 space-y-1">
                              <div className="flex flex-wrap items-center gap-2">
                                <Link
                                  prefetch={false}
                                  href={`/function/tasks/detail?id=${encodeURIComponent(task.id)}`}
                                  className="inline-flex min-w-0 items-center gap-1 font-medium text-sm hover:underline"
                                >
                                  <span className="truncate">{task.name || task.description || task.id}</span>
                                  <ExternalLinkIcon className="size-3 shrink-0 text-muted-foreground" />
                                </Link>
                                <StatusBadge domain="task" value={task.status} dot />
                              </div>
                              <div className="flex flex-wrap items-center gap-x-3 gap-y-0.5 text-muted-foreground text-xs tabular-nums">
                                <span className="font-mono">{task.id}</span>
                                <span>
                                  {findingCount} {findingCount === 1 ? "finding" : "findings"}
                                </span>
                                <span>{fmtTokens(tokens)} tokens</span>
                                <span>{fmtRelTime(task.last_activity ?? task.created_at)}</span>
                              </div>
                            </div>

                            <div className="flex shrink-0 items-center gap-1.5">
                              {canPause && (
                                <Button
                                  type="button"
                                  variant="outline"
                                  size="xs"
                                  disabled={busy}
                                  onClick={() => {
                                    void handleControlTask(task.id, "pause");
                                  }}
                                >
                                  {busy ? <Loader2Icon className="animate-spin" /> : <PauseIcon />}
                                  Pause
                                </Button>
                              )}
                              {canResume && (
                                <Button
                                  type="button"
                                  variant="outline"
                                  size="xs"
                                  disabled={busy}
                                  onClick={() => {
                                    void handleControlTask(task.id, "resume");
                                  }}
                                >
                                  {busy ? <Loader2Icon className="animate-spin" /> : <PlayIcon />}
                                  Resume
                                </Button>
                              )}
                            </div>
                          </div>
                        );
                      })}
                    </div>
                  )}
                </TabsContent>

                <TabsContent value="findings" className="min-h-0 flex-1 overflow-y-auto pr-1">
                  {findings.length === 0 ? (
                    <p className="rounded-lg border border-border/70 border-dashed p-6 text-center text-muted-foreground text-xs">
                      No findings recorded for this user.
                    </p>
                  ) : (
                    <div className="divide-y divide-border/70 rounded-lg border border-border/70">
                      {findings.map((finding) => {
                        const targetId = finding.finding_id ?? finding.id;
                        return (
                          <div
                            key={finding.id}
                            className="flex flex-col gap-1.5 p-3 sm:flex-row sm:items-center sm:justify-between"
                          >
                            <div className="min-w-0 flex-1 space-y-1">
                              <div className="flex flex-wrap items-center gap-2">
                                <StatusBadge domain="severity" value={finding.severity} />
                                <Link
                                  prefetch={false}
                                  href={`/function/findings/detail?id=${encodeURIComponent(targetId)}`}
                                  className="inline-flex min-w-0 items-center gap-1 font-medium text-sm hover:underline"
                                >
                                  <span className="truncate">{finding.name || finding.vulnclass}</span>
                                  <ExternalLinkIcon className="size-3 shrink-0 text-muted-foreground" />
                                </Link>
                              </div>
                              {finding.summary && (
                                <p className="line-clamp-1 text-muted-foreground text-xs">{finding.summary}</p>
                              )}
                            </div>

                            <div className="flex shrink-0 items-center gap-2">
                              <StatusBadge domain="finding" value={finding.status} />
                              <span className="text-muted-foreground text-xs tabular-nums">
                                {fmtRelTime(finding.ts)}
                              </span>
                            </div>
                          </div>
                        );
                      })}
                    </div>
                  )}
                </TabsContent>

                <TabsContent value="conversations" className="min-h-0 flex-1 overflow-y-auto pr-1">
                  {conversations.length === 0 ? (
                    <p className="rounded-lg border border-border/70 border-dashed p-6 text-center text-muted-foreground text-xs">
                      No chat conversations for this user.
                    </p>
                  ) : (
                    <div className="divide-y divide-border/70 rounded-lg border border-border/70">
                      {conversations.map((conv) => (
                        <div key={conv.id} className="flex items-center justify-between gap-3 p-3">
                          <div className="min-w-0 flex-1 space-y-1">
                            <div className="flex flex-wrap items-center gap-2">
                              <span className="truncate font-medium text-sm">
                                {conv.title || `Conversation #${conv.id}`}
                              </span>
                              <Badge variant="outline" className="font-mono text-[10px]">
                                {conv.agent_key}
                              </Badge>
                              {conv.running && (
                                <span className="inline-flex items-center gap-1 rounded-md border border-blue-500/20 bg-blue-500/15 px-1.5 py-0.5 font-medium text-[10px] text-blue-600 dark:text-blue-400">
                                  <span className="size-1.5 animate-pulse rounded-full bg-blue-500" />
                                  Running
                                </span>
                              )}
                            </div>
                          </div>
                          <span className="shrink-0 text-muted-foreground text-xs tabular-nums">
                            {fmtRelTime(conv.updated_at)}
                          </span>
                        </div>
                      ))}
                    </div>
                  )}
                </TabsContent>

                <TabsContent value="workspace" className="flex min-h-0 flex-1 flex-col gap-3 overflow-hidden">
                  <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border/70 bg-muted/25 px-3.5 py-2.5">
                    <div className="flex flex-wrap items-center gap-2 text-xs">
                      <Badge variant="outline" className="font-mono">
                        {workspaceDisplayPath}
                      </Badge>
                      <span className="text-muted-foreground tabular-nums">
                        {workspace?.files ?? 0} {(workspace?.files ?? 0) === 1 ? "file" : "files"} ·{" "}
                        {fmtBytes(workspace?.bytes ?? 0)}
                      </span>
                    </div>

                    <TooltipProvider>
                      <Tooltip>
                        <TooltipTrigger asChild>
                          <span className="inline-flex">
                            <Button
                              type="button"
                              variant="destructive"
                              size="xs"
                              disabled={isOwnerRoot || clearingWorkspace || (workspace?.files ?? 0) === 0}
                              onClick={() => setClearConfirmOpen(true)}
                            >
                              <Trash2Icon />
                              Clear workspace
                            </Button>
                          </span>
                        </TooltipTrigger>
                        {isOwnerRoot && (
                          <TooltipContent>Owner root workspace cannot be cleared from here.</TooltipContent>
                        )}
                      </Tooltip>
                    </TooltipProvider>
                  </div>

                  {/* Breadcrumbs & Up navigation */}
                  <div className="flex items-center gap-1.5 text-xs">
                    <Button
                      type="button"
                      variant="outline"
                      size="icon-xs"
                      disabled={!wsPath || wsLoading}
                      aria-label="Parent directory"
                      title="Up one level"
                      onClick={() => {
                        void loadWorkspaceDir(wsParentPath);
                      }}
                    >
                      <ArrowUpIcon />
                    </Button>
                    <div className="flex min-w-0 flex-1 flex-wrap items-center gap-1 font-mono">
                      {wsCrumbs.map((crumb, index) => (
                        <React.Fragment key={crumb.path || "__root__"}>
                          {index > 0 && <span className="text-muted-foreground">/</span>}
                          <button
                            type="button"
                            disabled={wsLoading}
                            onClick={() => {
                              void loadWorkspaceDir(crumb.path);
                            }}
                            className={cn(
                              "max-w-36 truncate rounded px-1.5 py-0.5 transition-colors hover:bg-accent",
                              index === wsCrumbs.length - 1
                                ? "font-medium text-foreground"
                                : "text-muted-foreground",
                            )}
                          >
                            {crumb.name}
                          </button>
                        </React.Fragment>
                      ))}
                    </div>
                  </div>

                  <div className="min-h-0 flex-1 overflow-y-auto pr-1">
                    {wsLoading ? (
                      <div className="flex items-center justify-center gap-2 py-10 text-muted-foreground text-xs">
                        <Spinner />
                        Loading folder...
                      </div>
                    ) : wsError ? (
                      <div className="rounded-lg border border-destructive/30 bg-destructive/5 p-4 text-destructive text-xs">
                        {wsError}
                      </div>
                    ) : visibleWsEntries.length === 0 ? (
                      <p className="rounded-lg border border-border/70 border-dashed p-6 text-center text-muted-foreground text-xs">
                        Directory is empty.
                      </p>
                    ) : (
                      <div className="divide-y divide-border/70 rounded-lg border border-border/70">
                        {visibleWsEntries.map((entry) => (
                          <div
                            key={entry.path || entry.name}
                            className="flex items-center justify-between gap-2 px-3 py-2 text-xs transition-colors hover:bg-muted/40"
                          >
                            <button
                              type="button"
                              className="flex min-w-0 flex-1 items-center gap-2 text-left"
                              onClick={() => {
                                if (entry.dir) {
                                  void loadWorkspaceDir(entry.path);
                                } else {
                                  void openFilePreview(entry);
                                }
                              }}
                            >
                              {entry.dir ? (
                                <FolderIcon className="size-3.5 shrink-0 text-amber-500" />
                              ) : (
                                <FileIcon className="size-3.5 shrink-0 text-muted-foreground" />
                              )}
                              <span className="truncate font-mono hover:underline">{entry.name}</span>
                            </button>
                            <div className="flex shrink-0 items-center gap-2.5 text-muted-foreground tabular-nums">
                              <span>{entry.dir ? "Folder" : fmtBytes(entry.size)}</span>
                              <span className="w-16 text-right">{fmtRelTime(entry.mtime)}</span>
                              {!entry.dir && username && (
                                <Button
                                  asChild
                                  type="button"
                                  variant="ghost"
                                  size="icon-xs"
                                  aria-label={`Download ${entry.name}`}
                                  title="Download"
                                >
                                  <a href={api.adminUserWorkspaceDownloadUrl(username, entry.path)} download>
                                    <DownloadIcon />
                                  </a>
                                </Button>
                              )}
                            </div>
                          </div>
                        ))}
                      </div>
                    )}
                  </div>
                </TabsContent>
              </Tabs>
            )}
          </div>
        </SheetContent>
      </Sheet>

      <Dialog open={previewOpen} onOpenChange={setPreviewOpen}>
        <DialogContent className="sm:max-w-2xl">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2 truncate font-mono text-sm">
              <FileIcon className="size-4 shrink-0 text-muted-foreground" />
              <span className="truncate">{previewFilename || "File preview"}</span>
            </DialogTitle>
            <DialogDescription className="flex flex-wrap items-center gap-2 font-mono text-xs">
              <span className="truncate">{previewPath}</span>
              {previewData && (
                <span className="shrink-0 tabular-nums text-muted-foreground">· {fmtBytes(previewData.size)}</span>
              )}
            </DialogDescription>
          </DialogHeader>

          {previewLoading ? (
            <div className="flex items-center justify-center gap-2 py-12 text-muted-foreground text-xs">
              <Spinner />
              Loading file...
            </div>
          ) : previewError ? (
            <div className="rounded-md border border-destructive/30 bg-destructive/5 p-3 text-destructive text-xs">
              {previewError}
            </div>
          ) : previewData?.binary ? (
            <div className="rounded-md border border-border/70 border-dashed p-6 text-center text-muted-foreground text-xs">
              Binary file cannot be previewed inline. Download the file to inspect it locally.
            </div>
          ) : previewData?.too_large ? (
            <div className="rounded-md border border-border/70 border-dashed p-6 text-center text-muted-foreground text-xs">
              File exceeds the inline preview limit. Download the file to inspect it locally.
            </div>
          ) : (
            <pre className="max-h-[60vh] overflow-auto rounded-md border border-border/70 bg-muted/35 p-3 font-mono text-xs leading-relaxed break-all whitespace-pre-wrap">
              {previewData?.content ? previewData.content : "(empty file)"}
            </pre>
          )}

          <DialogFooter>
            {username && previewPath && (
              <Button asChild variant="outline" size="sm">
                <a href={api.adminUserWorkspaceDownloadUrl(username, previewPath)} download>
                  <DownloadIcon />
                  Download
                </a>
              </Button>
            )}
            <Button type="button" size="sm" onClick={() => setPreviewOpen(false)}>
              Close
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <AlertDialog open={revokeConfirmOpen} onOpenChange={setRevokeConfirmOpen}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Revoke sessions for {username}?</AlertDialogTitle>
            <AlertDialogDescription>
              All active tokens for <span className="font-mono">{username}</span> will stop working immediately and the
              user must sign in again.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={revokingSessions}>Cancel</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={revokingSessions}
              onClick={(e) => {
                e.preventDefault();
                void handleRevokeSessions();
              }}
            >
              {revokingSessions && <Loader2Icon className="size-3.5 animate-spin" />}
              Revoke sessions
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      <AlertDialog open={clearConfirmOpen} onOpenChange={setClearConfirmOpen}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Clear workspace for {username}?</AlertDialogTitle>
            <AlertDialogDescription>
              This deletes all {workspace?.files ?? 0} files ({fmtBytes(workspace?.bytes ?? 0)}) inside{" "}
              <span className="font-mono">{workspaceDisplayPath}</span>. This action cannot be undone.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={clearingWorkspace}>Cancel</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={clearingWorkspace}
              onClick={(e) => {
                e.preventDefault();
                void handleClearWorkspace();
              }}
            >
              {clearingWorkspace && <Loader2Icon className="size-3.5 animate-spin" />}
              Clear workspace
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  );
}
