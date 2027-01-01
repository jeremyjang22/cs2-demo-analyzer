/**
 * A pro's rounds: every round they played, from each game's rounds.json
 * (packages/rounds), combined in the browser.
 *
 * Each game is its own file, written when it was exported and knowing
 * nothing of the others. What only makes sense across games is worked out
 * here: which spawn point a round started on (a point is only recognisable
 * as one across many rounds), and the view that fits every route on a map.
 *
 * Positions are turned into radar pixels once, on load, with the same
 * transform the viewer draws with (radar.ts). Everything below works in
 * pixels of the map's default radar image.
 */

import { clipsByRound, type Clip, type ClipList } from "./pov";
import { makeProjector } from "./radar";
import type { RadarMeta } from "./types";

// ---- the file ----

export interface RoundsFile {
  version: number;
  demo: string;
  map: string;
  radar: RadarMeta;
  sections: string[];
  tick_rate: number;
  hz: number;
  players: { id: string; name: string }[];
  /** freeze_end is absent from files exported before clips needed it. */
  rounds: { n: number; winner: string; freeze_end?: number; plant?: { t: number; site: string } }[];
  instances: Instance[];
}

export interface Instance {
  r: number;
  id: string;
  side: string;
  won: boolean;
  buy: string;
  vs: string;
  equip: number;
  spawn?: [number, number];
  kills: {
    t: number; victim: string; weapon: string; hs: boolean;
    pos: boolean; x: number; y: number; l: number; vx: number; vy: number; vl: number;
  }[];
  openingKill: boolean;
  openingDeath: boolean;
  death: { t: number; by: string; weapon: string; pos: boolean; x: number; y: number; l: number } | null;
  saved: boolean;
  from?: number;
  x: number[];
  y: number[];
  lvl: string;
}

/** The newest rounds.json this page reads. */
export const ROUNDS_VERSION = 1;

/** A rounds.json, or an error naming what is wrong with it. */
export function parseRounds(doc: unknown): RoundsFile {
  const f = doc as Partial<RoundsFile> | null;
  if (!f || typeof f !== "object" || !Array.isArray(f.instances) || !f.radar || !f.map) {
    throw new Error("not a rounds.json");
  }
  if (typeof f.version !== "number" || f.version > ROUNDS_VERSION) {
    throw new Error(`rounds.json version ${f.version} is newer than this page (${ROUNDS_VERSION}): reload`);
  }
  return f as RoundsFile;
}

/**
 * One game's rounds, or null when it has none published: a game exported
 * before rounds.json existed, until it is exported again. The Worker answers
 * a file it will not serve exactly like a missing one, so null is also "not
 * yours to see".
 */
export async function loadRounds(demo: string): Promise<RoundsFile | null> {
  const res = await fetch(`data/${encodeURIComponent(demo)}/rounds.json`);
  if (res.status === 404 || res.status === 403) return null;
  if (!res.ok) throw new Error(`rounds of ${demo}: HTTP ${res.status}`);
  // The dev server answers a missing file with the app itself.
  if (!(res.headers.get("content-type") ?? "").includes("json")) return null;
  return parseRounds(await res.json());
}

// ---- rows: one per round of the pro's ----

export type Side = "T" | "CT";

export interface Pt {
  x: number;
  y: number;
  /** Floor: an index into the map's sections; 0 on a one-floor map. */
  f: number;
}

export interface KillMark {
  t: number;
  from: Pt;
  to: Pt;
  weapon: string;
}

/** A round they played, as the page shows it. */
export interface Row {
  /** "<demo>/<round>": unique across every game. */
  key: string;
  demo: string;
  map: string;
  round: number;
  side: Side;
  /** The spawn point's name, "T3"; "" when they had no position at freeze end. */
  spawn: string;
  buy: string;
  vs: string;
  equip: number;
  kills: number;
  headshots: number;
  weapons: string[];
  /** The weapon class of each kill, once each. */
  classes: string[];
  openingKill: boolean;
  openingDeath: boolean;
  died: boolean;
  deathT: number;
  killedBy: string;
  deathWeapon: string;
  saved: boolean;
  won: boolean;
  /** Where they went: a point every 1/hz seconds from `from`/hz after freeze end. */
  hz: number;
  from: number;
  path: Pt[];
  killMarks: KillMark[];
  /** Where they died; null when they did not, or it is not known. */
  deathAt: Pt | null;
  /** Their recorded POV of the round; null when there is none. */
  clip: Clip | null;
}

/** A spawn point on one map: where it is, and its name. */
export interface SpawnPoint {
  name: string;
  side: Side;
  x: number;
  y: number;
}

