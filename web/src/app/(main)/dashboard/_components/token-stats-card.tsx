"use client";

import * as React from "react";

import { ZapIcon } from "lucide-react";
import { Bar, BarChart, CartesianGrid, XAxis, YAxis } from "recharts";

import { Badge } from "@/components/ui/badge";
import { Card } from "@/components/ui/card";
import { type ChartConfig, ChartContainer, ChartTooltip, ChartTooltipContent } from "@/components/ui/chart";
import { cacheHitPercent, fmtTokens, fmtUsd } from "@/lib/format";
import type { ConvTokenSummary, LLMProfile, Task, UsageStats } from "@/lib/types";
import { cn } from "@/lib/utils";

export interface TokenBucket {
  input: number;
  output: number;
  cacheRead: number;
  cacheWrite: number;
  taskCount: number;
  estimatedCostUsd?: number;
  cacheHitRate?: number;
}

const DAILY_TREND_CONFIG = {
  input: { label: "Input", color: "hsl(217 91% 60%)" },
  output: { label: "Output", color: "hsl(263 70% 60%)" },
  cacheRead: { label: "Cache read", color: "hsl(160 60% 45%)" },
} satisfies ChartConfig;

interface TokenStatsCardProps {
  tokenVersion: "old" | "new";
  onTokenVersionChange: (version: "old" | "new") => void;
  tokenTab: number | null | "all";
  onTokenTabChange: (tab: number | null | "all") => void;
  llmProfiles: LLMProfile[];
  defaultProfileId: number | null;
  profileIdByName: Map<string, number>;
  tokenByProfile: Map<number | null, TokenBucket>;
  displayedTokens: TokenBucket;
  tasks: Task[];
  convTokens: ConvTokenSummary[];
  usageStats: UsageStats | null;
}

