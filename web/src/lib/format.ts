function toDate(value?: string | number | Date | null): Date | null {
  if (value == null || value === "") return null;
  if (value instanceof Date) return Number.isNaN(value.getTime()) ? null : value;
  if (typeof value === "number") {
    if (!Number.isFinite(value) || value <= 0) return null;
    // Treat numbers below 1e12 as Unix seconds, and >= 1e12 as Unix milliseconds.
    const ms = Math.abs(value) < 1e12 ? value * 1000 : value;
    const d = new Date(ms);
    return Number.isNaN(d.getTime()) ? null : d;
  }
  const d = new Date(value);
  return Number.isNaN(d.getTime()) ? null : d;
}

export function fmtDateTime(iso?: string | number | Date | null): string {
  const d = toDate(iso);
  if (!d) return "—";
  return d.toLocaleString(undefined, {
    year: "numeric",
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  });
}

export function fmtShortDateTime(iso?: string | number | Date | null): string {
  const d = toDate(iso);
  if (!d) return "—";
  return d.toLocaleString(undefined, {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  });
}

export function fmtTime(iso?: string | number | Date | null): string {
  const d = toDate(iso);
  if (!d) return "—";
  return d.toLocaleTimeString(undefined, {
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  });
}

export function fmtRelTime(iso?: string | number | Date | null): string {
  const d = toDate(iso);
  if (!d) return "—";
  const diffSec = Math.floor((Date.now() - d.getTime()) / 1000);
  if (diffSec < -60) {
    const abs = Math.abs(diffSec);
    if (abs < 3600) return `in ${Math.floor(abs / 60)}m`;
    if (abs < 86400) return `in ${Math.floor(abs / 3600)}h`;
    return `in ${Math.floor(abs / 86400)}d`;
  }
  if (diffSec < 5) return "just now";
  if (diffSec < 60) return `${diffSec}s ago`;
  const m = Math.floor(diffSec / 60);
  if (m < 60) return `${m}m ago`;
  const h = Math.floor(m / 60);
  if (h < 24) return `${h}h ago`;
  return `${Math.floor(h / 24)}d ago`;
}

export function fmtTokens(n: number): string {
  if (!Number.isFinite(n)) return "0";
  const sign = n < 0 ? "-" : "";
  const abs = Math.abs(n);
  if (abs >= 1_000_000) {
    const formatted = (abs / 1_000_000).toFixed(abs >= 10_000_000 ? 0 : 1).replace(/\.0$/, "");
    return `${sign}${formatted}M`;
  }
  if (abs >= 1_000) {
    const formatted = (abs / 1_000).toFixed(abs >= 10_000 ? 0 : 1).replace(/\.0$/, "");
    return `${sign}${formatted}k`;
  }
  return String(n);
}

const KB = 1024;
const MB = KB * 1024;
const GB = MB * 1024;

export function fmtBytes(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return "0 B";
  if (n >= GB) return `${(n / GB).toFixed(1)} GB`;
  if (n >= MB) return `${(n / MB).toFixed(1)} MB`;
  if (n >= KB) return `${(n / KB).toFixed(1)} KB`;
  return `${Math.round(n)} B`;
}

export function fmtUsd(usd?: number | null): string {
  if (usd == null || !Number.isFinite(usd) || usd <= 0) return "—";
  if (usd < 0.0001) return "<$0.0001";
  if (usd < 0.1) return `$${usd.toFixed(4)}`;
  return `$${usd.toFixed(2)}`;
}

export function cacheHitPercent(rate?: number | null, cacheRead?: number, inputTokens?: number): number | null {
  if (rate != null && Number.isFinite(rate) && rate >= 0) {
    let pct = rate;
    if (rate <= 1) {
      if (
        cacheRead != null &&
        inputTokens != null &&
        inputTokens > 0 &&
        Math.abs(rate / 100 - cacheRead / inputTokens) < Math.abs(rate - cacheRead / inputTokens)
      ) {
        pct = rate;
      } else {
        pct = rate * 100;
      }
    }
    return Math.min(100, Math.round(pct));
  }
  if (cacheRead != null && inputTokens != null && inputTokens > 0) {
    return Math.min(100, Math.round((cacheRead / inputTokens) * 100));
  }
  return null;
}

export function fmtCacheHitRate(rate?: number | null, cacheRead?: number, inputTokens?: number): string {
  const pct = cacheHitPercent(rate, cacheRead, inputTokens);
  return pct == null ? "—" : `${pct}%`;
}
