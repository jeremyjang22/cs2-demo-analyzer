# CLAUDE.md

Guidance for Claude Code (claude.ai/code) working in this repository. Written
so someone seeing the project for the first time can be useful in it.

## What this is

A tool for watching Counter-Strike 2 matches back on a top-down map. You give
it a `.dem` file — the replay CS2 records — and it turns that into a web page
where you can scrub through the match and see where everyone was, what they
were holding, where they shot, and where they died.

The whole project is one idea repeated: **a big unreadable file becomes a
smaller readable one, in stages, and each stage writes its result to disk.**

```
data/foo.dem            670 MB   the recording CS2 made
   │  demo-export (Go) ──── -csv ───►  out/foo/   19 MB  11 CSVs + manifest.json
   ▼                                   (round-collector writes the same folder)
public/data/foo/         2.3 MB  movement.json, analytics.json, rounds.json, keys.json
   │  fetched by the browser
   ▼
packages/web                     the page that draws it
```

`demo-export` parses once and builds the payload as the rounds stream past, in
about ten seconds a match. The CSV folder is the stage for notebooks and for
re-exporting without re-parsing; until November 2026 it was the only route,
with Python building the payload from it. The Go builder (`packages/payload`)
replaced that only after matching the Python's output exactly on every demo to
hand — `TestMatchesPythonExport` keeps it that way.

Every CSV folder carries a `manifest.json` beside the CSVs holding the
schema version, a row count per table, and the full column list of each — read
it first when you are unsure what a run produced, rather than opening a 19 MB
CSV. Note that `ticks.csv` is written **gzipped**, so it is `zcat`, not `head`.

**The one rule: Go writes files, and nothing calls back.** The parser does not
know the website exists. The website never opens a `.dem`. Every arrow above is
a file being written and later read by something else. That is what lets you
change the viewer without touching the parser, and query the same data from a
notebook.

## Layout

