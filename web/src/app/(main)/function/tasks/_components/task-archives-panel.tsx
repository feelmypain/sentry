"use client";

import * as React from "react";

import { SearchIcon, Trash2Icon, Undo2Icon } from "lucide-react";
import { toast } from "sonner";

import { StatusBadge } from "@/components/status-badge";
import { TablePagination } from "@/components/table-pagination";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@/components/ui/alert-dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Empty, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import { Input } from "@/components/ui/input";
import { Progress } from "@/components/ui/progress";
import { Select, SelectContent, SelectGroup, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Spinner } from "@/components/ui/spinner";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { api } from "@/lib/api";
import { fmtBytes, fmtDateTime } from "@/lib/format";
import type { TaskArchive, TaskArchiveState } from "@/lib/types";

const ARCHIVE_PROCESSING_STATES = new Set<TaskArchiveState>([
  "archive_queued",
  "archiving",
  "restore_queued",
  "restoring",
  "delete_queued",
  "deleting",
]);

const ARCHIVE_FAILED_STATES = new Set<TaskArchiveState>(["archive_failed", "restore_failed", "delete_failed"]);

function archiveStateLabel(state: TaskArchiveState): string {
  const labels: Record<TaskArchiveState, string> = {
    archive_queued: "Queued for archive",
    archiving: "Archiving",
    archive_failed: "Archive failed",
    ready: "Restorable",
    restore_queued: "Queued for restore",
    restoring: "Restoring",
    restore_failed: "Restore failed",
    delete_queued: "Queued for deletion",
    deleting: "Deleting",
    delete_failed: "Delete failed",
  };
  return labels[state];
}

function ArchiveStateBadge({ state }: { state: TaskArchiveState }) {
  let variant: "default" | "secondary" | "destructive" | "outline" = "outline";
  if (state === "ready") variant = "secondary";
  if (ARCHIVE_PROCESSING_STATES.has(state)) variant = "default";
  if (ARCHIVE_FAILED_STATES.has(state)) variant = "destructive";
  return <Badge variant={variant}>{archiveStateLabel(state)}</Badge>;
}

function formatArchiveBytes(bytes: number): string {
  return bytes <= 0 ? "—" : fmtBytes(bytes);
}

function archiveCompressionLabel(archive: TaskArchive): string {
  if (archive.original_size <= 0 || archive.compressed_size <= 0) return "—";
  const saved = Math.max(0, 100 - (archive.compressed_size / archive.original_size) * 100);
  return `${formatArchiveBytes(archive.compressed_size)} · saved ${saved.toFixed(0)}%`;
}

function archiveDataTotal(archive: TaskArchive): number {
  return Object.values(archive.data_counts ?? {}).reduce((sum, value) => sum + (Number(value) || 0), 0);
}

