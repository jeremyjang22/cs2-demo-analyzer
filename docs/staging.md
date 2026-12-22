# Staging

A second copy of the whole site, so a change is seen working before it
reaches anyone. Every push to `main` goes to staging first. Production waits
until you press **Approve**.

```
push to main
   │
   ├─ test-go ─► image ──────┐
   ├─ build-web ─────────────┼─► staging ──► checks ──► [ Approve ] ──► production ──► checks
   └─ build-admin ───────────┘        same image, same bundles
```

`.github/workflows/deploy.yml` runs it, and `deploy-to.yml` holds the steps
both environments share: migrate, roll out the API, wait for that commit to
answer `/health`, publish both Workers, then `.github/scripts/smoke.py` checks
from outside. Everything is built once. Production runs the image and bundles
staging just ran, not a rebuild.

## What each environment is

| | Production | Staging |
|---|---|---|
| Site | `cs2-demo-analyzer.jeremy-jang.workers.dev` | `cs2-demo-analyzer-staging.jeremy-jang.workers.dev` |
| Dashboard | `cs2-demo-admin.jeremy-jang.workers.dev` | `cs2-demo-admin-staging.jeremy-jang.workers.dev` |
| API (Northflank, project `cs2-demo-analyzer`) | service `api` | service `api-staging` |
| Database (Supabase) | the production project | a second project |
| Demo bucket (R2) | `cs2-demo-payloads` | `cs2-demo-payloads-staging` |
| Demo worker (on the owner's PC) | task `cs2-demo-worker` | task `cs2-demo-worker-staging` |
| Session key, Access apps | its own | its own |
| GitHub environment | `production`, with a required reviewer | `staging`, none |

Nothing is shared between the two except the code. A login on one does not
work on the other, and nothing done on staging reaches the real database or
bucket. Staging is closed to strangers by Cloudflare Access, the site as
well as the dashboard. Steam sign-in still works behind it.

**The staging site's Worker config is `env.staging`** in each
`wrangler.jsonc`. Wrangler copies neither vars nor bindings into an env, so
both are written out again there; a binding left out would silently read
nothing.

**Secrets are passed by name** (`STAGING_DATABASE_URL_MIGRATIONS`, not a
`staging` environment secret called `DATABASE_URL_MIGRATIONS`). With shared
names, a staging secret left unset would fall back to the repository's
production one, and staging would migrate the real database, unapproved.

## Approving, and what can go wrong

The run page (Actions → deploy) shows **Review deployments** once staging
has passed. Open staging, try what changed, then approve or reject.

- **No required reviewer means no deploy.** If the `production` environment
  loses its reviewer rule, GitHub stops waiting, so the production job checks
  for the rule itself and stops before touching anything.
- **Only one deploy runs per environment at a time.** If several runs pile up
  waiting for approval, approve the newest and reject the rest: approving an
  older one after a newer one would put the older code back.
- **Run by hand on a branch** (Actions → deploy → Run workflow), it deploys
  that branch to staging and stops. Production only ever takes `main`. A
  branch's migration stays applied to staging even if the branch is dropped.
  To start staging over, reset its database (below).
- **Rolling back** is **Re-run all jobs** on an older run. It goes through
  staging and the approval again. Migrations only go forward, so undoing one
  is a new migration, not a re-run.
- **Staging's database pauses after a week with no activity** (Supabase's
  free plan). The next deploy then fails at "migrate the database". Restore
  it from the Supabase dashboard and re-run. Production waits behind staging,
  so a paused staging also holds up a production fix.

## Setting it up

Once. Nothing is deployed until the pipeline is on `main`, so these steps can
happen in any order before the merge, except where noted.

### 1. Supabase: a second project

New project, **in the same region as the production project (`us-east-2`, East US (Ohio))**. Untick *Enable
Data API*, as for production (`docs/deployment.md`). Keep the database password.

The free plan allows **two active projects across every organization where
you are an owner or admin**, and paused ones do not count (Organization →
Projects). Copy **Connect → Session pooler**, port 5432.

### 2. Northflank: the `api-staging` service

In the same project as `api`, so its address follows the same pattern:
**Add new → Service → Deployment service**, named exactly `api-staging`.

- Image: `ghcr.io/jeremyjang22/cs2-demo-analyzer/api:<a commit on main>`, any
  recent one. The pipeline replaces it on the first run.
- Port 8080, HTTP, public, health check `GET /health`.
- Check its public address is `https://p01--api-staging--vhddqzfzn725.code.run`.
  If it differs, change it in `deploy.yml` and both `wrangler.jsonc` files.
