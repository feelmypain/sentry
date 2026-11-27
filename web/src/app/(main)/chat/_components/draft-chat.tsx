"use client";

import * as React from "react";

import { Bot, LockIcon } from "lucide-react";
import { toast } from "sonner";

import { Badge } from "@/components/ui/badge";
import { Select, SelectContent, SelectGroup, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { api } from "@/lib/api";
import type { Agent, Conversation, LLMProfile } from "@/lib/types";

import { Composer, LLMProfileRow } from "./chat-composer";
import type { PendingDraft } from "./chat-helpers";

// DraftChat is the default right-pane view: a fresh chat (agent picker in the
// header, centered empty state, composer) with NO conversation created yet. The
// conversation is created lazily on the first send (ChatGPT-style), then the
// parent switches to the real ChatView.
export function DraftChat({
  agents,
  profiles,
  canUseChat = true,
  onStarted,
}: {
  agents: Agent[];
  profiles: LLMProfile[];
  canUseChat?: boolean;
  onStarted: (c: Conversation, pending?: PendingDraft) => void;
}) {
  const [agentKey, setAgentKey] = React.useState("");
  const [llmProfileId, setLlmProfileId] = React.useState<number | null>(null);
  const [input, setInput] = React.useState("");
  const [sending, setSending] = React.useState(false);
  const [uploading, setUploading] = React.useState(false);

  // default the agent to Auto once agents load.
  React.useEffect(() => {
    if (!agentKey && agents.some((a) => a.key === "auto")) setAgentKey("auto");
  }, [agentKey, agents]);

  const agent = agents.find((a) => a.key === agentKey);

  async function send() {
    const msg = input.trim();
    if (!msg || !agentKey || sending) return;
    setSending(true);
    try {
      const c = await api.createConversation(agentKey, "", llmProfileId);
      await api.sendConversationMessage(c.id, msg);
      onStarted(c);
    } catch (e) {
      toast.error("Send failed: " + (e as Error).message);
      setSending(false);
    }
  }

  // Attachments need a conversation to own the uploads dir (sessions/conv-<id>/),
  // and a draft has none yet — so picking a file CREATES the conversation, uploads
  // into it, then hands off to ChatView carrying the typed text + attachments (the
  // user sends from there). Mirrors the task main-agent console's upload, adapted to
  // the ChatGPT-style lazy-create flow.
  async function pickFiles(files: File[]) {
    if (files.length === 0 || !agentKey || uploading || sending) return;
    setUploading(true);
    try {
      const c = await api.createConversation(agentKey, "", llmProfileId);
      const r = await api.chatUpload("session", `conv-${c.id}`, files);
      onStarted(c, { input, attachments: r.attachments });
    } catch (e) {
      toast.error("Upload failed: " + (e as Error).message);
      setUploading(false);
    }
  }

  const agentPicker = (
    <Select value={agentKey} onValueChange={setAgentKey}>
      <SelectTrigger className="w-full sm:w-40">
        <SelectValue placeholder="Select agent…" />
      </SelectTrigger>
      <SelectContent>
        <SelectGroup>
          {agents.map((a) => (
            <SelectItem key={a.key} value={a.key}>
              <span className="flex items-center gap-2">
                <Bot className="size-3.5" />
                {a.name}
                {!a.builtin && (
                  <Badge variant="outline" className="px-1 py-0 text-[9px]">
                    Custom
                  </Badge>
                )}
              </span>
            </SelectItem>
          ))}
        </SelectGroup>
      </SelectContent>
    </Select>
  );

  return (
    <>
      {/* empty / landing state fills the panel */}
      <div className="flex min-h-0 flex-1 flex-col items-center justify-center gap-2 px-4 text-center">
        <div className="bg-primary/10 flex size-12 items-center justify-center rounded-full">
          <Bot className="text-primary size-6" />
        </div>
        <div className="text-base font-semibold tracking-tight">
          {canUseChat ? `Chat with ${agent?.name ?? "Agent"}` : "Chat transcripts"}
        </div>
        <p className="text-muted-foreground max-w-md text-xs">
          {canUseChat
            ? agent?.description || "Ask questions, inspect findings, or run ad-hoc checks with this agent."
            : "Select an existing conversation from the sidebar to read its transcript."}
        </p>
      </div>

      {canUseChat ? (
        <>
          <Composer
            value={input}
            onChange={setInput}
            onSend={() => void send()}
            disabled={sending || uploading || !agentKey}
            placeholder="Message the agent, @ to mention records…"
            leftSlot={agentPicker}
            onPickFiles={(files) => void pickFiles(files)}
            uploading={uploading}
          />
          <LLMProfileRow
            profiles={profiles}
            selected={llmProfileId}
            onChange={setLlmProfileId}
            disabled={sending || uploading}
          />
        </>
      ) : (
        <div className="flex items-center gap-2 border-t bg-muted/30 px-4 py-3 text-muted-foreground text-xs">
          <LockIcon className="size-3.5 shrink-0" />
          <span>
            Read-only access. Requires the <span className="font-mono">chat:use</span> permission to start or send
            messages.
          </span>
        </div>
      )}
    </>
  );
}
