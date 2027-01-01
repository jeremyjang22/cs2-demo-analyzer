/**
 * Byte ranges, for video: a browser's player asks for a range of the file to
 * start, to seek and to step a frame, and a player that gets 200 and the whole
 * file, or a partial body it is told is the whole file, cannot seek. RFC 9110
 * section 14.
 *
 * Only a single range is served. A request for several (rare, and never from
 * a media player) is answered with the whole file, which the RFC allows: a
 * server may ignore Range.
 */

/** A range as asked for, before the file's size is known. */
export type Requested = { start: number; end?: number } | { suffix: number };

/** A range of a file, first and last byte inclusive, as Content-Range says it. */
export interface Span {
  start: number;
  end: number;
}

/**
 * A Range header as one range, or null to serve the whole file: no header, a
 * unit other than bytes, several ranges, or anything malformed (which the RFC
 * says to ignore, not refuse).
 */
export function parseRange(header: string | null): Requested | null {
  if (!header) return null;
  const m = /^\s*bytes\s*=\s*(\d*)\s*-\s*(\d*)\s*$/i.exec(header);
  if (!m) return null;
  const [, a, b] = m;
  if (a === "" && b === "") return null;
  if (a === "") return { suffix: Number(b) };
  const start = Number(a);
  if (b === "") return { start };
  const end = Number(b);
  if (end < start) return null;
  return { start, end };
}

/**
 * The bytes a range covers in a file of `size` bytes, clamped to its end, or
 * null when it covers none - a start past the end, a suffix of zero, or an
 * empty file - which is answered 416.
 */
export function resolveRange(r: Requested, size: number): Span | null {
  if (size <= 0) return null;
  if ("suffix" in r) {
    if (r.suffix <= 0) return null;
    return { start: Math.max(0, size - r.suffix), end: size - 1 };
  }
  if (r.start >= size) return null;
  return { start: r.start, end: Math.min(r.end ?? size - 1, size - 1) };
}

/** The Content-Range of a 206, or of a 416 when span is null. */
export function contentRange(span: Span | null, size: number): string {
  return span ? `bytes ${span.start}-${span.end}/${size}` : `bytes */${size}`;
}

/**
 * Whether an If-Range still names this file: only then may a range of it be
 * served, else the whole file is - the range was of a version since replaced.
 * A date validator is never exact enough for R2's one-second times, so only
 * a matching strong etag counts.
 */
export function ifRangeHolds(ifRange: string | null, etag: string): boolean {
  if (ifRange === null) return true;
  const v = ifRange.trim();
  return !v.startsWith("W/") && v === etag;
}
