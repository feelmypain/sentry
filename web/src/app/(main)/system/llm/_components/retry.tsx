"use client";

// Shared pieces for LLM retry configuration: the "attempts + interval" of each of the five retry layers.
//
// The five layers, innermost to outermost: connect (SDK) → empty response (SDK) → same-provider safe window → failover circuit breaker → intent re-run.
// The first three follow the endpoint, so each model profile can override the global default; the last two are process-level, with only one global copy.
//
// All inputs follow the same "leave blank = don't configure" semantics, consistent with the backend db.RetryRule:
//   attempts   blank/0 = use the built-in default | -1 = disable this layer | >0 = use this count
//   interval   blank/0 = use this layer's original exponential backoff | >0 = use this fixed interval in milliseconds

import * as React from "react";

import { Loader2Icon, SaveIcon } from "lucide-react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { api } from "@/lib/api";
import type { LLMRetryOverride, LLMRetryPolicy, LLMRetryRule } from "@/lib/types";

export const ZERO_RULE: LLMRetryRule = { attempts: 0, interval_ms: 0 };
export const ZERO_OVERRIDE: LLMRetryOverride = {
  connect: ZERO_RULE,
  empty: ZERO_RULE,
  stream: ZERO_RULE,
};
const ZERO_POLICY: LLMRetryPolicy = {
  ...ZERO_OVERRIDE,
  breaker: ZERO_RULE,
  intent: ZERO_RULE,
};

type LayerMeta = {
  title: string;
  /** Where this retry layer happens and who runs it */
  where: string;
  /** What kind of error reaches this layer — down to the status code, don't make people guess */
  trigger: string;
  /** Errors that look similar but do NOT go through this layer, so you don't fill it in, see no effect, and think it's a bug */
  skips?: string;
  desc: string;
  attemptsLabel: string;
  /** Default value when attempts is blank, used as a placeholder */
  defAttempts: number;
  /** Default strategy when interval is blank, used as a placeholder */
  defInterval: string;
  /** What filling in -1 for attempts means */
  offHint: string;
};

export const RETRY_LAYERS = {
  connect: {
    title: "Connect retry",
    where: "SDK · before HTTP 200",
    trigger: "Network failures (reset, timeout, DNS) and HTTP 408, 429, 500, 502, 503, or 504.",
    skips: "Deterministic errors (400, 401, 403, 404, 413, 422) fail immediately.",
    desc: "Retries the HTTP request until a 200 response starts streaming.",
    attemptsLabel: "Retry attempts",
    defAttempts: 3,
    defInterval: "0.5s → 1s → 2s backoff (max 8s)",
    offHint: "-1 disables retries",
  },
  empty: {
    title: "Empty response retry",
    where: "SDK · OpenAI format",
    trigger: "HTTP 200 with a normal stop reason and zero content blocks.",
    skips: "Responses truncated by max_tokens are not retried.",
    desc: "Resends the full prompt, so keep attempts low for long contexts.",
    attemptsLabel: "Retry attempts",
    defAttempts: 2,
    defInterval: "0.5s → 1s → 2s backoff (max 8s)",
    offHint: "-1 returns the empty response as-is",
  },
  stream: {
    title: "Pre-output stream retry",
    where: "Engine · before first token",
    trigger: "Mid-stream disconnect, provider overload, or in-stream 429/5xx before any token is emitted.",
    skips: "Quota exhaustion (402), context overflow (413), and 400/401/403/404/422 rejections.",
    desc: "Replays the request on the same profile because no output or tool call was delivered yet.",
    attemptsLabel: "Retry attempts",
    defAttempts: 2,
    defInterval: "0.5s → 1s backoff (max 4s)",
    offHint: "-1 escalates directly to intent re-run",
  },
  breaker: {
    title: "Failover circuit breaker",
    where: "Engine · global",
    trigger:
      "Trips after consecutive transient errors (429, 5xx, network). Trips immediately on 401, 402, 403, or 404.",
    skips: "Any successful call resets the consecutive failure counter.",
    desc: "Skips tripped profiles during cooldown. State persists across restarts.",
    attemptsLabel: "Failures to trip",
    defAttempts: 3,
    defInterval: "1m → 5m → 30m cooldown",
    offHint: "-1 disables tripping on transient errors",
  },
  intent: {
    title: "Intent re-run",
    where: "Engine · global",
    trigger: "Worker finishes with model_error after inner retries fail or a stream drops mid-output.",
    skips: "Quota switches handled by failover, or tasks that are paused or stopping.",
    desc: "Restarts the full worker intent from scratch, multiplying inner retry attempts.",
    attemptsLabel: "Rerun attempts",
    defAttempts: 2,
    defInterval: "3s fixed",
    offHint: "-1 marks the intent blocked immediately",
  },
} satisfies Record<string, LayerMeta>;

