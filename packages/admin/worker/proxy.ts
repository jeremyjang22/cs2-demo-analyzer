/**
 * What the dashboard's Worker forwards to the API, and what it says about
 * the page it serves. Pure, so the decisions are tested apart from workerd.
 */

/**
 * The API path for a request path, or null if this Worker does not forward
 * it. Only the admin API: the site's own routes - its Steam sign-in, /me,
 * uploads - are the site's business, and the dashboard's address is not
 * another way in to them.
 */
export function apiPath(pathname: string): string | null {
  if (!pathname.startsWith("/api/admin/")) return null;
  const rest = pathname.slice("/api".length);
  // A path that climbs back out ("/api/admin/../me") is refused rather than
  // trusted to be normalised the same way at every hop.
  if (rest.split("/").some(climbs)) return null;
  return rest;
}

function climbs(segment: string): boolean {
  try {
    const d = decodeURIComponent(segment);
    return d === "." || d === "..";
  } catch {
    return true; // malformed escapes are not worth guessing about
  }
}

/**
 * Headers for the dashboard's own pages. The page shows other people's
 * data and changes who may do what, so it is locked down further than the
 * site: nothing loads from anywhere but here (Steam avatars excepted), nothing
 * is sent anywhere but here and the upload bucket, it cannot be framed, and it
 * says nothing about itself to the sites it links to.
 */
export const PAGE_HEADERS: Record<string, string> = {
  "content-security-policy": [
    "default-src 'self'",
    // The upload box hashes the file with WebAssembly (hash-wasm). A browser
    // will not compile WebAssembly under 'self' alone; 'wasm-unsafe-eval'
    // allows that and nothing else - JavaScript eval stays refused.
    "script-src 'self' 'wasm-unsafe-eval'",
    // React sets style attributes (chart bars, meters); no stylesheets
    // come from anywhere else.
    "style-src 'self' 'unsafe-inline'",
    "img-src 'self' data: https://*.steamstatic.com",
    // An upload goes from the browser straight to R2 (src/upload.ts), with a
    // presigned URL good for one object: the bucket's S3 host is the only
    // other place this page may send anything.
    "connect-src 'self' https://*.r2.cloudflarestorage.com",
    "frame-ancestors 'none'",
    "base-uri 'none'",
    "form-action 'self'",
    "object-src 'none'",
  ].join("; "),
  "x-frame-options": "DENY",
  "referrer-policy": "no-referrer",
  "x-content-type-options": "nosniff",
  "x-robots-tag": "noindex, nofollow",
};
