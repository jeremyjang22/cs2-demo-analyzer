# Moments: rounds, kills and throws across games

Status: **design, not built** (2026-12-22). Nothing here exists yet except
where it says so. Decisions are dated where made; open questions are at the
end.

The goal: ask questions across every demo at once, and answer them three
ways - the 2D map, side by side, and the in-game view. Two questions it has to
answer well, because they are why it exists:

- **How does my opening pick differ from m0NESY's?** Every round where he got
  the first kill on Mirage as T, his route from freeze end to the kill, drawn
  over mine on one map, lined up at freeze end.
- **What utility do pros throw, and how do I throw it?** Every smoke he throws
  on Mirage: where he stood, where he aimed, how he threw it, where it landed,
  and a console line that puts me on the spot to practise it.

## What exists, and the one thing missing

The parser already thinks in rounds. `collector.Round` holds a round's
boundary ticks, winner and economy, and every kill, grenade effect, shot,
damage event, bomb event and grenade flight path in it, alongside every
player's position, view angles, velocity and buttons on every tick. Every
event carries its tick, so events and positions already line up.

| Piece | State |
|---|---|
| Round as the unit of parsing | exists (`collector.Round`, handed to each sink) |
| Two rounds side by side | exists: `?view=compare&a=<demo>/<dm>:<r>&b=...&align=start\|plant\|first` |
| Picking moments for in-game clips | exists: `clip-list` writes CS Demo Manager jobs (`docs/clip-capture.md`) |
| The raw demo kept for re-processing | exists for uploads: `raw/<sha256>.dem.zst` in R2 |
| **Finding rounds and events across demos** | **missing** |

The round exists only while a demo is being parsed. Afterwards it is
flattened into per-demo files - CSVs, `movement.json`, `analytics.json` - and
the database knows only whole demos (`demos`, `demo_players`). "Every CT round
start by m0NESY on Mirage" has no answer short of downloading every payload.
The compare page takes round addresses typed by hand for the same reason.

This design adds that missing index, and three views on top of it.

## The shape

```
 parse (worker, or demo-export)            Postgres (the index)             R2 (the files)
 ┌──────────────────────────┐   rows    ┌──────────────────────┐        ┌────────────────────────┐
 │ collector.Round           │────────► │ rounds               │        │ data/<name>/           │
 │  ticks, kills, utility,   │          │ round_players        │        │   movement.json  (2D)  │
 │  trajectories, bomb       │          │ kills   (+ opening)  │        │ raw/<sha>.dem.zst      │
 │ moments sink (new)        │          │ throws  (lineups)    │        │   (the original)       │
 └──────────────────────────┘          │ duel_paths           │        │ clips/<id>.mp4  (new)  │
                                        └──────────┬───────────┘        └───────────▲────────────┘
                                                   │ (demo, tick, player)           │
                                                   └── addresses both ──────────────┘
```

**Rounds and events go in Postgres; ticks stay in files.** Measured on the
48-round Mirage demo `05-11-2026_mirage_44-32-10`: 3,160,237 tick rows against
342 kills, 1,366 grenade effects and 48 rounds. Its ticks alone would use most
of Supabase's free 500 MB; its moments are a few thousand rows, roughly half a
megabyte with indexes (an estimate, to be measured in phase 2). Hundreds of
demos fit beside the telemetry tables.

**Every row is an address.** `(demo, tick, player)` points into the 2D replay
(`?demo=<name>` at that moment) and into the raw demo (a POV clip of that tick
range). That is what makes the views below cheap: the index finds, the files
show.

**The index is a projection, never a source.** It is written by the same pass
that writes `movement.json`, from the same `collector.Round`, and can always be
rebuilt by re-processing. Nobody edits it by hand. This keeps the project's one
rule - Go writes files (and rows), nothing calls back - and means a change to
how an opening or a throw is defined costs a re-process, not a migration of
hand-made data.

## Tables

