"use client";

import * as React from "react";

import {
  Bot,
  ChevronRightIcon,
  ListChecksIcon,
  Loader2Icon,
  MoreHorizontalIcon,
  PencilIcon,
  PinIcon,
  PinOffIcon,
  PlusIcon,
  Trash2Icon,
} from "lucide-react";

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
import { Checkbox } from "@/components/ui/checkbox";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { ScrollArea } from "@/components/ui/scroll-area";
import { Select, SelectContent, SelectGroup, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Spinner } from "@/components/ui/spinner";
import { fmtShortDateTime } from "@/lib/format";
import type { Agent, Conversation } from "@/lib/types";
import { cn } from "@/lib/utils";

import { type AgentGroup, conversationIsPinned } from "./chat-helpers";

// ConversationItem is one row in the left rail: title, agent subtitle, inline
// rename, pin marker, and a compact action menu. Rows nested under an agent
// group drop the agent subtitle (showAgent=false) — the header already says it.
const ConversationItem = React.memo(function ConversationItem({
  conv,
  agent,
  showAgent = true,
  canUseChat = true,
  active,
  renaming,
  renameText,
  onSelect,
  onStartRename,
  onRenameText,
  onCommitRename,
  onCancelRename,
  onTogglePinned,
  onDelete,
  selectionMode,
  selectedForDelete,
  onSelectedForDeleteChange,
}: {
  conv: Conversation;
  agent?: Agent;
  showAgent?: boolean;
  canUseChat?: boolean;
  active: boolean;
  renaming: boolean;
  renameText: string;
  onSelect: (id: number) => void;
  onStartRename: (conversation: Conversation) => void;
  onRenameText: (v: string) => void;
  onCommitRename: (id: number, title: string) => void;
  onCancelRename: () => void;
  onTogglePinned: (conversation: Conversation) => void;
  onDelete: (id: number) => void;
  selectionMode: boolean;
  selectedForDelete: boolean;
  onSelectedForDeleteChange: (id: number, checked: boolean) => void;
}) {
  const [deleteOpen, setDeleteOpen] = React.useState(false);
  const renameInputRef = React.useRef<HTMLInputElement>(null);
  const cancelRenameRef = React.useRef(false);
  const pinned = conversationIsPinned(conv);

  React.useEffect(() => {
    if (!renaming) return;
    cancelRenameRef.current = false;
    renameInputRef.current?.focus();
    renameInputRef.current?.select();
  }, [renaming]);

  return (
    <div
      className={cn(
        "group flex min-w-0 items-center gap-1 rounded-md pr-1 transition-colors",
        active ? "bg-accent text-accent-foreground" : "hover:bg-accent/50",
      )}
    >
      {selectionMode && (
        <Checkbox
          checked={selectedForDelete}
          onCheckedChange={(checked) => onSelectedForDeleteChange(conv.id, checked === true)}
          aria-label={`Select conversation “${conv.title || "New chat"}”`}
          className="ml-1 shrink-0"
        />
      )}
      {renaming ? (
        <input
          ref={renameInputRef}
          value={renameText}
          onChange={(e) => onRenameText(e.target.value)}
          onBlur={() => {
            if (!cancelRenameRef.current) onCommitRename(conv.id, renameText);
          }}
          onKeyDown={(e) => {
            if (e.key === "Enter") onCommitRename(conv.id, renameText);
            if (e.key === "Escape") {
              e.preventDefault();
              cancelRenameRef.current = true;
              onCancelRename();
            }
          }}
          className="border-input bg-background min-w-0 flex-1 rounded-md border px-2 py-1 text-sm"
        />
      ) : (
        <button
          type="button"
          onClick={() => onSelect(conv.id)}
          onDoubleClick={canUseChat ? () => onStartRename(conv) : undefined}
          title={canUseChat ? "Double-click to rename" : undefined}
          className="min-w-0 flex-1 rounded-md px-2 py-1.5 text-left"
        >
          <div className="flex min-w-0 items-center gap-1.5">
            {pinned && <PinIcon className="text-primary size-3 shrink-0" aria-label="Pinned" />}
            <div className="truncate text-sm">{conv.title || "New chat"}</div>
            {conv.running ? (
              <Badge variant="secondary" className="shrink-0 gap-1" title="Agent is running">
                <Spinner className="size-3" aria-hidden="true" />
                Running
              </Badge>
            ) : null}
          </div>
          <div className="text-muted-foreground flex min-w-0 items-center gap-1 text-[11px]">
            {showAgent && (
              <>
                <Bot className="size-3 shrink-0" />
                <span className="min-w-0 truncate">{agent?.name ?? conv.agent_key}</span>
                <span className="shrink-0">·</span>
              </>
            )}
            <span className="shrink-0">{fmtShortDateTime(conv.created_at)}</span>
            <span className="shrink-0 opacity-60">#{conv.id}</span>
          </div>
        </button>
      )}
      {canUseChat && (
        <>
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button
                variant="ghost"
                size="icon-sm"
                className="text-muted-foreground shrink-0"
                aria-label={`Manage conversation “${conv.title || "New chat"}”`}
              >
                <MoreHorizontalIcon />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
              <DropdownMenuGroup>
                <DropdownMenuItem onSelect={() => onStartRename(conv)}>
                  <PencilIcon />
                  Rename
                </DropdownMenuItem>
                <DropdownMenuItem onSelect={() => onTogglePinned(conv)}>
                  {pinned ? <PinOffIcon /> : <PinIcon />}
                  {pinned ? "Unpin" : "Pin"}
                </DropdownMenuItem>
              </DropdownMenuGroup>
              <DropdownMenuSeparator />
              <DropdownMenuGroup>
                <DropdownMenuItem variant="destructive" onSelect={() => setDeleteOpen(true)}>
                  <Trash2Icon />
                  Delete
                </DropdownMenuItem>
              </DropdownMenuGroup>
            </DropdownMenuContent>
          </DropdownMenu>
          <AlertDialog open={deleteOpen} onOpenChange={setDeleteOpen}>
            <AlertDialogContent>
              <AlertDialogHeader>
                <AlertDialogTitle>Delete conversation “{conv.title || "New chat"}”?</AlertDialogTitle>
                <AlertDialogDescription>This action cannot be undone.</AlertDialogDescription>
              </AlertDialogHeader>
              <AlertDialogFooter>
                <AlertDialogCancel>Cancel</AlertDialogCancel>
                <AlertDialogAction onClick={() => onDelete(conv.id)}>Delete</AlertDialogAction>
              </AlertDialogFooter>
            </AlertDialogContent>
          </AlertDialog>
        </>
      )}
    </div>
  );
});

