import React from "react";

const BASE = "/_/api";

export type Settings = {
  recallEnabled: boolean;
  retainEnabled: boolean;
  bootstrap: boolean;
  minScore: number;
  maxTokens: number;
  bootstrapMaxTokens: number;
};

export type Counters = {
  requests: number; mainTurns: number; toolLoop: number; passthrough: number;
  gateLlm: number; gateRegex: number; gateFallback: number;
  recalls: number; recallErrors: number; injectedTokens: number;
  retainQueued: number; retainOk: number; retainFailed: number; retainDropped: number; retainSkipped: number;
};

export type Turn = {
  id: number; time: string; project: string; session: string; msg: number;
  intent: string; via: string; query: string; remember?: string;
  recalled: number; kept: number; belowScore: number; injectedTokens: number; reinserted: number;
  bootstrap: boolean; gateMs: number; totalMs: number; prompt: string; block: string;
  stopReason?: string; answerChars: number; retained?: string;
};

export type Retain = {
  id: number; time: string; kind: string; project: string; session: string; turn: number;
  chars: number; ok: boolean; err?: string; text: string;
};

export type Session = {
  id: string; project: string; first: string; last: string;
  turns: number; recalls: number; injectedTokens: number; retained: number;
};

export type Overview = {
  version: string; started: string; now: string; listen: string; upstream: string;
  hindsight: { url: string; bank: string; ok: boolean; err?: string; stats?: Record<string, unknown> };
  gate: { model: string; llm: boolean; timeoutSeconds: number };
  queue: { depth: number; cap: number };
  settings: Settings; counters: Counters; recent: Turn[]; sessions: Session[];
  config: { path: string; keyFile: string; retain: Record<string, unknown> };
};

export async function getJSON<T>(path: string): Promise<T> {
  const r = await fetch(BASE + path, { headers: { Accept: "application/json" } });
  if (!r.ok) throw new Error(`${r.status} ${await r.text()}`);
  return r.json();
}

export async function putJSON<T>(path: string, body: unknown): Promise<T> {
  const r = await fetch(BASE + path, { method: "PUT", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });
  if (!r.ok) throw new Error(`${r.status} ${await r.text()}`);
  return r.json();
}

/** Default polling interval, in milliseconds. */
export const POLL_MS = 3000;

/**
 * Fetches a JSON endpoint and re-fetches it on an interval while the tab is
 * visible. The last good value survives a failed poll so the page never
 * blanks while the proxy restarts.
 */
export function usePoll<T>(path: string, ms = POLL_MS): { data?: T; error?: string; loading: boolean; refetch: () => void } {
  const [data, setData] = React.useState<T>();
  const [error, setError] = React.useState<string>();
  const [loading, setLoading] = React.useState(true);
  const busy = React.useRef(false);
  const load = React.useCallback(() => {
    if (busy.current) return;
    busy.current = true;
    getJSON<T>(path)
      .then((d) => { setData(d); setError(undefined); })
      .catch((e) => setError(String(e)))
      .finally(() => { busy.current = false; setLoading(false); });
  }, [path]);
  React.useEffect(() => {
    load();
    const tick = () => { if (document.visibilityState === "visible") load(); };
    const t = setInterval(tick, ms);
    document.addEventListener("visibilitychange", tick);
    window.addEventListener("focus", tick);
    return () => { clearInterval(t); document.removeEventListener("visibilitychange", tick); window.removeEventListener("focus", tick); };
  }, [load, ms]);
  return { data, error, loading, refetch: load };
}

export function fmtTime(s: string): string {
  const d = new Date(s);
  if (isNaN(d.getTime())) return "";
  return d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" });
}

export function fmtDate(s: string): string {
  const d = new Date(s);
  if (isNaN(d.getTime())) return "";
  return d.toLocaleString([], { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
}

export function ago(s: string, now = Date.now()): string {
  const d = new Date(s).getTime();
  if (isNaN(d)) return "";
  const sec = Math.max(0, Math.round((now - d) / 1000));
  if (sec < 60) return `${sec}s`;
  const min = Math.round(sec / 60);
  if (min < 60) return `${min}m`;
  const h = Math.round(min / 60);
  if (h < 48) return `${h}h`;
  return `${Math.round(h / 24)}d`;
}

export function short(id: string): string {
  return id.length > 8 ? id.slice(0, 8) : id;
}