Proposed; column lists are the substance, names and types will settle in the
migration. Every table is keyed by `demo_id` with `ON DELETE CASCADE`, so
deleting or re-processing a demo replaces its moments whole. `events` is
already taken (site telemetry), hence the names below.

### `rounds` - one row per round

| Column | Notes |
|---|---|
| `demo_id`, `number` | primary key |
| `freeze_end_tick`, `end_tick` | from `RoundMeta`; freeze end is the zero every comparison lines up on |
| `winner_side`, `reason` | `T`/`CT`, and the round-end reason |
| `t_score`, `ct_score` | score at the start of the round |
| `t_equipment`, `ct_equipment` | team equipment value at freeze end, the sum of the roster's `EquipValueAtFreezeEnd`: lets "their full buys" be a filter |
| `plant_tick`, `plant_site`, `plant_x/y/z` | null when no plant; from the bomb rows |

### `round_players` - who played which side, each round

| Column | Notes |
|---|---|
| `demo_id`, `round`, `steamid` | primary key |
| `side` | `T`/`CT` this round. Needed because a player's side flips at half: "m0NESY as T" is a filter on this |
| `equipment`, `survived` | from the round roster |

Ten rows a round. It is what turns "every round m0NESY played T on Mirage"
into one join, which round starts and utility both need.

### `kills` - every death

| Column | Notes |
|---|---|
| `demo_id`, `round`, `tick` | |
| `killer`, `victim`, `assister` | steamids; killer 0 for world damage |
| `killer_side`, `victim_side` | |
| `weapon`, `headshot`, `through_smoke`, `no_scope`, `penetrated` | as `kills.csv` has them |
| `killer_x/y/z`, `victim_x/y/z` | **new**: taken from the tick rows at the kill tick. `Kill` does not carry positions today |
| `opening` | true for the round's first **enemy** kill (see below) |
| `seconds` | seconds from freeze end: the number openings are compared on |

**An opening is the first enemy kill of the round.** Suicides and teamkills
are deaths but nobody's kill since November 2026 (CLAUDE.md, "A kill is an
enemy kill"), and that applies here. `analytics` already computes opening kills
for clip-list and the stats pages; the index must agree with it exactly, and a
test pins that (Validation, below).

### `throws` - every grenade, from the hand to the effect

The utility library is built from this. A throw joins three things the parser
records separately:

| Part | Columns | Where it comes from |
|---|---|---|
| Who and what | `thrower`, `side`, `kind`, `round` | the trajectory |
| Where they stood | `stand_x/y/z` | the thrower's tick row at the release tick |
| Where they aimed | `yaw`, `pitch` | the same row |
| How they threw | `technique`, `speed`, `vel_z` | buttons and velocity around the release (inferred, below) |
| The flight | `release_tick`, `land_x/y/z` | first and last points of the trajectory |
| The effect | `effect_tick`, `effect_x/y/z`, `radius` | the matching `utility` row |
| Its target | `seconds` | seconds from freeze end at release |

**The release tick** is the trajectory's first point (`seq` 0, "at the
thrower's hand"), which the collector samples every frame.

**Throw and effect must be joined in the collector, not afterwards.** The
utility row is keyed by the grenade entity, the trajectory by the projectile;
they are the same entity, but entity ids are reused within a demo, so only the
parse that saw both can join them reliably. The change: carry the trajectory's
`projectile_id` onto the utility row (a new column at the end of
`utility.csv`, schema 1.7 → 1.8, additive). Matching afterwards by thrower,
kind and nearest landing spot is a fallback for CSV folders written before 1.8.

**Technique is inferred, not measured.** No demo field says "jump-throw". It
is read from the tick rows:

| Technique | Signal |
|---|---|
| standing | XY speed near 0 at release |
| walking / running | XY speed above a threshold, walk button or not |
| jump-throw | rising Z velocity at release, jump pressed in the ticks before it |
| left / right / both click | which attack buttons were held before release |

