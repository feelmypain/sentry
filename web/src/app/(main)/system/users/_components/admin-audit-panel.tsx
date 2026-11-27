"use client";

import * as React from "react";

import { ChevronLeftIcon, ChevronRightIcon, RefreshCwIcon, SearchIcon } from "lucide-react";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Spinner } from "@/components/ui/spinner";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from "@/components/ui/tooltip";
import { api } from "@/lib/api";
import { fmtDateTime, fmtRelTime } from "@/lib/format";
import type { AdminAuditLog } from "@/lib/types";
import { cn } from "@/lib/utils";

const PAGE_LIMIT = 25;

const AUDIT_ACTIONS = [
  "user.create",
  "user.update",
  "user.delete",
  "user.password_reset",
  "user.revoke_sessions",
  "user.task_control",
  "user.tasks_pause_all",
  "user.workspace_clear",
] as const;

function actionBadgeClass(action: string): string {
  if (action === "user.delete" || action === "user.workspace_clear") {
    return "border-destructive/30 bg-destructive/10 text-destructive";
  }
  if (action === "user.revoke_sessions" || action === "user.password_reset" || action === "user.tasks_pause_all") {
    return "border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-400";
  }
  if (action === "user.create") {
    return "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-400";
  }
  return "border-border bg-muted/50 text-foreground";
}

function formatDetailValue(value: unknown): string {
  if (Array.isArray(value)) return value.length <= 3 ? value.map(String).join(",") : `[${value.length}]`;
  if (value && typeof value === "object") return JSON.stringify(value);
  return String(value);
}

function formatAuditDetail(detail: Record<string, unknown> | null | undefined): string {
  if (!detail || typeof detail !== "object") return "—";
  const parts: string[] = [];
  for (const [key, value] of Object.entries(detail)) {
    if (value === undefined || value === null || value === "") continue;
    parts.push(`${key}=${formatDetailValue(value)}`);
  }
  return parts.length > 0 ? parts.join(" · ") : "—";
}

export interface AdminAuditPanelProps {
  refreshKey?: number;
}

