/**
 * Uploading a pro's game from the dashboard (#21). The file never passes
 * through our servers: it is hashed here, declared to the admin API with
 * what it is and who sees it, PUT straight to R2 with the presigned URL the
 * API answers with, and then confirmed. Cloudflare caps a request through a
 * Worker at 100 MB and demos run to 670 MB.
 *
 * The site has the same flow for its own uploads (packages/web/src/upload.ts);
 * the two apps are built and deployed apart, so this is its own copy.
 */

import { createSHA256 } from "hash-wasm";
import { adminSend, type AdminUpload, type UploadTicket } from "./api";

/** What an upload is doing right now, for its row. */
export type Stage =
  | { kind: "hashing"; fraction: number }
  | { kind: "uploading"; fraction: number }
  | { kind: "finishing" };

/** What an upload is declared as when it starts; "" is undeclared. */
export interface Declaration {
  visibility: "pros" | "public" | "link" | "private";
  owner: string;
  kind: "" | "pug" | "match";
  date: string;
  event: string;
  title: string;
}

export const NEW_DECLARATION: Declaration = { visibility: "pros", owner: "", kind: "", date: "", event: "", title: "" };

/** .dem or .dem.zst, the two things a demo arrives as. */
export function isDemoFile(name: string): boolean {
  return /\.dem(\.zst)?$/i.test(name);
}

/** Why a file cannot be uploaded, or null. Checked before hashing 600 MB for nothing. */
export function fileProblem(file: { name: string; size: number }, maxBytes: number): string | null {
  if (!isDemoFile(file.name)) return `${file.name} is not a demo: choose a .dem or .dem.zst file`;
  if (file.size === 0) return `${file.name} is empty`;
  if (maxBytes > 0 && file.size > maxBytes) return `${file.name} is ${mb(file.size)}; the limit is ${mb(maxBytes)}`;
  return null;
}

/**
 * Why a declaration cannot be sent, or null. The API checks the same and
 * more; this is so the obvious mistakes are said before the file is hashed.
 */
export function declarationProblem(d: Declaration): string | null {
  if (!d.kind) return "Say whether it is a pug or a match: the Pros pages sort by it.";
  if ((d.visibility === "private" || d.visibility === "link") && !/^\d{17}$/.test(d.owner.trim())) {
    return `A ${d.visibility} demo needs an owner's steamid (17 digits), or nobody can open it.`;
  }
  return null;
}

export function mb(bytes: number): string {
  return bytes >= 100 << 20 ? `${Math.round(bytes / 2 ** 20)} MB` : `${(bytes / 2 ** 20).toFixed(1)} MB`;
}

/**
 * A server status as its row says it. Offline is no worker running: the
 * owner's PC is off, and a queued demo waits for it rather than for a slow
 * parse.
 */
export function statusText(u: AdminUpload, online = true): string {
  switch (u.status) {
    case "uploading": return "Not finished - upload the file again";
    case "queued": return online ? "Queued for processing" : "Queued - processing is offline, and starts when it is back";
    case "parsing": return "Processing…";
    case "ready": return "Ready";
    case "failed": return u.error ? `Failed: ${u.error}` : "Failed";
  }
}

/**
 * Whose pages a processed upload landed on, as its row says it, by the pros'
 * slugs in the catalogue. A game with no listed pro in it is on nobody's
 * page, which is worth a warning: it was most likely uploaded for a pro who
 * is not in the catalogue yet - the Pros tab adds them, and the game joins
 * their page then. Null while there is nothing to say: not processed yet.
 */
export function prosText(u: AdminUpload): { text: string; warn: boolean } | null {
  if (u.status !== "ready") return null;
  const pros = u.pros ?? [];
  if (pros.length === 0) return { text: "No listed pro played in it, so it is on no pro's page. Add them on the Pros tab and it joins theirs.", warn: true };
  return { text: `On the page of ${pros.join(", ")}.`, warn: false };
}

/** Whether anything in the list is still changing on the server. */
export function inProgress(list: AdminUpload[]): boolean {
  return list.some((u) => u.status === "queued" || u.status === "parsing");
}

/**
 * Read in slices this size. Hashing a whole demo in one call would need the
 * file in memory at once, and WebCrypto has no streaming digest.
 */
const SLICE = 8 << 20;

async function sha256(file: Blob, onProgress: (fraction: number) => void): Promise<string> {
  const h = await createSHA256();
  h.init();
  for (let at = 0; at < file.size; at += SLICE) {
    h.update(new Uint8Array(await file.slice(at, at + SLICE).arrayBuffer()));
    onProgress(Math.min(1, (at + SLICE) / file.size));
  }
  return h.digest("hex");
}

/**
 * PUT a file to a presigned URL. XMLHttpRequest rather than fetch, because
 * fetch still reports no upload progress, and a 600 MB transfer without a
 * progress bar looks hung.
 */
function putFile(url: string, file: Blob, onProgress: (fraction: number) => void): Promise<void> {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    xhr.open("PUT", url);
    xhr.upload.onprogress = (e) => e.lengthComputable && onProgress(e.loaded / e.total);
    xhr.onload = () => (xhr.status >= 200 && xhr.status < 300
      ? resolve()
      : reject(new Error(`storage refused the file (HTTP ${xhr.status})`)));
    xhr.onerror = () => reject(new Error("the upload was interrupted, or storage refused this page (its CORS rules); check the connection and try again"));
    xhr.send(file);
  });
}

/** The upload as the server now has it, and whether it was already there. */
export interface Done {
  upload: AdminUpload;
  duplicate: boolean;
}

/** The whole thing, start to queued. Each step reports through onStage. */
export async function uploadDemo(file: File, d: Declaration, onStage: (s: Stage) => void): Promise<Done> {
  onStage({ kind: "hashing", fraction: 0 });
  const hash = await sha256(file, (fraction) => onStage({ kind: "hashing", fraction }));

  const ticket = await adminSend<UploadTicket>("POST", "/uploads", {
    filename: file.name, size: file.size, sha256: hash,
    visibility: d.visibility, owner: d.owner.trim(), kind: d.kind,
    date: d.date, event: d.event.trim(), title: d.title.trim(),
  });
  if (ticket.duplicate || !ticket.url) return { upload: ticket.upload, duplicate: true };

  onStage({ kind: "uploading", fraction: 0 });
  await putFile(ticket.url, file, (fraction) => onStage({ kind: "uploading", fraction }));

  onStage({ kind: "finishing" });
  const done = await adminSend<AdminUpload>("POST", `/uploads/${encodeURIComponent(ticket.upload.id)}/complete`);
  return { upload: done, duplicate: false };
}
