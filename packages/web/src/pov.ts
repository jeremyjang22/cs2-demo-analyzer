/**
 * The recorded POV clips of a pro's rounds, and the radar drawn over them.
 *
 * A game's clips.json (packages/povclips) says which of its rounds have a clip
 * and the ticks each spans; the game's rounds.json says where each round's
 * freeze end is, which every time on the page counts from. Video time 0 is
 * the clip's start tick (CS Demo Manager's files run exactly their tick span),
 * so a moment in the round is a moment in the video, both ways.
 *
 * The radar over the video is drawn from the game's movement.json - the same
 * tracks the 2D viewer plays - not from anything the clip carries.
 */

import { deadAt, flagAt, posAt, yawAt } from "./track";
import type { Payload } from "./types";

export const CLIPS_VERSION = 1;

export interface ClipList {
  version: number;
  demo: string;
  tick_rate: number;
  clips: { steamid: string; round: number; file: string; start_tick: number; end_tick: number; bytes: number }[];
}

/** A round's clip, as the page plays it. */
export interface Clip {
  url: string;
  /** Where video time 0 is, in seconds after freeze end (negative when it starts in freeze time). */
  start: number;
  /** Its length in seconds. */
  dur: number;
}

/** A game's clips.json, or null when it has none (or it is not this viewer's to see). */
export async function loadClips(demo: string): Promise<ClipList | null> {
  const res = await fetch(`data/${encodeURIComponent(demo)}/clips.json`);
  if (res.status === 404 || res.status === 403) return null;
  if (!res.ok) throw new Error(`clips of ${demo}: HTTP ${res.status}`);
  if (!(res.headers.get("content-type") ?? "").includes("json")) return null; // the dev server's app page
  const doc = (await res.json()) as Partial<ClipList>;
  if (!doc || !Array.isArray(doc.clips) || typeof doc.version !== "number" || doc.version > CLIPS_VERSION) return null;
  return doc as ClipList;
}

/**
 * The clip of each of a game's rounds for the players given, by
 * "<steamid>/<round>": placed in the round by its freeze-end tick. A round
 * whose freeze end is not known (a rounds.json exported before it carried
 * one) has no clip, since there is no saying where in it the video starts.
 */
export function clipsByRound(
  list: ClipList,
  demo: string,
  freezeEnds: Map<number, number>,
): Map<string, Clip> {
  const out = new Map<string, Clip>();
  const rate = list.tick_rate;
  if (!(rate > 0)) return out;
  for (const c of list.clips) {
    const fe = freezeEnds.get(c.round);
    if (fe === undefined) continue;
    out.set(`${c.steamid}/${c.round}`, {
      url: `data/${encodeURIComponent(demo)}/${c.file.split("/").map(encodeURIComponent).join("/")}`,
      start: (c.start_tick - fe) / rate,
      dur: (c.end_tick - c.start_tick) / rate,
    });
  }
  return out;
}

/** Seconds after freeze end at a moment of the video. */
export function roundTime(clip: Clip, videoTime: number): number {
  return clip.start + videoTime;
}

/** The moment of the video showing a moment of the round, kept inside the clip. */
export function videoTime(clip: Clip, roundSec: number): number {
  return Math.min(Math.max(0, roundSec - clip.start), Math.max(0, clip.dur - 0.05));
}

/** The next playable index from i in a direction, or -1. */
export function step<T extends { clip?: Clip | null }>(list: T[], i: number, dir: 1 | -1): number {
  for (let j = i + dir; j >= 0 && j < list.length; j += dir) if (list[j].clip) return j;
  return -1;
}

// ---- the radar over the video ----

export interface Dot {
  id: string;
  name: string;
  side: "T" | "CT";
  self: boolean;
  alive: boolean;
  x: number;
  y: number;
  yaw: number;
  /** Floor: an index into the payload's sections. */
  f: number;
}

export interface Cloud {
  kind: "smoke" | "molotov" | "incendiary";
  side: "T" | "CT";
  x: number;
  y: number;
  /** World units. */
  r: number;
}

/** A smoke's radius when it is not measured: CS2's is about 144 units. */
const SMOKE_R = 144;

/**
 * Everyone in a round at a moment - world positions, who is alive, where each
 * is looking - and the smokes and fires up then. `round` is the round's
 * number in the payload's one demo. Enemies left out when `enemies` is false.
 */
