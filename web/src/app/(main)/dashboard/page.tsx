"use client";

import * as React from "react";

import Link from "next/link";

import { ActivityIcon, ArrowUpRightIcon, BugIcon, ClockIcon, NetworkIcon, TargetIcon, ZapIcon } from "lucide-react";

import { PageHeader } from "@/components/page-header";
import { StatusBadge } from "@/components/status-badge";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader } from "@/components/ui/card";
import { Progress } from "@/components/ui/progress";
import { api } from "@/lib/api";
import { fmtRelTime, fmtTokens, fmtUsd } from "@/lib/format";
import type {
  Activity,
  ConvTokenSummary,
  Finding,
  InterceptPending,
  LLMProfile,
  Settings,
  Stats,
  Task,
  TrafficExchange,
  UsageStats,
} from "@/lib/types";
import { cn } from "@/lib/utils";

import { SummaryPanels } from "./_components/summary-panels";
import { type TokenBucket, TokenStatsCard } from "./_components/token-stats-card";

function LiveDot({ className }: { className?: string }) {
  return <span className={cn("inline-block size-1.5 shrink-0 animate-pulse rounded-full bg-blue-500", className)} />;
}

function kindLabel(a: Activity): string {
  if (a.kind === "tool_use") return a.tool ?? "tool_use";
  if (a.kind === "tool_result") return "tool_result";
  return a.kind;
}

function workerBg(w: string): string {
  if (w === "planner") return "bg-violet-500/10 text-violet-600 dark:text-violet-400 border-violet-500/20";
  if (w === "mainagent") return "bg-cyan-500/10 text-cyan-600 dark:text-cyan-400 border-cyan-500/20";
  return "bg-blue-500/10 text-blue-600 dark:text-blue-400 border-blue-500/20";
}

