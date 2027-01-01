import { useState, type FormEvent } from "react";
import { Badge, DemoLink, Loaded, Note, useAdmin, when, Who } from "./shared";
import { adminSend, type Access, type DemoChange, type DemoRow, type Role, type Scope } from "../api";
import { UploadBox } from "./UploadBox";
import { ago, bytes, count } from "../format";

type Said = { text: string; error: boolean } | null;

/**
 * Every demo in the catalogue, and - for demos.manage - changing what one
 * declares: who may see it, whose it is, what it was. The same change as
 * `demo-catalog set`, with the same rules, and the site's index regenerated
 * so it shows at once. For demos.add, the upload box for the pros' games
 * sits above it.
 */
export function DemosTab({ canEdit, canUpload }: { canEdit: boolean; canUpload: boolean }) {
  const [load, reload] = useAdmin<{ demos: DemoRow[]; canEdit: boolean }>("/demos");
  const [editing, setEditing] = useState<string | null>(null);
  const [note, setNote] = useState<Said>(null);
  const [filter, setFilter] = useState("");

  return (
    <>
    {canUpload && <UploadBox onReady={reload} />}
    <Loaded load={load}>
      {({ demos, canEdit: serverCan }) => {
        const f = filter.trim().toLowerCase();
        const shown = f ? demos.filter((d) => [d.name, d.map, d.title, d.event, d.ownerName, d.uploaderName, d.visibility, d.status]
          .some((v) => v?.toLowerCase().includes(f))) : demos;
        const edit = canEdit && serverCan;
        return (
          <section>
            <div className="list-head">
              <h2 className="home-h2">The catalogue</h2>
              <span className="count">{shown.length === demos.length ? demos.length : `${shown.length} of ${demos.length}`}</span>
            </div>
            <div className="admin-bar">
              <input className="admin-input" placeholder="Filter by name, map, owner, visibility…" value={filter} onChange={(e) => setFilter(e.target.value)} aria-label="Filter demos" />
              {canEdit && !serverCan && <span className="hint">This server cannot regenerate the index, so changes go through <code>demo-catalog set</code>.</span>}
            </div>
            <Note note={note} />
            <div className="table-wrap">
              <table className="demos">
                <thead>
                  <tr>
                    <th>Demo</th><th>Status</th><th>Visibility</th><th>Owner</th><th>Kind</th>
                    <th className="num">Size</th><th className="num">Views, 30 d</th><th>Added</th>{edit && <th />}
                  </tr>
                </thead>
                <tbody>
                  {shown.map((d) => (
                    <DemoRowView key={d.name} d={d} edit={edit} open={editing === d.name}
                      onToggle={() => setEditing(editing === d.name ? null : d.name)}
                      onSaved={(text, error) => {
                        setNote({ text, error });
                        if (!error) {
                          setEditing(null);
                          reload();
                        }
                      }} />
                  ))}
                  {shown.length === 0 && <tr className="empty-row"><td colSpan={9}>No demo matches.</td></tr>}
                </tbody>
              </table>
            </div>
          </section>
        );
      }}
    </Loaded>
    </>
  );
}

function DemoRowView({ d, edit, open, onToggle, onSaved }: {
  d: DemoRow;
  edit: boolean;
  open: boolean;
  onToggle: () => void;
  onSaved: (text: string, error: boolean) => void;
}) {
  return (
    <>
      <tr>
        <td>
          {d.status === "ready" ? <DemoLink className="demo-label" name={d.name} /> : d.name}
          <div className="muted small">{[d.map, d.rounds ? `${d.rounds} rounds` : "", d.title, d.event,
            d.uploaderAdmin && `uploaded by ${d.uploaderAdmin}`].filter(Boolean).join(" · ")}</div>
        </td>
        <td><Badge state={d.status} /></td>
        <td>{d.visibility}{d.sample && <span className="chip">sample</span>}</td>
        <td><Who steamid={d.owner} name={d.ownerName} /></td>
        <td>{d.kind || <span className="muted">—</span>}</td>
        <td className="num">{d.size ? bytes(d.size) : "—"}</td>
        <td className="num">{count(d.views30d)}</td>
        <td title={d.createdAt}>{ago(d.createdAt)}</td>
        {edit && <td className="actions"><button type="button" className="link" aria-expanded={open} onClick={onToggle}>{open ? "Cancel" : "Edit"}</button></td>}
      </tr>
      {open && (
        <tr className="edit-row">
          <td colSpan={9}><DemoForm d={d} onSaved={onSaved} /></td>
        </tr>
      )}
    </>
  );
}

