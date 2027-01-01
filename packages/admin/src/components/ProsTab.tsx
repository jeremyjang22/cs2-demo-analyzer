import { useContext, useState, type FormEvent } from "react";
import { Loaded, MeContext, Note, useAdmin } from "./shared";
import { adminSend, type ProChange, type ProRow } from "../api";
import { count, profileHref } from "../format";
import { draftProblem, NEW_PRO, parseAccounts, proPageHref, slugFrom, type ProDraft } from "../pros";

type Said = { text: string; error: boolean } | null;
type Saved = { changed: boolean; publishError?: string };

/**
 * The pros the site has a section for, and - for pros.manage - adding,
 * changing and removing them. A pro is a name and every Steam account they
 * play on; which games are theirs is worked out from the rosters, so a new
 * pro's page fills with every catalogued game they were already in, and
 * each account's count shows one typed wrong. Every change regenerates the
 * site's index, which carries the list: no deploy.
 */
export function ProsTab({ canEdit }: { canEdit: boolean }) {
  const [load, reload] = useAdmin<{ pros: ProRow[]; canEdit: boolean }>("/pros");
  const [editing, setEditing] = useState<string | null>(null);
  const [note, setNote] = useState<Said>(null);
  const me = useContext(MeContext);

  const saved = (what: string, r: Saved) => {
    if (r.publishError) setNote({ text: r.publishError, error: true });
    else setNote({ text: r.changed ? `${what}, and the site's list regenerated.` : "Nothing changed.", error: false });
    setEditing(null);
    reload();
  };

  return (
    <Loaded load={load}>
      {({ pros, canEdit: serverCan }) => {
        const edit = canEdit && serverCan;
        return (
          <section>
            {edit && (
              <section className="admin-group">
                <h2 className="home-h2">Add a pro</h2>
                <ProForm
                  onSubmit={async (d) => {
                    const r = await adminSend<Saved>("POST", "/pros", change(d, true));
                    saved(`${d.name} added`, r);
                  }} />
              </section>
            )}
            {canEdit && !serverCan && <p className="hint">This server cannot regenerate the site's index (it needs the bucket keys), so the pros cannot be changed here.</p>}

            <div className="list-head">
              <h2 className="home-h2">The pros</h2>
              <span className="count">{pros.length}</span>
            </div>
            <Note note={note} />
            <div className="table-wrap">
              <table className="demos pros">
                <thead>
                  <tr><th>Pro</th><th>Steam accounts</th><th className="num">Games</th>{edit && <th />}</tr>
                </thead>
                <tbody>
                  {pros.map((p) => {
                    const page = me && proPageHref(me.site, p.slug);
                    const open = editing === p.slug;
                    return (
                      <ProRowView key={p.slug} p={p} page={page} edit={edit} open={open}
                        onToggle={() => setEditing(open ? null : p.slug)}
                        onSave={async (d) => saved(`${d.name} saved`, await adminSend<Saved>("PUT", `/pros/${encodeURIComponent(p.slug)}`, change(d, false)))}
                        onRemove={async () => {
                          if (!confirm(`Take ${p.name} off the Pros page? Their games stay in the catalogue, and on any other pro's page they are in.`)) return;
                          try {
                            saved(`${p.name} removed`, await adminSend<Saved>("DELETE", `/pros/${encodeURIComponent(p.slug)}`, {}));
                          } catch (e) {
                            setNote({ text: `${p.name}: ${(e as Error).message}`, error: true });
                          }
                        }} />
                    );
                  })}
                  {pros.length === 0 && <tr className="empty-row"><td colSpan={4}>No pros yet.</td></tr>}
                </tbody>
              </table>
            </div>
            <p className="hint">
              A pro's page lists every catalogued game any of their accounts played in, worked out from each
              game's roster - so adding a pro, or an alternate account, puts the games they were already in on
              their page straight away. An account with no games has most likely been typed wrong. Games counts
              leave merged payloads out, as the page does. Who may open the games is each game's visibility,
              not this list.
            </p>
          </section>
        );
      }}
    </Loaded>
  );
}

/** What the API takes: the slug only when adding, since it never changes. */
function change(d: ProDraft, withSlug: boolean): ProChange {
  return {
    ...(withSlug ? { slug: d.slug } : {}),
    name: d.name.trim(),
    team: d.team.trim(),
    steamids: parseAccounts(d.accounts).ids,
  };
}

function ProRowView({ p, page, edit, open, onToggle, onSave, onRemove }: {
  p: ProRow;
  page: string | null;
  edit: boolean;
  open: boolean;
  onToggle: () => void;
  onSave: (d: ProDraft) => Promise<void>;
  onRemove: () => Promise<void>;
}) {
  return (
    <>
      <tr>
        <td>
          {page ? <a className="demo-label" href={page} target="_blank" rel="noreferrer">{p.name}</a> : p.name}
          <div className="muted small">{[p.slug, p.team].filter(Boolean).join(" · ")}</div>
        </td>
        <td>
          <ul className="accounts">
            {p.steamids.map((id) => {
              const n = p.accounts[id] ?? 0;
              return (
                <li key={id}>
                  <a href={profileHref(id)} target="_blank" rel="noreferrer noopener" className="account-id">{id}</a>
                  {" "}
                  <span className={n ? "muted small" : "bad small"}>{n ? `${count(n)} game${n === 1 ? "" : "s"}` : "no games - check the id"}</span>
                </li>
              );
            })}
          </ul>
        </td>
        <td className="num">{count(p.games)}</td>
        {edit && (
          <td className="actions">
            <button type="button" className="link" aria-expanded={open} onClick={onToggle}>{open ? "Cancel" : "Edit"}</button>
            {!open && <button type="button" className="link" onClick={() => void onRemove()}>Remove</button>}
          </td>
        )}
      </tr>
      {open && (
        <tr className="edit-row">
          <td colSpan={4}>
            <ProForm existing={p} onSubmit={onSave} />
          </td>
        </tr>
      )}
    </>
  );
}

/**
 * Adding a pro, or changing one. The slug follows the name until it is
 * typed over, and is fixed once the pro exists: it is in links to their page
 * and in every index entry.
 */
function ProForm({ existing, onSubmit }: { existing?: ProRow; onSubmit: (d: ProDraft) => Promise<void> }) {
  const [d, setD] = useState<ProDraft>(existing
    ? { slug: existing.slug, name: existing.name, team: existing.team ?? "", accounts: existing.steamids.join("\n") }
    : NEW_PRO);
  const [slugTyped, setSlugTyped] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const problem = draftProblem(d);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (problem) {
      setError(problem);
      return;
    }
    setBusy(true);
    setError(null);
    try {
      await onSubmit(d);
      if (!existing) {
        setD(NEW_PRO);
        setSlugTyped(false);
      }
    } catch (err) {
      setError((err as Error).message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <form className="admin-form pro-form" onSubmit={(e) => void submit(e)}>
      <label className="grow">Name
        <input value={d.name} placeholder="m0NESY" onChange={(e) => {
          const name = e.target.value;
          setD((old) => ({ ...old, name, slug: existing || slugTyped ? old.slug : slugFrom(name) }));
        }} />
      </label>
      <label>Slug {existing && <span className="muted">(fixed)</span>}
        <input value={d.slug} placeholder="m0nesy" disabled={!!existing} onChange={(e) => {
          setSlugTyped(true);
          setD((old) => ({ ...old, slug: e.target.value.trim().toLowerCase() }));
        }} />
      </label>
      <label className="grow">Team
        <input value={d.team} placeholder="optional" onChange={(e) => setD((old) => ({ ...old, team: e.target.value }))} />
      </label>
      <label className="accounts-field">Steam accounts <span className="muted">every one they play on, one per line</span>
        <textarea rows={3} value={d.accounts} placeholder={"76561198…\nhttps://steamcommunity.com/profiles/76561198…"}
          onChange={(e) => setD((old) => ({ ...old, accounts: e.target.value }))} />
      </label>
      <div className="form-actions">
        <button type="submit" className="upload-btn primary" disabled={busy}>
          {busy ? "Saving…" : existing ? "Save and republish" : "Add and republish"}
        </button>
      </div>
      {error && <p className="admin-error" role="alert">{error}</p>}
    </form>
  );
}
