"use client";

import * as React from "react";

import { ArrowUpIcon, Loader2Icon, PaperclipIcon, SquareIcon, Trash2Icon, XIcon } from "lucide-react";

import { MentionTextarea } from "@/components/mention-textarea";
import { TodoPopover } from "@/components/todo-popover";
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
import { InputGroup, InputGroupAddon, InputGroupButton } from "@/components/ui/input-group";
import { Spinner } from "@/components/ui/spinner";
import { Textarea } from "@/components/ui/textarea";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { api } from "@/lib/api";
import { shouldSubmitOnKey, useChatSendMode } from "@/lib/chat-send-mode";
import { fmtBytes } from "@/lib/format";
import { isBtwCommand } from "@/lib/side-questions";
import { taskAssetSourceLabel, taskAssetTypeLabel } from "@/lib/task-assets";
import type { ChatAttachment, IntentAsset, Session } from "@/lib/types";
import { cn } from "@/lib/utils";

import { MAX_WORKER_MESSAGE_CHARS, truncateWorkerAssetLabel, workerMessageCharCount } from "./session-helpers";

export function WorkerAssetBadge({ assets }: { assets: IntentAsset[] }) {
  const displayAssets = assets.filter(
    (asset) => asset.type === "root_domain" || asset.type === "subdomain" || asset.type === "ip",
  );
  if (displayAssets.length === 0) return null;

  const first = displayAssets[0];
  const firstRawLabel = first.label.trim() || `#${first.asset_id}`;
  const firstLabel = truncateWorkerAssetLabel(firstRawLabel);
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Badge variant="outline" className="max-w-60 shrink-0 font-normal" title={firstRawLabel}>
          <span className="truncate">Current asset: {firstLabel}</span>
          {displayAssets.length > 1 && <span className="shrink-0 tabular-nums">+{displayAssets.length - 1}</span>}
        </Badge>
      </TooltipTrigger>
      <TooltipContent side="right" align="start" className="max-w-sm">
        <div className="flex flex-col gap-2">
          {displayAssets.map((asset) => (
            <div key={`${asset.intent_id}-${asset.asset_id}`} className="min-w-0">
              <div className="break-all font-mono text-xs">{asset.label.trim() || `#${asset.asset_id}`}</div>
              <div className="mt-0.5 text-xs text-muted-foreground">
                {taskAssetTypeLabel(asset.type)} · {taskAssetSourceLabel(asset.source)}
                {asset.inherited ? ` · source task #${asset.source_task_id}` : ""}
              </div>
              <div className="mt-0.5 [overflow-wrap:anywhere] text-xs">{asset.source_summary}</div>
            </div>
          ))}
        </div>
      </TooltipContent>
    </Tooltip>
  );
}

