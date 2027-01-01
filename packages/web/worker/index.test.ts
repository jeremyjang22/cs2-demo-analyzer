import { describe, expect, it } from "vitest";
import worker from "./index";

// A bucket in memory, answering the calls the Worker makes the way R2 does:
// head for metadata, get with an optional range and conditional headers.
const CLIP = new Uint8Array(1000).map((_, i) => i % 256);
const ETAG = '"clip-v1"';
const INDEX = {
  demos: [
    { name: "sample", visibility: "public", sample: true },
    { name: "theirs", visibility: "pros" },
  ],
};

function bucket(files: Record<string, Uint8Array>) {
  const meta = (key: string) => ({
    key, size: files[key].length, httpEtag: ETAG,
    writeHttpMetadata: (h: Headers) => h.set("content-type", "video/mp4"),
  });
  return {
    async head(key: string) {
      return files[key] ? meta(key) : null;
    },
    async get(key: string, opts?: { onlyIf?: Headers; range?: { offset: number; length: number } }) {
      if (key === "data/index.json") return { json: async () => INDEX };
      if (!files[key]) return null;
      if (opts?.onlyIf?.get("if-none-match") === ETAG) return meta(key); // no body: 304
      const r = opts?.range;
      const bytes = r ? files[key].slice(r.offset, r.offset + r.length) : files[key];
      return { ...meta(key), body: new Blob([bytes]).stream() };
    },
  };
}

const env = {
  ASSETS: { fetch: async () => new Response("app") },
  DEMOS: bucket({
    "data/sample/clip.mp4": CLIP, "data/theirs/clip.mp4": CLIP,
    "data/sample/pov/76561198000000001/18.mp4": CLIP, "data/theirs/pov/76561198000000001/18.mp4": CLIP,
  }),
  API_ORIGIN: "https://api.example",
} as unknown as Parameters<typeof worker.fetch>[1];

async function get(path: string, headers: Record<string, string> = {}) {
  return worker.fetch(new Request(`https://site.example${path}`, { headers }), env);
}

async function bytes(res: Response) {
  return new Uint8Array(await res.arrayBuffer());
}

describe("serving a clip in ranges", () => {
  it("answers a range with 206 and exactly those bytes", async () => {
    const res = await get("/data/sample/clip.mp4", { range: "bytes=100-199" });
    expect(res.status).toBe(206);
    expect(res.headers.get("content-range")).toBe("bytes 100-199/1000");
    expect(res.headers.get("content-length")).toBe("100");
    expect(res.headers.get("accept-ranges")).toBe("bytes");
    expect(await bytes(res)).toEqual(CLIP.slice(100, 200));
  });

  it("cuts a range short at the end of the file, and serves a suffix", async () => {
    const over = await get("/data/sample/clip.mp4", { range: "bytes=900-5000" });
    expect(over.headers.get("content-range")).toBe("bytes 900-999/1000");
    expect((await bytes(over)).length).toBe(100);
    const tail = await get("/data/sample/clip.mp4", { range: "bytes=-10" });
    expect(tail.headers.get("content-range")).toBe("bytes 990-999/1000");
  });

  it("answers a range past the end with 416 and the file's size", async () => {
    const res = await get("/data/sample/clip.mp4", { range: "bytes=1000-" });
    expect(res.status).toBe(416);
    expect(res.headers.get("content-range")).toBe("bytes */1000");
  });

  it("serves the whole file without a range, saying ranges are accepted", async () => {
    const res = await get("/data/sample/clip.mp4");
    expect(res.status).toBe(200);
    expect(res.headers.get("accept-ranges")).toBe("bytes");
    expect((await bytes(res)).length).toBe(1000);
  });

  it("serves the whole file when If-Range names a version since replaced", async () => {
    const res = await get("/data/sample/clip.mp4", { range: "bytes=0-9", "if-range": '"clip-v0"' });
    expect(res.status).toBe(200);
    expect((await bytes(res)).length).toBe(1000);
    const same = await get("/data/sample/clip.mp4", { range: "bytes=0-9", "if-range": ETAG });
    expect(same.status).toBe(206);
  });

  // The access check comes first: a range of a demo someone may not open
  // answers as if it did not exist, never 416 with its size.
  it("refuses a range of a game the viewer may not open, as it refuses the file", async () => {
    for (const range of ["bytes=0-9", "bytes=5000-"]) {
      const res = await get("/data/theirs/clip.mp4", { range });
      expect(res.status).toBe(404);
      expect(res.headers.get("content-range")).toBeNull();
    }
  });

  // Where packages/povclips puts a clip: deeper in the game's folder, and
  // gated by the game.
  it("serves a POV clip from inside the game's folder, to whoever may open the game", async () => {
    const res = await get("/data/sample/pov/76561198000000001/18.mp4", { range: "bytes=0-9" });
    expect(res.status).toBe(206);
    expect((await get("/data/theirs/pov/76561198000000001/18.mp4", { range: "bytes=0-9" })).status).toBe(404);
  });

  it("is 404 for a range of a file that is not there", async () => {
    expect((await get("/data/sample/other.mp4", { range: "bytes=0-9" })).status).toBe(404);
  });
});
