/**
 * The edge in front of everything: one origin serving three things.
 *
 *   /api/*   →  proxied to the Go API on Northflank
 *   /data/*  →  demo payloads out of R2
 *   /*       →  the built SPA, from Workers static assets
 *
 * The proxy is not a convenience. The API sets its session cookie with
 * SameSite=Lax, and Steam login finishes with a cross-site redirect from
 * steamcommunity.com back to us — on a Lax cookie a browser sends that only
 * when the request lands on the same site that set it. Point the browser
 * straight at the Northflank hostname and login silently fails to stick, with
 * nothing in any log to say why. Behind this Worker the cookie is first-party
 * and the whole class of problem disappears, CORS included.
 *
 * The same first-party cookie is what lets /data/* be access-controlled here:
 * every payload request carries the session, and access.ts decides.
 */

import { cacheControl, canOpen, demoOfKey, indexFor, parseIndex, prosViewers, type Index, type Viewer } from "./access";
import { contentRange, ifRangeHolds, parseRange, resolveRange, type Span } from "./range";
import { viewerOf } from "./session";

interface Env {
  /** Static assets binding, populated by wrangler from `dist/`. */
  ASSETS: Fetcher;
  /** Demo payloads. Optional so a deploy works before the bucket has anything. */
  DEMOS?: R2Bucket;
  /** Origin of the API on Northflank, e.g. https://api--x.code.run */
  API_ORIGIN: string;
  /**
   * The API's SESSION_KEY, set with `wrangler secret put SESSION_KEY`. Needed
   * to read who is signed in. Optional so a Worker without it still deploys -
   * it then serves public demos only, which is the safe way to be wrong.
   */
  SESSION_KEY?: string;
}

export default {
  async fetch(request: Request, env: Env): Promise<Response> {
    const url = new URL(request.url);

    if (url.pathname === "/api" || url.pathname.startsWith("/api/")) {
      return proxyToApi(request, url, env);
    }
    if (url.pathname.startsWith("/data/")) {
      return serveDemo(request, url, env);
    }
    return env.ASSETS.fetch(request);
  },
} satisfies ExportedHandler<Env>;

/**
 * Forward a request to the API, minus the /api prefix.
 *
 * `redirect: "manual"` is load-bearing twice over. Both the Steam login kickoff
 * and the post-callback bounce answer with a 302 the BROWSER has to follow —
 * one to steamcommunity.com, one back to the app. Left on the default the
 * Worker would chase them itself and hand back Steam's HTML as if it were our
 * response.
 */
async function proxyToApi(request: Request, url: URL, env: Env): Promise<Response> {
  if (!env.API_ORIGIN) {
    return json({ error: "API_ORIGIN is not configured on this Worker" }, 503);
  }

  const target = new URL(env.API_ORIGIN);
  // "/api/me" → "/me"; bare "/api" → "/".
  target.pathname = url.pathname.slice("/api".length) || "/";
  target.search = url.search;

  const headers = new Headers(request.headers);
  // The API is behind this Worker, so its own view of Host is meaningless.
  // Hand it the public host instead: anything it builds a URL from — and the
  // Steam realm check in particular — has to agree with what the browser used.
  headers.set("Host", target.host);
  headers.set("X-Forwarded-Host", url.host);
  headers.set("X-Forwarded-Proto", url.protocol.replace(":", ""));

  const upstream = new Request(target, {
    method: request.method,
    headers,
    body: request.method === "GET" || request.method === "HEAD" ? undefined : request.body,
    redirect: "manual",
  });

  try {
    return await fetch(upstream);
  } catch (err) {
    // Northflank scales to zero; a cold start that outruns the edge timeout
    // should read as "try again", not as a broken deploy.
    return json({ error: "api unreachable", detail: String(err) }, 502);
  }
}

/**
 * Serve a demo payload from R2, to whoever is allowed to see it.
 *
 * The key is the request path with its leading slash removed, so an object
 * stored at `data/nukepug/movement.json` answers `/data/nukepug/movement.json`
 * — the same URL the app already fetches in local dev, where Vite serves it
 * off disk from `public/`. Nothing in the app has to know which it is talking
 * to. (Local dev therefore has no access control at all: those are files on
 * your own disk.)
 *
 * Access comes from data/index.json (see access.ts). The index itself is
 * answered per viewer - filtered to what they may see - and anything inside a
 * demo's folder is served only if that demo's entry allows it. A demo someone
 * may not open answers exactly like one that does not exist, so the names of
 * private demos are not discoverable by guessing.
 *
 * A Range request (a video seeking) gets 206 and exactly the bytes asked for,
 * or 416 when the range is past the end - after the access check, like any
 * other request (range.ts).
 */
