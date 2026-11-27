"use client";

import * as React from "react";

import {
  AlertTriangleIcon,
  ArrowDownWideNarrowIcon,
  ArrowUpNarrowWideIcon,
  ChevronLeftIcon,
  ChevronRightIcon,
  DownloadIcon,
  EraserIcon,
  FilterXIcon,
  ListChecksIcon,
  Loader2Icon,
  PlayIcon,
  RadioTowerIcon,
  RefreshCwIcon,
  SearchIcon,
  Trash2Icon,
  UploadIcon,
} from "lucide-react";
import { toast } from "sonner";

import { HttpCodeBlock } from "@/components/http-code-block";
import { LinkTrafficDialog } from "@/components/link-traffic-dialog";
import { PageHeader } from "@/components/page-header";
import { Alert, AlertDescription } from "@/components/ui/alert";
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
import { Card } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { SortableHead } from "@/components/ui/sortable-head";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Textarea } from "@/components/ui/textarea";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { useDebouncedValue } from "@/hooks/use-debounced-value";
import { api } from "@/lib/api";
import { fmtBytes, fmtDateTime } from "@/lib/format";
import { useStoredSortPreference } from "@/lib/sort-preference";
import type { TrafficDetail, TrafficExchange, TrafficHost, TrafficReplayResponse, TrafficResp } from "@/lib/types";
import { cn } from "@/lib/utils";

function statusTone(status: number) {
  if (status >= 500) return "text-red-500";
  if (status >= 400) return "text-amber-500";
  if (status >= 300) return "text-blue-500";
  if (status >= 200) return "text-emerald-500";
  return "text-muted-foreground";
}

function MethodBadge({ method }: { method: string }) {
  return <Badge className="shrink-0 font-mono">{method}</Badge>;
}

// Older captures may predate Host persistence because net/http keeps Host
// outside Request.Header. Fill it for display while newly recorded traffic is
// fixed at the recorder layer as well.
function requestWithHost(raw: string, exchange: TrafficExchange): string {
  if (!raw.trim() || /^host\s*:/im.test(raw)) return raw;
  let host = exchange.host;
  try {
    host = new URL(exchange.url).host || host;
  } catch {
    // Relative or legacy URLs fall back to the indexed host.
  }
  const newline = raw.includes("\r\n") ? "\r\n" : "\n";
  const firstLineEnd = raw.indexOf(newline);
  if (firstLineEnd < 0) return `${raw}${newline}Host: ${host}`;
  return `${raw.slice(0, firstLineEnd + newline.length)}Host: ${host}${newline}${raw.slice(firstLineEnd + newline.length)}`;
}

interface ParsedReplayRequest {
  method: string;
  url: string;
  headersText: string;
  body: string;
  hasBinary: boolean;
}

function hasBinaryBytes(text: string): boolean {
  for (let i = 0; i < text.length; i++) {
    const code = text.charCodeAt(i);
    if (code === 0 || code === 0xfffd || (code < 0x09 && code !== 0x09) || (code > 0x0d && code < 0x20)) {
      return true;
    }
  }
  return false;
}

function isBinaryContentType(contentType: string): boolean {
  const lower = contentType.toLowerCase();
  return (
    lower.includes("application/octet-stream") ||
    lower.includes("application/pdf") ||
    lower.includes("application/zip") ||
    lower.includes("application/gzip") ||
    lower.startsWith("image/") ||
    lower.startsWith("audio/") ||
    lower.startsWith("video/")
  );
}

function parseRawHttpRequest(raw: string, exchange: TrafficExchange): ParsedReplayRequest {
  const normalized = raw.replaceAll("\r\n", "\n");
  const sep = normalized.indexOf("\n\n");
  const headBlock = sep >= 0 ? normalized.slice(0, sep) : normalized;
  const body = sep >= 0 ? normalized.slice(sep + 2) : "";
  const headLines = headBlock.split("\n");
  const startMatch = /^([A-Z]+)\s+\S+\s+HTTP\/\S+/i.exec(headLines[0] ?? "");
  const method = (startMatch?.[1] || exchange.method || "GET").toUpperCase();
  const headerLines: string[] = [];
  let contentType = "";
  for (let i = 1; i < headLines.length; i++) {
    const line = headLines[i];
    const colon = line.indexOf(":");
    if (colon <= 0) continue;
    const key = line.slice(0, colon).trim();
    const val = line.slice(colon + 1).trim();
    if (!key) continue;
    const lower = key.toLowerCase();
    if (lower === "content-length") continue;
    if (lower === "content-type") contentType = val;
    headerLines.push(`${key}: ${val}`);
  }
  return {
    method,
    url: exchange.url,
    headersText: headerLines.join("\n"),
    body,
    hasBinary: hasBinaryBytes(body) || isBinaryContentType(contentType),
  };
}

function parseHeadersText(text: string): Record<string, string> {
  const out: Record<string, string> = {};
  for (const rawLine of text.replaceAll("\r\n", "\n").split("\n")) {
    const line = rawLine.trim();
    if (!line) continue;
    const colon = line.indexOf(":");
    if (colon <= 0) continue;
    const key = line.slice(0, colon).trim();
    const val = line.slice(colon + 1).trim();
    if (key) out[key] = val;
  }
  return out;
}

function flattenReplayHeaders(headers?: Record<string, string[] | string>): Array<[string, string]> {
  if (!headers) return [];
  const entries: Array<[string, string]> = [];
  for (const [k, v] of Object.entries(headers)) {
    if (Array.isArray(v)) {
      for (const item of v) entries.push([k, item]);
    } else if (typeof v === "string") {
      entries.push([k, v]);
    }
  }
  return entries;
}

