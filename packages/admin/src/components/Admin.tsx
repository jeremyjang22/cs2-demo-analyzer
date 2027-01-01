import { useEffect, useState } from "react";
import Columns, { BLUE } from "./Columns";
import { AccessTab, DemosTab } from "./Manage";
import { ProsTab } from "./ProsTab";
import { RunnerTab, TelemetryTab } from "./Runner";
import { Badge, DemoLink, dayLabel, Loaded, MeContext, Range, Tile, useAdmin, when, Who } from "./shared";
import { adminGet, can, HttpError, SIGN_OUT_HREF, TZ, type AuditEntry, type Count, type Me, type Overview, type Person, type Usage } from "../api";
import { ago, bytes, count, duration } from "../format";
import { tabHref, TABS, type Tab } from "../route";

const TAB_LABEL: Record<Tab, string> = {
  overview: "Overview", usage: "Usage", people: "People", runner: "Runner",
  telemetry: "Telemetry", demos: "Demos", pros: "Pros", access: "Access", audit: "Audit log",
};

type MeState =
  | { status: "loading" }
  | { status: "in"; me: Me }
  /** Signed in to Access, but this account holds no admin role. */
  | { status: "no-role"; message: string }
  /** No verified Access token reached the API. */
  | { status: "out"; message: string }
  | { status: "down"; message: string };

function useMe(): MeState {
  const [state, setState] = useState<MeState>({ status: "loading" });
  useEffect(() => {
    adminGet<Me>("/me")
      .then((me) => setState({ status: "in", me }))
      .catch((e: Error) => {
        const status = e instanceof HttpError ? e.status : 0;
        if (status === 403) setState({ status: "no-role", message: e.message });
        else if (status === 401) setState({ status: "out", message: e.message });
        else setState({ status: "down", message: e.message });
      });
  }, []);
  return state;
}

/**
 * The admin dashboard: how the site is used, who uses it, how the demo
 * runner is doing, the API's health, and who may do what.
 *
 * A site of its own, apart from the one players use, with accounts of its
 * own: Cloudflare Access signs people in before this page even loads, and
 * the API checks the role of the address it vouched for on every request.
 * A button for something the viewer may not do is left out rather than
 * refused after a click - a courtesy; the API is the check.
 */
export default function Admin({ tab }: { tab: Tab }) {
  const auth = useMe();

  let body;
  if (auth.status === "loading") body = <p className="home-empty muted">Loading…</p>;
  else if (auth.status === "down") body = <p className="admin-error" role="alert">⚠ The API cannot be reached: {auth.message}</p>;
  else if (auth.status === "out") {
    body = (
      <div className="gate">
        <h1>Not signed in</h1>
        <p>The API did not receive a valid Cloudflare Access sign-in with this request ({auth.message}).</p>
        <p className="muted">
          In production Cloudflare Access signs you in before this page loads, so this usually means the
          Access application is not in front of this address, or the API's ACCESS_TEAM and ACCESS_AUD do
          not match it. docs/admin.md walks through the setup.
        </p>
      </div>
    );
  } else if (auth.status === "no-role") {
    body = (
      <div className="gate">
        <h1>No access yet</h1>
        <p>{auth.message}</p>
        <p><a className="upload-btn" href={SIGN_OUT_HREF}>Sign out</a></p>
      </div>
    );
  } else {
    const me = auth.me;
    body = (
      <MeContext.Provider value={me}>
        <nav className="admin-tabs" aria-label="Dashboard sections">
          {TABS.map((t) => (
            <a key={t} href={tabHref(t)} aria-current={t === tab ? "page" : undefined}>{TAB_LABEL[t]}</a>
          ))}
        </nav>
        {tab === "overview" && <OverviewTab />}
        {tab === "usage" && <UsageTab />}
        {tab === "people" && <PeopleTab />}
        {tab === "runner" && <RunnerTab canRetry={can(me, "jobs.manage")} />}
        {tab === "telemetry" && <TelemetryTab />}
        {tab === "demos" && <DemosTab canEdit={can(me, "demos.manage")} canUpload={can(me, "demos.add")} />}
        {tab === "pros" && <ProsTab canEdit={can(me, "pros.manage")} />}
        {tab === "access" && <AccessTab />}
        {tab === "audit" && <AuditTab />}
      </MeContext.Provider>
    );
  }

  return (
    <div className="home admin">
      <header className="admin-head">
        <a className="admin-brand" href="./">CS2 Demo Analyzer <span>admin</span></a>
        {auth.status === "in" && (
          <div className="admin-account">
            <span title="Signed in through Cloudflare Access">{auth.me.email}</span>
            <a href={SIGN_OUT_HREF}>Sign out</a>
          </div>
        )}
      </header>
      {body}
    </div>
  );
}

