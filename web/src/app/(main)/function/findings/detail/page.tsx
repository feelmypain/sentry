"use client";

import * as React from "react";

import Link from "next/link";
import { useSearchParams } from "next/navigation";

import { ArrowLeftIcon, ArrowUpRightIcon, ShieldAlertIcon } from "lucide-react";
import { toast } from "sonner";

import { CopyButton } from "@/components/copy-button";
import { ConfidenceBadge, CvssBadge } from "@/components/finding-meta-badges";
import { FindingRetestPanel } from "@/components/finding-retest-panel";
import { FindingTrafficPanel } from "@/components/finding-traffic-panel";
import { Markdown } from "@/components/markdown";
import { StatusBadge } from "@/components/status-badge";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Select, SelectContent, SelectGroup, SelectItem, SelectTrigger } from "@/components/ui/select";
import { Separator } from "@/components/ui/separator";
import { SidebarTrigger } from "@/components/ui/sidebar";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { useCurrentUser } from "@/hooks/use-current-user";
import { api } from "@/lib/api";
import { auth } from "@/lib/auth";
import { fmtDateTime } from "@/lib/format";
import { statusMeta } from "@/lib/status";
import type { Finding, FindingStatus, ReportState, Severity } from "@/lib/types";

import { FindingLineageView } from "./lineage";

const SEVERITIES: Severity[] = ["critical", "high", "medium", "low"];
const FINDING_STATUSES: FindingStatus[] = [
  "pending",
  "in_progress",
  "confirmed",
  "resolved",
  "fixed",
  "false_positive",
  "ignored",
  "duplicate",
  "risk_accepted",
];
const REPORT_STATES: ReportState[] = ["none", "submitted", "accepted", "rejected", "duplicate"];

// FieldRow is one label/value line in the right-hand status panel.
function FieldRow({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="flex items-start justify-between gap-3 py-2.5">
      <span className="shrink-0 pt-0.5 text-xs text-muted-foreground">{label}</span>
      <div className="flex min-w-0 flex-col items-end gap-1 text-right text-sm">{children}</div>
    </div>
  );
}

