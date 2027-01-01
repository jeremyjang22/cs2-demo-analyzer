/**
 * Who may see which demo.
 *
 * A demo holds ten people's movement for a whole match, so access is declared
 * per demo rather than assumed. The declaration is two fields in the demo's
 * info.json - `owner` (a steamid) and `visibility` - which index-demos copies
 * into index.json, which is the one file the Worker reads to decide. The words
 * are the `demo_visibility` enum in packages/api/schema/schema.sql, so a demo
 * means the same thing whether it was published by hand or, later, uploaded:
 *
 *   public   listed for, and opens for, every signed-in viewer
 *   pros     listed for, and opens for, accounts holding pros.view (the
 *            pro-viewer role) - the pros' games - and for its owner
 *   link     opens for any signed-in viewer holding the name, listed only
 *            for its owner
 *   private  owner only, listed and opened
 *
 * Who holds pros.view comes from access/viewers.json, which catalog writes
 * from the grants (catalog.ViewersKey) and index.ts reads into `Viewer.pros`.
 * It is not asked of the API for the same reason the session is read here:
 * the API sleeps, and a payload should not wait on it.
 *
 * A visitor who is not signed in sees the samples and nothing else: the
 * entries index-demos marks `"sample": true`, which it refuses to write
 * unless they are also public. That is a site policy rather than something a
 * demo declares - the samples are the shop window for everyone else - so it
 * lives in one function, `signedOutMay`, and loosening it later is a change
 * there alone. A sample of a pro's game stays public, so it is in that pro's
 * pages for everyone who can open them as well as in the window.
 *
 * Everything here fails closed. A demo missing from the index is not served,
 * and an entry that declares no visibility is private - a demo published
 * before this existed, or by someone who forgot, stays hidden rather than
 * leaking, and index-demos says so loudly when it writes one.
 */

export type Visibility = "public" | "pros" | "link" | "private";

/** Who is asking, when signed in: their steamid, and whether they hold pros.view. */
export interface Viewer {
  id: string;
  pros?: boolean;
}

/** The fields of an index entry this module reads. */
export interface Access {
  name: string;
  visibility?: string;
  owner?: string;
  sample?: boolean;
}

export function visibilityOf(entry: Access): Visibility {
  const v = entry.visibility;
  return v === "public" || v === "pros" || v === "link" ? v : "private";
}

function isOwner(entry: Access, viewer: Viewer): boolean {
  return entry.owner !== undefined && String(entry.owner) === viewer.id;
}

/** `=== true`: a viewer built without the list is let through nothing. */
function seesPros(viewer: Viewer): boolean {
  return viewer.pros === true;
}

/**
 * The only thing a visitor who is not signed in may see. `=== true` rather
 * than truthiness, and public as well, so a malformed index fails closed.
 */
export function signedOutMay(entry: Access): boolean {
  return entry.sample === true && visibilityOf(entry) === "public";
}

/** May this viewer fetch the demo's files? `entry` undefined: not published. */
export function canOpen(entry: Access | undefined, viewer: Viewer | null): boolean {
  if (!entry) return false;
  if (viewer === null) return signedOutMay(entry);
  switch (visibilityOf(entry)) {
    case "public":
    case "link":
      return true;
    case "pros":
      return seesPros(viewer) || isOwner(entry, viewer);
    default:
      return isOwner(entry, viewer);
  }
}

/** Should the demo appear in this viewer's copy of the index? */
export function isListed(entry: Access, viewer: Viewer | null): boolean {
  if (viewer === null) return signedOutMay(entry);
  switch (visibilityOf(entry)) {
    case "public":
      return true;
    case "pros":
      return seesPros(viewer) || isOwner(entry, viewer);
    default:
      return isOwner(entry, viewer);
  }
}

/** data/index.json as the Worker reads it. */
export interface Index {
  demos: (Access & Record<string, unknown>)[];
  /** The pro catalogue (packages/catalog): passed on, never looked into. */
  pros: unknown[];
}

/**
 * The stored index, parsed. Anything missing or malformed reads as empty -
 * every demo then reads as unpublished, the closed way to fail - and an index
 * from before the pro catalogue went in it has no pros.
 */
export function parseIndex(doc: unknown): Index {
  const parsed = (typeof doc === "object" && doc !== null ? doc : {}) as { demos?: unknown; pros?: unknown };
  return {
    demos: Array.isArray(parsed.demos)
      ? parsed.demos.filter((d): d is Access & Record<string, unknown> =>
        typeof d === "object" && d !== null && typeof (d as Access).name === "string")
      : [],
    pros: Array.isArray(parsed.pros) ? parsed.pros : [],
  };
}

/**
 * The index as one viewer is sent it: only the demos listed for them, and the
 * pro catalogue as it is. Who the pros are is not private - the list was in
 * the site's bundle before it moved to the database, and the Pros tab shows
 * signed out - while their games are what the filter keeps to those who may
 * see them.
 */
export function indexFor(index: Index, viewer: Viewer | null): Index {
  return { demos: index.demos.filter((e) => isListed(e, viewer)), pros: index.pros };
}

/**
 * The accounts access/viewers.json lets see the pros' demos. Anything that is
 * not the expected shape - no file, a bad parse, a non-string id - is nobody,
 * the closed way to be wrong.
 */
export function prosViewers(doc: unknown): Set<string> {
  const list = typeof doc === "object" && doc !== null ? (doc as Record<string, unknown>)["pros.view"] : undefined;
  return new Set(Array.isArray(list) ? list.filter((id): id is string => typeof id === "string" && /^\d{17}$/.test(id)) : []);
}

/**
 * How long a browser may keep a demo's file without asking again.
 *
 * A sample is open to everyone and stays so, so any cache may keep it for an
 * hour. Anything else someone can lose - a pro-viewer role revoked, a demo
 * made private - and with max-age the browser went on showing it from its
 * own copy for the rest of the hour without asking (seen on staging: a
 * revoked account still opened a pros demo). So: `private, no-cache`, the
 * browser asks every time and canOpen runs again; an unchanged file answers
 * 304 from its etag, a round trip rather than the payload. A page already
 * open keeps what it loaded - nothing can take that back.
 */
export function cacheControl(entry: Access | undefined): string {
  return entry && signedOutMay(entry) ? "public, max-age=3600, must-revalidate" : "private, no-cache";
}

/**
 * The demo an R2 key belongs to: "data/nukepug/movement.json" → "nukepug".
 * Null for anything that is not a file inside a demo's folder - the index
 * itself, or a path with no folder - which the caller must treat as its own
 * case rather than as some demo's.
 */
export function demoOfKey(key: string): string | null {
  // Any depth inside the folder: a game's POV clips are
  // data/<demo>/pov/<steamid>/<round>.mp4 (packages/povclips), and everything
  // in the folder is the game's to gate.
  const parts = key.split("/");
  if (parts.length < 3 || parts[0] !== "data") return null;
  // No empty, "." or ".." segment anywhere: they would name a directory, not
  // a file. R2 keys are flat strings, so nothing could escape the folder, but
  // such a key is never one we wrote and is answered as nobody's.
  if (parts.slice(1).some((p) => p === "" || p === "." || p === "..")) return null;
  return parts[1];
}
