# Decision log

The choices that shaped this project, oldest first. Each entry gives the
decision, why it was made, what it was chosen over when something was, and
where it lives. Use it to check the reasons before undoing something that
looks odd.

Most entries come from the commit that made the change; the hash is given.
Entries marked *(discussed)* were settled in conversation and have no commit
of their own, or only a partial one. **Status** says whether a decision is
live on the site, on a branch only, or still a proposal.

Dates are when the decision was made, which can be a day or two before the
commit.

---

## 1. Choosing a parser (May 2026)

### D1 · 2026-05-26 · Try three parsers side by side before picking one
**Decided:** a `playground/` with Python (demoparser2), Go (demoinfocs-golang)
and Rust (LaihoE/demoparser), each opening the same demo.
**Why:** to choose on evidence. They agree on map and roster but disagree on
SourceTV, tick-0 state and the first live tick. Those differences are written
up as library design choices, not bugs, so nobody chases them later
(`docs/research/polyglot-playground-findings.md`).
**Where:** `da7293e`, `d19f3d2`. The `playground/` prefix keeps experiments
apart from production code.

## 2. The collector (Aug 2026)

### D2 · 2026-08-05 · Go and demoinfocs for the parsing core; a library with a thin command
**Decided:** `packages/collector` is a library; `round-collector` is a thin
command-line wrapper around it. Rounds are materialised one at a time and
handed to a **Sink**.
**Why:** the Sink kept the output format replaceable. That later let the
payload be built in the same parse pass (D30) and the moments index be a Sink
too (D46).
**Where:** `8da6a4b`, `613c691`, `7c872ca`.

### D3 · 2026-08-05 · Round assembly is a pure state machine
**Decided:** the rules for restarts, missing RoundEndOfficial and stray
pre-match events live in a state machine that does not depend on the parser.
**Why:** the ordering rules are where the bugs are, and a pure function tests
them with plain Go and no mocks. This became a project rule: tests go on pure
functions, and no mocking framework is added.
**Where:** `10f5c3a`, `22693b7`.

### D4 · 2026-08-05 · Velocity by differencing position
**Decided:** velocity comes from position differences. Speed ignores Z.
**Why:** CS2 does not network player velocity; 324 properties on the pawn were
checked. Differencing is the only source, not a fallback. Ignoring Z stops a
jump from reading as movement.
**Where:** `39b2bc5`, `f79e005`.

### D5 · 2026-08-05 · The struct is the schema; columns are only appended
**Decided:** each table is one Go struct with `Columns()` and `AppendRow()`,
kept in the same order by a test. New columns go at the end. The schema
version is recorded in every `manifest.json`, together with a `Complete` flag.
**Why:** a shifted column does not crash; it silently puts wrong data under
every later heading. The flag means a truncated dump is never mistaken for a
whole match.
**Where:** `0bc4648`, `613c691`. The schema was 1.3 at `aabb302`, 1.6 at
`312b61f` and is 1.7 at `75e26a6`.

### D6 · 2026-08-22 · Poll entity state every frame; do not trust lifetime events
**Decided:** fire burn time, grenade flight paths and the bomb are read from
the entity each frame.
**Why:** the library reports when an entity is created and destroyed, not how
it moves.
- `InfernoExpired` fires on a fixed timer of about 20 s; the real mean burn is
  5.84 s.
- The library's grenade trajectory has a median of 4 points per throw, which
  draws as lines through walls. Per-frame sampling gives 25.
- A smoke's projectile lives as long as the cloud, so a flight ends when the
  grenade stops moving, not when its entity is destroyed.

**Where:** `aabb302`, `312b61f` (`pollInfernos`, `pollBomb`, `flightPath`).

### D7 · 2026-08-22 · Molotov or incendiary is read from the projectile, not the team
**Decided:** the grenade's type is captured when it is thrown and carried to
the fire it starts.
**Why:** CS2 reports every fire as an incendiary, and the thrower's team is not
a safe substitute: 20 of 399 fires came from a grenade picked up from the other
side. The burn durations confirm the labels: a median of 7.02 s for a molotov
and 5.50 s for an incendiary.
**Note:** this changed a value. A filter on `kind == 'molotov'` written earlier
now misses about 60% of fires.
**Where:** `aabb302`.