function OverviewTab() {
  const [load] = useAdmin<Overview>("/overview");
  return (
    <Loaded load={load}>
      {(o) => {
        const offline = o.workersOnline === 0;
        const waiting = offline && o.queued > 0;
        const demos = Object.values(o.demos).reduce((a, b) => a + b, 0);
        return (
          <>
            <Group title="Usage" href={tabHref("usage")}>
              <Tile label="Visitors, 24 h" value={count(o.visitors24h)} note={`${count(o.views24h)} page views`} />
              <Tile label="Visitors, 7 days" value={count(o.visitors7d)} note={`${count(o.views7d)} page views`} />
              <Tile label="Signed in, 7 days" value={count(o.signedIn7d)} note="accounts that viewed a page" />
              <Tile label="Accounts" value={count(o.users)} note={`${count(o.newUsers7d)} new this week`} />
            </Group>
            <Group title="Runner" href={tabHref("runner")}>
              <Tile
                label="Workers online"
                value={`${o.workersOnline} of ${o.workers}`}
                tone={offline ? "warning" : "good"}
                note={offline ? "⚠ no worker has reported in recently" : "✓ processing is available"}
              />
              <Tile
                label="Queued"
                value={count(o.queued)}
                tone={waiting ? "warning" : undefined}
                note={o.oldestQueued ? `oldest waiting ${ago(o.oldestQueued).replace(" ago", "")}${waiting ? ", for a worker" : ""}` : `${o.running} running`}
              />
              <Tile label="Processed, 7 days" value={count(o.done7d)} note={`${o.failed7d} failed`} tone={o.failed7d > 0 ? "critical" : undefined} />
              <Tile label="Demos" value={count(demos)} note={Object.entries(o.demos).map(([k, v]) => `${v} ${k}`).join(" · ") || "none yet"} />
            </Group>
            <Group title="Health" href={tabHref("telemetry")}>
              <Tile label="API requests, 24 h" value={count(o.requests24h)} note={`p95 ${duration(o.p95ms24h)}`} />
              <Tile
                label="Server errors, 24 h"
                value={count(o.serverErrors24h)}
                tone={o.serverErrors24h > 0 ? "critical" : "good"}
                note={o.serverErrors24h > 0 ? "✕ 5xx answers from the API" : "✓ none"}
              />
              <Tile
                label="Page errors, 24 h"
                value={count(o.clientErrors24h)}
                tone={o.clientErrors24h > 0 ? "warning" : "good"}
                note={o.clientErrors24h > 0 ? "⚠ scripts failed in browsers" : "✓ none reported"}
              />
              <Tile
                label="Database"
                value={bytes(o.databaseBytes)}
                note={`of 500 MB on Supabase's free plan`}
                tone={o.databaseBytes > 400 * 1024 * 1024 ? "warning" : undefined}
              />
            </Group>
          </>
        );
      }}
    </Loaded>
  );
}

function Group({ title, href, children }: { title: string; href: string; children: React.ReactNode }) {
  return (
    <section className="admin-group">
      <div className="list-head">
        <h2 className="home-h2">{title}</h2>
        <a className="admin-more" href={href}>Details →</a>
      </div>
      <div className="tiles">{children}</div>
    </section>
  );
}

const DAY_RANGES = [
  { value: 7, label: "7 days" },
  { value: 30, label: "30 days" },
  { value: 90, label: "90 days" },
];