function formatReplayRawResponse(resp: TrafficReplayResponse): string {
  const statusLine = resp.status?.trim()
    ? resp.status.startsWith("HTTP/")
      ? resp.status
      : `HTTP/1.1 ${resp.status}`
    : `HTTP/1.1 ${resp.status_code}`;
  const headerLines = flattenReplayHeaders(resp.headers).map(([k, v]) => `${k}: ${v}`);
  const body = resp.body || (resp.body_base64 ? `[base64 payload: ${resp.body_base64.length} chars]` : "");
  return [statusLine, ...headerLines, "", body].join("\n");
}

// Fixed method set (server filters exact-match); avoids deriving options from a
// single page, which would only ever list the methods on that page.
const METHODS = ["GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS"];
const PAGE_SIZES = [25, 50, 100, 200];
type HostCountSortDirection = "asc" | "desc";

// Server-sortable columns. The list is sent to the backend verbatim as `sort`,
// which whitelists these same names, so keep them in sync with traffic.Page.
const SORT_FIELDS = ["ts", "status", "resp_len"] as const;
type SortField = (typeof SORT_FIELDS)[number];
const SORT_STORAGE_KEY = "traffic-sort";

// Status-class buckets for the filter dropdown; the value is sent as `status`,
// which the backend reads as either an exact code or an "Nxx" class band.
const STATUS_BUCKETS = ["2xx", "3xx", "4xx", "5xx"];

