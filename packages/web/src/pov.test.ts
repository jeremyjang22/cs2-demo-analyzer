import { describe, expect, it } from "vitest";
import { clipsByRound, keysAt, keysOf, radarAt, roundTime, step, videoTime, type ClipList, type KeyInstance, type KeysFile } from "./pov";
import type { Payload } from "./types";

const LIST: ClipList = {
  version: 1, demo: "g", tick_rate: 64,
  clips: [
    { steamid: "7", round: 18, file: "pov/7/18.mp4", start_tick: 1064, end_tick: 2064, bytes: 1 },
    { steamid: "7", round: 19, file: "pov/7/19.mp4", start_tick: 5000, end_tick: 6000, bytes: 1 },
  ],
};

describe("clipsByRound", () => {
  it("places each clip in its round by the round's freeze end", () => {
    const m = clipsByRound(LIST, "g", new Map([[18, 1000]]));
    expect(m.get("7/18")).toEqual({ url: "data/g/pov/7/18.mp4", start: 1, dur: 15.625 });
  });

  // No freeze end, no saying where in the round the video starts.
  it("leaves out a round whose freeze end is not known", () => {
    expect(clipsByRound(LIST, "g", new Map([[18, 1000]])).has("7/19")).toBe(false);
  });
});

describe("video and round time", () => {
  const clip = { url: "", start: 1, dur: 15 };
  it("converts both ways, keeping inside the clip", () => {
    expect(roundTime(clip, 4)).toBe(5);
    expect(videoTime(clip, 5)).toBe(4);
    expect(videoTime(clip, 0)).toBe(0); // before the clip: its start
    expect(videoTime(clip, 99)).toBeCloseTo(14.95); // after it: just before its end
  });

  it("steps to the next round that has a clip, either way", () => {
    const list = [{ clip: clip }, { clip: null }, { clip: clip }, {}];
    expect(step(list, 0, 1)).toBe(2);
    expect(step(list, 2, 1)).toBe(-1);
    expect(step(list, 2, -1)).toBe(0);
    expect(step(list, -1, 1)).toBe(0);
  });
});

describe("radarAt", () => {
  const track = (s: number, x: number, d = -1) => ({
    r: 3, dm: 0, k: "0:3", s, d, sv: 0, x: [x, x + 40], y: [0, 0], yaw: [0, 90], air: "00", sc: "00", lvl: "01",
  });
  const p = {
    sample_hz: 4,
    players: [
      { id: "7", name: "pro", rounds: [track(2, 0)] },
      { id: "8", name: "mate", rounds: [track(2, 100)] },
      { id: "9", name: "enemy", rounds: [track(3, 200, 1)] },
    ],
    util: {
      "0:3": [
        { t: 0, t1: 18, kind: "smoke", by: null, team: 3, x: 5, y: 5, r: null },
        { t: 0, t1: 0, kind: "flash", by: null, team: 2, x: 5, y: 5, r: null },
        { t: 9, t1: 12, kind: "molotov", by: null, team: 2, x: 5, y: 5, r: 150 },
      ],
    },
  } as unknown as Payload;

  it("places everyone in the round at the moment, him last", () => {
    const { dots } = radarAt(p, 3, 0.125, ["7"], true);
    expect(dots.map((d) => d.name)).toEqual(["mate", "enemy", "pro"]);
    expect(dots[2]).toMatchObject({ self: true, side: "T", x: 20, yaw: 45, alive: true });
    expect(dots[1]).toMatchObject({ side: "CT", alive: true });
    expect(radarAt(p, 3, 0.3, ["7"], true).dots[1].alive).toBe(false);
  });

  it("leaves the enemies out when asked", () => {
    expect(radarAt(p, 3, 0, ["7"], false).dots.map((d) => d.name)).toEqual(["mate", "pro"]);
  });

  it("shows the smokes and fires up at the moment, not the flashes", () => {
    const { clouds } = radarAt(p, 3, 1, ["7"], true);
    expect(clouds).toEqual([{ kind: "smoke", side: "CT", x: 5, y: 5, r: 144 }]);
    expect(radarAt(p, 3, 10, ["7"], true).clouds.map((c) => c.kind)).toEqual(["smoke", "molotov"]);
  });
});

describe("keys", () => {
  const k: KeyInstance = {
    r: 4, id: "7", source: "inferred",
    spans: { w: [[0, 1], [2, 3]], left: [[0.5, 0.58]], air: [[2.5, 2.8]] },
  };
  const file: KeysFile = { version: 1, demo: "d", tick_rate: 64, keys: [k, { ...k, id: "8" }] };

  it("finds their round among the accounts given", () => {
    expect(keysOf(file, ["x", "7"], 4)).toBe(k);
    expect(keysOf(file, ["7"], 5)).toBeNull();
  });

  it("says which keys are down, spans half-open", () => {
    expect([...keysAt(k, 0.5).down].sort()).toEqual(["left", "w"]);
    expect(keysAt(k, 1).down.has("w")).toBe(false);
    expect(keysAt(k, 2.999).down.has("w")).toBe(true);
    expect(keysAt(k, -1).down.size).toBe(0);
  });

  it("marks inferred movement in the air unknown, never recorded", () => {
    expect(keysAt(k, 2.6).unknown).toBe(true);
    expect(keysAt({ ...k, source: "recorded" }, 2.6).unknown).toBe(false);
  });
});
