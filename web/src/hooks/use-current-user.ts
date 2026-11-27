"use client";

import { useCallback, useEffect, useState } from "react";

import { api } from "@/lib/api";
import { auth, type CurrentUser } from "@/lib/auth";
import type { AuthMe } from "@/lib/types";

const FALLBACK: CurrentUser = { id: "1", name: "Sentry", username: "sentry", email: "", avatar: "", role: "operator" };

interface CacheEntry {
  token: string;
  user: CurrentUser;
}

let cache: CacheEntry | null = null;
let inflightToken: string | null = null;
let inflightPromise: Promise<CurrentUser | null> | null = null;
const listeners = new Set<(user: CurrentUser, hydrated: boolean) => void>();

function mergeAuthMe(base: CurrentUser | null, me: AuthMe): CurrentUser {
  const username = me.username.trim() ? me.username : (base?.username ?? "Sentry");
  const name = me.username.trim() ? me.username : (base?.name ?? "Sentry");
  const role = me.role.trim() ? me.role : (base?.role ?? "user");
  return {
    id: base?.id ?? username,
    name,
    username,
    email: base?.email ?? "",
    avatar: base?.avatar ?? "",
    role,
    enabled: me.enabled,
    permissions: Array.isArray(me.permissions) ? me.permissions : [],
    llm_profile_id: me.llm_profile_id ?? null,
    max_concurrent_tasks: me.max_concurrent_tasks,
    workspace_root: me.workspace_root,
  };
}

function notify(user: CurrentUser, hydrated: boolean) {
  for (const listener of listeners) {
    listener(user, hydrated);
  }
}

function loadAuthMe(token: string, force = false): Promise<CurrentUser | null> {
  if (!force && cache?.token === token) {
    return Promise.resolve(cache.user);
  }
  if (!force && inflightPromise && inflightToken === token) {
    return inflightPromise;
  }

  const base = auth.getCurrentUser();
  inflightToken = token;
  inflightPromise = api
    .authMe()
    .then((me) => {
      const merged = mergeAuthMe(base, me);
      cache = { token, user: merged };
      notify(merged, true);
      return merged;
    })
    .catch(() => {
      const fallback = base ?? FALLBACK;
      notify(fallback, true);
      return base;
    })
    .finally(() => {
      if (inflightToken === token) {
        inflightToken = null;
        inflightPromise = null;
      }
    });

  return inflightPromise;
}

export async function refreshCurrentUser(): Promise<CurrentUser | null> {
  const token = auth.getToken();
  if (!token) {
    cache = null;
    return null;
  }
  return loadAuthMe(token, true);
}

export function useCurrentUserProfile(): {
  user: CurrentUser;
  loaded: boolean;
  refresh: () => Promise<void>;
} {
  const [user, setUser] = useState<CurrentUser>(FALLBACK);
  const [loaded, setLoaded] = useState(false);

  useEffect(() => {
    const token = auth.getToken();
    if (!token) {
      cache = null;
      setLoaded(true);
      return;
    }

    const onUpdate = (nextUser: CurrentUser, hydrated: boolean) => {
      setUser(nextUser);
      if (hydrated) setLoaded(true);
    };
    listeners.add(onUpdate);

    if (cache?.token === token) {
      setUser(cache.user);
      setLoaded(true);
    } else {
      const jwtUser = auth.getCurrentUser();
      if (jwtUser) setUser(jwtUser);
      void loadAuthMe(token);
    }

    return () => {
      listeners.delete(onUpdate);
    };
  }, []);

  const refresh = useCallback(async () => {
    await refreshCurrentUser();
  }, []);

  return { user, loaded, refresh };
}

export function useCurrentUser(): CurrentUser {
  return useCurrentUserProfile().user;
}