### D8 · 2026-08-28 · Say what is measured and what is inferred
**Decided:** `kits.csv` is documented as reconstructed. CS2 has no entity for a
dropped kit, so drops and pickups are rebuilt from the has-defuser flag.
**Why:** six months on, an inference looks exactly like a measurement unless
someone wrote down which it is. This became a project rule.
**Where:** `312b61f`.

### D9 · 2026-08-22 · Radar images from the game's own files
**Decided:** radar images are taken from the game depot. Each map's KeyValues
file is parsed properly, including the per-floor sections. The scale is
normalised to the image's width.
**Why:** a regex let Nuke's second floor overwrite the first. A 2048-pixel image
with an unnormalised scale would draw the world twice as large.
**Verified:** 1.1 million tick positions all land on walkable ground.
**Where:** `546f68c`.

## 3. The site and its hosting (Aug–Sep 2026)

### D10 · 2026-08-22 · A React app that fetches data, instead of one generated HTML file
**Decided:** a Vite, React and TypeScript viewer loads `movement.json`. The
match runs on one clock, with rounds as chapters. The canvas renderer is a
plain class outside React.
**Why:**
- The old file was 1.4 MB per demo, of which 18 KB was the application.
- A single match clock is what a live scoreboard, a kill feed and jumping to a
  round need.
- A 60 fps draw loop must not go through React's reconciler.

**Where:** `2c956ae`.

### D11 · 2026-08-22 · Go writes files, nothing calls back; tick data stays out of Postgres
**Decided:** every stage writes a file that the next stage reads. The database
is for finding things, not for storing ticks.
**Why:**
- A hundred demos come to about 316 million tick rows.
- The access pattern is "give me one whole round", which is a file read.
- The parser never needs to know the site exists, and notebooks read the same
  files.

**Where:** `73f7d5b`. This is the "one rule" in CLAUDE.md.

### D12 · 2026-08-22 · Steam login; sessions are signed cookies
**Decided:** Steam OpenID for sign-in. The session is a signed cookie holding
only a steamid.
**Why:** the steamid Steam returns is already the join key in every parsed
table; email or Discord would leave "which player are you?" unanswered.
**Trade-off:** a single session cannot be revoked before it expires, and
rotating `SESSION_KEY` signs everyone out. That is fine for a viewer; it
would not be for anything that spends money.
**Where:** `73f7d5b`.

### D13 · 2026-08-28 · One origin: a Cloudflare Worker fronts the API, the data and the app
**Decided:** `/api/*` goes to the API, `/data/*` comes from R2, and everything
else is the app.
**Why:** the session cookie is `SameSite=Lax`, and Steam login ends with a
cross-site redirect. If the browser talked to the API's own hostname, login
would appear to work and the session would silently not stick.
**Where:** `3ee64a1`. `a262bbf` later made the Worker run first for `/api/*`.

### D14 · 2026-08-22 · Northflank for the API
**Decided:** the API runs on Northflank; `fly.toml` was kept but is unused.
**Why:** Northflank's free tier runs a service around the clock, so it could
one day host the parse worker too, which a scale-to-zero host cannot.
**Status:** live. The second free slot went to staging (D35), so moving the
worker there now needs a paid plan or another host.
**Where:** `73f7d5b`; the Northflank service was renamed `api` in `75d6c06`.

### D15 · 2026-08-28 · CI never ships demo data
**Decided:**
- Payloads are published to R2 by hand, later by `demo-catalog` (D28).
- `npm run build` deletes `dist/data`.
- Migrations run before the new image, and only additive migrations are
  allowed.

**Why:**
- Payloads come from `.dem` files that are never in the repo, so CI can
  neither build nor check them.