| Path | What lives there |
|---|---|
| `packages/collector/` | Go. Reads a `.dem` and hands each round to a sink. The parsing core. `csvsink` writes the CSV folder; `csvsource` reads one back as the same rounds. |
| `packages/payload/` | Go. Builds `movement.json` from rounds, as a sink — from a `.dem` or a CSV folder alike. |
| `packages/export/` | Go. The build itself: a demo (or a CSV folder) to `movement.json` + `analytics.json` + `rounds.json` + `keys.json`. What both commands below run. |
| `packages/rounds/` | Go. Builds `rounds.json`, as a sink: every player's every round, labelled (side, spawn, buys, opening duel, kills, death) with its route at 4 Hz. What a pro's Rounds tab reads, one file a game, combined in the browser (`web/src/rounds.ts`). |
| `packages/demo-export/` | Go. A demo to the web app in one step from a terminal: the build, `info.json`, optionally published. |
| `packages/worker/`, `packages/demo-worker/` | Go. Processes uploads: claims jobs from the queue, builds each in a child process, publishes it. On the owner's PC at login. See `docs/demo-worker.md`. |
| `packages/catalog/` | Go. The list of demos the site shows: a `demos` row each in Postgres, and `data/index.json` generated from the rows - with the pro catalogue (`pros`, `pro_accounts`) beside them. Ports `index-demos`' measured fields; `testdata/` pins the two languages together. |
| `packages/demo-catalog/` | Go. Command-line wrapper around catalog: list, put, set, unlist, publish, and roles (`grant`, `revoke`, `members`). |
| `packages/iam/` | Go. Who may do what: permissions (constants), roles (rows, four built in), grants - admin roles to email accounts, site roles to Steam accounts, never crossed. The API checks it on every request; `demo-catalog grant` makes the first owner. See `docs/admin.md`. |
| `packages/store/` | Go. The R2 bucket through its S3 API. `envfile` beside it reads `packages/api/.env` for commands. |
| `packages/round-collector/` | Go. Command-line wrapper around the collector that writes the CSV folder alone. |
| `packages/analytics/` | Go. Match statistics from one demo or many: weapon kills, opening kills, clutches, X-vs-Y conversion. |
| `packages/demo-analytics/` | Go. Command-line wrapper around analytics. |
| `packages/clip-list/` | Go. Picks moments worth recording (openings, multikills, clutches) and writes them as clip lists for the recording laptop. See `docs/clip-capture.md`. |
| `packages/keys/` | Go. Builds `keys.json`, as a sink: the keys each player held each round (WASD, walk, crouch, jump, both mouse buttons) as spans, for the POV view's keys overlay. **Recorded** from the user commands (schema 1.7) where the demo has them, else **inferred** from movement, and labelled so. Loaded only when a round plays. |
| `packages/recording/` | Go. How a POV clip is recorded, as numbered profiles (HUD, voice box, size, encode). `clip-list` writes jobs from one and stamps each clip with it; `demo-catalog clips` refuses any but the current one. |
| `packages/povclips/` | Go. A game's recorded rounds on the site: finds each round clip among the recordings, re-encodes it to 720p, and keeps the game's `clips.json`. `demo-catalog clips` runs it; a pro's Rounds tab plays them (`web/src/pov.ts`). |
| `packages/clip-overlay/` | Go. Draws the player's keys and mouse buttons over recorded clips (ASS script, burnt in with FFmpeg). |
| `packages/api/` | Go. Small HTTP server: Steam login, uploads into the processing queue (`internal/uploads`), the admin dashboard's endpoints (`internal/admin`, behind a Cloudflare Access check in `internal/cfaccess`), and the site's own telemetry (`internal/telemetry`). Talks to Postgres and R2. |
| `packages/web/` | TypeScript + React. The viewer and the home page. |
| `packages/admin/` | TypeScript + React. The admin dashboard: a separate app and Worker at its own address, behind Cloudflare Access, with its own (email) accounts. See `docs/admin.md`. |
| `playground/python/…/demo_output_processor/` | Python. Notebook helpers over the CSVs (`demo_data.py`), and the original `movement.json` exporter — kept as the reference the Go builder is checked against, and for `--merge`. |
| `scripts/` | `dev.sh` — runs the whole site locally. `clips/record-clips.ps1` records clips on the Windows laptop. |
| `docs/` | Output format and deployment, both worth reading before changing either. `demo-file.md` is what a `.dem` holds, measured: read it before deciding something is or is not in the demo. |
| `assets/radar/` | Map images. Committed; copied into the web build. |

**The Go module root is `packages/`, not the repo root.** Every `go` command
runs from there. This trips people up constantly.

## Commands

