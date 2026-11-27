"use client";

import * as React from "react";

import Link from "next/link";

import {
  ArchiveIcon,
  ArrowDownIcon,
  ArrowUpDownIcon,
  ArrowUpIcon,
  EyeIcon,
  Loader2Icon,
  PauseIcon,
  PencilIcon,
  PinIcon,
  PinOffIcon,
  PlayIcon,
  StarIcon,
} from "lucide-react";

import { StatusBadge } from "@/components/status-badge";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Spinner } from "@/components/ui/spinner";
import { TableCell, TableHead, TableRow } from "@/components/ui/table";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { fmtTokens } from "@/lib/format";
import type { SortDirection } from "@/lib/sort-preference";
import type { DeleteTaskOptions, Task } from "@/lib/types";
import { cn } from "@/lib/utils";

import { ArchiveConfirmDialog, DeleteTaskDialog } from "./task-dialogs";
import {
  archiveBlockReason,
  fmtDuration,
  fmtTaskDateTime,
  type TaskSortField,
  taskControlAction,
  taskDuration,
  taskIsPinned,
} from "./task-helpers";

function taskSortIcon(active: boolean, direction: SortDirection) {
  if (!active) {
    return <ArrowUpDownIcon className="size-3.5 opacity-40 transition-opacity group-hover/sort:opacity-100" />;
  }
  if (direction === "asc") return <ArrowUpIcon className="size-3.5" />;
  return <ArrowDownIcon className="size-3.5" />;
}

export function SortableTaskHead({
  field,
  label,
  activeField,
  direction,
  align = "left",
  className,
  onSort,
}: {
  field: TaskSortField;
  label: string;
  activeField: TaskSortField;
  direction: SortDirection;
  align?: "left" | "right";
  className?: string;
  onSort: (field: TaskSortField) => void;
}) {
  const active = activeField === field;
  let ariaSort: React.AriaAttributes["aria-sort"] = "none";
  if (active) ariaSort = direction === "asc" ? "ascending" : "descending";

  let actionLabel = `Sort by ${label} descending`;
  if (active)
    actionLabel = `${label} is currently ${direction === "asc" ? "ascending" : "descending"}, click to toggle sort direction`;

  return (
    <TableHead className={className} aria-sort={ariaSort}>
      <button
        type="button"
        className={cn(
          "group/sort inline-flex h-full w-full items-center gap-1 outline-none focus-visible:underline",
          align === "right" && "justify-end",
        )}
        aria-label={actionLabel}
        onClick={() => onSort(field)}
      >
        <span>{label}</span>
        {taskSortIcon(active, direction)}
      </button>
    </TableHead>
  );
}

function TaskNameEditor({
  task,
  canManage = true,
  onRename,
}: {
  task: Task;
  canManage?: boolean;
  onRename: (task: Task, name: string) => Promise<void>;
}) {
  const [editing, setEditing] = React.useState(false);
  const [name, setName] = React.useState(task.name ?? "");
  const [saving, setSaving] = React.useState(false);
  const inputRef = React.useRef<HTMLInputElement>(null);
  const cancelOnBlurRef = React.useRef(false);

  React.useEffect(() => {
    if (!editing) setName(task.name ?? "");
  }, [editing, task.name]);

  async function finishEditing() {
    if (cancelOnBlurRef.current) {
      cancelOnBlurRef.current = false;
      setName(task.name ?? "");
      setEditing(false);
      return;
    }

    const next = name.trim();
    if (!next || next === task.name?.trim()) {
      setName(task.name ?? "");
      setEditing(false);
      return;
    }

    setSaving(true);
    try {
      await onRename(task, next);
      setEditing(false);
    } catch {
      requestAnimationFrame(() => inputRef.current?.focus());
    } finally {
      setSaving(false);
    }
  }

  if (editing) {
    return (
      <div className="flex min-w-0 items-center gap-1">
        <Input
          ref={inputRef}
          value={name}
          maxLength={200}
          autoFocus
          disabled={saving}
          aria-label={`Task #${task.id} name`}
          className="h-7 min-w-28 max-w-48 px-2 font-medium"
          onFocus={(event) => event.currentTarget.select()}
          onChange={(event) => setName(event.target.value)}
          onBlur={() => void finishEditing()}
          onKeyDown={(event) => {
            if (event.key === "Enter") {
              event.preventDefault();
              event.currentTarget.blur();
            } else if (event.key === "Escape") {
              event.preventDefault();
              cancelOnBlurRef.current = true;
              event.currentTarget.blur();
            }
          }}
        />
        {saving && <Spinner className="shrink-0" />}
      </div>
    );
  }

  const displayTitle = task.name?.trim() || task.description?.trim() || `Task #${task.id}`;

  return (
    <div className="flex min-w-0 items-center gap-1">
      <Link
        href={`/function/tasks/detail?id=${encodeURIComponent(task.id)}`}
        className="min-w-0 truncate rounded-sm font-medium hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        title={displayTitle}
      >
        {displayTitle}
      </Link>
      {canManage && (
        <Button
          type="button"
          variant="ghost"
          size="icon-xs"
          className="shrink-0 opacity-100 transition-opacity [@media(hover:hover)]:opacity-0 [@media(hover:hover)]:group-focus-within:opacity-100 [@media(hover:hover)]:group-hover:opacity-100"
          aria-label={`Rename task #${task.id}`}
          title="Rename"
          onClick={() => {
            setName(task.name ?? "");
            setEditing(true);
          }}
        >
          <PencilIcon />
        </Button>
      )}
    </div>
  );
}