`Buttons` is one tick behind its row (the column's own comment in
`collector/tick.go`), so the reading takes the row after the release tick.
The buttons come from `PlayerTick.HeldButtons()`, which on a FACEIT demo is the
decoded user commands (schema 1.7): across the six m0NESY demos all 2,010
grenade throws have a known click - 1,815 left, 160 right, 35 both - where
before 1.7 not one did. The
thresholds are guesses until checked against throws whose technique is known
(Validation). The column is documented as inferred, as `kits.csv` is.

**The practice command** comes straight from the row:

```
setpos <stand_x> <stand_y> <stand_z>; setang <pitch> <yaw> 0
```

on a server with `sv_cheats 1`. `setpos` takes the player's origin (the feet),
which is what the tick rows record. Demo angles are precise to a fraction of a
degree, but on a long throw a fraction of a degree is a few units at the far
end: the site presents it as "where he stood and aimed", for the player to
confirm in game, never as a guaranteed lineup.

**A lineup is a repeated throw.** Grouping throws by kind, standing spot
(within ~16 units) and landing spot (within ~64 units) turns "312 smokes" into
"the 20 smokes he actually uses, and how often". The grouping is a query over
`throws`, not a stored table, so the radii can be tuned without re-processing.

### `duel_paths` - routes to the opening duel

| Column | Notes |
|---|---|
| `demo_id`, `round`, `steamid` | the opening killer and the opening victim: two rows a round |
| `from_tick`, `to_tick` | freeze end to the opening kill |
| `points` | the route at 4 Hz, as `movement.json` samples it: about 80 points for a 20-second opening |

The opening comparison draws dozens of routes from dozens of demos. Without
this table the browser downloads every demo's `movement.json` (about 1 MB
each) to draw a few kilobytes of line; with it, the comparison is one query.
Only the two duel players are stored to start with, about 1 KB a row - routes
for all ten players (round starts for everyone) are a later choice, at five
times the size.

## Filling it

**A new sink, beside the payload builder.** `packages/moments` builds the rows
from `collector.Round`s, as `packages/payload` builds `movement.json` - so it
runs from a `.dem` or from a CSV folder alike (`csvsource`), in the same single
parse. It needs full tick data (release ticks and angles cannot come from the
4 Hz payload), which is why this happens at processing time and never in the
browser.

**The worker writes the rows** in its `publish` step, in the same transaction
that updates the demo's catalogue row: a demo is listed with its moments or not
at all. Re-processing deletes the demo's rows and inserts the new ones.

**Backfill** re-processes what is already published:

- uploads, from their kept original in R2 (`raw/<sha256>.dem.zst`) - a
  `reprocess <name>` command (new) - re-processing after a change is what
  the original is kept for (`docs/uploads.md`, Storage);
- demos published by hand, which have no kept original in R2, from their
  local `.dem` (`data/`, `m0nesy pug povs/`) through `demo-export -upload`.

## The views

### Opening comparison

`?view=openings&map=de_mirage&side=T&a=<steamid>&b=<steamid>`

- Every opening kill by each player on that map and side, routes from
  `duel_paths` drawn on one radar, colored per player, lined up at freeze end.
- A time slider (seconds from freeze end) shows where each player was at the
  same moment across all their rounds.
- The kill spots and their victims' positions, and the median time to the
  kill, per player.
- Any route opens that round in the replay, or adds it to the compare page.

Filters: map, side, won or lost the duel, weapon, demo kind (pug / match).

### Utility library

`?view=utility&map=de_mirage&player=<steamid|pro slug>&kind=smoke`

- Lineups (grouped throws) as standing spot → landing spot lines on the
  radar, sized by how often they are thrown.
- Selecting one shows the technique, the time in the round it is usually
  thrown, the practice command to copy, the replay at that moment, and its
  clip if one has been recorded.

### Compare, fed by search

The existing compare page takes any list of rounds from a search result - "his
five most recent T pistol rounds on Mirage" - instead of addresses typed by
hand. Its renderer already lines rounds up at start, plant or first kill.