export function SessionComposer({
  taskId,
  active,
  isMain,
  mainBusy,
  input,
  onInputChange,
  sending,
  stopping,
  attachments,
  uploading,
  fileInputRef,
  onPickFiles,
  onRemoveAttachment,
  onSendMain,
  onStopMain,
  workerMessage,
  onWorkerMessageChange,
  workerMessageSending,
  controllingIntent,
  onSendWorkerChat,
  onControlWorker,
  latestTodoSeq,
}: {
  taskId: string;
  active: Session;
  isMain: boolean;
  mainBusy: boolean;
  input: string;
  onInputChange: (v: string) => void;
  sending: boolean;
  stopping: boolean;
  attachments: ChatAttachment[];
  uploading: boolean;
  fileInputRef: React.RefObject<HTMLInputElement | null>;
  onPickFiles: (files: FileList | null) => Promise<void>;
  onRemoveAttachment: (path: string) => void;
  onSendMain: () => void;
  onStopMain: () => void;
  workerMessage: string;
  onWorkerMessageChange: (v: string) => void;
  workerMessageSending: boolean;
  controllingIntent: string | null;
  onSendWorkerChat: () => void;
  onControlWorker: (session: Session, action: "pause" | "resume") => Promise<void>;
  latestTodoSeq: number | null;
}) {
  // The send keybinding is determined by system settings (localStorage); default is Enter to send.
  const sendMode = useChatSendMode();

  if (isMain) {
    return (
      <div className="border-t p-3">
        {attachments.length > 0 && (
          <div className="mb-2 flex flex-wrap gap-1.5">
            {attachments.map((a) => (
              <div
                key={a.path}
                className="flex items-center gap-1.5 rounded-md border bg-muted/50 px-2 py-1 text-xs"
                title={a.path}
              >
                <PaperclipIcon className="size-3 shrink-0 text-primary" />
                <span className="max-w-[160px] truncate">{a.name}</span>
                <span className="text-muted-foreground">{fmtBytes(a.size)}</span>
                <button
                  type="button"
                  className="ml-0.5 text-muted-foreground hover:text-foreground"
                  onClick={() => onRemoveAttachment(a.path)}
                  title="Remove"
                >
                  <XIcon className="size-3" />
                </button>
              </div>
            ))}
          </div>
        )}
        <input
          ref={fileInputRef}
          type="file"
          multiple
          className="hidden"
          onChange={(e) => void onPickFiles(e.target.files)}
        />
        <InputGroup className="min-h-9 has-disabled:opacity-100">
          <MentionTextarea
            inputGroup
            rows={1}
            aria-label="Message the Main Agent"
            placeholder={
              mainBusy
                ? "Main Agent is running. Type /btw for a side question…"
                : "Message Main Agent, @ to mention findings or assets…"
            }
            value={input}
            disabled={sending}
            onValueChange={onInputChange}
            onKeyDown={(e) => {
              if (!shouldSubmitOnKey(e, sendMode)) return;
              e.preventDefault();
              onSendMain();
            }}
            className="max-h-36 min-h-9 overflow-y-auto"
          />
          <InputGroupAddon align="block-end">
            <InputGroupButton
              size="icon-xs"
              variant="ghost"
              onClick={() => fileInputRef.current?.click()}
              disabled={mainBusy || uploading}
              title="Upload file"
              aria-label="Upload file"
            >
              {uploading ? <Loader2Icon className="animate-spin" /> : <PaperclipIcon />}
            </InputGroupButton>
            {mainBusy && isBtwCommand(input) && (
              <InputGroupButton size="icon-xs" onClick={onSendMain} aria-label="Send side-channel question">
                <ArrowUpIcon />
              </InputGroupButton>
            )}
            {mainBusy ? (
              <InputGroupButton
                className="ml-auto"
                size="icon-xs"
                variant="destructive"
                onClick={onStopMain}
                disabled={stopping}
                title="Stop current execution"
                aria-label="Stop current execution"
              >
                {stopping ? <Loader2Icon className="animate-spin" /> : <SquareIcon />}
              </InputGroupButton>
            ) : (
              <InputGroupButton
                className="ml-auto"
                size="icon-xs"
                variant="default"
                onClick={onSendMain}
                disabled={(!input.trim() && attachments.length === 0) || sending}
                title="Send message"
                aria-label="Send message"
              >
                {sending ? <Loader2Icon className="animate-spin" /> : <ArrowUpIcon />}
              </InputGroupButton>
            )}
          </InputGroupAddon>
        </InputGroup>
      </div>
    );
  }

  if (active.role === "worker" && !active.inherited && (active.status === "running" || active.status === "paused")) {
    const charCount = workerMessageCharCount(workerMessage);
    return (
      <div className="border-t p-3">
        <InputGroup className="min-h-9 has-disabled:opacity-100">
          <MentionTextarea
            inputGroup
            rows={1}
            aria-label={`Message Worker #${active.intent_id}`}
            placeholder={`Message Worker #${active.intent_id}, @ to mention records…`}
            value={workerMessage}
            onValueChange={onWorkerMessageChange}
            onKeyDown={(event) => {
              if (!shouldSubmitOnKey(event, sendMode)) return;
              event.preventDefault();
              onSendWorkerChat();
            }}
            disabled={workerMessageSending}
            aria-invalid={charCount > MAX_WORKER_MESSAGE_CHARS}
            className="max-h-36 min-h-9 overflow-y-auto"
          />
          <InputGroupAddon align="block-end">
            <span
              className={cn(
                "px-1 text-[10px] tabular-nums text-muted-foreground",
                charCount > MAX_WORKER_MESSAGE_CHARS && "text-destructive",
              )}
            >
              {charCount}/{MAX_WORKER_MESSAGE_CHARS}
            </span>
            {active.status === "running" && isBtwCommand(workerMessage) && (
              <InputGroupButton size="icon-xs" onClick={onSendWorkerChat} aria-label="Send side-channel question">
                <ArrowUpIcon />
              </InputGroupButton>
            )}
            {active.status === "running" ? (
              <InputGroupButton
                className="ml-auto"
                size="icon-xs"
                variant="destructive"
                onClick={() => void onControlWorker(active, "pause")}
                disabled={controllingIntent === active.intent_id}
                title="Pause current Worker"
                aria-label="Pause current Worker"
              >
                {controllingIntent === active.intent_id ? <Loader2Icon className="animate-spin" /> : <SquareIcon />}
              </InputGroupButton>
            ) : (
              <>
                <InputGroupButton
                  className="ml-auto"
                  size="xs"
                  variant="ghost"
                  onClick={() => void onControlWorker(active, "resume")}
                  disabled={controllingIntent === active.intent_id || workerMessageSending}
                  title="Resume without sending a message"
                  aria-label="Resume"
                >
                  {controllingIntent === active.intent_id ? (
                    <Loader2Icon className="animate-spin" />
                  ) : (
                    "Resume"
                  )}
                </InputGroupButton>
                <InputGroupButton
                  size="icon-xs"
                  variant="default"
                  onClick={onSendWorkerChat}
                  disabled={workerMessageSending || !workerMessage.trim() || charCount > MAX_WORKER_MESSAGE_CHARS}
                  title="Send message"
                  aria-label="Send message"
                >
                  {workerMessageSending ? <Spinner /> : <ArrowUpIcon />}
                </InputGroupButton>
              </>
            )}
          </InputGroupAddon>
        </InputGroup>
      </div>
    );
  }

  return (
    <div className="flex items-center border-t px-4 py-2">
      <TodoPopover
        seq={latestTodoSeq}
        fetchDetail={(seq) => api.activityDetail(seq, taskId).then((r) => r.detail ?? "")}
      />
    </div>
  );
}