- Two builds of one commit must not deploy different things.
- Code must never start before the column it needs exists.

**Where:** `3ee64a1`, `57c0b5a`.

### D16 · 2026-08-31 · Route by query parameter, with no router library
**Decided:** the page is chosen by `?demo=` and `?view=`, and the path always
stays at the root.
**Why:** this is forced, not chosen. `base: "./"` makes every asset URL
relative, so a page at `/demo/x` would ask for `/demo/assets/...` and get a
404. It also keeps every link shared earlier working.
**Where:** `06e6d91`, explained at the top of `route.ts`.

### D17 · 2026-09-01 · Broadcast layout: a team down each side of the map
**Decided:** the two rosters flank the map, mirrored, instead of being stacked
in one column.
**Why:** five rows on one side and one on the other *is* the state of the
round. It can be read at a glance.
**Where:** `4b1d116`.

### D18 · 2026-09-01 · A live scoreboard, with ADR from health actually lost
**Decided:** K/D/A and ADR are added up from events as far as the clock has
reached. ADR uses the health lost to each hit: the reading before it minus the
reading after.
**Why:** two plausible methods were both wrong.
- Summing raw damage gave an ADR of 103.6.
- Summing the library's `HealthDamageTaken` gave 110.9: shotgun pellets count
  twice.

Health lost gives 80.9, which is believable. This is where the rule "compare a
derived number to one you already know" comes from.
**Also:** `payload.stats` is kept on purpose for notebooks and summaries,
though the scoreboard no longer reads it (`6060ed5`).
**Where:** `661a8ff`.

## 4. Analysis, clips and pros (Oct–Nov 2026)

### D19 · 2026-10-14 · Analytics as its own stage; a team is a pool of players
**Decided:**
- Teams are worked out from who plays alongside whom.
- `-team` names a pool of players, not a fixed five.
- A round whose alive counts cannot be trusted is left out, not guessed at.

**Why:** lineups change between demos, and a wrong clutch count is worse than a
missing one.
**Where:** `55c78df`.

### D20 · 2026-11-08 · POV clips recorded through CS Demo Manager on a Windows PC
**Decided:** `clip-list` writes jobs for CS Demo Manager, which drives CS2 to
record them.
- The spectated player is re-selected every half second.
- Clips use CS2's recorder at 1080p60, then x264 at CRF 18.

**Why:**
- Recording needs the game itself, so it cannot run in the cloud.
- CS2 moves the camera to the killer when the player dies.
- The GPU encoder ignored the quality setting.

**Where:** `83af728`, `c6b231e`, `4a36216`, `7788719`. Setup notes are in
`docs/clip-capture.md`.

### D21 · 2026-11-24 · Drop the aim indicator from the keys overlay
**Decided:** the overlay shows keys and mouse buttons only.
**Why:** on POV footage the camera already shows where the player aims, so the
indicator only added noise.
**Where:** `f09e238`.

### D22 · 2026-11-24 · Pros are a hand-kept list of accounts; their demos are worked out
**Decided:** `pros.json` holds each pro's name and every steamid they play on.
Which demos a pro appears in comes from each demo's roster and is never tagged
by hand. A demo's kind, date and event are declared in `info.json` and never
guessed.
**Why:** adding a demo never means editing the list. A pro match lands on every
listed player's page from one export.
**Where:** `f39e372`.

### D23 · 2026-11-24 · Combine a set of demos in the browser
**Decided:** the starters and compare views take several payloads and combine
them in the page.
**Why:** exporting a merged payload for every combination of demos does not
scale.
**Where:** `f39e372`.

### D24 · 2026-11-24 · Colour players by side, and use the game's own icons
**Decided:** T is orange and CT blue, instead of a colour per player. The
game's HUD icons are vendored and committed.
**Why:** ten hues made "who is fighting whom" something to look up. Committing
the icons means a build never depends on GitHub.
**Where:** `1112d67`.

