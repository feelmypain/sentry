const TOKEN_KEY = "sentry_token";
const COOKIE_MAX_AGE = 7 * 24 * 60 * 60; // 7 days (seconds)

export interface CurrentUser {
  id: string;
  name: string;
  username: string;
  email: string;
  avatar: string;
  role: string;
  enabled?: boolean;
  permissions?: string[];
  llm_profile_id?: number | null;
  max_concurrent_tasks?: number;
  workspace_root?: string;
}

export function isOwner(user?: CurrentUser | null): boolean {
  return user?.role === "owner";
}

function decodeBase64Url(input: string): string {
  const base64 = input.replace(/-/g, "+").replace(/_/g, "/");
  const pad = (4 - (base64.length % 4)) % 4;
  const binary = atob(base64 + "=".repeat(pad));
  const bytes = Uint8Array.from(binary, (c) => c.charCodeAt(0));
  return new TextDecoder().decode(bytes);
}

export const auth = {
  getToken(): string | null {
    if (typeof window === "undefined") return null;
    // Mock demo: no real login; return a fake token so the route guard lets us through straight to the main UI.
    return localStorage.getItem(TOKEN_KEY) ?? (process.env.NEXT_PUBLIC_MOCK === "1" ? "mock-demo" : null);
  },

  setToken(token: string): void {
    localStorage.setItem(TOKEN_KEY, token);
    // Also write a cookie so the Next.js middleware can read it server-side.
    document.cookie = `${TOKEN_KEY}=${encodeURIComponent(token)}; path=/; max-age=${COOKIE_MAX_AGE}; SameSite=Lax`;
  },

  clearToken(): void {
    localStorage.removeItem(TOKEN_KEY);
    document.cookie = `${TOKEN_KEY}=; path=/; max-age=0`;
  },

  // Parse the current user from the JWT payload; display-only, no signature verification.
  getCurrentUser(): CurrentUser | null {
    const token = this.getToken();
    if (!token) return null;
    if (token === "mock-demo") {
      return {
        id: "1",
        name: "Sentry",
        username: "Sentry",
        email: "",
        avatar: "",
        role: "owner",
        enabled: true,
        permissions: [],
        workspace_root: "/",
      };
    }
    try {
      const parts = token.split(".");
      if (parts.length !== 3) return null;
      const payload = JSON.parse(decodeBase64Url(parts[1])) as {
        id?: string | number;
        sub?: string;
        username?: string;
        role?: string;
        permissions?: string[];
        enabled?: boolean;
      };
      const username = payload.username ?? payload.sub ?? "Sentry";
      const role = payload.role ?? "user";
      const id = String(payload.id ?? payload.sub ?? "1");
      return {
        id,
        name: username,
        username,
        email: "",
        avatar: "",
        role,
        enabled: payload.enabled ?? true,
        permissions: Array.isArray(payload.permissions) ? payload.permissions : undefined,
      };
    } catch {
      return null;
    }
  },

  hasPermission(perm: string, user?: CurrentUser | null): boolean {
    const target = user === undefined ? this.getCurrentUser() : user;
    if (!target) return false;
    if (target.role === "owner") return true;
    return Array.isArray(target.permissions) && target.permissions.includes(perm);
  },
};
