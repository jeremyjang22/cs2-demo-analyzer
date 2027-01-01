import { describe, expect, it } from "vitest";
import { catalogueOf } from "./payload";

describe("catalogueOf", () => {
  it("reads the demos and the pro catalogue from one index", () => {
    const pros = [{ slug: "m0nesy", name: "m0NESY", steamids: ["76561198074762801"] }];
    const c = catalogueOf({ demos: [{ name: "a" }], pros });
    expect(c.demos.map((d) => d.name)).toEqual(["a"]);
    expect(c.pros).toEqual(pros);
  });

  // Published before the catalogue moved to the database: no Pros tab,
  // rather than a crash, until the next publish writes it.
  it("reads an index without pros, or nothing at all, as empty", () => {
    expect(catalogueOf({ demos: [] }).pros).toEqual([]);
    expect(catalogueOf({})).toEqual({ demos: [], pros: [] });
    expect(catalogueOf(null)).toEqual({ demos: [], pros: [] });
  });
});
