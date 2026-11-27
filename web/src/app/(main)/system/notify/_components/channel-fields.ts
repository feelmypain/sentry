// Channel field tables and utilities for parsing config values.
//
// Kept separate from the page because this file is **data**, not view: it describes
// which fields each channel has, which control each one should use, and the
// two-way conversion between form text and config values (JSON).
// With this in its own file, adding a channel only means editing here — the page
// itself doesn't have to change.
// Display names and blurbs for the channel types. These live on the frontend because
// they only affect copy; the backend doesn't need to know about them.
export const KIND_LABEL: Record<string, string> = {
  dingtalk: "DingTalk",
  feishu: "Feishu",
  wecom: "WeCom",
  webhook: "Generic Webhook",
  telegram: "Telegram",
  email: "Email",
};

// Config field definitions for each channel.
//
// A frontend field table is kept here deliberately, rather than having the backend
// push down a schema: the backend only handles Validate (required/format), while the
// UI needs layout and control types — the two are concerned with different things.
// The only coupling point is secret_keys — which fields should render as password
// boxes is supplied by the backend, because only the channel implementation knows
// which values count as credentials (for WeCom the entire Webhook is the credential,
// whereas for DingTalk it's only one of the secrets). When adding a channel, a missing
// entry here just leaves the form blank; it won't fail silently (hasFields below warns).
export type FieldKind = "text" | "password" | "number" | "select" | "textarea" | "switch" | "kv" | "list";
export interface FieldDef {
  key: string;
  label: string;
  kind: FieldKind;
  placeholder?: string;
  help?: string;
  options?: { value: string; label: string }[];
}
export const CHANNEL_FIELDS: Record<string, FieldDef[]> = {
  dingtalk: [
    {
      key: "webhook",
      label: "Webhook URL",
      kind: "text",
      placeholder: "https://oapi.dingtalk.com/robot/send?access_token=...",
    },
    {
      key: "secret",
      label: "Signing secret",
      kind: "password",
      help: "Required only when the bot uses signed requests.",
    },
  ],
  feishu: [
    {
      key: "webhook",
      label: "Webhook URL",
      kind: "text",
      placeholder: "https://open.feishu.cn/open-apis/bot/v2/hook/...",
    },
    {
      key: "secret",
      label: "Signature secret",
      kind: "password",
      help: "Required only when signature verification is enabled on the bot.",
    },
  ],
  wecom: [
    {
      key: "webhook",
      label: "Webhook URL",
      kind: "text",
      placeholder: "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=...",
    },
  ],
  webhook: [
    { key: "url", label: "Target URL", kind: "text", placeholder: "https://your-endpoint.example.com/hook" },
    {
      key: "method",
      label: "Request method",
      kind: "select",
      options: [
        { value: "POST", label: "POST (with body)" },
        { value: "PUT", label: "PUT (with body)" },
        { value: "PATCH", label: "PATCH (with body)" },
        { value: "GET", label: "GET (no body)" },
      ],
    },
    {
      key: "headers",
      label: "Custom headers",
      kind: "kv",
      help: "One KEY=VALUE per line, for example Authorization=Bearer token.",
    },
    {
      key: "body_template",
      label: "Body template",
      kind: "textarea",
      help:
        "Leave empty for the default JSON payload. Supports Go template variables ({{.Title}}, {{.Batch}}, {{.Count}}, {{.HomeURL}}, {{.SentAt}}) " +
        "and range .Items (.Name, .VulnClass, .Severity, .Summary, .Assets, .DetailURL, .StatusLabel). Use {{json .Field}} inside JSON strings.",
    },
  ],
  telegram: [
    { key: "bot_token", label: "Bot token", kind: "password", placeholder: "123456:ABC-DEF..." },
    { key: "chat_id", label: "Chat ID", kind: "text", placeholder: "-1001234567890" },
    {
      key: "base_url",
      label: "API URL",
      kind: "text",
      placeholder: "https://api.telegram.org",
      help: "Leave empty for api.telegram.org, or enter a self-hosted Bot API endpoint.",
    },
  ],
  email: [
    { key: "host", label: "SMTP server", kind: "text", placeholder: "smtp.example.com" },
    {
      key: "port",
      label: "Port",
      kind: "number",
      placeholder: "587",
      help: "Use 587 for STARTTLS or 465 with implicit TLS.",
    },
    { key: "username", label: "Username", kind: "text" },
    { key: "password", label: "Password or app password", kind: "password" },
    { key: "from", label: "From", kind: "text", placeholder: "sentry@example.com" },
    { key: "to", label: "To", kind: "list", help: "Separate multiple addresses with commas." },
    {
      key: "tls",
      label: "Implicit TLS",
      kind: "switch",
      help: "Enable for port 465; leave off for automatic STARTTLS on 587",
    },
  ],
};

export const SEVERITY_OPTIONS = [
  { value: "", label: "No limit" },
  { value: "low", label: "Low and above" },
  { value: "medium", label: "Medium and above" },
  { value: "high", label: "High and above" },
  { value: "critical", label: "Critical only" },
];

export type ChannelForm = {
  name: string;
  kind: string;
  mode: "realtime" | "digest";
  enabled: boolean;
  ratePerMin: string;
  config: Record<string, unknown>;
  minSeverity: string;
  includeText: string;
  excludeText: string;
  taskIDsText: string;
  assetIDsText: string;
  onStatusChange: boolean;
};

export const emptyForm = (kind: string): ChannelForm => ({
  name: "",
  kind,
  mode: "realtime",
  enabled: true,
  ratePerMin: "",
  config: {},
  minSeverity: "",
  includeText: "",
  excludeText: "",
  taskIDsText: "",
  assetIDsText: "",
  onStatusChange: false,
});

// parseKV parses a "KEY=VALUE per line" textarea.
export function parseKV(text: string): Record<string, string> {
  const out: Record<string, string> = {};
  for (const line of text.split("\n")) {
    const t = line.trim();
    if (!t) continue;
    const i = t.indexOf("=");
    if (i > 0) out[t.slice(0, i).trim()] = t.slice(i + 1).trim();
  }
  return out;
}
// parseIDs parses a comma/whitespace-separated list of ids.
export function parseIDs(text: string): number[] {
  return text
    .split(/[\s,，]+/)
    .map((s) => s.trim())
    .filter(Boolean)
    .map((s) => Number(s))
    .filter((n) => Number.isFinite(n) && n > 0);
}
// parseKeywords parses a line/comma-separated keyword list (vulnerability class names may contain spaces, so split on newlines or commas).
export function parseKeywords(text: string): string[] {
  return text
    .split(/[\n,，]+/)
    .map((s) => s.trim())
    .filter(Boolean);
}