async function serveDemo(request: Request, url: URL, env: Env): Promise<Response> {
  if (!env.DEMOS) {
    return json({ error: "no demo bucket bound to this Worker" }, 503);
  }

  const key = decodeURIComponent(url.pathname.slice(1));
  const id = await viewerOf(request.headers.get("cookie"), env.SESSION_KEY);
  const [index, pros] = await Promise.all([readIndex(env.DEMOS), readProsViewers(env.DEMOS, id)]);
  const entries = index.demos;
  const viewer: Viewer | null = id === null ? null : { id, pros };

  if (key === "data/index.json") {
    return new Response(JSON.stringify(indexFor(index, viewer)), {
      headers: {
        "content-type": "application/json; charset=utf-8",
        // Different for every viewer, and changes the moment they sign in or
        // out, so a cached copy is always potentially someone else's list.
        "cache-control": "private, no-store",
      },
    });
  }

  const demo = demoOfKey(key);
  const entry = demo === null ? undefined : entries.find((e) => e.name === demo);
  if (!canOpen(entry, viewer)) {
    return json({ error: `no such demo payload: ${key}` }, 404);
  }

  // The size is needed to answer a range exactly - a range past the end is
  // 416, one running over it is cut short - so a range request asks R2 for
  // the file's metadata first. Whole-file requests skip that.
  let span: Span | null = null;
  const asked = parseRange(request.headers.get("range"));
  if (asked) {
    const head = await env.DEMOS.head(key);
    if (head === null) {
      return json({ error: `no such demo payload: ${key}` }, 404);
    }
    if (ifRangeHolds(request.headers.get("if-range"), head.httpEtag)) {
      span = resolveRange(asked, head.size);
      if (span === null) {
        return new Response(null, {
          status: 416,
          headers: { "content-range": contentRange(null, head.size), "accept-ranges": "bytes" },
        });
      }
    }
  }

  const object = await env.DEMOS.get(key, {
    onlyIf: request.headers,
    range: span ? { offset: span.start, length: span.end - span.start + 1 } : undefined,
  });

  if (object === null) {
    return json({ error: `no such demo payload: ${key}` }, 404);
  }

  const headers = new Headers();
  object.writeHttpMetadata(headers);
  headers.set("etag", object.httpEtag);
  // The etag lets a browser revalidate without refetching megabytes; how long
  // it may skip asking at all depends on whether anyone could lose access.
  // `private` for anything a signed-out visitor may not open: a shared cache
  // must never hand a demo that needed a session to the next person who asks
  // for the same URL without one.
  headers.set("cache-control", cacheControl(entry));
  if (!headers.has("content-type")) {
    headers.set("content-type", "application/json; charset=utf-8");
  }
  headers.set("accept-ranges", "bytes");

  // A body is absent when the conditional request matched (304) or on HEAD.
  const body = "body" in object ? object.body : null;
  if (body === null) {
    return new Response(null, { status: 304, headers });
  }
  if (span) {
    headers.set("content-range", contentRange(span, object.size));
    headers.set("content-length", String(span.end - span.start + 1));
    return new Response(body, { status: 206, headers });
  }
  return new Response(body, { headers });
}

/**
 * Every published demo with its access fields, and the pro catalogue. Read on
 * each request rather than cached in the isolate: it is a few kilobytes, and
 * a cached copy would keep serving a demo for minutes after it was made
 * private.
 *
 * No index, or one that does not parse, is empty - every demo then reads as
 * unpublished, which is the closed way to fail.
 */
async function readIndex(bucket: R2Bucket): Promise<Index> {
  const object = await bucket.get("data/index.json");
  if (object === null) return parseIndex(null);
  try {
    return parseIndex(await object.json());
  } catch {
    return parseIndex(null);
  }
}

/**
 * Whether this account may see the pros' demos, from access/viewers.json
 * (catalog.ViewersKey). Read per request, like the index, so a revoke takes
 * effect on the next one. Signed out, not read at all. No file, or one that
 * does not parse, lets nobody through.
 */
async function readProsViewers(bucket: R2Bucket, id: string | null): Promise<boolean> {
  if (id === null) return false;
  const object = await bucket.get("access/viewers.json");
  if (object === null) return false;
  try {
    return prosViewers(await object.json()).has(id);
  } catch {
    return false;
  }
}

function json(payload: unknown, status: number): Response {
  return new Response(JSON.stringify(payload), {
    status,
    headers: { "content-type": "application/json; charset=utf-8" },
  });
}