export function radarAt(p: Payload, round: number, sec: number, self: readonly string[], enemies: boolean): { dots: Dot[]; clouds: Cloud[] } {
  const key = `0:${round}`;
  const hz = p.sample_hz;
  const mine = new Set(self);
  let selfSide: number | null = null;
  const rows: { id: string; name: string; t: NonNullable<Payload["players"][number]["rounds"][number]> }[] = [];
  for (const pl of p.players) {
    const t = pl.rounds.find((r) => r.k === key);
    if (!t) continue;
    rows.push({ id: pl.id, name: pl.name, t });
    if (mine.has(pl.id)) selfSide = t.s;
  }
  const dots: Dot[] = [];
  for (const { id, name, t } of rows) {
    if (!enemies && selfSide !== null && t.s !== selfSide) continue;
    const [x, y] = posAt(t, sec, hz);
    dots.push({
      id, name, side: t.s === 2 ? "T" : "CT", self: mine.has(id), alive: !deadAt(t, sec, hz),
      x, y, yaw: yawAt(t, sec, hz), f: Number(flagAt(t.lvl, sec, hz)),
    });
  }
  // theirs last, so it is drawn over everyone
  dots.sort((a, b) => Number(a.self) - Number(b.self));
  const clouds: Cloud[] = [];
  for (const u of p.util[key] ?? []) {
    if ((u.kind !== "smoke" && u.kind !== "molotov" && u.kind !== "incendiary") || sec < u.t || sec > u.t1) continue;
    clouds.push({ kind: u.kind, side: u.team === 2 ? "T" : "CT", x: u.x, y: u.y, r: u.r ?? (u.kind === "smoke" ? SMOKE_R : 110) });
  }
  return { dots, clouds };
}

// ---- the keys over the video (packages/keys) ----

export const KEYS_VERSION = 1;

/** The keys, in the order the overlay lays them out. */
export const KEY_NAMES = ["w", "a", "s", "d", "walk", "crouch", "jump", "left", "right"] as const;
export type KeyName = (typeof KEY_NAMES)[number];

export interface KeyInstance {
  r: number;
  id: string;
  /** "recorded": the demo's own record of the keys. "inferred": worked out from movement. */
  source: "recorded" | "inferred";
  /** Each key's [down, up] spans, seconds from freeze end. "air" marks inferred time the movement says nothing. */
  spans: Partial<Record<KeyName | "air", [number, number][]>>;
}

export interface KeysFile {
  version: number;
  demo: string;
  tick_rate: number;
  keys: KeyInstance[];
}

/** A game's keys.json, or null when it has none (exported before keys existed). */
export async function loadKeys(demo: string): Promise<KeysFile | null> {
  const res = await fetch(`data/${encodeURIComponent(demo)}/keys.json`);
  if (res.status === 404 || res.status === 403) return null;
  if (!res.ok) throw new Error(`keys of ${demo}: HTTP ${res.status}`);
  if (!(res.headers.get("content-type") ?? "").includes("json")) return null; // the dev server's app page
  const doc = (await res.json()) as Partial<KeysFile>;
  if (!doc || !Array.isArray(doc.keys) || typeof doc.version !== "number" || doc.version > KEYS_VERSION) return null;
  return doc as KeysFile;
}

/** One of their accounts' keys in a round, or null. */
export function keysOf(file: KeysFile, ids: readonly string[], round: number): KeyInstance | null {
  return file.keys.find((k) => k.r === round && ids.includes(k.id)) ?? null;
}

/** Whether a moment falls in one of a key's spans (sorted, apart). Binary search: this runs every frame. */
function inSpans(spans: [number, number][] | undefined, sec: number): boolean {
  if (!spans) return false;
  let lo = 0, hi = spans.length - 1;
  while (lo <= hi) {
    const mid = (lo + hi) >> 1;
    const [a, b] = spans[mid];
    if (sec < a) hi = mid - 1;
    else if (sec >= b) lo = mid + 1;
    else return true;
  }
  return false;
}

/** The keys down at a moment, and whether W/A/S/D are unknown then (inferred keys, in the air). */
export function keysAt(k: KeyInstance, sec: number): { down: Set<KeyName>; unknown: boolean } {
  const down = new Set<KeyName>();
  for (const n of KEY_NAMES) if (inSpans(k.spans[n], sec)) down.add(n);
  return { down, unknown: k.source === "inferred" && inSpans(k.spans.air, sec) };
}
