import { useState } from "react";
import Columns, { BLUE } from "./Columns";
import { Badge, dayLabel, DemoLink, Loaded, Note, Range, Tile, useAdmin, when, Who } from "./shared";
import { adminSend, jobLog, TZ, type JobRow, type Runner, type Telemetry } from "../api";
import { ago, bytes, count, duration } from "../format";

/** Status colors, each with its word in the legend: done is good, failed is critical. */
const GOOD = "#0aac23";
const CRITICAL = "#dc3c3d";

function took(j: JobRow): string {
  if (!j.startedAt) return "—";
  const end = j.finishedAt ? Date.parse(j.finishedAt) : Date.now();
  return duration(end - Date.parse(j.startedAt));
}

/**
 * demo-worker: which machines are processing, what is waiting, how long it
 * takes, and what failed - with the log and a retry a click away. The retry
 * is the re-queue that used to be an UPDATE typed into the database.
 */
export function RunnerTab({ canRetry }: { canRetry: boolean }) {
  const [load, reload] = useAdmin<Runner>("/runner", { tz: TZ });
  const [log, setLog] = useState<{ id: number; text: string } | null>(null);
  const [note, setNote] = useState<{ text: string; error: boolean } | null>(null);

  const showLog = async (id: number) => {
    try {
      setLog({ id, text: await jobLog(id) });
    } catch (e) {
      setLog({ id, text: (e as Error).message });
    }
  };
  const retry = async (j: JobRow) => {
    try {
      await adminSend("POST", `/jobs/${j.id}/retry`);
      setNote({ text: `Job ${j.id} (${j.demo}) is queued again.`, error: false });
      reload();
    } catch (e) {
      setNote({ text: (e as Error).message, error: true });
    }
  };

  return (
    <Loaded load={load}>
      {(r) => (
        <>
          <section className="admin-group">
            <div className="list-head">
              <h2 className="home-h2">Workers</h2>
              <button type="button" className="admin-more link" onClick={reload}>Refresh</button>
            </div>
            {r.workers.length === 0 ? (
              <p className="home-empty muted">No demo-worker has ever reported in. See docs/demo-worker.md to start one.</p>
            ) : (
              <div className="tiles">
                {r.workers.map((w) => (
                  <div key={w.name} className={`tile tone-${w.online ? "good" : "warning"}`}>
                    <div className="tile-label">{w.name}</div>
                    <div className="tile-value"><Badge state={w.online ? "online" : "offline"} /></div>
                    <div className="tile-note">
                      {w.online ? (w.demo ? `processing ${w.demo}` : "idle") : `last seen ${ago(w.seenAt)}`}
                      <br />version {w.version.slice(0, 12)} · up since {when(w.startedAt)}
                    </div>
                  </div>
                ))}
              </div>
            )}
            <p className="hint">A worker reports in every 30 seconds; one silent for {r.leaseSeconds / 60} minutes is offline, and its job goes back to the queue.</p>
          </section>

          <div className="tiles">
            <Tile label="Queued" value={count(r.queued)} note={r.oldestQueued ? `oldest since ${when(r.oldestQueued)}` : "nothing waiting"}
              tone={r.queued > 0 && !r.workers.some((w) => w.online) ? "warning" : undefined} />
            <Tile label="Running" value={count(r.running)} />
            <Tile label="Processed, 30 days" value={count(r.done30d)} note={`${r.failed30d} failed`} tone={r.failed30d > 0 ? "critical" : undefined} />
            <Tile label="Processing time" value={r.runP50ms ? duration(r.runP50ms) : "—"} note={r.runP90ms ? `median; 9 in 10 under ${duration(r.runP90ms)}` : "median"} />
            <Tile label="Wait before starting" value={r.waitP50ms ? duration(r.waitP50ms) : "—"} note="median, upload to start: mostly whether the PC was on" />
          </div>

          <section className="admin-group">
            <h2 className="home-h2">Jobs finished per day</h2>
            <Columns
              label="Processing jobs finished per day, the last 30 days"
              series={[{ name: "Done", color: GOOD }, { name: "Failed", color: CRITICAL }]}
              columns={r.days.map((d) => ({ label: dayLabel(d.date), title: dayLabel(d.date, true), values: [d.done, d.failed] }))}
              height={140}
            />
          </section>

          {r.steps.length > 0 && (
            <section className="admin-group">
              <h2 className="home-h2">Where the time goes</h2>
              <div className="table-wrap">
                <table className="demos">
                  <thead><tr><th>Step</th><th className="num">Median</th><th className="num">9 in 10 under</th><th className="num">Jobs</th></tr></thead>
                  <tbody>
                    {r.steps.map((s) => (
                      <tr key={s.step}><td>{s.step}</td><td className="num">{duration(s.p50ms)}</td><td className="num">{duration(s.p90ms)}</td><td className="num">{s.jobs}</td></tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </section>
          )}

          <section className="admin-group">
            <h2 className="home-h2">Recent jobs</h2>
            <Note note={note} />
            <div className="table-wrap">
              <table className="demos">
                <thead>
                  <tr><th>Job</th><th>Demo</th><th>State</th><th>Uploaded by</th><th className="num">Size</th><th className="num">Took</th><th>Finished</th><th /></tr>
                </thead>
                <tbody>
                  {r.jobs.map((j) => (
                    <tr key={j.id}>
                      <td className="num">{j.id}</td>
                      <td>
                        {j.demoStatus === "ready" ? <DemoLink className="demo-label" name={j.demo} /> : j.demo}
                        {j.error && <div className="job-error">{j.error}</div>}
                      </td>
                      <td><Badge state={j.state} />{j.attempts > 1 && <span className="muted"> ×{j.attempts}</span>}</td>
                      <td>{j.uploaderAdmin ? <span title="uploaded from the dashboard">{j.uploaderAdmin}</span> : <Who steamid={j.uploader} name={j.uploaderName} />}</td>
                      <td className="num">{bytes(j.size)}</td>
                      <td className="num">{took(j)}</td>
                      <td title={when(j.finishedAt)}>{j.finishedAt ? ago(j.finishedAt) : j.state === "running" ? `on ${j.worker}` : "—"}</td>
                      <td className="actions">
                        {j.attempts > 0 && <button type="button" className="link" onClick={() => void showLog(j.id)}>Log</button>}
                        {canRetry && r.canRetry && j.state === "failed" && <button type="button" className="link" onClick={() => void retry(j)}>Retry</button>}
                      </td>
                    </tr>
                  ))}
                  {r.jobs.length === 0 && <tr className="empty-row"><td colSpan={8}>No uploads have been processed yet.</td></tr>}
                </tbody>
              </table>
            </div>
            {log && (
              <div className="job-log">
                <div className="list-head">
                  <h2 className="home-h2">Job {log.id}, latest attempt</h2>
                  <button type="button" className="admin-more link" onClick={() => setLog(null)}>Close</button>
                </div>
                <pre>{log.text}</pre>
              </div>
            )}
          </section>
        </>
      )}
    </Loaded>
  );
}

const HOUR_RANGES = [
  { value: 24, label: "24 hours" },
  { value: 168, label: "7 days" },
  { value: 720, label: "30 days" },
];

/**
 * The API's own health, counted per request (api/internal/telemetry), the
 * errors pages reported, and how full the database is.
 */
export function TelemetryTab() {
  const [hours, setHours] = useState(24);
  const [load] = useAdmin<Telemetry>("/telemetry", { hours });
  return (
    <>
      <div className="admin-bar"><Range value={hours} options={HOUR_RANGES} onChange={setHours} /></div>
      <Loaded load={load}>
        {(t) => {
          const total = t.routes.reduce((a, r) => a + r.count, 0);
          const server = t.routes.reduce((a, r) => a + r.serverErrors, 0);
          const used = t.databaseBytes / t.databaseLimit;
          // Past two days, hourly columns are too thin to read: sum to days.
          const series = hours > 48 ? byDay(t.series) : t.series.map((h) => ({
            label: new Date(h.at).toLocaleTimeString("en-US", { hour: "numeric" }),
            title: new Date(h.at).toLocaleString("en-US", { weekday: "short", month: "short", day: "numeric", hour: "numeric" }),
            values: [h.count],
            extra: [`${h.serverErrors} server errors`, `p95 ${duration(h.p95Ms)}`],
          }));
          return (
            <>
              <div className="tiles">
                <Tile label="Requests" value={count(total)} note="to the API, health checks aside" />
                <Tile label="Server errors" value={count(server)} tone={server ? "critical" : "good"}
                  note={server ? `✕ ${((server / Math.max(1, total)) * 100).toFixed(2)}% of requests` : "✓ none"} />
                <Tile label="Page errors" value={count(t.scriptErrors.reduce((a, e) => a + e.count, 0))}
                  tone={t.scriptErrors.length ? "warning" : "good"} note={t.scriptErrors.length ? "⚠ see below" : "✓ none reported"} />
                <Tile label="Database" value={bytes(t.databaseBytes)} tone={used > 0.8 ? "warning" : undefined}
                  note={<><span className="meter wide" aria-hidden="true"><span style={{ width: `${Math.min(100, used * 100)}%` }} /></span>{(used * 100).toFixed(1)}% of {bytes(t.databaseLimit)}</>} />
              </div>

              <section className="admin-group">
                <h2 className="home-h2">API requests per {hours > 48 ? "day" : "hour"}</h2>
                <Columns label={`API requests per ${hours > 48 ? "day" : "hour"}`} series={[{ name: "Requests", color: BLUE }]} columns={series} />
              </section>

              <section className="admin-group">
                <h2 className="home-h2">By route</h2>
                <div className="table-wrap">
                  <table className="demos">
                    <thead>
                      <tr>
                        <th>Route</th><th className="num">Requests</th><th className="num">4xx</th><th className="num">5xx</th>
                        <th className="num">Median</th><th className="num">p95</th><th className="num">Slowest</th>
                      </tr>
                    </thead>
                    <tbody>
                      {t.routes.map((r) => (
                        <tr key={r.route}>
                          <td><code>{r.route}</code></td>
                          <td className="num">{count(r.count)}</td>
                          <td className="num">{count(r.clientErrors)}</td>
                          <td className={`num${r.serverErrors ? " bad" : ""}`}>{count(r.serverErrors)}</td>
                          <td className="num">{duration(r.p50Ms)}</td>
                          <td className="num">{duration(r.p95Ms)}</td>
                          <td className="num">{duration(r.maxMs)}</td>
                        </tr>
                      ))}
                      {t.routes.length === 0 && <tr className="empty-row"><td colSpan={7}>No requests counted in this period.</td></tr>}
                    </tbody>
                  </table>
                </div>
                <p className="hint">4xx is mostly people signed out, which is normal; 5xx is ours. Times are upper estimates, read off a histogram.</p>
              </section>

              <section className="admin-group">
                <h2 className="home-h2">Errors in visitors' browsers</h2>
                {t.scriptErrors.length === 0 ? <p className="home-empty muted">No page has reported an error in this period.</p> : (
                  <div className="table-wrap">
                    <table className="demos">
                      <thead><tr><th>Error</th><th>Page</th><th className="num">Times</th><th className="num">Visitors</th><th>Last</th></tr></thead>
                      <tbody>
                        {t.scriptErrors.map((e) => (
                          <tr key={e.detail}>
                            <td><code className="wrap">{e.detail}</code></td>
                            <td>{e.view}</td>
                            <td className="num">{count(e.count)}</td>
                            <td className="num">{count(e.visitors)}</td>
                            <td>{ago(e.last)}</td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                )}
              </section>

              <section className="admin-group">
                <h2 className="home-h2">Database tables</h2>
                <div className="table-wrap">
                  <table className="demos">
                    <thead><tr><th>Table</th><th className="num">Size</th><th className="num">Rows (estimate)</th></tr></thead>
                    <tbody>
                      {t.tables.map((x) => (
                        <tr key={x.name}><td><code>{x.name}</code></td><td className="num">{bytes(x.bytes)}</td><td className="num">{count(x.rows)}</td></tr>
                      ))}
                    </tbody>
                  </table>
                </div>
                <p className="hint">Page views are kept 180 days and request counts 90, then deleted, so the telemetry does not grow without end.</p>
              </section>
            </>
          );
        }}
      </Loaded>
    </>
  );
}

/** Hourly counts summed into local days. */
function byDay(series: Telemetry["series"]) {
  const days = new Map<string, { count: number; errors: number; p95: number }>();
  for (const h of series) {
    const d = new Date(h.at);
    const key = `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
    const day = days.get(key) ?? { count: 0, errors: 0, p95: 0 };
    day.count += h.count;
    day.errors += h.serverErrors;
    day.p95 = Math.max(day.p95, h.p95Ms);
    days.set(key, day);
  }
  return [...days].map(([date, d]) => ({
    label: dayLabel(date),
    title: dayLabel(date, true),
    values: [d.count],
    extra: [`${d.errors} server errors`, `worst hourly p95 ${duration(d.p95)}`],
  }));
}
