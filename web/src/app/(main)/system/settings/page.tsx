"use client";

import * as React from "react";

import Link from "next/link";

import {
  ArrowRightIcon,
  CpuIcon,
  DatabaseIcon,
  ExternalLinkIcon,
  FlaskConicalIcon,
  FolderOpenIcon,
  GaugeIcon,
  GlobeIcon,
  KeyboardIcon,
  LockIcon,
  RadioTowerIcon,
  RefreshCwIcon,
  ScaleIcon,
  SearchIcon,
  ShieldAlertIcon,
  TerminalIcon,
  UsersIcon,
} from "lucide-react";
import { toast } from "sonner";

import { PageHeader } from "@/components/page-header";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Separator } from "@/components/ui/separator";
import { Switch } from "@/components/ui/switch";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { APP_CONFIG } from "@/config/app-config";
import { useCurrentUserProfile } from "@/hooks/use-current-user";
import { api } from "@/lib/api";
import { auth } from "@/lib/auth";
import { CHAT_SEND_MODE_OPTIONS, type ChatSendMode, setChatSendMode, useChatSendMode } from "@/lib/chat-send-mode";
import type { NoiseProfile, NoiseSnapshot, Settings } from "@/lib/types";
import { cn } from "@/lib/utils";

import { UpdateCard } from "./_components/update-card";

function AccountsSummaryCard() {
  const { user, loaded } = useCurrentUserProfile();
  const canManageUsers = auth.hasPermission("users:manage", user);
  const [counts, setCounts] = React.useState<{ total: number; active: number } | null>(null);

  React.useEffect(() => {
    if (!loaded || !canManageUsers) return;
    let alive = true;
    void api
      .adminListUsers()
      .then((list) => {
        if (!alive) return;
        setCounts({
          total: list.length,
          active: list.filter((item) => item.enabled).length,
        });
      })
      .catch(() => undefined);
    return () => {
      alive = false;
    };
  }, [loaded, canManageUsers]);

  const workspaceLabel =
    !user.workspace_root || user.workspace_root === "/"
      ? "/"
      : user.workspace_root.startsWith("data/")
        ? user.workspace_root
        : `data/${user.workspace_root.replace(/^\/+/, "")}`;

  return (
    <Card className="border-border/70">
      <CardHeader>
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="space-y-1">
            <CardTitle className="flex items-center gap-2 text-base">
              {canManageUsers ? <UsersIcon className="size-4" /> : <LockIcon className="size-4" />}
              Users &amp; access
            </CardTitle>
            <CardDescription>
              {canManageUsers
                ? "Create accounts, assign granular permissions, inspect isolated workspaces, and manage user tasks in the dedicated panel."
                : "Account creation and permission management require the users:manage permission."}
            </CardDescription>
          </div>
          {canManageUsers && (
            <Button asChild size="sm">
              <Link prefetch={false} href="/system/users">
                Open Users &amp; Access
                <ArrowRightIcon className="size-3.5" />
              </Link>
            </Button>
          )}
        </div>
      </CardHeader>
      <CardContent className="grid gap-3 sm:grid-cols-3">
        <div className="rounded-lg border border-border/70 bg-muted/20 p-3">
          <div className="text-muted-foreground text-xs">Signed in as</div>
          <div className="mt-1 flex items-center gap-2">
            <span className="truncate font-medium font-mono text-sm">{user.username}</span>
            <Badge variant={user.role === "owner" ? "default" : "secondary"} className="capitalize">
              {user.role}
            </Badge>
          </div>
        </div>

        <div className="rounded-lg border border-border/70 bg-muted/20 p-3">
          <div className="text-muted-foreground text-xs">Workspace root</div>
          <div className="mt-1 flex items-center gap-1.5 font-mono text-sm">
            <FolderOpenIcon className="size-3.5 shrink-0 text-muted-foreground" />
            <span className="truncate">{workspaceLabel}</span>
          </div>
        </div>

        <div className="rounded-lg border border-border/70 bg-muted/20 p-3">
          <div className="text-muted-foreground text-xs">Accounts</div>
          <div className="mt-1 font-medium text-sm tabular-nums">
            {canManageUsers
              ? counts
                ? `${counts.active} active / ${counts.total} total`
                : "Loading..."
              : "Restricted"}
          </div>
        </div>
      </CardContent>
    </Card>
  );
}

