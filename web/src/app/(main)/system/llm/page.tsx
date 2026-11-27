"use client";

import * as React from "react";

import {
  ChevronDownIcon,
  Loader2Icon,
  PlugZapIcon,
  PlusIcon,
  RefreshCwIcon,
  RotateCcwIcon,
  SaveIcon,
  SearchIcon,
  StarIcon,
  Trash2Icon,
  ZapIcon,
} from "lucide-react";
import { toast } from "sonner";

import { PageHeader } from "@/components/page-header";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Separator } from "@/components/ui/separator";
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Switch } from "@/components/ui/switch";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { useCurrentUser } from "@/hooks/use-current-user";
import { api } from "@/lib/api";
import { auth } from "@/lib/auth";
import type { LLMFormat, LLMPoolMember, LLMPoolStatus, LLMProfile, LLMRetryOverride } from "@/lib/types";
import { cn } from "@/lib/utils";

import { ProfileRetryFields, RetryPolicyPanel, ZERO_OVERRIDE } from "./_components/retry";

// The thinking toggle (thinking.type) and reasoning effort (reasoning_effort) are two
// [mutually independent] fields, each set on its own — some APIs have no thinking field and
// activate thinking via the effort parameter alone, so they must be decoupled.
// An empty string in storage = [do not send] that field; Radix Select rejects an empty
// value, so the UI uses the "none" sentinel to mean "do not send", converting to/from ""
// on read/write (NONE / fromStore / toStore).
const NONE = "none";
const fromStore = (v?: string) => (v ? v : NONE);
const toStore = (v: string) => (v === NONE ? "" : v);
const THINKING_TYPES: { value: string; label: string }[] = [
  { value: NONE, label: "Do not send (default)" },
  { value: "disabled", label: "Off" },
  { value: "enabled", label: "On" },
];
// Which request field name to use for the output limit (only meaningful for the openai format). NONE ↔ "" uses the same sentinel conversion.
const MAX_TOKENS_FIELDS: { value: string; label: string }[] = [
  { value: NONE, label: "max_tokens (default)" },
  { value: "max_completion_tokens", label: "max_completion_tokens" },
];
const OLLAMA_DEFAULT_BASE_URL = "http://127.0.0.1:11434/v1";

const MAX_TOKENS_FIELD_HINTS: Record<LLMFormat, string> = {
  openai:
    "Request key for the output token limit. Most OpenAI-compatible gateways expect max_tokens; OpenAI o-series and GPT-5 models require max_completion_tokens.",
  anthropic: "Fixed to max_tokens for the Anthropic format.",
  "openai-responses": "Fixed to max_output_tokens for the Responses API.",
  ollama: "Fixed to max_tokens for the Ollama OpenAI-compatible API.",
};
const EFFORT_LEVELS: { value: string; label: string }[] = [
  { value: NONE, label: "Do not send (default)" },
  { value: "low", label: "low" },
  { value: "medium", label: "medium" },
  { value: "high", label: "high" },
  { value: "xhigh", label: "xhigh" },
  { value: "max", label: "max" },
];

function cooldownText(secs: number) {
  if (secs <= 0) return "";
  if (secs < 60) return `${secs}s`;
  return `${Math.ceil(secs / 60)}min`;
}

// Whether a profile is "healthy" as shown on its card. A profile with no Key simply cannot
// send requests, which matters more than a circuit breaker; the remaining states come from
// the pool's circuit-breaker records (none are produced while the pool is off, so "healthy" = no known failure).
type Health = { label: string; cls: string; hint?: string };
function healthOf(p: LLMProfile, m?: LLMPoolMember): Health {
  if (!p.api_key_hint && p.format !== "ollama") {
    return {
      label: "No API key",
      cls: "border-muted-foreground/40 text-muted-foreground",
      hint: "Add an API key before using this profile",
    };
  }
  if (m?.state === "tripped") {
    return {
      label: m.cooldown_secs > 0 ? `Tripped · ${cooldownText(m.cooldown_secs)}` : "Tripped",
      cls: "border-destructive/50 text-destructive",
      hint: m.last_error,
    };
  }
  if (m?.state === "degraded") {
    return {
      label: `Degraded · ${m.fails} failures`,
      cls: "border-amber-500/50 text-amber-600 dark:text-amber-400",
      hint: m.last_error,
    };
  }
  return { label: "Healthy", cls: "border-emerald-500/50 text-emerald-600 dark:text-emerald-400" };
}

// ─────────────────────────────────────────────────────────────────────────────
// LLM pool configuration drawer
// ─────────────────────────────────────────────────────────────────────────────