/** One map's share: its radar, its spawn points and the pro's rounds on it. */
export interface MapRounds {
  map: string;
  radar: RadarMeta;
  sections: string[];
  spawns: SpawnPoint[];
  rows: Row[];
}

/** Joins spawn positions into one point: points sit hundreds of units apart, one point's position varies by a unit or two. */
export const SPAWN_RADIUS = 48;

/**
 * Names each spawn point on a map, per side, from every instance given (every
 * player's, so the names cover every point and agree between players): the
 * points are found by joining positions within SPAWN_RADIUS, then numbered in
 * reading order on the radar - north to south, then west to east - so the same
 * point gets the same name in every game. Returns the name of each instance's
 * point, by its index, and the points. World coordinates in, world out.
 */
export function nameSpawns(spawns: { side: string; x: number; y: number }[]): { names: string[]; points: SpawnPoint[] } {
  const names = spawns.map(() => "");
  const points: SpawnPoint[] = [];
  for (const side of ["T", "CT"] as const) {
    const groups: { x: number; y: number; n: number; members: number[] }[] = [];
    spawns.forEach((s, i) => {
      if (s.side !== side) return;
      let g = groups.find((c) => Math.hypot(c.x / c.n - s.x, c.y / c.n - s.y) <= SPAWN_RADIUS);
      if (!g) groups.push((g = { x: 0, y: 0, n: 0, members: [] }));
      g.x += s.x; g.y += s.y; g.n++;
      g.members.push(i);
    });
    // World north is +y. Quantised, so two points level with each other read
    // left to right rather than by a unit's difference.
    groups.sort((a, b) => Math.round(b.y / b.n / 64) - Math.round(a.y / a.n / 64) || a.x / a.n - b.x / b.n);
    groups.forEach((g, n) => {
      const name = `${side}${n + 1}`;
      for (const i of g.members) names[i] = name;
      points.push({ name, side, x: g.x / g.n, y: g.y / g.n });
    });
  }
  return { names, points };
}

const WEAPON_CLASS: Record<string, string> = {};
for (const [cls, list] of Object.entries({
  rifle: ["AK-47", "M4A1", "M4A4", "Galil AR", "FAMAS", "AUG", "SG 553"],
  awp: ["AWP"],
  sniper: ["SSG 08", "SCAR-20", "G3SG1"],
  pistol: ["Glock-18", "USP-S", "P2000", "P250", "Desert Eagle", "Five-SeveN", "Tec-9", "CZ75 Auto", "Dual Berettas", "R8 Revolver"],
  smg: ["MAC-10", "MP9", "MP7", "MP5-SD", "UMP-45", "P90", "PP-Bizon"],
  heavy: ["Nova", "XM1014", "MAG-7", "Sawed-Off", "M249", "Negev"],
  grenade: ["HE Grenade", "Molotov", "Incendiary Grenade", "Flashbang", "Smoke Grenade", "Decoy Grenade"],
  melee: ["Knife", "Zeus x27"],
})) for (const w of list) WEAPON_CLASS[w] = cls;

/** A weapon as the kill feed spells it, grouped. */
export function weaponClass(weapon: string): string {
  return WEAPON_CLASS[weapon] ?? "other";
}

/**
 * The pro's rounds across the games given, a MapRounds per map they played,
 * the map with most rounds first. `ids` is every account of theirs: a pro
 * pugs on alternates, and whichever is in a game is them.
 */
