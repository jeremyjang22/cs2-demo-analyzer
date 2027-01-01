# The admin dashboard, and who may do what

A separate web app (`packages/admin`) at its own address, behind Cloudflare
Access. It shows how the site is used and by whom, how the demo runner is
doing, the API's health, and the database's size. It is also where you
decide who may do what: who can use the dashboard, and who may upload to the
site.

```
             Cloudflare Access (sign-in by email)
                      │
admin browser ──► admin Worker ──/api/admin/*──► API (internal/admin) ──► Postgres
                  packages/admin        ▲  verifies the Access token
                                        │  on every request (cfaccess)
site browser ───► site Worker ──/api/*──┘
                  packages/web    └─/api/events (views, errors): internal/telemetry
```

## Two sites, two kinds of account, no overlap

| | The site (`packages/web`) | The dashboard (`packages/admin`) |
|---|---|---|
| Who | players | the people who run it |
| Account | a Steam account | an email address |
| Sign-in | Steam, via the API (`sid` cookie) | Cloudflare Access, before the page loads |
| Roles | site roles: `uploader`, `pro-viewer` | admin roles: `owner`, `admin`, `observer` |
| Tables | `users`, `site_members` | `admins`, `admin_members` |

Nothing crosses between them:

- **Being signed in to the site counts for nothing on the dashboard.** The
  admin routes never read the `sid` cookie, and the API grants `/admin/*` no
  CORS. An admin request that says it comes from any origin but
  `ADMIN_ORIGIN` is refused.
- **The dashboard's Worker forwards only `/api/admin/*`.** Its address is not
  another way in to the site's routes (`worker/proxy.ts`).
- **A role is for one kind of account.** An admin role cannot be granted to a
  Steam account, nor a site role to an email. Two foreign keys in the
  database enforce this, as well as the code (`schema.sql`, `role_scope`).

Admins still *manage* site accounts. Granting a Steam account `uploader` is
done from the dashboard's Access tab, but the grant is data about a site
account, not a shared login.

### Why Cloudflare Access

Access stands in front of the whole dashboard, page and API. Nobody reaches
it without signing in there first, by a one-time code sent to an allowed
email, or by Google or GitHub if you add them. It is free for up to 50
users, and on the Cloudflare account the site already runs on. Nothing here
stores a password.

Access then adds a signed token (a JWT) to every request it lets through, in
`Cf-Access-Jwt-Assertion`. **The API checks the token itself**
(`api/internal/cfaccess`) and does not trust that a request came through
Access. Its Northflank hostname is public, so anyone can call it directly; a
header is just text. What they cannot do is sign a token with Cloudflare's
key. The check:

- RS256 only, never the token's choice of algorithm;
- against the team's published keys, cached for a day;
- `aud` must be this application's tag, so a token for another Access app on
  the same team is refused;
- `iss` must be the team, the token must not be expired, and it must carry an
  email (a service token does not).

A key the cache does not hold triggers one refetch, at most every 30 seconds.

Access decides who may **reach** the dashboard. The API's roles decide what
they may **do** there. Someone who passes Access but holds no admin role
sees "No access yet", with the command that would grant one.

## Roles and permissions (`packages/iam`)

A **permission** is one thing the code checks before letting someone do it.
Permissions are constants in `iam/permissions.go`, not rows. A permission the
code does not check would do nothing, so a row could only mislead.

| Permission | For | Lets someone |
|---|---|---|
| `dashboard.view` | admin | open the dashboard; read only |
| `demos.manage` | admin | change any demo's visibility, owner, kind, event, date, title, sample |
| `demos.add` | admin | upload demos from the dashboard - the pros' games - declared as they start |
| `pros.manage` | admin | add, change and remove the pros on the site's Pros page, and their Steam accounts |
| `jobs.manage` | admin | retry processing that failed |
| `members.manage` | admin | grant and revoke site roles on Steam accounts |
| `admins.manage` | admin | grant and revoke admin roles on admin accounts |
| `roles.manage` | admin | create, change and delete custom roles |
| `demos.upload` | site | upload demos (what the `uploaders` table was) |
| `pros.view` | site | see the pros' games: every demo whose visibility is `pros` |

A **role** is a named set of permissions for one kind of account; its scope
is set when it is made and never changes. Five are built in. They are defined
in the code and rewritten into the `roles` table each time the API starts
(`iam.Sync`), so a new permission reaches them without a migration:

| Role | For | Holds |
|---|---|---|
| `owner` | admin | `*`: every admin permission, including ones added later |
| `admin` | admin | everything except `roles.manage` (so `demos.add` and `pros.manage` too) |
| `observer` | admin | `dashboard.view` |
| `uploader` | site | `demos.upload` |
| `pro-viewer` | site | `pros.view` |

