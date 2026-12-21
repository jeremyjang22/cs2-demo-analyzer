import { describe, expect, it } from "vitest";
import { routeFrom } from "./route";
import { referrerHost, viewOf } from "./telemetry";

describe("telemetry", () => {
  it("reports a route's view and demo", () => {
    expect(viewOf(routeFrom("?demo=nukepug"))).toEqual({ view: "viewer", demo: "nukepug" });
    expect(viewOf(routeFrom("?demo=nukepug&view=analytics"))).toEqual({ view: "analytics", demo: "nukepug" });
    expect(viewOf(routeFrom("?view=starters&demos=a,b"))).toEqual({ view: "starters" });
    expect(viewOf(routeFrom(""))).toEqual({ view: "home" });
  });
  it("keeps only another site's host", () => {
    expect(referrerHost("https://www.reddit.com/r/x?secret=1", "cs2.example")).toBe("www.reddit.com");
    expect(referrerHost("https://cs2.example/?demo=a", "cs2.example")).toBeUndefined();
    expect(referrerHost("", "cs2.example")).toBeUndefined();
    expect(referrerHost("not a url", "cs2.example")).toBeUndefined();
  });
});