- Variables, the same list as production (`docs/deployment.md`) with staging values:

  | Variable | Staging value |
  |---|---|
  | `DATABASE_URL` | the staging session pooler URL |
  | `SESSION_KEY` | a **new** `openssl rand -hex 32`, not production's |
  | `PUBLIC_URL` | `https://cs2-demo-analyzer-staging.jeremy-jang.workers.dev/api` |
  | `WEB_ORIGIN` | `https://cs2-demo-analyzer-staging.jeremy-jang.workers.dev` |
  | `ADMIN_ORIGIN` | `https://cs2-demo-admin-staging.jeremy-jang.workers.dev` |
  | `PORT` | `8080` |
  | `R2_*` | the staging bucket's token (step 3), `R2_BUCKET=cs2-demo-payloads-staging` |
  | `STEAM_API_KEY` | optional; production's key works here too |
  | `ACCESS_TEAM`, `ACCESS_AUD` | after step 5 |

The free plan's two services are now `api` and `api-staging`; the team's
billing page shows the plan. Moving demo processing onto Northflank later
(`docs/uploads.md`) needs a paid plan or another host.

### 3. Cloudflare: bucket, key, Worker secret

```sh
cd packages/web
npx wrangler r2 bucket create cs2-demo-payloads-staging
npx wrangler r2 bucket cors set cs2-demo-payloads-staging --file r2-cors.staging.json
npx wrangler r2 bucket lifecycle add cs2-demo-payloads-staging abandoned-uploads incoming/ --expire-days 7
npx wrangler secret put SESSION_KEY --env staging   # staging's key, from step 2
```

Then **R2 → Manage API tokens → Create Account API token**: Object Read &
Write on `cs2-demo-payloads-staging` only. Its keys go to the staging API
(step 2) and to `packages/api/.env.staging` (step 6).

### 4. GitHub: the approval rule and one secret

- **Settings → Environments → production → Required reviewers**: add
  yourself. Free on a public repository. Optionally, **Deployment branches →
  Selected branches → `main`**.
- **Settings → Secrets and variables → Actions → New repository secret**:
  `STAGING_DATABASE_URL_MIGRATIONS`, the staging session pooler URL ending in
  `?search_path=public&sslmode=require`.

`NORTHFLANK_API_KEY`, `CLOUDFLARE_API_TOKEN` and `CLOUDFLARE_ACCOUNT_ID` are
shared. The rest of staging's settings live in `deploy.yml` and the
`wrangler.jsonc` files, because none of them are secret.

### 5. Access, after the first staging deploy

Access is pointed at a Worker, so the Workers have to exist first. Once the
first run has deployed staging:

- **Both staging Workers**: Settings → Domains & Routes → workers.dev → enable
  Cloudflare Access, with an Allow policy listing your email. Do the same for
  preview URLs, or turn them off.
- From the **dashboard's** Access application, copy the AUD tag and your team
  domain, and set `ACCESS_TEAM` and `ACCESS_AUD` on `api-staging`
  (`docs/admin.md`, *Setting it up*).
- Optional: a **service token** (Zero Trust → Access → Service auth), added to
  both staging applications' policies with a Service Auth rule, saved as the
  `STAGING_ACCESS_CLIENT_ID` and `STAGING_ACCESS_CLIENT_SECRET` repository
  secrets. With it, the post-deploy checks go through Access to the pages
  behind it. Without it they check the API directly and that Access is in
  the way.

### 6. Owner and sample demos

`packages/api/.env.staging` (gitignored, like `.env`):

```sh
DATABASE_URL=<staging session pooler URL>
R2_ACCOUNT_ID=<the Cloudflare account id>
R2_ACCESS_KEY_ID=<staging token>
R2_SECRET_ACCESS_KEY=<staging token>
R2_BUCKET=cs2-demo-payloads-staging
```

```sh
cd packages
go run ./demo-catalog grant -env api/.env.staging you@example.com owner
cd web && npm run upload-data -- --staging     # the samples; or name demos
cd .. && go run ./demo-worker -env api/.env.staging -once   # process staging's uploads, once
```

To have staging uploads processed on their own, install staging's worker
beside production's (docs/demo-worker.md), from the checkout the production
worker is built from:

```powershell
.\scripts\worker\install-worker.ps1 -Environment staging -EnvFile <path>\packages\api\.env.staging
```

`upload-data --staging` refuses to run if a database or R2 variable set in
the shell would override the file, or if `.env.staging` holds production's
database. Without names, it publishes only the demos marked `sample`.

## Starting staging over

Staging's data is disposable. To reset it, in the Supabase SQL editor:
`DROP SCHEMA public CASCADE; CREATE SCHEMA public;`, on the **staging**
project. Then re-run the last deploy, which migrates the empty database, and
redo step 6.
