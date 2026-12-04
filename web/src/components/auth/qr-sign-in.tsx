"use client";

import { CircleAlert, CircleX, Clock } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { Avatar } from "@/components/ui/avatar";
import { Button, buttonClasses } from "@/components/ui/button";
import { QrCode } from "@/components/ui/qr-code";
import { Skeleton } from "@/components/ui/skeleton";
import { Spinner } from "@/components/ui/spinner";
import { api, ApiError } from "@/lib/api/client";
import { authMessages } from "@/lib/i18n/auth";
import type { Locale } from "@/lib/i18n/locale";
import { describeFailure } from "./passkey";
import { linkButton } from "./sign-in-flow";
import type { SignedIn } from "./terms";

type Code = { id: string; url: string; expiresAt: string; interval: number };
type Person = { name: string; avatarUrl: string | null };
type Poll = { state: "pending" | "scanned" | "approved" | "denied" | "used" | "expired"; expiresAt: string; user?: Person };
type View = "loading" | "pending" | "scanned" | "approved" | "denied" | "expired" | "failed";

const AUTOMATIC_CODES = 5;
const REFRESH_MARGIN = 10_000;

export function QrSignIn({ locale, authRequest, onSignedIn, onBack }: { locale: Locale; authRequest?: string; onSignedIn: (result: SignedIn) => void; onBack: () => void }) {
  const messages = authMessages(locale);
  const t = messages.qr;
  const [view, setView] = useState<View>("loading");
  const [code, setCode] = useState<Code | null>(null);
  const [person, setPerson] = useState<Person | null>(null);
  const [problem, setProblem] = useState("");
  const shown = useRef(0);
  const started = useRef(false);

  async function show(manual: boolean) {
    if (manual) shown.current = 0;
    setView("loading");
    setPerson(null);
    try {
      const next = await api<Code>("/auth/qr", { body: { authRequest } });
      shown.current += 1;
      setCode(next);
      setView("pending");
    } catch (error) {
      setProblem(describeFailure(error));
      setView("failed");
    }
  }

  async function finish(id: string) {
    try {
      onSignedIn(await api<SignedIn>(`/auth/qr/${id}/finish`, { method: "POST" }));
    } catch (error) {
      setProblem(describeFailure(error));
      setView("failed");
    }
  }

  useEffect(() => {
    if (started.current) return;
    started.current = true;
    void show(true);
  }, []);

  useEffect(() => {
    if (!code || (view !== "pending" && view !== "scanned")) return;
    let stopped = false;
    const timer = setInterval(async () => {
      try {
        const poll = await api<Poll>(`/auth/qr/${code.id}`);
        if (stopped) return;
        const ending = Date.parse(poll.expiresAt) - Date.now() < REFRESH_MARGIN;
        if ((poll.state === "pending" && ending) || (view === "pending" && poll.state === "expired")) {
          stopped = true;
          if (shown.current < AUTOMATIC_CODES) void show(false);
          else setView("expired");
        } else if (poll.state === "scanned") {
          setPerson(poll.user ?? null);
          setView("scanned");
        } else if (poll.state === "approved") {
          stopped = true;
          setPerson(poll.user ?? null);
          setView("approved");
          void finish(code.id);
        } else if (poll.state !== "pending") {
          stopped = true;
          setView(poll.state === "denied" ? "denied" : "expired");
        }
      } catch (error) {
        if (stopped || (error instanceof ApiError && error.status === 429)) return;
        stopped = true;
        if (error instanceof ApiError && error.code === "ERR_QR_EXPIRED") return setView("expired");
        setProblem(describeFailure(error));
        setView("failed");
      }
    }, code.interval * 1000);
    return () => {
      stopped = true;
      clearInterval(timer);
    };
  }, [code, view]);

  const announcement = {
    loading: t.preparing,
    pending: t.ready,
    scanned: person ? t.scanned(person.name) : t.scannedTitle,
    approved: t.approvedTitle,
    denied: t.deniedTitle,
    expired: t.expiredTitle,
    failed: t.failedTitle,
  }[view];

  const stop = view === "denied" || view === "expired" || view === "failed";
  const Icon = view === "denied" ? CircleX : view === "expired" ? Clock : CircleAlert;

  return (
    <div className="flex flex-col gap-8">
      <p role="status" className="sr-only">
        {announcement}
      </p>

      {view === "loading" || view === "pending" ? (
        <>
          <div className="flex flex-col gap-3 text-center">
            <h1 className="text-h3 text-fg">{t.title}</h1>
            <p className="text-body text-fg-3">{t.hint}</p>
          </div>
          <div className="flex flex-col items-center gap-4">
            {view === "pending" && code ? (
              <QrCode key={code.id} value={code.url} label={t.label} className="size-56 animate-enter border border-border" />
            ) : (
              <Skeleton className="size-56 rounded-md" />
            )}
            <p className="text-center text-caption text-fg-3 sm:hidden">{t.phoneHint}</p>
          </div>
        </>
      ) : null}

      {view === "scanned" || view === "approved" ? (
        <div className="flex animate-enter flex-col items-center gap-4 text-center">
          {person ? <Avatar name={person.name} src={person.avatarUrl} size="xl" /> : null}
          <div className="flex flex-col gap-3">
            <h1 className="text-h3 text-fg">{view === "scanned" ? t.scannedTitle : t.approvedTitle}</h1>
            {view === "scanned" ? <p className="text-body text-fg-3">{person ? t.scanned(person.name) : t.scannedHint}</p> : null}
          </div>
        </div>
      ) : null}

      {view === "scanned" || view === "approved" ? (
        <div className="flex items-center justify-center gap-3 rounded-lg border border-border bg-surface p-4 text-body-sm text-fg-2">
          <Spinner size={20} />
          {view === "scanned" ? t.waiting : messages.magicLink.redeeming}
        </div>
      ) : null}

      {stop ? (
        <div className="flex animate-enter flex-col items-center gap-3 text-center">
          <Icon aria-hidden="true" size={24} strokeWidth={1.75} className={view === "failed" ? "text-danger" : "text-fg-3"} />
          <h1 className="text-h3 text-fg">{view === "denied" ? t.deniedTitle : view === "expired" ? t.expiredTitle : t.failedTitle}</h1>
          <p lang={view === "failed" ? "en" : undefined} className="text-body text-fg-3">
            {view === "denied" ? t.denied : view === "expired" ? t.expired : problem}
          </p>
        </div>
      ) : null}

      {stop || view === "scanned" ? (
        <Button variant={stop ? "primary" : "secondary"} size="lg" className="w-full" autoFocus={stop} onClick={() => show(true)}>
          {view === "scanned" ? t.notYou : t.newCode}
        </Button>
      ) : null}

      {view !== "approved" ? (
        <button type="button" onClick={onBack} className={linkButton}>
          {messages.differentMethod}
        </button>
      ) : null}
    </div>
  );
}

export function QrOpen({ locale }: { locale: Locale }) {
  const t = authMessages(locale).qr;
  const [link, setLink] = useState<string | null>(null);

  useEffect(() => {
    setLink(window.location.hash.length > 1 ? `gg.scala.halo:/qr?url=${encodeURIComponent(window.location.href)}` : "");
  }, []);

  if (link === null) return null;
  return (
    <div lang={locale} className="flex animate-enter flex-col items-center gap-6 text-center">
      <div className="flex flex-col items-center gap-3">
        {link ? null : <CircleAlert aria-hidden="true" size={24} strokeWidth={1.75} className="text-fg-3" />}
        <h1 className="text-h3 text-fg">{link ? t.openTitle : t.incomplete}</h1>
        <p className="text-body text-fg-3">{link ? t.open : t.incompleteHint}</p>
      </div>
      {link ? (
        <a href={link} className={buttonClasses("primary", "lg", "w-full")}>
          {t.openApp}
        </a>
      ) : null}
    </div>
  );
}