function UsageTab() {
  const [days, setDays] = useState(30);
  const [load] = useAdmin<Usage>("/usage", { days, tz: TZ });
  return (
    <>
      <div className="admin-bar"><Range value={days} options={DAY_RANGES} onChange={setDays} /></div>
      <Loaded load={load}>
        {(u) => (
          <>
            <div className="tiles">
              <Tile label="Page views" value={count(u.views)} />
              <Tile label="Visitors" value={count(u.visitors)} note="distinct browsers" />
              <Tile label="Signed-in accounts" value={count(u.signedIn)} note="that viewed a page" />
              <Tile label="New accounts" value={count(u.newUsers)} note="first sign-in in this period" />
            </div>
            <section className="admin-group">
              <h2 className="home-h2">Page views per day</h2>
              <Columns
                label={`Page views per day, the last ${days} days`}
                series={[{ name: "Page views", color: BLUE }]}
                columns={u.days.map((d) => ({
                  label: dayLabel(d.date),
                  title: dayLabel(d.date, true),
                  values: [d.views],
                  extra: [`${d.visitors} visitors`, `${d.signedIn} signed in`, ...(d.errors ? [`${d.errors} page errors`] : [])],
                }))}
              />
              <p className="hint">Days are in your time zone ({u.tz}). A visitor is a browser, counted once per day it visits.</p>
            </section>
            <div className="admin-cols">
              <Breakdown title="Pages" rows={u.pages} name={(n) => n} />
              <Breakdown title="Most watched demos" rows={u.demos} name={(n) => <DemoLink name={n} />} />
              <Breakdown title="Came from" rows={u.referrers} name={(n) => n} empty="No visits from other sites yet." />
              <Breakdown title="Devices" rows={u.devices} name={(n) => n} />
            </div>
          </>
        )}
      </Loaded>
    </>
  );
}

