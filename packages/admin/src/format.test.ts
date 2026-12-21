import { describe, expect, it } from "vitest";
import { ago, axis, bytes, duration } from "./format";
import { tabHref, tabOf } from "./route";
import { can, demoHref } from "./api";

describe("bytes", () => {
  it("uses binary units", () => {
    expect(bytes(512)).toBe("512 B");
    expect(bytes(1536)).toBe("1.5 KB");
    expect(bytes(500 * 1024 * 1024)).toBe("500 MB");
    expect(bytes(3 * 1024 ** 3)).toBe("3.0 GB");
  });
});

describe("duration", () => {
  it("picks the unit that reads naturally", () => {
    expect(duration(850)).toBe("850 ms");
    expect(duration(12_400)).toBe("12 s");
    expect(duration(4_200)).toBe("4.2 s");
    expect(duration(3 * 60_000)).toBe("3 min");
    expect(duration(125 * 60_000)).toBe("2 h 5 min");
    expect(duration(28 * 3_600_000)).toBe("1 day");
    expect(duration(5 * 86_400_000)).toBe("5 days");
  });
});

describe("ago", () => {
  const now = Date.parse("2026-12-18T12:00:00Z");
  it("is relative to now", () => {
    expect(ago("2026-12-18T11:59:50Z", now)).toBe("just now");
    expect(ago("2026-12-18T11:55:00Z", now)).toBe("5 min ago");
    expect(ago(undefined, now)).toBe("never");
  });
});

describe("axis", () => {
  it("rounds the top to a step a person would pick", () => {
    expect(axis(37)).toEqual({ top: 40, ticks: [0, 10, 20, 30, 40] });
    expect(axis(7)).toEqual({ top: 8, ticks: [0, 2, 4, 6, 8] });
    expect(axis(1234).top).toBe(1500);
  });
  it("never puts a fraction on a count axis", () => {
    expect(axis(2)).toEqual({ top: 2, ticks: [0, 1, 2] });
  });
  it("survives an empty chart", () => {
    expect(axis(0)).toEqual({ top: 1, ticks: [0, 1] });
  });
});

describe("the tab route", () => {
  it("opens a tab, and the overview for anything else", () => {
    expect(tabOf("")).toBe("overview");
    expect(tabOf("?tab=runner")).toBe("runner");
    expect(tabOf("?tab=nope")).toBe("overview");
    expect(tabOf(tabHref("access"))).toBe("access");
  });
});

describe("me", () => {
  const me = { email: "owner@example.com", permissions: ["dashboard.view"], site: "https://site.example" };
  it("reads permissions", () => {
    expect(can(me, "dashboard.view")).toBe(true);
    expect(can(me, "roles.manage")).toBe(false);
  });
  it("links a demo on the public site, or not at all", () => {
    expect(demoHref(me, "nuke pug")).toBe("https://site.example/?demo=nuke%20pug");
    expect(demoHref({ ...me, site: "" }, "nuke")).toBeNull();
  });
});
