"use client";

import * as React from "react";

import {
  ChevronRightIcon,
  ClipboardCheckIcon,
  FlaskConicalIcon,
  RefreshCwIcon,
  SearchIcon,
  ShieldCheckIcon,
  ShieldIcon,
} from "lucide-react";

import { CopyButton } from "@/components/copy-button";
import { Markdown } from "@/components/markdown";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Spinner } from "@/components/ui/spinner";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api } from "@/lib/api";
import { fmtShortDateTime } from "@/lib/format";
import type {
  TaskCoverageEntry,
  TaskCoverageLedger,
  TaskCoverageOutcome,
  TaskTestObject,
  TaskThreatModel,
} from "@/lib/types";
import { cn } from "@/lib/utils";

type OutcomeFilter = "all" | TaskCoverageOutcome;

const OUTCOME_META: Record<TaskCoverageOutcome, { label: string; badgeClass: string; activePillClass: string }> = {
  reported: {
    label: "Reported",
    badgeClass: "border-red-500/25 bg-red-500/15 text-red-600 dark:text-red-400",
    activePillClass: "border-red-500/40 bg-red-500/15 text-red-700 dark:text-red-300",
  },
  no_issue_found: {
    label: "No issue",
    badgeClass: "border-emerald-500/25 bg-emerald-500/15 text-emerald-600 dark:text-emerald-400",
    activePillClass: "border-emerald-500/40 bg-emerald-500/15 text-emerald-700 dark:text-emerald-300",
  },
  ruled_out: {
    label: "Ruled out",
    badgeClass: "border-slate-500/25 bg-slate-500/15 text-slate-600 dark:text-slate-400",
    activePillClass: "border-slate-500/40 bg-slate-500/15 text-slate-700 dark:text-slate-300",
  },
  not_applicable: {
    label: "N/A",
    badgeClass: "border-border bg-muted text-muted-foreground",
    activePillClass: "border-foreground/30 bg-muted text-foreground",
  },
  needs_follow_up: {
    label: "Follow-up",
    badgeClass: "border-amber-500/25 bg-amber-500/15 text-amber-600 dark:text-amber-400",
    activePillClass: "border-amber-500/40 bg-amber-500/15 text-amber-700 dark:text-amber-300",
  },
};

const OUTCOME_ORDER: TaskCoverageOutcome[] = [
  "reported",
  "no_issue_found",
  "ruled_out",
  "not_applicable",
  "needs_follow_up",
];

const EMPTY_LEDGER: TaskCoverageLedger = {
  entries: [],
  summary: {
    total: 0,
    reported: 0,
    no_issue_found: 0,
    ruled_out: 0,
    not_applicable: 0,
    needs_follow_up: 0,
  },
};

function outcomeLabel(outcome: string): string {
  if (outcome in OUTCOME_META) return OUTCOME_META[outcome as TaskCoverageOutcome].label;
  return outcome;
}

function outcomeBadgeClass(outcome: string): string {
  if (outcome in OUTCOME_META) return OUTCOME_META[outcome as TaskCoverageOutcome].badgeClass;
  return "border-border bg-muted text-muted-foreground";
}

function formatDetailValue(value: unknown): string {
  if (value === null || value === undefined) return "";
  if (typeof value === "string" || typeof value === "number" || typeof value === "boolean") return String(value);
  try {
    return JSON.stringify(value);
  } catch {
    return String(value);
  }
}