```sh
# --- the whole site on localhost (api on :8080, web on :5173)
./scripts/dev.sh                 # needs Git Bash on Windows, not PowerShell
./scripts/dev.sh --web-only      # frontend only, no database needed
./scripts/dev.sh --admin         # ...and the admin dashboard on :5180 (docs/admin.md)

# --- Go
cd packages
go build ./...
go test ./...                    # the whole suite
go test ./collector/ -run TestName
go vet ./...
gofmt -l .                       # lists unformatted files; should print nothing

# --- a demo to the web app, in one step (about ten seconds a match)
cd packages
go run ./demo-export ../data/foo.dem             # -> web/public/data/foo/
go run ./demo-export -visibility private -owner <steamid> -date 2026-08-14 ../data/foo.dem
go run ./demo-export -kind pug -visibility public "C:/demos/1-604132bd.dem.zst"
go run ./demo-export ../out/foo                  # re-export a parsed folder, no re-parse
go run ./demo-export -csv ../out ../data/foo.dem # also write the CSV folder, same pass
go run ./demo-export -upload ../data/foo.dem     # ...and publish it (needs DATABASE_URL + R2_*)
# The info flags are export_movement.py's and set-info's, with the same rules,
# and a re-export keeps what an earlier one declared. Undeclared is private.

# --- uploads: the worker that processes them (docs/demo-worker.md)
./scripts/worker/install-worker.ps1      # PowerShell: build, start at every login
cd packages && go run ./demo-worker -once # or by hand: whatever is queued, then exit

# --- the catalogue: what the site lists, and to whom (docs/deployment.md)
cd packages
go run ./demo-catalog list
go run ./demo-catalog put nukepug                # publish web/public/data/nukepug/
go run ./demo-catalog set nukepug -visibility public -sample true
go run ./demo-catalog unlist nukepug             # off the site; files stay in R2
go run ./demo-catalog publish -dry-run           # regenerate the index, say what changes
go run ./demo-catalog grant <steamid> uploader -note "who" # let someone upload; at once
go run ./demo-catalog grant you@example.com owner  # the FIRST dashboard owner; then the Access tab
go run ./demo-catalog members                   # admin accounts, then Steam accounts
go run ./demo-catalog clips -list D:/clips/pov/clips.json -videos D:/videos/pov -ffmpeg <ffmpeg.exe>
                                 # ^ publish the recorded round clips of catalogued
                                 #   games: 720p, beside the game, plus its clips.json;
                                 #   refuses clips not on the current recording profile
CATALOG_DATA=web/public/data go test ./catalog   # Go index == index-demos' on your demos
TEST_DATABASE_URL=<throwaway, migrated> go test ./catalog   # the SQL

# --- the payload checked against the Python exporter (needs parsed demos)
PAYLOAD_GOLDEN=<folder of <demo>/movement.json from export_movement.py> \
  go test ./payload -run Python  # reads ../out; PAYLOAD_OUT overrides

# --- parse a demo into CSVs alone (a full match takes a few minutes)
cd packages
go run ./round-collector -demo ../data/foo.dem -out ../out
go run ./round-collector -demo ../data/foo.dem -out ../out -max-rounds 2
                                 # ^ two rounds, for when you are iterating

# --- match statistics, by player and by team (see docs/demo-analytics.md)
cd packages
go run ./demo-analytics ../out                  # every parsed demo, instantly
go run ./demo-analytics -team "us=name,name,steamid" ../out
                                 # ^ follow one team across demos; the list is
                                 #   a player pool, not a fixed five
go run ./demo-analytics ../data/a.dem ../data/b.dem   # or straight from .dem
go run ./demo-analytics "C:/team demos"     # or a folder of .dem / .dem.zst, left in place
go run ./demo-analytics -web web/public/data ../out
                                 # ^ also writes each demo's analytics.json for
                                 #   the web app's ?demo=<name>&view=analytics page

# --- the Python exporter: the reference, and the only one that merges demos
cd playground/python && uv sync          # one-time after clone
cd src/demo_output_processor
./venv/Scripts/python.exe export_movement.py --demo foo     # Windows
python export_movement.py --demo foo                        # elsewhere
# --hz changes the sample rate (default 4), --out the destination,
# --merge combines several demos into one payload.
# --kind pug|match (plus optional --event, --date, --title) writes info.json
# beside the payload: what the demo cannot say about itself. The Pros section
# filters on it. It is declared, never guessed; edit info.json to correct it.
# --visibility public|pros|link|private and --owner <steamid> go in the same file
# and decide who the deployed site shows the demo to. UNDECLARED MEANS PRIVATE
# TO NOBODY: a pro demo exported without --visibility public will not appear.

# --- declare or backfill info.json without re-exporting
cd packages/web
npm run set-info -- nukepug --date 2026-08-14
npm run set-info -- <demo> --kind pug --visibility public --sample
                                 # ^ a sample is what signed-out visitors see;
                                 #   it must be public, and index-demos refuses
                                 #   to write an index otherwise
npm run set-info -- --dates-from ../../data [--dry-run] [--force]
                                 # ^ backfill dates from each .dem's modified
                                 #   time. Only for games YOUR client recorded:
                                 #   a downloaded FACEIT demo carries its
                                 #   download day, not the day it was played

# --- the Pros section
# A pro is a row in the `pros` table, with every Steam account they play on
# in `pro_accounts` (pros pug on alternates): added and edited on the admin
# dashboard's Pros tab (pros.manage), which republishes the index - no deploy.
# The index carries the list beside the demos, and the site reads it from
# there. Which demos a pro is in is worked out from each roster when the
# index is generated - never tagged by hand - so a pro match lands on every
# catalogued player's page from one export, and adding a pro lists the games
# they were already in. Local dev has no database: index-demos reads
# web/scripts/pros.local.json instead. Publish one payload per demo: the
# starters view combines a set in the browser, so a merged export is not
# needed for any filter. So does a pro's Rounds tab, from each game's
# rounds.json: every round of theirs on the whole map, by spawn, and from
# each game's clips.json the rounds recorded from their point of view.
# A clip is placed in its round by rounds.json's freeze_end: a game
# exported before freeze_end existed shows no clips until it is re-exported.

# --- web
cd packages/web
npm test                         # vitest
npm run typecheck                # app + Cloudflare Worker
npm run build                    # typecheck + bundle
npm run upload-data              # publish public/data's demos: demo-catalog put
                                 # ^ --unlist <demo> removes one
npm run upload-data -- --staging # the sample demos, to staging (api/.env.staging)
npm run deploy                   # build + wrangler deploy to PRODUCTION, skipping
                                 # staging and the approval; normally main does it

# `dev` and `build` both run `radar` and `index-demos` first. Those regenerate
# the map images and the demo list from what is on disk, so a demo you just
# exported shows up on its own — you do not run them by hand.

# --- database migrations (see packages/api/README.md first)
cd packages/api
cp .env.example .env             # then fill in; see the note below on which URL
./migrate.sh migrate diff <name>
./migrate.sh migrate apply
./migrate.ps1 migrate apply      # same thing from PowerShell
```

