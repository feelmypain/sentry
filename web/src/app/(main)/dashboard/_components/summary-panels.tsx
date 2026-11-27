"use client";

import * as React from "react";

import Link from "next/link";

import { ActivityIcon, ArrowUpRightIcon, NetworkIcon, ShieldCheckIcon } from "lucide-react";

import { Badge } from "@/components/ui/badge";
import { Card } from "@/components/ui/card";
import type { InterceptPending, LLMProfile, Settings, Stats, TrafficExchange } from "@/lib/types";
import { cn } from "@/lib/utils";

const ASSET_TYPE_LABELS: Record<string, string> = {
  root_domain: "Root domain",
  ip: "IP",
  subdomain: "Subdomain",
  app: "App",
  service: "Service",
  endpoint: "Endpoint",
};

const ASSET_COLORS: Record<string, string> = {
  root_domain: "bg-blue-500",
  ip: "bg-indigo-400",
  subdomain: "bg-violet-500",
  app: "bg-orange-400",
  service: "bg-cyan-500",
  endpoint: "bg-emerald-500",
};

function statusColor(code: number): string {
  if (code < 300) return "text-emerald-600 dark:text-emerald-400";
  if (code < 400) return "text-blue-600 dark:text-blue-400";
  if (code < 500) return "text-amber-600 dark:text-amber-400";
  return "text-red-600 dark:text-red-400";
}

function statusBg(code: number): string {
  if (code < 300) return "bg-emerald-500";
  if (code < 400) return "bg-blue-400";
  if (code < 500) return "bg-amber-400";
  return "bg-red-400";
}

function SectionTitle({
  icon: Icon,
  children,
  sub,
}: {
  icon: React.ElementType;
  children: React.ReactNode;
  sub?: React.ReactNode;
}) {
  return (
    <div className="mb-3 flex items-center justify-between border-b pb-3">
      <div className="flex items-center gap-2 text-sm font-semibold">
        <Icon className="size-4 text-muted-foreground" />
        {children}
      </div>
      {sub && <span className="text-xs text-muted-foreground tabular-nums">{sub}</span>}
    </div>
  );
}

interface SummaryPanelsProps {
  assetByType: [string, number][];
  assetMax: number;
  totalAssets: number;
  traffic: TrafficExchange[];
  trafficTotal: number;
  stats: Stats | null;
  settings: Settings | null;
  activeProfile?: LLMProfile;
  pending: InterceptPending[];
}