export function proRounds(files: RoundsFile[], ids: readonly string[], clips: ReadonlyMap<string, ClipList> = new Map()): MapRounds[] {
  const mine = new Set(ids);
  const byMap = new Map<string, RoundsFile[]>();
  for (const f of files) {
    const list = byMap.get(f.map);
    if (list) list.push(f); else byMap.set(f.map, [f]);
  }
  const out: MapRounds[] = [];
  for (const [map, games] of byMap) {
    const radar = games[0].radar;
    const sections = games.reduce((a, g) => (g.sections.length > a.length ? g.sections : a), games[0].sections);
    const px = makeProjector(radar, radar.size);
    const pt = (x: number, y: number, f: number): Pt => ({ x: px.x(x), y: px.y(y), f });

    const all: { g: RoundsFile; in: Instance }[] = [];
    for (const g of games) for (const inst of g.instances) if (inst.spawn) all.push({ g, in: inst });
    const named = nameSpawns(all.map(({ in: i }) => ({ side: i.side, x: i.spawn![0], y: i.spawn![1] })));
    const spawnOf = new Map<Instance, string>();
    all.forEach(({ in: i }, j) => spawnOf.set(i, named.names[j]));

    const rows: Row[] = [];
    for (const g of games) {
      const names = new Map(g.players.map((p) => [p.id, p.name]));
      const list = clips.get(g.demo);
      const freezeEnds = new Map<number, number>();
      for (const r of g.rounds) if (r.freeze_end !== undefined) freezeEnds.set(r.n, r.freeze_end);
      const clipOf = list ? clipsByRound(list, g.demo, freezeEnds) : new Map<string, Clip>();
      for (const i of g.instances) {
        if (!mine.has(i.id) || (i.side !== "T" && i.side !== "CT")) continue;
        const path = i.x.map((x, k) => pt(x, i.y[k], Number(i.lvl[k] ?? 0)));
        const classes: string[] = [];
        for (const k of i.kills) {
          const c = weaponClass(k.weapon);
          if (!classes.includes(c)) classes.push(c);
        }
        const d = i.death;
        rows.push({
          key: `${g.demo}/${i.r}`, demo: g.demo, map, round: i.r, side: i.side,
          spawn: spawnOf.get(i) ?? "",
          buy: i.buy, vs: i.vs, equip: i.equip,
          kills: i.kills.length, headshots: i.kills.filter((k) => k.hs).length,
          weapons: i.kills.map((k) => k.weapon), classes,
          openingKill: i.openingKill, openingDeath: i.openingDeath,
          died: d !== null, deathT: d?.t ?? 0,
          killedBy: d?.by ? names.get(d.by) ?? "" : "", deathWeapon: d?.weapon ?? "",
          saved: i.saved, won: i.won,
          hz: g.hz, from: i.from ?? 0, path,
          killMarks: i.kills.filter((k) => k.pos).map((k) => ({
            t: k.t, from: pt(k.x, k.y, k.l), to: pt(k.vx, k.vy, k.vl), weapon: k.weapon,
          })),
          deathAt: !d ? null : d.pos ? pt(d.x, d.y, d.l) : path.length ? path[path.length - 1] : null,
          clip: clipOf.get(`${i.id}/${i.r}`) ?? null,
        });
      }
    }
    if (rows.length === 0) continue;
    rows.sort((a, b) => a.demo.localeCompare(b.demo) || a.round - b.round);
    const spawns = named.points.map((s) => ({ ...s, x: px.x(s.x), y: px.y(s.y) }));
    out.push({ map, radar, sections, spawns, rows });
  }
  return out.sort((a, b) => b.rows.length - a.rows.length || a.map.localeCompare(b.map));
}

// ---- filters ----

export type GroupKey = "side" | "buy" | "vs" | "what" | "weapon" | "spawn" | "demo";

export interface Group {
  key: GroupKey;
  label: string;
  values: string[];
  test: (r: Row, v: string) => boolean;
  /**
   * Every value ticked must hold, rather than any: "opening kill" and "won"
   * together mean both. Only the Round group reads that way.
   */
  all?: boolean;
}

export type Filters = Partial<Record<GroupKey, string[]>>;

const BUYS = ["pistol", "eco", "force", "full"];
export const WHAT = ["opening kill", "opening death", "multikill", "no kill", "survived", "save", "won", "lost"] as const;

function what(r: Row, v: string): boolean {
  switch (v) {
    case "opening kill": return r.openingKill;
    case "opening death": return r.openingDeath;
    case "multikill": return r.kills >= 2;
    case "no kill": return r.kills === 0;
    case "survived": return !r.died;
    case "save": return r.saved;
    case "won": return r.won;
    case "lost": return !r.won;
  }
  return false;
}

/** The filter groups for one map: its spawn points and its games. */
export function groupsFor(m: MapRounds): Group[] {
  return [
    { key: "side", label: "Side", values: ["T", "CT"], test: (r, v) => r.side === v },
    { key: "buy", label: "Buy", values: BUYS, test: (r, v) => r.buy === v },
    { key: "vs", label: "Against", values: BUYS, test: (r, v) => r.vs === v },
    { key: "what", label: "Round", values: [...WHAT], test: what, all: true },
    {
      key: "weapon", label: "Kill with", values: ["rifle", "awp", "pistol", "smg", "heavy", "sniper", "grenade"],
      test: (r, v) => r.classes.includes(v),
    },
    { key: "spawn", label: "Spawn", values: m.spawns.map((s) => s.name), test: (r, v) => r.spawn === v },
    { key: "demo", label: "Game", values: [...new Set(m.rows.map((r) => r.demo))], test: (r, v) => r.demo === v },
  ];
}

/**
 * Whether a round passes the filters: within a group the values ticked are
 * alternatives, across groups all must hold. `skip` leaves one group out -
 * what a dropdown's counts are of.
 */
