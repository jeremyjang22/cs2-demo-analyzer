import { describe, expect, it } from "vitest";
import { apiPath, PAGE_HEADERS } from "./proxy";

describe("apiPath", () => {
  it("forwards the admin API, without the /api prefix", () => {
    expect(apiPath("/api/admin/me")).toBe("/admin/me");
    expect(apiPath("/api/admin/members/76561198000000006/uploader")).toBe("/admin/members/76561198000000006/uploader");
  });

  it("is not a way in to the site's own routes", () => {
    for (const p of ["/api/me", "/api/auth/steam/login", "/api/uploads", "/api/events", "/api/admin", "/api", "/data/index.json"]) {
      expect(apiPath(p)).toBeNull();
    }
  });

  it("refuses a path that climbs back out", () => {
    expect(apiPath("/api/admin/../me")).toBeNull();
    expect(apiPath("/api/admin/%2e%2e/me")).toBeNull();
  });
});

describe("PAGE_HEADERS", () => {
  const csp = Object.fromEntries(PAGE_HEADERS["content-security-policy"].split("; ").map((d) => {
    const [name, ...sources] = d.split(" ");
    return [name, sources];
  }));

  it("sends to this site and the upload bucket, and nowhere else", () => {
    // An upload is PUT straight to R2 with a presigned URL (src/upload.ts).
    expect(csp["connect-src"]).toEqual(["'self'", "https://*.r2.cloudflarestorage.com"]);
  });

  it("still runs only its own scripts and cannot be framed", () => {
    // 'wasm-unsafe-eval' is for the upload's hashing (src/upload.ts); it
    // compiles WebAssembly and never allows eval of JavaScript.
    expect(csp["script-src"]).toEqual(["'self'", "'wasm-unsafe-eval'"]);
    expect(csp["frame-ancestors"]).toEqual(["'none'"]);
    expect(PAGE_HEADERS["x-frame-options"]).toBe("DENY");
  });
});
