import { describe, expect, it } from "vitest";
import {
  bySpawn, floorY, groupsFor, heatGrid, homeView, nameSpawns, optionCounts, parseRounds, passes,
  positionAt, proRounds, runs, toggle, weaponClass,
  type Instance, type RoundsFile, type Row,
} from "./rounds";

const PRO = "76561198000000001";
const ALT = "76561198000000009"; // the same pro on an alternate account
const RADAR = { pos_x: -1000, pos_y: 1000, scale: 2, size: 1000 };

function inst(over: Partial<Instance>): Instance {
  return {
    r: 1, id: PRO, side: "T", won: true, buy: "full", vs: "full", equip: 4000,
    spawn: [0, 0], kills: [], openingKill: false, openingDeath: false, death: null, saved: false,
    x: [0, 10, 20], y: [0, 0, 0], lvl: "000", ...over,
  };
}

function file(demo: string, instances: Instance[], over: Partial<RoundsFile> = {}): RoundsFile {
  return {
    version: 1, demo, map: "de_mirage", radar: RADAR, sections: ["default"], tick_rate: 64, hz: 4,
    players: [{ id: PRO, name: "pro" }, { id: "2", name: "enemy" }],
    rounds: [], instances, ...over,
  };
}

describe("parseRounds", () => {
  it("reads a rounds.json and refuses anything else, or a newer one", () => {
    expect(parseRounds(file("a", [])).demo).toBe("a");
    expect(() => parseRounds({ demos: [] })).toThrow();
    expect(() => parseRounds({ ...file("a", []), version: 99 })).toThrow(/newer/);
  });
});

describe("nameSpawns", () => {
  it("joins positions a few units apart into one point, numbered north to south then west to east", () => {
    const { names, points } = nameSpawns([
      { side: "T", x: 0, y: 0 }, // south
      { side: "T", x: 0, y: 500 }, // north
      { side: "T", x: 2, y: 1 }, // the south point again
      { side: "T", x: -300, y: 505 }, // level with the north one, to its west
      { side: "CT", x: 0, y: 0 }, // another side's point is numbered on its own
    ]);
    expect(names).toEqual(["T3", "T2", "T3", "T1", "CT1"]);
    expect(points.map((p) => p.name)).toEqual(["T1", "T2", "T3", "CT1"]);
    expect(points.find((p) => p.name === "T3")).toMatchObject({ x: 1, y: 0.5 });
  });
});

describe("proRounds", () => {
  const games = [
    file("g1", [
      inst({ r: 1, spawn: [0, 0], kills: [{ t: 3, victim: "2", weapon: "AK-47", hs: true, pos: true, x: 10, y: 0, l: 0, vx: 100, vy: 0, vl: 0 }], openingKill: true }),
      inst({ r: 1, id: "2", side: "CT", spawn: [500, 500], death: { t: 3, by: PRO, weapon: "AK-47", pos: true, x: 100, y: 0, l: 0 }, openingDeath: true }),
      inst({ r: 2, spawn: [300, 0], death: { t: 1, by: "2", weapon: "AWP", pos: false, x: 0, y: 0, l: 0 } }),
    ]),
    file("g2", [inst({ r: 5, id: ALT, spawn: [1, 1], won: false, saved: true })]),
    file("n1", [inst({ r: 1 })], { map: "de_nuke", sections: ["default", "lower"] }),
  ];
  const maps = proRounds(games, [PRO, ALT]);

  it("takes the pro's rounds on any of their accounts, per map, the map with most first", () => {
    expect(maps.map((m) => m.map)).toEqual(["de_mirage", "de_nuke"]);
    expect(maps[0].rows.map((r) => r.key)).toEqual(["g1/1", "g1/2", "g2/5"]);
  });

  it("names spawns across games, from everyone's rounds", () => {
    const [m] = maps;
    // the pro's two starts near 0,0 in different games are one point
    expect(m.rows[0].spawn).toBe(m.rows[2].spawn);
    expect(m.rows[1].spawn).not.toBe(m.rows[0].spawn);
    expect(m.spawns.map((s) => s.name)).toEqual(["T1", "T2", "CT1"]);
  });

  it("turns world positions into radar pixels, north up", () => {
    const r = maps[0].rows[0];
    // x: (0 - -1000) / 2 = 500; y: (1000 - 0) / 2 = 500
    expect(r.path[0]).toEqual({ x: 500, y: 500, f: 0 });
    expect(r.killMarks[0].to).toEqual({ x: 550, y: 500, f: 0 });
    expect(r.classes).toEqual(["rifle"]);
  });

  it("attaches a round's recorded clip, placed by the round's freeze end", () => {
    const withClips = proRounds(
      [file("g1", [inst({ r: 1 })], { rounds: [{ n: 1, winner: "T", freeze_end: 640 }] })],
      [PRO],
      new Map([["g1", { version: 1, demo: "g1", tick_rate: 64, clips: [{ steamid: PRO, round: 1, file: "pov/x/1.mp4", start_tick: 704, end_tick: 768, bytes: 1 }] }]]),
    );
    expect(withClips[0].rows[0].clip).toEqual({ url: "data/g1/pov/x/1.mp4", start: 1, dur: 1 });
    expect(maps[0].rows[0].clip).toBeNull();
  });

  it("labels deaths, and falls back to the route's end when the death has no position", () => {
    const r = maps[0].rows[1];
    expect(r.died && r.killedBy === "enemy" && r.deathWeapon === "AWP").toBe(true);
    expect(r.deathAt).toEqual(r.path[r.path.length - 1]);
    expect(maps[0].rows[0].deathAt).toBeNull();
  });
});