Roles you create are edited on the Access tab.

`pros.view` is the one permission the API does not check: the Worker does, on
every payload, from `access/viewers.json`, a list of who holds it that is
rewritten after every site role change (deployment.md, "Who sees a demo").
A change that could not rewrite it says so in the dashboard; until the next
publish the site goes by the old list, so after a revoke, run
`demo-catalog publish`.

**Nobody can hand out more than they hold.** Granting or revoking an admin
role, creating one, or changing one all need every permission involved
(`Set.Covers`). An admin can add observers and other admins. An admin cannot
make an owner, and cannot build a role that amounts to one. `*` is covered
only by `*`: holding every permission that exists today still does not let
you make an owner, whose role grows with each new permission. Site roles
carry nothing that works on the dashboard, so `members.manage` alone grants
them.

**The last owner cannot be removed.** Removing them would leave nobody able
to grant anything.

Permissions are read from the database on every request, never cached. A
revoke takes effect on the next click, on every API instance. Hiding a button
the viewer cannot use is a courtesy; every endpoint checks for itself.

### The first owner

Nobody can grant anything on the dashboard before an owner exists, so the
first owner is granted from the command line, with the database URL:

```sh
cd packages
go run ./demo-catalog grant you@example.com owner -note "me"
go run ./demo-catalog members        # admin accounts, then Steam accounts
go run ./demo-catalog roles          # what each role may do, and for whom
go run ./demo-catalog grant <steamid> uploader -note "who"
go run ./demo-catalog revoke <email|steamid> <role>
go run ./demo-catalog uploaders add <steamid>   # the old spelling, still works
```

An account with `@` in it is an admin account; anything else is a steamid.
The command line acts as `iam.CommandLine`, which may do anything. Whoever
holds the database URL could already do anything.

### Where the allowlist went

The `uploaders` table became the `uploader` site role in migration
`*_iam_telemetry`. Every row was copied into `site_members`. The table itself
stayed one more release, unread, because the deploy migrates before the new
image rolls out and the old revision read it meanwhile; `*_drop_uploaders`
dropped it in January 2027 (#6).

## Setting it up

Once, in this order. Until it is done the API logs "admin dashboard off" and
every admin route answers 503. The site is unaffected.

1. **Deploy the dashboard's Worker.** `deploy.yml` does it on `main`, to
   staging and then, approved, to production; each has its own Worker and
   its own Access application, set up the same way (`docs/staging.md`). It is the `cs2-demo-admin`
   Worker, at `cs2-demo-admin.<your account>.workers.dev` unless you give it
   a custom domain.
2. **Put Access in front of it.** In the Zero Trust dashboard, add a
   self-hosted Access application for that hostname. On workers.dev, Access
   can instead be turned on from the Worker's own Domains & Routes settings.
   Give it an Allow policy listing the emails that may sign in; the One-time
   PIN login method needs nothing else set up. If the Worker has preview URLs
   on, protect or disable them too. They would serve the page without
   Access, though its API calls would still be refused.
3. **Copy two values from Access:** the application's **AUD tag** (on the
   application's overview) and your **team domain**
   (`<team>.cloudflareaccess.com`, under Zero Trust settings).
4. **Give the API three variables** on Northflank:

   | Variable | Value |
   |---|---|
   | `ACCESS_TEAM` | `<team>` or `<team>.cloudflareaccess.com` |
   | `ACCESS_AUD` | the AUD tag |
   | `ADMIN_ORIGIN` | `https://cs2-demo-admin.<account>.workers.dev`, exactly as the browser shows it |

   The API refuses to start with only one of the first two, or with
   `ADMIN_ORIGIN` equal to `WEB_ORIGIN`.
5. **Grant yourself owner** with the email you sign in to Access with (above).

Adding an admin later is two steps: grant the role on the Access tab, and
add the address to the Access policy, unless the policy already lets them in
(an email domain, say). The Access tab's message says so after each grant.

## What the tabs read

| Tab | From |
|---|---|
| Overview | one number per question; each links to its tab |
| Usage | `events`: views per day in the reader's time zone, pages, demos, referring sites, devices |
| People | the site's Steam accounts: `users` ∪ `site_members`, with last activity from `events` and uploads from `demos` |
| Runner | `workers` (online = reported in within `worker.LeaseFor`), `jobs` (timings from `steps`), job logs from R2 |
| Telemetry | `api_metrics`, script errors from `events`, table sizes from `pg_class` |
| Demos | `demos` with 30-day views; editing is `demo-catalog set` plus a republish; above it, for `demos.add`, the upload box and your uploads |
| Pros | `pros` and `pro_accounts`, with the games each account is in from the rosters in `demos.summary`; for `pros.manage`, adding, changing and removing a pro |
| Access | admin accounts (`admins`, `admin_members`), Steam accounts with a site role (`site_members`), `roles`, the permission list |
| Audit log | `audit_log`: every change made here or by `demo-catalog`'s role commands, by admin email |

Every change is written with its audit entry in one transaction, so the log
cannot claim something that did not happen.

**Retry** puts a failed job back in the queue as if it had never run. It works
only while the upload is still in `incoming/`, which the bucket keeps for
seven days. After that the worker has nothing to fetch, and the page says the
demo has to be uploaded again.

**Uploading a pro's game** (Demos tab, `demos.add`). The site's Upload button
makes a demo private to the Steam account that sent it; a pro's game belongs
to no site account, so it is uploaded here instead, and declared as it
starts: visibility (default `pros`), kind, date, event, title - the owner only
for a `link` or `private` demo, which nobody could open without one. The row
is made already declared, with `uploaded_by_admin` set and no owner, and its
`demo.upload` audit entry goes in the same transaction. From there it is any
upload: the browser PUTs the file to R2, the same queue and worker process
it, and the publish keeps the declaration (`catalog.Publisher.Put`). Once it
is ready its row says whose pages it is on - the catalogued pros found in its
roster - and warns when there are none: a game uploaded for a pro not yet in
the catalogue lands on nobody's page until they are added on the Pros tab. A sample is chosen afterwards, on
the demo's row. A file already uploaded is the demo it already is: uploading
it again does not re-declare it.

Two things outside the code let the page send the file: its
Content-Security-Policy allows `connect-src https://*.r2.cloudflarestorage.com`
(`admin/worker/proxy.ts`), and each bucket's CORS lists the dashboard's
origin (`web/r2-cors.json`, `r2-cors.staging.json`, applied with `wrangler r2
bucket cors set` - deployment.md). Without the second, the PUT fails in the
browser with "storage refused this page".

**The pros** (Pros tab, `pros.manage`). A pro is a name, a slug - in their
page's address and in every index entry, so fixed once made - an optional
team, and every Steam account they play on, each account one pro's. Which
games are theirs is never stored: the index is matched against the accounts
each time it is generated, so adding a pro, or an alternate account, puts
the games they were already in on their page at once. The tab counts each
account's games so one typed wrong shows as "no games". Removing a pro takes
their section off the Pros page and nothing else: their games stay, and stay
on any other pro's page. Each change is audited (`pro.add`, `pro.update`,
`pro.remove`) and republishes the index.