function DemoForm({ d, onSaved }: { d: DemoRow; onSaved: (text: string, error: boolean) => void }) {
  const [v, setV] = useState<Required<DemoChange>>({
    visibility: d.visibility, owner: d.owner ?? "", kind: d.kind ?? "", event: d.event ?? "",
    date: d.date ?? "", title: d.title ?? "", sample: d.sample,
  });
  const [busy, setBusy] = useState(false);
  const set = <K extends keyof DemoChange>(k: K, value: Required<DemoChange>[K]) => setV((old) => ({ ...old, [k]: value }));

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    try {
      const r = await adminSend<{ changed: boolean; warning?: string; publishError?: string }>("PATCH", `/demos/${encodeURIComponent(d.name)}`, v);
      if (r.publishError) onSaved(r.publishError, true);
      else onSaved(r.changed ? `${d.name} saved${r.warning ? ` - note: ${r.warning}` : ""}.` : "Nothing changed.", false);
    } catch (err) {
      onSaved(`${d.name}: ${(err as Error).message}`, true);
    } finally {
      setBusy(false);
    }
  };

  return (
    <form className="admin-form" onSubmit={(e) => void submit(e)}>
      <label>Visibility
        <select value={v.visibility} onChange={(e) => set("visibility", e.target.value)}>
          <option value="private">private - the owner only</option>
          <option value="link">link - anyone signed in with the name</option>
          <option value="pros">pros - accounts with the pro-viewer role</option>
          <option value="public">public - every signed-in account</option>
        </select>
      </label>
      <label>Owner (steamid)
        <input value={v.owner} onChange={(e) => set("owner", e.target.value.trim())} placeholder="76561198…" inputMode="numeric" />
      </label>
      <label>Kind
        <select value={v.kind} onChange={(e) => set("kind", e.target.value)}>
          <option value="">undeclared</option>
          <option value="pug">pug</option>
          <option value="match">match</option>
        </select>
      </label>
      <label>Played on
        <input type="date" value={v.date} onChange={(e) => set("date", e.target.value)} />
      </label>
      <label>Event
        <input value={v.event} onChange={(e) => set("event", e.target.value)} />
      </label>
      <label>Title
        <input value={v.title} onChange={(e) => set("title", e.target.value)} />
      </label>
      <label className="check">
        <input type="checkbox" checked={v.sample} onChange={(e) => set("sample", e.target.checked)} />
        Sample: shown to signed-out visitors (must be public)
      </label>
      <button type="submit" className="upload-btn primary" disabled={busy}>{busy ? "Saving…" : "Save and republish"}</button>
    </form>
  );
}

/**
 * Who may do what: grant and revoke roles, and - for roles.manage - make
 * custom ones. The roles the viewer may grant come from the API, which
 * applies the rule that nobody hands out more than they hold.
 */
