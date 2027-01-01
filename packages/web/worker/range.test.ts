import { describe, expect, it } from "vitest";
import { contentRange, ifRangeHolds, parseRange, resolveRange } from "./range";

describe("parseRange", () => {
  it("reads the three forms of one byte range", () => {
    expect(parseRange("bytes=0-99")).toEqual({ start: 0, end: 99 });
    expect(parseRange("bytes=500-")).toEqual({ start: 500 });
    expect(parseRange("bytes=-200")).toEqual({ suffix: 200 });
    expect(parseRange(" Bytes = 1 - 2 ")).toEqual({ start: 1, end: 2 });
  });

  // The RFC says to ignore a Range it cannot use, not to refuse it: the
  // whole file is a correct answer to any of these.
  it("serves the whole file for no range, several, another unit, or nonsense", () => {
    for (const h of [null, "", "bytes=0-1,5-9", "items=0-1", "bytes=-", "bytes=9-3", "bytes=a-b"]) {
      expect(parseRange(h)).toBeNull();
    }
  });
});

describe("resolveRange", () => {
  it("is the bytes covered, clamped to the end of the file", () => {
    expect(resolveRange({ start: 0, end: 99 }, 1000)).toEqual({ start: 0, end: 99 });
    expect(resolveRange({ start: 900, end: 5000 }, 1000)).toEqual({ start: 900, end: 999 });
    expect(resolveRange({ start: 500 }, 1000)).toEqual({ start: 500, end: 999 });
    expect(resolveRange({ suffix: 200 }, 1000)).toEqual({ start: 800, end: 999 });
    expect(resolveRange({ suffix: 5000 }, 1000)).toEqual({ start: 0, end: 999 });
  });

  it("is nothing for a range past the end, a zero suffix or an empty file", () => {
    expect(resolveRange({ start: 1000 }, 1000)).toBeNull();
    expect(resolveRange({ suffix: 0 }, 1000)).toBeNull();
    expect(resolveRange({ start: 0 }, 0)).toBeNull();
  });

  it("writes Content-Range for a 206 and a 416", () => {
    expect(contentRange({ start: 0, end: 99 }, 1000)).toBe("bytes 0-99/1000");
    expect(contentRange(null, 1000)).toBe("bytes */1000");
  });
});

describe("ifRangeHolds", () => {
  it("lets a range through only for the same file", () => {
    expect(ifRangeHolds(null, '"abc"')).toBe(true);
    expect(ifRangeHolds('"abc"', '"abc"')).toBe(true);
    expect(ifRangeHolds('"old"', '"abc"')).toBe(false);
    expect(ifRangeHolds('W/"abc"', '"abc"')).toBe(false);
    expect(ifRangeHolds("Wed, 21 Oct 2026 07:28:00 GMT", '"abc"')).toBe(false);
  });
});