### D25 · 2026-11-26 · A kill is an enemy kill
**Decided:** a suicide or teamkill counts as the victim's death and as nobody's
kill. Damage to a teammate is not counted in ADR.
**Why:** a bomb death after the round read as a kill, so m0NESY's 31 kills
showed as 32.
**Note:** this changed the meaning of `payload.stats`. A payload exported
earlier keeps the old count until it is re-exported.
**Where:** `90b455e`.

### D26 · 2026-11-26 · The Worker enforces who sees each demo
**Decided:**
- Each demo declares a `visibility` and an `owner`.
- The Worker filters the index and refuses payloads for each viewer, reading
  the session cookie itself.
- Signed out, a visitor sees only the samples.
- `public` means every signed-in account.
- Anything undeclared is private.

**Why:** the Worker is already in front of every request. Failing closed means
a mistake hides a demo rather than exposing it.
**Where:** `f605345`. One test vector in `session_test.go` and
`session.test.ts` pins the cookie format in both languages.

### D27 · 2026-11-26 · Move the database from Neon to Supabase
**Decided:**
- Supabase Postgres, reached through its session pooler.
- A migration is proven on a throwaway Postgres in CI, instead of on a Neon
  branch per PR.

**Why:** Neon's free tier ran out. Supabase's direct host is IPv6-only, which
GitHub's runners cannot reach. Its transaction pooler breaks pgx's prepared
statements and the sessions Atlas needs.
**Instead of:** only Postgres is used. None of Supabase's client libraries or
its Data API are.
**Where:** `f0984aa`.

## 5. Uploads (Nov–Dec 2026)

### D28 · 2026-11-26 · Uploads become part of the system *(discussed)*
**Decided:**
- Demos are uploaded on the site and processed by a worker.
- This replaces four commands run by hand.
- Processing runs on the owner's PC first, and the same program moves to the
  cloud later.
- Uploads are limited to invited accounts at first.

**Why:** "upload on the site from another machine, this machine processes,
later cloud". Uploading a demo should be a feature of the site, not a chore
someone does by hand.
**Where:** `docs/uploads.md`; built over phases A–D (D29–D34).

### D29 · 2026-11-26 · The database is the catalogue; `index.json` is generated from it
**Decided:** every demo the site lists is a `demos` row. Go regenerates
`data/index.json` from the rows after each change. A publish refuses to drop a
listed demo that nobody unlisted.
**Why:** an index built from one machine's folders stops working once demos are
processed somewhere else. Publishing from a second machine would have hidden
every other demo.
**Instead of:** merging into the published index (`8428fe9`), replaced the same
day.
**Where:** `7eeeccf`. `catalog/testdata` pins the Go and JavaScript
measurements to each other.

### D30 · 2026-11-26 · Port the payload builder to Go; keep the Python as the reference
**Decided:** `packages/payload` is a Sink, so a `.dem` becomes `movement.json`
in one pass. That takes about 10 s, where the old route took minutes.
**Why:** the worker needs one Go program, from demo to payload. The Go builder
replaced the Python only after matching it value for value on all eight demos.
`TestMatchesPythonExport` keeps it that way, and `movement_payload.py` is
frozen.
**Where:** `cc3701d`.

### D31 · 2026-11-26 · Uploads go straight from the browser to R2
**Decided:**
- The API hands out a presigned PUT, bound to the file's declared length.
- The browser uploads directly to R2.
- The API then checks the size and queues a job.

**Why:** the Worker's free plan caps a request at 100 MB, and demos reach
670 MB. The browser never holds a credential, only a link to one object that
is good for an hour.
**Where:** `421d453`.

### D32 · 2026-11-26 · Keep every original demo, compressed
**Decided:** originals are kept under `raw/<sha256>.dem.zst`.
**Why:** any demo can be re-processed after a payload change without asking
anyone to upload it again.
**Measured:** zstd shrinks a demo only about 1.3×, so the 10 GB free tier holds
about forty matches. This is the first line to revisit if storage grows.
**Where:** `docs/uploads.md` (Storage).