type LayerKey = keyof typeof RETRY_LAYERS;

/** Human-readable milliseconds, used only to echo next to the input so you don't count zeros. */
function humanMs(ms: number) {
  if (!Number.isFinite(ms) || ms <= 0) return "";
  if (ms < 1000) return `${ms}ms`;
  if (ms < 60_000) return `${Number((ms / 1000).toFixed(2))}s`;
  return `${Number((ms / 60_000).toFixed(2))}min`;
}

/** Controlled number input: empty string ↔ 0, intermediate states ("-", "1e") stay local as-is and don't bother the parent. */
function NumField({
  id,
  value,
  onChange,
  placeholder,
  min,
  disabled,
}: {
  id: string;
  value: number;
  onChange: (n: number) => void;
  placeholder: string;
  min: number;
  disabled?: boolean;
}) {
  const [text, setText] = React.useState(value === 0 ? "" : String(value));
  // Keep up when the parent swaps in a whole new set of values (policy loaded, profile switched); typing yourself won't reach here,
  // because then value already equals the parsed result of the local text.
  React.useEffect(() => {
    const incoming = value === 0 ? "" : String(value);
    setText((cur) => (Number(cur || 0) === value ? cur : incoming));
  }, [value]);
  return (
    <Input
      id={id}
      type="number"
      min={min}
      disabled={disabled}
      className="w-28 shrink-0"
      value={text}
      placeholder={placeholder}
      onChange={(e) => {
        setText(e.target.value);
        const n = Number(e.target.value);
        onChange(e.target.value.trim() === "" || !Number.isFinite(n) ? 0 : Math.trunc(n));
      }}
    />
  );
}

/** The two knobs for one retry layer. idPrefix keeps the label's htmlFor unique when it appears multiple times on the same page. */
export function RetryRuleFields({
  layer,
  idPrefix,
  value,
  onChange,
  compact,
  disabled,
}: {
  layer: LayerKey;
  idPrefix: string;
  value: LLMRetryRule;
  onChange: (r: LLMRetryRule) => void;
  /** true = the compact version in the config drawer: drop the expanded description and keep only the "what errors reach this layer" line */
  compact?: boolean;
  disabled?: boolean;
}) {
  const meta = RETRY_LAYERS[layer];
  const human = humanMs(value.interval_ms);
  return (
    <div className={compact ? "grid gap-2" : "grid gap-3 rounded-lg border p-3"}>
      <div className="grid gap-0.5">
        <div className="flex flex-wrap items-baseline gap-2">
          <Label className="text-sm">{meta.title}</Label>
          <span className="text-muted-foreground text-xs">{meta.where}</span>
        </div>
        {/* Which errors reach this layer, down to the status code — if you set the knobs but see no effect, the error probably doesn't land in this layer at all. */}
        <p className="text-muted-foreground text-xs">
          <span className="font-medium text-foreground">Triggers</span>: {meta.trigger}
        </p>
        {!compact && meta.skips && (
          <p className="text-muted-foreground text-xs">
            <span className="font-medium text-foreground">Skipped</span>: {meta.skips}
          </p>
        )}
        {!compact && <p className="text-muted-foreground text-xs">{meta.desc}</p>}
      </div>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
        <div className="flex items-center gap-2">
          <Label htmlFor={`${idPrefix}-${layer}-n`} className="text-muted-foreground text-xs">
            {meta.attemptsLabel}
          </Label>
          <NumField
            id={`${idPrefix}-${layer}-n`}
            min={-1}
            disabled={disabled}
            value={value.attempts}
            placeholder={`Default ${meta.defAttempts}`}
            onChange={(n) => onChange({ ...value, attempts: n })}
          />
        </div>
        <div className="flex items-center gap-2">
          <Label htmlFor={`${idPrefix}-${layer}-ms`} className="text-muted-foreground text-xs">
            Interval ms
          </Label>
          <NumField
            id={`${idPrefix}-${layer}-ms`}
            min={0}
            disabled={disabled}
            value={value.interval_ms}
            placeholder="Default backoff"
            onChange={(n) => onChange({ ...value, interval_ms: n })}
          />
          <span className="text-muted-foreground text-xs">{human ? `Fixed ${human}` : meta.defInterval}</span>
        </div>
      </div>
      {!compact && <p className="text-muted-foreground text-xs">Blank uses the default; {meta.offHint}.</p>}
    </div>
  );
}

