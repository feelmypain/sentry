"use client";

import * as React from "react";

import Link from "next/link";

import {
  ActivityIcon,
  FolderOpenIcon,
  HardDriveIcon,
  Loader2Icon,
  LockIcon,
  LogOutIcon,
  PencilIcon,
  PowerIcon,
  RefreshCwIcon,
  ScrollTextIcon,
  SearchIcon,
  ShieldCheckIcon,
  TargetIcon,
  Trash2Icon,
  UserCheckIcon,
  UserPlusIcon,
  UsersIcon,
} from "lucide-react";
import { toast } from "sonner";

import { PageHeader } from "@/components/page-header";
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
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Spinner } from "@/components/ui/spinner";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from "@/components/ui/tooltip";
import { useCurrentUserProfile } from "@/hooks/use-current-user";
import { api } from "@/lib/api";
import { auth } from "@/lib/auth";
import { fmtBytes, fmtDateTime, fmtRelTime, fmtTokens } from "@/lib/format";
import type { AdminUser, LLMProfile } from "@/lib/types";
import { cn } from "@/lib/utils";

import { AdminAuditPanel } from "./_components/admin-audit-panel";
import { ALL_PERMISSIONS, formatWorkspacePath, PERMISSION_LABELS } from "./_components/permissions";
import { UserActivitySheet } from "./_components/user-activity-sheet";
import { UserEditorSheet } from "./_components/user-editor-sheet";