### D33 · 2026-11-27 · The worker: a renewed lease, and permanent versus retryable failures
**Decided:**
- A job is claimed with a lease renewed every 30 s.
- A file that is not a demo, does not match its hash or cannot be parsed fails
  at once.
- Anything else gets three attempts.
- The worker runs as a scheduled task at login on the owner's PC.

**Why:** a job must outlive the PC sleeping. An uploader should be told
straight away why their file was refused.
**Where:** `8f1f3dc`, `7c3b4aa` (exit 3 is permanent even under a stack
trace).

### D34 · 2026-11-27 → 12-19 · The upload allowlist: from an environment variable, to a table, to a role
**Decided:** inviting someone takes effect at once, with no restart. The
allowlist is now the `uploader` site role.
**Why:** editing Northflank settings and restarting was too heavy for an
invitation. Moving to roles then put one model behind every permission.
**Where:** `4d25f5c`, then `36e516a`.

## 6. Admin, roles and staging (Dec 2026)

### D35 · 2026-12-18 · The admin dashboard is a separate site with separate accounts *(discussed)*
**Decided:**
- The dashboard is its own app and Worker (`packages/admin`), not a view of the
  site.
- Admins sign in through Cloudflare Access with an email address.
- Admin accounts never overlap Steam accounts.
- The API verifies the Access token on every request itself.

**Why:** isolation. Being signed in to the site must grant nothing on the
dashboard. The API's hostname is public, so "it came through Access" is never
assumed.
**Instead of:** Auth0 or Supabase Auth. Access is free for up to 50 users and
sits in front of the Worker.
**Where:** `36e516a`, `docs/admin.md`.

### D36 · 2026-12-18 · Permissions are code, roles are rows, scoped to one kind of account
**Decided:**
- Built-in roles are rewritten from the code at each API start.
- Every role is for either admin (email) accounts or site (Steam) accounts,
  and foreign keys hold grants to that.
- Nobody can grant more than they hold.
- The last owner cannot be removed.
- Each change writes its audit entry in the same transaction.

**Why:** a role should be able to change without a deploy, while the set of
permissions stays fixed by code.
**Where:** `36e516a`, `packages/iam`.

### D37 · 2026-12-18 · Telemetry is ours and thin
**Decided:** page views, script errors and API request counts are stored in our
own Postgres. No IP address, user agent or full referring URL is kept.
**Why:** enough to see use and breakage without collecting anything personal.
It also fits the 500 MB plan, with pruning at 180 and 90 days.
**Where:** `36e516a`.

### D38 · 2026-12-20 · Staging before production, with the same build and a manual approval *(discussed)*
**Decided:**
- Staging is a full second copy: its own Supabase project, Northflank service,
  R2 bucket and Workers.
- Everything is built once, deployed to staging, then to production after a
  required reviewer approves.
- Staging's secrets have their own names.

**Why:**
- Production should run exactly what staging ran.
- With shared secret names, an unset staging secret would fall back to
  production's database.

**Cost:** staging took the last free Northflank slot (see D14).
**Where:** `54da27a`, `docs/staging.md`.

### D39 · 2026-12-22 · A staging worker beside production's, on the same PC
**Decided:** `install-worker.ps1 -Environment staging` installs a second
worker. It has its own task, folders, logs and settings file, and the script
refuses settings that point at the other environment's database or bucket.
**Why:** nothing processed staging uploads. Two workers must never share a
scratch folder: both have a job 1.
**Where:** `e231b8b`.

## 7. Moments and the POV page (Dec 2026 – Jan 2027)

### D40 · 2026-12-22 · A round is a first-class thing you can search and compare *(discussed)*
**Decided:**
- A moments index in Postgres: `rounds`, `round_players`, `kills`, `throws`
  and `duel_paths`.
- It is filled by a Sink and rebuilt by re-processing.
- Ticks stay in files.