export function SummaryPanels({
  assetByType,
  assetMax,
  totalAssets,
  traffic,
  trafficTotal,
  stats,
  settings,
  activeProfile,
  pending,
}: SummaryPanelsProps) {
  const trafficByCodes = React.useMemo(() => {
    const m: Record<number, number> = {};
    for (const e of traffic ?? []) {
      const bucket = Math.floor((e.status ?? 0) / 100) * 100;
      m[bucket] = (m[bucket] ?? 0) + 1;
    }
    return Object.entries(m)
      .sort(([a], [b]) => Number(a) - Number(b))
      .map(([code, n]) => ({ code: Number(code), n }));
  }, [traffic]);

  const trafficMax = Math.max(...trafficByCodes.map((x) => x.n), 1);
  const recentTraffic = React.useMemo(
    () => [...(traffic ?? [])].sort((a, b) => (Date.parse(b.ts ?? "") || 0) - (Date.parse(a.ts ?? "") || 0)).slice(0, 5),
    [traffic],
  );
  const safePending = pending ?? [];
  const pendingCount = safePending.length;

  return (
    <div className="grid grid-cols-1 gap-4 lg:grid-cols-3">
      {/* Asset distribution */}
      <Card className="gap-0 p-5">
        <SectionTitle icon={NetworkIcon} sub="By type">
          Asset distribution
        </SectionTitle>

        {assetByType.length === 0 ? (
          <div className="py-8 text-center text-xs text-muted-foreground">No assets yet.</div>
        ) : (
          <div className="flex flex-col gap-2.5">
            {assetByType.map(([type, count]) => {
              const label = ASSET_TYPE_LABELS[type] ?? type;
              return (
                <div key={type} className="flex items-center gap-2.5 text-xs">
                  <span
                    className="w-24 shrink-0 truncate text-right text-xs text-muted-foreground"
                    title={label}
                  >
                    {label}
                  </span>
                  <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-muted">
                    <div
                      className={cn("h-full rounded-full", ASSET_COLORS[type] ?? "bg-slate-400")}
                      style={{ width: `${(count / assetMax) * 100}%` }}
                    />
                  </div>
                  <span className="min-w-9 text-right font-medium tabular-nums">{count}</span>
                </div>
              );
            })}
          </div>
        )}

        <div className="mt-4 border-t pt-3 text-xs text-muted-foreground tabular-nums">{totalAssets} total assets</div>
      </Card>

      {/* Traffic status codes */}
      <Card className="gap-0 p-5">
        <SectionTitle icon={ActivityIcon} sub={`${trafficTotal} requests`}>
          Traffic status codes
        </SectionTitle>

        {trafficByCodes.length === 0 ? (
          <div className="py-8 text-center text-xs text-muted-foreground">No traffic yet.</div>
        ) : (
          <>
            <div className="mb-3 flex items-end gap-2" style={{ height: 56 }}>
              {trafficByCodes.map(({ code, n }) => (
                <div key={code} className="flex flex-1 flex-col items-center gap-1">
                  <span className="text-[11px] tabular-nums text-muted-foreground">{n}</span>
                  <div
                    className={cn("min-h-1 w-full rounded-sm opacity-80", statusBg(code))}
                    style={{ height: Math.max(4, (n / trafficMax) * 36) }}
                  />
                  <span className={cn("font-mono text-[11px]", statusColor(code))}>{code}</span>
                </div>
              ))}
            </div>

            <div className="border-t pt-3">
              <div className="mb-2 text-xs font-medium text-muted-foreground">Recent requests</div>
              <div className="flex flex-col gap-1.5">
                {recentTraffic.map((e) => (
                  <div key={e.id} className="flex items-center gap-2 text-xs">
                    <span
                      className={cn(
                        "shrink-0 rounded border px-1.5 py-0 font-mono text-[10px]",
                        e.method === "GET"
                          ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400"
                          : "border-blue-500/30 bg-blue-500/10 text-blue-600 dark:text-blue-400",
                      )}
                    >
                      {e.method}
                    </span>
                    <span className="min-w-0 flex-1 truncate text-muted-foreground">
                      {e.host}
                      {(e.url ?? "").replace(/^https?:\/\/[^/]+/, "").substring(0, 30)}
                    </span>
                    <span className={cn("shrink-0 font-mono text-[11px]", statusColor(e.status))}>{e.status}</span>
                  </div>
                ))}
              </div>
            </div>
          </>
        )}
      </Card>

      {/* System status & pending approvals */}
      <Card className="gap-0 p-5">
        <SectionTitle icon={ShieldCheckIcon}>System status</SectionTitle>

        <div className="flex flex-col gap-2">
          <div className="flex items-center justify-between rounded-lg border bg-muted/20 px-3 py-2">
            <div className="text-xs text-muted-foreground">LLM provider</div>
            <Badge
              variant="outline"
              className={cn(
                "text-[11px]",
                stats?.llm_configured
                  ? "border-emerald-500/30 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400"
                  : "border-red-500/30 bg-red-500/10 text-red-600 dark:text-red-400",
              )}
            >
              {stats?.llm_configured ? "Configured" : "Not configured"}
            </Badge>
          </div>

          <div className="flex items-center justify-between rounded-lg border bg-muted/20 px-3 py-2">
            <div className="text-xs text-muted-foreground">Traffic capture</div>
            <Badge
              variant="outline"
              className={cn(
                "text-[11px]",
                settings?.traffic_capture
                  ? "border-violet-500/30 bg-violet-500/10 text-violet-600 dark:text-violet-400"
                  : "text-muted-foreground",
              )}
            >
              {settings?.traffic_capture ? "On" : "Off"}
            </Badge>
          </div>

          {activeProfile && (
            <div className="flex items-center justify-between rounded-lg border bg-muted/20 px-3 py-2">
              <div className="text-xs text-muted-foreground">Default model</div>
              <span className="truncate font-mono text-xs">{activeProfile.model}</span>
            </div>
          )}
        </div>

        {/* pending approvals */}
        {pendingCount > 0 && (
          <div className="mt-3">
            <div className="mb-1.5 text-xs font-medium text-amber-600 dark:text-amber-400">
              Pending approvals ({pendingCount})
            </div>
            <div className="flex flex-col gap-1.5">
              {safePending.slice(0, 3).map((p) => (
                <Link
                  key={p.id}
                  href="/system/intercept/approvals"
                  className="flex items-center justify-between rounded-lg border border-amber-500/20 bg-amber-500/5 px-3 py-2 hover:bg-amber-500/10"
                >
                  <div className="min-w-0">
                    <div className="text-xs font-medium">{p.tool_name}</div>
                    <div className="text-[11px] text-muted-foreground">{p.agent_name}</div>
                  </div>
                  <ArrowUpRightIcon className="size-3.5 shrink-0 text-amber-600 dark:text-amber-400" />
                </Link>
              ))}
              {pendingCount > 3 && (
                <Link
                  href="/system/intercept/approvals"
                  className="text-center text-xs text-muted-foreground hover:text-foreground"
                >
                  {pendingCount - 3} more…
                </Link>
              )}
            </div>
          </div>
        )}

        {pendingCount === 0 && (
          <div className="mt-3 rounded-lg border bg-muted/10 px-3 py-3 text-center text-xs text-muted-foreground">
            <ShieldCheckIcon className="mx-auto mb-1 size-4 text-emerald-500/50" />
            No pending approvals
          </div>
        )}
      </Card>
    </div>
  );
}