// AgentGroupHeader is the sticky, clickable divider above one agent's rows:
// collapse chevron, agent name, a running marker, and the row count.
function AgentGroupHeader({
  group,
  collapsed,
  hasActive,
  onToggle,
}: {
  group: AgentGroup;
  collapsed: boolean;
  hasActive: boolean;
  onToggle: (key: string) => void;
}) {
  return (
    <button
      type="button"
      onClick={() => onToggle(group.key)}
      aria-expanded={!collapsed}
      title={collapsed ? `Expand “${group.name}”` : `Collapse “${group.name}”`}
      className={cn(
        "sticky top-0 z-10 flex min-w-0 items-center gap-1.5 rounded-md bg-card px-1.5 py-1 text-left font-medium text-[11px] transition-colors hover:bg-accent/50",
        collapsed && hasActive ? "text-foreground" : "text-muted-foreground",
      )}
    >
      <ChevronRightIcon className={cn("size-3 shrink-0 transition-transform", !collapsed && "rotate-90")} />
      <Bot className="size-3 shrink-0" />
      <span className="min-w-0 flex-1 truncate">{group.name}</span>
      {collapsed && hasActive && (
        <span className="size-1.5 shrink-0 rounded-full bg-primary" title="The active conversation is in this group" />
      )}
      {group.runningCount > 0 && (
        <Spinner className="size-3 shrink-0" aria-label={`${group.runningCount} conversations running`} />
      )}
      <span className="shrink-0 tabular-nums opacity-60">{group.conversations.length}</span>
    </button>
  );
}

export interface AgentFilterOption {
  key: string;
  name: string;
  count: number;
}

