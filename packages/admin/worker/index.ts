/**
 * The admin dashboard's edge. A separate Worker from the site's, at its own
 * address, with Cloudflare Access in front of the whole of it: nobody gets
 * this far, page or API, without signing in there first.
 *
 *   /api/admin/*  →  the Go API, which verifies the Access token itself
 *   /api/*        →  refused: the site's routes are not reached from here
 *   /*            →  the built dashboard, with strict security headers
 *
 * Access puts its token on every request it lets through, in the
 * Cf-Access-Jwt-Assertion header; forwarding the request's headers carries
 * it to the API. Cookies are dropped on the way: the API does not use them
 * for the dashboard, and Access's own cookie has no business leaving
 * Cloudflare.
 */

import { apiPath, PAGE_HEADERS } from "./proxy";

interface Env {
  ASSETS: Fetcher;
  /** Origin of the API on Northflank, e.g. https://api--x.code.run */
  API_ORIGIN: string;
}

export default {
  async fetch(request: Request, env: Env): Promise<Response> {
    const url = new URL(request.url);
    if (url.pathname === "/api" || url.pathname.startsWith("/api/")) {
      const path = apiPath(url.pathname);
      if (path === null) return json({ error: "not an admin API route" }, 404);
      return proxy(request, url, path, env);
    }
    const res = await env.ASSETS.fetch(request);
    const out = new Response(res.body, res);
    for (const [k, v] of Object.entries(PAGE_HEADERS)) out.headers.set(k, v);
    return out;
  },
} satisfies ExportedHandler<Env>;

async function proxy(request: Request, url: URL, path: string, env: Env): Promise<Response> {
  if (!env.API_ORIGIN) return json({ error: "API_ORIGIN is not configured on this Worker" }, 503);
  const target = new URL(env.API_ORIGIN);
  target.pathname = path;
  target.search = url.search;

  const headers = new Headers(request.headers);
  headers.delete("cookie");
  headers.set("Host", target.host);
  headers.set("X-Forwarded-Host", url.host);
  headers.set("X-Forwarded-Proto", url.protocol.replace(":", ""));

  try {
    return await fetch(new Request(target, {
      method: request.method,
      headers,
      body: request.method === "GET" || request.method === "HEAD" ? undefined : request.body,
      redirect: "manual",
    }));
  } catch (err) {
    // Northflank scales to zero; a cold start that outruns the edge timeout
    // should read as "try again", not as a broken deploy.
    return json({ error: "api unreachable", detail: String(err) }, 502);
  }
}

function json(body: unknown, status: number): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "content-type": "application/json; charset=utf-8", "cache-control": "no-store" },
  });
}