function FindingDetailInner() {
  const currentUser = useCurrentUser();
  const canManageFindings = auth.hasPermission("findings:manage", currentUser);
  const searchParams = useSearchParams();
  const id = searchParams.get("id") ?? "";
  const contextTaskId = searchParams.get("context_task") ?? "";
  const [finding, setFinding] = React.useState<Finding | null>(null);
  const [loaded, setLoaded] = React.useState(false);
  const [tab, setTab] = React.useState("overview");

  const load = React.useCallback(() => {
    if (!id) {
      setLoaded(true);
      return;
    }
    api
      .getFinding(id, contextTaskId || undefined)
      .then((f) => setFinding(f))
      .catch(() => setFinding(null))
      .finally(() => setLoaded(true));
  }, [contextTaskId, id]);
  React.useEffect(() => {
    load();
  }, [load]);

  const changeSeverity = React.useCallback(
    async (next: Severity) => {
      if (!canManageFindings || !finding || finding.inherited || next === finding.severity) return;
      const prev = finding.severity;
      setFinding({ ...finding, severity: next });
      try {
        const updated = await api.setFindingSeverity(id, next);
        setFinding(updated);
        toast.success(`Severity changed to "${statusMeta("severity", next).label}"`);
      } catch (e) {
        setFinding((cur) => (cur ? { ...cur, severity: prev } : cur));
        toast.error("Update failed: " + (e as Error).message);
      }
    },
    [canManageFindings, finding, id],
  );

  const changeStatus = React.useCallback(
    async (next: FindingStatus) => {
      if (!canManageFindings || !finding || finding.inherited || next === finding.status) return;
      const prev = finding.status;
      setFinding({ ...finding, status: next });
      try {
        const updated = await api.patchFinding(id, { status: next });
        setFinding(updated);
        toast.success(`Status changed to "${statusMeta("finding", next).label}"`);
      } catch (e) {
        setFinding((cur) => (cur ? { ...cur, status: prev } : cur));
        toast.error("Update failed: " + (e as Error).message);
      }
    },
    [canManageFindings, finding, id],
  );

  const changeReportState = React.useCallback(
    async (next: ReportState) => {
      const current = finding?.report_state ?? "none";
      if (!canManageFindings || !finding || finding.inherited || next === current) return;
      setFinding({ ...finding, report_state: next });
      try {
        const updated = await api.patchFinding(id, { report_state: next });
        setFinding(updated);
        toast.success(`Report state changed to "${statusMeta("report_state", next).label}"`);
      } catch (e) {
        setFinding((cur) => (cur ? { ...cur, report_state: current } : cur));
        toast.error("Update failed: " + (e as Error).message);
      }
    },
    [canManageFindings, finding, id],
  );

  if (!finding) {
    return (
      <div className="flex flex-1 flex-col items-center justify-center gap-3 p-10 text-center">
        <p className="text-muted-foreground">{loaded ? `Finding ${id} not found` : "Loading…"}</p>
        {loaded && (
          <Button asChild variant="outline">
            <Link href="/function/findings">
              <ArrowLeftIcon /> Back to findings
            </Link>
          </Button>
        )}
      </div>
    );
  }

  const title = (finding.name?.trim() ? finding.name : finding.vulnclass) || "Uncategorized";
  const readOnly = Boolean(finding.inherited) || !canManageFindings;

  return (
    <Tabs value={tab} onValueChange={setTab} className="flex flex-1 flex-col gap-0">
      {/* Sticky header */}
      <header className="sticky top-0 z-10 flex flex-col gap-2 border-b bg-background/95 px-4 py-2.5 backdrop-blur lg:px-6">
        <div className="flex flex-wrap items-center gap-2">
          <SidebarTrigger className="-ml-1" />
          <Button asChild variant="ghost" size="icon" className="size-7">
            <Link href="/function/findings">
              <ArrowLeftIcon />
            </Link>
          </Button>
          <ShieldAlertIcon className="size-4 text-muted-foreground" />
          <h1 className="max-w-md truncate text-sm font-semibold" title={title}>
            {title}
          </h1>
          <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-xs text-muted-foreground">#{finding.id}</code>
          <Separator orientation="vertical" className="mx-1 h-4" />
          <StatusBadge domain="severity" value={finding.severity} dot />
          <StatusBadge domain="finding" value={finding.status} dot />
          {finding.report_state && finding.report_state !== "none" && (
            <StatusBadge domain="report_state" value={finding.report_state} dot />
          )}
          <CvssBadge score={finding.cvss_score} vector={finding.cvss_vector} />
          {finding.cvss_vector?.trim() && (
            <code
              className="hidden max-w-[20rem] truncate rounded bg-muted px-1.5 py-0.5 font-mono text-[11px] text-muted-foreground xl:inline"
              title={finding.cvss_vector}
            >
              {finding.cvss_vector}
            </code>
          )}
          {finding.cwe?.trim() && (
            <Badge variant="outline" className="font-mono text-xs">
              {finding.cwe.trim()}
            </Badge>
          )}
          {finding.cve?.trim() && (
            <Badge variant="outline" className="font-mono text-xs">
              {finding.cve.trim()}
            </Badge>
          )}
          <ConfidenceBadge confidence={finding.confidence} rationale={finding.confidence_rationale} />
          {finding.inherited && finding.source_task_id && (
            <Badge variant="outline">Source task #{finding.source_task_id} · read-only</Badge>
          )}
        </div>
        <TabsList>
          <TabsTrigger value="overview">Overview</TabsTrigger>
          <TabsTrigger value="lineage">Lineage graph</TabsTrigger>
        </TabsList>
      </header>

      {/* Tab content */}
      <div className="flex-1 p-4 lg:p-6">
        {/* Overview: left (summary + evidence) / right (status area) */}
        <TabsContent value="overview" className="mt-0">
          <div className="grid gap-4 lg:grid-cols-3">
            {/* Left column */}
            <div className="flex flex-col gap-4 lg:col-span-2">
              <Card>
                <CardHeader>
                  <CardTitle className="text-sm">Summary</CardTitle>
                </CardHeader>
                <CardContent>
                  <p className="text-sm leading-relaxed whitespace-pre-wrap">{finding.summary || "(no summary)"}</p>
                </CardContent>
              </Card>
              <FindingRetestPanel key={id} findingId={id} readOnly={readOnly} onCompleted={load} />
              <Card>
                <CardHeader>
                  <CardTitle className="text-sm">Evidence / PoC</CardTitle>
                </CardHeader>
                <CardContent>
                  {finding.evidence ? (
                    <pre className="max-h-[46vh] overflow-auto rounded-md bg-muted px-3 py-2 font-mono text-xs whitespace-pre-wrap">
                      {finding.evidence}
                    </pre>
                  ) : (
                    <p className="text-sm text-muted-foreground">(no evidence)</p>
                  )}
                </CardContent>
              </Card>
              <FindingTrafficPanel
                key={id}
                findingId={id}
                contextTask={contextTaskId || undefined}
                readOnly={readOnly}
                onChanged={load}
              />
              {(finding.counterevidence?.trim() || finding.confidence_rationale?.trim()) && (
                <Card>
                  <CardHeader className="flex-row items-center justify-between gap-2">
                    <CardTitle className="text-sm">Counterevidence &amp; Verification</CardTitle>
                    <ConfidenceBadge confidence={finding.confidence} />
                  </CardHeader>
                  <CardContent className="flex flex-col gap-3">
                    {finding.confidence_rationale?.trim() && (
                      <div className="flex flex-col gap-1">
                        <span className="text-xs font-medium text-muted-foreground">Confidence rationale</span>
                        <p className="text-sm leading-relaxed whitespace-pre-wrap">{finding.confidence_rationale}</p>
                      </div>
                    )}
                    {finding.counterevidence?.trim() && (
                      <div className="flex flex-col gap-1">
                        {finding.confidence_rationale?.trim() && (
                          <span className="text-xs font-medium text-muted-foreground">Counterevidence</span>
                        )}
                        <p className="text-sm leading-relaxed whitespace-pre-wrap">{finding.counterevidence}</p>
                      </div>
                    )}
                  </CardContent>
                </Card>
              )}
              {finding.assumptions?.trim() && (
                <Card>
                  <CardHeader>
                    <CardTitle className="text-sm">Assumptions</CardTitle>
                  </CardHeader>
                  <CardContent>
                    <p className="text-sm leading-relaxed whitespace-pre-wrap">{finding.assumptions}</p>
                  </CardContent>
                </Card>
              )}
              {finding.poc_script?.trim() && (
                <Card>
                  <CardHeader className="flex-row items-center justify-between gap-2">
                    <CardTitle className="text-sm">PoC Script</CardTitle>
                    <CopyButton text={finding.poc_script} successMessage="PoC script copied" />
                  </CardHeader>
                  <CardContent>
                    <pre className="max-h-[46vh] overflow-auto rounded-md bg-muted px-3 py-2 font-mono text-xs whitespace-pre">
                      {finding.poc_script}
                    </pre>
                  </CardContent>
                </Card>
              )}
              {finding.remediation?.trim() && (
                <Card>
                  <CardHeader>
                    <CardTitle className="text-sm">Remediation</CardTitle>
                  </CardHeader>
                  <CardContent>
                    <Markdown text={finding.remediation} />
                  </CardContent>
                </Card>
              )}
              {/* Below the evidence: detailed report (Markdown rendered) */}
              <Card>
                <CardHeader className="flex-row items-center justify-between">
                  <CardTitle className="text-sm">Report</CardTitle>
                  {finding.report && <CopyButton text={finding.report} successMessage="Report copied" />}
                </CardHeader>
                <CardContent>
                  {finding.report_stale ? (
                    <Alert>
                      <AlertDescription>Traffic evidence changed. The report is waiting for an update.</AlertDescription>
                    </Alert>
                  ) : null}
                  {finding.report ? (
                    <Markdown text={finding.report} />
                  ) : (
                    <p className="text-sm text-muted-foreground">No report yet.</p>
                  )}
                </CardContent>
              </Card>
            </div>

            {/* Right column: status area */}
            <Card className="h-fit lg:sticky lg:top-24">
              <CardHeader>
                <CardTitle className="text-sm">Status</CardTitle>
              </CardHeader>
              <CardContent className="divide-y">
                {/* Vulnerability ID */}
                <FieldRow label="Vulnerability ID">
                  <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-xs text-muted-foreground">
                    #{finding.id}
                  </code>
                </FieldRow>

                {/* Severity */}
                <FieldRow label="Severity">
                  {readOnly ? (
                    <StatusBadge domain="severity" value={finding.severity} dot />
                  ) : (
                    <Select value={finding.severity} onValueChange={(v) => changeSeverity(v as Severity)}>
                      <SelectTrigger size="sm" className="h-7 w-auto border-none px-1 shadow-none focus-visible:ring-0">
                        <StatusBadge domain="severity" value={finding.severity} dot />
                      </SelectTrigger>
                      <SelectContent position="popper" align="end">
                        <SelectGroup>
                          {SEVERITIES.map((sv) => (
                            <SelectItem key={sv} value={sv}>
                              {statusMeta("severity", sv).label}
                            </SelectItem>
                          ))}
                        </SelectGroup>
                      </SelectContent>
                    </Select>
                  )}
                </FieldRow>

                {/* Status */}
                <FieldRow label="Status">
                  {readOnly ? (
                    <StatusBadge domain="finding" value={finding.status} dot />
                  ) : (
                    <Select value={finding.status} onValueChange={(v) => changeStatus(v as FindingStatus)}>
                      <SelectTrigger size="sm" className="h-7 w-auto border-none px-1 shadow-none focus-visible:ring-0">
                        <StatusBadge domain="finding" value={finding.status} dot />
                      </SelectTrigger>
                      <SelectContent position="popper" align="end">
                        <SelectGroup>
                          {FINDING_STATUSES.map((st) => (
                            <SelectItem key={st} value={st}>
                              {statusMeta("finding", st).label}
                            </SelectItem>
                          ))}
                        </SelectGroup>
                      </SelectContent>
                    </Select>
                  )}
                </FieldRow>

                {/* Report state */}
                <FieldRow label="Report state">
                  {readOnly ? (
                    <StatusBadge domain="report_state" value={finding.report_state ?? "none"} dot />
                  ) : (
                    <Select
                      value={finding.report_state ?? "none"}
                      onValueChange={(v) => changeReportState(v as ReportState)}
                    >
                      <SelectTrigger size="sm" className="h-7 w-auto border-none px-1 shadow-none focus-visible:ring-0">
                        <StatusBadge domain="report_state" value={finding.report_state ?? "none"} dot />
                      </SelectTrigger>
                      <SelectContent position="popper" align="end">
                        <SelectGroup>
                          {REPORT_STATES.map((rs) => (
                            <SelectItem key={rs} value={rs}>
                              {statusMeta("report_state", rs).label}
                            </SelectItem>
                          ))}
                        </SelectGroup>
                      </SelectContent>
                    </Select>
                  )}
                </FieldRow>

                {/* Vulnerability type */}
                <FieldRow label="Vulnerability type">
                  {finding.vulnclass ? (
                    <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-xs">{finding.vulnclass}</code>
                  ) : (
                    <span className="text-muted-foreground">—</span>
                  )}
                </FieldRow>

                {(finding.cvss_score != null && finding.cvss_score > 0) || finding.cvss_vector?.trim() ? (
                  <FieldRow label="CVSS 3.1">
                    <CvssBadge score={finding.cvss_score} vector={finding.cvss_vector} />
                    {finding.cvss_vector?.trim() && (
                      <code className="max-w-full break-all rounded bg-muted px-1.5 py-0.5 text-right font-mono text-[10px] tracking-tight text-muted-foreground">
                        {finding.cvss_vector}
                      </code>
                    )}
                  </FieldRow>
                ) : null}

                {(finding.cwe?.trim() || finding.cve?.trim()) && (
                  <FieldRow label="CWE / CVE">
                    <div className="flex flex-wrap justify-end gap-1">
                      {finding.cwe?.trim() && (
                        <Badge variant="outline" className="font-mono text-xs">
                          {finding.cwe.trim()}
                        </Badge>
                      )}
                      {finding.cve?.trim() && (
                        <Badge variant="outline" className="font-mono text-xs">
                          {finding.cve.trim()}
                        </Badge>
                      )}
                    </div>
                  </FieldRow>
                )}

                {finding.confidence?.trim() && (
                  <FieldRow label="Confidence">
                    <ConfidenceBadge confidence={finding.confidence} rationale={finding.confidence_rationale} />
                  </FieldRow>
                )}

                {/* Associated assets */}
                <FieldRow label="Associated assets">
                  {finding.assets && finding.assets.length > 0 ? (
                    <div className="flex flex-wrap justify-end gap-1">
                      {finding.assets.map((a) => (
                        <code
                          key={a.id}
                          className="max-w-[16rem] truncate rounded bg-muted px-1.5 py-0.5 font-mono text-xs"
                          title={`${a.type} · ${a.label}`}
                        >
                          {a.label}
                        </code>
                      ))}
                    </div>
                  ) : (
                    <span className="text-muted-foreground">—</span>
                  )}
                </FieldRow>

                {/* Owning task */}
                <FieldRow label="Owning task">
                  {finding.task_id ? (
                    <Link
                      href={`/function/tasks/detail?id=${finding.task_id}`}
                      className="inline-flex max-w-full min-w-0 items-center gap-1 text-primary hover:underline"
                      title={finding.task_description}
                    >
                      <span className="truncate">
                        {finding.task_description ? finding.task_description : `#${finding.task_id}`}
                      </span>
                      <ArrowUpRightIcon className="size-3 shrink-0" />
                    </Link>
                  ) : (
                    <span className="text-muted-foreground">Task deleted</span>
                  )}
                </FieldRow>

                {/* Discovered at */}
                <FieldRow label="Discovered at">
                  <span className="tabular-nums">{fmtDateTime(finding.ts)}</span>
                </FieldRow>
              </CardContent>
            </Card>
          </div>
        </TabsContent>

        {/* Lineage graph: the attack chain tracing back from the task's initial node to this vulnerability node */}
        <TabsContent value="lineage" className="mt-0">
          <FindingLineageView findingId={finding.id} />
        </TabsContent>
      </div>
    </Tabs>
  );
}

// useSearchParams must sit under a Suspense boundary for static export.
export default function FindingDetailPage() {
  return (
    <React.Suspense fallback={null}>
      <FindingDetailInner />
    </React.Suspense>
  );
}