export function AccessTab() {
  const [load, reload] = useAdmin<Access>("/access");
  const [note, setNote] = useState<Said>(null);

  const act = async (fn: () => Promise<string>) => {
    try {
      setNote({ text: await fn(), error: false });
      reload();
    } catch (e) {
      setNote({ text: (e as Error).message, error: true });
    }
  };

  return (
    <Loaded load={load}>
      {(a) => {
        const mayGrant = new Set(a.you.grantable);
        const manageRoles = a.you.permissions.includes("roles.manage");
        const adminRoles = a.roles.filter((r) => r.scope === "admin");
        const siteRoles = a.roles.filter((r) => r.scope === "site");
        const revoke = (kind: "admins" | "members", id: string, role: string, who: string) => {
          if (!confirm(`Take ${role} away from ${who}?`)) return;
          void act(async () => {
            const r = await adminSend<{ removed: boolean }>("DELETE", `/${kind}/${encodeURIComponent(id)}/${encodeURIComponent(role)}`);
            return r.removed ? `${who} is no longer ${role}.` : `${who} was not ${role}.`;
          });
        };
        const chips = (kind: "admins" | "members", id: string, who: string, roles: Access["members"][number]["roles"]) => (
          <div className="tags">
            {roles.map((g) => (
              <span key={g.role} className="chip" title={[g.note, `since ${new Date(g.grantedAt).toLocaleDateString()}`, g.grantedBy && `by ${g.grantedBy}`].filter(Boolean).join(" - ")}>
                {g.role}{g.note && <span className="muted"> · {g.note}</span>}
                {mayGrant.has(g.role) && (
                  <button type="button" className="chip-x" aria-label={`Revoke ${g.role} from ${who}`}
                    onClick={() => revoke(kind, id, g.role, who)}>×</button>
                )}
              </span>
            ))}
          </div>
        );
        const roleCards = (roles: Role[]) => (
          <div className="roles">
            {roles.map((r) => (
              <RoleCard key={r.name} role={r} all={a.permissions.filter((p) => p.scope === r.scope)} editable={manageRoles && !r.builtin}
                onSave={(desc, perms) => act(async () => {
                  await adminSend("PUT", `/roles/${r.name}`, { description: desc, permissions: perms });
                  return `${r.name} saved.`;
                })}
                onDelete={() => {
                  if (!confirm(`Delete ${r.name}? ${r.members ? `The ${r.members} holding it lose it.` : ""}`)) return;
                  void act(async () => {
                    await adminSend("DELETE", `/roles/${r.name}`);
                    return `${r.name} deleted.`;
                  });
                }} />
            ))}
          </div>
        );
        const grantable = (roles: Role[]) => roles.filter((r) => mayGrant.has(r.name));
        return (
          <>
            <Note note={note} />

            <section className="admin-group">
              <div className="list-head">
                <h2 className="home-h2">Admin accounts</h2>
                <span className="count">{a.admins.length}</span>
              </div>
              <p className="hint scope-hint">
                Who can use this dashboard: email addresses, signed in through Cloudflare Access. Separate from the
                site's Steam accounts - nobody's site sign-in opens this dashboard.
              </p>
              {grantable(adminRoles).length > 0 && (
                <GrantForm
                  label="Email" placeholder="name@example.com" type="email" defaultRole="observer"
                  roles={grantable(adminRoles)}
                  onGrant={(account, role, noteText) => act(async () => {
                    const r = await adminSend<{ added: boolean }>("POST", "/admins", { account, role, note: noteText });
                    return r.added
                      ? `${account.trim().toLowerCase()} is now ${role}. They also need to pass the dashboard's Cloudflare Access policy.`
                      : `${account.trim().toLowerCase()} was already ${role}; the note is updated.`;
                  })} />
              )}
              <div className="table-wrap">
                <table className="demos">
                  <thead><tr><th>Account</th><th>Roles</th><th>Last seen</th><th>Added</th></tr></thead>
                  <tbody>
                    {a.admins.map((m) => (
                      <tr key={m.email}>
                        <td>
                          <span className="admin-email">{m.email}</span>
                          {m.email === a.you.email && <span className="chip">you</span>}
                          {m.note && <span className="who-id">{m.note}</span>}
                        </td>
                        <td>{chips("admins", m.email, m.email, m.roles)}</td>
                        <td title={when(m.lastSeen)}>{m.lastSeen ? ago(m.lastSeen) : "never"}</td>
                        <td title={when(m.addedAt)}>{ago(m.addedAt)}{m.addedBy ? <span className="who-id">by {m.addedBy}</span> : <span className="who-id">from the command line</span>}</td>
                      </tr>
                    ))}
                    {a.admins.length === 0 && <tr className="empty-row"><td colSpan={4}>No admin accounts.</td></tr>}
                  </tbody>
                </table>
              </div>
            </section>

            <section className="admin-group">
              <div className="list-head">
                <h2 className="home-h2">Site accounts with a role</h2>
                <span className="count">{a.members.length}</span>
              </div>
              <p className="hint scope-hint">
                Steam accounts on the public site, holding site roles such as uploader. Everyone else who signs in
                to the site is on the People tab.
              </p>
              {grantable(siteRoles).length > 0 && (
                <GrantForm
                  label="Steam account" placeholder="steamid, profile link, or custom URL" defaultRole="uploader"
                  roles={grantable(siteRoles)}
                  onGrant={(account, role, noteText) => act(async () => {
                    const r = await adminSend<{ steamid: string; added: boolean }>("POST", "/members", { account, role, note: noteText });
                    return r.added ? `${r.steamid} is now ${role}.` : `${r.steamid} was already ${role}; the note is updated.`;
                  })} />
              )}
              <div className="table-wrap">
                <table className="demos">
                  <thead><tr><th>Steam account</th><th>Roles</th></tr></thead>
                  <tbody>
                    {a.members.map((m) => (
                      <tr key={m.steamid}>
                        <td><Who steamid={m.steamid} name={m.name} /></td>
                        <td>{chips("members", m.steamid, m.name || m.steamid, m.roles)}</td>
                      </tr>
                    ))}
                    {a.members.length === 0 && <tr className="empty-row"><td colSpan={2}>No Steam account holds a role.</td></tr>}
                  </tbody>
                </table>
              </div>
            </section>

            <section className="admin-group">
              <h2 className="home-h2">Admin roles</h2>
              {roleCards(adminRoles)}
              <h2 className="home-h2 roles-gap">Site roles</h2>
              {roleCards(siteRoles)}
              {manageRoles && <NewRole all={a.permissions} onCreate={(name, scope, desc, perms) => act(async () => {
                await adminSend("POST", "/roles", { name, scope, description: desc, permissions: perms });
                return `${name} created. Grant it above.`;
              })} />}
            </section>

            <section className="admin-group">
              <h2 className="home-h2">Permissions</h2>
              <dl className="perms">
                {a.permissions.map((p) => (
                  <div key={p.name}>
                    <dt>
                      <code>{p.name}</code>
                      <span className="chip">{p.scope === "admin" ? "admin" : "site"}</span>
                      {a.you.permissions.includes(p.name) && <span className="chip">you</span>}
                    </dt>
                    <dd>{p.description}</dd>
                  </div>
                ))}
              </dl>
              <p className="hint">
                An admin role holds admin permissions and goes to an email; a site role holds site permissions and goes to a
                Steam account. Nobody can grant an admin role, or give one a permission, that they do not hold themselves; the
                owner role holds every admin permission, including ones added later. The first owner is granted from the
                command line: <code>demo-catalog grant you@example.com owner</code>.
              </p>
            </section>
          </>
        );
      }}
    </Loaded>
  );
}

