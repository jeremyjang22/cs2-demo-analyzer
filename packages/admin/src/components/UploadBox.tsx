import { useEffect, useRef, useState, type FormEvent } from "react";
import { Badge, DemoLink, Loaded, Note, useAdmin } from "./shared";
import type { AdminUpload, UploadList } from "../api";
import {
  declarationProblem, fileProblem, inProgress, mb, NEW_DECLARATION, prosText, statusText, uploadDemo,
  type Declaration, type Stage,
} from "../upload";
import { ago } from "../format";

type Said = { text: string; error: boolean } | null;

/** How often the list is asked again while something is processing. */
const POLL_MS = 5000;

/**
 * Uploading a pro's game (demos.add): the file and what it is declared as,
 * through the same queue and worker as the site's uploads. onReady is told
 * when one of them finishes processing, so the catalogue below can show it.
 */
export function UploadBox({ onReady }: { onReady: () => void }) {
  const [load, reload] = useAdmin<UploadList>("/uploads");
  const list = load.status === "ready" ? load.data.uploads : [];
  const busy = inProgress(list);

  // Ask again while anything is queued or processing, and say when one is
  // done: the catalogue lists it from then on.
  useEffect(() => {
    if (!busy) return;
    const t = setInterval(reload, POLL_MS);
    return () => clearInterval(t);
  }, [busy, reload]);
  const pending = useRef(new Set<string>());
  useEffect(() => {
    let finished = false;
    for (const u of list) {
      if (u.status === "queued" || u.status === "parsing") pending.current.add(u.id);
      else if (pending.current.delete(u.id) && u.status === "ready") finished = true;
    }
    if (finished) onReady();
  }, [list, onReady]);

  return (
    <section className="admin-group">
      <div className="list-head">
        <h2 className="home-h2">Upload a pro's game</h2>
      </div>
      <Loaded load={load}>
        {(data) => data.configured
          ? <UploadForm maxBytes={data.maxBytes ?? 0} onStarted={reload} />
          : <p className="hint">This server has no storage keys, so nothing can be uploaded (docs/uploads.md).</p>}
      </Loaded>
      {load.status === "ready" && load.data.uploads.length > 0 && (
        <UploadRows list={load.data.uploads} online={load.data.processing?.online ?? true} matches={load.data.matchesPros ?? false} />
      )}
    </section>
  );
}

function UploadForm({ maxBytes, onStarted }: { maxBytes: number; onStarted: () => void }) {
  const [file, setFile] = useState<File | null>(null);
  const [d, setD] = useState<Declaration>(NEW_DECLARATION);
  const [stage, setStage] = useState<Stage | null>(null);
  const [note, setNote] = useState<Said>(null);
  const input = useRef<HTMLInputElement>(null);
  const set = <K extends keyof Declaration>(k: K, v: Declaration[K]) => setD((old) => ({ ...old, [k]: v }));
  const needsOwner = d.visibility === "private" || d.visibility === "link";

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!file) return setNote({ text: "Choose a .dem or .dem.zst file first.", error: true });
    const problem = fileProblem(file, maxBytes) ?? declarationProblem(d);
    if (problem) return setNote({ text: problem, error: true });
    setNote(null);
    try {
      const done = await uploadDemo(file, d, setStage);
      setNote(done.duplicate
        ? { text: `That file is already on the site as ${done.upload.name} (${done.upload.visibility}); change what it is declared as on its row in the catalogue below.`, error: false }
        : { text: `${done.upload.name} is uploaded and queued for processing.`, error: false });
      setFile(null);
      setD(NEW_DECLARATION);
      if (input.current) input.current.value = "";
      onStarted();
    } catch (err) {
      setNote({ text: (err as Error).message, error: true });
      onStarted(); // an interrupted upload still has a row, to say so
    } finally {
      setStage(null);
    }
  };

  return (
    <>
      <form className="admin-form upload-form" onSubmit={(e) => void submit(e)}>
        <label className="grow">Demo file
          <input ref={input} type="file" accept=".dem,.zst" disabled={!!stage}
            onChange={(e) => setFile(e.target.files?.[0] ?? null)} />
        </label>
        <label>Kind
          <select value={d.kind} onChange={(e) => set("kind", e.target.value as Declaration["kind"])} required>
            <option value="" disabled>choose</option>
            <option value="pug">pug</option>
            <option value="match">match</option>
          </select>
        </label>
        <label>Played on
          <input type="date" value={d.date} onChange={(e) => set("date", e.target.value)} />
        </label>
        <label>Event
          <input value={d.event} onChange={(e) => set("event", e.target.value)} placeholder="optional" />
        </label>
        <label>Title
          <input value={d.title} onChange={(e) => set("title", e.target.value)} placeholder="optional" />
        </label>
        <label>Visibility
          <select value={d.visibility} onChange={(e) => set("visibility", e.target.value as Declaration["visibility"])}>
            <option value="pros">pros - accounts with the pro-viewer role</option>
            <option value="public">public - every signed-in account</option>
            <option value="link">link - anyone signed in with the name</option>
            <option value="private">private - the owner only</option>
          </select>
        </label>
        {needsOwner && (
          <label>Owner (steamid)
            <input value={d.owner} onChange={(e) => set("owner", e.target.value.trim())} placeholder="76561198…" inputMode="numeric" required />
          </label>
        )}
        <button type="submit" className="upload-btn primary" disabled={!!stage}>{stage ? "Uploading…" : "Upload"}</button>
      </form>
      {file && !stage && <p className="hint">{file.name} · {mb(file.size)}</p>}
      {stage && <Progress stage={stage} />}
      <p className="hint">
        A pro's game belongs to no site account, so it is owned by nobody and seen by whoever the visibility names.
        It lands on the page of every listed pro who played in it. A sample is chosen on the demo's row once it is processed.
      </p>
      <Note note={note} />
    </>
  );
}

function Progress({ stage }: { stage: Stage }) {
  const label = stage.kind === "hashing" ? "Checking the file" : stage.kind === "uploading" ? "Uploading" : "Queuing";
  const fraction = stage.kind === "finishing" ? undefined : stage.fraction;
  return (
    <div className="upload-progress" role="status">
      <span>{label}{fraction !== undefined && ` ${Math.round(fraction * 100)}%`}</span>
      <progress max={1} value={fraction} />
    </div>
  );
}

function UploadRows({ list, online, matches }: { list: AdminUpload[]; online: boolean; matches: boolean }) {
  return (
    <div className="table-wrap">
      <table className="demos">
        <thead>
          <tr><th>Your uploads</th><th>Status</th><th>Declared</th><th>Pros</th><th>Added</th></tr>
        </thead>
        <tbody>
          {list.map((u) => {
            const pros = prosText(u, matches);
            return (
              <tr key={u.id}>
                <td>
                  {u.status === "ready" ? <DemoLink className="demo-label" name={u.name} /> : u.name}
                  <div className="muted small">{u.filename} · {mb(u.size)}</div>
                </td>
                <td><Badge state={u.status} /><div className={`small ${u.status === "failed" ? "bad" : "muted"}`}>{statusText(u, online)}</div></td>
                <td>{[u.visibility, u.kind, u.date].filter(Boolean).join(" · ")}</td>
                <td className={pros?.warn ? "bad" : undefined}>{pros ? pros.text : <span className="muted">—</span>}</td>
                <td title={u.createdAt}>{ago(u.createdAt)}</td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}