export function AdminAuditPanel({ refreshKey = 0 }: AdminAuditPanelProps) {
  const [searchInput, setSearchInput] = React.useState("");
  const [debouncedQuery, setDebouncedQuery] = React.useState("");
  const [actionFilter, setActionFilter] = React.useState("all");
  const [offset, setOffset] = React.useState(0);
  const [items, setItems] = React.useState<AdminAuditLog[]>([]);
  const [total, setTotal] = React.useState(0);
  const [loading, setLoading] = React.useState(true);
  const [error, setError] = React.useState("");
  const requestSeqRef = React.useRef(0);

  React.useEffect(() => {
    const timer = window.setTimeout(() => {
      setDebouncedQuery(searchInput.trim());
      setOffset(0);
    }, 250);
    return () => window.clearTimeout(timer);
  }, [searchInput]);

  const load = React.useCallback(async () => {
    const seq = ++requestSeqRef.current;
    setLoading(true);
    setError("");
    try {
      const res = await api.adminAuditLogs({
        q: debouncedQuery || undefined,
        action: actionFilter === "all" ? undefined : actionFilter,
        limit: PAGE_LIMIT,
        offset,
      });
      if (seq !== requestSeqRef.current) return;
      setItems(res.items);
      setTotal(res.total);
    } catch (err) {
      if (seq !== requestSeqRef.current) return;
      setError((err as Error).message || "Failed to load audit log");
    } finally {
      if (seq === requestSeqRef.current) setLoading(false);
    }
  }, [debouncedQuery, actionFilter, offset]);

  React.useEffect(() => {
    void refreshKey;
    void load();
  }, [load, refreshKey]);

  const currentPage = Math.floor(offset / PAGE_LIMIT) + 1;
  const pageCount = Math.max(1, Math.ceil(total / PAGE_LIMIT));
  const rangeStart = total === 0 ? 0 : offset + 1;
  const rangeEnd = Math.min(offset + items.length, total);

  return (
    <TooltipProvider>
      <Card className="gap-0 border-border/70 py-0">
        <div className="flex flex-col gap-3 border-border/70 border-b p-4 sm:flex-row sm:items-center sm:justify-between">
          <div className="relative w-full sm:max-w-xs">
            <SearchIcon className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground" />
            <Input
              value={searchInput}
              placeholder="Search actor, target, detail, IP..."
              className="pl-8 text-sm"
              aria-label="Search audit log"
              onChange={(e) => setSearchInput(e.target.value)}
            />
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <Select
              value={actionFilter}
              onValueChange={(value) => {
                setActionFilter(value);
                setOffset(0);
              }}
            >
              <SelectTrigger className="w-48" aria-label="Filter by action">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="all">All actions</SelectItem>
                {AUDIT_ACTIONS.map((action) => (
                  <SelectItem key={action} value={action} className="font-mono text-xs">
                    {action}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>

            <Button
              type="button"
              variant="outline"
              size="sm"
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

        {error ? (
          <div className="p-6 text-destructive text-sm">{error}</div>
        ) : loading && items.length === 0 ? (
          <div className="flex items-center justify-center gap-2 py-14 text-muted-foreground text-sm">
            <Spinner />
            Loading audit log...
          </div>
        ) : items.length === 0 ? (
          <div className="py-12 text-center text-muted-foreground text-sm">No audit events found.</div>
        ) : (
          <div className="overflow-x-auto">
            <Table>
              <TableHeader>
                <TableRow className="border-border/70 hover:bg-transparent">
                  <TableHead className="w-28 pl-4">Time</TableHead>
                  <TableHead className="w-32">Actor</TableHead>
                  <TableHead className="w-44">Action</TableHead>
                  <TableHead className="w-32">Target</TableHead>
                  <TableHead>Details</TableHead>
                  <TableHead className="w-32 pr-4 text-right">IP</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {items.map((row) => {
                  const detailText = formatAuditDetail(row.detail);
                  return (
                    <TableRow key={row.id} className="border-border/70">
                      <TableCell className="pl-4">
                        <Tooltip>
                          <TooltipTrigger asChild>
                            <span className="cursor-default whitespace-nowrap text-muted-foreground text-xs tabular-nums">
                              {fmtRelTime(row.created_at)}
                            </span>
                          </TooltipTrigger>
                          <TooltipContent>{fmtDateTime(row.created_at)}</TooltipContent>
                        </Tooltip>
                      </TableCell>
                      <TableCell className="font-medium font-mono text-xs">{row.actor || "—"}</TableCell>
                      <TableCell>
                        <Badge
                          variant="outline"
                          className={cn("font-mono text-[11px] font-normal", actionBadgeClass(row.action))}
                        >
                          {row.action}
                        </Badge>
                      </TableCell>
                      <TableCell className="font-mono text-xs">{row.target || "—"}</TableCell>
                      <TableCell className="max-w-sm">
                        <span
                          className="block truncate font-mono text-muted-foreground text-xs"
                          title={detailText !== "—" ? detailText : undefined}
                        >
                          {detailText}
                        </span>
                      </TableCell>
                      <TableCell className="pr-4 text-right font-mono text-muted-foreground text-xs tabular-nums">
                        {row.ip || "—"}
                      </TableCell>
                    </TableRow>
                  );
                })}
              </TableBody>
            </Table>
          </div>
        )}

        {total > PAGE_LIMIT && (
          <div className="flex items-center justify-between gap-2 border-border/70 border-t px-4 py-2.5 text-muted-foreground text-xs">
            <span className="tabular-nums">
              {rangeStart}–{rangeEnd} of {total}
            </span>
            <div className="flex items-center gap-1.5">
              <Button
                type="button"
                variant="outline"
                size="xs"
                disabled={loading || offset === 0}
                onClick={() => setOffset((prev) => Math.max(0, prev - PAGE_LIMIT))}
              >
                <ChevronLeftIcon />
                Previous
              </Button>
              <span className="px-1.5 tabular-nums">
                {currentPage} / {pageCount}
              </span>
              <Button
                type="button"
                variant="outline"
                size="xs"
                disabled={loading || offset + PAGE_LIMIT >= total}
                onClick={() => setOffset((prev) => prev + PAGE_LIMIT)}
              >
                Next
                <ChevronRightIcon />
              </Button>
            </div>
          </div>
        )}
      </Card>
    </TooltipProvider>
  );
}
