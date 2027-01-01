import { describe, expect, it } from "vitest";
import type { AdminUpload } from "./api";
import { declarationProblem, fileProblem, inProgress, NEW_DECLARATION, prosText, statusText } from "./upload";

const upload = (over: Partial<AdminUpload> = {}): AdminUpload => ({
  id: "1", name: "m0nesy-nuke", status: "ready", filename: "m0nesy nuke.dem", size: 100,
  createdAt: "2027-01-02T00:00:00Z", visibility: "pros", ...over,
});

describe("fileProblem", () => {
  it("takes a .dem or .dem.zst under the limit", () => {
    expect(fileProblem({ name: "a.dem", size: 10 }, 100)).toBeNull();
    expect(fileProblem({ name: "A.DEM.ZST", size: 10 }, 100)).toBeNull();
  });

  it("says why anything else is refused, before it is hashed", () => {
    expect(fileProblem({ name: "a.zip", size: 10 }, 100)).toMatch(/not a demo/);
    expect(fileProblem({ name: "a.dem", size: 0 }, 100)).toMatch(/empty/);
    expect(fileProblem({ name: "a.dem", size: 200 << 20 }, 100 << 20)).toMatch(/the limit is 100 MB/);
  });

  it("leaves the size to the server when it did not say a limit", () => {
    expect(fileProblem({ name: "a.dem", size: 1 << 30 }, 0)).toBeNull();
  });
});

describe("declarationProblem", () => {
  it("asks for the kind: the Pros pages sort by it", () => {
    expect(declarationProblem(NEW_DECLARATION)).toMatch(/pug or a match/);
    expect(declarationProblem({ ...NEW_DECLARATION, kind: "pug" })).toBeNull();
  });

  it("refuses a private or link demo nobody could open", () => {
    const d = { ...NEW_DECLARATION, kind: "match" as const };
    expect(declarationProblem({ ...d, visibility: "private" })).toMatch(/needs an owner/);
    expect(declarationProblem({ ...d, visibility: "link", owner: "123" })).toMatch(/needs an owner/);
    expect(declarationProblem({ ...d, visibility: "link", owner: " 76561198230376396 " })).toBeNull();
    expect(declarationProblem({ ...d, visibility: "public" })).toBeNull();
  });

  it("starts as the pros' games", () => {
    expect(NEW_DECLARATION.visibility).toBe("pros");
  });
});

describe("prosText", () => {
  it("says whose pages a processed game is on", () => {
    expect(prosText(upload({ pros: ["m0nesy", "zywoo"] }), true)).toEqual({ text: "On the page of m0nesy, zywoo.", warn: false });
  });

  it("warns when no listed pro played in it", () => {
    expect(prosText(upload({ pros: [] }), true)?.warn).toBe(true);
    expect(prosText(upload(), true)?.warn).toBe(true);
  });

  it("says nothing before processing, or with no catalogue to match", () => {
    expect(prosText(upload({ status: "parsing" }), true)).toBeNull();
    expect(prosText(upload({ pros: [] }), false)).toBeNull();
  });
});

describe("statusText and inProgress", () => {
  it("explains a queue waiting on a worker that is off", () => {
    expect(statusText(upload({ status: "queued" }), false)).toMatch(/offline/);
    expect(statusText(upload({ status: "failed", error: "not a demo" }))).toBe("Failed: not a demo");
  });

  it("is in progress while anything is queued or processing", () => {
    expect(inProgress([upload(), upload({ status: "parsing" })])).toBe(true);
    expect(inProgress([upload(), upload({ status: "failed" })])).toBe(false);
  });
});