function ArchiveDeleteDialog({
  archives,
  onConfirm,
  trigger,
}: {
  archives: TaskArchive[];
  onConfirm: () => Promise<void>;
  trigger: React.ReactNode;
}) {
  const [open, setOpen] = React.useState(false);
  const [pending, setPending] = React.useState(false);
  const rows = archives.reduce((sum, archive) => sum + archiveDataTotal(archive), 0);
  const bytes = archives.reduce((sum, archive) => sum + archive.compressed_size, 0);
  return (
    <AlertDialog open={open} onOpenChange={(next) => !pending && setOpen(next)}>
      <AlertDialogTrigger asChild>{trigger}</AlertDialogTrigger>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>Permanently delete {archives.length} task archives?</AlertDialogTitle>
          <AlertDialogDescription className="[overflow-wrap:anywhere]">
            This will permanently delete about {formatArchiveBytes(bytes)} of archive packages and{" "}
            {rows.toLocaleString()} associated data snapshots. This action cannot be undone.
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel disabled={pending}>Cancel</AlertDialogCancel>
          <AlertDialogAction
            variant="destructive"
            disabled={pending}
            onClick={(event) => {
              event.preventDefault();
              setPending(true);
              void onConfirm()
                .then(() => setOpen(false))
                .finally(() => setPending(false));
            }}
          >
            {pending && <Spinner data-icon="inline-start" />}
            Delete permanently
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

export function TaskArchivesPanel({
  onChanged,
  canManage = true,
}: {
  onChanged: () => void;
  canManage?: boolean;
}) {
  const [archives, setArchives] = React.useState<TaskArchive[]>([]);
  const [query, setQuery] = React.useState("");
  const [stateFilter, setStateFilter] = React.useState("all");
  const [page, setPage] = React.useState(1);
  const [pageSize, setPageSize] = React.useState(20);
  const [total, setTotal] = React.useState(0);
  const [selected, setSelected] = React.useState<Set<number>>(() => new Set());
  const [loading, setLoading] = React.useState(true);
  const pendingRestoreIDs = React.useRef(new Set<number>());

  const load = React.useCallback(async () => {
    try {
      const result = await api.taskArchives({
        page,
        size: pageSize,
        q: query.trim(),
        state: stateFilter === "all" ? undefined : stateFilter,
      });
      const items = Array.isArray(result?.items) ? result.items : [];
      setArchives(items);
      setTotal(result?.total ?? 0);
      setSelected((current) => {
        const visible = new Set(items.map((archive) => archive.id));
        return new Set([...current].filter((id) => visible.has(id)));
      });
      const pending = [...pendingRestoreIDs.current];
      if (pending.length > 0) {
        const states = await Promise.allSettled(pending.map((id) => api.taskArchive(id)));
        let restored = false;
        states.forEach((state, index) => {
          if (state.status !== "rejected" || !(state.reason instanceof Error)) return;
          if (!state.reason.message.includes("task archive not found")) return;
          pendingRestoreIDs.current.delete(pending[index]);
          restored = true;
        });
        if (restored) onChanged();
      }
    } catch (error) {
      toast.error(`Failed to load archive list: ${(error as Error).message}`);
    } finally {
      setLoading(false);
    }
  }, [onChanged, page, pageSize, query, stateFilter]);

  React.useEffect(() => {
    void load();
    const timer = setInterval(() => void load(), 2_000);
    return () => clearInterval(timer);
  }, [load]);

  const selectable = React.useMemo(
    () => archives.filter((archive) => !ARCHIVE_PROCESSING_STATES.has(archive.state)),
    [archives],
  );
  const selectedArchives = React.useMemo(
    () => archives.filter((archive) => selected.has(archive.id)),
    [archives, selected],
  );
  const restorable = selectedArchives.filter(
    (archive) => archive.state === "ready" || archive.state === "restore_failed",
  );
  const deletable = selectedArchives.filter(
    (archive) => archive.state === "ready" || archive.state === "delete_failed",
  );
  const selectedAll = selectable.length > 0 && selectable.every((archive) => selected.has(archive.id));
  const selectedSome = selectable.some((archive) => selected.has(archive.id));

  const afterAction = React.useCallback(() => {
    setSelected(new Set());
    void load();
    onChanged();
  }, [load, onChanged]);

  async function restoreMany(items: TaskArchive[]) {
    try {
      const result =
        items.length === 1
          ? {
              items: [
                {
                  id: String(items[0].id),
                  ok: true,
                  queued: true,
                  archive_id: (await api.restoreTaskArchive(items[0].id)).id,
                },
              ],
            }
          : await api.restoreTaskArchives(items.map((archive) => archive.id));
      const succeeded = result.items.filter((item) => item.ok).length;
      const failed = result.items.length - succeeded;
      for (const item of result.items) {
        const archiveID = Number(item.archive_id ?? item.id);
        if (item.ok && Number.isSafeInteger(archiveID) && archiveID > 0) pendingRestoreIDs.current.add(archiveID);
      }
      if (succeeded > 0) toast.success(`Added ${succeeded} tasks to the restore queue`);
      if (failed > 0) toast.error(`${failed} tasks could not be restored`);
      afterAction();
    } catch (error) {
      toast.error(`Restore failed: ${(error as Error).message}`);
    }
  }

  async function deleteMany(items: TaskArchive[]) {
    try {
      const result =
        items.length === 1
          ? {
              items: [
                {
                  id: String(items[0].id),
                  ok: true,
                  queued: true,
                  archive_id: (await api.deleteTaskArchive(items[0].id)).id,
                },
              ],
            }
          : await api.deleteTaskArchives(items.map((archive) => archive.id));
      const succeeded = result.items.filter((item) => item.ok).length;
      const failed = result.items.length - succeeded;
      if (succeeded > 0) toast.success(`Added ${succeeded} archives to the permanent-delete queue`);
      if (failed > 0) toast.error(`${failed} archives could not be deleted`);
      afterAction();
    } catch (error) {
      toast.error(`Permanent delete failed: ${(error as Error).message}`);
      throw error;
    }
  }

  async function retry(archive: TaskArchive) {
    try {
      if (archive.state === "archive_failed") await api.archiveTask(String(archive.task_id));
      if (archive.state === "restore_failed") await api.restoreTaskArchive(archive.id);
      if (archive.state === "delete_failed") await api.deleteTaskArchive(archive.id);
      toast.success("Re-added to the processing queue");
      afterAction();
    } catch (error) {
      toast.error(`Retry failed: ${(error as Error).message}`);
    }
  }

  return (
    <Card className="gap-0 py-0">
      <CardContent className="flex flex-col px-0">
        <div className="flex flex-wrap items-center gap-2 border-b px-4 py-3">
          <div className="relative w-full sm:max-w-xs">
            <SearchIcon className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground" />
            <Input
              value={query}
              onChange={(event) => {
                setQuery(event.target.value);
                setPage(1);
              }}
              placeholder="Search name, description, or ID"
              className="h-8 pl-8"
            />
          </div>
          <Select
            value={stateFilter}
            onValueChange={(value) => {
              setStateFilter(value);
              setPage(1);
            }}
          >
            <SelectTrigger size="sm" className="w-36">
              <SelectValue placeholder="State" />
            </SelectTrigger>
            <SelectContent>
              <SelectGroup>
                <SelectItem value="all">All states</SelectItem>
                <SelectItem value="archive_queued">Queued for archive</SelectItem>
                <SelectItem value="archiving">Archiving</SelectItem>
                <SelectItem value="ready">Restorable</SelectItem>
                <SelectItem value="restore_queued">Queued for restore</SelectItem>
                <SelectItem value="restoring">Restoring</SelectItem>
                <SelectItem value="delete_queued">Queued for deletion</SelectItem>
                <SelectItem value="deleting">Deleting</SelectItem>
                <SelectItem value="archive_failed">Archive failed</SelectItem>
                <SelectItem value="restore_failed">Restore failed</SelectItem>
                <SelectItem value="delete_failed">Delete failed</SelectItem>
              </SelectGroup>
            </SelectContent>
          </Select>
          <span className="ml-auto text-muted-foreground text-xs tabular-nums">{total} archives</span>
          {canManage && selectedArchives.length > 0 && (
            <>
              <span className="text-xs tabular-nums">{selectedArchives.length} selected</span>
              {restorable.length > 0 && (
                <Button size="sm" variant="outline" className="h-7" onClick={() => void restoreMany(restorable)}>
                  <Undo2Icon data-icon="inline-start" />
                  Restore ({restorable.length})
                </Button>
              )}
              {deletable.length > 0 && (
                <ArchiveDeleteDialog
                  archives={deletable}
                  onConfirm={() => deleteMany(deletable)}
                  trigger={
                    <Button size="sm" variant="destructive" className="h-7">
                      <Trash2Icon data-icon="inline-start" />
                      Delete ({deletable.length})
                    </Button>
                  }
                />
              )}
            </>
          )}
        </div>
        {loading ? (
          <div className="flex justify-center py-16">
            <Spinner />
          </div>
        ) : archives.length === 0 ? (
          <Empty className="m-4 border border-dashed">
            <EmptyHeader>
              <EmptyTitle>No archived tasks</EmptyTitle>
              <EmptyDescription>Archive paused or completed tasks from the Active tab.</EmptyDescription>
            </EmptyHeader>
          </Empty>
        ) : (
          <Table className="**:data-[slot='table-cell']:px-3 **:data-[slot='table-head']:px-3">
            <TableHeader>
              <TableRow>
                {canManage && (
                  <TableHead className="w-10 pl-4!">
                    <Checkbox
                      checked={selectedAll || (selectedSome ? "indeterminate" : false)}
                      onCheckedChange={(checked) =>
                        setSelected(checked === true ? new Set(selectable.map((archive) => archive.id)) : new Set())
                      }
                      aria-label="Select archives on this page"
                    />
                  </TableHead>
                )}
                <TableHead className={canManage ? undefined : "pl-4!"}>Task</TableHead>
                <TableHead>Original status</TableHead>
                <TableHead>Category</TableHead>
                <TableHead>Archived</TableHead>
                <TableHead>Archive size</TableHead>
                <TableHead>Records</TableHead>
                <TableHead className={canManage ? "min-w-40" : "min-w-40 pr-4!"}>State</TableHead>
                {canManage && <TableHead className="pr-4! text-right">Actions</TableHead>}
              </TableRow>
            </TableHeader>
            <TableBody>
              {archives.map((archive) => {
                const processing = ARCHIVE_PROCESSING_STATES.has(archive.state);
                const canRestore = archive.state === "ready" || archive.state === "restore_failed";
                const canDelete = archive.state === "ready" || archive.state === "delete_failed";
                return (
                  <TableRow key={archive.id} data-state={canManage && selected.has(archive.id) ? "selected" : undefined}>
                    {canManage && (
                      <TableCell>
                        <Checkbox
                          checked={selected.has(archive.id)}
                          disabled={processing}
                          onCheckedChange={(checked) =>
                            setSelected((current) => {
                              const next = new Set(current);
                              if (checked === true) next.add(archive.id);
                              else next.delete(archive.id);
                              return next;
                            })
                          }
                          aria-label={`Select task archive #${archive.task_id}`}
                        />
                      </TableCell>
                    )}
                    <TableCell className={canManage ? "max-w-sm" : "max-w-sm pl-4!"}>
                      <div className="flex min-w-0 flex-col gap-0.5">
                        <span className="truncate font-medium">
                          {archive.task_name || archive.task_description || `Task #${archive.task_id}`}
                        </span>
                        <span className="text-muted-foreground truncate text-xs">
                          #{archive.task_id} · {archive.task_description}
                        </span>
                      </div>
                    </TableCell>
                    <TableCell>
                      <StatusBadge domain="task" value={archive.original_status} dot />
                    </TableCell>
                    <TableCell className="text-muted-foreground">
                      {archive.category_name ? archive.category_name : "Uncategorized"}
                    </TableCell>
                    <TableCell className="text-muted-foreground whitespace-nowrap text-xs">
                      {fmtDateTime(archive.archived_at ? archive.archived_at : archive.requested_at)}
                    </TableCell>
                    <TableCell
                      className="whitespace-nowrap text-xs"
                      title={`Before compression ${formatArchiveBytes(archive.original_size)}`}
                    >
                      {archiveCompressionLabel(archive)}
                    </TableCell>
                    <TableCell className="text-xs tabular-nums">{archiveDataTotal(archive).toLocaleString()}</TableCell>
                    <TableCell>
                      <div className="flex min-w-0 flex-col gap-1.5">
                        <ArchiveStateBadge state={archive.state} />
                        {processing && <Progress value={archive.progress} />}
                        {archive.error && (
                          <p className="text-destructive text-xs [overflow-wrap:anywhere]">{archive.error}</p>
                        )}
                        {[...new Set(archive.warnings ?? [])].map((warning) => (
                          <p
                            key={warning}
                            className="text-amber-700 text-xs [overflow-wrap:anywhere] dark:text-amber-400"
                          >
                            {warning}
                          </p>
                        ))}
                        <span className="text-muted-foreground text-xs">
                          {archive.phase} · {archive.progress}%
                        </span>
                      </div>
                    </TableCell>
                    {canManage && (
                      <TableCell className="text-right">
                        <div className="flex justify-end gap-0.5">
                          {ARCHIVE_FAILED_STATES.has(archive.state) && (
                            <Button
                              size="icon"
                              variant="ghost"
                              onClick={() => void retry(archive)}
                              aria-label="Retry archive operation"
                              title="Retry"
                            >
                              <Undo2Icon />
                            </Button>
                          )}
                          {canRestore && (
                            <Button
                              size="icon"
                              variant="ghost"
                              onClick={() => void restoreMany([archive])}
                              aria-label="Restore task"
                              title="Restore task"
                            >
                              <Undo2Icon />
                            </Button>
                          )}
                          {canDelete && (
                            <ArchiveDeleteDialog
                              archives={[archive]}
                              onConfirm={() => deleteMany([archive])}
                              trigger={
                                <Button
                                  size="icon"
                                  variant="ghost"
                                  aria-label="Delete archive permanently"
                                  title="Delete permanently"
                                >
                                  <Trash2Icon />
                                </Button>
                              }
                            />
                          )}
                        </div>
                      </TableCell>
                    )}
                  </TableRow>
                );
              })}
            </TableBody>
          </Table>
        )}
        <TablePagination
          page={page}
          pageSize={pageSize}
          total={total}
          onPageChange={setPage}
          onPageSizeChange={(size) => {
            setPageSize(size);
            setPage(1);
          }}
        />
      </CardContent>
    </Card>
  );
}
