import { describe, expect, it } from "vitest";
import { apiPath } from "./proxy";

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