export default function UsersAdminPage() {
  const { user: currentUser, loaded: userLoaded, refresh: refreshSelf } = useCurrentUserProfile();
  const canManageUsers = auth.hasPermission("users:manage", currentUser);

  const [users, setUsers] = React.useState<AdminUser[]>([]);
  const [profiles, setProfiles] = React.useState<LLMProfile[]>([]);
  const [loading, setLoading] = React.useState(true);
  const [error, setError] = React.useState("");

  const [query, setQuery] = React.useState("");
  const [roleFilter, setRoleFilter] = React.useState<"all" | "owner" | "user">("all");
  const [statusFilter, setStatusFilter] = React.useState<"all" | "active" | "disabled">("all");

  const [editorOpen, setEditorOpen] = React.useState(false);
  const [editorMode, setEditorMode] = React.useState<"create" | "edit">("create");
  const [editingUser, setEditingUser] = React.useState<AdminUser | null>(null);

  const [activityUsername, setActivityUsername] = React.useState<string | null>(null);
  const [togglingUser, setTogglingUser] = React.useState<string | null>(null);
  const [revokeTarget, setRevokeTarget] = React.useState<AdminUser | null>(null);
  const [revoking, setRevoking] = React.useState(false);
  const [auditRefreshKey, setAuditRefreshKey] = React.useState(0);

  const [deleteTarget, setDeleteTarget] = React.useState<AdminUser | null>(null);
  const [deleteWorkspace, setDeleteWorkspace] = React.useState(false);
  const [deleteTasks, setDeleteTasks] = React.useState(false);
  const [deleting, setDeleting] = React.useState(false);

  const load = React.useCallback(async () => {
    setLoading(true);
    setError("");
    try {
      const [usersRes, profilesRes] = await Promise.allSettled([api.adminListUsers(), api.llmProfiles()]);
      if (usersRes.status === "fulfilled") {
        setUsers(usersRes.value);
      } else {
        throw usersRes.reason;
      }
      if (profilesRes.status === "fulfilled") {
        setProfiles(profilesRes.value);
      }
    } catch (err) {
      setError((err as Error).message || "Failed to load users");
    } finally {
      setLoading(false);
    }
  }, []);

  React.useEffect(() => {
    if (!userLoaded) return;
    if (!canManageUsers) {
      setLoading(false);
      return;
    }
    void load();
  }, [userLoaded, canManageUsers, load]);

  const profileNameById = React.useMemo(() => {
    const map = new Map<number, string>();
    for (const p of profiles) {
      const numericId = Number(p.id);
      if (Number.isFinite(numericId)) map.set(numericId, p.name);
    }
    return map;
  }, [profiles]);

  const ownerCount = React.useMemo(() => users.filter((u) => u.role === "owner").length, [users]);
  const enabledOwnerCount = React.useMemo(
    () => users.filter((u) => u.role === "owner" && u.enabled).length,
    [users],
  );

  const metrics = React.useMemo(() => {
    let active = 0;
    let runningTasks = 0;
    let pausedTasks = 0;
    let totalTasks = 0;
    let totalBytes = 0;
    let totalFiles = 0;
    for (const u of users) {
      if (u.enabled) active += 1;
      runningTasks += u.tasks_running;
      pausedTasks += u.tasks_paused;
      totalTasks += u.tasks_total;
      totalBytes += u.workspace_bytes;
      totalFiles += u.workspace_files;
    }
    return {
      total: users.length,
      active,
      disabled: users.length - active,
      runningTasks,
      pausedTasks,
      totalTasks,
      totalBytes,
      totalFiles,
    };
  }, [users]);

  const filteredUsers = React.useMemo(() => {
    const q = query.trim().toLowerCase();
    return users.filter((u) => {
      if (roleFilter !== "all" && u.role !== roleFilter) return false;
      if (statusFilter === "active" && !u.enabled) return false;
      if (statusFilter === "disabled" && u.enabled) return false;
      if (!q) return true;
      return (
        u.username.toLowerCase().includes(q) ||
        u.notes.toLowerCase().includes(q) ||
        u.workspace_path.toLowerCase().includes(q)
      );
    });
  }, [users, query, roleFilter, statusFilter]);

  const activityUser = React.useMemo(
    () => (activityUsername ? (users.find((u) => u.username === activityUsername) ?? null) : null),
    [users, activityUsername],
  );

  const openCreate = () => {
    setEditorMode("create");
    setEditingUser(null);
    setEditorOpen(true);
  };

  const openEdit = (target: AdminUser) => {
    setEditorMode("edit");
    setEditingUser(target);
    setEditorOpen(true);
  };

  const openDelete = (target: AdminUser) => {
    setDeleteTarget(target);
    setDeleteWorkspace(false);
    setDeleteTasks(false);
  };

  const handleToggleEnabled = async (target: AdminUser) => {
    if (togglingUser) return;
    setTogglingUser(target.username);
    try {
      const updated = await api.adminUpdateUser(target.username, { enabled: !target.enabled });
      setUsers((prev) => prev.map((u) => (u.username === updated.username ? updated : u)));
      setAuditRefreshKey((k) => k + 1);
      toast.success(updated.enabled ? `Enabled "${updated.username}"` : `Disabled "${updated.username}"`);
    } catch (err) {
      toast.error(`Status change failed: ${(err as Error).message}`);
    } finally {
      setTogglingUser(null);
    }
  };

  const handleConfirmRevoke = async () => {
    if (!revokeTarget || revoking) return;
    setRevoking(true);
    try {
      await api.adminRevokeUserSessions(revokeTarget.username);
      toast.success(`Revoked active sessions for "${revokeTarget.username}"`);
      setRevokeTarget(null);
      setAuditRefreshKey((k) => k + 1);
    } catch (err) {
      toast.error(`Revoke failed: ${(err as Error).message}`);
    } finally {
      setRevoking(false);
    }
  };

  const handleConfirmDelete = async () => {
    if (!deleteTarget || deleting) return;
    setDeleting(true);
    try {
      const targetName = deleteTarget.username;
      await api.adminDeleteUser(targetName, {
        deleteWorkspace: deleteTarget.role === "owner" ? false : deleteWorkspace,
        deleteTasks,
      });
      toast.success(`Deleted account "${targetName}"`);
      if (activityUsername === targetName) setActivityUsername(null);
      setDeleteTarget(null);
      setAuditRefreshKey((k) => k + 1);
      await load();
    } catch (err) {
      toast.error(`Delete failed: ${(err as Error).message}`);
    } finally {
      setDeleting(false);
    }
  };

  const handleSaved = async (saved: AdminUser) => {
    setAuditRefreshKey((k) => k + 1);
    await load();
    if (saved.username === currentUser.username) {
      await refreshSelf();
    }
  };

  const handleActivityMutated = React.useCallback(async () => {
    setAuditRefreshKey((k) => k + 1);
    await load();
  }, [load]);

  if (!userLoaded) {
    return (
      <div className="flex flex-1 items-center justify-center py-20 text-muted-foreground text-sm">
        <Spinner />
      </div>
    );
  }

  if (!canManageUsers) {
    return (
      <div className="flex flex-1 flex-col gap-6">
        <PageHeader
          title="Users & access"
          description="Manage accounts, permissions, isolated workspaces, and user activity."
        />
        <Card className="max-w-xl border-border/70">
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <LockIcon className="size-4 text-muted-foreground" />
              Access restricted
            </CardTitle>
            <CardDescription>
              Your account does not include the <span className="font-mono">users:manage</span> permission. Ask an
              owner to grant access if you need to manage accounts.
            </CardDescription>
          </CardHeader>
          <CardContent>
            <Button asChild variant="outline" size="sm">
              <Link prefetch={false} href="/dashboard">
                Back to overview
              </Link>
            </Button>
          </CardContent>
        </Card>
      </div>
    );
  }

  return (
    <TooltipProvider>
      <div className="flex flex-1 flex-col gap-6 pb-6">
        <PageHeader
          title="Users & access"
          description="Manage accounts, permissions, isolated workspaces, and user activity."
          actions={
            <>
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={loading}
                onClick={() => {
                  void load();
                }}
              >
                <RefreshCwIcon className={loading ? "animate-spin" : ""} />
                Refresh
              </Button>
              <Button type="button" size="sm" onClick={openCreate}>
                <UserPlusIcon />
                New user
              </Button>
            </>
          }
        />

        <Tabs defaultValue="accounts" className="flex flex-col gap-5">
          <TabsList className="w-fit">
            <TabsTrigger value="accounts" className="gap-1.5">
              <UsersIcon className="size-3.5" />
              Accounts
            </TabsTrigger>
            <TabsTrigger value="audit" className="gap-1.5">
              <ScrollTextIcon className="size-3.5" />
              Audit log
            </TabsTrigger>
          </TabsList>

          <TabsContent value="accounts" className="mt-0 flex flex-col gap-5">
            {/* KPI cards */}
            <div className="grid grid-cols-2 gap-4 lg:grid-cols-4">
          <Card className="gap-2 border-border/70 py-4">
            <CardHeader className="px-4 pb-0">
              <div className="flex items-center justify-between gap-2 font-medium text-muted-foreground text-xs uppercase tracking-wide">
                <span>Accounts</span>
                <UsersIcon className="size-3.5 shrink-0" />
              </div>
              <div className="pt-1 font-semibold text-2xl tabular-nums tracking-tight">{metrics.total}</div>
            </CardHeader>
            <CardContent className="px-4 pt-0 text-muted-foreground text-xs tabular-nums">
              {ownerCount} {ownerCount === 1 ? "owner" : "owners"} · {metrics.total - ownerCount}{" "}
              {metrics.total - ownerCount === 1 ? "user" : "users"}
            </CardContent>
          </Card>

          <Card className="gap-2 border-border/70 py-4">
            <CardHeader className="px-4 pb-0">
              <div className="flex items-center justify-between gap-2 font-medium text-muted-foreground text-xs uppercase tracking-wide">
                <span>Active</span>
                <UserCheckIcon className="size-3.5 shrink-0" />
              </div>
              <div className="pt-1 font-semibold text-2xl tabular-nums tracking-tight">{metrics.active}</div>
            </CardHeader>
            <CardContent className="px-4 pt-0 text-muted-foreground text-xs tabular-nums">
              {metrics.disabled === 0 ? "All accounts enabled" : `${metrics.disabled} disabled`}
            </CardContent>
          </Card>

          <Card className="gap-2 border-border/70 py-4">
            <CardHeader className="px-4 pb-0">
              <div className="flex items-center justify-between gap-2 font-medium text-muted-foreground text-xs uppercase tracking-wide">
                <span>Running tasks</span>
                <TargetIcon className="size-3.5 shrink-0" />
              </div>
              <div className="flex items-baseline gap-1.5 pt-1">
                <span className="font-semibold text-2xl tabular-nums tracking-tight">{metrics.runningTasks}</span>
                <span className="text-muted-foreground text-xs tabular-nums">/ {metrics.totalTasks}</span>
              </div>
            </CardHeader>
            <CardContent className="px-4 pt-0 text-muted-foreground text-xs tabular-nums">
              {metrics.pausedTasks > 0 ? `${metrics.pausedTasks} paused` : "No paused tasks"}
            </CardContent>
          </Card>

          <Card className="gap-2 border-border/70 py-4">
            <CardHeader className="px-4 pb-0">
              <div className="flex items-center justify-between gap-2 font-medium text-muted-foreground text-xs uppercase tracking-wide">
                <span>Workspace storage</span>
                <HardDriveIcon className="size-3.5 shrink-0" />
              </div>
              <div className="pt-1 font-semibold text-2xl tabular-nums tracking-tight">
                {fmtBytes(metrics.totalBytes)}
              </div>
            </CardHeader>
            <CardContent className="px-4 pt-0 text-muted-foreground text-xs tabular-nums">
              {metrics.totalFiles} {metrics.totalFiles === 1 ? "file" : "files"} across workspaces
            </CardContent>
          </Card>
        </div>

        {/* Filters & Table */}
        <Card className="gap-0 border-border/70 py-0">
          <div className="flex flex-col gap-3 border-border/70 border-b p-4 sm:flex-row sm:items-center sm:justify-between">
            <div className="relative w-full sm:max-w-xs">
              <SearchIcon className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground" />
              <Input
                value={query}
                placeholder="Search username, notes, path..."
                className="pl-8 text-sm"
                aria-label="Search accounts"
                onChange={(e) => setQuery(e.target.value)}
              />
            </div>

            <div className="flex flex-wrap items-center gap-2">
              <Select value={roleFilter} onValueChange={(v) => setRoleFilter(v as "all" | "owner" | "user")}>
                <SelectTrigger className="w-34" aria-label="Filter by role">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="all">All roles</SelectItem>
                  <SelectItem value="owner">Owner</SelectItem>
                  <SelectItem value="user">User</SelectItem>
                </SelectContent>
              </Select>

              <Select value={statusFilter} onValueChange={(v) => setStatusFilter(v as "all" | "active" | "disabled")}>
                <SelectTrigger className="w-36" aria-label="Filter by status">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="all">All statuses</SelectItem>
                  <SelectItem value="active">Active</SelectItem>
                  <SelectItem value="disabled">Disabled</SelectItem>
                </SelectContent>
              </Select>
            </div>
          </div>

          {error ? (
            <div className="p-6 text-destructive text-sm">{error}</div>
          ) : loading && users.length === 0 ? (
            <div className="flex items-center justify-center gap-2 py-14 text-muted-foreground text-sm">
              <Spinner />
              Loading accounts...
            </div>
          ) : filteredUsers.length === 0 ? (
            <div className="py-12 text-center text-muted-foreground text-sm">
              {users.length === 0 ? "No accounts found." : "No accounts match the current filters."}
            </div>
          ) : (
            <div className="overflow-x-auto">
              <Table>
                <TableHeader>
                  <TableRow className="border-border/70 hover:bg-transparent">
                    <TableHead className="pl-4">Account</TableHead>
                    <TableHead>Status</TableHead>
                    <TableHead>Access</TableHead>
                    <TableHead>Default model</TableHead>
                    <TableHead>Activity</TableHead>
                    <TableHead>Workspace</TableHead>
                    <TableHead>Last login</TableHead>
                    <TableHead className="pr-4 text-right">Actions</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {filteredUsers.map((u) => {
                    const isSelf = u.username === currentUser.username;
                    const isLastOwner = u.role === "owner" && ownerCount <= 1;
                    const isLastActiveOwner = u.role === "owner" && u.enabled && enabledOwnerCount <= 1;
                    const disableToggle = isSelf || isLastActiveOwner || togglingUser === u.username;
                    const disableDelete = isSelf || isLastOwner;
                    const toggleTooltip = isSelf
                      ? "Cannot disable your own account"
                      : isLastActiveOwner
                        ? "Cannot disable the last active owner"
                        : u.enabled
                          ? "Disable account"
                          : "Enable account";
                    const deleteTooltip = isSelf
                      ? "Cannot delete your own account"
                      : isLastOwner
                        ? "Cannot delete the last owner"
                        : "Delete account";
                    const modelLabel =
                      u.llm_profile_id != null
                        ? (profileNameById.get(u.llm_profile_id) ?? `Profile #${u.llm_profile_id}`)
                        : "Global default";
                    const grantedLabels = u.permissions.map((perm) => PERMISSION_LABELS[perm] ?? perm);

                    return (
                      <TableRow key={u.username} className="border-border/70">
                        <TableCell className="max-w-48 pl-4">
                          <div className="flex flex-col gap-0.5">
                            <div className="flex flex-wrap items-center gap-1.5">
                              <span className="font-medium font-mono text-sm">{u.username}</span>
                              <Badge
                                variant={u.role === "owner" ? "default" : "secondary"}
                                className="h-4.5 px-1.5 text-[10px] capitalize"
                              >
                                {u.role}
                              </Badge>
                              {isSelf && (
                                <Badge variant="outline" className="h-4.5 px-1.5 text-[10px] text-muted-foreground">
                                  You
                                </Badge>
                              )}
                            </div>
                            {u.notes && (
                              <span className="truncate text-muted-foreground text-xs" title={u.notes}>
                                {u.notes}
                              </span>
                            )}
                          </div>
                        </TableCell>

                        <TableCell>
                          <span
                            className={cn(
                              "inline-flex items-center gap-1.5 rounded-md border px-2 py-0.5 font-medium text-xs whitespace-nowrap",
                              u.enabled
                                ? "border-emerald-500/20 bg-emerald-500/15 text-emerald-600 dark:text-emerald-400"
                                : "border-transparent bg-muted text-muted-foreground",
                            )}
                          >
                            <span
                              className={cn(
                                "size-1.5 rounded-full",
                                u.enabled ? "bg-emerald-500" : "bg-muted-foreground",
                              )}
                            />
                            {u.enabled ? "Active" : "Disabled"}
                          </span>
                        </TableCell>

                        <TableCell>
                          {u.role === "owner" ? (
                            <span className="inline-flex items-center gap-1 text-emerald-600 text-xs dark:text-emerald-400">
                              <ShieldCheckIcon className="size-3.5" />
                              Full access
                            </span>
                          ) : (
                            <Tooltip>
                              <TooltipTrigger asChild>
                                <span className="inline-flex cursor-default items-center gap-1.5">
                                  <Badge variant="outline" className="font-mono text-[11px] tabular-nums">
                                    {u.permissions.length} / {ALL_PERMISSIONS.length}
                                  </Badge>
                                  <span className="hidden max-w-36 truncate text-muted-foreground text-xs 2xl:inline">
                                    {grantedLabels.length > 0 ? grantedLabels.slice(0, 2).join(", ") : "No permissions"}
                                  </span>
                                </span>
                              </TooltipTrigger>
                              <TooltipContent className="max-w-xs">
                                {grantedLabels.length > 0 ? (
                                  <div className="space-y-1">
                                    <div className="font-medium text-[11px]">Granted permissions</div>
                                    <div className="text-[11px] opacity-90">{grantedLabels.join(", ")}</div>
                                  </div>
                                ) : (
                                  <span>No feature permissions assigned.</span>
                                )}
                              </TooltipContent>
                            </Tooltip>
                          )}
                        </TableCell>

                        <TableCell>
                          <span
                            className={cn(
                              "text-xs whitespace-nowrap",
                              u.llm_profile_id == null ? "text-muted-foreground" : "font-medium",
                            )}
                          >
                            {modelLabel}
                          </span>
                        </TableCell>

                        <TableCell>
                          <div className="flex flex-col gap-0.5 text-xs tabular-nums">
                            <div className="flex items-center gap-1.5 whitespace-nowrap">
                              <span
                                className={cn(
                                  u.tasks_running > 0 ? "font-medium text-blue-600 dark:text-blue-400" : "text-muted-foreground",
                                )}
                              >
                                {u.tasks_running}
                              </span>
                              <span className="text-muted-foreground">/ {u.tasks_total} tasks</span>
                            </div>
                            <span className="text-[11px] text-muted-foreground whitespace-nowrap">
                              {u.findings_total} findings · {fmtTokens(u.tokens_total)} tok
                            </span>
                          </div>
                        </TableCell>

                        <TableCell>
                          <div className="flex flex-col gap-0.5 text-xs">
                            <span className="inline-flex items-center gap-1 font-mono text-[11px]">
                              <FolderOpenIcon className="size-3 shrink-0 text-muted-foreground" />
                              {formatWorkspacePath(u.workspace_path)}
                            </span>
                            <span className="text-[11px] text-muted-foreground tabular-nums whitespace-nowrap">
                              {u.workspace_files} {u.workspace_files === 1 ? "file" : "files"} ·{" "}
                              {fmtBytes(u.workspace_bytes)}
                            </span>
                          </div>
                        </TableCell>

                        <TableCell>
                          {u.last_login_at ? (
                            <Tooltip>
                              <TooltipTrigger asChild>
                                <span className="cursor-default text-muted-foreground text-xs tabular-nums whitespace-nowrap">
                                  {fmtRelTime(u.last_login_at)}
                                </span>
                              </TooltipTrigger>
                              <TooltipContent>{fmtDateTime(u.last_login_at)}</TooltipContent>
                            </Tooltip>
                          ) : (
                            <span className="text-muted-foreground text-xs">Never</span>
                          )}
                        </TableCell>

                        <TableCell className="pr-4 text-right">
                          <div className="inline-flex items-center justify-end gap-0.5">
                            <Button
                              type="button"
                              variant="outline"
                              size="xs"
                              onClick={() => setActivityUsername(u.username)}
                            >
                              <ActivityIcon />
                              Activity
                            </Button>

                            <Button type="button" variant="ghost" size="xs" onClick={() => openEdit(u)}>
                              <PencilIcon />
                              Edit
                            </Button>

                            <Tooltip>
                              <TooltipTrigger asChild>
                                <span className="inline-flex">
                                  <Button
                                    type="button"
                                    variant="ghost"
                                    size="icon-xs"
                                    disabled={!u.enabled}
                                    aria-label={u.enabled ? "Revoke sessions" : "Account is disabled"}
                                    onClick={() => setRevokeTarget(u)}
                                  >
                                    <LogOutIcon />
                                  </Button>
                                </span>
                              </TooltipTrigger>
                              <TooltipContent>
                                {u.enabled ? "Revoke active sessions" : "Account is disabled"}
                              </TooltipContent>
                            </Tooltip>

                            <Tooltip>
                              <TooltipTrigger asChild>
                                <span className="inline-flex">
                                  <Button
                                    type="button"
                                    variant="ghost"
                                    size="icon-xs"
                                    disabled={disableToggle}
                                    aria-label={toggleTooltip}
                                    onClick={() => {
                                      void handleToggleEnabled(u);
                                    }}
                                  >
                                    {togglingUser === u.username ? (
                                      <Loader2Icon className="animate-spin" />
                                    ) : (
                                      <PowerIcon
                                        className={
                                          u.enabled ? "text-emerald-600 dark:text-emerald-400" : "text-muted-foreground"
                                        }
                                      />
                                    )}
                                  </Button>
                                </span>
                              </TooltipTrigger>
                              <TooltipContent>{toggleTooltip}</TooltipContent>
                            </Tooltip>

                            <Tooltip>
                              <TooltipTrigger asChild>
                                <span className="inline-flex">
                                  <Button
                                    type="button"
                                    variant="ghost"
                                    size="icon-xs"
                                    disabled={disableDelete}
                                    aria-label={deleteTooltip}
                                    className="text-destructive hover:text-destructive"
                                    onClick={() => openDelete(u)}
                                  >
                                    <Trash2Icon />
                                  </Button>
                                </span>
                              </TooltipTrigger>
                              <TooltipContent>{deleteTooltip}</TooltipContent>
                            </Tooltip>
                          </div>
                        </TableCell>
                      </TableRow>
                    );
                  })}
                </TableBody>
              </Table>
            </div>
          )}
        </Card>
          </TabsContent>

          <TabsContent value="audit" className="mt-0">
            <AdminAuditPanel refreshKey={auditRefreshKey} />
          </TabsContent>
        </Tabs>

        <UserEditorSheet
          open={editorOpen}
          onOpenChange={setEditorOpen}
          mode={editorMode}
          user={editingUser}
          profiles={profiles}
          currentUsername={currentUser.username}
          enabledOwnerCount={enabledOwnerCount}
          onSaved={handleSaved}
        />

        <UserActivitySheet
          open={activityUsername !== null}
          onOpenChange={(open) => {
            if (!open) setActivityUsername(null);
          }}
          username={activityUsername}
          initialUser={activityUser}
          onMutated={handleActivityMutated}
        />

        <AlertDialog
          open={revokeTarget !== null}
          onOpenChange={(open) => {
            if (!open && !revoking) setRevokeTarget(null);
          }}
        >
          <AlertDialogContent className="data-[size=default]:sm:max-w-md">
            <AlertDialogHeader>
              <AlertDialogTitle>Revoke sessions for {revokeTarget?.username}?</AlertDialogTitle>
              <AlertDialogDescription>
                Active tokens for <span className="font-mono">{revokeTarget?.username}</span> will be invalidated
                immediately.
                {revokeTarget?.username === currentUser.username
                  ? " This includes your current browser session."
                  : " The user will need to sign in again."}
              </AlertDialogDescription>
            </AlertDialogHeader>
            <AlertDialogFooter>
              <AlertDialogCancel disabled={revoking}>Cancel</AlertDialogCancel>
              <AlertDialogAction
                variant="destructive"
                disabled={revoking}
                onClick={(e) => {
                  e.preventDefault();
                  void handleConfirmRevoke();
                }}
              >
                {revoking && <Loader2Icon className="size-3.5 animate-spin" />}
                Revoke sessions
              </AlertDialogAction>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>

        <AlertDialog
          open={deleteTarget !== null}
          onOpenChange={(open) => {
            if (!open && !deleting) setDeleteTarget(null);
          }}
        >
          <AlertDialogContent className="data-[size=default]:sm:max-w-md">
            <AlertDialogHeader>
              <AlertDialogTitle>Delete account {deleteTarget?.username}?</AlertDialogTitle>
              <AlertDialogDescription>
                This removes the account and revokes active sessions. Choose how to handle associated workspace files
                and tasks.
              </AlertDialogDescription>
            </AlertDialogHeader>

            {deleteTarget && (
              <div className="flex flex-col gap-3 rounded-lg border border-border/70 bg-muted/25 p-3">
                <div className="flex items-start gap-2.5">
                  <Checkbox
                    id="delete-user-workspace"
                    checked={deleteTarget.role === "owner" ? false : deleteWorkspace}
                    disabled={deleting || deleteTarget.role === "owner"}
                    className="mt-0.5"
                    onCheckedChange={(checked) => setDeleteWorkspace(checked === true)}
                  />
                  <div className="grid gap-0.5 leading-tight">
                    <Label htmlFor="delete-user-workspace" className="cursor-pointer text-xs">
                      Delete isolated workspace
                    </Label>
                    <p className="text-[11px] text-muted-foreground">
                      {deleteTarget.role === "owner"
                        ? "Owner root workspace is protected and kept intact."
                        : `Remove ${formatWorkspacePath(deleteTarget.workspace_path)} (${deleteTarget.workspace_files} files, ${fmtBytes(deleteTarget.workspace_bytes)}).`}
                    </p>
                  </div>
                </div>

                <div className="flex items-start gap-2.5">
                  <Checkbox
                    id="delete-user-tasks"
                    checked={deleteTasks}
                    disabled={deleting}
                    className="mt-0.5"
                    onCheckedChange={(checked) => setDeleteTasks(checked === true)}
                  />
                  <div className="grid gap-0.5 leading-tight">
                    <Label htmlFor="delete-user-tasks" className="cursor-pointer text-xs">
                      Delete owned tasks (otherwise reassign to owner)
                    </Label>
                    <p className="text-[11px] text-muted-foreground">
                      {deleteTarget.tasks_total === 0
                        ? "This user has no owned tasks."
                        : `Affects ${deleteTarget.tasks_total} ${deleteTarget.tasks_total === 1 ? "task" : "tasks"} and ${deleteTarget.findings_total} findings.`}
                    </p>
                  </div>
                </div>
              </div>
            )}

            <AlertDialogFooter>
              <AlertDialogCancel disabled={deleting}>Cancel</AlertDialogCancel>
              <AlertDialogAction
                variant="destructive"
                disabled={deleting}
                onClick={(e) => {
                  e.preventDefault();
                  void handleConfirmDelete();
                }}
              >
                {deleting && <Loader2Icon className="size-3.5 animate-spin" />}
                Delete account
              </AlertDialogAction>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>
      </div>
    </TooltipProvider>
  );
}
