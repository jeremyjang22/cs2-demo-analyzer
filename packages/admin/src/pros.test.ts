import { describe, expect, it } from "vitest";
import { draftProblem, NEW_PRO, parseAccounts, proPageHref, slugFrom } from "./pros";

const M0NESY = "76561198074762801";
const ALT = "76561198999999999";

describe("slugFrom", () => {
  it("makes an address-safe slug from a name", () => {
    expect(slugFrom("m0NESY")).toBe("m0nesy");
    expect(slugFrom("  huNter- ")).toBe("hunter");
    expect(slugFrom("Kévin 'kyxsan' Ö")).toBe("kevin-kyxsan-o");
    expect(slugFrom("!!!")).toBe("");
    expect(slugFrom("a".repeat(40))).toHaveLength(32);
  });
});

describe("parseAccounts", () => {
  it("reads ids bare or from a profile link, one per line or comma, each once", () => {
    expect(parseAccounts(`${M0NESY}\nhttps://steamcommunity.com/profiles/${ALT}/, ${M0NESY}`))
      .toEqual({ ids: [M0NESY, ALT], unread: [] });
  });

  it("refuses what names no account by itself", () => {
    expect(parseAccounts("https://steamcommunity.com/id/m0nesy 114497073").unread)
      .toEqual(["https://steamcommunity.com/id/m0nesy", "114497073"]);
  });
});

describe("draftProblem", () => {
  const good = { ...NEW_PRO, name: "m0NESY", slug: "m0nesy", accounts: M0NESY };

  it("lets a complete entry through", () => {
    expect(draftProblem(good)).toBeNull();
  });

  it("says what is missing or wrong, one thing at a time", () => {
    expect(draftProblem({ ...good, name: " " })).toMatch(/name/);
    expect(draftProblem({ ...good, slug: "M0NESY" })).toMatch(/slug/);
    expect(draftProblem({ ...good, accounts: "" })).toMatch(/at least one/);
    expect(draftProblem({ ...good, accounts: "https://steamcommunity.com/id/m0nesy" })).toMatch(/custom \/id\//);
  });
});

describe("proPageHref", () => {
  it("links the pro's page on the site, when the site is known", () => {
    expect(proPageHref("https://site.example", "m0nesy")).toBe("https://site.example/?view=pro&pro=m0nesy");
    expect(proPageHref("", "m0nesy")).toBeNull();
  });
});
