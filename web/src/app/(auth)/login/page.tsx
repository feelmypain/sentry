"use client";

import { useCallback, useEffect, useRef, useState } from "react";

import { useRouter } from "next/navigation";

import { AlertTriangle, ShieldCheck } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogClose, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { APP_CONFIG } from "@/config/app-config";
import { api } from "@/lib/api";
import { auth } from "@/lib/auth";

export default function LoginPage() {
  const router = useRouter();
  const [username, setUsername] = useState("Sentry");
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [checking, setChecking] = useState(true);
  const [agreed, setAgreed] = useState(false);
  const [termsOpen, setTermsOpen] = useState(false);
  const [readToEnd, setReadToEnd] = useState(false);
  const termsBodyRef = useRef<HTMLDivElement | null>(null);
  const rafRef = useRef<number | null>(null);

  const checkTermsAtBottom = useCallback((el: HTMLDivElement | null) => {
    if (!el) return;
    if (el.scrollTop + el.clientHeight >= el.scrollHeight - 8) {
      setReadToEnd(true);
    }
  }, []);

  const setTermsBodyRef = useCallback(
    (el: HTMLDivElement | null) => {
      termsBodyRef.current = el;
      if (rafRef.current !== null) {
        cancelAnimationFrame(rafRef.current);
        rafRef.current = null;
      }
      if (!el) return;
      rafRef.current = requestAnimationFrame(() => {
        rafRef.current = null;
        checkTermsAtBottom(el);
      });
    },
    [checkTermsAtBottom],
  );

  // Only enable the "Agree" button once the user scrolls to the bottom of the terms (or when they fit without scrolling).
  function handleTermsScroll() {
    checkTermsAtBottom(termsBodyRef.current);
  }

  useEffect(() => {
    if (!termsOpen) {
      if (rafRef.current !== null) {
        cancelAnimationFrame(rafRef.current);
        rafRef.current = null;
      }
      return;
    }
    // Reset on open, then measure on the next animation frame after Radix Portal mounts and lays out.
    setReadToEnd(false);
    const id = requestAnimationFrame(() => {
      checkTermsAtBottom(termsBodyRef.current);
    });
    return () => cancelAnimationFrame(id);
  }, [termsOpen, checkTermsAtBottom]);

  useEffect(() => {
    // Already logged in: go straight to the main UI (static export has no middleware to handle this redirect).
    const token = auth.getToken();
    if (token) {
      // localStorage may still hold a token even though the cookie is gone. Sync first, then kick off a fresh request,
      // so a server-side guard or route cache doesn't bounce the redirect back to a login page still in the checking state.
      auth.setToken(token);
      window.location.replace("/function/tasks");
      return;
    }
    api
      .authStatus()
      .then(({ initialized }) => {
        if (!initialized) router.replace("/setup");
      })
      .catch(() => setError("Unable to reach the backend service."))
      .finally(() => setChecking(false));
  }, [router]);

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (!agreed) {
      setError("Read and accept the Terms of Use first.");
      return;
    }
    if (!username.trim()) {
      setError("Enter your username.");
      return;
    }
    setLoading(true);
    setError("");
    try {
      const { token } = await api.login(username.trim(), password);
      auth.setToken(token);
      window.location.replace("/function/tasks");
    } catch {
      setError("Invalid username or password.");
    } finally {
      setLoading(false);
    }
  }

  if (checking) {
    return (
      <div role="status" className="flex min-h-dvh items-center justify-center text-muted-foreground text-sm">
        Checking session...
      </div>
    );
  }

  return (
    <div className="flex h-dvh">
      {/* Left panel */}
      <div className="relative hidden flex-col items-center justify-center overflow-hidden bg-zinc-950 p-12 text-center lg:flex lg:w-1/3">
        <div
          aria-hidden="true"
          className="pointer-events-none absolute inset-0 bg-[radial-gradient(circle_at_center,rgba(255,255,255,0.06)_0%,transparent_65%)]"
        />
        <div className="relative flex flex-col items-center gap-8">
          <div className="relative flex items-center justify-center">
            <div className="absolute size-80 rounded-full border border-white/[0.06]" />
            <div className="absolute size-60 rounded-full border border-white/10" />
            <div className="absolute size-40 rounded-full border border-white/15" />
            {/* eslint-disable-next-line @next/next/no-img-element */}
            <img src="/logo.png" alt="Sentry" width={180} height={180} className="relative size-44 object-contain" />
          </div>
          <div className="relative space-y-1.5">
            <p className="font-semibold text-lg text-zinc-100 tracking-tight">Sentry</p>
            <p className="text-sm text-zinc-400">Autonomous security testing console.</p>
          </div>
        </div>
      </div>

      {/* Right panel */}
      <div className="flex w-full items-center justify-center bg-background p-8 lg:w-2/3">
        <div className="w-full max-w-md space-y-8 py-24 lg:py-32">
          <div className="space-y-3 text-center">
            <div className="mx-auto flex size-14 items-center justify-center rounded-xl bg-zinc-950 ring-1 ring-white/10 lg:hidden">
              {/* eslint-disable-next-line @next/next/no-img-element */}
              <img src="/logo.png" alt="Sentry" width={44} height={44} className="size-11 object-contain" />
            </div>
            <h2 className="font-medium text-2xl tracking-tight">Sign in to Sentry</h2>
            <p className="mx-auto max-w-xl text-muted-foreground text-sm">Enter your username and password.</p>
          </div>
          <form onSubmit={handleSubmit} className="flex flex-col gap-4">
            <div className="space-y-1.5">
              <Label htmlFor="username">Username</Label>
              <Input
                id="username"
                autoFocus
                value={username}
                onChange={(e) => setUsername(e.target.value)}
                placeholder="Username"
                autoComplete="username"
                autoCapitalize="none"
                spellCheck={false}
              />
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="password">Password</Label>
              <Input
                id="password"
                type="password"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                placeholder="Password"
                autoComplete="current-password"
              />
            </div>
            <div className="flex items-start gap-2">
              <Checkbox
                id="agree-terms"
                checked={agreed}
                onCheckedChange={(v) => setAgreed(v === true)}
                className="mt-0.5"
              />
              <div className="flex flex-wrap items-baseline gap-x-1 text-muted-foreground text-sm leading-relaxed">
                <Label htmlFor="agree-terms" className="font-normal text-muted-foreground leading-relaxed">
                  I have read and accept the
                </Label>
                <button
                  type="button"
                  onClick={() => setTermsOpen(true)}
                  className="font-medium text-primary underline-offset-4 hover:underline"
                >
                  Terms of Use
                </button>
              </div>
            </div>
            {error && <p className="text-destructive text-sm">{error}</p>}
            <Button type="submit" className="w-full" disabled={loading || !password || !agreed}>
              {loading ? "Signing in..." : "Sign in"}
            </Button>
          </form>
          <p className="text-center text-muted-foreground text-xs">
            Licensed under {APP_CONFIG.license} ·{" "}
            <a
              href={APP_CONFIG.sourceUrl}
              target="_blank"
              rel="noreferrer"
              className="underline underline-offset-4 hover:text-foreground"
            >
              Source code
            </a>
          </p>
        </div>
      </div>

      <Dialog open={termsOpen} onOpenChange={setTermsOpen}>
        <DialogContent className="gap-0 p-0 sm:max-w-2xl">
          <DialogHeader className="flex-row items-center gap-3 border-b px-6 py-4">
            <div className="flex size-10 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary">
              <ShieldCheck className="size-5" />
            </div>
            <div className="space-y-0.5">
              <DialogTitle className="text-base">Sentry Terms of Use and Disclaimer</DialogTitle>
              <p className="text-xs text-muted-foreground">
                Version v1.0 · Effective date 2026-09-18 · Please read all of the following terms in full before signing
                in
              </p>
            </div>
          </DialogHeader>

          <div
            ref={setTermsBodyRef}
            onScroll={handleTermsScroll}
            className="max-h-[60vh] space-y-5 overflow-y-auto px-6 py-5 text-sm leading-relaxed text-muted-foreground"
          >
            <p className="rounded-lg border bg-muted/40 p-3 text-foreground/80">
              These Terms of Use and Disclaimer (the "Terms") constitute the agreement between you and the Sentry project
              authors and contributors regarding your use of this software. Please read and fully understand each clause
              carefully before using it, especially the disclaimers, limitations of liability, and prohibitions
              highlighted in bold or shaded blocks.
              <span className="font-medium text-foreground">
                {" "}
                Once you download, install, access, or use this software in any way, you are deemed to have read,
                understood, and agreed to be bound by all of these Terms.
              </span>
            </p>

            <section className="space-y-1.5">
              <h4 className="flex items-center gap-2 font-medium text-foreground">
                <span className="flex size-5 items-center justify-center rounded-md bg-muted text-xs font-semibold text-muted-foreground">
                  1
                </span>
                Article 1 · Definitions and Open-Source License
              </h4>
              <p className="pl-7">
                This software (Sentry) is free software released under the GNU Affero General Public License v3.0
                (AGPL-3.0). You may use, copy, modify, and redistribute it under that license; modified versions offered
                to users over a network must make their corresponding source code available under AGPL-3.0. Source code
                is published at{" "}
                <a
                  href={APP_CONFIG.sourceUrl}
                  target="_blank"
                  rel="noreferrer"
                  className="text-foreground underline underline-offset-4"
                >
                  {APP_CONFIG.sourceUrl}
                </a>
                , and the full license text is in the accompanying LICENSE file.
              </p>
            </section>

            <section className="space-y-1.5">
              <h4 className="flex items-center gap-2 font-medium text-foreground">
                <span className="flex size-5 items-center justify-center rounded-md bg-muted text-xs font-semibold text-muted-foreground">
                  2
                </span>
                Article 2 · Scope of Authorized Use
              </h4>
              <p className="pl-7">
                You may use Sentry only for authorized security testing, research, verification, and learning against
                systems, applications, and networks that you own or for which you hold explicit written authorization
                from the system owner. You are solely responsible for scoping targets and verifying authorization before
                starting any task.
              </p>
            </section>

            <section className="space-y-2">
              <h4 className="flex items-center gap-2 font-medium text-destructive">
                <span className="flex size-5 items-center justify-center rounded-md bg-destructive/10 text-xs font-semibold text-destructive">
                  3
                </span>
                <AlertTriangle className="size-4" />
                Article 3 · Prohibited Conduct
              </h4>
              <ul className="ml-7 list-decimal space-y-1.5 rounded-lg border border-destructive/20 bg-destructive/5 p-3 pl-8 text-foreground/80 marker:text-destructive/70">
                <li>
                  Scanning, probing, exploiting, or testing any third-party system, application, or network without
                  explicit written authorization from its owner;
                </li>
                <li>
                  Using Sentry for unauthorized intrusion, data theft, extortion, denial of service (DoS/DDoS), or any
                  malicious or destructive activity;
                </li>
                <li>
                  Removing, obscuring, or altering copyright, attribution, or AGPL-3.0 license notices included in the
                  software;
                </li>
                <li>
                  Using the software in any manner that violates applicable local, national, or international laws and
                  security policies.
                </li>
              </ul>
            </section>

            <section className="space-y-1.5">
              <h4 className="flex items-center gap-2 font-medium text-foreground">
                <span className="flex size-5 items-center justify-center rounded-md bg-muted text-xs font-semibold text-muted-foreground">
                  4
                </span>
                Article 4 · Intellectual Property
              </h4>
              <p className="pl-7">
                Copyright in Sentry and its upstream components remains with their respective authors and contributors,
                licensed under AGPL-3.0 (and accompanying third-party licenses documented in NOTICE). No additional
                rights are granted outside those licenses.
              </p>
            </section>

            <section className="space-y-1.5">
              <h4 className="flex items-center gap-2 font-medium text-foreground">
                <span className="flex size-5 items-center justify-center rounded-md bg-muted text-xs font-semibold text-muted-foreground">
                  5
                </span>
                Article 5 · Data and Privacy
              </h4>
              <p className="pl-7">
                Sentry is self-hosted software; the maintainers operate no centralized telemetry service and do not
                collect your assessment data. All targets, credentials, traffic captures, and findings remain under your
                control, and you are responsible for protecting and handling them lawfully.
              </p>
            </section>

            <section className="space-y-1.5">
              <h4 className="flex items-center gap-2 font-medium text-foreground">
                <span className="flex size-5 items-center justify-center rounded-md bg-muted text-xs font-semibold text-muted-foreground">
                  6
                </span>
                Article 6 · Compliance and Legal Responsibility
              </h4>
              <p className="pl-7">
                You are responsible for complying with all applicable cybersecurity, data protection, privacy, and
                computer-crime laws in your jurisdiction and in the jurisdiction of any target system.
                <span className="font-medium text-foreground">
                  {" "}
                  All legal liability arising from your use of this software rests solely with you and not with the
                  Sentry authors or contributors.
                </span>
              </p>
            </section>

            <section className="space-y-1.5">
              <h4 className="flex items-center gap-2 font-medium text-foreground">
                <span className="flex size-5 items-center justify-center rounded-md bg-muted text-xs font-semibold text-muted-foreground">
                  7
                </span>
                Article 7 · Disclaimer and Limitation of Liability
              </h4>
              <p className="pl-7">
                This software is provided "AS IS" and "AS AVAILABLE", without any warranty of any kind, express or
                implied, including without limitation warranties of merchantability, fitness for a particular purpose,
                accuracy, and non-infringement. To the maximum extent permitted by applicable law, the authors and
                contributors of this software shall not be liable for any direct, indirect, incidental, special, or
                consequential damages arising from the use of or inability to use this software (regardless of whether
                it is used properly), including without limitation data loss, system damage, business interruption, loss
                of profits, or legal disputes.
              </p>
            </section>

            <section className="space-y-1.5">
              <h4 className="flex items-center gap-2 font-medium text-foreground">
                <span className="flex size-5 items-center justify-center rounded-md bg-muted text-xs font-semibold text-muted-foreground">
                  8
                </span>
                Article 8 · Changes to Terms and Final Interpretation
              </h4>
              <p className="pl-7">
                The authors reserve the right to update these Terms from time to time in response to laws and
                regulations or project developments; the updated version will be released with the project and takes
                effect from the date of publication, and your continued use of this software constitutes acceptance of
                the revised terms. To the extent permitted by law, the right of final interpretation of these Terms
                rests with the project authors. If any clause of these Terms is held invalid, it shall not affect the
                validity of the remaining clauses.
              </p>
            </section>
          </div>

          <DialogFooter className="mx-0 mb-0 flex-col items-stretch gap-2 rounded-b-xl px-6 sm:flex-row sm:items-center sm:justify-between">
            <p className="text-xs text-muted-foreground">
              {readToEnd
                ? "You have reviewed all the terms"
                : "Please scroll to the bottom of the terms before confirming"}
            </p>
            <DialogClose asChild>
              <Button
                type="button"
                disabled={!readToEnd}
                onClick={() => {
                  setAgreed(true);
                  setError("");
                }}
              >
                I have read and accept all the terms
              </Button>
            </DialogClose>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
