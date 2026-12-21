"""Check a deploy from the outside, the way a browser would see it.

Run by .github/workflows/deploy-to.yml after the API and both Workers are out,
once for staging and once for production:

  python3 smoke.py --sha <commit> --site https://... --admin https://...

The API itself has already been checked by then (the deploy waits for /health
to report this commit). What is left is the part only a request through the
Workers proves: that each Worker went out, points at the right API, and that
the dashboard's API is closed to someone Cloudflare Access did not sign in.

A page behind Access answers a redirect to <team>.cloudflareaccess.com, and
that counts as up - CI has no login. With a service token (CF_ACCESS_CLIENT_ID
and CF_ACCESS_CLIENT_SECRET, optional) Access lets the requests through and
the checks behind it run too. A service token carries no email, so the API
still refuses the dashboard's routes to it, which is itself checked.

Standard library only, so the step needs no install. Exits non-zero, with a
GitHub annotation per failure, if anything is wrong.
"""

import argparse
import json
import os
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

OPEN, ACCESS, BAD = "open", "behind Access", "bad"


def gate(status: int, location: str | None) -> str:
    """What a response to a page request says about the page: served, held
    by Access, or neither."""
    if 200 <= status < 300:
        return OPEN
    if status in (301, 302, 303, 307, 308) and location:
        host = urllib.parse.urlparse(location).hostname or ""
        if host.endswith(".cloudflareaccess.com"):
            return ACCESS
    return BAD


def health_problem(status: int, body: str, sha: str) -> str | None:
    """Why /api/health through the site's Worker is wrong, or None. It must be
    THIS commit answering: the Worker could be pointed at the other
    environment's API, which is healthy too."""
    if status != 200:
        return f"answered {status}"
    try:
        h = json.loads(body)
    except ValueError:
        return "did not answer JSON"
    if h.get("database") != "ok":
        return f"database is {h.get('database')!r}"
    if h.get("version") != sha:
        return f"is version {h.get('version')!r}, not {sha} - the Worker points at another API?"
    return None


def index_problem(status: int, body: str) -> str | None:
    """Why /data/index.json is wrong, or None. An empty list is fine: a fresh
    bucket has nothing published, and a signed-out viewer sees only samples."""
    if status != 200:
        return f"answered {status}"
    try:
        demos = json.loads(body).get("demos")
    except (ValueError, AttributeError):
        return "did not answer a JSON object"
    if not isinstance(demos, list):
        return "has no demos list"
    return None


def admin_api_problem(status: int) -> str | None:
    """Why the dashboard's API answer to an unsigned request is wrong, or None.
    401 or 403 is the token check working; 503 is the dashboard not yet set up
    on this API (ACCESS_TEAM unset), which is safe. Anything that succeeds
    means the admin API answered someone Access never signed in."""
    if status in (401, 403, 503):
        return None
    if 200 <= status < 300:
        return f"answered {status} to a request with no Access login: THE ADMIN API IS OPEN"
    return f"answered {status}"


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        return None


def fetch(url: str, headers: dict) -> tuple[int, str | None, str]:
    """Status, Location and body, without following redirects. Retries a
    request that never got an answer: a Worker can take a few seconds to be
    everywhere after a deploy, and the API scales to zero."""
    opener = urllib.request.build_opener(NoRedirect)
    req = urllib.request.Request(url, headers={
        # Cloudflare turns away Python's default user agent.
        "User-Agent": "cs2-demo-analyzer-ci (smoke check)",
        **headers,
    })
    last = None
    for attempt in range(5):
        try:
            with opener.open(req, timeout=20) as res:
                return res.status, res.headers.get("location"), res.read().decode("utf-8", "replace")
        except urllib.error.HTTPError as e:
            return e.code, e.headers.get("location"), e.read().decode("utf-8", "replace")
        except (urllib.error.URLError, TimeoutError) as e:
            last = e
            time.sleep(3 * (attempt + 1))
    raise SystemExit(f"::error::{url} never answered: {last}")


def page(url: str, headers: dict, wait: float = 120) -> tuple[int, str]:
    """Status and gate for a page, waiting while it is not up yet. A Worker
    deployed for the first time takes a minute or so before its workers.dev
    address answers; until then Cloudflare says 404 (error code 1042). On
    2026-12-21 the first staging deploy failed on exactly that, and the page
    was serving by the time anyone looked."""
    deadline = time.monotonic() + wait
    while True:
        status, location, _ = fetch(url, headers)
        g = gate(status, location)
        if g != BAD or time.monotonic() > deadline:
            return status, g
        print(f"{url} answered {status}; a new Worker can take a minute to be reachable, retrying")
        time.sleep(10)


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--sha", required=True)
    ap.add_argument("--site", required=True)
    ap.add_argument("--admin", required=True)
    args = ap.parse_args()

    headers = {}
    if os.environ.get("CF_ACCESS_CLIENT_ID") and os.environ.get("CF_ACCESS_CLIENT_SECRET"):
        headers = {
            "CF-Access-Client-Id": os.environ["CF_ACCESS_CLIENT_ID"],
            "CF-Access-Client-Secret": os.environ["CF_ACCESS_CLIENT_SECRET"],
        }

    failures = []

    def check(name: str, problem: str | None) -> None:
        if problem:
            failures.append(f"{name} {problem}")
            print(f"::error::{name} {problem}")
        else:
            print(f"ok: {name}")

    site, admin = args.site.rstrip("/"), args.admin.rstrip("/")

    status, site_page = page(site + "/", headers)
    check(f"{site}/", f"answered {status}" if site_page == BAD else None)
    if site_page == OPEN:
        status, _, body = fetch(site + "/api/health", headers)
        check(f"{site}/api/health", health_problem(status, body, args.sha))
        status, _, body = fetch(site + "/data/index.json", headers)
        check(f"{site}/data/index.json", index_problem(status, body))
    else:
        print(f"note: {site} is behind Access; checked the API directly instead")

    status, admin_page = page(admin + "/", headers)
    check(f"{admin}/", f"answered {status}" if admin_page == BAD else None)
    if admin_page == OPEN:
        if not headers:
            # Before Access is set up the page is served to anyone. The API
            # still refuses them (checked next), so this is a reminder rather
            # than a failure: the first deploy has to happen before Access can
            # be pointed at the Worker at all.
            print(f"::warning::{admin} is not behind Cloudflare Access yet (docs/admin.md, Setting it up)")
        status, _, _ = fetch(admin + "/api/admin/me", headers)
        check(f"{admin}/api/admin/me", admin_api_problem(status))

    if failures:
        print(f"{len(failures)} check(s) failed")
        return 1
    print("every check passed")
    return 0


if __name__ == "__main__":
    sys.exit(main())
