"use client";

import * as React from "react";

import {
  CheckCircle2Icon,
  DownloadIcon,
  ExternalLinkIcon,
  RefreshCwIcon,
  RotateCcwIcon,
  TriangleAlertIcon,
} from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Progress } from "@/components/ui/progress";
import { Separator } from "@/components/ui/separator";
import { api, sseUrl } from "@/lib/api";
import type { UpdateCheck, UpdateProgress } from "@/lib/types";

/** Maximum time to wait for the new version to come online. One upgrade goes through three
 *  process starts (stage → swap → new version); each is a matter of seconds, so three minutes
 *  comfortably covers slow disks and Docker container rebuilds. */
const RESTART_TIMEOUT_MS = 180_000;

function humanSize(n?: number): string {
  if (!n || n <= 0) return "";
  const units = ["B", "KB", "MB", "GB"];
  let v = n;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v.toFixed(i === 0 ? 0 : 1)} ${units[i]}`;
}

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));

const DEFAULT_UPDATE_REPO = "feelmypain/sentry";

export function UpdateCard({
  canManage = true,
  isOwner = false,
  initialRepo = DEFAULT_UPDATE_REPO,
  onRepoChange,
}: {
  canManage?: boolean;
  isOwner?: boolean;
  initialRepo?: string;
  onRepoChange?: (repo: string) => void;
}) {
  const [info, setInfo] = React.useState<UpdateCheck | null>(null);
  const [checking, setChecking] = React.useState(true);
  const [progress, setProgress] = React.useState<UpdateProgress | null>(null);
  // Kept separate from progress: once staging finishes the process is gone and the SSE stream drops, so we switch to polling /api/health here.
  const [restarting, setRestarting] = React.useState(false);
  const [busy, setBusy] = React.useState(false);
  const [repoInput, setRepoInput] = React.useState(initialRepo);
  const [savingRepo, setSavingRepo] = React.useState(false);

  React.useEffect(() => {
    setRepoInput(initialRepo);
  }, [initialRepo]);

  // quiet also decides whether to bypass the backend cache: the automatic check on page load uses the cache (the top bar just checked),
  // while a manual click on "Check for updates" forces a fresh fetch, otherwise a just-released version would only show up after the cache expires.
  const check = React.useCallback((quiet = false) => {
    setChecking(true);
    api
      .checkUpdate(!quiet)
      .then((r) => {
        setInfo(r);
        if (r.repo) setRepoInput(r.repo);
        if (!quiet) {
          if (r.error) toast.error("Update check failed: " + r.error);
          else if (r.has_update) toast.success(`New version found: ${r.latest}`);
          else if (r.comparable) toast.success("Already on the latest version");
        }
      })
      .catch((e) => {
        if (!quiet) toast.error("Update check failed: " + (e as Error).message);
      })
      .finally(() => setChecking(false));
  }, []);

  React.useEffect(() => {
    if (!isOwner) {
      setChecking(false);
      return;
    }
    check(true);
  }, [check, isOwner]);

  const defaultRepo = info?.default_repo ?? DEFAULT_UPDATE_REPO;
  const activeRepo = info?.repo ?? initialRepo ?? DEFAULT_UPDATE_REPO;

  const saveRepo = (value: string) => {
    if (!isOwner) return;
    setSavingRepo(true);
    void api
      .setSettings({ update_repo: value.trim() })
      .then((s) => {
        const next = s.update_repo && s.update_repo.trim() !== "" ? s.update_repo.trim() : defaultRepo;
        setRepoInput(next);
        onRepoChange?.(next);
        toast.success(`Update repository set to github.com/${next}`);
        check(false);
      })
      .catch((e) => toast.error(`Save failed: ${(e as Error).message}`))
      .finally(() => setSavingRepo(false));
  };

  // Poll /api/health until the version number changes.
  //
  // The criterion must be "version changed", not "reachable again": during the swap the old version briefly comes back up once
  // (that run only swaps sentry.new into place and then exits immediately), so checking connectivity alone would falsely report success.
  const waitForNewVersion = React.useCallback(async (fromVersion: string) => {
    setRestarting(true);
    const deadline = Date.now() + RESTART_TIMEOUT_MS;
    while (Date.now() < deadline) {
      await sleep(2000);
      try {
        const r = await fetch("/api/health", { cache: "no-store" });
        if (r.ok) {
          const j = (await r.json()) as { version?: string };
          if (j.version && j.version !== fromVersion) {
            toast.success(`Updated to ${j.version}, reloading the page`);
            await sleep(800);
            window.location.reload();
            return;
          }
        }
      } catch {
        // Being unreachable during the restart window is expected; keep polling.
      }
    }
    setRestarting(false);
    toast.error(
      "Timed out waiting for the service to restart. Check the backend logs, or confirm sentry was started via start.sh / start.bat.",
    );
  }, []);

  // Subscribe to update progress. SSE does not go through Next's /api rewrite (that layer buffers and events can't be pushed through).
  const openStream = React.useCallback(
    (fromVersion: string) => {
      const es = new EventSource(sseUrl("/api/update/stream"));
      es.onmessage = (ev) => {
        let p: UpdateProgress;
        try {
          p = JSON.parse(ev.data) as UpdateProgress;
        } catch {
          return;
        }
        setProgress(p);
        if (p.phase === "failed") {
          es.close();
          setBusy(false);
          toast.error(`Update failed: ${p.error ? p.error : p.message}`);
          return;
        }
        if (p.phase === "staged") {
          es.close();
          void waitForNewVersion(fromVersion);
        }
      };
      es.onerror = () => {
        // When the process exits the SSE connection necessarily drops. If we've already entered the restart wait, this is normal,
        // so leave it to the /api/health poll to keep deciding.
        es.close();
      };
      return es;
    },
    [waitForNewVersion],
  );

  const doUpdate = () => {
    if (!canManage || !info) return;
    const from = info.current;
    const ok = window.confirm(
      `Update to ${info.latest}?\n\n` +
        "Applying an update restarts Sentry and interrupts active tasks.\n" +
        (info.mode === "docker"
          ? "\nIn Docker, this replaces only the Sentry binary, not the container toolchains. Rebuild or pull the container image to upgrade bundled dependencies."
          : ""),
    );
    if (!ok) return;

    setBusy(true);
    setProgress({ phase: "downloading", percent: 0, message: "Preparing…" });
    const es = openStream(from);
    void api.applyUpdate().catch((e) => {
      es.close();
      setBusy(false);
      setProgress(null);
      toast.error(`Failed to start update: ${(e as Error).message}`);
    });
  };

  const doRollback = () => {
    if (!canManage || !info) return;
    if (
      !window.confirm(
        "Roll back to the previous release?\n\nSentry will restart and interrupt active tasks. Database schema migrations are not reversed.",
      )
    )
      return;
    const from = info.current;
    setBusy(true);
    void api
      .rollbackUpdate()
      .then(() => {
        toast.success("Switched to the previous version, restarting…");
        void waitForNewVersion(from);
      })
      .catch((e) => {
        setBusy(false);
        toast.error(`Rollback failed: ${(e as Error).message}`);
      });
  };

  const phase = progress?.phase;
  const showProgress = busy || restarting;
  // Only the download phase yields a real percentage (computed from Content-Length). Verify/extract/wait-for-restart are
  // phases of unknown duration, so the bar fills up with a pulse animation to signal "busy, but can't say how much longer".
  const downloading = !restarting && phase === "downloading";
  const pct = downloading ? Math.max(progress?.percent ?? 0, 0) : 100;

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2 text-base">
          <DownloadIcon className="size-4" />
          Release updates
        </CardTitle>
        <CardDescription>
          Check GitHub for new Sentry releases. Applying an update restarts Sentry and interrupts active tasks.
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        <div className="flex flex-col gap-2">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <Label htmlFor="update-repo" className="text-sm">
              GitHub update repository
            </Label>
            <a
              href={`https://github.com/${activeRepo}/releases`}
              target="_blank"
              rel="noreferrer"
              className="inline-flex items-center gap-1 font-mono text-muted-foreground text-xs underline-offset-4 hover:text-foreground hover:underline"
            >
              github.com/{activeRepo}
              <ExternalLinkIcon className="size-3" />
            </a>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Input
              id="update-repo"
              autoComplete="off"
              className="min-w-0 flex-1 font-mono text-sm"
              placeholder={defaultRepo}
              value={repoInput}
              disabled={!isOwner || savingRepo || busy || restarting}
              onChange={(e) => setRepoInput(e.target.value)}
            />
            {isOwner && (
              <>
                <Button
                  type="button"
                  size="sm"
                  onClick={() => saveRepo(repoInput)}
                  disabled={savingRepo || busy || restarting}
                >
                  {savingRepo ? "Saving…" : "Save"}
                </Button>
                {activeRepo !== defaultRepo && (
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    onClick={() => saveRepo("")}
                    disabled={savingRepo || busy || restarting}
                  >
                    Reset
                  </Button>
                )}
              </>
            )}
          </div>
          <p className="text-muted-foreground text-xs">
            Accepts <span className="font-mono">owner/repo</span> or a{" "}
            <span className="font-mono">https://github.com/owner/repo</span> URL. Releases and{" "}
            <span className="font-mono">SHA256SUMS</span> are fetched from GitHub (default:{" "}
            <span className="font-mono">{defaultRepo}</span>).
          </p>
        </div>

        <Separator />

        <div className="flex flex-wrap items-center gap-2 text-sm">
          <span className="text-muted-foreground">Current version</span>
          <Badge variant="secondary" className="font-mono">
            {info?.current ?? "…"}
          </Badge>
          {info && (
            <>
              <Badge variant="outline" className="font-mono">
                {info.os}/{info.arch}
              </Badge>
              <Badge variant="outline">{info.mode === "docker" ? "Docker" : "Standalone"}</Badge>
            </>
          )}
          {info?.latest && (
            <>
              <span className="text-muted-foreground">Latest version</span>
              <Badge variant={info.has_update ? "default" : "secondary"} className="font-mono">
                {info.latest}
              </Badge>
            </>
          )}
          {info?.html_url && (
            <a
              href={info.html_url}
              target="_blank"
              rel="noreferrer"
              className="inline-flex items-center gap-1 text-muted-foreground text-xs underline-offset-4 hover:underline"
            >
              Changelog <ExternalLinkIcon className="size-3" />
            </a>
          )}
        </div>

        {info?.boot_notice && (
          <p className="flex items-start gap-2 rounded-md border border-amber-500/40 bg-amber-500/10 p-2 text-amber-700 text-xs dark:text-amber-400">
            <TriangleAlertIcon className="mt-0.5 size-3.5 shrink-0" />
            {info.boot_notice}
          </p>
        )}

        {info?.error && (
          <p className="flex items-start gap-2 rounded-md border border-destructive/40 bg-destructive/10 p-2 text-destructive text-xs">
            <TriangleAlertIcon className="mt-0.5 size-3.5 shrink-0" />
            Unable to reach GitHub: {info.error}. Configure a global proxy under General and retry.
          </p>
        )}

        {info && !info.comparable && info.reason && <p className="text-muted-foreground text-xs">{info.reason}</p>}

        {info?.has_update && info.asset_available === false && (
          <p className="flex items-start gap-2 rounded-md border border-destructive/40 bg-destructive/10 p-2 text-destructive text-xs">
            <TriangleAlertIcon className="mt-0.5 size-3.5 shrink-0" />
            {info.latest} has no release archive for {info.os}/{info.arch} (missing {info.asset}).
          </p>
        )}

        {info?.has_update && info.asset_available !== false && (
          <p className="text-muted-foreground text-xs">
            Downloads <span className="font-mono">{info.asset}</span>
            {info.size ? ` (${humanSize(info.size)})` : ""}, verifies SHA-256, and smoke-tests before swapping. Keeps
            the current binary if any check fails.
          </p>
        )}

        {info && !info.has_update && info.comparable && !info.error && (
          <p className="flex items-center gap-2 text-muted-foreground text-xs">
            <CheckCircle2Icon className="size-3.5 text-emerald-600" />
            Already on the latest release.
          </p>
        )}

        {info?.mode === "docker" && info.has_update && (
          <p className="text-muted-foreground text-xs">
            In-container updates replace only the Sentry binary, not bundled toolchains, and reset when the container is
            recreated. Run <span className="font-mono">docker compose up -d --build sentry</span> (or{" "}
            <span className="font-mono">docker compose pull sentry &amp;&amp; docker compose up -d sentry</span> when
            using a registry image) to upgrade the full image.
          </p>
        )}

        {showProgress && (
          <div className="space-y-1.5">
            <Progress value={pct} className={downloading ? undefined : "animate-pulse"} />
            <p className="text-muted-foreground text-xs">
              {restarting ? "Restarting with the new release; the page will reload automatically…" : progress?.message}
            </p>
          </div>
        )}

        <div className="flex flex-wrap gap-2">
          {isOwner && (
            <Button variant="outline" size="sm" onClick={() => check(false)} disabled={checking || busy || restarting}>
              <RefreshCwIcon className={checking ? "size-4 animate-spin" : "size-4"} />
              Check for updates
            </Button>
          )}
          {canManage && isOwner && (
            <>
              <Button
                size="sm"
                onClick={doUpdate}
                disabled={busy || restarting || !info?.has_update || info?.asset_available === false}
              >
                <DownloadIcon className="size-4" />
                {info?.has_update ? `Update to ${info.latest}` : "Update now"}
              </Button>
              {info?.has_backup && (
                <Button variant="ghost" size="sm" onClick={doRollback} disabled={busy || restarting}>
                  <RotateCcwIcon className="size-4" />
                  Roll back
                </Button>
              )}
            </>
          )}
        </div>

        <p className="text-muted-foreground text-xs">
          Automatic restarts require running Sentry via <span className="font-mono">start.sh</span> (or{" "}
          <span className="font-mono">start.bat</span> on Windows). Direct binary launches must be restarted manually.
        </p>
      </CardContent>
    </Card>
  );
}