export default function DashboardPage() {
  // data state
  const [tasks, setTasks] = React.useState<Task[]>([]);
  const [findings, setFindings] = React.useState<Finding[]>([]);
  const [stats, setStats] = React.useState<Stats | null>(null);
  const [settings, setSettings] = React.useState<Settings | null>(null);
  const [pending, setPending] = React.useState<InterceptPending[]>([]);
  const [activity, setActivity] = React.useState<Activity[]>([]);
  const [convTokens, setConvTokens] = React.useState<ConvTokenSummary[]>([]);
  const [usageStats, setUsageStats] = React.useState<UsageStats | null>(null);
  const [assetCounts, setAssetCounts] = React.useState<Record<string, number>>({});
  const [traffic, setTraffic] = React.useState<TrafficExchange[]>([]);
  const [trafficTotal, setTrafficTotal] = React.useState<number | null>(null);
  const [llmProfiles, setLLMProfiles] = React.useState<LLMProfile[]>([]);

  // Data source toggle: old = activity (task.tokens + conversations); new = the llm_usage metering ledger.
  const [tokenVersion, setTokenVersion] = React.useState<"old" | "new">("old");
  // selected profile tab: "all" = all; number = specific profile id
  const [tokenTab, setTokenTab] = React.useState<number | null | "all">("all");
  const inFlightRef = React.useRef(false);

  // The task list is the most expensive dashboard source. Poll it independently
  // so a large history cannot hold back every other dashboard panel.
  React.useEffect(() => {
    let alive = true;
    let loading = false;
    let signature = "";
    const load = async () => {
      if (loading) return;
      loading = true;
      try {
        const tr = await api.tasks();
        if (!alive) return;
        const nextTasks = Array.isArray(tr?.tasks) ? tr.tasks : [];
        const nextSignature = JSON.stringify(nextTasks);
        if (nextSignature !== signature) {
          signature = nextSignature;
          setTasks(nextTasks);
        }
      } catch {
        /* transient errors — next poll retries */
      } finally {
        loading = false;
      }
    };
    void load();
    const t = setInterval(() => {
      void load();
    }, 5000);
    return () => {
      alive = false;
      clearInterval(t);
    };
  }, []);

  // The remaining fast sources stay batched so one poll causes a single render,
  // using Promise.allSettled so one failing source never discards the others.
  React.useEffect(() => {
    let alive = true;
    let loading = false;
    const load = async () => {
      if (loading) return;
      loading = true;
      try {
        const [findingsRes, statsRes, settingsRes, pendingRes, activityRes, convTokensRes] = await Promise.allSettled([
          api.findings(),
          api.stats(),
          api.settings(),
          api.interceptPending(),
          api.activity(undefined, { limit: 30 }),
          api.conversationTokens(),
        ]);
        if (!alive) return;
        if (findingsRes.status === "fulfilled") {
          setFindings(Array.isArray(findingsRes.value) ? findingsRes.value : []);
        }
        if (statsRes.status === "fulfilled") setStats(statsRes.value ?? null);
        if (settingsRes.status === "fulfilled") setSettings(settingsRes.value ?? null);
        if (pendingRes.status === "fulfilled") {
          setPending(Array.isArray(pendingRes.value) ? pendingRes.value : []);
        }
        if (activityRes.status === "fulfilled") {
          setActivity(Array.isArray(activityRes.value?.items) ? activityRes.value.items : []);
        }
        if (convTokensRes.status === "fulfilled") {
          setConvTokens(Array.isArray(convTokensRes.value) ? convTokensRes.value : []);
        }
      } finally {
        loading = false;
      }
    };
    void load();
    const timer = setInterval(() => {
      void load();
    }, 5000);
    return () => {
      alive = false;
      clearInterval(timer);
    };
  }, []);

  // Slow poll: traffic, assets, LLM profiles, and (only when viewing new ledger) usage stats (every 15s).
  React.useEffect(() => {
    let alive = true;
    const load = async () => {
      if (inFlightRef.current) return;
      inFlightRef.current = true;
      try {
        const [trafRes, countsRes, profilesRes, usageRes] = await Promise.allSettled([
          api.traffic(0, 50),
          api.assetCounts(),
          api.llmProfiles(),
          api.usageStats(365),
        ]);
        if (!alive) return;
        if (trafRes.status === "fulfilled") {
          setTraffic(Array.isArray(trafRes.value?.exchanges) ? trafRes.value.exchanges : []);
          if (typeof trafRes.value?.count === "number") {
            setTrafficTotal(trafRes.value.count);
          }
        }
        if (countsRes.status === "fulfilled") {
          setAssetCounts(countsRes.value && typeof countsRes.value === "object" ? countsRes.value : {});
        }
        if (profilesRes.status === "fulfilled") {
          setLLMProfiles(Array.isArray(profilesRes.value) ? profilesRes.value : []);
        }
        if (usageRes.status === "fulfilled" && usageRes.value !== null) setUsageStats(usageRes.value ?? null);
      } finally {
        inFlightRef.current = false;
      }
    };
    void load();
    const t = setInterval(() => {
      void load();
    }, 15000);
    return () => {
      alive = false;
      clearInterval(t);
    };
  }, []);

  // ── derived ───────────────────────────────────────────────────────────────

  const tasksByStatus = React.useMemo(() => {
    const m: Record<string, number> = {};
    for (const t of tasks) m[t.status] = (m[t.status] ?? 0) + 1;
    return m;
  }, [tasks]);

  const findingsBySev = React.useMemo(() => {
    const m = { critical: 0, high: 0, medium: 0, low: 0 };
    for (const f of findings) {
      if (f?.severity && f.severity in m) m[f.severity as keyof typeof m]++;
    }
    return m;
  }, [findings]);

  const sortedTasks = React.useMemo(
    () =>
      [...tasks]
        .sort((a, b) => (b.last_activity_unix ?? b.created_unix ?? 0) - (a.last_activity_unix ?? a.created_unix ?? 0))
        .slice(0, 5),
    [tasks],
  );

  const recentFindings = React.useMemo(
    () => [...findings].sort((a, b) => (Date.parse(b.ts ?? "") || 0) - (Date.parse(a.ts ?? "") || 0)).slice(0, 8),
    [findings],
  );

  const recentActivity = React.useMemo(
    () =>
      [...activity]
        .filter((a) => a.kind !== "usage")
        .sort((a, b) => b.seq - a.seq)
        .slice(0, 6),
    [activity],
  );

  const totalAssets = React.useMemo(
    () => Object.values(assetCounts ?? {}).reduce((a, b) => a + (Number(b) || 0), 0),
    [assetCounts],
  );

  const assetByType = React.useMemo(() => {
    return Object.entries(assetCounts ?? {})
      .filter(([, n]) => Number(n) > 0)
      .sort(([, a], [, b]) => b - a)
      .slice(0, 8);
  }, [assetCounts]);

  const assetMax = assetByType[0]?.[1] ?? 1;
  const displayTrafficTotal = stats?.traffic ?? trafficTotal ?? traffic.length;

  const activeProfile = llmProfiles.find((p) => p.is_default);
  const defaultProfileId = activeProfile ? Number(activeProfile.id) : null;

  const profileIdByName = React.useMemo(() => {
    const m = new Map<string, number>();
    for (const p of llmProfiles) m.set(p.name, Number(p.id));
    return m;
  }, [llmProfiles]);

  // Old: bucket by profile (from activity's task.tokens + conversation usage).
  const tokenByProfileOld = React.useMemo<Map<number | null, TokenBucket>>(() => {
    const m = new Map<number | null, TokenBucket>();
    const fold = (key: number | null, inp: number, out: number, cr: number, cw: number, addTask: boolean) => {
      const prev = m.get(key) ?? { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, taskCount: 0 };
      m.set(key, {
        input: prev.input + inp,
        output: prev.output + out,
        cacheRead: prev.cacheRead + cr,
        cacheWrite: prev.cacheWrite + cw,
        taskCount: prev.taskCount + (addTask ? 1 : 0),
      });
    };
    for (const t of tasks) {
      fold(
        t.llm_profile_id ?? defaultProfileId,
        t.tokens?.input_tokens ?? 0,
        t.tokens?.output_tokens ?? 0,
        t.tokens?.cache_read_tokens ?? 0,
        t.tokens?.cache_write_tokens ?? 0,
        true,
      );
    }
    for (const c of convTokens) {
      fold(
        c.llm_profile_id ?? defaultProfileId,
        c.input_tokens ?? 0,
        c.output_tokens ?? 0,
        c.cache_read_tokens ?? 0,
        c.cache_write_tokens ?? 0,
        false,
      );
    }
    return m;
  }, [tasks, convTokens, defaultProfileId]);

  // New: bucket by profile (from the global llm_usage aggregate, precise per call).
  const tokenByProfileNew = React.useMemo<Map<number | null, TokenBucket>>(() => {
    const m = new Map<number | null, TokenBucket>();
    for (const p of usageStats?.by_profile ?? []) {
      const key = profileIdByName.get(p.profile_name) ?? defaultProfileId;
      const prev = m.get(key) ?? {
        input: 0,
        output: 0,
        cacheRead: 0,
        cacheWrite: 0,
        taskCount: 0,
        estimatedCostUsd: 0,
      };
      const isFirstForKey = prev.input === 0 && prev.output === 0;
      m.set(key, {
        input: prev.input + (p.input_tokens ?? 0),
        output: prev.output + (p.output_tokens ?? 0),
        cacheRead: prev.cacheRead + (p.cache_read_tokens ?? 0),
        cacheWrite: prev.cacheWrite + (p.cache_write_tokens ?? 0),
        taskCount: prev.taskCount + (p.tasks ?? 0),
        estimatedCostUsd: (prev.estimatedCostUsd ?? 0) + (p.estimated_cost_usd ?? 0),
        cacheHitRate: isFirstForKey ? p.cache_hit_rate : undefined,
      });
    }
    return m;
  }, [usageStats, profileIdByName, defaultProfileId]);

  const tokenByProfile = tokenVersion === "new" ? tokenByProfileNew : tokenByProfileOld;

  const displayedTokens = React.useMemo<TokenBucket>(() => {
    if (tokenTab === "all") {
      let input = 0;
      let output = 0;
      let cacheRead = 0;
      let cacheWrite = 0;
      let taskCount = 0;
      let estimatedCostUsd = 0;
      for (const v of tokenByProfile.values()) {
        input += v.input;
        output += v.output;
        cacheRead += v.cacheRead;
        cacheWrite += v.cacheWrite;
        taskCount += v.taskCount;
        estimatedCostUsd += v.estimatedCostUsd ?? 0;
      }
      const ledgerCost = [...tokenByProfileNew.values()].reduce((sum, v) => sum + (v.estimatedCostUsd ?? 0), 0);
      return {
        input,
        output,
        cacheRead,
        cacheWrite,
        taskCount,
        estimatedCostUsd: estimatedCostUsd > 0 ? estimatedCostUsd : ledgerCost > 0 ? ledgerCost : undefined,
      };
    }
    const v = tokenByProfile.get(tokenTab);
    const ledgerMatch = tokenByProfileNew.get(tokenTab);
    return v
      ? {
          input: v.input,
          output: v.output,
          cacheRead: v.cacheRead,
          cacheWrite: v.cacheWrite,
          taskCount: v.taskCount,
          estimatedCostUsd: v.estimatedCostUsd ?? ledgerMatch?.estimatedCostUsd,
          cacheHitRate: v.cacheHitRate,
        }
      : {
          input: 0,
          output: 0,
          cacheRead: 0,
          cacheWrite: 0,
          taskCount: 0,
          estimatedCostUsd: ledgerMatch?.estimatedCostUsd,
        };
  }, [tokenTab, tokenByProfile, tokenByProfileNew]);

  const totalDisplayedTokens = displayedTokens.input + displayedTokens.output;

  return (
    <div className="flex flex-1 flex-col gap-6 pb-6">
      <PageHeader
        title="Overview"
        description="Active runs, findings breakdown, discovered assets, and model usage."
        actions={
          <Button asChild size="sm">
            <Link href="/function/tasks">Open tasks</Link>
          </Button>
        }
      />

      {/* Row 1: KPI stat cards */}
      <div className="grid grid-cols-2 gap-4 sm:grid-cols-3 lg:grid-cols-5">
        <Card className="gap-2 py-4">
          <CardHeader className="px-4 pb-0">
            <div className="flex items-center justify-between gap-2 text-xs font-medium uppercase tracking-wide text-muted-foreground">
              <span>Active tasks</span>
              <TargetIcon className="size-3.5 shrink-0" />
            </div>
            <div className="flex items-baseline gap-1.5 pt-1">
              <span className="text-2xl font-semibold tabular-nums tracking-tight">{tasksByStatus.running ?? 0}</span>
              <span className="text-xs text-muted-foreground">/ {tasks.length}</span>
            </div>
          </CardHeader>
          <CardContent className="flex flex-wrap gap-x-2.5 gap-y-0.5 px-4 pt-0 text-xs">
            {(tasksByStatus.running ?? 0) > 0 && (
              <span className="text-blue-600 dark:text-blue-400">Running {tasksByStatus.running}</span>
            )}
            {(tasksByStatus.paused ?? 0) > 0 && (
              <span className="text-amber-600 dark:text-amber-400">Paused {tasksByStatus.paused}</span>
            )}
            {(tasksByStatus.done ?? 0) > 0 && (
              <span className="text-emerald-600 dark:text-emerald-400">Done {tasksByStatus.done}</span>
            )}
            {tasks.length === 0 && <span className="text-muted-foreground">No tasks yet</span>}
          </CardContent>
        </Card>

        <Card className="gap-2 py-4">
          <CardHeader className="px-4 pb-0">
            <div className="flex items-center justify-between gap-2 text-xs font-medium uppercase tracking-wide text-muted-foreground">
              <span>Findings</span>
              <BugIcon className="size-3.5 shrink-0" />
            </div>
            <div className="pt-1 text-2xl font-semibold tabular-nums tracking-tight">{findings.length}</div>
          </CardHeader>
          <CardContent className="flex flex-wrap gap-x-2.5 gap-y-0.5 px-4 pt-0 text-xs tabular-nums">
            <span className="text-rose-600 dark:text-rose-400">C {findingsBySev.critical}</span>
            <span className="text-red-600 dark:text-red-400">H {findingsBySev.high}</span>
            <span className="text-amber-600 dark:text-amber-400">M {findingsBySev.medium}</span>
            <span className="text-slate-600 dark:text-slate-400">L {findingsBySev.low}</span>
          </CardContent>
        </Card>

        <Card className="gap-2 py-4">
          <CardHeader className="px-4 pb-0">
            <div className="flex items-center justify-between gap-2 text-xs font-medium uppercase tracking-wide text-muted-foreground">
              <span>Assets</span>
              <NetworkIcon className="size-3.5 shrink-0" />
            </div>
            <div className="pt-1 text-2xl font-semibold tabular-nums tracking-tight">{totalAssets}</div>
          </CardHeader>
          <CardContent className="px-4 pt-0 text-xs text-muted-foreground">Shared across tasks</CardContent>
        </Card>

        <Card className="gap-2 py-4">
          <CardHeader className="px-4 pb-0">
            <div className="flex items-center justify-between gap-2 text-xs font-medium uppercase tracking-wide text-muted-foreground">
              <span>Traffic</span>
              <ActivityIcon className="size-3.5 shrink-0" />
            </div>
            <div className="pt-1 text-2xl font-semibold tabular-nums tracking-tight">{displayTrafficTotal}</div>
          </CardHeader>
          <CardContent className="flex items-center gap-1.5 px-4 pt-0 text-xs text-muted-foreground">
            {settings?.traffic_capture ? (
              <>
                <LiveDot />
                <span>Recording</span>
              </>
            ) : (
              <span>Capture off</span>
            )}
          </CardContent>
        </Card>

        <Card className="gap-2 py-4">
          <CardHeader className="px-4 pb-0">
            <div className="flex items-center justify-between gap-2 text-xs font-medium uppercase tracking-wide text-muted-foreground">
              <span>Tokens</span>
              <ZapIcon className="size-3.5 shrink-0" />
            </div>
            <div className="pt-1 text-2xl font-semibold tabular-nums tracking-tight">
              {totalDisplayedTokens > 0 ? fmtTokens(totalDisplayedTokens) : "—"}
            </div>
          </CardHeader>
          <CardContent className="flex flex-wrap items-center gap-x-2 gap-y-0.5 px-4 pt-0 text-xs text-muted-foreground tabular-nums">
            <span>
              In {fmtTokens(displayedTokens.input)} · Out {fmtTokens(displayedTokens.output)}
            </span>
            {displayedTokens.estimatedCostUsd != null && displayedTokens.estimatedCostUsd > 0 && (
              <span className="font-mono font-medium text-foreground">{fmtUsd(displayedTokens.estimatedCostUsd)}</span>
            )}
          </CardContent>
        </Card>
      </div>

      {/* Row 2: Model token usage */}
      <TokenStatsCard
        tokenVersion={tokenVersion}
        onTokenVersionChange={setTokenVersion}
        tokenTab={tokenTab}
        onTokenTabChange={setTokenTab}
        llmProfiles={llmProfiles}
        defaultProfileId={defaultProfileId}
        profileIdByName={profileIdByName}
        tokenByProfile={tokenByProfile}
        displayedTokens={displayedTokens}
        tasks={tasks}
        convTokens={convTokens}
        usageStats={usageStats}
      />

      {/* Row 3: Activity stream | Recent findings */}
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <Card className="gap-0 p-5">
          <div className="mb-3 flex items-center justify-between border-b pb-3">
            <div className="flex items-center gap-2 text-sm font-semibold">
              <ActivityIcon className="size-4 text-muted-foreground" />
              Recent activity
            </div>
            <div className="flex items-center gap-3 text-xs text-muted-foreground">
              <span className="tabular-nums">{activity.filter((a) => a.kind !== "usage").length} events</span>
              <Link href="/function/tasks" className="inline-flex items-center gap-0.5 hover:text-foreground">
                Tasks <ArrowUpRightIcon className="size-3.5" />
              </Link>
            </div>
          </div>

          <div className="mb-3 flex flex-wrap gap-1.5">
            {(["tool_use", "tool_result", "text", "thinking", "result"] as const).map((kind) => {
              const count = activity.filter((a) => a.kind === kind).length;
              if (count === 0) return null;
              return (
                <span key={kind} className="rounded border bg-muted/20 px-2 py-0.5 text-[11px] text-muted-foreground">
                  {kind} <span className="font-medium tabular-nums text-foreground">{count}</span>
                </span>
              );
            })}
          </div>

          <div className="divide-y divide-border/60">
            {recentActivity.length === 0 ? (
              <div className="py-8 text-center text-xs text-muted-foreground">No activity yet.</div>
            ) : (
              recentActivity.map((a) => (
                <div key={a.seq} className="flex gap-3 py-2.5">
                  <span
                    className={cn(
                      "shrink-0 self-start rounded border px-1.5 py-0.5 font-mono text-[10px]",
                      workerBg(a.worker),
                    )}
                  >
                    {a.worker}
                  </span>
                  <div className="min-w-0 flex-1">
                    <div className="text-xs font-medium">{kindLabel(a)}</div>
                    <div className="mt-0.5 truncate text-xs text-muted-foreground">{a.summary}</div>
                  </div>
                  <div className="shrink-0 text-right">
                    <Badge variant="outline" className="px-1.5 py-0 text-[10px] text-muted-foreground">
                      {a.kind}
                    </Badge>
                    <div className="mt-1 text-[11px] tabular-nums text-muted-foreground">{fmtRelTime(a.ts)}</div>
                  </div>
                </div>
              ))
            )}
          </div>
        </Card>

        <Card className="gap-0 p-5">
          <div className="mb-3 flex items-center justify-between border-b pb-3">
            <div className="flex items-center gap-2 text-sm font-semibold">
              <BugIcon className="size-4 text-muted-foreground" />
              Recent findings
            </div>
            <Link
              href="/function/findings"
              className="inline-flex items-center gap-0.5 text-xs text-muted-foreground hover:text-foreground"
            >
              All findings <ArrowUpRightIcon className="size-3.5" />
            </Link>
          </div>

          <div className="divide-y divide-border/60">
            {recentFindings.length === 0 ? (
              <div className="py-8 text-center text-xs text-muted-foreground">No findings yet.</div>
            ) : (
              recentFindings.map((f) => (
                <div key={f.id} className="flex items-start gap-2.5 py-2.5">
                  <StatusBadge
                    domain="severity"
                    value={f.severity}
                    className="mt-0.5 shrink-0 px-1.5 py-0 text-[10px]"
                  />
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="text-xs font-semibold">{f.name || f.vulnclass}</span>
                      {f.task_description && (
                        <span className="truncate text-xs text-muted-foreground">{f.task_description}</span>
                      )}
                    </div>
                    <div className="mt-0.5 line-clamp-2 text-xs leading-snug text-muted-foreground">{f.summary}</div>
                  </div>
                  <span className="shrink-0 text-[11px] tabular-nums text-muted-foreground">{fmtRelTime(f.ts)}</span>
                </div>
              ))
            )}
          </div>
        </Card>
      </div>

      {/* Row 4: Recent tasks */}
      <Card className="gap-0 overflow-hidden p-0">
        <div className="flex items-center justify-between border-b px-5 py-3.5">
          <div className="flex items-center gap-2 text-sm font-semibold">
            <ClockIcon className="size-4 text-muted-foreground" />
            Recent tasks
          </div>
          <div className="flex items-center gap-3 text-xs text-muted-foreground">
            <span className="tabular-nums">{tasks.length} total</span>
            <Link href="/function/tasks" className="inline-flex items-center gap-0.5 hover:text-foreground">
              All tasks <ArrowUpRightIcon className="size-3.5" />
            </Link>
          </div>
        </div>
        <div className="overflow-x-auto">
          <table className="w-full border-collapse text-xs">
            <thead>
              <tr className="border-b bg-muted/20">
                {["Task", "Status", "Engine", "Goals", "Workers", "Last activity"].map((h) => (
                  <th
                    key={h}
                    className="px-5 py-2.5 text-left text-xs font-medium uppercase tracking-wide text-muted-foreground"
                  >
                    {h}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {sortedTasks.length === 0 ? (
                <tr>
                  <td colSpan={6} className="px-5 py-8 text-center text-xs text-muted-foreground">
                    No tasks yet.
                  </td>
                </tr>
              ) : (
                sortedTasks.map((t) => {
                  const goalsPct = t.goals_total ? Math.round(((t.goals_met ?? 0) / t.goals_total) * 100) : null;
                  return (
                    <tr key={t.id} className="border-b transition-colors last:border-0 hover:bg-muted/30">
                      <td className="max-w-xs px-5 py-3">
                        <Link href={`/function/tasks/detail?id=${t.id}`} className="group flex flex-col">
                          <span className="truncate font-medium group-hover:underline">
                            {t.name?.trim() || t.description}
                          </span>
                          <span className="mt-0.5 truncate font-mono text-[11px] text-muted-foreground">#{t.id}</span>
                        </Link>
                      </td>
                      <td className="px-5 py-3">
                        <StatusBadge domain="task" value={t.status} dot className="px-1.5 py-0 text-[11px]" />
                      </td>
                      <td className="px-5 py-3">
                        <StatusBadge
                          domain="engine"
                          value={t.engine_mode ?? "idle"}
                          className="px-1.5 py-0 text-[11px]"
                        />
                      </td>
                      <td className="px-5 py-3">
                        {goalsPct !== null ? (
                          <div className="flex items-center gap-2">
                            <Progress value={goalsPct} className="h-1.5 w-16" />
                            <span className="tabular-nums text-muted-foreground">
                              {t.goals_met ?? 0}/{t.goals_total}
                            </span>
                          </div>
                        ) : (
                          <span className="text-muted-foreground">—</span>
                        )}
                      </td>
                      <td className="px-5 py-3 tabular-nums">
                        {(t.in_flight ?? 0) > 0 ? (
                          <span className="font-semibold">{t.in_flight}</span>
                        ) : (
                          <span className="text-muted-foreground">—</span>
                        )}
                      </td>
                      <td className="px-5 py-3 tabular-nums text-muted-foreground">
                        {fmtRelTime(t.last_activity_unix ?? t.created_unix)}
                      </td>
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
        </div>
      </Card>

      {/* Row 5: Asset breakdown, traffic status codes, and system health */}
      <SummaryPanels
        assetByType={assetByType}
        assetMax={assetMax}
        totalAssets={totalAssets}
        traffic={traffic}
        trafficTotal={displayTrafficTotal}
        stats={stats}
        settings={settings}
        activeProfile={activeProfile}
        pending={pending}
      />
    </div>
  );
}