**Why:** the goal is "a massive database to learn how pro players play cs at a
high level in terms of the micro". That means comparing your opening path with
a pro's, seeing their utility, and opening the in-game view of any of it.
**Measured:** about 169 KB per demo, so the free 500 MB holds about 3,000
demos. Queries take under 10 ms at 1,000 demos.
**Status:** design and proof of concept only (`docs/moments.md`, `06fb2f3`).
Phases 2–5 are not built.

### D41 · 2026-12-22 · Group lineups by distance, not on a grid
**Decided:** a throw joins a lineup when it is within 32 units of where the
player stood and within 128 units of where the grenade landed.
**Why:** the proof of concept showed that most of m0NESY's pug smokes are
improvised: 48 smokes make 41 lineups. A grid would split near-identical throws
and merge different ones. A real library needs many more pro demos.
**Where:** `docs/moments.md`.

### D42 · 2026-12-29 · Whole-round POV clips, from the start of the round *(discussed)*
**Decided:** a clip runs from freeze end to the player's death or the round's
end, one per round.
**Why:** a clip that starts at the kill loses the route and setup that led to
it, which are what there is to learn.
**Where:** `7788719` (`-from-round-start`), `63f8c96` (the `pov` kind).

### D43 · 2026-12-31 · The game's own HUD and radar in the footage *(discussed)*
**Decided:**
- Clips keep CS2's full HUD, radar included.
- CS Demo Manager's "who is talking" box is turned off.
- The voice indicator is left out, because voices are muted.
- The radar the page draws over the video is kept but off by default.

**Why:** what the player saw is the point. A speaker indicator with no sound is
only clutter. The drawn radar is "not useless", so it stays for later.
**Where:** `63f8c96`, and `docs/moments.md` (In-game clips).

### D44 · 2026-12-31 · Use the real keys the demo carries; infer them only as a fallback *(discussed)*
**Decided:** the collector decodes every player's user commands into six new
tick columns (schema 1.7). The keys shown come from those commands.
**Why:**
- FACEIT demos leave the pawn's button field at zero, but every demo carries
  what each client sent ("we should be using that").
- Inferring keys from movement was right on only 92–94% of ground ticks and
  says nothing in the air.
- The decoded keys match demoparser2 on 99.95% of rows.

**Where:** `75e26a6`. Inference remains for folders parsed before 1.7.

### D45 · 2026-12-31 · The page draws the keys, so they can be switched off *(discussed)*
**Decided:** on the POV page, keys and mouse buttons are an overlay the viewer
can toggle, drawn in time with the video's own clock. The mouse buttons read
Left and Right, not Fire and Scope.
**Why:** a toggle cannot remove anything burnt into a video. With real
buttons, right click does whatever that weapon does with it.
**Also:** `clip-overlay`, which burns the keys into a copy, still exists for
clips shared outside the page.
**Where:** `06fb2f3`, `75e26a6`, `160a7f0`.

### D46 · 2026-12-31 · What the POV page does *(discussed)*
**Decided:**
- Dropdown multi-selects for filters, instead of a button per value.
- A whole-map view of each spawn's routes, with zoom on the cursor and a
  heatmap. A route with no recording is dashed; clicking a route plays its
  round.
- Its own speed buttons and frame stepping, instead of the browser's.
- The map follows the video.
- A playlist beside the video.
- A 2D replay tab.
- Both floors shown on two-floor maps.

**Why:** the browser resets playback speed each time a clip loads, which here
is every round. A frame step lands on one frame and shows its demo tick.
Everything reads the video's clock, so pause, seek and speed move it all
together.
**Where:** `06fb2f3` … `1ccb7e1`, `c677f65`.

### D47 · 2026-12-31 · Recording time is the limit, not storage; store 720p60
**Decided:** clips are re-encoded to 720p60 at CRF 26, about 23 MB a minute and
350 MB per player per demo. Clips are made on request or for chosen players,
never for everyone.
**Why:** a thousand player-demos in R2 is about $5 a month. The PC takes about
1.5 hours to record one player's demo, and that does not scale.
**Where:** `docs/moments.md` (In-game clips).