export function ConversationSidebar({
  canUseChat = true,
  totalCount,
  filteredCount,
  conversationCountLabel,
  agentFilter,
  agentFilterOptions,
  onChangeAgentFilter,
  selectionMode,
  onEnterSelectionMode,
  onExitSelectionMode,
  headerChecked,
  onToggleAllConversations,
  selectedConversationCount,
  selectedConversationIds,
  onToggleConversationSelected,
  bulkDeleteOpen,
  onBulkDeleteOpenChange,
  bulkDeleting,
  onDeleteSelectedConversations,
  pinnedConversations,
  agentGroups,
  agentByKey,
  selectedId,
  onSelectConversation,
  renamingId,
  renameText,
  onStartRename,
  onRenameText,
  onCommitRename,
  onCancelRename,
  onTogglePinned,
  onDelete,
  collapsedAgents,
  onToggleAgentCollapsed,
  hasMoreVisible,
  onLoadMore,
}: {
  canUseChat?: boolean;
  totalCount: number;
  filteredCount: number;
  conversationCountLabel: string;
  agentFilter: string | null;
  agentFilterOptions: AgentFilterOption[];
  onChangeAgentFilter: (key: string | null) => void;
  selectionMode: boolean;
  onEnterSelectionMode: () => void;
  onExitSelectionMode: () => void;
  headerChecked: boolean | "indeterminate";
  onToggleAllConversations: (checked: boolean) => void;
  selectedConversationCount: number;
  selectedConversationIds: Set<number>;
  onToggleConversationSelected: (id: number, checked: boolean) => void;
  bulkDeleteOpen: boolean;
  onBulkDeleteOpenChange: (open: boolean) => void;
  bulkDeleting: boolean;
  onDeleteSelectedConversations: () => Promise<void>;
  pinnedConversations: Conversation[];
  agentGroups: AgentGroup[];
  agentByKey: Map<string, Agent>;
  selectedId: number | null;
  onSelectConversation: (id: number | null) => void;
  renamingId: number | null;
  renameText: string;
  onStartRename: (conversation: Conversation) => void;
  onRenameText: (value: string) => void;
  onCommitRename: (id: number, title: string) => void;
  onCancelRename: () => void;
  onTogglePinned: (conversation: Conversation) => void;
  onDelete: (id: number) => void;
  collapsedAgents: Set<string>;
  onToggleAgentCollapsed: (key: string) => void;
  hasMoreVisible: boolean;
  onLoadMore: () => void;
}) {
  return (
    <>
      <div className="bg-card flex flex-col overflow-hidden rounded-lg border">
        <div className="flex flex-col gap-2 border-b p-2">
          {canUseChat && (
            <Button size="sm" className="w-full" onClick={() => onSelectConversation(null)}>
              <PlusIcon /> New chat
            </Button>
          )}
          <Select
            value={agentFilter === null ? "all" : `agent:${agentFilter}`}
            onValueChange={(value) => onChangeAgentFilter(value === "all" ? null : value.slice(6))}
            disabled={bulkDeleting}
          >
            <SelectTrigger size="sm" className="w-full min-w-0" aria-label="Filter conversations by agent">
              <Bot />
              <SelectValue placeholder="All agents" />
            </SelectTrigger>
            <SelectContent>
              <SelectGroup>
                <SelectItem value="all">All agents</SelectItem>
                {agentFilterOptions.map((agent) => (
                  <SelectItem key={agent.key} value={`agent:${agent.key}`}>
                    {agent.name} ({agent.count})
                  </SelectItem>
                ))}
              </SelectGroup>
            </SelectContent>
          </Select>
          {totalCount > 0 &&
            (canUseChat && selectionMode ? (
              <div className="flex items-center gap-2 px-1">
                <Checkbox
                  checked={headerChecked}
                  onCheckedChange={(checked) => onToggleAllConversations(checked === true)}
                  aria-label="Select all conversations in the current filter"
                  disabled={filteredCount === 0 || bulkDeleting}
                />
                <span className="text-muted-foreground min-w-0 flex-1 text-xs tabular-nums">
                  {selectedConversationCount > 0 ? `${selectedConversationCount} selected` : conversationCountLabel}
                </span>
                {selectedConversationCount > 0 && (
                  <Button
                    size="sm"
                    variant="destructive"
                    disabled={bulkDeleting}
                    onClick={() => onBulkDeleteOpenChange(true)}
                  >
                    <Trash2Icon data-icon="inline-start" />
                    Delete
                  </Button>
                )}
                <Button size="sm" variant="ghost" onClick={onExitSelectionMode}>
                  Done
                </Button>
              </div>
            ) : (
              <div className="flex items-center gap-2 px-1">
                <span className="text-muted-foreground min-w-0 flex-1 text-xs tabular-nums">
                  {conversationCountLabel}
                </span>
                {canUseChat && (
                  <Button
                    size="sm"
                    variant="ghost"
                    className="text-muted-foreground"
                    onClick={onEnterSelectionMode}
                    disabled={filteredCount === 0}
                  >
                    <ListChecksIcon data-icon="inline-start" />
                    Select
                  </Button>
                )}
              </div>
            ))}
        </div>
        <ScrollArea
          key={agentFilter === null ? "all" : `agent:${agentFilter}`}
          type="auto"
          className="min-h-0 min-w-0 flex-1 [&_[data-slot=scroll-area-viewport]>div]:block!"
        >
          <div className="flex min-w-0 flex-col gap-0.5 p-2">
            {filteredCount === 0 && (
              <p className="text-muted-foreground px-2 py-6 text-center text-xs">
                {agentFilter === null ? "No chats yet." : "No chats for this agent."}
              </p>
            )}
            {pinnedConversations.map((c) => (
              <ConversationItem
                key={c.id}
                conv={c}
                agent={agentByKey.get(c.agent_key)}
                canUseChat={canUseChat}
                active={selectedId === c.id}
                renaming={canUseChat && renamingId === c.id}
                renameText={renamingId === c.id ? renameText : ""}
                onSelect={onSelectConversation}
                onStartRename={onStartRename}
                onRenameText={onRenameText}
                onCommitRename={onCommitRename}
                onCancelRename={onCancelRename}
                onTogglePinned={onTogglePinned}
                onDelete={onDelete}
                selectionMode={canUseChat && selectionMode}
                selectedForDelete={selectedConversationIds.has(c.id)}
                onSelectedForDeleteChange={onToggleConversationSelected}
              />
            ))}
            {agentGroups.map((group) => {
              const collapsed = collapsedAgents.has(group.key);
              return (
                <React.Fragment key={group.key}>
                  <AgentGroupHeader
                    group={group}
                    collapsed={collapsed}
                    hasActive={group.conversations.some((c) => c.id === selectedId)}
                    onToggle={onToggleAgentCollapsed}
                  />
                  {!collapsed &&
                    group.conversations.map((c) => (
                      <ConversationItem
                        key={c.id}
                        conv={c}
                        agent={agentByKey.get(c.agent_key)}
                        showAgent={false}
                        canUseChat={canUseChat}
                        active={selectedId === c.id}
                        renaming={canUseChat && renamingId === c.id}
                        renameText={renamingId === c.id ? renameText : ""}
                        onSelect={onSelectConversation}
                        onStartRename={onStartRename}
                        onRenameText={onRenameText}
                        onCommitRename={onCommitRename}
                        onCancelRename={onCancelRename}
                        onTogglePinned={onTogglePinned}
                        onDelete={onDelete}
                        selectionMode={canUseChat && selectionMode}
                        selectedForDelete={selectedConversationIds.has(c.id)}
                        onSelectedForDeleteChange={onToggleConversationSelected}
                      />
                    ))}
                </React.Fragment>
              );
            })}
            {hasMoreVisible && (
              <Button type="button" variant="ghost" size="sm" className="mt-1 w-full" onClick={onLoadMore}>
                Load more
              </Button>
            )}
          </div>
        </ScrollArea>
      </div>
      <AlertDialog open={bulkDeleteOpen} onOpenChange={onBulkDeleteOpenChange}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Delete {selectedConversationCount} conversations?</AlertDialogTitle>
            <AlertDialogDescription>
              Deletes all messages and run logs for these conversations. This cannot be undone.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={bulkDeleting}>Cancel</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={bulkDeleting || selectedConversationCount === 0}
              onClick={(event) => {
                event.preventDefault();
                void onDeleteSelectedConversations();
              }}
            >
              {bulkDeleting && <Loader2Icon data-icon="inline-start" className="animate-spin" />}
              {bulkDeleting ? "Deleting…" : "Delete"}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  );
}
