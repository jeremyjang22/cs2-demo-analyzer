import { createContext, useCallback, useContext, useEffect, useState, type ReactNode } from "react";
import { adminGet, demoHref, type Me } from "../api";
import { profileHref } from "../format";

/** Who is signed in to the dashboard, for the parts of a tab that need it. */
export const MeContext = createContext<Me | null>(null);

/** A demo's name, linked to it on the public site when the site is known. */
export function DemoLink({ name, className }: { name: string; className?: string }) {
  const me = useContext(MeContext);
  const href = me && demoHref(me, name);
  return href ? <a className={className} href={href} target="_blank" rel="noreferrer">{name}</a> : <>{name}</>;
}

export type Load<T> =
  | { status: "loading" }
  | { status: "ready"; data: T }
  | { status: "error"; message: string };

/**
 * One admin endpoint's answer, fetched when the params change and again on
 * reload(). Keeps showing the last answer while a reload is in flight, so a
 * table does not blank out each time something is changed.
 */
export function useAdmin<T>(path: string, params: Record<string, string | number> = {}) {
  const key = JSON.stringify(params);
  const [state, setState] = useState<Load<T>>({ status: "loading" });
  const [tick, setTick] = useState(0);

  useEffect(() => {
    const ctl = new AbortController();
    adminGet<T>(path, JSON.parse(key), ctl.signal)
      .then((data) => setState({ status: "ready", data }))
      .catch((e: Error) => {
        if (!ctl.signal.aborted) setState({ status: "error", message: e.message });
      });
    return () => ctl.abort();
  }, [path, key, tick]);

  const reload = useCallback(() => setTick((t) => t + 1), []);
  return [state, reload] as const;
}

/** Loading, an error, or the content once there is data. */
export function Loaded<T>({ load, children }: { load: Load<T>; children: (data: T) => ReactNode }) {
  if (load.status === "loading") return <p className="home-empty muted">Loading…</p>;
  if (load.status === "error") return <p className="admin-error" role="alert">⚠ {load.message}</p>;
  return <>{children(load.data)}</>;
}

/** A headline number with what it is, and optionally what it means. */
export function Tile({ label, value, note, tone }: {
  label: string;
  value: ReactNode;
  note?: ReactNode;
  tone?: "good" | "warning" | "critical";
}) {
  return (
    <div className={`tile${tone ? ` tone-${tone}` : ""}`}>
      <div className="tile-label">{label}</div>
      <div className="tile-value">{value}</div>
      {note && <div className="tile-note">{note}</div>}
    </div>
  );
}

const STATE_ICON: Record<string, string> = {
  done: "✓", ready: "✓", online: "●", failed: "✕", offline: "○",
  queued: "◷", running: "▶", parsing: "▶", uploading: "↑",
};

const STATE_TONE: Record<string, string> = {
  done: "good", ready: "good", online: "good", failed: "critical", offline: "warning",
  queued: "neutral", running: "info", parsing: "info", uploading: "neutral",
};

/** A state as an icon and its word, never color alone. */
export function Badge({ state }: { state: string }) {
  return (
    <span className={`badge badge-${STATE_TONE[state] ?? "neutral"}`}>
      <span aria-hidden="true">{STATE_ICON[state] ?? "•"}</span> {state}
    </span>
  );
}

/** A person: avatar, name and steamid, linked to their Steam profile. */
export function Who({ steamid, name, avatar }: { steamid?: string; name?: string; avatar?: string }) {
  if (!steamid) return <span className="muted">—</span>;
  return (
    <a className="who" href={profileHref(steamid)} target="_blank" rel="noreferrer noopener">
      {avatar ? <img src={avatar} alt="" width={22} height={22} /> : <span className="who-blank" />}
      <span>
        {name || <span className="muted">never signed in</span>}
        <span className="who-id">{steamid}</span>
      </span>
    </a>
  );
}

/** The result of a change: what happened, or why not. */
export function Note({ note }: { note: { text: string; error: boolean } | null }) {
  if (!note) return null;
  return <p className={note.error ? "admin-error" : "admin-ok"} role={note.error ? "alert" : "status"}>{note.text}</p>;
}

/** A choice of window, as a row of buttons. */
export function Range<T extends number>({ value, options, onChange }: {
  value: T;
  options: { value: T; label: string }[];
  onChange: (v: T) => void;
}) {
  return (
    <div className="seg" role="group" aria-label="Period">
      {options.map((o) => (
        <button key={o.value} type="button" aria-pressed={o.value === value} onClick={() => onChange(o.value)}>{o.label}</button>
      ))}
    </div>
  );
}

/** "2026-12-04" → "Dec 4" (and the long form for tooltips), without moving the date through a time zone. */
export function dayLabel(date: string, long = false): string {
  const [y, m, d] = date.split("-").map(Number);
  const dt = new Date(Date.UTC(y, m - 1, d));
  return dt.toLocaleDateString("en-US", long
    ? { weekday: "short", month: "short", day: "numeric", year: "numeric", timeZone: "UTC" }
    : { month: "short", day: "numeric", timeZone: "UTC" });
}

/** A timestamp in the reader's own time. */
export function when(iso?: string | null): string {
  if (!iso) return "—";
  return new Date(iso).toLocaleString("en-US", { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" });
}
