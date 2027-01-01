import { describe, expect, it } from "vitest";
import { cacheControl, canOpen, demoOfKey, indexFor, isListed, parseIndex, prosViewers } from "./access";

const ME = { id: "76561198230376396" };
const SOMEONE = { id: "76561198000000000" };
const INVITED = { id: "76561198000000001", pros: true };

describe("canOpen / isListed", () => {
  const mine = { name: "nukepug", visibility: "private", owner: ME.id };

  it("shows a private demo to its owner only", () => {
    expect(canOpen(mine, ME)).toBe(true);
    expect(isListed(mine, ME)).toBe(true);
    for (const viewer of [SOMEONE, null]) {
      expect(canOpen(mine, viewer)).toBe(false);
      expect(isListed(mine, viewer)).toBe(false);
    }
  });

  it("opens a link demo for any account but lists it only for its owner", () => {
    const link = { ...mine, visibility: "link" };
    expect(canOpen(link, SOMEONE)).toBe(true);
    expect(isListed(link, SOMEONE)).toBe(false);
    expect(isListed(link, ME)).toBe(true);
  });

  it("shows a public demo to every account", () => {
    const pub = { name: "m0nesy-1", visibility: "public" };
    expect(canOpen(pub, SOMEONE)).toBe(true);
    expect(isListed(pub, SOMEONE)).toBe(true);
  });

  // The pro demos are public to accounts; signed out, only the samples show.
  it("shows a signed-out visitor the samples and nothing else", () => {
    const sample = { name: "s", visibility: "public", sample: true };
    expect(canOpen(sample, null)).toBe(true);
    expect(isListed(sample, null)).toBe(true);
    for (const visibility of ["public", "link"]) {
      const entry = { name: "x", visibility };
      expect(canOpen(entry, null)).toBe(false);
      expect(isListed(entry, null)).toBe(false);
    }
  });

  it("does not let a sample flag open a demo that is not public", () => {
    for (const visibility of ["link", "private", undefined]) {
      const entry = { name: "x", visibility, owner: ME.id, sample: true };
      expect(canOpen(entry, null)).toBe(false);
      expect(isListed(entry, null)).toBe(false);
    }
  });

  // Fail closed: an index written before visibility existed, or a demo whose
  // info.json forgot to say, must not leak.
  it("treats an undeclared or unknown visibility as private", () => {
    for (const visibility of [undefined, "", "Public", "unlisted"]) {
      const entry = { name: "x", visibility, owner: ME.id };
      expect(canOpen(entry, SOMEONE)).toBe(false);
      expect(canOpen(entry, ME)).toBe(true);
    }
  });

  it("opens a private demo with no owner for nobody", () => {
    const orphan = { name: "x", visibility: "private" };
    expect(canOpen(orphan, ME)).toBe(false);
    expect(isListed(orphan, ME)).toBe(false);
  });

  it("does not serve a demo the index does not list", () => {
    expect(canOpen(undefined, ME)).toBe(false);
  });

  it("shows a pros demo to invited accounts and its owner only", () => {
    const pro = { name: "m0nesy-2", visibility: "pros" };
    expect(canOpen(pro, INVITED)).toBe(true);
    expect(isListed(pro, INVITED)).toBe(true);
    for (const viewer of [SOMEONE, { ...SOMEONE, pros: false }, null]) {
      expect(canOpen(pro, viewer)).toBe(false);
      expect(isListed(pro, viewer)).toBe(false);
    }
    const owned = { ...pro, owner: ME.id };
    expect(canOpen(owned, ME)).toBe(true);
    expect(isListed(owned, ME)).toBe(true);
  });

  // The invitation is to the pros' games, not a key to everyone's.
  it("does not let pros access open a private demo", () => {
    expect(canOpen(mine, INVITED)).toBe(false);
    expect(isListed(mine, INVITED)).toBe(false);
  });

  // The sample of a pro's game stays public: in the shop window signed out,
  // and in the pro's pages for every account, invited or not.
  it("keeps a public sample open to everyone", () => {
    const sample = { name: "s", visibility: "public", sample: true };
    for (const viewer of [null, SOMEONE, INVITED]) expect(isListed(sample, viewer)).toBe(true);
  });

  it("refuses a sample flag on a pros demo when signed out", () => {
    expect(canOpen({ name: "x", visibility: "pros", sample: true }, null)).toBe(false);
  });
});

