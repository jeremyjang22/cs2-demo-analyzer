# Clip capture

Record the moments the analytics already find (opening kills, multikills,
clutches, whole rounds) as video from one player's point of view, without
anyone scrubbing a demo by hand.

```
out/<demo>/  (round-collector)  or  data/<demo>.dem
   │  clip-list (Go, any machine)
   ▼
clips.json                 every clip: demo, round, start/end tick, player
csdm/<demo>.json           the same clips as CS Demo Manager video jobs
   │  copied to the recording laptop
   │  scripts/clips/record-clips.ps1 (Windows, CS2 installed)
   ▼
CS Demo Manager → CS2 + HLAE → FFmpeg → one video per clip (or one reel per demo)
```

The one rule still holds: Go writes files and nothing calls back. `clip-list`
does not know a laptop exists; the laptop never runs the parser.

## Why CS Demo Manager does the recording

Recording a clip means: launch CS2 through HLAE, load the demo, jump to a tick,
lock the camera to one player, start recording, stop at another tick, encode.
The fragile part is "at a tick". CS2's console has no reliable way to run a
command at a given demo tick, and recent CS2 updates have made `spec_player`
and `demo_gototick` on the same tick unreliable. A script that types into the
console over `-netconport` can only guess at timing.

[CS Demo Manager](https://cs-demo-manager.com) (free, open source) already
solves this with its own CS2 plugin that runs each command at the exact tick,
and it drives HLAE and FFmpeg for you. Its CLI takes a JSON list of sequences
(`csdm video --config-file`), which is what `clip-list -csdm` writes. So we
pick the moments; it does the camera work.

## 1. Make the clip list (any machine)

```sh
cd packages

# Desmond's openings, 3k+ rounds and won clutches across every parsed demo
go run ./clip-list -player Desmond -csdm ../out/_clips/csdm -out ../out/_clips/clips.json ../out

# straight from recordings, every kind, one reel per demo
go run ./clip-list -player 76561198000000001 -kinds opening,multikill,clutch,round \
    -reel -csdm ../out/_clips/csdm -demo-dir 'D:\cs2\demos' ../data/scrim1.dem
```

| Flag | Default | Meaning |
|---|---|---|
| `-player` | everyone | comma list of steamid64s or in-game names, resolved like `demo-analytics -team` |
| `-kinds` | `opening,multikill,clutch` | any of `opening`, `multikill`, `clutch`, `round`, `pov` |
| `-min-multi` | 3 | kills in one round that count as a multikill |
| `-all-clutches` | off | also record clutches that were lost |
| `-before` / `-after` | 3 / 2 | seconds of lead-in and tail around each moment |
| `-no-merge` | off | by default an opening that starts a 4k, or a 3k that is also a clutch, is one clip |
| `-csdm <dir>` | none | also write one CS Demo Manager job per demo |
| `-demo-dir` | `C:\demos` | where the `.dem` files are **on the laptop** |
| `-video-dir` | CSDM setting | where the laptop writes videos, one folder per demo |
| `-reel` | off | join each demo's clips into a single video |
| `-from-round-start` | off | start every clip at freeze end instead of `-before` seconds ahead; a player's clips in one round then merge into one |
| `-recording` | current (2) | the recording profile the jobs use; see below |
| `-ffmpeg` | none | ffmpeg.exe on the laptop, **required with `-csdm`**: it makes the profile's encode |

**Recording profiles** (`packages/recording`). How a clip is recorded is one
numbered profile, never separate flags, and every clip in the list carries
its profile's number into the published `clips.json`. `demo-catalog clips`
refuses a clip whose profile is not the current one, so a set recorded the
old way cannot reach the site unnoticed (#37):

| Profile | HUD | CS Demo Manager's voice box | Video |
|---|---|---|---|
| 1 (Dec 29) | kill feed only | on | 1920x1080, 60 fps, x264 CRF 18, CS2's recorder |
| **2** (current, Dec 31 on) | CS2's full HUD, radar included | off (`csdm_voice_indicator 0`) | the same |

Changing how clips are recorded is a new profile, never an edit to one:
clips already recorded keep their number and read as out of date.
`-recording 1` exists only to match clips already recorded that way.

What each kind covers:

- **opening**: the round's first kill, when the followed player got it.
- **multikill**: first to last kill of a round with `-min-multi` or more kills.
- **clutch**: from the moment the player is last alive to the end of the
  round, so a defuse or a hide is in it. Won clutches only unless `-all-clutches`.
- **round**: freeze end to round end, for every round the player played.
- **pov**: freeze end until the player dies (plus `-after`), or to round end
  if they live: the round as their POV shows it, one per round. What the
  site's POV view plays.

Every clip stays inside its own round. `clips.json` carries an `id`, a
`label` ("1v2 clutch, 2 kill(s), won"), the event ticks, and `sequence`, the
number CS Demo Manager names that clip's output by (`N-sequence`).

## 2. Set up the laptop (once)

1. Install CS2 through Steam and sign in.
2. Install [CS Demo Manager](https://cs-demo-manager.com/docs/installation)
   and go through its first start, including the PostgreSQL database it asks
   for. It only reads demos it has analysed, which is why the script runs
   `csdm analyze` first.
3. In CS Demo Manager, **Settings → Video**: install HLAE and FFmpeg with the
   buttons there (keep both updated; CS2 updates break old HLAE builds), pick
   HLAE as the recording system and FFmpeg as the encoder, and set resolution
   and framerate. The script never overrides these.
4. Make sure the `csdm` command works in PowerShell (`csdm help`). If it is not
   on PATH, pass `-Csdm "C:\...\csdm.exe"` to the script.
5. Record one sequence from the app by hand to check the whole chain works
   before automating it.

HLAE starts CS2 with `-insecure`, so VAC is off for that session and you
cannot join secure servers until CS2 is restarted normally. Use the laptop
only for recording while it runs.

## 3. Record

Copy the `.dem` files into the `-demo-dir` folder and the `csdm/` folder
anywhere on the laptop, then in PowerShell. The jobs always name
`<demo>.dem`: `clip-list` reads a `.dem.zst` in place, but CS Demo Manager
plays the demo in CS2, so the laptop needs it unpacked.

```powershell
.\scripts\clips\record-clips.ps1 -ConfigDir C:\clips\csdm
.\scripts\clips\record-clips.ps1 -ConfigDir C:\clips\csdm -Only scrim1 -SkipAnalyze
```

It records one demo at a time and prints a table of what worked. Leave the
laptop alone while it runs: CS2 takes over the screen.

Rough cost: recording runs at or below real time, so a clip list's printed
"seconds of footage" is a fair lower bound on how long the laptop is busy,
plus about a minute per demo for CS2 to start and load.

## 4. Keys overlay (optional)

`clip-overlay` draws the followed player's WASD, walk, duck, jump and both
mouse buttons, from the same `ticks.csv.gz` the parser wrote. It writes one `.ass` subtitle script
per clip and, given ffmpeg (built with libass, as the BtbN and gyan builds
are), burns it into a copy of each recorded clip:

```powershell
cd packages
go run ./clip-overlay -clips D:\nyadt\clips\clips.json -data D:\nyadt\out `
    -videos D:\nyadt\videos -ffmpeg "C:\...\ffmpeg.exe" -out D:\nyadt\videos\overlay
```

It is drawn afterwards, not by the game, so it works with either recorder and
needs nothing from CS Demo Manager. It shows what the demo recorded: the
input of each tick (the raw column is one tick late; corrected here), hidden
while the player is dead. There is deliberately no aim indicator: an earlier
version drew one from view angle changes, but the POV camera already shows
where the player is aiming, so it added nothing on video.

## 5. On the site

A pro's Rounds tab plays round clips (kind `pov`, or `round`) from the
site: the POV view, with a playlist of the rounds the filters leave and a
radar drawn over the video from the game's own tracks. To put them there,
from the machine holding the recordings, once the game is catalogued:

```powershell
cd packages
go run ./demo-catalog clips -list D:\nyadt\clips\m0nesy-pov\clips.json `
    -videos D:\nyadt\videos\m0nesy-pov -ffmpeg "C:\...\ffmpeg.exe" -dry-run
```

`-dry-run` says which clips it found and which it did not; without it, each
found clip is re-encoded to 720p60 (about 23 MB a minute, cached in
`out/_clips`, so a second run only uploads) and put beside the game in R2,
and the game's `clips.json` is merged and put last. A round recorded twice
uses the newest recording. `-env` picks the environment, as for `put`.

It says which recording profile each game's clips carry, and refuses, before
anything is encoded or uploaded, if any is not the current one - an older
profile, or none (a list written before clips carried one, or without
`-csdm`). `-old-recordings` publishes them anyway, on purpose.

Over the video the page draws the keys the player held, from the game's
`keys.json` (written by every export since #32): recorded where the demo
has them - every FACEIT demo, from its user commands - else inferred from
movement. Recorded keys carry no caption; inferred ones say "keys from
movement", and W/A/S/D dim while the player is in the air, where movement
says nothing about them. The overlay is the proof of concept's, sized to
the picture (#35). It is the same record
`clip-overlay` burns in, so a clip published here does not need it.

The clips follow the game's visibility: the Worker gates every file in a
game's folder by the game's index entry. The page places a clip in its round
by the round's `freeze_end` in `rounds.json`, so a game exported before that
field existed shows no clips until it is exported and put again.

## Known problems (November 2026)

Found on the first real run, CS Demo Manager 3.20.1, HLAE 2.193.0:

- **CS Demo Manager can't find `psql`.** Add `C:\Program Files\PostgreSQL\<version>\bin`
  to your user PATH and restart the app (and any open terminal).
- **"Invalid FFmpeg executable".** CS Demo Manager only accepts a build that
  reports a release number (`n7.1`, `9.0.2`), not a `master` build
  (`N-12345-g…`). The FFmpeg HLAE's installer ships works.
- **`EPERM … HLAE\ffmpeg\ffmpeg.ini`.** CS Demo Manager writes into HLAE's
  folder, which Program Files does not allow. Copy HLAE to a writable folder
  and point CS Demo Manager there.
- **The run hangs and the demo just plays.** The CS2 update of 2026-11-04 broke
  the CS2 plugin shipped with CS Demo Manager 3.20.1: it loads the sequences but
  never runs a command. The fixed `static/cs2/server.dll` from CS Demo Manager's
  main branch (commit ac9f858) works; drop it over the installed one (back the
  old one up) until a release ships it.
- **With that plugin, HLAE crashes CS2 on the first seek.** CS2's own recorder
  works, hence `-recorder CS` by default. You lose HLAE's killfeed control.
- **Clips look soft even though the file is 1080p.** CS Demo Manager starts
  CS2 at its *playback* resolution (Settings → Playback), not the video one, and
  FFmpeg then stretches the frames. Set playback to 1920x1080, windowed.
- **Low bitrate with `h264_nvenc`.** NVENC ignores CS Demo Manager's CRF and
  encoded at ~2 Mbps. libx264 at CRF 18 gives ~24 Mbps (about 3 MB a second).
- **The camera leaves the player.** CS2 moves the spectator camera to the
  killer when the watched player dies, and a mouse click cycles players.
  clip-list re-spectates the clip's player every half second; don't touch the
  machine while it records.

## Not done yet

- Recording with HLAE (see above).
- Triggering it from the web app's Watch links, or a queue the laptop polls.