function PoolSheet({
  open,
  onOpenChange,
  pool,
  onReload,
  canManage = true,
}: {
  open: boolean;
  onOpenChange: (o: boolean) => void;
  pool: LLMPoolStatus | null;
  onReload: () => Promise<void>;
  canManage?: boolean;
}) {
  const [busy, setBusy] = React.useState(false);

  // The cooldown countdown is the remaining seconds computed by the backend — only poll while the drawer is open and some profile is unhealthy, to keep it ticking.
  React.useEffect(() => {
    if (!open || !pool?.enabled || !pool.chain.some((m) => m.state !== "ok")) return;
    const t = setInterval(() => void onReload(), 10_000);
    return () => clearInterval(t);
  }, [open, pool, onReload]);

  async function toggle(patch: { llm_pool_enabled?: boolean; llm_pool_bind_fallback?: boolean }) {
    if (!canManage || busy) return;
    setBusy(true);
    try {
      await api.setSettings(patch);
      await onReload();
      if (patch.llm_pool_enabled !== undefined) {
        toast.success(patch.llm_pool_enabled ? "LLM pool enabled" : "LLM pool disabled");
      } else {
        toast.success("Fallback settings updated");
      }
    } catch (e) {
      toast.error(`Update failed: ${(e as Error).message}`);
    } finally {
      setBusy(false);
    }
  }

  async function recover(id?: string) {
    if (!canManage) return;
    try {
      await api.resetLLMPool(id);
      await onReload();
      toast.success(id ? "Profile restored" : "All profiles restored");
    } catch (e) {
      toast.error(`Restore failed: ${(e as Error).message}`);
    }
  }

  const enabled = pool?.enabled ?? false;
  const chain = pool?.chain ?? [];
  // Members participating in the pool (excluding those marked "do not participate"); the order is the backend's actual try order.
  const inChain = chain.filter((m) => m.active || !m.excluded);
  const tripped = chain.filter((m) => m.state === "tripped");

  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent side="right" className="flex flex-col gap-0 p-0 data-[side=right]:sm:max-w-lg">
        <SheetHeader className="px-4">
          <SheetTitle className="flex items-center gap-2">
            <ZapIcon className="size-4" /> Failover pool
          </SheetTitle>
          <SheetDescription>
            Automatically switch agents without a pinned model to the next healthy profile when the current provider
            fails.
          </SheetDescription>
        </SheetHeader>

        <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-4 pb-6">
          <div className="flex items-center justify-between gap-4 rounded-lg border p-3">
            <div className="grid gap-0.5">
              <Label className="text-sm">Enable failover pool</Label>
              <p className="text-muted-foreground text-xs">
                When disabled, default requests use only the active profile.
              </p>
            </div>
            <Switch
              checked={enabled}
              disabled={!canManage || busy}
              onCheckedChange={(v) => void toggle({ llm_pool_enabled: v })}
              aria-label="Enable failover pool"
            />
          </div>

          {enabled && (
            <>
              <div className="flex items-center justify-between gap-4 rounded-lg border p-3">
                <div className="grid gap-0.5">
                  <Label className="text-sm">Fall back for pinned profiles</Label>
                  <p className="text-muted-foreground text-xs">
                    Allow agents or tasks bound to a specific profile to fall back to this chain on failure.
                  </p>
                </div>
                <Switch
                  checked={pool?.bind_fallback ?? false}
                  disabled={!canManage || busy}
                  onCheckedChange={(v) => void toggle({ llm_pool_bind_fallback: v })}
                  aria-label="Fall back for pinned profiles"
                />
              </div>

              <Separator />

              <div className="grid gap-2">
                <div className="flex items-center justify-between">
                  <Label className="text-sm">Failover order</Label>
                  {canManage && tripped.length > 0 && (
                    <Button size="sm" variant="ghost" onClick={() => void recover()}>
                      <RotateCcwIcon /> Restore all
                    </Button>
                  )}
                </div>
                {inChain.length < 2 && (
                  <p className="text-muted-foreground text-xs">
                    At least two pool profiles with API keys are required for failover (currently {inChain.length}).
                  </p>
                )}
                {chain.map((m) => {
                  const excluded = m.excluded && !m.active;
                  const order = excluded ? null : inChain.findIndex((x) => x.profile_id === m.profile_id) + 1;
                  return (
                    <div
                      key={m.profile_id}
                      className={cn(
                        "grid gap-1 rounded-lg border p-2.5 text-sm",
                        excluded && "opacity-55",
                        m.state === "tripped" && "border-destructive/40",
                      )}
                    >
                      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                        <span className="w-5 shrink-0 text-center font-mono text-muted-foreground text-xs">
                          {order ?? "—"}
                        </span>
                        <span className="font-medium">{m.name}</span>
                        {m.active && (
                          <Badge variant="outline" className="border-amber-400/50 text-amber-500">
                            Active
                          </Badge>
                        )}
                        {excluded && <Badge variant="outline">Not in pool</Badge>}
                        <div className="ml-auto flex items-center gap-2">
                          {m.state === "tripped" && m.cooldown_secs > 0 && (
                            <span className="text-muted-foreground text-xs">
                              Cooldown {cooldownText(m.cooldown_secs)}
                            </span>
                          )}
                          {m.state === "degraded" && (
                            <span className="text-muted-foreground text-xs">{m.fails} consecutive failures</span>
                          )}
                          {canManage && m.state !== "ok" && (
                            <Button
                              size="icon"
                              variant="ghost"
                              className="size-7"
                              aria-label="Restore now"
                              title="Restore now: clear the circuit breaker and retry this profile on the next call"
                              onClick={() => void recover(m.profile_id)}
                            >
                              <RotateCcwIcon className="size-3.5" />
                            </Button>
                          )}
                        </div>
                      </div>
                      <div className="flex flex-wrap items-center gap-x-3 pl-7 text-muted-foreground text-xs">
                        <code className="truncate font-mono">{m.model}</code>
                        {!m.active && <span>Priority {m.priority}</span>}
                      </div>
                      {m.last_error && (
                        <p className="truncate pl-7 font-mono text-muted-foreground text-xs" title={m.last_error}>
                          {m.last_error}
                        </p>
                      )}
                    </div>
                  );
                })}
                {chain.length === 0 && (
                  <div className="rounded-lg border border-dashed p-4 text-center text-muted-foreground text-sm">
                    No profiles yet
                  </div>
                )}
              </div>

              <div className="rounded-lg border border-dashed p-3 text-muted-foreground text-xs leading-relaxed">
                The active profile always runs first, followed by remaining profiles in descending priority. Tripped
                profiles enter cooldown (60s, 5m, 30m) and resume automatically once recovered. Profiles whose context
                window cannot fit the request are skipped.
              </div>
            </>
          )}
        </div>
      </SheetContent>
    </Sheet>
  );
}