export function passes(r: Row, groups: Group[], f: Filters, skip?: GroupKey): boolean {
  for (const g of groups) {
    const vals = f[g.key];
    if (g.key === skip || !vals || vals.length === 0) continue;
    if (g.all ? !vals.every((v) => g.test(r, v)) : !vals.some((v) => g.test(r, v))) return false;
  }
  return true;
}

/**
 * How many rounds each of a group's values would leave, with the other
 * filters as they are: so an empty choice is visible before it is made. The
 * Round group's values combine with AND, so its counts are of the rounds
 * left now.
 */
export function optionCounts(rows: Row[], groups: Group[], f: Filters, g: Group): number[] {
  const base = rows.filter((r) => passes(r, groups, f, g.all ? undefined : g.key));
  return g.values.map((v) => base.filter((r) => g.test(r, v)).length);
}

export function toggle(f: Filters, key: GroupKey, value: string): Filters {
  const cur = f[key] ?? [];
  return { ...f, [key]: cur.includes(value) ? cur.filter((v) => v !== value) : [...cur, value] };
}

// ---- by spawn ----

export interface SpawnLine {
  spawn: string;
  rounds: number;
  openingKill: number;
  openingDeath: number;
  won: number;
  kills: number;
}

/** A line per spawn point, in the map's order, then everything: the last line's spawn is "". */
export function bySpawn(rows: Row[], spawns: SpawnPoint[]): SpawnLine[] {
  const line = (spawn: string, rs: Row[]): SpawnLine => ({
    spawn, rounds: rs.length,
    openingKill: rs.filter((r) => r.openingKill).length,
    openingDeath: rs.filter((r) => r.openingDeath).length,
    won: rs.filter((r) => r.won).length,
    kills: rs.reduce((a, r) => a + r.kills, 0),
  });
  const out: SpawnLine[] = [];
  for (const s of spawns) {
    const rs = rows.filter((r) => r.spawn === s.name);
    if (rs.length) out.push(line(s.name, rs));
  }
  if (rows.length) out.push(line("", rows));
  return out;
}

// ---- geometry ----

/**
 * The map's home view, in radar pixels: cropped around everywhere the pro
 * went in any round and every spawn - fixed, so it does not jump as filters
 * change. On a map with several floors each floor is a panel of the same
 * crop, stacked from the top floor down `dy` apart, so a spot below sits
 * straight under the same spot above.
 */
export interface View {
  x: number;
  y: number;
  w: number;
  /** The whole view's height: every panel and the gaps between. */
  h: number;
  /** One panel's height. */
  panel: number;
  /** From one floor's panel to the next. */
  dy: number;
  floors: number;
}

export function homeView(m: MapRounds): View {
  const floors = Math.max(1, m.sections.length);
  let x0 = Infinity, y0 = Infinity, x1 = -Infinity, y1 = -Infinity;
  const add = (x: number, y: number) => {
    x0 = Math.min(x0, x); y0 = Math.min(y0, y); x1 = Math.max(x1, x); y1 = Math.max(y1, y);
  };
  for (const r of m.rows) {
    for (const p of r.path) add(p.x, p.y);
    for (const k of r.killMarks) add(k.to.x, k.to.y);
  }
  for (const s of m.spawns) add(s.x, s.y);
  const size = m.radar.size;
  if (!Number.isFinite(x0)) return { x: 0, y: 0, w: size, h: size * floors, panel: size, dy: size, floors };
  const cx = (x0 + x1) / 2, cy = (y0 + y1) / 2;
  if (floors === 1) {
    const side = Math.max(x1 - x0, y1 - y0) * 1.08 + 20;
    return { x: cx - side / 2, y: cy - side / 2, w: side, h: side, panel: side, dy: side, floors };
  }
  // Wide and short on Nuke: stacked, each floor gets the full width.
  const w = (x1 - x0) * 1.08 + 20;
  const panel = Math.max((y1 - y0) * 1.08 + 20, w * 0.45);
  const dy = panel * 1.04;
  return { x: cx - w / 2, y: cy - panel / 2, w, h: dy * (floors - 1) + panel, panel, dy, floors };
}

/** A point's y in the view: on its floor's panel. */
export function floorY(v: View, p: Pt): number {
  return p.y + Math.min(p.f, v.floors - 1) * v.dy;
}

/** A route split where it changes floor: a line across the gap between panels would mean nothing. */
export function runs(path: Pt[]): Pt[][] {
  const out: Pt[][] = [];
  let run: Pt[] | null = null;
  for (let i = 0; i < path.length; i++) {
    if (!run || path[i].f !== path[i - 1].f) out.push((run = []));
    run.push(path[i]);
  }
  return out;
}

