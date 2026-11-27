"use client";

import * as React from "react";

import { KeyRoundIcon, Loader2Icon, ShieldCheckIcon, UserCogIcon, UserPlusIcon } from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Separator } from "@/components/ui/separator";
import { Sheet, SheetContent, SheetDescription, SheetFooter, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Switch } from "@/components/ui/switch";
import { api } from "@/lib/api";
import type { AdminUser, LLMProfile } from "@/lib/types";

import {
  ALL_PERMISSIONS,
  DEFAULT_USER_PERMISSIONS,
  PERMISSION_GROUPS,
  PERMISSION_PRESETS,
} from "./permissions";

const DEFAULT_MODEL_VALUE = "__global_default__";

export interface UserEditorSheetProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  mode: "create" | "edit";
  user: AdminUser | null;
  profiles: LLMProfile[];
  currentUsername: string;
  enabledOwnerCount: number;
  onSaved: (saved: AdminUser) => Promise<void> | void;
}

export function UserEditorSheet({
  open,
  onOpenChange,
  mode,
  user,
  profiles,
  currentUsername,
  enabledOwnerCount,
  onSaved,
}: UserEditorSheetProps) {
  const [username, setUsername] = React.useState("");
  const [password, setPassword] = React.useState("");
  const [role, setRole] = React.useState<"user" | "owner">("user");
  const [enabled, setEnabled] = React.useState(true);
  const [llmProfileId, setLlmProfileId] = React.useState(DEFAULT_MODEL_VALUE);
  const [maxConcurrentTasks, setMaxConcurrentTasks] = React.useState("0");
  const [notes, setNotes] = React.useState("");
  const [permissions, setPermissions] = React.useState<string[]>([...DEFAULT_USER_PERMISSIONS]);
  const [saving, setSaving] = React.useState(false);

  const isEdit = mode === "edit" && user !== null;
  const isSelf = isEdit && user.username === currentUsername;
  const isLastActiveOwner = isEdit && user.role === "owner" && user.enabled && enabledOwnerCount <= 1;
  const lockOwnerPrivilege = isSelf || isLastActiveOwner;

  React.useEffect(() => {
    if (!open) return;
    if (mode === "edit" && user) {
      setUsername(user.username);
      setPassword("");
      setRole(user.role === "owner" ? "owner" : "user");
      setEnabled(user.enabled);
      setLlmProfileId(user.llm_profile_id != null ? String(user.llm_profile_id) : DEFAULT_MODEL_VALUE);
      setMaxConcurrentTasks(String(user.max_concurrent_tasks ?? 0));
      setNotes(user.notes ?? "");
      setPermissions(user.permissions.length > 0 || user.role === "user" ? [...user.permissions] : [...DEFAULT_USER_PERMISSIONS]);
    } else {
      setUsername("");
      setPassword("");
      setRole("user");
      setEnabled(true);
      setLlmProfileId(DEFAULT_MODEL_VALUE);
      setMaxConcurrentTasks("0");
      setNotes("");
      setPermissions([...DEFAULT_USER_PERMISSIONS]);
    }
  }, [open, mode, user]);

  const togglePermission = (key: string, checked: boolean) => {
    setPermissions((prev) => {
      const next = new Set(prev);
      if (checked) next.add(key);
      else next.delete(key);
      return ALL_PERMISSIONS.filter((p) => next.has(p));
    });
  };

  const toggleGroup = (keys: readonly string[]) => {
    setPermissions((prev) => {
      const next = new Set(prev);
      const allSelected = keys.every((k) => next.has(k));
      for (const k of keys) {
        if (allSelected) next.delete(k);
        else next.add(k);
      }
      return ALL_PERMISSIONS.filter((p) => next.has(p));
    });
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (saving) return;

    const trimmedUser = username.trim();
    if (!isEdit) {
      if (trimmedUser.length < 2 || trimmedUser.length > 32 || /[\s/\\]/.test(trimmedUser)) {
        toast.error("Username must be 2 to 32 characters without spaces or slashes");
        return;
      }
      if (password.length < 8) {
        toast.error("Password must be at least 8 characters");
        return;
      }
    }

    if (password.length > 0) {
      if (password.length < 8) {
        toast.error("Password must be at least 8 characters");
        return;
      }
      if (new TextEncoder().encode(password).length > 72) {
        toast.error("Password must not exceed 72 bytes");
        return;
      }
    }

    const parsedConcurrency = Number(maxConcurrentTasks);
    if (!Number.isInteger(parsedConcurrency) || parsedConcurrency < 0) {
      toast.error("Max concurrent tasks must be 0 or a positive integer");
      return;
    }

    const parsedProfileId = llmProfileId === DEFAULT_MODEL_VALUE ? null : Number(llmProfileId);
    const effectivePermissions = role === "owner" ? [...ALL_PERMISSIONS] : permissions;

    setSaving(true);
    try {
      let saved: AdminUser;
      if (isEdit && user) {
        saved = await api.adminUpdateUser(user.username, {
          role,
          enabled,
          permissions: effectivePermissions,
          llm_profile_id: parsedProfileId,
          set_llm_profile: true,
          max_concurrent_tasks: parsedConcurrency,
          notes: notes.trim(),
          ...(password ? { password } : {}),
        });
        toast.success(`Updated account "${saved.username}"`);
      } else {
        saved = await api.adminCreateUser({
          username: trimmedUser,
          password,
          role,
          enabled,
          permissions: effectivePermissions,
          llm_profile_id: parsedProfileId,
          max_concurrent_tasks: parsedConcurrency,
          notes: notes.trim(),
        });
        toast.success(`Created account "${saved.username}"`);
      }
      await onSaved(saved);
      onOpenChange(false);
    } catch (err) {
      toast.error(`${isEdit ? "Update" : "Create"} failed: ${(err as Error).message}`);
    } finally {
      setSaving(false);
    }
  };

  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent side="right" className="flex flex-col gap-0 p-0 data-[side=right]:sm:max-w-xl">
        <SheetHeader className="border-border/70 border-b px-5 py-4">
          <SheetTitle className="flex items-center gap-2">
            {isEdit ? <UserCogIcon className="size-4" /> : <UserPlusIcon className="size-4" />}
            {isEdit ? `Edit ${user.username}` : "Create user"}
          </SheetTitle>
          <SheetDescription>
            {isEdit
              ? "Update role, credentials, defaults, and feature permissions."
              : "Add a local account with its own isolated workspace and permission set."}
          </SheetDescription>
        </SheetHeader>

        <form
          id="user-editor-form"
          onSubmit={(e) => {
            void handleSubmit(e);
          }}
          className="flex min-h-0 flex-1 flex-col"
        >
          <div className="flex min-h-0 flex-1 flex-col gap-5 overflow-y-auto px-5 py-5">
            <div className="grid gap-4 sm:grid-cols-2">
              <div className="flex flex-col gap-1.5">
                <Label htmlFor="user-editor-username" className="text-xs">
                  Username
                </Label>
                <Input
                  id="user-editor-username"
                  autoComplete="off"
                  placeholder="2 to 32 chars, no spaces"
                  value={username}
                  disabled={saving || isEdit}
                  className={isEdit ? "font-mono text-muted-foreground" : "font-mono"}
                  onChange={(e) => setUsername(e.target.value)}
                />
                {isEdit ? (
                  <p className="text-[11px] text-muted-foreground">Usernames cannot be renamed after creation.</p>
                ) : (
                  <p className="text-[11px] text-muted-foreground">Used for login and isolated workspace folder naming.</p>
                )}
              </div>

              <div className="flex flex-col gap-1.5">
                <Label htmlFor="user-editor-password" className="flex items-center gap-1.5 text-xs">
                  <KeyRoundIcon className="size-3 text-muted-foreground" />
                  {isEdit ? "New password (optional)" : "Password"}
                </Label>
                <Input
                  id="user-editor-password"
                  type="password"
                  autoComplete="new-password"
                  placeholder={isEdit ? "Leave empty to keep current" : "At least 8 characters"}
                  value={password}
                  disabled={saving}
                  onChange={(e) => setPassword(e.target.value)}
                />
                <p className="text-[11px] text-muted-foreground">8 to 72 bytes.</p>
              </div>
            </div>

            <div className="grid gap-4 sm:grid-cols-2">
              <div className="flex flex-col gap-1.5">
                <Label htmlFor="user-editor-role" className="text-xs">
                  Role
                </Label>
                <Select
                  value={role}
                  disabled={saving || lockOwnerPrivilege}
                  onValueChange={(value) => setRole(value as "user" | "owner")}
                >
                  <SelectTrigger id="user-editor-role" className="w-full">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="user">User</SelectItem>
                    <SelectItem value="owner">Owner</SelectItem>
                  </SelectContent>
                </Select>
                {lockOwnerPrivilege && (
                  <p className="text-[11px] text-muted-foreground">
                    {isSelf ? "You cannot demote your own account." : "At least one active owner is required."}
                  </p>
                )}
              </div>

              <div className="flex items-center justify-between gap-3 rounded-lg border border-border/70 px-3 py-2.5">
                <div className="grid gap-0.5">
                  <Label htmlFor="user-editor-enabled" className="text-xs">
                    Account enabled
                  </Label>
                  <p className="text-[11px] text-muted-foreground">
                    {enabled ? "User can sign in and run allowed actions." : "Login and API tokens are blocked."}
                  </p>
                </div>
                <Switch
                  id="user-editor-enabled"
                  checked={enabled}
                  disabled={saving || lockOwnerPrivilege}
                  onCheckedChange={setEnabled}
                />
              </div>
            </div>

            <div className="grid gap-4 sm:grid-cols-2">
              <div className="flex flex-col gap-1.5">
                <Label htmlFor="user-editor-model" className="text-xs">
                  Default model
                </Label>
                <Select value={llmProfileId} disabled={saving} onValueChange={setLlmProfileId}>
                  <SelectTrigger id="user-editor-model" className="w-full">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value={DEFAULT_MODEL_VALUE}>Global default</SelectItem>
                    {profiles.map((profile) => (
                      <SelectItem key={profile.id} value={String(profile.id)}>
                        {profile.name} ({profile.model})
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>

              <div className="flex flex-col gap-1.5">
                <Label htmlFor="user-editor-concurrency" className="text-xs">
                  Max concurrent tasks
                </Label>
                <Input
                  id="user-editor-concurrency"
                  type="number"
                  min={0}
                  step={1}
                  className="font-mono tabular-nums"
                  value={maxConcurrentTasks}
                  disabled={saving}
                  onChange={(e) => setMaxConcurrentTasks(e.target.value)}
                />
                <p className="text-[11px] text-muted-foreground">0 uses the global task concurrency limit.</p>
              </div>
            </div>

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="user-editor-notes" className="text-xs">
                Notes
              </Label>
              <Input
                id="user-editor-notes"
                placeholder="Team, scope, or contact details"
                value={notes}
                disabled={saving}
                onChange={(e) => setNotes(e.target.value)}
              />
            </div>

            <Separator />

            <div className="flex flex-col gap-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                  <span className="font-medium text-sm">Permissions</span>
                  {role === "user" && (
                    <Badge variant="secondary" className="font-mono text-[11px] tabular-nums">
                      {permissions.length} / {ALL_PERMISSIONS.length}
                    </Badge>
                  )}
                </div>
                {role === "user" && (
                  <div className="flex flex-wrap items-center gap-1.5">
                    {PERMISSION_PRESETS.map((preset) => (
                      <Button
                        key={preset.id}
                        type="button"
                        variant="outline"
                        size="xs"
                        disabled={saving}
                        onClick={() => setPermissions([...preset.permissions])}
                      >
                        {preset.label}
                      </Button>
                    ))}
                  </div>
                )}
              </div>

              {role === "owner" ? (
                <div className="flex items-start gap-2.5 rounded-lg border border-border/70 bg-muted/35 p-3.5 text-muted-foreground text-xs">
                  <ShieldCheckIcon className="mt-0.5 size-4 shrink-0 text-emerald-600 dark:text-emerald-400" />
                  <p>Owners have unrestricted access to all features.</p>
                </div>
              ) : (
                <div className="flex flex-col gap-3">
                  {PERMISSION_GROUPS.map((group) => {
                    const groupKeys = group.items.map((item) => item.key);
                    const selectedInGroup = groupKeys.filter((key) => permissions.includes(key)).length;
                    const allInGroup = selectedInGroup === groupKeys.length;
                    return (
                      <div key={group.id} className="rounded-lg border border-border/70 p-3.5">
                        <div className="mb-2.5 flex items-center justify-between gap-2">
                          <div>
                            <div className="font-medium text-xs">{group.label}</div>
                            <p className="text-[11px] text-muted-foreground">{group.description}</p>
                          </div>
                          <Button
                            type="button"
                            variant="ghost"
                            size="xs"
                            disabled={saving}
                            onClick={() => toggleGroup(groupKeys)}
                          >
                            {allInGroup ? "Clear" : "Select all"}
                          </Button>
                        </div>

                        <div className="grid gap-2">
                          {group.items.map((perm) => {
                            const checkboxId = `perm-${group.id}-${perm.key}`;
                            const checked = permissions.includes(perm.key);
                            return (
                              <div key={perm.key} className="flex items-start gap-2.5 rounded-md px-1.5 py-1 hover:bg-muted/40">
                                <Checkbox
                                  id={checkboxId}
                                  checked={checked}
                                  disabled={saving}
                                  className="mt-0.5"
                                  onCheckedChange={(value) => togglePermission(perm.key, value === true)}
                                />
                                <div className="grid min-w-0 gap-0.5 leading-tight">
                                  <Label htmlFor={checkboxId} className="cursor-pointer font-medium text-xs">
                                    {perm.label}
                                  </Label>
                                  <p className="text-[11px] text-muted-foreground">{perm.description}</p>
                                </div>
                              </div>
                            );
                          })}
                        </div>
                      </div>
                    );
                  })}
                </div>
              )}
            </div>
          </div>

          <SheetFooter className="flex-row items-center justify-end gap-2 border-border/70 border-t px-5 py-3.5">
            <Button type="button" variant="outline" size="sm" disabled={saving} onClick={() => onOpenChange(false)}>
              Cancel
            </Button>
            <Button
              type="submit"
              size="sm"
              disabled={saving || (!isEdit && (!username.trim() || !password))}
            >
              {saving && <Loader2Icon className="size-3.5 animate-spin" />}
              {isEdit ? "Save changes" : "Create user"}
            </Button>
          </SheetFooter>
        </form>
      </SheetContent>
    </Sheet>
  );
}