// ─────────────────────────────────────────────────────────────────────────────
// Model profile drawer (create / edit share the same form)
// ─────────────────────────────────────────────────────────────────────────────

function ProfileSheet({
  profile,
  open,
  onOpenChange,
  onSaved,
}: {
  profile: LLMProfile | null; // null = create
  open: boolean;
  onOpenChange: (o: boolean) => void;
  onSaved: (id: string) => void;
}) {
  const isNew = !profile;
  const [name, setName] = React.useState("");
  const [format, setFormat] = React.useState<LLMFormat>("anthropic");
  const [model, setModel] = React.useState("");
  const [baseUrl, setBaseUrl] = React.useState("");
  const [proxy, setProxy] = React.useState("");
  const [apiKey, setApiKey] = React.useState("");
  const [keyHint, setKeyHint] = React.useState("");
  const [rps, setRps] = React.useState("0");
  const [rpm, setRpm] = React.useState("0");
  const [cw, setCw] = React.useState("0"); // context window (K tokens); 0 = default 200K
  const [thinkingType, setThinkingType] = React.useState(NONE);
  const [effort, setEffort] = React.useState(NONE);
  const [priority, setPriority] = React.useState("0"); // pool position; larger = earlier
  const [poolExclude, setPoolExclude] = React.useState(false);
  const [streaming, setStreaming] = React.useState(true); // true = streaming (default); false = non-streaming
  const [maxTokens, setMaxTokens] = React.useState("0"); // output limit per reply; 0 = do not send
  const [maxTokensField, setMaxTokensField] = React.useState(NONE); // which field name for the limit; NONE = max_tokens
  const [sessionHeaderKey, setSessionHeaderKey] = React.useState(""); // custom session header name; empty = do not send
  const [retry, setRetry] = React.useState<LLMRetryOverride>(ZERO_OVERRIDE); // this profile's retry override; all 0 = follow global
  const [inputCost, setInputCost] = React.useState("");
  const [outputCost, setOutputCost] = React.useState("");
  const [cachedInputCost, setCachedInputCost] = React.useState("");
  const [zeroCost, setZeroCost] = React.useState(false);
  const [pricingOpen, setPricingOpen] = React.useState(false);
  const [testing, setTesting] = React.useState(false);
  const [saving, setSaving] = React.useState(false);
  const [models, setModels] = React.useState<string[]>([]);
  const [modelSearch, setModelSearch] = React.useState("");
  const [loadingModels, setLoadingModels] = React.useState(false);
  const [modelsOpen, setModelsOpen] = React.useState(false);

  // On each open, repopulate the form from the passed-in profile (reset to defaults when creating).
  // Closing and reopening the drawer is a clean start with no leftover from the previous profile.
  React.useEffect(() => {
    if (!open) return;
    const nextFormat: LLMFormat =
      profile?.format === "openai" || profile?.format === "openai-responses" || profile?.format === "ollama"
        ? profile.format
        : "anthropic";
    setName(profile?.name ?? "");
    setFormat(nextFormat);
    setModel(profile?.model ?? "");
    setBaseUrl(profile?.base_url ?? (nextFormat === "ollama" ? OLLAMA_DEFAULT_BASE_URL : ""));
    setProxy(profile?.proxy ?? "");
    setRps(String(profile?.rate_per_second ?? 0));
    setRpm(String(profile?.rate_per_minute ?? 0));
    setCw(String(profile?.context_window_k ?? 0));
    setThinkingType(fromStore(profile?.thinking_type));
    setEffort(fromStore(profile?.reasoning_effort));
    setPriority(String(profile?.priority ?? 0));
    setPoolExclude(profile?.pool_exclude ?? false);
    setStreaming(profile?.streaming ?? true);
    setMaxTokens(String(profile?.max_tokens ?? 0));
    setMaxTokensField(fromStore(profile?.max_tokens_field));
    setSessionHeaderKey(profile?.session_header_key ?? "");
    setRetry(profile?.retry ?? ZERO_OVERRIDE);
    const hasCustomPricing = Boolean(
      (profile?.zero_cost ?? false) ||
        (profile?.input_cost_per_mtok ?? 0) > 0 ||
        (profile?.output_cost_per_mtok ?? 0) > 0 ||
        (profile?.cached_input_cost_per_mtok ?? 0) > 0,
    );
    setInputCost(profile?.input_cost_per_mtok ? String(profile.input_cost_per_mtok) : "");
    setOutputCost(profile?.output_cost_per_mtok ? String(profile.output_cost_per_mtok) : "");
    setCachedInputCost(profile?.cached_input_cost_per_mtok ? String(profile.cached_input_cost_per_mtok) : "");
    setZeroCost(profile?.zero_cost ?? false);
    setPricingOpen(hasCustomPricing);
    setApiKey("");
    setKeyHint(profile?.api_key_hint ?? "");
    setModels([]);
    setModelSearch("");
    setModelsOpen(false);
  }, [open, profile]);

  const profileId = profile ? Number(profile.id) : undefined;
  const effectiveBaseUrl = baseUrl.trim() || (format === "ollama" ? OLLAMA_DEFAULT_BASE_URL : "");

  const filteredModels = React.useMemo(() => {
    const needle = modelSearch.trim().toLowerCase();
    if (!needle) return models;
    return models.filter((m) => m.toLowerCase().includes(needle));
  }, [models, modelSearch]);

  function handleFormatChange(next: LLMFormat) {
    setFormat(next);
    if (next === "ollama" && baseUrl.trim() === "") {
      setBaseUrl(OLLAMA_DEFAULT_BASE_URL);
    } else if (next !== "ollama" && baseUrl.trim() === OLLAMA_DEFAULT_BASE_URL) {
      setBaseUrl("");
    }
  }

  async function loadModels() {
    if (loadingModels) return;
    setLoadingModels(true);
    setModels([]);
    setModelSearch("");
    try {
      const r = await api.fetchLLMModels(format, effectiveBaseUrl, apiKey, proxy, profileId);
      if (r.ok && r.models && r.models.length > 0) {
        setModels(r.models);
        setModelsOpen(true);
        toast.success(`Loaded ${r.models.length} models`);
      } else {
        toast.error(`Failed to load models: ${r.error ?? "no models returned"}`);
      }
    } catch (e) {
      toast.error(`Error loading models: ${(e as Error).message}`);
    } finally {
      setLoadingModels(false);
    }
  }

  async function testConnection() {
    if (testing) return;
    setTesting(true);
    try {
      // Test with the thinking parameters the profile will actually run with, so a model that does not
      // support that field fails here rather than blowing up only when a task runs. Pass the profile id: use the stored Key when the Key input is left empty.
      const r = await api.testLLM(
        format,
        model,
        effectiveBaseUrl,
        apiKey,
        proxy,
        toStore(thinkingType),
        toStore(effort),
        profileId,
        streaming,
        sessionHeaderKey.trim(),
      );
      // Show the reply too: seeing that the model actually spoke confirms it works the same as in a real session.
      if (r.ok)
        toast.success(`Connected · ${r.latency_ms ?? "?"}ms · ${r.model ?? model}`, {
          description: r.reply ? `Reply: ${r.reply}` : undefined,
        });
      else toast.error(`Connection failed: ${r.error ?? "unknown"}`);
    } catch (e) {
      toast.error(`Test error: ${(e as Error).message}`);
    } finally {
      setTesting(false);
    }
  }

  async function save() {
    if (!name.trim() || !model.trim()) {
      toast.error("Please enter a name and model");
      return;
    }
    if (saving) return;
    setSaving(true);
    try {
      const { id } = await api.saveLLMProfile({
        ...(profile ? { id: Number(profile.id) } : {}),
        name: name.trim(),
        format,
        model: model.trim(),
        base_url: effectiveBaseUrl,
        proxy: proxy.trim(),
        api_key: apiKey,
        rate_per_second: Number(rps) || 0,
        rate_per_minute: Number(rpm) || 0,
        context_window_k: Number(cw) || 0,
        thinking_type: toStore(thinkingType),
        reasoning_effort: toStore(effort),
        priority: Number(priority) || 0,
        pool_exclude: poolExclude,
        streaming,
        max_tokens: Math.max(0, Number(maxTokens) || 0),
        // The field-name toggle only matters for openai (Chat Completions); all other formats fall back to the default.
        // The backend performs the same normalization again; this just keeps the UI from sending a self-contradictory value.
        max_tokens_field: format === "openai" ? toStore(maxTokensField) : "",
        session_header_key: sessionHeaderKey.trim(),
        retry,
        input_cost_per_mtok: zeroCost ? 0 : Math.max(0, Number(inputCost) || 0),
        output_cost_per_mtok: zeroCost ? 0 : Math.max(0, Number(outputCost) || 0),
        cached_input_cost_per_mtok: zeroCost ? 0 : Math.max(0, Number(cachedInputCost) || 0),
        zero_cost: zeroCost,
      });
      if (isNew) toast.success(`Created: ${name.trim()} (use "Set active" on the card to enable it)`);
      else
        toast.success(
          profile?.is_default ? "Saved; the active profile takes effect immediately, no restart needed" : "Saved",
        );
      onSaved(String(id));
      onOpenChange(false);
    } catch (e) {
      toast.error(`Save failed: ${(e as Error).message}`);
    } finally {
      setSaving(false);
    }
  }

  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent
        side="right"
        className="flex flex-col gap-0 p-0 data-[side=right]:min-w-[420px] data-[side=right]:sm:max-w-xl"
      >
        <SheetHeader className="px-4">
          <SheetTitle className="flex items-center gap-2">
            {isNew ? "New model profile" : `Edit ${profile?.name}`}
            {profile?.is_default && (
              <Badge variant="outline" className="border-amber-400/50 text-amber-500">
                Active
              </Badge>
            )}
          </SheetTitle>
          <SheetDescription>
            {isNew
              ? 'New profiles start inactive. Click "Set active" on the card when ready.'
              : "Changes to the active profile apply immediately to new requests."}
          </SheetDescription>
        </SheetHeader>

        <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-4 pb-4">
          <div className="grid gap-4 sm:grid-cols-2">
            <div className="grid gap-2">
              <Label htmlFor="p-name">Name</Label>
              <Input
                id="p-name"
                placeholder="e.g. OpenAI Production"
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
            </div>
            <div className="grid gap-2">
              <Label>Format</Label>
              <Select value={format} onValueChange={(v) => handleFormatChange(v as LLMFormat)}>
                <SelectTrigger>
                  <SelectValue placeholder="Select a format" />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="anthropic">Anthropic</SelectItem>
                  <SelectItem value="openai">OpenAI (Chat Completions)</SelectItem>
                  <SelectItem value="openai-responses">OpenAI (Responses API)</SelectItem>
                  <SelectItem value="ollama">Ollama (Local)</SelectItem>
                </SelectContent>
              </Select>
            </div>
          </div>

          <div className="grid gap-2">
            <Label htmlFor="p-model">Model</Label>
            <div className="flex gap-2">
              <Input
                id="p-model"
                className="font-mono"
                placeholder={format === "ollama" ? "qwen2.5-coder:32b" : "claude-opus-4-8"}
                value={model}
                onChange={(e) => setModel(e.target.value)}
              />
              {/* modal: this Popover's content is portaled to <body>, outside the Sheet's scroll
                  lock; without modal the list renders but cannot scroll. modal lets it hold the topmost scroll lock itself. */}
              <Popover open={modelsOpen} onOpenChange={setModelsOpen} modal>
                <PopoverTrigger asChild>
                  <Button
                    type="button"
                    variant="outline"
                    size="icon"
                    className="shrink-0"
                    disabled={loadingModels}
                    onClick={loadModels}
                    title="Load available models from the API"
                  >
                    {loadingModels ? <Loader2Icon className="animate-spin" /> : <RefreshCwIcon />}
                  </Button>
                </PopoverTrigger>
                {models.length > 0 && (
                  <PopoverContent className="w-80 gap-0 p-0" align="end">
                    <div className="border-b p-2">
                      <div className="relative">
                        <SearchIcon className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground" />
                        <Input
                          value={modelSearch}
                          onChange={(e) => setModelSearch(e.target.value)}
                          placeholder={`Filter ${models.length} models…`}
                          aria-label="Filter models"
                          className="h-8 pl-8 font-mono text-xs"
                        />
                      </div>
                      {modelSearch.trim() !== "" && (
                        <p className="mt-1 px-0.5 text-[11px] text-muted-foreground tabular-nums">
                          {filteredModels.length} / {models.length} matches
                        </p>
                      )}
                    </div>
                    <div className="max-h-64 overflow-y-auto overscroll-contain p-1">
                      {filteredModels.length === 0 ? (
                        <div className="px-2 py-4 text-center text-muted-foreground text-xs">No matching models</div>
                      ) : (
                        filteredModels.map((m) => (
                          <button
                            key={m}
                            type="button"
                            className={cn(
                              "w-full shrink-0 truncate rounded-md px-2 py-1.5 text-left font-mono text-xs hover:bg-accent hover:text-accent-foreground",
                              m === model && "bg-accent/60 font-medium",
                            )}
                            onClick={() => {
                              setModel(m);
                              setModelsOpen(false);
                            }}
                          >
                            {m}
                          </button>
                        ))
                      )}
                    </div>
                  </PopoverContent>
                )}
              </Popover>
            </div>
          </div>

          <div className="grid gap-2">
            <Label htmlFor="p-base-url">{format === "ollama" ? "Base URL" : "Base URL (optional)"}</Label>
            <Input
              id="p-base-url"
              className="font-mono"
              placeholder={format === "ollama" ? OLLAMA_DEFAULT_BASE_URL : "https://api.openai.com/v1"}
              value={baseUrl}
              onChange={(e) => setBaseUrl(e.target.value)}
            />
          </div>

          <div className="grid gap-2">
            <Label htmlFor="p-proxy">Proxy (optional)</Label>
            <Input
              id="p-proxy"
              className="font-mono"
              placeholder="socks5://user:pass@127.0.0.1:1080 or http://127.0.0.1:8080"
              value={proxy}
              onChange={(e) => setProxy(e.target.value)}
            />
            <p className="text-muted-foreground text-xs">
              HTTP, HTTPS, or SOCKS5 proxy for this provider's requests (URL-encode special characters in passwords).
              Leave empty for direct connections.
            </p>
          </div>

          <div className="grid gap-2">
            <Label htmlFor="p-session-header">Custom session header (optional)</Label>
            <Input
              id="p-session-header"
              className="font-mono"
              placeholder="e.g. x-session-id"
              value={sessionHeaderKey}
              onChange={(e) => setSessionHeaderKey(e.target.value)}
            />
            <p className="text-muted-foreground text-xs">
              Sends the active session ID in this HTTP header for gateways that use it for sticky routing or prompt
              caching.
            </p>
          </div>

          <div className="grid gap-2">
            <Label htmlFor="p-api-key">{format === "ollama" ? "API key (optional)" : "API key"}</Label>
            <Input
              id="p-api-key"
              type="password"
              autoComplete="new-password"
              data-1p-ignore="true"
              data-lpignore="true"
              placeholder={
                keyHint
                  ? `Saved (${keyHint}); leave empty to keep`
                  : format === "ollama"
                    ? "Optional for local Ollama"
                    : "sk-…"
              }
              value={apiKey}
              onChange={(e) => setApiKey(e.target.value)}
            />
            {format === "ollama" && (
              <p className="text-muted-foreground text-xs">No API key required for local Ollama</p>
            )}
          </div>

          <div className="grid gap-4 sm:grid-cols-3">
            <div className="grid gap-2">
              <Label htmlFor="p-rps">Requests / sec</Label>
              <Input id="p-rps" type="number" min={0} value={rps} onChange={(e) => setRps(e.target.value)} />
            </div>
            <div className="grid gap-2">
              <Label htmlFor="p-rpm">Requests / min</Label>
              <Input id="p-rpm" type="number" min={0} value={rpm} onChange={(e) => setRpm(e.target.value)} />
            </div>
            <div className="grid gap-2">
              <Label htmlFor="p-cw">Context window (K)</Label>
              <Input
                id="p-cw"
                type="number"
                min={0}
                max={1000}
                value={cw}
                onChange={(e) => setCw(e.target.value)}
                placeholder="200"
              />
            </div>
          </div>
          <p className="-mt-2 text-muted-foreground text-xs">
            Rate limit 0 means unlimited (shared across agents). Context window is in thousands of tokens (0 defaults to
            200K, max 1000K).
          </p>

          <div className="grid gap-3 rounded-lg border p-3">
            <div className="flex items-center justify-between gap-4">
              <div className="grid gap-0.5">
                <Label htmlFor="p-priority" className="text-sm">
                  Pool priority
                </Label>
                <p className="text-muted-foreground text-xs">
                  Higher numbers run earlier in failover order; equal priorities rotate. The active profile always runs
                  first.
                </p>
              </div>
              <Input
                id="p-priority"
                type="number"
                className="w-24 shrink-0"
                value={priority}
                onChange={(e) => setPriority(e.target.value)}
              />
            </div>
            <div className="flex items-center justify-between gap-4 border-t pt-3">
              <div className="grid gap-0.5">
                <Label className="text-sm">Exclude from failover pool</Label>
                <p className="text-muted-foreground text-xs">
                  Skip this profile during automatic failover while keeping direct agent and task bindings allowed.
                </p>
              </div>
              <Switch checked={poolExclude} onCheckedChange={setPoolExclude} aria-label="Exclude from failover pool" />
            </div>
            <div className="flex items-center justify-between gap-4 border-t pt-3">
              <div className="grid gap-0.5">
                <Label className="text-sm">Streaming output</Label>
                <p className="text-muted-foreground text-xs">
                  Stream responses over SSE for live progress. Turn off for gateways with broken SSE framing.
                </p>
              </div>
              <Switch checked={streaming} onCheckedChange={setStreaming} aria-label="Streaming output" />
            </div>
          </div>

          <div className="grid gap-3 rounded-lg border p-3">
            <div className="flex items-center justify-between gap-4">
              <div className="grid gap-0.5">
                <Label htmlFor="p-max-tokens" className="text-sm">
                  Max output tokens
                </Label>
                <p className="text-muted-foreground text-xs">
                  Per-reply token cap sent on every request (0 uses the provider default). Leave high enough for
                  reasoning models to finish thinking.
                </p>
              </div>
              <Input
                id="p-max-tokens"
                type="number"
                min={0}
                className="w-28 shrink-0"
                value={maxTokens}
                onChange={(e) => setMaxTokens(e.target.value)}
                placeholder="0"
              />
            </div>
            <div className="flex items-center justify-between gap-4 border-t pt-3">
              <div className="grid gap-0.5">
                <Label className="text-sm">Output limit field</Label>
                <p className="text-muted-foreground text-xs">{MAX_TOKENS_FIELD_HINTS[format]}</p>
              </div>
              <Select
                value={format === "openai" ? maxTokensField : NONE}
                onValueChange={setMaxTokensField}
                disabled={format !== "openai"}
              >
                <SelectTrigger className="w-56 shrink-0">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {MAX_TOKENS_FIELDS.map((o) => (
                    <SelectItem key={o.value} value={o.value}>
                      {o.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          </div>

          <div className="grid gap-3 rounded-lg border p-3">
            <div className="flex items-center justify-between gap-4">
              <div className="grid gap-0.5">
                <Label className="text-sm">Thinking toggle (thinking.type)</Label>
                <p className="text-muted-foreground text-xs">
                  Controls whether thinking.type is sent. Choose "Do not send" for models that reject this field.
                </p>
              </div>
              <Select value={thinkingType} onValueChange={setThinkingType}>
                <SelectTrigger className="w-32 shrink-0">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {THINKING_TYPES.map((o) => (
                    <SelectItem key={o.value} value={o.value}>
                      {o.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
            <div className="flex items-center justify-between gap-4 border-t pt-3">
              <div className="grid gap-0.5">
                <Label className="text-sm">Reasoning effort (reasoning_effort)</Label>
                <p className="text-muted-foreground text-xs">
                  Sets OpenAI reasoning_effort or Anthropic output_config.effort independently of thinking.type.
                </p>
              </div>
              <Select value={effort} onValueChange={setEffort}>
                <SelectTrigger className="w-32 shrink-0">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {EFFORT_LEVELS.map((o) => (
                    <SelectItem key={o.value} value={o.value}>
                      {o.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          </div>

          <Collapsible open={pricingOpen} onOpenChange={setPricingOpen} className="rounded-lg border p-3">
            <CollapsibleTrigger asChild>
              <button
                type="button"
                className="flex w-full items-center justify-between gap-2 text-left text-sm font-medium"
              >
                <span>Cost rates ($ / 1M tokens)</span>
                <span className="flex items-center gap-2 text-xs font-normal text-muted-foreground">
                  {zeroCost
                    ? "Zero-cost subscription"
                    : Number(inputCost) > 0 || Number(outputCost) > 0 || Number(cachedInputCost) > 0
                      ? "Custom override"
                      : "Built-in defaults"}
                  <ChevronDownIcon className={cn("size-4 transition-transform", pricingOpen && "rotate-180")} />
                </span>
              </button>
            </CollapsibleTrigger>
            <CollapsibleContent className="mt-3 grid gap-3 border-t pt-3">
              <div className="flex items-center justify-between gap-4">
                <div className="grid gap-0.5">
                  <Label className="text-sm">Zero-cost subscription</Label>
                  <p className="text-xs text-muted-foreground">
                    Record $0 estimated cost for flat-rate plans or local endpoints.
                  </p>
                </div>
                <Switch
                  checked={zeroCost}
                  onCheckedChange={setZeroCost}
                  aria-label="Zero-cost subscription"
                />
              </div>
              <div className="grid gap-3 sm:grid-cols-3">
                <div className="grid gap-1.5">
                  <Label htmlFor="p-cost-in" className="text-xs">
                    Input ($/1M)
                  </Label>
                  <Input
                    id="p-cost-in"
                    type="number"
                    min={0}
                    step="0.01"
                    disabled={zeroCost}
                    placeholder="Default"
                    value={inputCost}
                    onChange={(e) => setInputCost(e.target.value)}
                  />
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="p-cost-out" className="text-xs">
                    Output ($/1M)
                  </Label>
                  <Input
                    id="p-cost-out"
                    type="number"
                    min={0}
                    step="0.01"
                    disabled={zeroCost}
                    placeholder="Default"
                    value={outputCost}
                    onChange={(e) => setOutputCost(e.target.value)}
                  />
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="p-cost-cached" className="text-xs">
                    Cached input ($/1M)
                  </Label>
                  <Input
                    id="p-cost-cached"
                    type="number"
                    min={0}
                    step="0.01"
                    disabled={zeroCost}
                    placeholder="Default"
                    value={cachedInputCost}
                    onChange={(e) => setCachedInputCost(e.target.value)}
                  />
                </div>
              </div>
              <p className="text-xs text-muted-foreground">
                Leave fields blank to use built-in pricing for this model.
              </p>
            </CollapsibleContent>
          </Collapsible>

          <ProfileRetryFields value={retry} onChange={setRetry} />
        </div>

        <div className="flex gap-2 border-t px-4 py-3">
          <Button variant="outline" onClick={testConnection} disabled={testing}>
            {testing ? <Loader2Icon className="animate-spin" /> : <PlugZapIcon />}
            {testing ? "Testing…" : "Test connection"}
          </Button>
          <Button onClick={save} disabled={saving} className="flex-1">
            {saving && <Loader2Icon className="animate-spin" />}
            {!saving && (isNew ? <PlusIcon /> : <SaveIcon />)}
            {isNew ? "Create" : "Save"}
          </Button>
        </div>
      </SheetContent>
    </Sheet>
  );
}

// ─────────────────────────────────────────────────────────────────────────────

export default function LLMPage() {
  const currentUser = useCurrentUser();
  const canManageModels = auth.hasPermission("models:manage", currentUser);
  const [profiles, setProfiles] = React.useState<LLMProfile[]>([]);
  const [pool, setPool] = React.useState<LLMPoolStatus | null>(null);
  const [poolOpen, setPoolOpen] = React.useState(false);
  // Store the drawer's open state and content separately: when closing, editing stays unchanged,
  // otherwise the title would flash from "Edit X" to "New" during the close animation. editing = null means creating.
  const [editOpen, setEditOpen] = React.useState(false);
  const [editing, setEditing] = React.useState<LLMProfile | null>(null);
  const openEditor = React.useCallback(
    (p: LLMProfile | null) => {
      if (!canManageModels) return;
      setEditing(p);
      setEditOpen(true);
    },
    [canManageModels],
  );

  const loadPool = React.useCallback(async () => {
    try {
      setPool(await api.llmPool());
    } catch {
      /* ignore */
    }
  }, []);

  const load = React.useCallback(async () => {
    try {
      setProfiles(await api.llmProfiles());
    } catch {
      /* ignore */
    }
    await loadPool();
  }, [loadPool]);

  React.useEffect(() => {
    void load();
  }, [load]);

  // The health badge on each card reads the pool status by profile id.
  const health = React.useMemo(() => {
    const m = new Map<string, LLMPoolMember>();
    for (const c of pool?.chain ?? []) m.set(c.profile_id, c);
    return m;
  }, [pool]);

  async function activate(id: string, name: string) {
    if (!canManageModels) return;
    try {
      await api.activateLLMProfile(id);
      toast.success(`Activated: ${name}`);
      await load();
    } catch (e) {
      toast.error(`Activation failed: ${(e as Error).message}`);
    }
  }

  async function remove(p: LLMProfile) {
    if (!canManageModels) return;
    if (p.is_default) {
      toast.error("Cannot delete the currently active profile");
      return;
    }
    try {
      await api.deleteLLMProfile(p.id);
      toast.success(`Deleted: ${p.name}`);
      await load();
    } catch (e) {
      toast.error(`Delete failed: ${(e as Error).message}`);
    }
  }

  const poolOn = pool?.enabled ?? false;

  return (
    <div className="flex flex-1 flex-col gap-5">
      <PageHeader
        title="Models"
        description="Manage LLM providers, failover chains, and retry policies."
        actions={
          <>
            <Button size="sm" variant="outline" onClick={() => setPoolOpen(true)}>
              <ZapIcon /> Failover pool
              {poolOn && (
                <Badge variant="outline" className="ml-1 border-emerald-500/50 text-emerald-600 dark:text-emerald-400">
                  On
                </Badge>
              )}
            </Button>
            {canManageModels && (
              <Button size="sm" onClick={() => openEditor(null)}>
                <PlusIcon /> New profile
              </Button>
            )}
          </>
        }
      />

      <Tabs defaultValue="profiles" className="flex-1">
        <TabsList>
          <TabsTrigger value="profiles">Model profiles</TabsTrigger>
          <TabsTrigger value="retry">Retry &amp; backoff</TabsTrigger>
        </TabsList>

        <TabsContent value="profiles" className="mt-4">
          <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
            {profiles.map((p) => {
              const h = healthOf(p, health.get(p.id));
              return (
                // biome-ignore lint/a11y/useSemanticElements: the card contains its own action buttons, so a native <button> would nest buttons (invalid HTML)
                <Card
                  key={p.id}
                  role={canManageModels ? "button" : undefined}
                  tabIndex={canManageModels ? 0 : undefined}
                  onClick={canManageModels ? () => openEditor(p) : undefined}
                  onKeyDown={
                    canManageModels
                      ? (e) => {
                          if (e.key === "Enter" || e.key === " ") {
                            e.preventDefault();
                            openEditor(p);
                          }
                        }
                      : undefined
                  }
                  className={cn(
                    "gap-0 py-4 outline-none transition-colors",
                    canManageModels && "cursor-pointer hover:border-foreground/30",
                    p.is_default && "border-amber-400/50 bg-amber-400/5",
                  )}
                >
                  <CardContent className="grid gap-2 px-4">
                    <div className="flex items-start gap-2">
                      <StarIcon
                        className={cn(
                          "mt-0.5 size-4 shrink-0",
                          p.is_default ? "fill-amber-400 text-amber-400" : "text-muted-foreground",
                        )}
                      />
                      <div className="min-w-0 flex-1">
                        <div className="flex min-w-0 flex-wrap items-center gap-2">
                          <span className="min-w-0 truncate font-medium text-sm">{p.name}</span>
                          <Badge variant="outline" className="uppercase">
                            {p.format}
                          </Badge>
                          <Badge variant="outline" className={cn("ml-auto", h.cls)} title={h.hint}>
                            {h.label}
                          </Badge>
                        </div>
                        <code className="mt-1 block truncate font-mono text-muted-foreground text-xs">{p.model}</code>
                      </div>
                    </div>

                    <div className="flex flex-wrap gap-x-3 gap-y-0.5 pl-6 text-muted-foreground text-xs">
                      {p.api_key_hint && <span>{p.api_key_hint}</span>}
                      <span>
                        {p.rate_per_second}/s · {p.rate_per_minute}/min
                      </span>
                      {p.proxy && <span className="truncate">Proxy {p.proxy}</span>}
                      {p.reasoning_effort && (
                        <span>Thinking {p.reasoning_effort === "off" ? "off" : p.reasoning_effort}</span>
                      )}
                      {p.zero_cost ? (
                        <span>$0 subscription</span>
                      ) : (p.input_cost_per_mtok ?? 0) > 0 || (p.output_cost_per_mtok ?? 0) > 0 ? (
                        <span className="tabular-nums">
                          ${p.input_cost_per_mtok ?? 0}/${p.output_cost_per_mtok ?? 0} per 1M
                        </span>
                      ) : null}
                      {/* The two pool-related fields only matter while the pool is on; they take no space when it is off */}
                      {poolOn &&
                        !p.is_default &&
                        (p.pool_exclude ? <span>Not in pool</span> : <span>Priority {p.priority ?? 0}</span>)}
                    </div>

                    {canManageModels ? (
                      <div className="mt-1 flex gap-2">
                        <Button
                          size="sm"
                          variant="outline"
                          className="flex-1"
                          disabled={p.is_default}
                          onClick={(e) => {
                            e.stopPropagation();
                            void activate(p.id, p.name);
                          }}
                        >
                          {p.is_default ? "Active" : "Set active"}
                        </Button>
                        <Button
                          size="icon"
                          variant="outline"
                          aria-label="Delete profile"
                          onClick={(e) => {
                            e.stopPropagation();
                            void remove(p);
                          }}
                        >
                          <Trash2Icon className="text-destructive" />
                        </Button>
                      </div>
                    ) : p.is_default ? (
                      <div className="mt-1 pl-6">
                        <Badge variant="outline" className="border-amber-400/50 text-amber-500">
                          Active default
                        </Badge>
                      </div>
                    ) : null}
                  </CardContent>
                </Card>
              );
            })}
            {profiles.length === 0 && (
              <div className="col-span-full rounded-lg border border-dashed p-10 text-center text-muted-foreground text-sm">
                {canManageModels
                  ? 'No model profiles yet. Click "New profile" to add one.'
                  : "No model profiles configured."}
              </div>
            )}
          </div>
        </TabsContent>

        <TabsContent value="retry" className="mt-4">
          <RetryPolicyPanel canManage={canManageModels} />
        </TabsContent>
      </Tabs>

      {canManageModels && (
        <ProfileSheet profile={editing} open={editOpen} onOpenChange={setEditOpen} onSaved={() => void load()} />
      )}
      <PoolSheet open={poolOpen} onOpenChange={setPoolOpen} pool={pool} onReload={loadPool} canManage={canManageModels} />
    </div>
  );
}