export function SecurityAnalysisTab({ taskId }: { taskId: string }) {
  const [ledger, setLedger] = React.useState<TaskCoverageLedger>(EMPTY_LEDGER);
  const [threatModels, setThreatModels] = React.useState<TaskThreatModel[]>([]);
  const [testObjects, setTestObjects] = React.useState<TaskTestObject[]>([]);
  const [loading, setLoading] = React.useState(true);
  const [refreshing, setRefreshing] = React.useState(false);

  const [outcomeFilter, setOutcomeFilter] = React.useState<OutcomeFilter>("all");
  const [ledgerQuery, setLedgerQuery] = React.useState("");
  const [expandedEntryId, setExpandedEntryId] = React.useState<number | null>(null);
  const [selectedModelKey, setSelectedModelKey] = React.useState<string>("");

  const load = React.useCallback(
    async (manual = false) => {
      if (manual) setRefreshing(true);
      try {
        const [ledgerRes, modelsRes, objectsRes] = await Promise.allSettled([
          api.taskCoverageLedger(taskId),
          api.taskThreatModels(taskId),
          api.taskTestObjects(taskId),
        ]);
        if (ledgerRes.status === "fulfilled") setLedger(ledgerRes.value);
        if (modelsRes.status === "fulfilled") setThreatModels(modelsRes.value);
        if (objectsRes.status === "fulfilled") setTestObjects(objectsRes.value);
      } finally {
        setLoading(false);
        if (manual) setRefreshing(false);
      }
    },
    [taskId],
  );

  React.useEffect(() => {
    setLoading(true);
    setOutcomeFilter("all");
    setLedgerQuery("");
    setExpandedEntryId(null);
    setSelectedModelKey("");
    void load(false);
    const timer = setInterval(() => {
      void load(false);
    }, 10000);
    return () => clearInterval(timer);
  }, [load]);

  React.useEffect(() => {
    if (threatModels.length === 0) {
      setSelectedModelKey("");
      return;
    }
    if (!threatModels.some((m) => m.target_key === selectedModelKey)) {
      setSelectedModelKey(threatModels[0].target_key);
    }
  }, [threatModels, selectedModelKey]);

  const filteredEntries = React.useMemo<TaskCoverageEntry[]>(() => {
    const needle = ledgerQuery.trim().toLowerCase();
    return ledger.entries.filter((entry) => {
      if (outcomeFilter !== "all" && entry.outcome !== outcomeFilter) return false;
      if (!needle) return true;
      return [entry.surface, entry.risk_area, entry.evidence, entry.worker].some((field) =>
        field.toLowerCase().includes(needle),
      );
    });
  }, [ledger.entries, outcomeFilter, ledgerQuery]);

  const activeThreatModel = threatModels.find((m) => m.target_key === selectedModelKey) ?? threatModels[0] ?? null;

  if (loading) {
    return (
      <div className="flex min-h-48 items-center justify-center">
        <Spinner />
      </div>
    );
  }

  return (
    <div className="flex flex-col gap-4">
      {/* 1. Negative-Space Coverage Ledger */}
      <Card>
        <CardHeader className="flex flex-row flex-wrap items-start justify-between gap-2">
          <div className="flex flex-col gap-1">
            <CardTitle className="flex items-center gap-2 text-base">
              <ClipboardCheckIcon className="size-4 text-primary" /> Coverage ledger
              <Badge variant="secondary" className="font-mono text-xs tabular-nums">
                {ledger.summary.total}
              </Badge>
            </CardTitle>
            <CardDescription>
              Tested surfaces and risk areas, including ruled-out and no-issue checks.
            </CardDescription>
          </div>
          <Button
            size="sm"
            variant="outline"
            onClick={() => void load(true)}
            disabled={refreshing}
            aria-label="Refresh threat and coverage data"
          >
            <RefreshCwIcon className={cn("size-3.5", refreshing && "animate-spin")} />
            Refresh
          </Button>
        </CardHeader>

        <CardContent className="flex flex-col gap-3">
          {/* Outcome KPI filter pills + search */}
          <div className="flex flex-wrap items-center gap-2">
            <div className="flex flex-wrap items-center gap-1.5">
              <button
                type="button"
                onClick={() => setOutcomeFilter("all")}
                className={cn(
                  "inline-flex items-center gap-1.5 rounded-md border px-2.5 py-1 text-xs font-medium transition-colors",
                  outcomeFilter === "all"
                    ? "border-foreground bg-foreground text-background"
                    : "border-border bg-background text-muted-foreground hover:text-foreground",
                )}
              >
                All
                <span className="font-mono tabular-nums">{ledger.summary.total}</span>
              </button>
              {OUTCOME_ORDER.map((outcome) => {
                const meta = OUTCOME_META[outcome];
                const count = ledger.summary[outcome] ?? 0;
                const active = outcomeFilter === outcome;
                return (
                  <button
                    key={outcome}
                    type="button"
                    onClick={() => setOutcomeFilter(active ? "all" : outcome)}
                    className={cn(
                      "inline-flex items-center gap-1.5 rounded-md border px-2.5 py-1 text-xs font-medium transition-colors",
                      active
                        ? meta.activePillClass
                        : "border-border bg-background text-muted-foreground hover:text-foreground",
                    )}
                  >
                    {meta.label}
                    <span className="font-mono tabular-nums">{count}</span>
                  </button>
                );
              })}
            </div>

            {ledger.entries.length > 0 && (
              <div className="relative ml-auto w-full sm:w-56">
                <SearchIcon className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground" />
                <Input
                  value={ledgerQuery}
                  onChange={(e) => setLedgerQuery(e.target.value)}
                  placeholder="Filter surface or risk"
                  aria-label="Filter coverage ledger"
                  className="h-8 pl-8 text-xs"
                />
              </div>
            )}
          </div>

          {filteredEntries.length > 0 ? (
            <div className="overflow-x-auto rounded-md border">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead className="w-56">Surface</TableHead>
                    <TableHead className="w-44">Risk Area</TableHead>
                    <TableHead className="w-28">Outcome</TableHead>
                    <TableHead>Evidence</TableHead>
                    <TableHead className="w-32">Worker</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {filteredEntries.map((entry) => {
                    const hasHistory = entry.history.length > 0;
                    const expanded = expandedEntryId === entry.id;
                    return (
                      <React.Fragment key={entry.id}>
                        <TableRow>
                          <TableCell className="align-top whitespace-normal">
                            <code className="break-all font-mono text-xs">{entry.surface}</code>
                          </TableCell>
                          <TableCell className="align-top text-xs font-medium whitespace-normal">
                            {entry.risk_area}
                          </TableCell>
                          <TableCell className="align-top">
                            <Badge variant="outline" className={cn("text-xs", outcomeBadgeClass(entry.outcome))}>
                              {outcomeLabel(entry.outcome)}
                            </Badge>
                          </TableCell>
                          <TableCell className="align-top text-xs leading-relaxed whitespace-normal">
                            <p className="text-foreground/90">{entry.evidence || "—"}</p>
                            {hasHistory && (
                              <button
                                type="button"
                                onClick={() => setExpandedEntryId(expanded ? null : entry.id)}
                                className="mt-1 inline-flex items-center gap-1 text-[11px] text-muted-foreground hover:text-foreground"
                              >
                                <ChevronRightIcon
                                  className={cn("size-3 transition-transform", expanded && "rotate-90")}
                                />
                                History ({entry.history.length})
                              </button>
                            )}
                          </TableCell>
                          <TableCell className="align-top">
                            <div className="flex flex-col gap-0.5">
                              <Badge variant="outline" className="w-fit font-mono text-[11px]">
                                {entry.worker || "—"}
                              </Badge>
                              <span className="text-[11px] tabular-nums text-muted-foreground">
                                {fmtShortDateTime(entry.updated_at)}
                              </span>
                            </div>
                          </TableCell>
                        </TableRow>
                        {expanded && hasHistory && (
                          <TableRow className="bg-muted/30 hover:bg-muted/30">
                            <TableCell colSpan={5} className="py-2.5 whitespace-normal">
                              <div className="flex flex-col gap-1.5 pl-2">
                                <span className="text-[11px] font-medium text-muted-foreground">
                                  Previous checks
                                </span>
                                {entry.history.map((item, idx) => (
                                  <div
                                    key={`${entry.id}-hist-${item.updated_at}-${idx}`}
                                    className="flex flex-wrap items-start gap-2 rounded border bg-background px-2.5 py-1.5 text-xs"
                                  >
                                    <Badge
                                      variant="outline"
                                      className={cn("shrink-0 text-[11px]", outcomeBadgeClass(item.outcome))}
                                    >
                                      {outcomeLabel(item.outcome)}
                                    </Badge>
                                    <span className="min-w-0 flex-1 text-muted-foreground">{item.evidence}</span>
                                    <code className="shrink-0 rounded bg-muted px-1.5 py-0.5 font-mono text-[11px]">
                                      {item.worker}
                                    </code>
                                    <span className="shrink-0 text-[11px] tabular-nums text-muted-foreground">
                                      {fmtShortDateTime(item.updated_at)}
                                    </span>
                                  </div>
                                ))}
                              </div>
                            </TableCell>
                          </TableRow>
                        )}
                      </React.Fragment>
                    );
                  })}
                </TableBody>
              </Table>
            </div>
          ) : (
            <p className="rounded-md border border-dashed py-8 text-center text-sm text-muted-foreground">
              {ledger.entries.length === 0
                ? "No coverage entries recorded for this task yet."
                : "No coverage entries match the current filter."}
            </p>
          )}
        </CardContent>
      </Card>

      {/* 2. Target Threat Model */}
      <Card>
        <CardHeader className="flex flex-row flex-wrap items-start justify-between gap-2">
          <div className="flex flex-col gap-1">
            <CardTitle className="flex items-center gap-2 text-base">
              <ShieldIcon className="size-4 text-primary" /> Target threat model
              {threatModels.length > 0 && (
                <Badge variant="secondary" className="font-mono text-xs tabular-nums">
                  {threatModels.length}
                </Badge>
              )}
            </CardTitle>
            <CardDescription>
              Trust boundaries, attack surface notes, and worker amendments for each target.
            </CardDescription>
          </div>
          {activeThreatModel?.content_md && (
            <CopyButton text={activeThreatModel.content_md} successMessage="Threat model copied" />
          )}
        </CardHeader>

        <CardContent className="flex flex-col gap-3">
          {threatModels.length > 1 && (
            <div className="flex flex-wrap gap-1.5">
              {threatModels.map((model) => (
                <button
                  key={model.id}
                  type="button"
                  onClick={() => setSelectedModelKey(model.target_key)}
                  className={cn(
                    "rounded-md border px-2.5 py-1 font-mono text-xs transition-colors",
                    model.target_key === activeThreatModel?.target_key
                      ? "border-foreground bg-foreground text-background"
                      : "border-border bg-background text-muted-foreground hover:text-foreground",
                  )}
                >
                  {model.target_key}
                </button>
              ))}
            </div>
          )}

          {activeThreatModel ? (
            <div className="flex flex-col gap-3">
              <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
                <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-foreground">
                  {activeThreatModel.target_key}
                </code>
                {activeThreatModel.updated_by && (
                  <span>
                    Updated by <code className="rounded bg-muted px-1 py-0.5 font-mono">{activeThreatModel.updated_by}</code>
                  </span>
                )}
                <span className="tabular-nums">{fmtShortDateTime(activeThreatModel.updated_at)}</span>
              </div>

              <div className="rounded-md border bg-muted/20 p-4">
                {activeThreatModel.content_md.trim() ? (
                  <Markdown text={activeThreatModel.content_md} />
                ) : (
                  <p className="text-sm text-muted-foreground">Threat model body is empty.</p>
                )}
              </div>

              {activeThreatModel.amendments.length > 0 && (
                <div className="flex flex-col gap-2">
                  <div className="flex items-center gap-1.5 text-xs font-medium text-muted-foreground">
                    <span>Amendments</span>
                    <Badge variant="outline" className="px-1.5 py-0 font-mono text-[11px] tabular-nums">
                      {activeThreatModel.amendments.length}
                    </Badge>
                  </div>
                  <div className="flex flex-col gap-1.5">
                    {activeThreatModel.amendments.map((amendment, idx) => (
                      <div
                        key={`${activeThreatModel.id}-amend-${amendment.created_at}-${idx}`}
                        className="flex flex-col gap-1 rounded-md border bg-background px-3 py-2 text-xs"
                      >
                        <div className="flex flex-wrap items-center gap-2 text-muted-foreground">
                          <Badge variant="outline" className="font-mono text-[11px]">
                            {amendment.author || "worker"}
                          </Badge>
                          <span className="tabular-nums">{fmtShortDateTime(amendment.created_at)}</span>
                        </div>
                        <p className="leading-relaxed text-foreground whitespace-pre-wrap">{amendment.note}</p>
                      </div>
                    ))}
                  </div>
                </div>
              )}
            </div>
          ) : (
            <p className="rounded-md border border-dashed py-8 text-center text-sm text-muted-foreground">
              No threat model recorded for this task yet.
            </p>
          )}
        </CardContent>
      </Card>

      {/* 3. Registered Test Objects */}
      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-base">
            <FlaskConicalIcon className="size-4 text-primary" /> Registered test objects
            <Badge variant="secondary" className="font-mono text-xs tabular-nums">
              {testObjects.length}
            </Badge>
          </CardTitle>
          <CardDescription>
            Test accounts and entities created during exploration, auto-cleared for action approvals.
          </CardDescription>
        </CardHeader>
        <CardContent>
          {testObjects.length > 0 ? (
            <div className="overflow-x-auto rounded-md border">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>Identifier</TableHead>
                    <TableHead className="w-32">Kind</TableHead>
                    <TableHead className="w-36">Source</TableHead>
                    <TableHead>Details</TableHead>
                    <TableHead className="w-36">Worker</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {testObjects.map((obj) => {
                    const detailEntries = Object.entries(obj.details ?? {}).filter(
                      ([, v]) => v !== null && v !== undefined && String(v).trim() !== "",
                    );
                    return (
                      <TableRow key={obj.id}>
                        <TableCell className="align-top whitespace-normal">
                          <div className="flex items-center gap-1.5">
                            <ShieldCheckIcon className="size-3.5 shrink-0 text-emerald-600 dark:text-emerald-400" />
                            <code className="break-all font-mono text-xs">{obj.identifier}</code>
                          </div>
                        </TableCell>
                        <TableCell className="align-top">
                          <Badge variant="outline" className="font-mono text-xs">
                            {obj.kind}
                          </Badge>
                        </TableCell>
                        <TableCell className="align-top text-xs text-muted-foreground">{obj.source || "—"}</TableCell>
                        <TableCell className="align-top whitespace-normal">
                          {detailEntries.length > 0 ? (
                            <div className="flex flex-wrap gap-1">
                              {detailEntries.map(([k, v]) => (
                                <span
                                  key={k}
                                  className="rounded bg-muted px-1.5 py-0.5 font-mono text-[11px] text-muted-foreground"
                                >
                                  {k}={formatDetailValue(v)}
                                </span>
                              ))}
                            </div>
                          ) : (
                            <span className="text-xs text-muted-foreground">—</span>
                          )}
                        </TableCell>
                        <TableCell className="align-top">
                          <div className="flex flex-col gap-0.5">
                            <Badge variant="outline" className="w-fit font-mono text-[11px]">
                              {obj.worker || "—"}
                            </Badge>
                            <span className="text-[11px] tabular-nums text-muted-foreground">
                              {fmtShortDateTime(obj.created_at)}
                            </span>
                          </div>
                        </TableCell>
                      </TableRow>
                    );
                  })}
                </TableBody>
              </Table>
            </div>
          ) : (
            <p className="rounded-md border border-dashed py-8 text-center text-sm text-muted-foreground">
              No test objects registered for this task yet.
            </p>
          )}
        </CardContent>
      </Card>
    </div>
  );
}
