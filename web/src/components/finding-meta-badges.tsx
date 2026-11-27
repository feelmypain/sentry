"use client";

import { Badge } from "@/components/ui/badge";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { cn } from "@/lib/utils";

export function cvssToneClass(score: number): string {
  if (score >= 9.0) return "border-rose-600 bg-rose-600 text-white dark:bg-rose-600 dark:text-white";
  if (score >= 7.0) return "border-red-500/25 bg-red-500/15 text-red-600 dark:text-red-400";
  if (score >= 4.0) return "border-amber-500/25 bg-amber-500/15 text-amber-600 dark:text-amber-400";
  return "border-slate-500/25 bg-slate-500/15 text-slate-600 dark:text-slate-400";
}

export function confidenceToneClass(confidence: string): string {
  const normalized = confidence.trim().toLowerCase();
  if (normalized === "high") return "border-emerald-500/25 bg-emerald-500/15 text-emerald-600 dark:text-emerald-400";
  if (normalized === "medium") return "border-amber-500/25 bg-amber-500/15 text-amber-600 dark:text-amber-400";
  if (normalized === "low") return "border-slate-500/25 bg-slate-500/15 text-slate-600 dark:text-slate-400";
  return "border-border bg-muted text-muted-foreground";
}

export function formatConfidenceLabel(confidence: string): string {
  const trimmed = confidence.trim();
  if (!trimmed) return "";
  return `${trimmed[0].toUpperCase()}${trimmed.slice(1).toLowerCase()} confidence`;
}

export function CvssBadge({
  score,
  vector,
  className,
}: {
  score?: number | null;
  vector?: string;
  className?: string;
}) {
  if (score == null || !Number.isFinite(score) || score <= 0) return null;
  const badge = (
    <Badge variant="outline" className={cn("font-mono tabular-nums", cvssToneClass(score), className)}>
      CVSS {score.toFixed(1)}
    </Badge>
  );
  if (!vector?.trim()) return badge;
  return (
    <Tooltip>
      <TooltipTrigger asChild>{badge}</TooltipTrigger>
      <TooltipContent className="font-mono text-xs">{vector}</TooltipContent>
    </Tooltip>
  );
}

export function ConfidenceBadge({
  confidence,
  rationale,
  className,
}: {
  confidence?: string;
  rationale?: string;
  className?: string;
}) {
  if (!confidence?.trim()) return null;
  const badge = (
    <Badge variant="outline" className={cn(confidenceToneClass(confidence), className)}>
      {formatConfidenceLabel(confidence)}
    </Badge>
  );
  if (!rationale?.trim()) return badge;
  return (
    <Tooltip>
      <TooltipTrigger asChild>{badge}</TooltipTrigger>
      <TooltipContent className="max-w-xs text-xs">{rationale}</TooltipContent>
    </Tooltip>
  );
}