## In-game clips

A row is already a complete clip job: the raw demo, a tick range (a few
seconds either side of the moment), and whose eyes to watch. `clip-list`
already writes exactly that as a CS Demo Manager job (`docs/clip-capture.md`).

**Recording needs the game.** CS Demo Manager drives CS2 itself, with Steam
running, on a Windows PC with a GPU, at roughly real time plus about a minute
to load each demo. It cannot run on Northflank or in the cloud worker. So:

- A **"Record this"** button on a kill, throw or round makes a row in a new
  `clip_requests` table (who asked, the moment, status).
- A **recording worker** on the owner's PC claims requests while the PC is
  idle - the game takes over the screen - records, and uploads the clip to
  R2 under `clips/`.
- The site shows the clip beside the 2D view.

**Recording time is the limit, not storage.** Measured 2026-12-31 on
m0NESY's full POV of `d4074bb7` (22 rounds, freeze end to death or round
end, 15 minutes of footage):

| | Per minute | His 22 rounds |
|---|---|---|
| CS Demo Manager's output (1080p60 H.264, 24 Mbps) | 181 MB | 2.7 GB |
| Re-encoded, libx264 CRF 26, 1080p60 | 51 MB | ~780 MB |
| Re-encoded, libx264 CRF 26, 720p60 | 23 MB | ~350 MB |
| Re-encoded, libx264 CRF 26, 720p30 | 21 MB | ~320 MB |

(One 82-second clip, round 10, mid-spray in smoke, so a hard case for the
encoder; 720p60 stays clean, crosshair included.) **Store 720p60**: an
eighth of the raw size, and 30 fps saves almost nothing more. At that rate
one player's POV of one demo is ~350 MB and all ten ~3.5 GB. Beyond R2's
free 10 GB storage is $0.015 per GB a month and downloads are free, so a
thousand player-demos (~350 GB) is about $5 a month (list prices as of
writing; check them).

What does not scale is the PC: those 15 minutes took 85 minutes to record
(CS2 reloads and seeks for every round), about 1.5 hours per player per
demo and 14 for all ten, plus ~8 minutes to re-encode one player's clips on
the CPU. So clips are still made on request or for chosen players, never
for everything; a per-day count matters more than a storage cap. The R2
storage gauge proposed for the dashboard belongs with this phase.

**Everything else is small.** Measured on the same page's data, gzipped,
and scaled to a 24-round demo with all ten players (240 player-rounds):

| | Per player-round | Per demo |
|---|---|---|
| A round's path, 4 Hz from freeze end, kills marked | ~0.8 KB | ~200 KB |
| Its keys (spans per key) | ~1.1 KB | ~260 KB |
| The page's whole-map radar of all ten players | ~20 KB | ~4.7 MB |

Paths need no new storage for one demo: `movement.json` already carries
every player at 4 Hz. A paths file per demo in R2 is for views across many
demos (a heatmap over fifty games should not download fifty 1 MB payloads);
in Postgres they would take the free 500 MB from ~3,000 demos to ~1,200.
The whole-map radar is not worth carrying: CS2's own HUD radar is in the
footage.

**What is burnt into a clip, and what the page draws over it.** Clips are
recorded with CS2's own HUD (`clip-list -hud`), radar included: what the
player saw is the point. CS Demo Manager's plugin adds a "who is talking"
box of its own, `csdm_voice_indicator`, which every sequence turns off
through its `cfg` - voices are muted, so it only covers the picture. Anything
optional is drawn by the page instead, so it can be switched off: the
whole-map radar of all ten players (off by default; the HUD radar is
preferred) and the player's keys.