## How the pieces fit together in production

Six services. The browser only ever talks to the first one.

- **Cloudflare Worker** — serves the website, and routes everything else:
  `/api/*` goes to the Go server, `/data/*` comes from file storage, the rest
  is the app itself.
- **Cloudflare R2** — file storage holding the finished `movement.json`
  payloads, and uploads with their kept originals. Written by `demo-export
  -upload` and `demo-worker`, never by CI.
- **Northflank** — runs the Go API in a container, around the clock.
  `demo-worker`, which processes uploads, runs on the owner's PC for now
  (a scheduled task at login) and moves here later.
- **Supabase** — Postgres, and only Postgres: the API connects to it directly
  and none of Supabase's client libraries or its Data API are used. Currently
  just a row per person who signed in. (Moved from Neon in November 2026 over
  free-tier usage; the free plan pauses a project after a week with no
  activity, and the dashboard wakes it.)
- **GitHub Actions** — runs the tests on every push. A push to `main`
  deploys to **staging**, a second copy of every service above, and waits
  for you to approve it before production (`docs/staging.md`).
- **Steam** — handles login. We never see a password.

The Worker sitting in front is not decoration. The API sets its session cookie
`SameSite=Lax`, and Steam login finishes with a redirect from
`steamcommunity.com` back to us. A browser only sends a Lax cookie to the site
that set it, so if the browser talked to Northflank directly, login would
appear to work and the session would silently not stick. One origin makes that
impossible. `docs/deployment.md` has the full picture.

## Things that will bite you

**Filter tick rows before averaging anything.** Dead players keep emitting rows
until the round ends, frozen at their last living values — a corpse reads as
holding W for thirty seconds. Use `demo_data.load_ticks()`, which applies the
filters for you. `docs/round-collector-schema.md` lists all five traps.

**The struct is the schema.** Each CSV table is one Go struct with its
`Columns()` and `AppendRow()` beside it, plus a test that they stay in the same
order. Add a column at the **end**, never in the middle. A shifted column does
not crash anything — it just silently puts the wrong data under every heading
after it.

**Demo access is enforced by the Worker, and only in production.** Each
demo's row declares `visibility` and `owner` (from its `info.json` when first
published, `demo-catalog set` after); the generated `index.json` carries them,
and `worker/access.ts` filters the index and refuses
payloads per viewer, reading the API's `sid` cookie itself with the same
`SESSION_KEY` (a Worker secret). **Signed out, a visitor sees the samples and
nothing else**: `public` means every signed-in account, and the Pros pages ask
for a sign-in (`signedOutMay` in `access.ts` is the one place that decides).
**The pros' games are `pros`**: only for accounts with the `pro-viewer` role,
which the Worker learns from `access/viewers.json` - generated from the grants
by every publish and every site role change, never asked of the API. A pro's
sample stays `public`; everyone else is told the rest is by invitation.
Local dev serves `public/data` straight off disk and shows everything; only the
page-level gates apply there. The cookie format now lives in two languages,
pinned by one shared test vector in `session_test.go` and `session.test.ts`.

