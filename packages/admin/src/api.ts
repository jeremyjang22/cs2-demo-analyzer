/**
 * The dashboard's backend, /api/admin/* (packages/api/internal/admin),
 * reached through this app's own Worker. The types mirror the Go structs'
 * JSON; each tab reads one endpoint.
 *
 * There is no sign-in here: Cloudflare Access stands in front of the whole
 * site and puts its token on every request, and the API verifies it. Every
 * change is sent as JSON, which the API requires of anything that is not a
 * read - see admin.go's guard for why.
 */

import { timeZone } from "./format";

const BASE = "/api/admin";

/** The JSON body of a response, or an Error carrying the API's message. */
export async function ok<T>(res: Response): Promise<T> {
  if (res.ok) return (await res.json()) as T;
  let message = `HTTP ${res.status}`;
  try {
    const body = (await res.json()) as { error?: string };
    if (body.error) message = body.error;
  } catch {
    // not JSON: an Access or proxy page; the status says enough
  }
  throw new HttpError(res.status, message);
}

export class HttpError extends Error {
  constructor(readonly status: number, message: string) {
    super(message);
  }
}

/** Who is signed in to the dashboard, and what they may do. */
export interface Me {
  email: string;
  permissions: string[];
  /** The public site's origin, for links to a demo; "" if unknown. */
  site: string;
}

export function can(me: Me, permission: string): boolean {
  return me.permissions.includes(permission);
}

/**
 * Cloudflare Access's own sign-out, on this host: it ends the Access
 * session, after which the next request goes back to its login page.
 */
export const SIGN_OUT_HREF = "/cdn-cgi/access/logout";

/** A demo on the public site, or null when the site is not known. */
export function demoHref(me: Me, name: string): string | null {
  return me.site ? `${me.site}/?demo=${encodeURIComponent(name)}` : null;
}

export async function adminGet<T>(path: string, params: Record<string, string | number> = {}, signal?: AbortSignal): Promise<T> {
  const q = new URLSearchParams(Object.entries(params).map(([k, v]) => [k, String(v)]));
  const url = `${BASE}${path}${q.size ? `?${q}` : ""}`;
  return ok<T>(await fetch(url, { credentials: "include", signal }));
}