/** The round's length for them, in seconds from freeze end: until they died or it ended. */
export function duration(r: Row): number {
  return r.path.length ? (r.from + r.path.length - 1) / r.hz : 0;
}

/**
 * Where they were t seconds after freeze end, eased between the route's
 * points (never across a change of floor), and whether their round is over
 * by then. Null before they were in the round.
 */
export function positionAt(r: Row, t: number): { p: Pt; over: boolean; i: number } | null {
  const n = r.path.length;
  if (n === 0) return null;
  const fi = t * r.hz - r.from;
  if (fi < 0) return null;
  const i0 = Math.min(Math.floor(fi), n - 1), i1 = Math.min(i0 + 1, n - 1);
  const a = r.path[i0], b = r.path[i1];
  const k = a.f === b.f ? Math.min(1, fi - i0) : 0;
  return { p: { x: a.x + (b.x - a.x) * k, y: a.y + (b.y - a.y) * k, f: a.f }, over: fi >= n - 1, i: i0 };
}

// ---- heatmap ----

export type HeatMode = "time" | "kills" | "deaths";

/** The points a heatmap counts, in view coordinates: where they were every 1/hz seconds alive, where they killed from, or where they died. */
export function heatPoints(rows: Row[], mode: HeatMode, v: View): [number, number][] {
  const out: [number, number][] = [];
  for (const r of rows) {
    if (mode === "time") for (const p of r.path) out.push([p.x, floorY(v, p)]);
    else if (mode === "kills") for (const k of r.killMarks) out.push([k.from.x, floorY(v, k.from)]);
    else if (r.deathAt) out.push([r.deathAt.x, floorY(v, r.deathAt)]);
  }
  return out;
}

/**
 * Counts on an nx-wide grid over the view, blurred (a Gaussian, rows then
 * columns), and scaled to the 98th percentile of the cells lit rather than
 * the peak: one spot held for long - a hold, the spawn - would otherwise leave
 * the rest of the map dim. Values are 0..1 and above; the caller clamps.
 */
export function heatGrid(points: [number, number][], v: View, nx: number, sigma: number): { nx: number; ny: number; cells: Float32Array } {
  const cell = v.w / nx, ny = Math.max(1, Math.round(v.h / cell));
  const g = new Float32Array(nx * ny);
  for (const [x, y] of points) {
    const cx = Math.floor((x - v.x) / cell), cy = Math.floor((y - v.y) / cell);
    if (cx >= 0 && cy >= 0 && cx < nx && cy < ny) g[cy * nx + cx]++;
  }
  const R = Math.ceil(sigma * 3), ker: number[] = [];
  for (let d = -R; d <= R; d++) ker.push(Math.exp((-d * d) / (2 * sigma * sigma)));
  const tmp = new Float32Array(nx * ny), b = new Float32Array(nx * ny);
  for (let y = 0; y < ny; y++) for (let x = 0; x < nx; x++) {
    let a = 0;
    for (let d = -R; d <= R; d++) { const xx = x + d; if (xx >= 0 && xx < nx) a += g[y * nx + xx] * ker[d + R]; }
    tmp[y * nx + x] = a;
  }
  // Down the columns, the blur stays on its floor: the gap between panels is
  // narrower than the blur, and one floor must not light the next.
  const floorOf = (row: number): number => {
    const y = (row + 0.5) * cell, f = Math.floor(y / v.dy);
    return f < v.floors && y - f * v.dy <= v.panel ? f : -1;
  };
  const rowFloor = Array.from({ length: ny }, (_, y) => floorOf(y));
  for (let y = 0; y < ny; y++) for (let x = 0; x < nx; x++) {
    const f = rowFloor[y];
    let a = 0;
    if (f >= 0) for (let d = -R; d <= R; d++) {
      const yy = y + d;
      if (yy >= 0 && yy < ny && rowFloor[yy] === f) a += tmp[yy * nx + x] * ker[d + R];
    }
    b[y * nx + x] = a;
  }
  const lit: number[] = [];
  for (const c of b) if (c > 1e-3) lit.push(c);
  lit.sort((p, q) => p - q);
  const max = lit.length ? lit[Math.floor(lit.length * 0.98)] : 0;
  if (max > 0) for (let i = 0; i < b.length; i++) b[i] /= max;
  return { nx, ny, cells: b };
}

/** m:ss of seconds. */
export function clock(s: number): string {
  const whole = Math.max(0, Math.round(s));
  return `${Math.floor(whole / 60)}:${String(whole % 60).padStart(2, "0")}`;
}