export default function SystemSettingsPage() {
  const { user: currentUser, loaded: userLoaded } = useCurrentUserProfile();
  const canManageSettings = auth.hasPermission("settings:manage", currentUser);
  const [trafficCapture, setTrafficCapture] = React.useState(false);
  const [agentTrafficBinding, setAgentTrafficBinding] = React.useState(false);
  const [noiseProfile, setNoiseProfile] = React.useState<NoiseProfile>("off");
  const [savingNoise, setSavingNoise] = React.useState(false);
  const [noiseSnapshot, setNoiseSnapshot] = React.useState<NoiseSnapshot | null>(null);
  const [loadingNoise, setLoadingNoise] = React.useState(false);
  const [llmRecord, setLlmRecord] = React.useState(false);
  const [webSearch, setWebSearch] = React.useState(false);
  const [backend, setBackend] = React.useState("ddgs");
  const [braveKeySet, setBraveKeySet] = React.useState(false);
  const [braveKeyInput, setBraveKeyInput] = React.useState("");
  const [tavilyKeySet, setTavilyKeySet] = React.useState(false);
  const [tavilyKeyInput, setTavilyKeyInput] = React.useState("");
  const [savingTavilyKey, setSavingTavilyKey] = React.useState(false);
  const [proxyInput, setProxyInput] = React.useState("");
  const [savingProxy, setSavingProxy] = React.useState(false);
  const [globalProxyInput, setGlobalProxyInput] = React.useState("");
  const [savingGlobalProxy, setSavingGlobalProxy] = React.useState(false);
  const [testing, setTesting] = React.useState(false);
  const [loaded, setLoaded] = React.useState(false);
  const [saving, setSaving] = React.useState(false);
  const [savingKey, setSavingKey] = React.useState(false);
  const [pyInterp, setPyInterp] = React.useState("");
  const [workers, setWorkers] = React.useState("3");
  const [savingWorkers, setSavingWorkers] = React.useState(false);
  const [injectPlanner, setInjectPlanner] = React.useState(true);
  const [injectWorker, setInjectWorker] = React.useState(true);
  const [noaCompaction, setNoaCompaction] = React.useState(false);
  const [updateRepo, setUpdateRepo] = React.useState("feelmypain/sentry");
  const sendMode = useChatSendMode();

  const apply = React.useCallback((s: Settings) => {
    setTrafficCapture(!!s.traffic_capture);
    setAgentTrafficBinding(!!s.agent_traffic_binding);
    setNoiseProfile(s.noise_profile ?? "off");
    setLlmRecord(!!s.llm_record);
    setWebSearch(!!s.web_search_enabled);
    setBackend(s.web_search_backend || "ddgs");
    setBraveKeySet(!!s.brave_key_set);
    setTavilyKeySet(!!s.tavily_key_set);
    setProxyInput(s.web_search_proxy ?? "");
    setGlobalProxyInput(s.global_proxy ?? "");
    setPyInterp(s.python_interpreter ?? "");
    setWorkers(String(s.workers ?? 3));
    setInjectPlanner(s.constraints_inject_planner !== false);
    setInjectWorker(s.constraints_inject_worker !== false);
    setNoaCompaction(!!s.noa_compaction);
    setUpdateRepo(s.update_repo ?? "feelmypain/sentry");
  }, []);

  const loadNoiseStats = React.useCallback(async () => {
    setLoadingNoise(true);
    try {
      const snap = await api.noiseStats();
      setNoiseSnapshot(snap);
      if (snap?.profile) setNoiseProfile(snap.profile);
    } catch {
      // Keep the last successful snapshot on transient failures.
    } finally {
      setLoadingNoise(false);
    }
  }, []);

  React.useEffect(() => {
    void api
      .settings()
      .then(apply)
      .catch(() => undefined)
      .finally(() => setLoaded(true));
    void loadNoiseStats();
  }, [apply, loadNoiseStats]);

  const changeNoiseProfile = (next: NoiseProfile) => {
    if (!canManageSettings || next === noiseProfile) return;
    const prev = noiseProfile;
    setNoiseProfile(next);
    setSavingNoise(true);
    void api
      .setSettings({ noise_profile: next })
      .then((s) => {
        apply(s);
        toast.success("Saved target noise profile");
        void loadNoiseStats();
      })
      .catch((e) => {
        setNoiseProfile(prev);
        toast.error(`Save failed: ${(e as Error).message}`);
      })
      .finally(() => setSavingNoise(false));
  };

  const settingsLocked = !loaded || !canManageSettings;

  const saveWorkers = () => {
    if (!canManageSettings) return;
    const n = Number(workers);
    if (!Number.isInteger(n) || n <= 0) {
      toast.error("Worker count must be a positive integer");
      return;
    }
    setSavingWorkers(true);
    void api
      .setSettings({ workers: n })
      .then((s) => {
        apply(s);
        toast.success("Saved worker concurrency");
      })
      .catch((e) => toast.error(`Save failed: ${(e as Error).message}`))
      .finally(() => setSavingWorkers(false));
  };

  const savePython = () => {
    if (!canManageSettings) return;
    setSaving(true);
    void api
      .setSettings({ python_interpreter: pyInterp.trim() })
      .then((s) => {
        apply(s);
        toast.success("Saved Python interpreter path");
      })
      .catch((e) => toast.error(`Save failed: ${(e as Error).message}`))
      .finally(() => setSaving(false));
  };

  const detectPython = () => {
    if (!canManageSettings) return;
    setSaving(true);
    void api
      .detectPython()
      .then((r) => setPyInterp(r.python_interpreter))
      .catch(() => undefined)
      .finally(() => setSaving(false));
  };

  const toggleTraffic = (v: boolean) => {
    if (!canManageSettings) return;
    setTrafficCapture(v);
    setSaving(true);
    void api
      .setSettings({ traffic_capture: v })
      .then(apply)
      .catch(() => setTrafficCapture(!v))
      .finally(() => setSaving(false));
  };

  const toggleAgentTrafficBinding = (v: boolean) => {
    if (!canManageSettings) return;
    setAgentTrafficBinding(v);
    setSaving(true);
    void api
      .setSettings({ agent_traffic_binding: v })
      .then((s) => {
        apply(s);
        toast.success(v ? "Enabled automatic traffic binding" : "Disabled automatic traffic binding");
      })
      .catch((e) => {
        setAgentTrafficBinding(!v);
        toast.error(`Save failed: ${(e as Error).message}`);
      })
      .finally(() => setSaving(false));
  };

  const toggleLlmRecord = (v: boolean) => {
    if (!canManageSettings) return;
    setLlmRecord(v);
    setSaving(true);
    void api
      .setSettings({ llm_record: v })
      .then((s) => {
        apply(s);
        toast.success(v ? "Enabled LLM request recording" : "Disabled LLM request recording");
      })
      .catch((e) => {
        setLlmRecord(!v);
        toast.error(`Save failed: ${(e as Error).message}`);
      })
      .finally(() => setSaving(false));
  };

  const toggleInjectPlanner = (v: boolean) => {
    if (!canManageSettings) return;
    setInjectPlanner(v);
    void api
      .setSettings({ constraints_inject_planner: v })
      .then(apply)
      .catch(() => setInjectPlanner(!v));
  };

  const toggleInjectWorker = (v: boolean) => {
    if (!canManageSettings) return;
    setInjectWorker(v);
    void api
      .setSettings({ constraints_inject_worker: v })
      .then(apply)
      .catch(() => setInjectWorker(!v));
  };

  const toggleNoaCompaction = (v: boolean) => {
    if (!canManageSettings) return;
    setNoaCompaction(v);
    void api
      .setSettings({ noa_compaction: v })
      .then((s) => {
        apply(s);
        toast.success(v ? "Enabled NOA context compaction" : "Restored built-in context compaction");
      })
      .catch((e) => {
        setNoaCompaction(!v);
        toast.error(`Save failed: ${(e as Error).message}`);
      });
  };

  const saveWebSearch = (patch: Partial<Settings>) => {
    if (!canManageSettings) return;
    setSaving(true);
    void api
      .setSettings(patch)
      .then((s) => {
        apply(s);
        toast.success("Saved web search settings");
      })
      .catch((e) => {
        toast.error(`Save failed: ${(e as Error).message}`);
        void api
          .settings()
          .then(apply)
          .catch(() => undefined);
      })
      .finally(() => setSaving(false));
  };

  const saveBraveKey = () => {
    if (!canManageSettings) return;
    setSavingKey(true);
    void api
      .setSettings({ brave_search_api_key: braveKeyInput })
      .then((s) => {
        apply(s);
        setBraveKeyInput("");
        toast.success("Saved Brave API key");
      })
      .catch((e) => toast.error(`Save failed: ${(e as Error).message}`))
      .finally(() => setSavingKey(false));
  };

  const saveTavilyKey = () => {
    if (!canManageSettings) return;
    setSavingTavilyKey(true);
    void api
      .setSettings({ tavily_search_api_key: tavilyKeyInput })
      .then((s) => {
        apply(s);
        setTavilyKeyInput("");
        toast.success("Saved Tavily API key");
      })
      .catch((e) => toast.error(`Save failed: ${(e as Error).message}`))
      .finally(() => setSavingTavilyKey(false));
  };

  const saveProxy = () => {
    if (!canManageSettings) return;
    setSavingProxy(true);
    void api
      .setSettings({ web_search_proxy: proxyInput.trim() })
      .then((s) => {
        apply(s);
        toast.success(proxyInput.trim() ? "Saved search proxy" : "Cleared search proxy");
      })
      .catch((e) => toast.error(`Save failed: ${(e as Error).message}`))
      .finally(() => setSavingProxy(false));
  };

  const saveGlobalProxy = () => {
    if (!canManageSettings) return;
    setSavingGlobalProxy(true);
    void api
      .setSettings({ global_proxy: globalProxyInput.trim() })
      .then((s) => {
        apply(s);
        toast.success(globalProxyInput.trim() ? "Saved global proxy" : "Cleared global proxy");
      })
      .catch((e) => toast.error(`Save failed: ${(e as Error).message}`))
      .finally(() => setSavingGlobalProxy(false));
  };

  const runTest = () => {
    if (!canManageSettings) return;
    setTesting(true);
    void api
      .testWebSearch({
        web_search_backend: backend,
        web_search_proxy: proxyInput.trim(),
        brave_search_api_key: braveKeyInput,
        tavily_search_api_key: tavilyKeyInput,
      })
      .then((r) => {
        if (r.ok) toast.success(`Search test succeeded: ${r.backend} returned ${r.count} results`);
        else toast.error(`Search test failed: ${r.error || "Unknown error"}`);
      })
      .catch((e) => toast.error(`Search test failed: ${(e as Error).message}`))
      .finally(() => setTesting(false));
  };

  const braveNeedsKey = webSearch && backend === "brave-free" && !braveKeySet;
  const tavilyNeedsKey = webSearch && backend === "tavily" && !tavilyKeySet;

  return (
    <div className="flex flex-1 flex-col gap-6">
      <PageHeader title="Settings" description="Runtime switches, proxy, accounts, and release updates." />

      <Tabs defaultValue="general" className="w-full max-w-4xl gap-5">
        <TabsList>
          <TabsTrigger value="general">General</TabsTrigger>
          <TabsTrigger value="agents">Agents &amp; Context</TabsTrigger>
          <TabsTrigger value="accounts">Accounts</TabsTrigger>
          <TabsTrigger value="updates">Updates</TabsTrigger>
        </TabsList>

        {userLoaded && !canManageSettings && (
          <div className="flex items-center gap-2 rounded-lg border border-border/70 bg-muted/30 px-3.5 py-2.5 text-muted-foreground text-xs">
            <LockIcon className="size-3.5 shrink-0" />
            <span>
              Read-only view. Changing server settings requires the <span className="font-mono">settings:manage</span>{" "}
              permission.
            </span>
          </div>
        )}

        <TabsContent value="general" className="flex flex-col gap-4">
          <Card>
            <CardHeader>
              <CardTitle className="flex items-center gap-2 text-base">
                <RadioTowerIcon className="size-4" />
                Traffic capture
              </CardTitle>
              <CardDescription>
                Record all agent HTTP traffic through the local MITM proxy and expose traffic search tools to agents.
              </CardDescription>
            </CardHeader>
            <CardContent className="flex flex-col gap-4">
              <div className="flex items-center justify-between gap-4">
                <div className="grid gap-0.5">
                  <Label htmlFor="traffic-capture" className="text-sm">
                    Capture HTTP traffic
                  </Label>
                  <p className="text-muted-foreground text-xs">
                    Rebuilds agents immediately to attach or remove proxy configuration and traffic tools.
                  </p>
                </div>
                <Switch
                  id="traffic-capture"
                  checked={trafficCapture}
                  disabled={settingsLocked || saving}
                  onCheckedChange={toggleTraffic}
                />
              </div>

              <Separator />

              <div className="flex items-center justify-between gap-4">
                <div className="grid gap-0.5">
                  <Label htmlFor="agent-traffic-binding" className="text-sm">
                    Automatic traffic binding
                  </Label>
                  <p id="agent-traffic-binding-description" className="text-muted-foreground text-xs">
                    Let the reporting agent search and attach matching HTTP requests when saving findings. Uses extra
                    tokens.
                  </p>
                </div>
                <Switch
                  id="agent-traffic-binding"
                  aria-describedby="agent-traffic-binding-description"
                  checked={agentTrafficBinding}
                  disabled={settingsLocked || saving}
                  onCheckedChange={toggleAgentTrafficBinding}
                />
              </div>
            </CardContent>
          </Card>

          <Card>
            <CardHeader>
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="space-y-1">
                  <CardTitle className="flex items-center gap-2 text-base">
                    <GaugeIcon className="size-4" />
                    Target noise
                  </CardTitle>
                  <CardDescription>
                    Pace, bound concurrency, and add jitter to outbound target HTTP requests.
                  </CardDescription>
                </div>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={() => void loadNoiseStats()}
                  disabled={loadingNoise}
                >
                  <RefreshCwIcon className={cn("size-3.5", loadingNoise && "animate-spin")} />
                  Refresh
                </Button>
              </div>
            </CardHeader>
            <CardContent className="flex flex-col gap-4">
              <div className="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between sm:gap-4">
                <div className="grid gap-0.5">
                  <Label htmlFor="noise-profile" className="text-sm">
                    Governor profile
                  </Label>
                  <p className="text-muted-foreground text-xs">
                    Applies per-host pacing, concurrency limits, and 429/503 backoff across agents.
                  </p>
                </div>
                <Select
                  value={noiseProfile}
                  disabled={settingsLocked || savingNoise}
                  onValueChange={(v) => changeNoiseProfile(v as NoiseProfile)}
                >
                  <SelectTrigger id="noise-profile" className="w-full sm:w-56">
                    <SelectValue placeholder="Select profile" />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="off">Off (passthrough)</SelectItem>
                    <SelectItem value="quiet">Quiet</SelectItem>
                    <SelectItem value="balanced">Balanced</SelectItem>
                    <SelectItem value="aggressive">Aggressive</SelectItem>
                  </SelectContent>
                </Select>
              </div>

              {noiseProfile !== "off" && noiseSnapshot?.limits && (
                <>
                  <Separator />
                  <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
                    <div className="rounded-lg border border-border/70 bg-muted/20 p-3">
                      <div className="text-muted-foreground text-xs">RPS / host</div>
                      <div className="mt-1 font-mono font-medium text-sm tabular-nums">
                        {noiseSnapshot.limits.rps_per_host}/s
                      </div>
                    </div>
                    <div className="rounded-lg border border-border/70 bg-muted/20 p-3">
                      <div className="text-muted-foreground text-xs">Per-host concurrency</div>
                      <div className="mt-1 font-mono font-medium text-sm tabular-nums">
                        {noiseSnapshot.limits.max_in_flight_per_host}
                      </div>
                    </div>
                    <div className="rounded-lg border border-border/70 bg-muted/20 p-3">
                      <div className="text-muted-foreground text-xs">Global concurrency</div>
                      <div className="mt-1 font-mono font-medium text-sm tabular-nums">
                        {noiseSnapshot.limits.max_in_flight_global}
                      </div>
                    </div>
                    <div className="rounded-lg border border-border/70 bg-muted/20 p-3">
                      <div className="text-muted-foreground text-xs">Jitter</div>
                      <div className="mt-1 font-mono font-medium text-sm tabular-nums">
                        {noiseSnapshot.limits.jitter_min_ms}–{noiseSnapshot.limits.jitter_max_ms} ms
                      </div>
                    </div>
                  </div>
                  {noiseSnapshot.user_agent && (
                    <div className="flex items-center gap-2 text-xs text-muted-foreground">
                      <span className="shrink-0">User-Agent:</span>
                      <code className="truncate rounded bg-muted px-1.5 py-0.5 font-mono text-[11px]">
                        {noiseSnapshot.user_agent}
                      </code>
                    </div>
                  )}
                </>
              )}

              <Separator />

              <div className="overflow-x-auto rounded-lg border">
                <Table>
                  <TableHeader>
                    <TableRow>
                      <TableHead>Host</TableHead>
                      <TableHead className="w-24 text-right">Requests</TableHead>
                      <TableHead className="w-20 text-right">Paced</TableHead>
                      <TableHead className="w-24 text-right">Cache hits</TableHead>
                      <TableHead className="w-24 text-right">Backoffs</TableHead>
                      <TableHead className="w-24 text-right">In-flight</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {(noiseSnapshot?.hosts ?? []).map((h) => (
                      <TableRow key={h.host}>
                        <TableCell className="max-w-[14rem] truncate font-mono text-xs" title={h.host}>
                          {h.host}
                        </TableCell>
                        <TableCell className="text-right font-mono text-xs tabular-nums">{h.requests}</TableCell>
                        <TableCell className="text-right font-mono text-xs tabular-nums">{h.paced}</TableCell>
                        <TableCell className="text-right font-mono text-xs tabular-nums">{h.cache_hits}</TableCell>
                        <TableCell className="text-right font-mono text-xs tabular-nums">{h.backoffs}</TableCell>
                        <TableCell className="text-right font-mono text-xs tabular-nums">{h.in_flight}</TableCell>
                      </TableRow>
                    ))}
                    {(noiseSnapshot?.hosts ?? []).length === 0 && (
                      <TableRow>
                        <TableCell colSpan={6} className="py-6 text-center text-muted-foreground text-xs">
                          No target host counters recorded yet.
                        </TableCell>
                      </TableRow>
                    )}
                  </TableBody>
                </Table>
              </div>
            </CardContent>
          </Card>

          <Card>
            <CardHeader>
              <CardTitle className="flex items-center gap-2 text-base">
                <SearchIcon className="size-4" />
                Web search
              </CardTitle>
              <CardDescription>
                Master switch and provider settings for the web_search tool. Per-agent toggles unlock when enabled.
              </CardDescription>
            </CardHeader>
            <CardContent className="flex flex-col gap-4">
              <div className="flex items-center justify-between gap-4">
                <Label htmlFor="web-search" className="font-normal text-muted-foreground text-sm">
                  {webSearch ? "Enabled for per-agent configuration" : "Disabled for all agents"}
                </Label>
                <Switch
                  id="web-search"
                  checked={webSearch}
                  disabled={settingsLocked || saving}
                  onCheckedChange={(v) => {
                    setWebSearch(v);
                    saveWebSearch({ web_search_enabled: v });
                  }}
                />
              </div>

              {webSearch && (
                <>
                  <Separator />

                  <div className="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between sm:gap-4">
                    <Label className="text-sm">Search provider</Label>
                    <Select
                      value={backend}
                      disabled={settingsLocked || saving}
                      onValueChange={(v) => {
                        setBackend(v);
                        saveWebSearch({ web_search_backend: v });
                      }}
                    >
                      <SelectTrigger className="w-full sm:w-64">
                        <SelectValue placeholder="Select provider" />
                      </SelectTrigger>
                      <SelectContent>
                        <SelectItem value="ddgs">DuckDuckGo (free, no key)</SelectItem>
                        <SelectItem value="brave-free">Brave Search (API key)</SelectItem>
                        <SelectItem value="tavily">Tavily (API key)</SelectItem>
                        <SelectItem value="deepseek">DeepSeek (active LLM)</SelectItem>
                      </SelectContent>
                    </Select>
                  </div>

                  {backend === "deepseek" && (
                    <div className="rounded-md border border-border/60 bg-muted/30 p-3 text-muted-foreground text-xs leading-relaxed">
                      Reuses the active DeepSeek LLM profile via the Anthropic protocol. Searches execute server-side on
                      DeepSeek, consume model tokens, bypass the proxy below, and return titles and links only.
                    </div>
                  )}

                  {backend === "brave-free" && (
                    <div className="flex flex-col gap-2">
                      <Label htmlFor="brave-key" className="text-sm">
                        Brave Search API key
                        {braveKeySet && <span className="ml-2 font-normal text-emerald-500 text-xs">Configured</span>}
                      </Label>
                      <div className="flex items-center gap-2">
                        <Input
                          id="brave-key"
                          type="password"
                          autoComplete="new-password"
                          data-1p-ignore="true"
                          data-lpignore="true"
                          placeholder={braveKeySet ? "Leave empty to keep saved key" : "Enter Brave API key"}
                          value={braveKeyInput}
                          disabled={settingsLocked || savingKey}
                          onChange={(e) => setBraveKeyInput(e.target.value)}
                        />
                        {canManageSettings && (
                          <Button
                            type="button"
                            onClick={saveBraveKey}
                            disabled={settingsLocked || savingKey || braveKeyInput.trim() === ""}
                          >
                            Save
                          </Button>
                        )}
                      </div>
                      {braveNeedsKey ? (
                        <p className="text-amber-500 text-xs">
                          Save a Brave API key before agents can run web searches.
                        </p>
                      ) : (
                        <p className="text-muted-foreground text-xs">
                          Free tier includes roughly 2,000 queries/month at https://brave.com/search/api/.
                        </p>
                      )}
                    </div>
                  )}

                  {backend === "tavily" && (
                    <div className="flex flex-col gap-2">
                      <Label htmlFor="tavily-key" className="text-sm">
                        Tavily API key
                        {tavilyKeySet && <span className="ml-2 font-normal text-emerald-500 text-xs">Configured</span>}
                      </Label>
                      <div className="flex items-center gap-2">
                        <Input
                          id="tavily-key"
                          type="password"
                          autoComplete="new-password"
                          data-1p-ignore="true"
                          data-lpignore="true"
                          placeholder={tavilyKeySet ? "Leave empty to keep saved key" : "Enter Tavily API key (tvly-…)"}
                          value={tavilyKeyInput}
                          disabled={settingsLocked || savingTavilyKey}
                          onChange={(e) => setTavilyKeyInput(e.target.value)}
                        />
                        {canManageSettings && (
                          <Button
                            type="button"
                            onClick={saveTavilyKey}
                            disabled={settingsLocked || savingTavilyKey || tavilyKeyInput.trim() === ""}
                          >
                            Save
                          </Button>
                        )}
                      </div>
                      {tavilyNeedsKey ? (
                        <p className="text-amber-500 text-xs">
                          Save a Tavily API key before agents can run web searches.
                        </p>
                      ) : (
                        <p className="text-muted-foreground text-xs">Create an API key at https://tavily.com.</p>
                      )}
                    </div>
                  )}

                  <div className="flex flex-col gap-2">
                    <Label htmlFor="ws-proxy" className="text-sm">
                      Search egress proxy (optional)
                    </Label>
                    <div className="flex items-center gap-2">
                      <Input
                        id="ws-proxy"
                        autoComplete="off"
                        className="font-mono text-sm"
                        placeholder="http://host:port or socks5://host:port (empty = direct)"
                        value={proxyInput}
                        disabled={settingsLocked || savingProxy}
                        onChange={(e) => setProxyInput(e.target.value)}
                      />
                      {canManageSettings && (
                        <Button type="button" onClick={saveProxy} disabled={settingsLocked || savingProxy}>
                          Save
                        </Button>
                      )}
                    </div>
                    <p className="text-muted-foreground text-xs">
                      Dedicated proxy used only to reach search endpoints, independent of the global proxy and MITM
                      capture.
                    </p>
                  </div>

                  {canManageSettings && (
                    <div className="flex items-center justify-between gap-4 border-t pt-4">
                      <p className="text-muted-foreground text-xs">
                        Run a live search with the current form settings to verify connectivity.
                      </p>
                      <Button
                        type="button"
                        variant="outline"
                        size="sm"
                        onClick={runTest}
                        disabled={settingsLocked || testing}
                        className="shrink-0"
                      >
                        {testing ? "Testing…" : "Test search"}
                      </Button>
                    </div>
                  )}
                </>
              )}
            </CardContent>
          </Card>

          <Card>
            <CardHeader>
              <CardTitle className="flex items-center gap-2 text-base">
                <GlobeIcon className="size-4" />
                Global proxy
              </CardTitle>
              <CardDescription>
                Route agent target traffic through an HTTP, HTTPS, or SOCKS5 proxy. Acts as the MITM upstream when
                traffic capture is enabled.
              </CardDescription>
            </CardHeader>
            <CardContent className="flex flex-col gap-2">
              <Label htmlFor="global-proxy" className="sr-only">
                Global proxy URL
              </Label>
              <div className="flex items-center gap-2">
                <Input
                  id="global-proxy"
                  autoComplete="off"
                  className="font-mono text-sm"
                  placeholder="socks5://user:pass@host:1080 or http://host:port (empty = direct)"
                  value={globalProxyInput}
                  disabled={settingsLocked || savingGlobalProxy}
                  onChange={(e) => setGlobalProxyInput(e.target.value)}
                />
                {canManageSettings && (
                  <Button type="button" onClick={saveGlobalProxy} disabled={settingsLocked || savingGlobalProxy}>
                    Save
                  </Button>
                )}
              </div>
              <p className="text-muted-foreground text-xs">
                Independent of web search and LLM proxies. Enable traffic capture if CLI tools ignore ALL_PROXY for
                SOCKS5.
              </p>
            </CardContent>
          </Card>

          <Card>
            <CardHeader>
              <CardTitle className="flex items-center gap-2 text-base">
                <KeyboardIcon className="size-4" />
                Chat send shortcut
              </CardTitle>
              <CardDescription>
                Choose the keyboard shortcut for sending chat messages. Saved locally in this browser.
              </CardDescription>
            </CardHeader>
            <CardContent className="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between sm:gap-4">
              <Label htmlFor="chat-send-mode" className="font-normal text-muted-foreground text-sm">
                Send shortcut
              </Label>
              <Select value={sendMode} onValueChange={(v) => setChatSendMode(v as ChatSendMode)}>
                <SelectTrigger id="chat-send-mode" className="w-full sm:w-72">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {CHAT_SEND_MODE_OPTIONS.map((option) => (
                    <SelectItem key={option.value} value={option.value}>
                      {option.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </CardContent>
          </Card>

          <Card>
            <CardHeader>
              <CardTitle className="flex items-center gap-2 text-base">
                <DatabaseIcon className="size-4" />
                LLM request recording
              </CardTitle>
              <CardDescription>
                Persist raw LLM requests and responses for auditing and per-model token breakdowns.
              </CardDescription>
            </CardHeader>
            <CardContent className="flex items-center justify-between gap-4">
              <Label htmlFor="llm-record" className="font-normal text-muted-foreground text-sm">
                {llmRecord ? "Recording LLM calls" : "Not recording LLM calls"}
              </Label>
              <Switch
                id="llm-record"
                checked={llmRecord}
                disabled={settingsLocked || saving}
                onCheckedChange={toggleLlmRecord}
              />
            </CardContent>
          </Card>

          <Card>
            <CardHeader>
              <CardTitle className="flex items-center gap-2 text-base">
                <TerminalIcon className="size-4" />
                Python interpreter
              </CardTitle>
              <CardDescription>
                Python executable used by custom script tools. Leave empty to auto-detect python3 at runtime.
              </CardDescription>
            </CardHeader>
            <CardContent>
              <div className="flex items-center gap-2">
                <Input
                  className="font-mono text-sm"
                  placeholder="/usr/bin/python3 (empty = auto-detect)"
                  value={pyInterp}
                  disabled={settingsLocked || saving}
                  onChange={(e) => setPyInterp(e.target.value)}
                />
                {canManageSettings && (
                  <>
                    <Button type="button" variant="outline" onClick={detectPython} disabled={settingsLocked || saving}>
                      Detect
                    </Button>
                    <Button type="button" onClick={savePython} disabled={settingsLocked || saving}>
                      Save
                    </Button>
                  </>
                )}
              </div>
            </CardContent>
          </Card>
        </TabsContent>

        <TabsContent value="agents" className="flex flex-col gap-4">
          <Card>
            <CardHeader>
              <CardTitle className="flex items-center gap-2 text-base">
                <CpuIcon className="size-4" />
                Worker concurrency
              </CardTitle>
              <CardDescription>
                Concurrent worker agents per task (default 3). Changes apply to tasks started after saving.
              </CardDescription>
            </CardHeader>
            <CardContent>
              <div className="flex items-center gap-2">
                <Input
                  type="number"
                  min={1}
                  className="w-32 font-mono text-sm"
                  placeholder="3"
                  value={workers}
                  disabled={settingsLocked || savingWorkers}
                  onChange={(e) => setWorkers(e.target.value)}
                />
                {canManageSettings && (
                  <Button type="button" onClick={saveWorkers} disabled={settingsLocked || savingWorkers}>
                    Save
                  </Button>
                )}
              </div>
            </CardContent>
          </Card>

          <Card>
            <CardHeader>
              <CardTitle className="flex items-center gap-2 text-base">
                <ShieldAlertIcon className="size-4" />
                Operation-constraint injection
              </CardTitle>
              <CardDescription>
                Inject each task's allow and deny operation constraints into agent system prompts on the next round.
              </CardDescription>
            </CardHeader>
            <CardContent className="flex flex-col gap-4">
              <div className="flex items-center justify-between gap-4">
                <Label htmlFor="inject-planner" className="font-normal text-muted-foreground text-sm">
                  Inject into planner
                </Label>
                <Switch
                  id="inject-planner"
                  checked={injectPlanner}
                  disabled={settingsLocked}
                  onCheckedChange={toggleInjectPlanner}
                />
              </div>
              <Separator />
              <div className="flex items-center justify-between gap-4">
                <Label htmlFor="inject-worker" className="font-normal text-muted-foreground text-sm">
                  Inject into worker
                </Label>
                <Switch
                  id="inject-worker"
                  checked={injectWorker}
                  disabled={settingsLocked}
                  onCheckedChange={toggleInjectWorker}
                />
              </div>
            </CardContent>
          </Card>

          <Card>
            <CardHeader>
              <CardTitle className="flex items-center gap-2 text-base">
                <FlaskConicalIcon className="size-4" />
                Experimental features
              </CardTitle>
              <CardDescription>
                Optional capabilities under validation. Changes apply to new runs without rebuilding agents.
              </CardDescription>
            </CardHeader>
            <CardContent className="flex items-center justify-between gap-4">
              <div className="grid gap-0.5">
                <Label htmlFor="noa-compaction" className="text-sm">
                  NOA context compaction
                </Label>
                <p className="text-muted-foreground text-xs">
                  Let the model compact long planner, worker, main-agent, and chat histories instead of built-in
                  compaction, archiving originals in the task directory.
                </p>
              </div>
              <Switch
                id="noa-compaction"
                checked={noaCompaction}
                disabled={settingsLocked}
                onCheckedChange={toggleNoaCompaction}
              />
            </CardContent>
          </Card>
        </TabsContent>

        <TabsContent value="accounts" className="flex flex-col gap-4">
          <AccountsSummaryCard />
        </TabsContent>

        <TabsContent value="updates" className="flex flex-col gap-4">
          <UpdateCard
            canManage={canManageSettings}
            isOwner={currentUser.role === "owner"}
            initialRepo={updateRepo}
            onRepoChange={setUpdateRepo}
          />

          <Card>
            <CardHeader>
              <CardTitle className="flex items-center gap-2 text-base">
                <ScaleIcon className="size-4" />
                License &amp; source code
              </CardTitle>
              <CardDescription>
                Sentry is free software licensed under the GNU Affero General Public License v3.0 (AGPL-3.0).
              </CardDescription>
            </CardHeader>
            <CardContent className="flex flex-col gap-3">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <p className="text-muted-foreground text-xs leading-relaxed">
                  Includes methodology playbooks adapted from Strix (Apache-2.0) and UI components based on
                  next-shadcn-admin-dashboard (MIT).
                </p>
                <Button asChild variant="outline" size="sm" className="shrink-0">
                  <a href={APP_CONFIG.sourceUrl} target="_blank" rel="noreferrer">
                    View source
                    <ExternalLinkIcon className="size-3.5" />
                  </a>
                </Button>
              </div>
            </CardContent>
          </Card>
        </TabsContent>
      </Tabs>
    </div>
  );
}
