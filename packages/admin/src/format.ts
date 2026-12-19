/**
 * The admin dashboard's numbers, as people read them: sizes, durations, how
 * long ago, and the axis a column chart is drawn against. Pure, so they are
 * tested rather than eyeballed.
 */

/** 1536 → "1.5 KB"; binary units, as storage limits are quoted. */
export function bytes(n: number): string {
  if (n < 1024) return `${n} B`;
  const units = ["KB", "MB", "GB", "TB"];
  let v = n;
  let i = -1;
  do {
    v /= 1024;
    i++;
  } while (v >= 1024 && i < units.length - 1);
  return `${v >= 100 ? Math.round(v) : v.toFixed(1)} ${units[i]}`;
}

/** Milliseconds as the largest unit that reads naturally: 850 ms, 12.4 s, 3 min, 2 h 5 min. */
export function duration(ms: number): string {
  if (ms < 1000) return `${Math.round(ms)} ms`;
  const s = ms / 1000;
  if (s < 60) return `${s < 10 ? s.toFixed(1) : Math.round(s)} s`;
  const min = Math.round(s / 60);
  if (min < 60) return `${min} min`;
  const h = Math.floor(min / 60);
  const rest = min % 60;
  if (h < 24) return rest ? `${h} h ${rest} min` : `${h} h`;
  const days = Math.round(h / 24);
  return days === 1 ? "1 day" : `${days} days`;
}

/** How long ago a time was, relative to now: "just now", "5 min ago", "3 days ago". */
export function ago(iso: string | undefined | null, now = Date.now()): string {
  if (!iso) return "never";
  const ms = now - Date.parse(iso);
  if (!Number.isFinite(ms)) return "—";
  if (ms < 45_000) return "just now";
  return `${duration(ms)} ago`;
}

/** A whole number with thousands separators. */
export function count(n: number): string {
  return n.toLocaleString("en-US");
}

/**
 * A round top for an axis over values up to max, and the ticks below it: at
 * most four steps of 1, 2 or 5 times a power of ten, so gridlines land on
 * numbers a person would pick.
 */
export function axis(max: number): { top: number; ticks: number[] } {
  if (!(max > 0)) return { top: 1, ticks: [0, 1] };
  const rough = max / 4;
  const pow = 10 ** Math.floor(Math.log10(rough));
  const step = [1, 2, 5, 10].map((m) => m * pow).find((s) => s >= rough) ?? 10 * pow;
  // Counts have no fractions: a step below one would put 0.5 people on an axis.
  const whole = Math.max(1, step);
  const top = Math.ceil(max / whole) * whole;
  const ticks: number[] = [];
  for (let t = 0; t <= top + whole / 2; t += whole) ticks.push(t);
  return { top, ticks };
}

/** A steamid's Steam profile. */
export function profileHref(steamid: string): string {
  return `https://steamcommunity.com/profiles/${steamid}`;
}

/** The browser's IANA time zone, so a day on the dashboard is the reader's day. */
export function timeZone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
  } catch {
    return "UTC";
  }
}