**The keys are recorded, on FACEIT demos too.** FACEIT demos leave the pawn's
button mask empty, but every demo carries each client's user commands, and
since schema 1.7 the collector decodes them (`cmd_buttons`,
`round-collector-schema.md`). Every POV clip shows real keys, and the mouse
buttons are shown as Left and Right, not Fire and Scope: with real buttons,
right click is whatever the weapon does with it. A FACEIT folder parsed
before 1.7 has no keys, and the page falls back to working them out. W/A/S/D: undo one
tick of ground friction (`sv_friction` 5.2, `sv_stopspeed` 80) from the
previous velocity; what is left is what the keys added, turned into the
player's view, and a key is held when it exceeds 4 u/s. Checked against the
real buttons of two demos that recorded them: all four keys exactly right on
93.8% (nukepug) and 92.4% (05-11 Mirage) of ground ticks, best two ticks
before the movement shows it. In the air the movement says nothing, so the
keys are shown as unknown. Crouch, walk and scope are the player's state,
jump is leaving the ground upwards, left click is a shot event. The decoded
keys confirm the fallback: on the six m0NESY demos the worked-out W/A/S/D
match them on 92-94% of ground ticks, steady from the first half of a match to
the second.

## Access

Moments inherit their demo's visibility. A private demo's kills and throws are
as private as its replay. Today that rule lives in the Worker
(`worker/access.ts`), which filters the index and refuses payloads; the API
serving moments needs the same rule in SQL, against `demos.visibility` and
`demos.owner`. That puts one rule in two languages, which the project has done
once before (the session cookie) and handled with one shared test vector in
both test suites. The same is done here: a table of (viewer, demo) → visible
cases, run against both.

Pro demos sit behind sign-in, as the Pros pages do today (`signedOutMay`).

## Validation

Every derived number is checked against something already known (CLAUDE.md,
"Sanity-check derived numbers against the real world"):

- **Opening kills** in the index equal `analytics`' opening kills, demo by
  demo, for every demo to hand. A test, like `TestMatchesPythonExport`.
- **Kill counts** per player equal `demo_players.kills`.
- **Throw count** per round equals the trajectory count, and every throw
  with an effect finds its effect (the 1.7 join), with the unmatched counted.
- **Lineups, in game.** Five well-known Mirage smokes from the m0NESY demos
  (window from T spawn, jungle, stairs, CT, top mid) through their practice
  commands on a private server: they should land where the demo says. This is
  the only check that proves the angles and technique inference end to end.
- **Technique thresholds** checked against throws whose technique is known
  from watching the clip.

## Phases

| Phase | What | Depends on |
|---|---|---|
| 1 | Collector: `projectile_id` on utility rows (schema 1.7); kill positions; the `moments` sink and its tests | - |
| 2 | Migration for the five tables; the worker writes them on publish; `reprocess`; backfill every published demo | 1 |
| 3 | API: openings, throws and round search, with the visibility rule and its shared test cases | 2 |
| 4 | Site: opening comparison and utility library views; compare fed by search | 3 |
| 5 | Clips: `clip_requests`, the recording worker on the PC, the storage cap and gauge | 2 (and the PC) |

Phase 2 is useful before any page exists: the tables answer the same questions
from a notebook or `psql`. Phase 5 is independent of 3 and 4 and can come in
either order.

**What makes it worth more is data, not code.** Today there are five
published-or-local m0NESY demos, all on Mirage (a sixth crashed parser v5.2.0
and may parse under v5.3.0). Comparisons and the utility library need the
user's own demos uploaded, and more pros on more maps. Each new demo costs
about ten seconds of processing and nothing else.

## Open questions

- **Paths for everyone?** `duel_paths` stores the two duel players. Routes for
  all ten (round starts for every role) are five times the rows. Start with
  two?
- **Which steamids are "me"?** If you play on more than one account, the
  views should treat them as one player, as `pros.json` does for pros.
- **Who sees clips?** Clips of a public demo could be public; clips of your own
  games private. Or all private to start.
- **Clip budget.** Storage is cheap (above); the open question is how many
  hours of the PC's recording a day, and whose POVs get them.
- **Where lineups live.** Grouped on the fly per query (proposed), or curated -
  a pro's "real" lineups named and kept, like `pros.json` names pros.