function GrantForm({ label, placeholder, type = "text", defaultRole, roles, onGrant }: {
  label: string;
  placeholder: string;
  type?: "text" | "email";
  defaultRole: string;
  roles: Role[];
  onGrant: (account: string, role: string, note: string) => Promise<void>;
}) {
  const [account, setAccount] = useState("");
  const [role, setRole] = useState(roles.find((r) => r.name === defaultRole)?.name ?? roles[0]?.name ?? "");
  const [noteText, setNoteText] = useState("");
  const [busy, setBusy] = useState(false);
  return (
    <form className="admin-form inline grant" onSubmit={async (e) => {
      e.preventDefault();
      setBusy(true);
      await onGrant(account, role, noteText);
      setBusy(false);
      setAccount("");
      setNoteText("");
    }}>
      <label className="grow">{label}
        <input required type={type} value={account} onChange={(e) => setAccount(e.target.value)} placeholder={placeholder} />
      </label>
      <label>Role
        <select value={role} onChange={(e) => setRole(e.target.value)}>
          {roles.map((r) => <option key={r.name} value={r.name}>{r.name}</option>)}
        </select>
      </label>
      <label className="grow">Note
        <input value={noteText} onChange={(e) => setNoteText(e.target.value)} placeholder="who this is" maxLength={200} />
      </label>
      <button type="submit" className="upload-btn primary" disabled={busy || !account.trim()}>Grant</button>
    </form>
  );
}