function taskPinIcon(pinning: boolean, pinned: boolean) {
  if (pinning) return <Spinner />;
  if (pinned) return <PinOffIcon />;
  return <PinIcon />;
}

function TaskPinAction({ task, onTogglePinned }: { task: Task; onTogglePinned: (task: Task) => Promise<void> }) {
  const [pinning, setPinning] = React.useState(false);
  const pinned = taskIsPinned(task);

  return (
    <Button
      type="button"
      variant="ghost"
      size="icon"
      className="size-7"
      disabled={pinning}
      aria-label={pinned ? `Unpin task #${task.id}` : `Pin task #${task.id}`}
      title={pinned ? "Unpin" : "Pin"}
      onClick={() => {
        setPinning(true);
        void onTogglePinned(task).finally(() => setPinning(false));
      }}
    >
      {taskPinIcon(pinning, pinned)}
    </Button>
  );
}

// The tri-state icon is written out instead of a nested ternary: the repo's Biome baseline bans noNestedTernary.
function taskControlIcon(pending: boolean, action: "pause" | "resume" | null) {
  if (pending) return <Loader2Icon className="animate-spin" />;
  if (action === "resume") return <PlayIcon />;
  return <PauseIcon />;
}

// TaskControlButton is the inline pause/resume toggle. Terminal tasks render as disabled rather
// than hidden, so each row's action column stays the same width and button positions don't jump with status.
function TaskControlButton({
  task,
  onControl,
}: {
  task: Task;
  onControl: (id: string, action: "pause" | "resume") => Promise<void>;
}) {
  const [pending, setPending] = React.useState(false);
  const action = taskControlAction(task.status);
  const label = action === "resume" ? "Resume task" : "Pause task";
  return (
    <Button
      size="icon"
      variant="ghost"
      className="size-7"
      aria-label={label}
      title={action ? label : "Task cannot be paused or resumed in this state"}
      disabled={!action || pending}
      onClick={() => {
        if (!action) return;
        setPending(true);
        void onControl(task.id, action).finally(() => setPending(false));
      }}
    >
      {taskControlIcon(pending, action)}
    </Button>
  );
}

function TaskArchiveAction({ task, onArchive }: { task: Task; onArchive: (task: Task) => Promise<void> }) {
  const reason = archiveBlockReason(task);
  const trigger = (
    <Button
      size="icon"
      variant="ghost"
      className="size-7"
      disabled={Boolean(reason)}
      aria-label={`Archive task #${task.id}`}
      title={reason ? undefined : "Archive"}
    >
      <ArchiveIcon />
    </Button>
  );
  if (reason) {
    return (
      <Tooltip>
        <TooltipTrigger asChild>
          <span className="inline-flex">{trigger}</span>
        </TooltipTrigger>
        <TooltipContent>{reason}</TooltipContent>
      </Tooltip>
    );
  }
  return <ArchiveConfirmDialog count={1} trigger={trigger} onConfirm={() => onArchive(task)} />;
}