function Breakdown({ title, rows, name, empty = "Nothing yet." }: {
  title: string;
  rows: Count[];
  name: (n: string) => React.ReactNode;
  empty?: string;
}) {
  const top = Math.max(1, ...rows.map((r) => r.views));
  return (
    <section className="admin-group">
      <h2 className="home-h2">{title}</h2>
      {rows.length === 0 ? <p className="home-empty muted">{empty}</p> : (
        <div className="table-wrap">
          <table className="demos">
            <thead><tr><th /><th className="num">Views</th><th className="num">Visitors</th></tr></thead>
            <tbody>
              {rows.map((r) => (
                <tr key={r.name}>
                  <td>
                    {name(r.name)}
                    <span className="meter" aria-hidden="true"><span style={{ width: `${(r.views / top) * 100}%` }} /></span>
                  </td>
                  <td className="num">{count(r.views)}</td>
                  <td className="num">{count(r.visitors)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}

function PeopleTab() {
  const [load] = useAdmin<{ people: Person[] }>("/people");
  const [filter, setFilter] = useState("");
  return (
    <Loaded load={load}>
      {({ people }) => {
        const f = filter.trim().toLowerCase();
        const shown = f ? people.filter((p) => p.steamid.includes(f) || p.name?.toLowerCase().includes(f) || p.roles.some((r) => r.role.includes(f))) : people;
        return (
          <section>
            <div className="list-head">
              <h2 className="home-h2">Everyone who has signed in to the site or holds a site role</h2>
              <span className="count">{shown.length === people.length ? people.length : `${shown.length} of ${people.length}`}</span>
            </div>
            <div className="admin-bar">
              <input className="admin-input" placeholder="Filter by name, steamid or role" value={filter} onChange={(e) => setFilter(e.target.value)} aria-label="Filter people" />
              <a className="admin-more" href={tabHref("access")}>Grant or revoke site roles →</a>
            </div>
            <div className="table-wrap">
              <table className="demos">
                <thead>
                  <tr>
                    <th>Person</th><th>Roles</th><th>Last active</th><th>Last sign-in</th>
                    <th className="num">Views, 30 d</th><th className="num">Uploads</th>
                  </tr>
                </thead>
                <tbody>
                  {shown.map((p) => (
                    <tr key={p.steamid}>
                      <td><Who steamid={p.steamid} name={p.name} avatar={p.avatar} /></td>
                      <td>
                        <div className="tags">
                          {p.roles.length ? p.roles.map((r) => <span key={r.role} className="chip" title={r.note}>{r.role}</span>) : <span className="muted">—</span>}
                        </div>
                      </td>
                      <td title={when(p.lastActive)}>{ago(p.lastActive)}</td>
                      <td title={when(p.lastSignIn)}>{p.lastSignIn ? ago(p.lastSignIn) : "never"}</td>
                      <td className="num">{count(p.views30d)}</td>
                      <td className="num">{count(p.uploads)}</td>
                    </tr>
                  ))}
                  {shown.length === 0 && <tr className="empty-row"><td colSpan={6}>Nobody matches.</td></tr>}
                </tbody>
              </table>
            </div>
            <p className="hint">These are the site's Steam accounts. Admin accounts are separate, and listed on the Access tab. Last active is the last page they viewed while signed in; last sign-in is the last time they went through Steam.</p>
          </section>
        );
      }}
    </Loaded>
  );
}

/** What an audit entry did, in words. */
function describe(e: AuditEntry): string {
  const d = (e.detail ?? {}) as Record<string, unknown>;
  switch (e.action) {
    case "admin.grant": return `made ${e.target} ${d.role}${d.note ? ` (${d.note})` : ""}`;
    case "admin.note": return `noted ${e.target}: ${d.note}`;
    case "admin.revoke": return `removed ${d.role} from ${e.target}`;
    case "member.grant": return `granted ${d.role} to Steam account ${e.target}${d.note ? ` (${d.note})` : ""}`;
    case "member.note": return `noted Steam account ${e.target} as ${d.role}: ${d.note}`;
    case "member.revoke": return `revoked ${d.role} from Steam account ${e.target}`;
    case "role.create": return `created ${d.scope ?? ""} role ${e.target}: ${(d.permissions as string[] | undefined)?.join(", ") || "no permissions"}`;
    case "role.update": return `changed role ${e.target}: ${(d.permissions as string[] | undefined)?.join(", ") || "no permissions"}`;
    case "role.delete": return `deleted role ${e.target}${d.members ? `, held by ${d.members}` : ""}`;
    case "job.retry": return `retried ${e.target} (${d.demo})`;
    case "pro.add": return `added pro ${d.name} (${e.target})${d.team ? ` of ${d.team}` : ""}, accounts ${(d.steamids as string[] | undefined)?.join(", ")}`;
    case "pro.remove": return `removed pro ${d.name} (${e.target})`;
    case "pro.update":
      return `changed pro ${e.target}: ${Object.entries(d).map(([k, v]) => {
        const [a, b] = (v as [unknown, unknown]).map((x) => (Array.isArray(x) ? x.join(", ") : x));
        return `${k} ${a === "" ? "—" : String(a)} → ${b === "" ? "—" : String(b)}`;
      }).join("; ")}`;
    case "demo.update":
      return `changed ${e.target}: ${Object.entries(d).map(([k, v]) => {
        const [a, b] = v as [unknown, unknown];
        return `${k} ${a === "" ? "—" : String(a)} → ${b === "" ? "—" : String(b)}`;
      }).join(", ")}`;
    default: return `${e.action} ${e.target}`;
  }
}

function AuditTab() {
  const [load] = useAdmin<{ entries: AuditEntry[] }>("/audit");
  const [older, setOlder] = useState<AuditEntry[]>([]);
  const [more, setMore] = useState(true);
  return (
    <Loaded load={load}>
      {({ entries }) => {
        const all = [...entries, ...older];
        const loadOlder = async () => {
          const last = all[all.length - 1];
          const next = await adminGet<{ entries: AuditEntry[] }>("/audit", { before: last.id });
          setOlder((o) => [...o, ...next.entries]);
          setMore(next.entries.length === 50);
        };
        return (
          <section>
            <h2 className="home-h2">Every change made to roles, demos, pros and jobs</h2>
            {all.length === 0 ? <p className="home-empty muted">Nothing has been changed yet.</p> : (
              <ol className="audit">
                {all.map((e) => (
                  <li key={e.id}>
                    <time dateTime={e.at} title={new Date(e.at).toLocaleString()}>{when(e.at)}</time>
                    <span className="audit-who">{e.actor ?? <Badge state="command line" />}</span>
                    <span>{describe(e)}</span>
                  </li>
                ))}
              </ol>
            )}
            {all.length >= 50 && more && <button type="button" className="upload-btn" onClick={() => void loadOlder()}>Older</button>}
          </section>
        );
      }}
    </Loaded>
  );
}