function PermissionPicker({ all, value, onChange }: { all: Access["permissions"]; value: string[]; onChange: (v: string[]) => void }) {
  return (
    <fieldset className="perm-pick">
      <legend className="sr-only">Permissions</legend>
      {all.map((p) => (
        <label key={p.name} className="check" title={p.description}>
          <input type="checkbox" checked={value.includes(p.name)}
            onChange={(e) => onChange(e.target.checked ? [...value, p.name] : value.filter((x) => x !== p.name))} />
          <code>{p.name}</code>
        </label>
      ))}
    </fieldset>
  );
}

function RoleCard({ role, all, editable, onSave, onDelete }: {
  role: Role;
  all: Access["permissions"];
  editable: boolean;
  onSave: (description: string, permissions: string[]) => Promise<void>;
  onDelete: () => void;
}) {
  const [editing, setEditing] = useState(false);
  const [desc, setDesc] = useState(role.description);
  const [perms, setPerms] = useState(role.permissions);
  return (
    <div className="role">
      <div className="role-head">
        <b>{role.name}</b>
        {role.builtin && <span className="chip">built in</span>}
        <span className="muted">{role.members} {role.members === 1 ? "member" : "members"}</span>
        {editable && !editing && (
          <span className="role-actions">
            <button type="button" className="link" onClick={() => setEditing(true)}>Edit</button>
            <button type="button" className="link" onClick={onDelete}>Delete</button>
          </span>
        )}
      </div>
      {editing ? (
        <form className="admin-form" onSubmit={async (e) => {
          e.preventDefault();
          await onSave(desc, perms);
          setEditing(false);
        }}>
          <label className="grow">Description<input value={desc} onChange={(e) => setDesc(e.target.value)} maxLength={300} /></label>
          <PermissionPicker all={all} value={perms} onChange={setPerms} />
          <div className="form-actions">
            <button type="submit" className="upload-btn primary">Save</button>
            <button type="button" className="link" onClick={() => { setEditing(false); setDesc(role.description); setPerms(role.permissions); }}>Cancel</button>
          </div>
        </form>
      ) : (
        <>
          <p className="role-desc">{role.description || <span className="muted">No description.</span>}</p>
          <div className="tags">
            {role.permissions.map((p) => <code key={p} className="chip">{p === "*" ? "every admin permission" : p}</code>)}
            {role.permissions.length === 0 && <span className="muted">no permissions</span>}
          </div>
        </>
      )}
    </div>
  );
}

function NewRole({ all, onCreate }: {
  all: Access["permissions"];
  onCreate: (name: string, scope: Scope, description: string, permissions: string[]) => Promise<void>;
}) {
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [scope, setScope] = useState<Scope>("admin");
  const [desc, setDesc] = useState("");
  const [perms, setPerms] = useState<string[]>([]);
  if (!open) return <button type="button" className="upload-btn" onClick={() => setOpen(true)}>New role</button>;
  return (
    <form className="admin-form role" onSubmit={async (e) => {
      e.preventDefault();
      await onCreate(name, scope, desc, perms);
      setOpen(false);
      setName("");
      setDesc("");
      setPerms([]);
    }}>
      <label>Name<input required value={name} onChange={(e) => setName(e.target.value.toLowerCase())} pattern="[a-z][a-z0-9-]{0,31}" placeholder="curator" /></label>
      <label>For
        <select value={scope} onChange={(e) => { setScope(e.target.value as Scope); setPerms([]); }}>
          <option value="admin">admin accounts</option>
          <option value="site">Steam accounts</option>
        </select>
      </label>
      <label className="grow">Description<input value={desc} onChange={(e) => setDesc(e.target.value)} maxLength={300} /></label>
      <PermissionPicker all={all.filter((p) => p.scope === scope)} value={perms} onChange={setPerms} />
      <div className="form-actions">
        <button type="submit" className="upload-btn primary">Create</button>
        <button type="button" className="link" onClick={() => setOpen(false)}>Cancel</button>
      </div>
    </form>
  );
}