/** The three overrides in the model config drawer (the three layers that follow the endpoint). */
export function ProfileRetryFields({
  value,
  onChange,
}: {
  value: LLMRetryOverride;
  onChange: (o: LLMRetryOverride) => void;
}) {
  return (
    <div className="grid gap-3 rounded-lg border p-3">
      <div className="grid gap-0.5">
        <Label className="text-sm">Retry overrides</Label>
        <p className="text-muted-foreground text-xs">
          Overrides the global retry defaults for this profile. Leave blank to inherit global settings, set attempts to
          -1 to disable a layer, or set a fixed interval in milliseconds.
        </p>
      </div>
      {(["connect", "empty", "stream"] as const).map((k) => (
        <div key={k} className="border-t pt-3 first:border-t-0 first:pt-0">
          <RetryRuleFields
            compact
            layer={k}
            idPrefix="pf"
            value={value[k]}
            onChange={(r) => onChange({ ...value, [k]: r })}
          />
        </div>
      ))}
    </div>
  );
}

/** The "Retries & backoff" tab: the global defaults for all five layers. */
export function RetryPolicyPanel({ canManage = true }: { canManage?: boolean }) {
  const [policy, setPolicy] = React.useState<LLMRetryPolicy>(ZERO_POLICY);
  const [loading, setLoading] = React.useState(true);
  const [saving, setSaving] = React.useState(false);

  const load = React.useCallback(async () => {
    setLoading(true);
    try {
      const p = await api.llmRetryPolicy();
      setPolicy({ ...ZERO_POLICY, ...p });
    } catch (e) {
      toast.error(`Failed to load retry policy: ${(e as Error).message}`);
    } finally {
      setLoading(false);
    }
  }, []);

  React.useEffect(() => {
    void load();
  }, [load]);

  async function save() {
    if (!canManage || saving) return;
    setSaving(true);
    try {
      const saved = await api.saveLLMRetryPolicy(policy);
      setPolicy({ ...ZERO_POLICY, ...saved });
      toast.success("Retry policy saved for new calls");
    } catch (e) {
      toast.error(`Save failed: ${(e as Error).message}`);
    } finally {
      setSaving(false);
    }
  }

  const set = (k: LayerKey) => (r: LLMRetryRule) => setPolicy((p) => ({ ...p, [k]: r }));

  if (loading) {
    return (
      <div className="flex items-center gap-2 rounded-lg border border-dashed p-10 text-muted-foreground text-sm">
        <Loader2Icon className="size-4 animate-spin" /> Loading retry policy…
      </div>
    );
  }

  return (
    <div className="grid gap-4">
      <div className="rounded-lg border bg-muted/30 p-3 text-muted-foreground text-xs leading-relaxed">
        Failed calls escalate from innermost to outermost layer:{" "}
        <span className="text-foreground">
          connect → empty response → pre-output stream → failover breaker → intent re-run
        </span>
        . Outer retries multiply inner attempts. Leave fields blank to use built-in defaults; the first three layers can
        be overridden per model profile.
      </div>

      <div className="grid gap-3 md:grid-cols-2 xl:grid-cols-3">
        {(Object.keys(RETRY_LAYERS) as LayerKey[]).map((k) => (
          <RetryRuleFields key={k} layer={k} idPrefix="gl" disabled={!canManage} value={policy[k]} onChange={set(k)} />
        ))}
      </div>

      {canManage && (
        <div className="flex gap-2">
          <Button onClick={() => void save()} disabled={saving}>
            {saving ? <Loader2Icon className="animate-spin" /> : <SaveIcon />}
            Save
          </Button>
          <Button variant="outline" onClick={() => setPolicy(ZERO_POLICY)} disabled={saving}>
            Reset all to default
          </Button>
        </div>
      )}
    </div>
  );
}