describe("prosViewers", () => {
  it("reads the accounts catalog lets see the pros' demos", () => {
    const ids = prosViewers({ "pros.view": [INVITED.id, ME.id] });
    expect(ids.has(INVITED.id)).toBe(true);
    expect(ids.has(SOMEONE.id)).toBe(false);
  });

  it("is nobody for anything that is not the expected shape", () => {
    for (const doc of [null, undefined, [], "x", {}, { "pros.view": "76561198000000001" },
      { "pros.view": [76561198000000001] }, { "pros.view": ["7656119800000000"] }, { "pros.view": ["x76561198000000001"] }]) {
      expect(prosViewers(doc).size).toBe(0);
    }
  });
});

describe("cacheControl", () => {
  it("lets any cache keep a sample for an hour", () => {
    expect(cacheControl({ name: "s", visibility: "public", sample: true })).toBe("public, max-age=3600, must-revalidate");
  });

  // A revoke has to reach the next load, so the browser asks every time.
  it("makes the browser ask again for anything someone could lose", () => {
    for (const visibility of ["public", "pros", "link", "private"]) {
      expect(cacheControl({ name: "x", visibility })).toBe("private, no-cache");
    }
    expect(cacheControl(undefined)).toBe("private, no-cache");
  });
});

describe("demoOfKey", () => {
  it("names the demo a payload belongs to", () => {
    expect(demoOfKey("data/nukepug/movement.json")).toBe("nukepug");
    expect(demoOfKey("data/nukepug/analytics.json")).toBe("nukepug");
  });

  // A pro's Rounds tab is every player's route through every round of their
  // games, so it must be exactly as closed as the games: it is one more file
  // in the demo's folder, and the folder's entry decides.
  it("gates a game's rounds.json as it gates the game", () => {
    const key = "data/m0nesy-2/rounds.json";
    expect(demoOfKey(key)).toBe("m0nesy-2");
    const index = [{ name: "m0nesy-2", visibility: "pros" }];
    const entry = index.find((e) => e.name === demoOfKey(key));
    expect(canOpen(entry, INVITED)).toBe(true);
    for (const viewer of [SOMEONE, { ...SOMEONE, pros: false }, null]) {
      expect(canOpen(entry, viewer)).toBe(false);
    }
  });

  // A POV clip is a file deeper in the game's folder, and the game's entry
  // gates it (packages/povclips).
  it("names the demo of a file anywhere inside its folder", () => {
    expect(demoOfKey("data/m0nesy-2/pov/76561198000000001/18.mp4")).toBe("m0nesy-2");
    expect(demoOfKey("data/m0nesy-2/clips.json")).toBe("m0nesy-2");
  });

  it("is null for anything that is not a file in a demo folder", () => {
    for (const key of ["data/index.json", "data//x.json", "data/a//b.mp4", "data/a/./b.mp4",
      "data/a/b/../c.mp4", "data/a/", "other/nukepug/movement.json", "data/../movement.json"]) {
      expect(demoOfKey(key)).toBeNull();
    }
  });
});

describe("parseIndex / indexFor", () => {
  const stored = {
    demos: [
      { name: "sample", visibility: "public", sample: true, pros: ["m0nesy"] },
      { name: "pug", visibility: "pros", pros: ["m0nesy"] },
    ],
    pros: [{ slug: "m0nesy", name: "m0NESY", steamids: ["76561198074762801"] }],
  };

  it("sends every viewer the pro catalogue, and only the demos they may see", () => {
    const index = parseIndex(stored);
    const out = indexFor(index, null);
    expect(out.demos.map((d) => d.name)).toEqual(["sample"]);
    expect(out.pros).toEqual(stored.pros);
    expect(indexFor(index, INVITED).demos.map((d) => d.name)).toEqual(["sample", "pug"]);
  });

  it("reads an index from before the catalogue went in it, or none, as empty", () => {
    expect(parseIndex({ demos: stored.demos }).pros).toEqual([]);
    expect(parseIndex(null)).toEqual({ demos: [], pros: [] });
    expect(parseIndex({ demos: "nonsense", pros: {} })).toEqual({ demos: [], pros: [] });
  });

  it("drops an entry with no name, which no access rule could be about", () => {
    expect(parseIndex({ demos: [{ visibility: "public" }, ...stored.demos] }).demos).toHaveLength(2);
  });
});
