"use client";

import * as React from "react";

import Link from "next/link";

import { ArrowUpCircleIcon } from "lucide-react";

import { api } from "@/lib/api";

/**
 * The top-bar "new version available" hint: checked once on full-page load; if there's an update it lights up
 * next to the version number, and clicking it goes straight to the "Version & updates" card on the system settings page.
 *
 * The backend caches its GitHub query result for 30 minutes, so checking on every mount here is safe
 * — the unauthenticated GitHub API allows only 60 requests/hour/IP; without that cache, opening a few tabs
 * would burn through the quota, and then you couldn't check even when you actually wanted to update.
 *
 * Query failures are always silent: the top bar isn't the place for errors; the user sees the reason by clicking "Check for updates" on the settings page.
 */
export function UpdateBadge() {
  const [latest, setLatest] = React.useState("");

  React.useEffect(() => {
    let alive = true;
    api
      .checkUpdate()
      .then((r) => {
        // has_update already includes the "version is comparable" check, so dev builds won't light up this hint.
        if (alive && r.has_update && r.latest) setLatest(r.latest.replace(/^v(?=\d)/, ""));
      })
      .catch(() => {
        // Silent: neither being offline nor GitHub rate-limiting should pop an error in the top bar.
      });
    return () => {
      alive = false;
    };
  }, []);

  if (!latest) return null;

  return (
    <Link
      href="/system/settings"
      title={`Version ${latest} available. Open settings to update.`}
      className="inline-flex h-7 items-center gap-1.5 rounded-full bg-primary px-2.5 font-medium text-primary-foreground text-xs transition-opacity hover:opacity-90"
    >
      {/* Breathing dot: the top bar has many elements and plain text is easy to miss; the animation makes it instantly visible. */}
      <span className="relative flex size-1.5">
        <span className="absolute inline-flex size-full animate-ping rounded-full bg-primary-foreground opacity-75" />
        <span className="relative inline-flex size-1.5 rounded-full bg-primary-foreground" />
      </span>
      <ArrowUpCircleIcon className="size-3.5" />
      <span className="hidden sm:inline">Update v{latest}</span>
      <span className="sm:hidden">Update</span>
    </Link>
  );
}