**A kill is an enemy kill.** Since November 2026 a suicide or teamkill is the
victim's death but nobody's kill or assist, and damage to a teammate is not
ADR - in the exporter's `stats` (`player_stats`), the viewer's live board
(`stats.ts`) and the index (`demo-info.mjs`) alike. Before that, `stats.k`
credited them: m0NESY's 31-kill pug read 32 from a post-round bomb death. This
CHANGED THE MEANING of `payload.stats`; a payload exported earlier still holds
the old count until it is re-exported.

**The admin dashboard is a separate site with separate accounts.**
`packages/admin` is its own app and Worker, behind Cloudflare Access; an admin
is an email address, never a Steam account, and being signed in to the site
grants nothing there. The API verifies the Access token on every admin
request itself (`internal/cfaccess`) - its Northflank hostname is public, so
"it came through Access" is never assumed. Locally, `ADMIN_DEV_EMAIL` stands
in for Access, and the API refuses to start with it anywhere but localhost.
Don't add CORS to `/admin/*`, read the `sid` cookie there, or forward site
routes through the admin Worker: each undoes the separation. The pros' games
are uploaded there, not on the site (`demos.add`, Demos tab): declared as they
start and owned by nobody, they go through the same queue and worker. The
pros themselves are added there too (`pros.manage`, Pros tab).

**Who may do what is roles, checked on every request.** `packages/iam`:
permissions are code constants, roles are rows, and the five built-in roles
are rewritten from the code at each API start (so edit them in
`iam/permissions.go`, never in the table). Every role and permission is for
one kind of account - admin (email) or site (Steam) - and foreign keys hold
grants to that. Nobody can grant more than they hold, and the last owner
cannot be removed. The upload allowlist is the `uploader` site role (the old
`uploaders` table was dropped in January 2027). A new admin endpoint goes through `guard` with the one
permission it needs, and writes its `iam.Audit` entry in the same
transaction as the change. `docs/admin.md`.

**Telemetry is ours, in Postgres, and thin on purpose.** Page views and script
errors come from the page (`web/src/telemetry.ts`) because the Worker never sees
a query-string route change; API request counts are kept in memory and
written once a minute. No IP, no user agent, no full referring URL - keep it
that way. Events are pruned at 180 days and metrics at 90, on a 500 MB plan.

**The database is the catalogue; `index.json` is generated.** Since November
2026 every demo the site shows is a `demos` row, and Go regenerates
`data/index.json` in R2 from the rows after each change (`packages/catalog`,
`docs/uploads.md`). Never upload an `index.json` by hand: the next publish
replaces it. The local `public/data/index.json` that `index-demos` writes is
for local dev only. A field added to index entries goes in BOTH `measure()`
in `demo-info.mjs` and `catalog.Measure`, and in `catalog/testdata/` -
the shared fixture fails whichever side was forgotten. A publish refuses to
drop a demo the published index lists unless it is being unlisted, so an
empty or wrong `DATABASE_URL` stops instead of hiding the site.

**The payload has two builders, and only one is live.** `packages/payload`
(Go) is what `demo-export` and `demo-worker` run, through `packages/export`;
`movement_payload.py` is frozen as the reference it was checked against. A
change to the payload goes in Go. Change the Python too only to keep
`TestMatchesPythonExport` meaningful, and re-run it when you do.

**Changing the payload means re-exporting and re-uploading.** The web app and
the demo data deploy separately. If you add a field to `movement.json`, the
deployed site gets the new code immediately but keeps the old data until you
publish it again (`demo-catalog put`). Make new fields optional in `types.ts` so an old
payload degrades instead of crashing. The same goes for `rounds.json`, which
carries a `version` the page checks: a game exported before it existed has
none, and a pro's Rounds tab leaves that game out, and says so, until it is
re-exported.