export function TokenStatsCard({
  tokenVersion,
  onTokenVersionChange,
  tokenTab,
  onTokenTabChange,
  llmProfiles,
  defaultProfileId,
  profileIdByName,
  tokenByProfile,
  displayedTokens,
  tasks,
  convTokens,
  usageStats,
}: TokenStatsCardProps) {
  const [tokenDays, setTokenDays] = React.useState<7 | 30 | 90 | 180 | 365>(30);

  // Old daily: bucket the task/conversation totals by their creation date (approximate, not true daily consumption).
  const dailyTokenDataOld = React.useMemo(() => {
    const now = new Date();
    now.setDate(now.getDate() - tokenDays);
    const cutoff = now.toISOString().slice(0, 10);
    const m = new Map<string, { input: number; output: number; cacheRead: number }>();
    const fold = (date: string, inp: number, out: number, cr: number) => {
      if (!date || date < cutoff) return;
      const prev = m.get(date) ?? { input: 0, output: 0, cacheRead: 0 };
      m.set(date, { input: prev.input + inp, output: prev.output + out, cacheRead: prev.cacheRead + cr });
    };
    for (const t of tasks ?? []) {
      if (tokenTab !== "all" && (t.llm_profile_id ?? defaultProfileId) !== tokenTab) continue;
      fold(
        t.created_at?.slice(0, 10) ?? "",
        t.tokens?.input_tokens ?? 0,
        t.tokens?.output_tokens ?? 0,
        t.tokens?.cache_read_tokens ?? 0,
      );
    }
    for (const c of convTokens ?? []) {
      if (tokenTab !== "all" && (c.llm_profile_id ?? defaultProfileId) !== tokenTab) continue;
      fold(
        c.created_at?.slice(0, 10) ?? "",
        c.input_tokens ?? 0,
        c.output_tokens ?? 0,
        c.cache_read_tokens ?? 0,
      );
    }
    return [...m.entries()].sort(([a], [b]) => a.localeCompare(b)).map(([date, v]) => ({ date: date.slice(5), ...v }));
  }, [tasks, convTokens, tokenDays, tokenTab, defaultProfileId]);

  // New daily: true daily consumption from llm_usage (ts is the actual call time).
  const dailyTokenDataNew = React.useMemo(() => {
    const now = new Date();
    now.setDate(now.getDate() - tokenDays);
    const cutoff = now.toISOString().slice(0, 10);
    const m = new Map<string, { input: number; output: number; cacheRead: number }>();
    for (const d of usageStats?.daily ?? []) {
      if (!d.date || d.date < cutoff) continue;
      if (tokenTab !== "all" && (profileIdByName.get(d.profile_name) ?? defaultProfileId) !== tokenTab) continue;
      const prev = m.get(d.date) ?? { input: 0, output: 0, cacheRead: 0 };
      m.set(d.date, {
        input: prev.input + (d.input_tokens ?? 0),
        output: prev.output + (d.output_tokens ?? 0),
        cacheRead: prev.cacheRead + (d.cache_read_tokens ?? 0),
      });
    }
    return [...m.entries()].sort(([a], [b]) => a.localeCompare(b)).map(([date, v]) => ({ date: date.slice(5), ...v }));
  }, [usageStats, tokenDays, tokenTab, profileIdByName, defaultProfileId]);

  const dailyTokenData = tokenVersion === "new" ? dailyTokenDataNew : dailyTokenDataOld;

  const uncachedInput = Math.max(0, displayedTokens.input - displayedTokens.cacheRead);
  const totalTokens = displayedTokens.input + displayedTokens.output;
  const hitPct = cacheHitPercent(displayedTokens.cacheHitRate, displayedTokens.cacheRead, displayedTokens.input) ?? 0;
  const hasEstimatedCost = displayedTokens.estimatedCostUsd != null && displayedTokens.estimatedCostUsd > 0;

  const breakdownRows = [
    {
      label: "Input (uncached)",
      value: uncachedInput,
      barColor: DAILY_TREND_CONFIG.input.color,
      text: "text-blue-600 dark:text-blue-400",
    },
    {
      label: "Cache hits",
      value: Math.max(0, displayedTokens.cacheRead),
      barColor: DAILY_TREND_CONFIG.cacheRead.color,
      text: "text-emerald-600 dark:text-emerald-400",
    },
    {
      label: "Output",
      value: Math.max(0, displayedTokens.output),
      barColor: DAILY_TREND_CONFIG.output.color,
      text: "text-violet-600 dark:text-violet-400",
    },
  ];

  return (
    <Card className="gap-0 p-5">
      {/* Header */}
      <div className="mb-4 flex flex-wrap items-center justify-between gap-2 border-b pb-3.5">
        <div className="flex flex-wrap items-center gap-2 text-sm font-semibold">
          <ZapIcon className="size-4 text-muted-foreground" />
          Model token usage
          <div className="flex gap-0.5 rounded-md border bg-muted/30 p-0.5">
            {(
              [
                { v: "old", label: "Activity" },
                { v: "new", label: "Ledger" },
              ] as const
            ).map(({ v, label }) => (
              <button
                type="button"
                key={v}
                onClick={() => onTokenVersionChange(v)}
                title={
                  v === "new"
                    ? "Exact per-call counts from the metering ledger, including interrupted runs."
                    : "Totals from task and conversation activity, including historical tasks."
                }
                className={cn(
                  "rounded px-2 py-0.5 text-[11px] font-medium transition-colors",
                  tokenVersion === v
                    ? "bg-background text-foreground shadow-sm"
                    : "text-muted-foreground hover:text-foreground",
                )}
              >
                {label}
              </button>
            ))}
          </div>
        </div>

        {/* Profile tabs */}
        <div className="flex flex-wrap items-center gap-1">
          <button
            type="button"
            onClick={() => onTokenTabChange("all")}
            className={cn(
              "rounded-md px-2.5 py-1 text-xs font-medium transition-colors",
              tokenTab === "all"
                ? "bg-foreground text-background"
                : "bg-muted/40 text-muted-foreground hover:text-foreground",
            )}
          >
            All
          </button>
          {(llmProfiles ?? []).map((p) => {
            const key = Number(p.id);
            const hasData = tokenByProfile.has(key) || (p.is_default && tokenByProfile.has(defaultProfileId));
            let resolvedKey: number | null = key;
            if (!tokenByProfile.has(key) && p.is_default) {
              resolvedKey = defaultProfileId;
            }
            return (
              <button
                type="button"
                key={p.id}
                onClick={() => onTokenTabChange(resolvedKey)}
                className={cn(
                  "flex items-center gap-1 rounded-md px-2.5 py-1 text-xs font-medium transition-colors",
                  tokenTab === resolvedKey
                    ? "bg-foreground text-background"
                    : "bg-muted/40 text-muted-foreground hover:text-foreground",
                  !hasData && "opacity-45",
                )}
              >
                {p.name}
                {p.is_default && (
                  <span
                    className={cn(
                      "rounded px-1 py-0 text-[10px]",
                      tokenTab === resolvedKey
                        ? "bg-background/20 text-background"
                        : "bg-emerald-500/20 text-emerald-600 dark:text-emerald-400",
                    )}
                  >
                    Default
                  </span>
                )}
              </button>
            );
          })}
        </div>
      </div>

      {/* Body: metrics left + bar chart right */}
      <div className="grid grid-cols-1 gap-6 lg:grid-cols-[230px_1fr]">
        {/* Left: key metrics */}
        <div className="flex flex-col gap-4">
          <div>
            <div className="text-xs font-medium uppercase tracking-wide text-muted-foreground">Total tokens</div>
            <div className="mt-1 text-2xl font-semibold tabular-nums tracking-tight">
              {totalTokens > 0 ? fmtTokens(totalTokens) : "—"}
            </div>
            <div className="mt-0.5 text-xs text-muted-foreground tabular-nums">
              {displayedTokens.taskCount} {displayedTokens.taskCount === 1 ? "task" : "tasks"}
            </div>
          </div>

          <div className="space-y-3">
            {breakdownRows.map(({ label, value, barColor, text }) => {
              const pct = totalTokens > 0 ? Math.min(100, Math.max(0, (value / totalTokens) * 100)) : 0;
              return (
                <div key={label}>
                  <div className="mb-1 flex items-center justify-between text-xs">
                    <span className="text-muted-foreground">{label}</span>
                    <span className={cn("font-mono font-semibold tabular-nums", text)}>{fmtTokens(value)}</span>
                  </div>
                  <div className="h-1.5 overflow-hidden rounded-full bg-muted">
                    <div
                      className="h-full rounded-full transition-all duration-500"
                      style={{ width: `${pct}%`, background: barColor }}
                    />
                  </div>
                </div>
              );
            })}
          </div>

          <div className="flex flex-col gap-2">
            <div className="flex items-center justify-between rounded-lg border bg-muted/20 px-3 py-2 text-xs">
              <span className="text-muted-foreground">Cache hit rate</span>
              <Badge
                variant="outline"
                className={cn(
                  "px-1.5 py-0 font-mono text-[11px] font-semibold tabular-nums",
                  hitPct > 50
                    ? "border-emerald-500/25 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400"
                    : "border-amber-500/25 bg-amber-500/10 text-amber-600 dark:text-amber-400",
                )}
              >
                {hitPct}% cached
              </Badge>
            </div>
            {(hasEstimatedCost || tokenVersion === "new") && (
              <div className="flex items-center justify-between rounded-lg border bg-muted/20 px-3 py-2 text-xs">
                <span className="text-muted-foreground">Estimated cost</span>
                <span className="font-mono font-semibold tabular-nums">
                  {fmtUsd(displayedTokens.estimatedCostUsd)}
                </span>
              </div>
            )}
          </div>
        </div>

        {/* Right: daily bar chart */}
        <div className="flex min-h-0 flex-col">
          <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
            <div className="flex gap-3 text-xs text-muted-foreground">
              {(["input", "output", "cacheRead"] as const).map((k) => (
                <span key={k} className="flex items-center gap-1.5">
                  <span
                    className="inline-block size-2 rounded-sm"
                    style={{ background: DAILY_TREND_CONFIG[k].color }}
                  />
                  {DAILY_TREND_CONFIG[k].label}
                </span>
              ))}
            </div>
            <div className="flex gap-0.5 rounded-md border bg-muted/30 p-0.5">
              {(
                [
                  { days: 7, label: "7d" },
                  { days: 30, label: "30d" },
                  { days: 90, label: "3mo" },
                  { days: 180, label: "6mo" },
                  { days: 365, label: "1yr" },
                ] as const
              ).map(({ days, label }) => (
                <button
                  type="button"
                  key={days}
                  onClick={() => setTokenDays(days)}
                  className={cn(
                    "rounded px-2.5 py-0.5 text-[11px] font-medium transition-colors",
                    tokenDays === days
                      ? "bg-background text-foreground shadow-sm"
                      : "text-muted-foreground hover:text-foreground",
                  )}
                >
                  {label}
                </button>
              ))}
            </div>
          </div>

          {dailyTokenData.length === 0 ? (
            <div
              className="flex flex-1 items-center justify-center rounded-lg border border-dashed bg-muted/10 text-xs text-muted-foreground"
              style={{ minHeight: 180 }}
            >
              No usage data for this period.
            </div>
          ) : (
            <ChartContainer config={DAILY_TREND_CONFIG} className="h-[200px] w-full">
              <BarChart data={dailyTokenData} margin={{ top: 4, right: 4, bottom: 0, left: 0 }} maxBarSize={40}>
                <CartesianGrid vertical={false} />
                <XAxis
                  dataKey="date"
                  tickLine={false}
                  axisLine={false}
                  tick={{ fontSize: 10 }}
                  tickMargin={6}
                  interval="preserveStartEnd"
                />
                <YAxis
                  tickFormatter={(v) => fmtTokens(Number(v))}
                  tickLine={false}
                  axisLine={false}
                  tick={{ fontSize: 10 }}
                  width={44}
                />
                <ChartTooltip
                  cursor={false}
                  content={
                    <ChartTooltipContent
                      indicator="line"
                      formatter={(value, name) => (
                        <div className="flex w-full items-center justify-between gap-4">
                          <span>
                            {(DAILY_TREND_CONFIG as Record<string, { label: string }>)[String(name)]?.label ??
                              String(name)}
                          </span>
                          <span className="font-mono font-semibold tabular-nums">{fmtTokens(Number(value))}</span>
                        </div>
                      )}
                    />
                  }
                />
                <Bar dataKey="input" stackId="1" fill="var(--color-input)" radius={[0, 0, 0, 0]} />
                <Bar dataKey="output" stackId="1" fill="var(--color-output)" radius={[0, 0, 0, 0]} />
                <Bar dataKey="cacheRead" stackId="1" fill="var(--color-cacheRead)" radius={[4, 4, 0, 0]} />
              </BarChart>
            </ChartContainer>
          )}
        </div>
      </div>
    </Card>
  );
}
