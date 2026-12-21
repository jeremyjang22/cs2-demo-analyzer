/**
 * The page reporting how it is used: a view per route, and script errors.
 * The API stores them (POST /api/events, api/internal/telemetry) and the
 * admin dashboard reads them.
 *
 * From the page rather than the Worker because the Worker never sees a route
 * change: the app routes by query string and swaps views without reloading.
 * And a crawler that runs no script reports nothing, which is most of the
 * filtering a small site needs.
 *
 * What is sent is deliberately thin: which view, which demo, the host a
 * visit came from (never the full URL - it can carry someone else's query
 * string), phone or not, and a random visitor id kept in localStorage. No IP
 * is stored, and the account comes from the session cookie on the server,
 * never from here.
 */

import type { Route } from "./route";

export interface Event {
  kind: "view" | "error";
  view: string;
  demo?: string;
  referrer?: string;
  device?: "mobile" | "desktop";
  detail?: string;
}

/** The view and demo a route reports. */
export function viewOf(route: Route): { view: string; demo?: string } {
  switch (route.view) {
    case "viewer":
    case "analytics":
      return { view: route.view, demo: route.demo };
    case "starters":
      // A set has no one demo; a single one does.
      return route.demos.length === 1 ? { view: "starters", demo: route.demos[0] } : { view: "starters" };
    default:
      return { view: route.view };
  }
}

/**
 * The host a visit came from, or undefined for none or this site itself -
 * moving between pages here is not a referral.
 */
export function referrerHost(referrer: string, ownHost: string): string | undefined {
  if (!referrer) return undefined;
  try {
    const host = new URL(referrer).hostname.toLowerCase();
    return host && host !== ownHost.toLowerCase() ? host : undefined;
  } catch {
    return undefined;
  }
}

const VISITOR_KEY = "cs2.visitor";

function visitor(): string | null {
  try {
    let id = localStorage.getItem(VISITOR_KEY);
    if (!id || !/^[0-9a-f-]{36}$/.test(id)) {
      id = crypto.randomUUID();
      localStorage.setItem(VISITOR_KEY, id);
    }
    return id;
  } catch {
    // Storage refused (a private window, a blocked site): count nothing
    // rather than a new "visitor" on every page.
    return null;
  }
}

function send(events: Event[]) {
  // Automated browsers say so; their visits are not people's.
  if (navigator.webdriver) return;
  const id = visitor();
  if (!id) return;
  const body = JSON.stringify({ visitor: id, events });
  // sendBeacon survives the page being closed and never delays it. It
  // carries the session cookie, being same-origin.
  const sent = navigator.sendBeacon?.("/api/events", new Blob([body], { type: "application/json" }));
  if (!sent) {
    void fetch("/api/events", { method: "POST", body, keepalive: true, credentials: "include",
      headers: { "Content-Type": "application/json" } }).catch(() => {});
  }
}

let first = true;
let last = { key: "", at: 0 };

/**
 * Report a view of a route. The first of a page load carries the referrer.
 * The same view again within a second is one view: React runs a mount
 * effect twice in development, and a double count there would make local
 * numbers lie.
 */
export function reportView(route: Route) {
  const key = JSON.stringify(viewOf(route));
  const now = Date.now();
  if (key === last.key && now - last.at < 1000) return;
  last = { key, at: now };
  const e: Event = { kind: "view", ...viewOf(route), device: matchMedia("(max-width: 640px)").matches ? "mobile" : "desktop" };
  if (first) {
    e.referrer = referrerHost(document.referrer, location.hostname);
    first = false;
  }
  send([e]);
}

/** Errors reported per page load: enough to see a pattern, not a flood. */
const MAX_ERRORS = 5;

let listening = false;

/** Report uncaught script errors, each distinct message once. Installs once per page. */
export function reportErrors(current: () => Route) {
  if (listening) return;
  listening = true;
  const seen = new Set<string>();
  const report = (message: string) => {
    // What a browser says about an error in a script from another origin -
    // an extension, mostly. It carries nothing to act on.
    if (message === "Script error." || message === "Script error") return;
    if (!message || seen.has(message) || seen.size >= MAX_ERRORS) return;
    seen.add(message);
    send([{ kind: "error", view: viewOf(current()).view, detail: message.slice(0, 500) }]);
  };
  addEventListener("error", (e) => report(e.error instanceof Error ? `${e.error.name}: ${e.error.message}` : e.message));
  addEventListener("unhandledrejection", (e) => {
    const r = e.reason;
    report(r instanceof Error ? `${r.name}: ${r.message}` : `Unhandled rejection: ${String(r)}`);
  });
}