export function SessionDialogs({
  cancelIntent,
  cancelReason,
  deleteMode,
  controllingIntent,
  onCloseCancel,
  onCancelReasonChange,
  onDeleteModeChange,
  onConfirmCancel,
  confirmNewMain,
  creatingMain,
  onCloseNewMain,
  onConfirmNewMain,
}: {
  cancelIntent: Session | null;
  cancelReason: string;
  deleteMode: "soft" | "hard";
  controllingIntent: string | null;
  onCloseCancel: () => void;
  onCancelReasonChange: (value: string) => void;
  onDeleteModeChange: (mode: "soft" | "hard") => void;
  onConfirmCancel: () => void;
  confirmNewMain: boolean;
  creatingMain: boolean;
  onCloseNewMain: () => void;
  onConfirmNewMain: () => void;
}) {
  return (
    <>
      <AlertDialog
        open={cancelIntent !== null}
        onOpenChange={(open) => {
          if (!open) onCloseCancel();
        }}
      >
        <AlertDialogContent className="max-w-[min(32rem,calc(100vw-2rem))]">
          <AlertDialogHeader>
            <AlertDialogTitle>Delete Worker #{cancelIntent?.intent_id}?</AlertDialogTitle>
            <AlertDialogDescription className="break-words whitespace-normal">
              {deleteMode === "hard"
                ? "Permanently removes this intent and any downstream nodes supported only by it. Shared nodes, goals, and the task root are kept. This cannot be undone."
                : "Marks this intent deleted and records your reason while keeping its transcript, facts, and findings. The planner will re-plan."}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <div className="grid gap-3 py-1">
            <div className="grid grid-cols-2 gap-2">
              <button
                type="button"
                onClick={() => onDeleteModeChange("soft")}
                className={cn(
                  "rounded-md border px-3 py-2 text-left text-sm transition-colors",
                  deleteMode === "soft" ? "border-primary bg-primary/5" : "hover:bg-accent",
                )}
              >
                <div className="font-medium">Soft delete</div>
                <div className="text-xs text-muted-foreground">Keeps history and findings</div>
              </button>
              <button
                type="button"
                onClick={() => onDeleteModeChange("hard")}
                className={cn(
                  "rounded-md border px-3 py-2 text-left text-sm transition-colors",
                  deleteMode === "hard" ? "border-destructive bg-destructive/5" : "hover:bg-accent",
                )}
              >
                <div className="font-medium">Hard delete</div>
                <div className="text-xs text-muted-foreground">Permanent cascade removal</div>
              </button>
            </div>
            <div className="grid gap-2">
              <label htmlFor="cancel-reason" className="text-sm font-medium">
                Reason (required)
              </label>
              <Textarea
                id="cancel-reason"
                value={cancelReason}
                onChange={(e) => onCancelReasonChange(e.target.value)}
                placeholder="e.g. Wrong scope, target unreachable, or duplicate intent"
                rows={3}
                autoFocus
              />
            </div>
          </div>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={!cancelIntent || controllingIntent !== null || !cancelReason.trim()}
              onClick={onConfirmCancel}
            >
              {controllingIntent ? <Loader2Icon className="animate-spin" /> : <Trash2Icon />}
              {deleteMode === "hard" ? "Delete permanently" : "Delete"}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      <AlertDialog open={confirmNewMain} onOpenChange={(open) => !open && onCloseNewMain()}>
        <AlertDialogContent className="max-w-[min(32rem,calc(100vw-2rem))]">
          <AlertDialogHeader>
            <AlertDialogTitle>Start a new session?</AlertDialogTitle>
            <AlertDialogDescription className="break-words whitespace-normal">
              Archives the current chat and starts the Main Agent with a fresh context. Task graph, assets, and goals
              stay intact.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={creatingMain}>Cancel</AlertDialogCancel>
            <AlertDialogAction disabled={creatingMain} onClick={onConfirmNewMain}>
              {creatingMain ? "Starting…" : "Start new session"}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  );
}
