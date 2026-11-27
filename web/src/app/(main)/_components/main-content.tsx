"use client";

import { type ReactNode, useEffect, useState } from "react";

import Link from "next/link";
import { usePathname } from "next/navigation";

import {
  Breadcrumb,
  BreadcrumbItem,
  BreadcrumbLink,
  BreadcrumbList,
  BreadcrumbPage,
  BreadcrumbSeparator,
} from "@/components/ui/breadcrumb";
import { Separator } from "@/components/ui/separator";
import { SidebarTrigger } from "@/components/ui/sidebar";
import { useCurrentUser } from "@/hooks/use-current-user";
import { api } from "@/lib/api";
import { cn } from "@/lib/utils";
import { findNavTrail, normalizeNavPath } from "@/navigation/sidebar/sidebar-items";

import { AccountSwitcher } from "./sidebar/account-switcher";
import { LayoutControls } from "./sidebar/layout-controls";
import { SearchDialog } from "./sidebar/search-dialog";
import { ThemeSwitcher } from "./sidebar/theme-switcher";
import { UpdateBadge } from "./update-badge";

// Task detail pages are left as-is: they bring their own header/Tabs and padding, so we don't layer the global header and padding on top here.
function isFullBleed(pathname: string) {
  return normalizeNavPath(pathname).startsWith("/function/tasks/");
}

function formatVersionLabel(version: string) {
  if (!version) return "";
  return /^\d/.test(version) ? `v${version}` : version;
}

export function MainContent({ children }: { children: ReactNode }) {
  const currentUser = useCurrentUser();
  const pathname = usePathname();
  const [version, setVersion] = useState("");

  useEffect(() => {
    api
      .health()
      .then((h) => setVersion((h.version ?? "").replace(/^v(?=\d)/, "")))
      .catch(() => setVersion(""));
  }, []);

  if (isFullBleed(pathname)) {
    return <>{children}</>;
  }

  const trail = findNavTrail(pathname);
  const versionLabel = formatVersionLabel(version);

  return (
    <>
      <header
        className={cn(
          "flex h-12 shrink-0 items-center gap-2 border-b transition-[width,height] ease-linear group-has-data-[collapsible=icon]/sidebar-wrapper:h-12",
          "[html[data-navbar-style=sticky]_&]:sticky [html[data-navbar-style=sticky]_&]:top-0 [html[data-navbar-style=sticky]_&]:z-50 [html[data-navbar-style=sticky]_&]:overflow-hidden [html[data-navbar-style=sticky]_&]:rounded-t-[inherit] [html[data-navbar-style=sticky]_&]:bg-background/85 [html[data-navbar-style=sticky]_&]:backdrop-blur-md",
        )}
      >
        <div className="flex w-full items-center justify-between gap-3 px-4 lg:px-6">
          <div className="flex min-w-0 items-center gap-1.5">
            <SidebarTrigger className="-ml-1 text-muted-foreground hover:text-foreground" />
            <Separator
              orientation="vertical"
              className="mx-1.5 data-[orientation=vertical]:h-4 data-[orientation=vertical]:self-center"
            />
            {trail.item && (
              <Breadcrumb className="min-w-0">
                <BreadcrumbList className="flex-nowrap">
                  {trail.group && (
                    <>
                      <BreadcrumbItem className="hidden md:inline-flex">
                        <span className="truncate text-muted-foreground">{trail.group}</span>
                      </BreadcrumbItem>
                      <BreadcrumbSeparator className="hidden md:inline-flex" />
                    </>
                  )}
                  {trail.detail ? (
                    <>
                      <BreadcrumbItem className="min-w-0">
                        <BreadcrumbLink asChild>
                          <Link prefetch={false} href={trail.item.url} className="truncate">
                            {trail.item.title}
                          </Link>
                        </BreadcrumbLink>
                      </BreadcrumbItem>
                      <BreadcrumbSeparator />
                      <BreadcrumbItem className="min-w-0">
                        <BreadcrumbPage className="truncate font-medium">{trail.detail}</BreadcrumbPage>
                      </BreadcrumbItem>
                    </>
                  ) : (
                    <BreadcrumbItem className="min-w-0">
                      <BreadcrumbPage className="truncate font-medium">{trail.item.title}</BreadcrumbPage>
                    </BreadcrumbItem>
                  )}
                </BreadcrumbList>
              </Breadcrumb>
            )}
          </div>
          <div className="flex shrink-0 items-center gap-1.5">
            <SearchDialog />
            {versionLabel && (
              <span className="hidden rounded-md border border-border/60 bg-muted/40 px-2 py-0.5 font-mono text-[11px] text-muted-foreground tabular-nums sm:inline-flex">
                {versionLabel}
              </span>
            )}
            <UpdateBadge />
            <ThemeSwitcher />
            <LayoutControls />
            <AccountSwitcher users={[currentUser]} />
          </div>
        </div>
      </header>
      <div className="min-h-0 min-w-0 flex-1 overflow-x-hidden p-4 has-data-[content-padding=false]:p-0 md:p-6 md:has-data-[content-padding=false]:p-0">
        {children}
      </div>
    </>
  );
}