// TaskRow renders one row of the task table. Memoized so the per-second run-duration tick and
// the POLL_MS list refresh only re-render the rows whose data actually moved — a table page
// is 20 rows × (StatusBadge + Link + a Radix AlertDialog tree), far too heavy to rebuild
// wholesale on every parent render.
export const TaskRow = React.memo(function TaskRow({
  task,
  nowSec,
  canManage = true,
  onDelete,
  onControl,
  onRename,
  onTogglePinned,
  onArchive,
  selected,
  onSelectedChange,
}: {
  task: Task;
  nowSec: number;
  canManage?: boolean;
  onDelete: (id: string, options: DeleteTaskOptions) => Promise<void>;
  onControl: (id: string, action: "pause" | "resume") => Promise<void>;
  onRename: (task: Task, name: string) => Promise<void>;
  onTogglePinned: (task: Task) => Promise<void>;
  onArchive: (task: Task) => Promise<void>;
  selected: boolean;
  onSelectedChange: (id: string, checked: boolean) => void;
}) {
  const hasName = Boolean(task.name?.trim());
  const secondaryText = hasName ? task.description?.trim() : task.goal?.trim();
  const secondaryTooltip =
    hasName && task.goal?.trim() ? `${task.description}\nGoal: ${task.goal}` : secondaryText || undefined;
  const totalTokens = task.tokens ? (task.tokens.input_tokens ?? 0) + (task.tokens.output_tokens ?? 0) : 0;

  return (
    <TableRow className="group border-border/60" data-state={canManage && selected ? "selected" : undefined}>
      {canManage && (
        <TableCell className="pl-4!">
          <Checkbox
            checked={selected}
            onCheckedChange={(checked) => onSelectedChange(task.id, checked === true)}
            aria-label={`Select task ${task.id}`}
          />
        </TableCell>
      )}
      <TableCell className={canManage ? "min-w-0" : "min-w-0 pl-4!"}>
        <code
          className="bg-muted block max-w-full truncate rounded px-1.5 py-0.5 font-mono text-xs"
          title={task.id}
        >
          {task.id}
        </code>
      </TableCell>
      <TableCell className="min-w-0">
        <div className="flex min-w-0 flex-col gap-0.5">
          <div className="flex min-w-0 items-center gap-1.5">
            <TaskNameEditor task={task} canManage={canManage} onRename={onRename} />
            {task.active && <StarIcon className="size-3.5 shrink-0 fill-amber-400 text-amber-400" />}
            {taskIsPinned(task) && <PinIcon className="text-primary size-3.5 shrink-0" aria-label="Pinned" />}
            {task.category_name && (
              <Badge
                variant="secondary"
                className="h-4 max-w-32 shrink-0 overflow-hidden px-1.5 text-[10px] font-normal"
                title={task.category_name}
              >
                <span className="truncate">{task.category_name}</span>
              </Badge>
            )}
          </div>
          {secondaryText && (
            <span className="truncate text-xs text-muted-foreground" title={secondaryTooltip}>
              {secondaryText}
            </span>
          )}
        </div>
      </TableCell>
      <TableCell>
        <StatusBadge domain="task" value={task.status} dot />
      </TableCell>
      <TableCell className="text-muted-foreground text-center text-xs tabular-nums">
        {typeof task.goals_total === "number" && task.goals_total > 0 ? (
          `${task.goals_met ?? 0}/${task.goals_total}`
        ) : (
          <span className="text-muted-foreground">—</span>
        )}
      </TableCell>
      <TableCell className="text-center text-xs tabular-nums">
        {(() => {
          const f = task.findings;
          const total = f ? (f.critical ?? 0) + (f.high ?? 0) + (f.medium ?? 0) + (f.low ?? 0) : 0;
          if (!f || total === 0) return <span className="text-muted-foreground">0</span>;
          const seg = (n: number, cls: string) => <span className={n > 0 ? cls : "text-muted-foreground"}>{n}</span>;
          return (
            <span className="font-medium whitespace-nowrap" title="Critical / High / Medium / Low">
              {seg(f.critical ?? 0, "text-rose-600 dark:text-rose-400")}
              <span className="text-muted-foreground">/</span>
              {seg(f.high ?? 0, "text-red-600 dark:text-red-400")}
              <span className="text-muted-foreground">/</span>
              {seg(f.medium ?? 0, "text-amber-600 dark:text-amber-400")}
              <span className="text-muted-foreground">/</span>
              {seg(f.low ?? 0, "text-slate-600 dark:text-slate-400")}
            </span>
          );
        })()}
      </TableCell>
      <TableCell className="text-center text-xs tabular-nums">
        {task.in_flight && task.in_flight > 0 ? (
          <span className="text-foreground font-medium">{task.in_flight}</span>
        ) : (
          <span className="text-muted-foreground">0</span>
        )}
      </TableCell>
      <TableCell className="text-muted-foreground text-right text-xs whitespace-nowrap tabular-nums">
        {fmtTaskDateTime(task.created_unix)}
      </TableCell>
      <TableCell className="text-right text-xs whitespace-nowrap tabular-nums">
        {(() => {
          const secs = taskDuration(task, nowSec);
          if (secs <= 0) return <span className="text-muted-foreground">—</span>;
          return (
            <span className={task.status === "running" ? "text-foreground" : "text-muted-foreground"}>
              {fmtDuration(secs)}
            </span>
          );
        })()}
      </TableCell>
      <TableCell
        className="text-right text-xs whitespace-nowrap tabular-nums"
        title={
          task.tokens
            ? `Input ${fmtTokens(task.tokens.input_tokens ?? 0)} · Cache ${fmtTokens(task.tokens.cache_read_tokens ?? 0)} · Output ${fmtTokens(task.tokens.output_tokens ?? 0)}`
            : undefined
        }
      >
        {totalTokens > 0 ? (
          <span className="text-foreground">{fmtTokens(totalTokens)}</span>
        ) : (
          <span className="text-muted-foreground">—</span>
        )}
      </TableCell>
      <TableCell className="sticky right-0 z-10 bg-card pr-3! text-right group-hover:bg-muted group-data-[state=selected]:bg-muted">
        <div className="flex items-center justify-end gap-0">
          <Button size="icon" variant="ghost" className="size-7" asChild aria-label="View task details" title="Open">
            <Link href={`/function/tasks/detail?id=${encodeURIComponent(task.id)}`}>
              <EyeIcon />
            </Link>
          </Button>
          {canManage && (
            <>
              <TaskControlButton task={task} onControl={onControl} />
              <TaskPinAction task={task} onTogglePinned={onTogglePinned} />
              <TaskArchiveAction task={task} onArchive={onArchive} />
              <DeleteTaskDialog task={task} onDelete={onDelete} />
            </>
          )}
        </div>
      </TableCell>
    </TableRow>
  );
});