**Supabase gives you three connection strings; use the session pooler.**
Port 5432 on `*.pooler.supabase.com`, for the API and for migrations alike. The
direct host is IPv6-only on the free plan, which GitHub's runners cannot reach,
and the transaction pooler (6543) breaks both pgx's prepared statements and the
session Atlas needs. Strings for Atlas end in `?search_path=public` so it never
sees Supabase's own schemas. `DATABASE_DEV_URL` is `docker://postgres/17/dev`,
a throwaway container per diff — never point it at the real database.
`packages/api/.env.example` has the exact shapes.

**Don't `source` the `.env` file in a shell script.** Connection strings
contain `&` (`?search_path=public&sslmode=require`), which the shell reads as
"run this in the background" — the variable silently ends up empty. Parse the
file line by line instead; `scripts/dev.sh` and `migrate.sh` show how.

**Routing is by query parameter, and has to stay that way.** `vite.config.ts`
sets `base: "./"`, so every asset URL is relative. A page served at
`/demo/anubispug` would ask for `/demo/assets/index.js` and get a 404, so the
path stays at the root and the view is chosen by `?demo=`. Adding a path route
breaks asset loading, not routing, which makes it a confusing failure. The
reasoning is written at the top of `route.ts`.

**A local `npm run build` will ship data that CI does not.** `dist/data` picks
up whatever demos are in `public/data` on your machine — megabytes of payloads
that are supposed to come from R2 instead. `prune-data` runs at the end of
`build` to delete it. If you restructure the build, keep that step.

**The parser library reports entity lifetime, not motion.** Three separate
features hit this. Events fire when a thing is created or destroyed, so if you
need to know where something *moved*, poll its position each frame. See
`pollInfernos`, `pollBomb`, and `flightPath` in the collector — all three exist
for that reason.

**Sanity-check derived numbers against the real world.** Two different
plausible ways of computing average damage per round both produced wrong
answers that looked completely reasonable in code (103.6 and 110.9, where a
strong player is about 80). Neither was caught by a test. If you compute a
statistic, compare it to a number you already know.

## Conventions

- **An issue first, then the change.** Every change starts from a GitHub issue
  that says what is wrong, why it needs fixing, and how we will know it is done
  (the issue form asks for exactly that). Its PR says `Closes #n` for each issue
  it finishes and explains how the change resolves each (the PR template asks).
  A problem found in the middle of other work gets its own issue, not a quiet
  fix inside an unrelated PR. The open work is the issue list, by milestone:
  `gh issue list`. The repo is public - no Steam ids or emails in issues.
- **Tests go on pure functions.** The canvas renderer and the parser event
  handlers are hard to test and mostly plumbing; the logic they call —
  `track.ts`, `effects.ts`, `stats.ts`, `timeline.ts`, the Go assembler — is
  where the bugs live and where the tests are. Do not add a mocking framework
  to reach the rest.
- **Comments explain why, not what.** The code says what it does. Comments
  exist for the decision behind it, especially where the obvious approach was
  tried and failed. Most comments here name a specific failure.
- **Schema changes are additive.** Currently `1.7`, recorded in every
  `manifest.json`. Appending a column bumps the minor and old readers keep
  working; changing what an existing column means is a major bump. If a change alters the *meaning* of an
  existing value rather than adding a new one, say so loudly in the docs.
- **Say what is measured and what is inferred.** `kits.csv` is reconstructed,
  not observed, and is documented as such. In six months an inference is
  indistinguishable from a measurement unless someone wrote it down.
- Do not commit demo files, parser output, or `movement.json`. All gitignored;
  `out/` alone is ~100 MB.

## What is not built yet

Processing uploads without the owner's PC: phase E in `docs/uploads.md`, the
same `demo-worker` as a Northflank service, sized from its measured memory on
the 670 MB reference demo. Until then an upload waits at "queued" while the PC
is off, and its row says processing is offline (the dashboard's Runner tab
shows it too).