function row(over: Partial<Row>): Row {
  return {
    key: "d/1", demo: "d", map: "de_mirage", round: 1, side: "T", spawn: "T1", buy: "full", vs: "full",
    equip: 0, kills: 0, headshots: 0, weapons: [], classes: [], openingKill: false, openingDeath: false,
    died: false, deathT: 0, killedBy: "", deathWeapon: "", saved: false, won: true,
    hz: 4, from: 0, path: [], killMarks: [], deathAt: null, clip: null, ...over,
  };
}

describe("filters", () => {
  const rows = [
    row({ key: "a", side: "T", openingKill: true, won: true, kills: 2, classes: ["rifle"] }),
    row({ key: "b", side: "T", openingKill: true, won: false, kills: 1, classes: ["awp"] }),
    row({ key: "c", side: "CT", won: true, spawn: "CT1" }),
  ];
  const m = { map: "de_mirage", radar: RADAR, sections: ["default"], spawns: [], rows };
  const groups = groupsFor(m);
  const keys = (f: Parameters<typeof passes>[2]) => rows.filter((r) => passes(r, groups, f)).map((r) => r.key);

  it("reads values within a group as alternatives, and groups together", () => {
    expect(keys({ side: ["T", "CT"] })).toEqual(["a", "b", "c"]);
    expect(keys({ side: ["T"], weapon: ["awp", "rifle"] })).toEqual(["a", "b"]);
    expect(keys({ side: ["CT"], weapon: ["awp"] })).toEqual([]);
  });

  it("reads the Round group as every value ticked", () => {
    expect(keys({ what: ["opening kill", "won"] })).toEqual(["a"]);
    expect(keys({ what: ["multikill"] })).toEqual(["a"]);
  });

  it("counts what each choice would leave, with the other filters as they are", () => {
    const f = { side: ["T"] };
    const side = groups.find((g) => g.key === "side")!;
    expect(optionCounts(rows, groups, f, side)).toEqual([2, 1]); // its own group is left out
    const what = groups.find((g) => g.key === "what")!;
    const counts = optionCounts(rows, groups, f, what);
    expect(counts[what.values.indexOf("won")]).toBe(1); // of the T rounds
  });

  it("toggles a value in and out", () => {
    const f = toggle(toggle({}, "side", "T"), "side", "CT");
    expect(f.side).toEqual(["T", "CT"]);
    expect(toggle(f, "side", "T").side).toEqual(["CT"]);
  });

  it("tallies rounds by spawn, then all of them", () => {
    const lines = bySpawn(rows, [{ name: "T1", side: "T", x: 0, y: 0 }, { name: "CT1", side: "CT", x: 0, y: 0 }]);
    expect(lines.map((l) => [l.spawn, l.rounds, l.openingKill, l.won, l.kills])).toEqual([
      ["T1", 2, 2, 1, 3], ["CT1", 1, 0, 1, 0], ["", 3, 2, 2, 3],
    ]);
  });

  it("groups weapons as the kill feed spells them", () => {
    expect(weaponClass("AK-47")).toBe("rifle");
    expect(weaponClass("SSG 08")).toBe("sniper");
    expect(weaponClass("something new")).toBe("other");
  });
});

describe("geometry", () => {
  const path = [{ x: 100, y: 100, f: 0 }, { x: 200, y: 100, f: 0 }, { x: 200, y: 100, f: 1 }, { x: 300, y: 300, f: 1 }];
  const two = { map: "de_nuke", radar: RADAR, sections: ["default", "lower"], spawns: [], rows: [row({ path })] };

  it("crops a one-floor map to a square around everything", () => {
    const v = homeView({ ...two, sections: ["default"] });
    expect(v.w).toBe(v.h);
    expect(v.x).toBeLessThan(100);
    expect(v.x + v.w).toBeGreaterThan(300);
  });

  it("stacks the floors of a two-floor map, each the same crop", () => {
    const v = homeView(two);
    expect(v.floors).toBe(2);
    expect(v.h).toBeCloseTo(v.dy + v.panel);
    expect(floorY(v, path[3])).toBe(300 + v.dy);
    expect(runs(path).map((r) => r.length)).toEqual([2, 2]);
  });

  it("eases between points but never between floors, and knows when a round is over", () => {
    const r = row({ path, hz: 4 });
    expect(positionAt(r, 0.125)?.p).toEqual({ x: 150, y: 100, f: 0 });
    expect(positionAt(r, 0.375)?.p).toEqual({ x: 200, y: 100, f: 0 }); // 1 -> 2 changes floor: no easing
    expect(positionAt(r, 10)?.over).toBe(true);
    expect(positionAt(row({ path, from: 4 }), 0.5)).toBeNull(); // not in the round yet
  });

  it("scales a heatmap to its 98th percentile, and keeps each floor's heat on that floor", () => {
    const v = homeView(two);
    const pts: [number, number][] = [];
    for (let i = 0; i < 50; i++) pts.push([v.x + v.w / 2, v.y + v.panel - 1]); // the bottom edge of the top floor
    const { nx, ny, cells } = heatGrid(pts, v, 40, 2);
    expect(Math.max(...cells)).toBeGreaterThanOrEqual(1);
    const cell = v.w / nx;
    let below = 0;
    for (let y = Math.ceil(v.panel / cell); y < ny; y++) for (let x = 0; x < nx; x++) below += cells[y * nx + x];
    expect(below).toBe(0);
  });
});