### D48 · 2026-12-29 · A proof of concept is not re-recorded for polish *(discussed)*
**Decided:**
- The m0NESY openings stopped at 13 of 19. The other six come from a CS2
  build the current game cannot play, and downloading the old game was not
  worth it.
- The m0NESY POV was not re-recorded after the voice-box fix.

**Why:** the proof of concept has to show the idea, not be the finished
library.
**Where:** notes only.

### D49 · 2026-12-31 · Host clips in R2, not on YouTube *(discussed)*
**Decided:** if clips go online, they go in R2 beside their demo's data, served
through the Worker.
**Why:**
- The site's access rules cannot reach a YouTube video.
- The page needs direct control of the video for frame stepping, speed, and
  the map and keys following its clock.

**Cost:** the Worker has to answer range requests (206) so a video can seek.
**Status:** proposal, not built (see "Not decided yet").

### D50 · 2027-01-01 · One POV page per player with every map; shown as a Rounds tab on the pro page *(discussed)*
**Decided:**
- `moments-poc -map all` writes one page per player, with a map switch that
  keeps the filters.
- On the site it becomes a Rounds tab beside Games on a pro's page.
- The games behind the Rounds tab are listed under Games too.

**Why:** a pro is studied across maps. Rounds is another way into the same
games, not a separate set.
**Status:** preview on branch `moments-design`, local dev only (`e9cbc85`).

## 8. Access to the pros' games (Jan 2027)

### D51 · 2027-01-01 · The pros' games are for invited accounts; each pro's sample stays public *(discussed)*
**Decided:**
- A new visibility, `pros`, opened by a new site role, `pro-viewer`.
- The sample stays `public`, so everyone keeps it.
- An invited account sees every game, and their summaries and rounds are drawn
  from all of them.
- The role opens no private demo.

**Why:** the pro analysis is the valuable part and is shared by invitation,
while the sample still shows visitors what the site is.
**Where:** `c23b439` (PR #1).

### D52 · 2027-01-01 · The Worker still decides without calling the API
**Decided:** `access/viewers.json`, the list of accounts holding `pros.view`, is
written next to the index on every publish and after every site role change.
The Worker reads it.
- It sits outside `data/`, so it is never served.
- If it is missing, nobody gets in.

**Why:**
- The Worker already decides every other demo this way, from R2 alone.
- A page view should not wait on the API.
- Failing closed matches D26.

**Where:** `c23b439`.

### D53 · 2027-01-01 · Only samples are cached by the browser
**Decided:** a sample is sent with `public, max-age=3600`; everything else with
`private, no-cache`, so the browser asks every time and gets a 304 if nothing
changed.
**Why:** on staging, an account whose role had been revoked could still open a
pros demo from its own cache for up to an hour. A revoke should apply at the
next page load.
**Where:** `601d520` (PR #2).

### D54 · 2027-01-01 · m0NESY's six other games go to production as `pros` *(discussed)*
**Decided:** they were tried on staging first with two games, then all six were
published to production. The owner holds `pro-viewer`.
**Why:** the gate was seen working in a browser, including a revoke, before
production's data changed.
**Status:** live. Signed out, only the sample is listed and the other games
return 404.

---

## Not decided yet

These have been discussed but not chosen. Each needs a yes before work starts.

- **Rounds on the site, stage 1.** Write a `rounds.json` per demo in the export
  and upload pipeline, and build the Rounds tab in React, gated like the pros'
  games. This brings routes, the 2D replay and kill times to the site, without
  video.
- **Clips on the site, stage 2.** Clips in R2 under `data/<demo>/pov/`,
  re-encoded to 720p60, with range requests in the Worker. Tried on staging
  first, and a storage limit agreed.
- **The worker off the PC (phase E).** It needs a paid Northflank plan or
  another host (D14, D38). Until then, uploads wait while the PC is off.
- **From `docs/moments.md`:**
  - routes for all ten players or only the two in the duel;
  - which steamids count as "me";
  - who sees clips;
  - how many hours of recording a day;
  - whether lineups are grouped per query or curated.