/** A change, as JSON; resolves to the API's answer or throws its message. */
export async function adminSend<T>(method: "POST" | "PUT" | "PATCH" | "DELETE", path: string, body?: unknown): Promise<T> {
  return ok<T>(await fetch(`${BASE}${path}`, {
    method,
    credentials: "include",
    headers: { "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  }));
}

/** A job's log is text, not JSON. */
export async function jobLog(id: number): Promise<string> {
  const res = await fetch(`${BASE}/jobs/${id}/log`, { credentials: "include" });
  if (res.ok) return res.text();
  return ok<string>(res);
}

/** The reader's time zone, so a day on a chart is their day. */
export const TZ = timeZone();

export interface Overview {
  visitors24h: number;
  visitors7d: number;
  views24h: number;
  views7d: number;
  signedIn7d: number;
  clientErrors24h: number;
  users: number;
  newUsers7d: number;
  demos: Record<string, number>;
  workersOnline: number;
  workers: number;
  queued: number;
  running: number;
  oldestQueued?: string;
  done7d: number;
  failed7d: number;
  requests24h: number;
  serverErrors24h: number;
  p95ms24h: number;
  databaseBytes: number;
}

export interface Day { date: string; views: number; visitors: number; signedIn: number; errors: number }
export interface Count { name: string; views: number; visitors: number }

export interface Usage {
  since: string;
  tz: string;
  days: Day[];
  views: number;
  visitors: number;
  signedIn: number;
  newUsers: number;
  pages: Count[];
  demos: Count[];
  referrers: Count[];
  devices: Count[];
}

export interface Membership { role: string; note?: string; grantedBy?: string; grantedAt: string }

export interface Person {
  steamid: string;
  name?: string;
  avatar?: string;
  signedUp?: string;
  lastSignIn?: string;
  lastActive?: string;
  views30d: number;
  uploads: number;
  roles: Membership[];
}

export interface WorkerRow {
  name: string;
  version: string;
  startedAt: string;
  seenAt: string;
  online: boolean;
  jobId?: number;
  demo?: string;
}

export interface JobRow {
  id: number;
  demo: string;
  demoStatus: string;
  uploader?: string;
  uploaderName?: string;
  /** The admin account that uploaded it from the dashboard, instead of a Steam account. */
  uploaderAdmin?: string;
  size: number;
  state: "queued" | "running" | "done" | "failed";
  attempts: number;
  error?: string;
  worker?: string;
  createdAt: string;
  startedAt?: string;
  finishedAt?: string;
  steps?: Record<string, number>;
}

export interface Runner {
  workers: WorkerRow[];
  queued: number;
  running: number;
  oldestQueued?: string;
  done30d: number;
  failed30d: number;
  runP50ms: number;
  runP90ms: number;
  waitP50ms: number;
  steps: { step: string; p50ms: number; p90ms: number; jobs: number }[];
  days: { date: string; done: number; failed: number }[];
  jobs: JobRow[];
  leaseSeconds: number;
  canRetry: boolean;
}

export interface RouteStats {
  route: string;
  count: number;
  clientErrors: number;
  serverErrors: number;
  avgMs: number;
  p50Ms: number;
  p95Ms: number;
  maxMs: number;
}

export interface Telemetry {
  hours: number;
  routes: RouteStats[];
  series: { at: string; count: number; serverErrors: number; p95Ms: number }[];
  scriptErrors: { detail: string; view: string; count: number; visitors: number; last: string }[];
  databaseBytes: number;
  databaseLimit: number;
  tables: { name: string; bytes: number; rows: number }[];
}

export interface DemoRow {
  name: string;
  status: string;
  visibility: "public" | "pros" | "link" | "private";
  owner?: string;
  ownerName?: string;
  uploader?: string;
  uploaderName?: string;
  /** The admin account that uploaded it from the dashboard, instead of a Steam account. */
  uploaderAdmin?: string;
  kind?: string;
  event?: string;
  date?: string;
  title?: string;
  sample: boolean;
  map?: string;
  rounds: number;
  size: number;
  createdAt: string;
  parsedAt?: string;
  views30d: number;
  visitors30d: number;
}

/** One of this admin's uploads from the dashboard (internal/admin/uploads.go). */
export interface AdminUpload {
  id: string;
  name: string;
  status: "uploading" | "queued" | "parsing" | "ready" | "failed";
  filename: string;
  size: number;
  error?: string;
  createdAt: string;
  visibility: DemoRow["visibility"];
  kind?: string;
  date?: string;
  /** Once ready: the pros the catalogue found in its roster, by slug. */
  pros?: string[];
}

export interface UploadList {
  /** False when the API has no bucket keys: nothing can be uploaded. */
  configured: boolean;
  maxBytes?: number;
  uploads: AdminUpload[];
  processing?: { online: boolean };
}

/** The answer to starting an upload: where to PUT it, or the demo it already is. */
export interface UploadTicket {
  upload: AdminUpload;
  url?: string;
  expires?: string;
  duplicate: boolean;
}

/** A demo's declaration as the API takes it: an info.json; "" clears a field. */
export interface DemoChange {
  visibility?: string;
  owner?: string;
  kind?: string;
  event?: string;
  date?: string;
  title?: string;
  sample?: boolean;
}

/** Which kind of account a role or permission is for. */
export type Scope = "admin" | "site";

export interface Role {
  name: string;
  scope: Scope;
  description: string;
  permissions: string[];
  builtin: boolean;
  members: number;
  createdAt: string;
}

/** An admin account: an email, signed in through Cloudflare Access. */
export interface AdminAccount {
  email: string;
  note?: string;
  addedBy?: string;
  addedAt: string;
  lastSeen?: string;
  roles: Membership[];
}

/** A Steam account holding a site role. */
export interface SiteMember {
  steamid: string;
  name?: string;
  roles: Membership[];
}

/** A pro on the Pros tab: the catalogue entry, and the games it finds. */
export interface ProRow {
  slug: string;
  name: string;
  team?: string;
  steamids: string[];
  /** Catalogued single games any of their accounts played in. */
  games: number;
  /** The same, per account: one with none is most likely mistyped. */
  accounts: Record<string, number>;
}

/** Adding (with slug) or changing (without) a pro. */
export interface ProChange {
  slug?: string;
  name: string;
  team: string;
  steamids: string[];
}

export interface Access {
  permissions: { name: string; scope: Scope; description: string }[];
  roles: Role[];
  admins: AdminAccount[];
  members: SiteMember[];
  you: { email: string; permissions: string[]; grantable: string[] };
}

export interface AuditEntry {
  id: number;
  at: string;
  /** The admin account's email; absent for the command line. */
  actor?: string;
  action: string;
  target: string;
  detail?: unknown;
}
