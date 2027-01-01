/**
 * Which tab is showing: ?tab=<name>. By query parameter for the same
 * reason as the site's routing (web/src/route.ts): the build uses relative
 * asset URLs, which a path route would break.
 */

export const TABS = ["overview", "usage", "people", "runner", "telemetry", "demos", "pros", "access", "audit"] as const;
export type Tab = (typeof TABS)[number];

export function tabOf(search: string): Tab {
  const t = new URLSearchParams(search).get("tab");
  return (TABS as readonly string[]).includes(t ?? "") ? (t as Tab) : "overview";
}

export function tabHref(tab: Tab): string {
  return tab === "overview" ? "./" : `?tab=${tab}`;
}