export default function TrafficPage() {
  const [selectedFlows, setSelectedFlows] = React.useState<Set<string>>(() => new Set());
  const [linking, setLinking] = React.useState(false);
  const [page, setPage] = React.useState(0);
  const [size, setSize] = React.useState(50);
  const [host, setHost] = React.useState(""); // raw host input
  const [query, setQuery] = React.useState(""); // raw free-text input
  const [method, setMethod] = React.useState("all");

  // Advanced filters (issue #177): response-body content, path, status class and
  // response-size range. Text inputs are debounced like host/query; the status
  // select applies immediately.
  const [body, setBody] = React.useState("");
  const [path, setPath] = React.useState("");
  const [statusFilter, setStatusFilter] = React.useState("all");
  const [respMin, setRespMin] = React.useState("");
  const [respMax, setRespMax] = React.useState("");
  const [sort, setSort] = useStoredSortPreference<SortField>(SORT_STORAGE_KEY, SORT_FIELDS, "ts", "desc");

  const hostQ = useDebouncedValue(host.trim(), 300);
  const queryQ = useDebouncedValue(query.trim(), 300);
  const bodyQ = useDebouncedValue(body.trim(), 300);
  const pathQ = useDebouncedValue(path.trim(), 300);
  const respMinQ = useDebouncedValue(respMin.trim(), 300);
  const respMaxQ = useDebouncedValue(respMax.trim(), 300);

  const [traffic, setTraffic] = React.useState<TrafficResp | null>(null);
  const [selected, setSelected] = React.useState<TrafficExchange | null>(null);
  const [detail, setDetail] = React.useState<TrafficDetail | null>(null);
  const [detailLoading, setDetailLoading] = React.useState(false);
  const [detailLoadError, setDetailLoadError] = React.useState(false);

  const harInputRef = React.useRef<HTMLInputElement>(null);
  const [importingHar, setImportingHar] = React.useState(false);
  const [exportingHar, setExportingHar] = React.useState(false);

  const [replayOpen, setReplayOpen] = React.useState(false);
  const [replayMethod, setReplayMethod] = React.useState("GET");
  const [replayUrl, setReplayUrl] = React.useState("");
  const [replayHeadersText, setReplayHeadersText] = React.useState("");
  const [replayBody, setReplayBody] = React.useState("");
  const [replayFollowRedirects, setReplayFollowRedirects] = React.useState(false);
  const [replayRecord, setReplayRecord] = React.useState(true);
  const [replayBinaryWarn, setReplayBinaryWarn] = React.useState(false);
  const [replaying, setReplaying] = React.useState(false);
  const [replayError, setReplayError] = React.useState("");
  const [replayResult, setReplayResult] = React.useState<TrafficReplayResponse | null>(null);

  const [hosts, setHosts] = React.useState<TrafficHost[]>([]); // target picker
  const [selectedHosts, setSelectedHosts] = React.useState<string[]>([]); // checked in picker
  const [pickerOpen, setPickerOpen] = React.useState(false);
  const [hostCountSortDirection, setHostCountSortDirection] = React.useState<HostCountSortDirection>("desc");

  const [deleteMode, setDeleteMode] = React.useState<"filter" | "selected" | "all" | null>(null); // null = dialog closed
  const [deleting, setDeleting] = React.useState(false);
  const [reloadTick, setReloadTick] = React.useState(0); // manual refetch trigger

  const hasAdvancedFilter = Boolean(body.trim() || path.trim() || respMin.trim() || respMax.trim()) || statusFilter !== "all";
  const resetAdvancedFilters = () => {
    setBody("");
    setPath("");
    setStatusFilter("all");
    setRespMin("");
    setRespMax("");
  };

  // Any filter/size/sort change resets to the first page.
  // biome-ignore lint/correctness/useExhaustiveDependencies: these values intentionally trigger a page reset.
  React.useEffect(() => {
    setPage(0);
  }, [hostQ, queryQ, method, size, bodyQ, pathQ, statusFilter, respMinQ, respMaxQ, sort]);

  // Load the current page. Auto-refresh only on page 0 (newest) so paging back
  // through history isn't yanked out from under the user.
  // biome-ignore lint/correctness/useExhaustiveDependencies: reloadTick is an explicit manual-refetch trigger.
  React.useEffect(() => {
    let alive = true;
    const load = () => {
      api
        .traffic(page, size, hostQ, method, queryQ, {
          body: bodyQ,
          path: pathQ,
          status: statusFilter,
          respMin: respMinQ,
          respMax: respMaxQ,
          sort: sort.field,
          order: sort.direction,
        })
        .then((r) => {
          if (alive) setTraffic(r);
        })
        .catch(() => {
          // Keep the last successful snapshot during transient refresh failures.
        });
      api
        .trafficHosts()
        .then((r) => {
          if (alive) setHosts(Array.isArray(r?.hosts) ? r.hosts : []);
        })
        .catch(() => {
          // Keep the last successful host list during transient refresh failures.
        });
    };
    load();
    const t = setInterval(() => {
      if (page !== 0) return; // only auto-refresh the newest page
      load();
    }, 5000);
    return () => {
      alive = false;
      clearInterval(t);
    };
  }, [page, size, hostQ, method, queryQ, bodyQ, pathQ, statusFilter, respMinQ, respMaxQ, sort, reloadTick]);

  // Delete traffic for the current host filter (substring) or the checked
  // hosts (exact batch), then refetch.
  const allSelected = hosts.length > 0 && hosts.every((h) => selectedHosts.includes(h.host));
  const sortedHosts = React.useMemo(
    () =>
      [...hosts].sort((a, b) => {
        const countOrder = hostCountSortDirection === "asc" ? a.count - b.count : b.count - a.count;
        return countOrder || a.host.localeCompare(b.host);
      }),
    [hosts, hostCountSortDirection],
  );

  // "Clear" for the unfiltered purge, "Delete" for the host-scoped ones — the dialog's
  // title and its confirm button both follow from which is in play.
  const deleteVerb = deleteMode === "all" ? "Clear" : "Delete";
  const deleteTitle = deleteMode
    ? {
        all: "Clear all recorded traffic?",
        selected: `Delete traffic for ${selectedHosts.length} hosts?`,
        filter: "Delete traffic for this host?",
      }[deleteMode]
    : "";

  // `reclaimed` only comes back from the full purge; the host-scoped deletions
  // report the row count alone.
  const requestDelete = (mode: "filter" | "selected" | "all"): Promise<{ deleted: number; reclaimed?: number }> => {
    if (mode === "all") return api.trafficDeleteAll();
    if (mode === "selected") return api.trafficDeleteHosts(selectedHosts);
    return api.trafficDeleteHost(hostQ);
  };

  const confirmDelete = () => {
    if (!deleteMode) return;
    setDeleting(true);
    const mode = deleteMode;
    requestDelete(mode)
      .then((r) => {
        setDeleteMode(null);
        setSelected(null);
        setDetail(null);
        if (mode !== "filter") {
          setSelectedHosts([]);
          setPickerOpen(false);
        }
        if (mode === "all") {
          // Reclaimed space is the whole point of compacting an emptied index, so say so.
          const reclaimed = r.reclaimed ?? 0;
          const freed = reclaimed > 0 ? `, reclaimed ${fmtBytes(reclaimed)} of storage` : "";
          toast.success(`Cleared ${r.deleted} traffic records${freed}`);
        }
        setPage(0);
        setReloadTick((t) => t + 1);
      })
      .catch((e) => {
        // Keep the confirmation open so the user can retry a failed deletion.
        if (mode === "all") toast.error(`Clear failed: ${(e as Error).message}`);
      })
      .finally(() => setDeleting(false));
  };

  // Lazy-load the raw request/response for the selected exchange.
  React.useEffect(() => {
    if (!selected) {
      setDetail(null);
      setDetailLoadError(false);
      return;
    }
    let alive = true;
    setDetailLoading(true);
    setDetailLoadError(false);
    setDetail(null);
    api
      .trafficExchange(selected.id)
      .then((d) => {
        if (alive) setDetail(d);
      })
      .catch(() => {
        if (alive) {
          setDetailLoadError(true);
          setDetail({ req: "(failed to load message)", resp: "" });
        }
      })
      .finally(() => {
        if (alive) setDetailLoading(false);
      });
    return () => {
      alive = false;
    };
  }, [selected]);

  const handleHarImport = async (event: React.ChangeEvent<HTMLInputElement>) => {
    const file = event.target.files?.[0];
    event.target.value = "";
    if (!file) return;
    setImportingHar(true);
    try {
      const text = await file.text();
      const res = await api.importTrafficHAR(text);
      const summary = `Imported ${res.imported}, skipped ${res.skipped}, failed ${res.failed}`;
      if (res.failed > 0) {
        toast.warning(summary, {
          description: res.errors?.length ? res.errors.slice(0, 3).join("; ") : undefined,
        });
      } else {
        toast.success(summary);
      }
      setPage(0);
      setReloadTick((t) => t + 1);
    } catch (e) {
      toast.error(`HAR import failed: ${(e as Error).message}`);
    } finally {
      setImportingHar(false);
    }
  };

  const handleHarExport = async () => {
    if (exportingHar) return;
    setExportingHar(true);
    try {
      await api.exportTrafficHAR(
        selectedFlows.size > 0
          ? { ids: [...selectedFlows] }
          : {
              host: hostQ,
              method,
              q: queryQ,
              body: bodyQ,
              path: pathQ,
              status: statusFilter,
              respMin: respMinQ,
              respMax: respMaxQ,
            },
      );
      toast.success("Exported sentry-traffic.har");
    } catch (e) {
      toast.error(`HAR export failed: ${(e as Error).message}`);
    } finally {
      setExportingHar(false);
    }
  };

  const parsedReplaySeed = React.useMemo(() => {
    if (!selected || !detail || detailLoadError) return null;
    return parseRawHttpRequest(requestWithHost(detail.req ?? "", selected), selected);
  }, [detail, detailLoadError, selected]);

  const replayDisabledReason = React.useMemo(() => {
    if (detailLoading) return "Waiting for captured request to load.";
    if (!detail || detailLoadError || !parsedReplaySeed) return "Full request could not be loaded for replay.";
    if (detail.truncated) return "Captured request body was truncated; full body is unavailable for replay.";
    if (detail.binary && !parsedReplaySeed.body) return "Binary request body cannot be edited for replay.";
    return "";
  }, [detail, detailLoadError, detailLoading, parsedReplaySeed]);

  const openReplay = () => {
    if (!parsedReplaySeed || replayDisabledReason) return;
    setReplayMethod(METHODS.includes(parsedReplaySeed.method) ? parsedReplaySeed.method : "GET");
    setReplayUrl(parsedReplaySeed.url);
    setReplayHeadersText(parsedReplaySeed.headersText);
    setReplayBody(parsedReplaySeed.body);
    setReplayFollowRedirects(false);
    setReplayRecord(true);
    setReplayBinaryWarn((detail?.binary ?? false) || parsedReplaySeed.hasBinary);
    setReplayError("");
    setReplayResult(null);
    setReplayOpen(true);
  };

  const sendReplay = async () => {
    if (replaying) return;
    const url = replayUrl.trim();
    if (!url) {
      setReplayError("Target URL is required.");
      return;
    }
    setReplaying(true);
    setReplayError("");
    try {
      const resp = await api.replayTraffic({
        method: replayMethod,
        url,
        headers: parseHeadersText(replayHeadersText),
        body: replayBody,
        follow_redirects: replayFollowRedirects,
        record: replayRecord,
      });
      setReplayResult(resp);
      if (resp.exchange_id) setReloadTick((t) => t + 1);
    } catch (e) {
      setReplayError((e as Error).message || "Replay request failed");
    } finally {
      setReplaying(false);
    }
  };

  // Toggle direction when re-clicking the active column, else sort the new column
  // newest/largest-first.
  const toggleSort = (field: SortField) =>
    setSort((prev) =>
      prev.field === field
        ? { field, direction: prev.direction === "asc" ? "desc" : "asc" }
        : { field, direction: "desc" },
    );

  const exchanges = React.useMemo(() => traffic?.exchanges ?? [], [traffic]);
  const total = traffic?.total ?? exchanges.length;
  const pageCount = Math.max(1, Math.ceil(total / size));
  const rangeStart = total === 0 ? 0 : page * size + 1;
  const rangeEnd = page * size + exchanges.length;

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-4">
      <PageHeader
        title="Traffic"
        description="Recorded HTTP requests and responses from the capture proxy."
        badge={
          <div className="flex flex-wrap items-center gap-2">
            <span
              className={cn(
                "inline-flex items-center gap-1.5 rounded-md border px-2 py-0.5 text-xs font-medium",
                traffic?.enabled
                  ? "border-emerald-500/20 bg-emerald-500/15 text-emerald-600 dark:text-emerald-400"
                  : "border-transparent bg-muted text-muted-foreground",
              )}
            >
              <RadioTowerIcon className="size-3.5" />
              {traffic?.enabled ? "Recording" : "Off"}
            </span>
            {traffic?.proxy && <span className="font-mono text-xs text-muted-foreground">{traffic.proxy}</span>}
            <Badge variant="secondary" className="tabular-nums">
              {traffic?.count ?? 0}
            </Badge>
          </div>
        }
        actions={
          <>
            <input
              ref={harInputRef}
              type="file"
              accept=".har,.json,application/json"
              className="hidden"
              onChange={(e) => void handleHarImport(e)}
            />
            <Button
              variant="outline"
              size="sm"
              disabled={importingHar}
              onClick={() => harInputRef.current?.click()}
            >
              {importingHar ? <Loader2Icon className="size-3.5 animate-spin" /> : <UploadIcon className="size-3.5" />}
              Import HAR
            </Button>
            <Button
              variant="outline"
              size="sm"
              disabled={exportingHar || !traffic?.count}
              onClick={() => void handleHarExport()}
            >
              {exportingHar ? <Loader2Icon className="size-3.5 animate-spin" /> : <DownloadIcon className="size-3.5" />}
              {selectedFlows.size > 0 ? `Export HAR (${selectedFlows.size})` : "Export HAR"}
            </Button>
            <Button variant="outline" size="sm" onClick={() => setReloadTick((t) => t + 1)}>
              <RefreshCwIcon className="size-3.5" />
              Refresh
            </Button>
            {/* Outline rather than a second destructive button: this one ignores every
                filter, so it must not look one mis-click away from "Delete host". */}
            <Button
              variant="outline"
              size="sm"
              className="text-destructive hover:bg-destructive/10 hover:text-destructive"
              disabled={!traffic?.count || deleting}
              title={traffic?.count ? "Delete all recorded traffic and compact storage" : "No recorded traffic"}
              onClick={() => setDeleteMode("all")}
            >
              <EraserIcon className="size-3.5" />
              Clear all
            </Button>
          </>
        }
      />

      {/* Toolbar */}
      <div className="flex flex-wrap items-center gap-2">
        <Popover open={pickerOpen} onOpenChange={setPickerOpen}>
          <PopoverTrigger asChild>
            <Button variant="outline" size="sm" className="h-8">
              <ListChecksIcon className="size-3.5" />
              {selectedHosts.length > 0 ? `Hosts (${selectedHosts.length})` : "Select hosts…"}
            </Button>
          </PopoverTrigger>
          <PopoverContent
            className="w-[calc(100vw-2rem)] p-0 data-open:animate-none data-closed:animate-none sm:w-80"
            align="start"
            collisionPadding={16}
          >
            <div className="flex items-center justify-between border-b px-3 py-2">
              <span className="text-xs font-medium text-muted-foreground">Bulk delete by host</span>
              <div className="flex items-center gap-1">
                {hosts.length > 0 && (
                  <Tooltip>
                    <TooltipTrigger asChild>
                      <Button
                        variant="ghost"
                        size="icon-xs"
                        onClick={() => setHostCountSortDirection((current) => (current === "desc" ? "asc" : "desc"))}
                        aria-label={
                          hostCountSortDirection === "desc"
                            ? "Request count sorted descending; click for ascending"
                            : "Request count sorted ascending; click for descending"
                        }
                      >
                        {hostCountSortDirection === "desc" ? <ArrowDownWideNarrowIcon /> : <ArrowUpNarrowWideIcon />}
                      </Button>
                    </TooltipTrigger>
                    <TooltipContent>
                      Sort by count ({hostCountSortDirection === "desc" ? "descending" : "ascending"})
                    </TooltipContent>
                  </Tooltip>
                )}
                {hosts.length > 0 && (
                  <Button
                    variant="ghost"
                    size="sm"
                    className="h-6 px-2 text-xs"
                    onClick={() => setSelectedHosts(allSelected ? [] : hosts.map((h) => h.host))}
                  >
                    {allSelected ? "Deselect all" : "Select all"}
                  </Button>
                )}
              </div>
            </div>
            <div className="max-h-64 overflow-y-auto">
              {hosts.length === 0 ? (
                <div className="px-3 py-6 text-center text-xs text-muted-foreground">No traffic recorded.</div>
              ) : (
                sortedHosts.map((h, index) => (
                  <label
                    key={h.host}
                    htmlFor={`traffic-host-${index}`}
                    className="flex cursor-pointer items-center gap-2 px-3 py-1.5 text-xs hover:bg-accent"
                  >
                    <Checkbox
                      id={`traffic-host-${index}`}
                      checked={selectedHosts.includes(h.host)}
                      onCheckedChange={() =>
                        setSelectedHosts((prev) =>
                          prev.includes(h.host) ? prev.filter((x) => x !== h.host) : [...prev, h.host],
                        )
                      }
                    />
                    <span className="truncate font-mono">{h.host}</span>
                    <span className="ml-auto shrink-0 tabular-nums text-muted-foreground">{h.count}</span>
                  </label>
                ))
              )}
            </div>
            <div className="border-t p-2">
              <Button
                variant="destructive"
                size="sm"
                className="w-full"
                disabled={selectedHosts.length === 0}
                onClick={() => {
                  setDeleteMode("selected");
                  setPickerOpen(false);
                }}
              >
                Delete selected ({selectedHosts.length})
              </Button>
            </div>
          </PopoverContent>
        </Popover>
        <div className="relative w-44">
          <Input placeholder="Filter by host" value={host} onChange={(e) => setHost(e.target.value)} className="h-8" />
        </div>
        <Button
          variant="destructive"
          size="sm"
          className="h-8"
          disabled={!hostQ || deleting}
          title={hostQ ? undefined : "Enter a host filter first"}
          onClick={() => setDeleteMode("filter")}
        >
          <Trash2Icon className="size-3.5" />
          Delete host
        </Button>
        <div className="relative max-w-sm flex-1">
          <SearchIcon className="absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
          <Input
            placeholder="Search URL, method, type, or status"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            className="h-8 pl-8"
          />
        </div>
        <Select value={method} onValueChange={setMethod}>
          <SelectTrigger size="sm" className="w-32">
            <SelectValue placeholder="Method" />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="all">All methods</SelectItem>
            {METHODS.map((m) => (
              <SelectItem key={m} value={m}>
                {m}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <Select value={String(size)} onValueChange={(v) => setSize(Number(v))}>
          <SelectTrigger size="sm" className="w-32">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {PAGE_SIZES.map((n) => (
              <SelectItem key={n} value={String(n)}>
                {n} / page
              </SelectItem>
            ))}
          </SelectContent>
        </Select>

        <div className="ml-auto flex items-center gap-2 text-xs text-muted-foreground">
          <span className="tabular-nums">
            {rangeStart}–{rangeEnd} / {total}
          </span>
          <Button
            variant="outline"
            size="icon"
            className="size-8"
            disabled={page <= 0}
            onClick={() => setPage((p) => Math.max(0, p - 1))}
          >
            <ChevronLeftIcon />
          </Button>
          <span className="tabular-nums">
            {page + 1} / {pageCount}
          </span>
          <Button
            variant="outline"
            size="icon"
            className="size-8"
            disabled={page + 1 >= pageCount}
            onClick={() => setPage((p) => Math.min(pageCount - 1, p + 1))}
          >
            <ChevronRightIcon />
          </Button>
        </div>
      </div>

      {/* Advanced filters (issue #177): narrow 660k+ exchanges down to the one packet. */}
      <div className="flex flex-wrap items-center gap-2 rounded-md border bg-muted/30 px-2.5 py-1.5">
        <span className="text-xs font-medium text-muted-foreground">Filters</span>
        <div className="relative w-52">
          <Input
            placeholder="Response body (3+ chars)"
            value={body}
            onChange={(e) => setBody(e.target.value)}
            className="h-8"
          />
        </div>
        <div className="relative w-48">
          <Input
            placeholder="Path (e.g. /api/users)"
            value={path}
            onChange={(e) => setPath(e.target.value)}
            className="h-8"
          />
        </div>
        <Select value={statusFilter} onValueChange={setStatusFilter}>
          <SelectTrigger size="sm" className="w-32">
            <SelectValue placeholder="Status" />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="all">All statuses</SelectItem>
            {STATUS_BUCKETS.map((s) => (
              <SelectItem key={s} value={s}>
                {s}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <div className="flex items-center gap-1 text-xs text-muted-foreground">
          <span>Size</span>
          <Input
            type="number"
            min={0}
            placeholder="Min (B)"
            value={respMin}
            onChange={(e) => setRespMin(e.target.value)}
            className="h-8 w-24"
          />
          <span>–</span>
          <Input
            type="number"
            min={0}
            placeholder="Max (B)"
            value={respMax}
            onChange={(e) => setRespMax(e.target.value)}
            className="h-8 w-24"
          />
        </div>
        {hasAdvancedFilter ? (
          <Button variant="ghost" size="sm" className="h-8" onClick={resetAdvancedFilters}>
            <FilterXIcon className="size-3.5" />
            Clear filters
          </Button>
        ) : null}
      </div>

      {selectedFlows.size > 0 && (
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-xs font-medium tabular-nums">{selectedFlows.size} selected</span>
          <Button variant="outline" size="sm" className="h-7" onClick={() => setLinking(true)}>
            Link to finding
          </Button>
          <Button variant="ghost" size="sm" className="h-7" onClick={() => setSelectedFlows(new Set())}>
            Clear selection
          </Button>
        </div>
      )}
      {/* History table */}
      <div className="flex h-[calc(100dvh-19rem)] min-h-[420px] flex-col">
        <Card className="flex min-h-0 flex-1 flex-col overflow-hidden py-0">
          <div className="min-h-0 flex-1 overflow-auto">
            <Table>
              <TableHeader className="sticky top-0 z-10 bg-card">
                <TableRow>
                  <TableHead className="w-10">
                    <Checkbox
                      aria-label="Select traffic on this page"
                      checked={exchanges.length > 0 && exchanges.every((e) => selectedFlows.has(e.id))}
                      onCheckedChange={(checked) =>
                        setSelectedFlows((previous) => {
                          const next = new Set(previous);
                          for (const e of exchanges) {
                            if (checked === true) next.add(e.id);
                            else next.delete(e.id);
                          }
                          return next;
                        })
                      }
                    />
                  </TableHead>
                  <SortableHead
                    field="ts"
                    label="Time"
                    activeField={sort.field}
                    direction={sort.direction}
                    onSort={toggleSort}
                    className="w-36"
                  />
                  <TableHead className="w-44">Host</TableHead>
                  <TableHead className="w-20">Method</TableHead>
                  <TableHead>URL</TableHead>
                  <SortableHead
                    field="status"
                    label="Status"
                    activeField={sort.field}
                    direction={sort.direction}
                    onSort={toggleSort}
                    className="w-20"
                  />
                  <TableHead className="w-36">Content-Type</TableHead>
                  <SortableHead
                    field="resp_len"
                    label="Size"
                    activeField={sort.field}
                    direction={sort.direction}
                    onSort={toggleSort}
                    align="right"
                    className="w-24 text-right"
                  />
                </TableRow>
              </TableHeader>
              <TableBody>
                {exchanges.map((e) => (
                  <TableRow
                    key={e.id}
                    className={cn("cursor-pointer", selected?.id === e.id && "bg-accent hover:bg-accent")}
                    onClick={() => setSelected(e)}
                  >
                    <TableCell>
                      <Checkbox
                        aria-label={`Select traffic ${e.id}`}
                        checked={selectedFlows.has(e.id)}
                        onClick={(event) => event.stopPropagation()}
                        onCheckedChange={(checked) =>
                          setSelectedFlows((previous) => {
                            const next = new Set(previous);
                            if (checked === true) next.add(e.id);
                            else next.delete(e.id);
                            return next;
                          })
                        }
                      />
                    </TableCell>
                    <TableCell className="text-xs text-muted-foreground tabular-nums">{fmtDateTime(e.ts)}</TableCell>
                    <TableCell className="font-mono text-xs">{e.host}</TableCell>
                    <TableCell>
                      <MethodBadge method={e.method} />
                    </TableCell>
                    <TableCell className="max-w-0">
                      <span className="block truncate font-mono text-xs">{e.url}</span>
                    </TableCell>
                    <TableCell>
                      <span className={cn("font-mono text-xs font-semibold tabular-nums", statusTone(e.status))}>
                        {e.status}
                      </span>
                    </TableCell>
                    <TableCell className="text-xs text-muted-foreground">{e.content_type}</TableCell>
                    <TableCell className="text-right text-xs tabular-nums">{fmtBytes(e.resp_len)}</TableCell>
                  </TableRow>
                ))}
                {exchanges.length === 0 && (
                  <TableRow>
                    <TableCell colSpan={8} className="py-12 text-center text-sm text-muted-foreground">
                      {traffic === null ? "Loading…" : "No matching traffic."}
                    </TableCell>
                  </TableRow>
                )}
              </TableBody>
            </Table>
          </div>
        </Card>
      </div>

      {linking ? (
        <LinkTrafficDialog
          trafficIds={[...selectedFlows]}
          onClose={() => setLinking(false)}
          onBound={() => setSelectedFlows(new Set())}
        />
      ) : null}
      <Sheet open={selected !== null} onOpenChange={(open) => !open && setSelected(null)}>
        <SheetContent className="w-full! max-w-none! gap-0 p-0 sm:w-[48rem]! sm:max-w-[48rem]!">
          {selected && (
            <>
              <SheetHeader className="border-b px-5 py-4">
                <div className="flex items-center gap-2 pr-8">
                  <MethodBadge method={selected.method} />
                  <Badge variant="secondary" className={cn("font-mono tabular-nums", statusTone(selected.status))}>
                    {selected.status}
                  </Badge>
                  <span className="ml-auto text-xs text-muted-foreground tabular-nums">{fmtDateTime(selected.ts)}</span>
                  <Tooltip>
                    <TooltipTrigger asChild>
                      <span className="inline-flex">
                        <Button
                          type="button"
                          variant="outline"
                          size="sm"
                          className="h-7"
                          disabled={Boolean(replayDisabledReason)}
                          onClick={openReplay}
                        >
                          <PlayIcon className="size-3.5" />
                          Replay
                        </Button>
                      </span>
                    </TooltipTrigger>
                    <TooltipContent>
                      {replayDisabledReason ||
                        (detail?.binary || parsedReplaySeed?.hasBinary
                          ? "Replay request (binary payload detected)"
                          : "Edit and replay this HTTP request")}
                    </TooltipContent>
                  </Tooltip>
                </div>
                <SheetTitle className="break-all font-mono">{selected.host}</SheetTitle>
                <SheetDescription className="break-all font-mono">{selected.url}</SheetDescription>
              </SheetHeader>
              <Tabs defaultValue="request" className="min-h-0 flex-1 gap-0">
                <TabsList className="mx-5 mt-4 grid w-auto grid-cols-2">
                  <TabsTrigger value="request">Request</TabsTrigger>
                  <TabsTrigger value="response">Response</TabsTrigger>
                </TabsList>
                <TabsContent value="request" className="min-h-0 overflow-auto">
                  {detailLoading ? (
                    <div className="flex items-center gap-2 p-5 text-xs text-muted-foreground">
                      <Loader2Icon className="size-3.5 animate-spin" />
                      Loading message…
                    </div>
                  ) : (
                    <HttpCodeBlock raw={requestWithHost(detail?.req ?? "", selected)} />
                  )}
                </TabsContent>
                <TabsContent value="response" className="min-h-0 overflow-auto">
                  {detailLoading ? (
                    <div className="flex items-center gap-2 p-5 text-xs text-muted-foreground">
                      <Loader2Icon className="size-3.5 animate-spin" />
                      Loading message…
                    </div>
                  ) : (
                    <HttpCodeBlock raw={detail?.resp ?? ""} />
                  )}
                </TabsContent>
              </Tabs>
            </>
          )}
        </SheetContent>
      </Sheet>

      <Dialog open={replayOpen} onOpenChange={setReplayOpen}>
        <DialogContent className="flex max-h-[88vh] flex-col gap-4 sm:max-w-4xl">
          <DialogHeader>
            <DialogTitle>Replay HTTP request</DialogTitle>
            <DialogDescription>
              Modify method, URL, headers, or body and send through the server transport.
            </DialogDescription>
          </DialogHeader>

          <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto pr-1">
            {replayBinaryWarn && (
              <Alert>
                <AlertTriangleIcon className="size-4 text-amber-500" />
                <AlertDescription className="text-xs">
                  Request body appears binary or non-UTF-8. Editing it as text may alter raw bytes.
                </AlertDescription>
              </Alert>
            )}

            <div className="flex flex-col gap-2 sm:flex-row">
              <Select value={replayMethod} onValueChange={setReplayMethod}>
                <SelectTrigger className="w-full font-mono sm:w-32">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {METHODS.map((m) => (
                    <SelectItem key={m} value={m} className="font-mono">
                      {m}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <Input
                value={replayUrl}
                onChange={(e) => setReplayUrl(e.target.value)}
                placeholder="https://target.example/path"
                className="flex-1 font-mono text-xs"
              />
              <Button type="button" onClick={() => void sendReplay()} disabled={replaying} className="shrink-0">
                {replaying ? <Loader2Icon className="size-3.5 animate-spin" /> : <PlayIcon className="size-3.5" />}
                {replaying ? "Sending…" : "Send replay"}
              </Button>
            </div>

            <div className="flex flex-wrap items-center gap-4 text-xs">
              <label htmlFor="replay-follow-redirects" className="flex cursor-pointer items-center gap-2">
                <Checkbox
                  id="replay-follow-redirects"
                  checked={replayFollowRedirects}
                  onCheckedChange={(checked) => setReplayFollowRedirects(checked === true)}
                />
                <span>Follow redirects</span>
              </label>
              <label htmlFor="replay-record" className="flex cursor-pointer items-center gap-2">
                <Checkbox
                  id="replay-record"
                  checked={replayRecord}
                  onCheckedChange={(checked) => setReplayRecord(checked === true)}
                />
                <span>Record in traffic log</span>
              </label>
            </div>

            <div className="grid gap-3 md:grid-cols-2">
              <div className="grid gap-1.5">
                <Label htmlFor="replay-headers" className="text-xs text-muted-foreground">
                  Headers (Name: Value, one per line)
                </Label>
                <Textarea
                  id="replay-headers"
                  value={replayHeadersText}
                  onChange={(e) => setReplayHeadersText(e.target.value)}
                  rows={8}
                  spellCheck={false}
                  placeholder="Accept: application/json"
                  className="resize-y font-mono text-xs"
                />
              </div>
              <div className="grid gap-1.5">
                <Label htmlFor="replay-body" className="text-xs text-muted-foreground">
                  Body
                </Label>
                <Textarea
                  id="replay-body"
                  value={replayBody}
                  onChange={(e) => setReplayBody(e.target.value)}
                  rows={8}
                  spellCheck={false}
                  placeholder="(empty body)"
                  className="resize-y font-mono text-xs"
                />
              </div>
            </div>

            {replayError && (
              <Alert variant="destructive">
                <AlertDescription className="text-xs">{replayError}</AlertDescription>
              </Alert>
            )}

            {replayResult && (
              <div className="flex flex-col gap-3 rounded-lg border p-3">
                <div className="flex flex-wrap items-center gap-2 text-xs">
                  <Badge variant="secondary" className={cn("font-mono tabular-nums", statusTone(replayResult.status_code))}>
                    {replayResult.status || replayResult.status_code}
                  </Badge>
                  <Badge variant="outline" className="font-mono tabular-nums">
                    {replayResult.duration_ms} ms
                  </Badge>
                  {replayResult.truncated && (
                    <Badge variant="outline" className="border-amber-500/40 text-amber-600 dark:text-amber-400">
                      Truncated
                    </Badge>
                  )}
                  {replayResult.exchange_id && (
                    <Badge variant="outline" className="font-mono">
                      Recorded #{replayResult.exchange_id}
                    </Badge>
                  )}
                  {replayResult.final_url && replayResult.final_url !== replayUrl.trim() && (
                    <span className="truncate font-mono text-muted-foreground" title={replayResult.final_url}>
                      → {replayResult.final_url}
                    </span>
                  )}
                </div>

                <Tabs defaultValue="raw" className="gap-2">
                  <TabsList className="w-fit">
                    <TabsTrigger value="raw">Response</TabsTrigger>
                    <TabsTrigger value="headers">
                      Headers ({flattenReplayHeaders(replayResult.headers).length})
                    </TabsTrigger>
                  </TabsList>
                  <TabsContent value="raw" className="mt-0">
                    <HttpCodeBlock raw={formatReplayRawResponse(replayResult)} />
                  </TabsContent>
                  <TabsContent value="headers" className="mt-0">
                    <div className="max-h-60 overflow-auto rounded-md border">
                      <Table>
                        <TableHeader>
                          <TableRow>
                            <TableHead className="w-48">Header</TableHead>
                            <TableHead>Value</TableHead>
                          </TableRow>
                        </TableHeader>
                        <TableBody>
                          {flattenReplayHeaders(replayResult.headers).map(([k, v], idx) => (
                            <TableRow key={`${k}-${idx}`}>
                              <TableCell className="font-mono text-xs font-medium">{k}</TableCell>
                              <TableCell className="break-all font-mono text-xs whitespace-normal">{v}</TableCell>
                            </TableRow>
                          ))}
                          {flattenReplayHeaders(replayResult.headers).length === 0 && (
                            <TableRow>
                              <TableCell colSpan={2} className="py-4 text-center text-xs text-muted-foreground">
                                No response headers returned.
                              </TableCell>
                            </TableRow>
                          )}
                        </TableBody>
                      </Table>
                    </div>
                  </TabsContent>
                </Tabs>
              </div>
            )}
          </div>
        </DialogContent>
      </Dialog>

      <AlertDialog
        open={deleteMode !== null}
        onOpenChange={(o) => {
          if (!o) setDeleteMode(null);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{deleteTitle}</AlertDialogTitle>
            <AlertDialogDescription>
              {deleteMode === "all" && (
                <>
                  Permanently deletes all <span className="font-semibold tabular-nums">{traffic?.count ?? 0}</span>{" "}
                  recorded exchanges, ignoring active filters. Traffic evidence linked to findings is stored separately
                  and is not affected. Storage compaction pauses recording briefly.
                </>
              )}
              {deleteMode === "selected" && (
                <>
                  Permanently deletes all traffic for{" "}
                  <span className="font-semibold tabular-nums">{selectedHosts.length}</span> selected hosts (
                  <span className="font-mono">
                    {selectedHosts.slice(0, 3).join(", ")}
                    {selectedHosts.length > 3 ? "…" : ""}
                  </span>
                  ). This cannot be undone.
                </>
              )}
              {deleteMode === "filter" && (
                <>
                  Permanently deletes all traffic matching host <span className="font-mono font-semibold">{hostQ}</span>
                  . This cannot be undone.
                </>
              )}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deleting}>Cancel</AlertDialogCancel>
            <AlertDialogAction
              onClick={(e) => {
                e.preventDefault();
                confirmDelete();
              }}
              disabled={deleting}
              className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
            >
              {deleting ? `${deleteVerb}ing…` : deleteVerb}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