**Demo and pro edits** regenerate `data/index.json` from the database -
the demos, and the pro catalogue, which the index carries beside them so the
site reads both from one file. That needs the bucket keys; a server without
them shows the catalogue and the pros but no Edit buttons.

## Telemetry (`api/internal/telemetry`)

**Page views and script errors** come from the site's page
(`web/src/telemetry.ts`), one beacon per route change, to `POST /api/events`.
They come from the page rather than the Worker because the app changes views
without reloading, so the Worker never sees most of them. A crawler that
runs no script reports nothing, and automated browsers (`navigator.webdriver`)
are skipped. The dashboard reports nothing about itself.

What is stored is deliberately thin:

- the view, and the demo if there is one
- the referring *host*, never the full URL
- phone or desktop, by screen width
- a random visitor id from localStorage

No IP address and no user agent are stored. The account comes from the
session cookie on the server, never from the request body. Malformed fields
are dropped. Each visitor is limited to 120 events a minute, and everyone
together to 3,000.

**API requests** are counted in memory per minute, route (the mux pattern,
e.g. `GET /uploads/{id}/complete`, not the path) and status, then written once
a minute. Several instances add into the same row. Latency is kept as a
histogram (`telemetry.Bounds`), because a p95 cannot be averaged but can be
added up. That means the dashboard's percentiles are upper estimates, to the
bucket. Health checks are not counted.

**Retention:** events are kept 180 days, `api_metrics` 90 days. The API prunes
every six hours. Supabase's free plan is 500 MB; the Telemetry tab shows how
close the database is.

## Checking it locally

There is no Cloudflare Access on localhost. Instead the API takes every admin
request to come from `ADMIN_DEV_EMAIL`. It refuses to start with that set
unless `ADMIN_ORIGIN` is on localhost and Access is not configured, so it
cannot be left on in production.

```sh
# packages/api/.env
ADMIN_DEV_EMAIL=you@example.com

cd packages && go run ./demo-catalog grant you@example.com owner
cd .. && ./scripts/dev.sh --admin    # API, site on :5173, dashboard on :5180
```

The database tests cover every query here
(`TEST_DATABASE_URL=<throwaway, migrated> go test -p 1 ./iam ./api/internal/admin`),
and CI runs them in the `migrations` workflow against Postgres 17. The token
check is tested against a generated key pair, forgeries included
(`api/internal/cfaccess`).
