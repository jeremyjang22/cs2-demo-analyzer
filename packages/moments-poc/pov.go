package main

import (
	"encoding/json"
	"fmt"
	"html/template"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/jeremyjang22/cs2-demo-analyzer/packages/analytics"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/moments"
)

// povRow is one round instance as the page needs it.
type povRow struct {
	Demo         string   `json:"demo"`
	Short        string   `json:"short"`
	Map          string   `json:"map"`
	Round        int32    `json:"round"`
	Side         string   `json:"side"`
	Spawn        string   `json:"spawn"`
	TeamBuy      string   `json:"teamBuy"`
	EnemyBuy     string   `json:"enemyBuy"`
	Equip        int32    `json:"equip"`
	Kills        int      `json:"kills"`
	Headshots    int      `json:"hs"`
	Weapons      []string `json:"weapons"`
	Classes      []string `json:"classes"`
	OpeningKill  bool     `json:"openingKill"`
	OpeningDeath bool     `json:"openingDeath"`
	Died         bool     `json:"died"`
	DeathSeconds float32  `json:"deathSec"`
	KilledBy     string   `json:"killedBy"`
	DeathWeapon  string   `json:"deathWeapon"`
	Saved        bool     `json:"saved"`
	Won          bool     `json:"won"`
	Tags         []string `json:"tags"`
	Video        string   `json:"video"` // file URL; "" when not recorded
	Key          string   `json:"key"`   // "<demo>/<round>", for the radar's track
	Path         *povPath `json:"path,omitempty"`
}

type povSpawn struct {
	Name string  `json:"name"`
	Side string  `json:"side"`
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
}

// povMap is what the page needs to draw one map: its radar images and
// scale, and its spawns. Spawn names (T1, CT3) are per map, so the Spawn
// filter, the paths and the replay all show one map at a time.
type povMap struct {
	Name     string       `json:"name"`
	W        int          `json:"w"`
	H        int          `json:"h"`
	Scale    float64      `json:"scale"`
	Lower    bool         `json:"lower"`
	Img      template.URL `json:"img"`
	LowerImg template.URL `json:"lowerImg,omitempty"`
	Spawns   []povSpawn   `json:"spawns"`
}

// povData is all the template fills in; the page counts demos and clips
// per map itself, from the rows.
type povData struct {
	Player string
	JSON   template.JS
}

// povMaps resolves -map for the pov page: a comma-separated list, or "all"
// for every map the player appears on in the demos given.
func povMaps(spec string, demos []*demo, player uint64) []string {
	if spec != "all" {
		return strings.Split(spec, ",")
	}
	var out []string
	for _, d := range demos {
		if _, played := d.Names[player]; played && !contains(out, d.Map) {
			out = append(out, d.Map)
		}
	}
	sort.Strings(out)
	return out
}

// povPage writes the round-instance browser for one player: every round
// they played on the maps given, labelled, filterable, and - where clip-
// list's pov clips have been recorded - playable one after another as a POV
// video of exactly the rounds the filters leave. One file holds every map;
// the page shows one at a time and switches in place.
func povPage(out, radarDir string, demos []*demo, maps []string, player uint64, clipsFiles []string, videoDir, videoBase string) error {
	videos := map[string]povClip{}
	for _, c := range clipsFiles {
		v, err := povVideos(c, videoDir, videoBase, player)
		if err != nil {
			return err
		}
		for k, clip := range v {
			videos[k] = clip
		}
	}
	names := map[uint64]string{}
	var rows []povRow
	var pages []povMap
	tracks := map[string]*povTrack{}
	for _, m := range maps {
		mr, mp, mt, err := povMapRows(radarDir, demos, m, player, videos, names)
		if err != nil {
			return err
		}
		if len(mr) == 0 {
			continue // maps given but not played on: nothing to show
		}
		rows = append(rows, mr...)
		pages = append(pages, mp)
		for k, t := range mt {
			tracks[k] = t
		}
	}
	if len(rows) == 0 {
		return fmt.Errorf("no round of %d on %s", player, strings.Join(maps, ", "))
	}
	// the map he played most first: the page opens on it
	count := map[string]int{}
	for _, r := range rows {
		count[r.Map]++
	}
	sort.SliceStable(pages, func(i, j int) bool { return count[pages[i].Name] > count[pages[j].Name] })
	blob, err := json.Marshal(map[string]any{"rows": rows, "maps": pages, "tracks": tracks})
	if err != nil {
		return err
	}
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	defer f.Close()
	return povTmpl.Execute(f, povData{
		Player: names[player],
		JSON:   template.JS(strings.ReplaceAll(string(blob), "</", `<\/`)),
	})
}

// povMapRows is one map's share of the page: the player's rounds on it,
// its radar and spawns, and the tracks of its recorded rounds. names
// gathers every player's name as the demos are read.
func povMapRows(radarDir string, demos []*demo, mapName string, player uint64, videos map[string]povClip, names map[uint64]string) ([]povRow, povMap, map[string]*povTrack, error) {
	mp := povMap{Name: mapName}
	rd, err := readRadar(radarDir, mapName)
	if err != nil {
		return nil, mp, nil, err
	}
	mp.W, mp.H, mp.Scale, mp.Lower, mp.Img, mp.LowerImg = rd.W, rd.H, rd.Scale, rd.HasLower, rd.DataURI, rd.Lower
	// Spawns are named from every player on the map, not only this one, so
	// that the names cover every spawn point and agree between players.
	var all []moments.Instance
	n := 0
	for _, d := range demos {
		if d.Map != mapName {
			continue
		}
		n++
		for id, nm := range d.Names {
			names[id] = nm
		}
		all = append(all, moments.Instances(d.Set, d.Name, d.Map)...)
	}
	if n == 0 {
		return nil, mp, nil, nil
	}
	moments.NameSpawns(all)

	type acc struct {
		x, y float64
		n    int
		side string
	}
	spawnAt := map[string]*acc{}
	var rows []povRow
	for _, in := range all {
		if in.Spawn != "" {
			a := spawnAt[in.Spawn]
			if a == nil {
				a = &acc{side: in.Side}
				spawnAt[in.Spawn] = a
			}
			x, y := rd.px(in.SpawnX, in.SpawnY)
			a.x, a.y, a.n = a.x+x, a.y+y, a.n+1
		}
		if in.SteamID != player {
			continue
		}
		classes := []string{} // never null in the page: every filter count reads it
		for _, w := range in.Weapons {
			if c := moments.WeaponClass(w); !contains(classes, c) {
				classes = append(classes, c)
			}
		}
		r := povRow{
			Demo: in.Demo, Short: short(in.Demo), Map: mapName, Round: in.Round, Side: in.Side, Spawn: in.Spawn,
			TeamBuy: in.TeamBuy, EnemyBuy: in.EnemyBuy, Equip: in.Equip,
			Kills: in.Kills, Headshots: in.Headshots, Weapons: in.Weapons, Classes: classes,
			OpeningKill: in.OpeningKill, OpeningDeath: in.OpeningDeath,
			Died: in.Died, DeathSeconds: in.DeathSeconds, DeathWeapon: in.DeathWeapon,
			Saved: in.Saved, Won: in.Won, Tags: in.Tags(),
			Video: videos[fmt.Sprintf("%s/%d", in.Demo, in.Round)].URL,
			Key:   fmt.Sprintf("%s/%d", in.Demo, in.Round),
		}
		if in.KilledBy != 0 {
			r.KilledBy = names[in.KilledBy]
		}
		rows = append(rows, r)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Demo != rows[j].Demo {
			return rows[i].Demo < rows[j].Demo
		}
		return rows[i].Round < rows[j].Round
	})
	for name, a := range spawnAt {
		mp.Spawns = append(mp.Spawns, povSpawn{Name: name, Side: a.side, X: a.x / float64(a.n), Y: a.y / float64(a.n)})
	}
	sort.Slice(mp.Spawns, func(i, j int) bool { return spawnLess(mp.Spawns[i].Name, mp.Spawns[j].Name) })

	tracks, paths, err := povTracks(rd, demos, mapName, player, videos)
	if err != nil {
		return nil, mp, nil, err
	}
	for i := range rows {
		rows[i].Path = paths[rows[i].Key]
	}
	return rows, mp, tracks, nil
}

// spawnLess orders T1 < T2 < T10 < CT1.
func spawnLess(a, b string) bool {
	sa, na := splitSpawn(a)
	sb, nb := splitSpawn(b)
	if sa != sb {
		return sa > sb // T before CT
	}
	return na < nb
}

func splitSpawn(s string) (string, int) {
	i := strings.IndexAny(s, "0123456789")
	if i < 0 {
		return s, 0
	}
	n, _ := strconv.Atoi(s[i:])
	return s[:i], n
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// povVideos maps "<demo>/<round>" to the recorded pov clip of the player.
// Video time 0 is the clip's start tick: CS Demo Manager's files run exactly
// (end-start)/tickrate seconds, measured on all 22 of m0NESY's d4074bb7 clips.
// CS Demo Manager writes sequence N of a job as
// <videoDir>/<demo>/<run>/sequence-N-tick-*.mp4, a new <run> folder each time;
// the newest file wins when a clip was recorded more than once.
//
// The page links each clip as a file URL, which plays when the page is
// opened off disk. A page served over http may not play a file URL, so with
// videoBase a clip is linked as videoBase + its path inside videoDir instead:
// "/pov-videos/" is the web app's dev server serving videoDir (POV_VIDEOS in
// vite.config.ts).
func povVideos(clipsFile, videoDir, videoBase string, player uint64) (map[string]povClip, error) {
	out := map[string]povClip{}
	if clipsFile == "" || videoDir == "" {
		return out, nil
	}
	raw, err := os.ReadFile(clipsFile)
	if err != nil {
		return nil, err
	}
	var list struct {
		Clips []analytics.Clip `json:"clips"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	for _, c := range list.Clips {
		if c.SteamID != strconv.FormatUint(player, 10) || !contains(c.Kinds, analytics.ClipPOV) {
			continue
		}
		files, _ := filepath.Glob(filepath.Join(videoDir, c.Demo, "*", fmt.Sprintf("sequence-%d-tick-*.mp4", c.Sequence)))
		var best string
		var bestT int64
		for _, f := range files {
			if st, err := os.Stat(f); err == nil && st.Size() > 0 && st.ModTime().UnixNano() > bestT {
				best, bestT = f, st.ModTime().UnixNano()
			}
		}
		if best != "" {
			u := url.URL{Scheme: "file", Path: "/" + filepath.ToSlash(best)}
			link := u.String()
			if rel, err := filepath.Rel(videoDir, best); err == nil && videoBase != "" {
				link = videoBase + (&url.URL{Path: filepath.ToSlash(rel)}).EscapedPath()
			}
			out[fmt.Sprintf("%s/%d", c.Demo, c.Round)] = povClip{URL: link, Start: c.StartTick, End: c.EndTick}
		}
	}
	return out, nil
}

var povTmpl = template.Must(template.New("pov").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><title>{{.Player}} · round instances</title>
<style>
:root { --surface:#191919; --panel:#222; --text:#efefef; --muted:#9c9c9c; --a:#338ced; --line:#383838; --chip:#2c2c2c; }
* { box-sizing:border-box; }
body { margin:0; background:var(--surface); color:var(--text); font:14px/1.45 system-ui, sans-serif; }
main { max-width:1640px; margin:0 auto; padding:20px 24px; }
h1 { font-size:20px; margin:0 0 4px; } h2 { font-size:15px; margin:0 0 8px; }
p.sub { color:var(--muted); margin:0 0 14px; }
.filters { display:flex; flex-wrap:wrap; gap:8px; margin-bottom:14px; align-items:center; }
.dd { position:relative; }
.ddbtn { background:var(--chip); color:var(--text); border:1px solid var(--line); border-radius:6px; padding:4px 10px; font:inherit; font-size:12px; cursor:pointer; max-width:260px; white-space:nowrap; overflow:hidden; text-overflow:ellipsis; }
.ddbtn:hover { border-color:#666; } .ddbtn.on { border-color:var(--a); }
.ddbtn:focus-visible { outline:2px solid var(--a); outline-offset:2px; }
.ddbtn .ddl { color:var(--muted); margin-right:4px; }
.ddpanel { position:absolute; top:calc(100% + 4px); left:0; z-index:10; background:var(--panel); border:1px solid var(--line); border-radius:6px; padding:6px; min-width:190px; max-height:340px; overflow:auto; box-shadow:0 6px 18px rgba(0,0,0,.5); }
.ddpanel label { display:flex; gap:8px; align-items:center; padding:4px 6px; border-radius:4px; cursor:pointer; font-size:13px; }
.ddpanel label:hover { background:#2c2c2c; }
.ddpanel input { accent-color:var(--a); margin:0; }
.ddpanel em { margin-left:auto; padding-left:12px; color:var(--muted); font-style:normal; font-variant-numeric:tabular-nums; font-size:12px; }
.ddpanel label.none span, .ddpanel label.none em { opacity:.45; }
.ddnote { color:var(--muted); font-size:11px; padding:2px 6px 4px; }
button.chip { background:var(--chip); color:var(--text); border:1px solid var(--line); border-radius:14px; padding:3px 10px; font:inherit; font-size:12px; cursor:pointer; }
button.chip:hover { border-color:#666; }
button.chip.on { background:var(--a); border-color:var(--a); color:#fff; }
button.chip:focus-visible { outline:2px solid var(--a); outline-offset:2px; }
.layout { display:grid; grid-template-columns:minmax(0,1fr) 440px; gap:20px; align-items:start; }
.card { background:var(--panel); border:1px solid var(--line); border-radius:8px; padding:14px; }
svg { width:100%; height:auto; display:block; border-radius:4px; }
.spawn { cursor:pointer; }
.spawn circle { stroke:#191919; }
.spawn.on circle { stroke:#fff; }
.spawn.dim { opacity:.35; }
.spawn text { fill:var(--text); font-weight:600; paint-order:stroke; stroke:#191919; pointer-events:none; }
#map { aspect-ratio:1; background:#111; cursor:zoom-in; touch-action:none; user-select:none; }
#map.zoomed { cursor:grab; } #map.panning { cursor:grabbing; }
#map .route { fill:none; stroke-linejoin:round; stroke-linecap:round; pointer-events:none; }
#map .hit { fill:none; stroke:transparent; }
#map .hit.play { cursor:pointer; }
.mapctl { display:flex; gap:6px; align-items:center; flex-wrap:wrap; margin:0 0 8px; }
.mapctl .sep { width:1px; height:18px; background:var(--line); margin:0 4px; }
.heatkey { display:inline-flex; align-items:center; gap:6px; margin-left:auto; color:var(--muted); font-size:12px; }
.heatkey i { display:inline-block; width:90px; height:8px; border-radius:4px; background:linear-gradient(90deg, rgba(255,140,20,.12), rgba(255,160,40,.6), rgba(255,236,190,.95)); }
#map .r.dim { opacity:.18; }
#map .r.hi .route { opacity:1; }
#map .r.hi.ph .route { opacity:.3; }   /* the playhead draws this one */
#playhead { pointer-events:none; } #playhead polyline, #playhead line { fill:none; stroke-linejoin:round; stroke-linecap:round; }
#mapNote { min-height:20px; margin-top:6px; }
table { border-collapse:collapse; width:100%; font-variant-numeric:tabular-nums; font-size:13px; }
th, td { text-align:right; padding:4px 6px; border-bottom:1px solid var(--line); }
th:first-child, td:first-child { text-align:left; } th { color:var(--muted); font-weight:500; }
tr.click { cursor:pointer; } tr.click:hover td { background:#2a2a2a; }
.bar { display:inline-block; height:8px; border-radius:0 4px 4px 0; background:var(--a); vertical-align:middle; margin-right:6px; }
video { width:100%; background:#000; border-radius:6px; display:block; aspect-ratio:16/9; }
.stage { position:relative; container-type:inline-size; }
/* the player's keys, lit while down; above the video's control bar */
#keys { position:absolute; left:50%; bottom:13%; transform:translateX(-50%); display:none; pointer-events:none; gap:1.6cqw; align-items:flex-end; font-size:1.05cqw; }
#keys.on { display:flex; }
#keys .grid { display:grid; grid-template-columns:repeat(3,3.4cqw); grid-auto-rows:3.4cqw; gap:.35cqw; }
#keys .k { display:grid; place-items:center; border-radius:.5cqw; background:rgba(15,15,15,.6); border:1px solid rgba(255,255,255,.28); color:#cfcfcf; font-weight:600; }
#keys .k.down { background:#efefef; color:#111; border-color:#efefef; }
#keys .grid.air .k:not(.down) { opacity:.35; }
#keys .mods { display:grid; grid-template-columns:repeat(3,5.2cqw); grid-auto-rows:2.4cqw; gap:.35cqw; }
/* the mouse: its two buttons light like the keys; the body is outline only */
#keys .mouse { width:4.9cqw; height:7.15cqw; overflow:visible; }
#keys .mouse .body { fill:rgba(15,15,15,.6); stroke:rgba(255,255,255,.28); stroke-width:1; }
#keys .mouse .k { fill:rgba(15,15,15,.6); stroke:rgba(255,255,255,.28); stroke-width:1; }
#keys .mouse .k.down { fill:#efefef; stroke:#efefef; }
#keys .mouse .wheel { fill:rgba(255,255,255,.35); }
.playctl { display:flex; gap:6px; align-items:center; margin-top:8px; flex-wrap:wrap; }
.playctl > span { color:var(--muted); font-size:12px; margin-right:2px; }
.playctl .sep { width:10px; }
#pos { font-variant-numeric:tabular-nums; color:var(--muted); font-size:12px; margin-left:4px; }
.hint { margin-left:auto; color:var(--muted); font-size:11px; white-space:nowrap; }
.hint kbd { display:inline-block; min-width:16px; padding:0 4px; margin:0 1px; border:1px solid var(--line); border-bottom-width:2px; border-radius:4px; background:var(--chip); color:var(--text); font:inherit; text-align:center; }
#keys .src { position:absolute; left:0; right:0; top:100%; margin-top:.4cqw; text-align:center; color:#cfcfcf; font-size:.9cqw; text-shadow:0 0 3px #000; white-space:nowrap; }
/* pointer-events none: the video's own controls stay usable underneath */
#radar { position:absolute; left:12px; top:12px; width:27%; aspect-ratio:1; border-radius:6px; pointer-events:none; background:rgba(10,10,10,.55); display:none; }
#radar.big { width:46%; }
#radar.two { width:46%; aspect-ratio:2; } #radar.two.big { width:80%; }
.overlayctl { display:flex; gap:6px; align-items:center; margin-top:8px; flex-wrap:wrap; }
.overlayctl > span { color:var(--muted); font-size:12px; margin-right:2px; }
.now { margin:8px 0 0; min-height:40px; }
.now b { font-weight:600; }
.controls { display:flex; gap:8px; margin-top:8px; align-items:center; }
.list { margin:10px -14px -14px; max-height:calc(var(--vh, 100vh)*.44); overflow:auto; border-top:1px solid var(--line); }
.inst { display:grid; grid-template-columns:24px minmax(0,1fr) auto; gap:4px 10px; align-items:center; padding:7px 14px; border-bottom:1px solid var(--line); cursor:pointer; }
.inst .l1 { white-space:nowrap; overflow:hidden; text-overflow:ellipsis; } .inst .l2 { margin-top:2px; line-height:1.6; }
.inst .end { text-align:right; white-space:nowrap; }
.inst:hover { background:#2a2a2a; } .inst.playing { background:#1d2a38; }
.inst .play { width:24px; height:24px; border-radius:50%; border:1px solid var(--line); display:grid; place-items:center; font-size:10px; }
.inst.novid { cursor:default; } .inst.novid .play { opacity:.3; }
.tag { display:inline-block; background:var(--chip); border-radius:10px; padding:0 7px; margin:1px 2px 1px 0; font-size:12px; color:var(--muted); }
.tag.hi { color:var(--text); border:1px solid #555; }
.muted { color:var(--muted); } .small { font-size:12px; }
a { color:var(--a); }
/* one file, two pages: ?view=map is the large replay map, anything else the clips */
body:not(.map) .map-only, body.map .pov-only { display:none !important; }
/* Embedded (?embed): inside the web app's pro page, which has the player's
   name, its own nav and the site's palette. The page grows to its content
   there, so viewport heights come from the parent as --vh: 100vh inside an
   iframe sized to its content would grow it forever. */
html.embed { color-scheme:dark; overflow:hidden; background:#0d0d0d; }
body.embed { --surface:#0d0d0d; --panel:#1a1a19; --chip:#242422; --line:#2c2c2a; --muted:#898781; --a:#3987e5; }
body.embed main { max-width:none; padding:0 0 4px; }
body.embed .head h1 { display:none; }
/* the site's own tabs sit just above, so these share the map switch's row */
body.embed .head { margin-bottom:14px; }
body.embed .head .tabs { margin:0 0 0 auto; border:0; }
.head { display:flex; align-items:center; gap:14px; flex-wrap:wrap; }
.head h1 { margin:0; }
.mapsw { display:flex; gap:6px; }
.mapsw button { background:var(--chip); border:1px solid var(--line); color:var(--muted); font:inherit; font-size:13px; font-weight:600; padding:4px 12px; border-radius:999px; cursor:pointer; }
.mapsw button:hover { color:var(--text); }
.mapsw button[aria-pressed="true"] { color:var(--text); border-color:var(--a); }
.mapsw button .n { font-weight:400; color:var(--muted); margin-left:6px; font-variant-numeric:tabular-nums; }
.mapsw button:focus-visible { outline:2px solid var(--a); outline-offset:1px; }
.tabs { display:flex; gap:2px; border-bottom:1px solid var(--line); margin:8px 0 12px; }
.tabs button { background:none; border:0; border-bottom:2px solid transparent; margin-bottom:-1px; color:var(--muted); font:inherit; font-weight:600; padding:6px 14px; cursor:pointer; }
.tabs button:hover { color:var(--text); }
.tabs button[aria-selected="true"] { color:var(--text); border-bottom-color:var(--a); }
.tabs button:focus-visible { outline:2px solid var(--a); outline-offset:-2px; }
.plhead { display:flex; align-items:baseline; gap:8px; flex-wrap:wrap; }
.plhead h2 { margin:0; } .plhead .controls { width:100%; margin-top:6px; }
.maplayout { display:grid; grid-template-columns:minmax(0,1fr) 300px; gap:20px; align-items:start; }
body.map #map { width:auto; height:calc(var(--vh, 100vh) - 250px); min-height:440px; max-width:100%; margin:0 auto; }
#anim { pointer-events:none; } #anim polyline, #anim line { fill:none; stroke-linejoin:round; stroke-linecap:round; }
.animctl .row { display:flex; gap:6px; align-items:center; flex-wrap:wrap; margin:8px 0; }
.animctl .row > span:first-child { color:var(--muted); font-size:12px; min-width:42px; }
#aSlider { width:100%; accent-color:var(--a); margin:4px 0; }
#aTime { font-variant-numeric:tabular-nums; font-size:13px; }
.legend { list-style:none; padding:0; margin:12px 0 0; font-size:12px; color:var(--muted); }
.legend li { display:flex; align-items:center; gap:8px; margin:5px 0; }
.legend svg { width:18px; height:18px; flex:none; }
.animctl .hint { white-space:normal; }
</style></head><body><main>
<div class="head"><h1>{{.Player}}</h1><div class="mapsw" id="mapSw" role="group" aria-label="Map"></div></div>
<div class="tabs" role="tablist"><button type="button" role="tab" data-mode="pov">POV</button><button type="button" role="tab" data-mode="map">2D replay</button></div>
<p class="sub pov-only" id="subPov"></p>
<p class="sub map-only">Every round the filters leave, replayed together from freeze end: where he went from each spawn, and when. Click a spawn to follow its rounds; click a route to watch that round from his view, from that moment.</p>

<div class="filters" id="filters"></div>

<div class="layout pov-only">
<div>
 <section class="card">
  <div class="stage"><video id="vid" controls preload="metadata"></video><canvas id="radar"></canvas>
   <div id="keys"><div class="grid" id="kWASD"><div></div><div class="k" data-k="w">W</div><div></div><div class="k" data-k="a">A</div><div class="k" data-k="s">S</div><div class="k" data-k="d">D</div></div>
    <div class="mods"><div class="k" data-k="walk">Walk</div><div class="k" data-k="crouch">Crouch</div><div class="k" data-k="jump">Jump</div></div>
    <svg class="mouse" viewBox="0 0 40 58" aria-label="mouse buttons"><path class="body" d="M2 26 H38 V39 A18 18 0 0 1 2 39 Z"/><path class="k" data-k="left" d="M19 2.1 A18 18 0 0 0 2 20 V24 H19 Z"/><path class="k" data-k="right" d="M21 2.1 A18 18 0 0 1 38 20 V24 H21 Z"/><rect class="wheel" x="18.6" y="7" width="2.8" height="9" rx="1.4"/></svg>
    <div class="src" id="kSrc"></div></div></div>
  <div class="overlayctl" id="overlayCtl"><span>Overlay</span></div>
  <div class="playctl" id="playCtl"><span>Speed</span><span id="speeds"></span><span class="sep"></span>
   <button class="chip" id="frameBack" title="pause and step back one frame (,)">◀ Frame</button>
   <button class="chip" id="frameFwd" title="pause and step forward one frame (.)">Frame ▶</button>
   <span id="pos"></span>
   <span class="hint"><kbd>,</kbd><kbd>.</kbd> frame <kbd>[</kbd><kbd>]</kbd> speed <kbd>space</kbd> play</span></div>
  <div class="now" id="now"><span class="muted">Pick a round from the playlist, or Play filtered.</span></div>
 </section>
 <section class="card" style="margin-top:16px">
  <h2>By spawn <span class="muted small">- the rounds the other filters leave</span></h2>
  <table id="bySpawn"></table>
  <p class="muted small">Opening kill: he made the round's first kill. Opening death: he was it. Spawns are numbered north to south on the radar, then west to east.</p>
 </section>
</div>
<div>
 <!-- the playlist sits beside the video, as on a video site: the rounds the
      filters leave, the one playing marked, Next and Play filtered above -->
 <section class="card playlist">
  <div class="plhead"><h2>Playlist</h2><span class="muted small" id="count"></span>
   <div class="controls">
    <button class="chip" id="playAll">▶ Play filtered</button>
    <button class="chip" id="prev">◀ Prev</button>
    <button class="chip" id="next">Next ▶</button>
   </div></div>
  <div class="list" id="list"></div>
 </section>
 <div id="smallMap" style="margin-top:16px"></div>
</div>
</div>

<div class="maplayout map-only">
 <div id="bigMap"></div>
 <section class="card animctl">
  <h2>Replay</h2>
  <div class="row"><button class="chip" id="aPlay" style="min-width:74px">▶ Play</button><span id="aTime"></span></div>
  <input type="range" id="aSlider" min="0" max="1" step="0.05" value="0" aria-label="time after freeze end">
  <div class="row"><span>Speed</span><span id="aSpeeds"></span></div>
  <div class="row"><span>Trail</span><span id="aTrails"></span></div>
  <p class="small muted" id="aNote"></p>
  <ul class="legend">
   <li><svg viewBox="-9 -9 18 18"><circle r="5" fill="#e8a93a" stroke="#fff" stroke-width="1.5"/></svg>him in one round, T (CT is blue)</li>
   <li><svg viewBox="-9 -9 18 18"><path d="M-5 -5L5 5M5 -5L-5 5" stroke="#ff5a52" stroke-width="2"/></svg>where he died</li>
   <li><svg viewBox="-9 -9 18 18"><circle r="5" fill="none" stroke="#e8a93a" stroke-width="1.5"/></svg>alive when the round ended</li>
   <li><svg viewBox="-9 -9 18 18"><circle r="4" fill="#fff" stroke="#111"/></svg>an enemy he killed, from the moment he did</li>
  </ul>
  <p class="hint" style="margin:12px 0 0"><kbd>space</kbd> play <kbd>←</kbd><kbd>→</kbd> 1 s <kbd>[</kbd><kbd>]</kbd> speed</p>
 </section>
</div>
<section class="card" id="mapCard">
  <h2>Paths <span class="muted small">- click a spawn · scroll to zoom · drag to pan · double-click resets</span></h2>
  <div class="mapctl" id="mapCtl"></div>
  <svg id="map" viewBox="0 0 1024 1024"><defs><clipPath id="clipU"><rect id="clipURect"/></clipPath><clipPath id="clipL"><rect id="clipLRect"/></clipPath></defs><image id="upperImg" opacity=".6"/><image id="lowerImg" opacity=".6"/><g id="heat"></g><g id="paths"></g><g id="spawnDots"></g><g id="anim"></g><g id="playhead"></g><g id="floorLabels"></g></svg>
  <div class="small muted" id="mapNote"></div>
 </section>
</main>
<script>
const D = {{.JSON}};
// One file, two tabs: POV (the clips) and 2D replay (the large map that
// replays every round at once), switched in place so the filters, the zoom
// and the spawn picked carry over; ?view=map opens on the replay. The map
// card is written once and moved to whichever tab is showing.
let MODE = new URLSearchParams(location.search).get("view")==="map" ? "map" : "pov";
const EMBED = new URLSearchParams(location.search).has("embed");
document.documentElement.classList.toggle("embed", EMBED);
document.body.classList.toggle("embed", EMBED);
if (EMBED) document.querySelector(".head").appendChild(document.querySelector(".tabs"));
function placeMode() {
 document.body.classList.toggle("map", MODE==="map");
 document.getElementById(MODE==="map" ? "bigMap" : "smallMap").appendChild(document.getElementById("mapCard"));
 for (const b of document.querySelectorAll(".tabs button")) b.setAttribute("aria-selected", String(b.dataset.mode===MODE));
}
placeMode();
// Every map he played is in this file; the page shows one at a time (spawn
// names, the paths and the replay all belong to one map) and the switch
// above swaps M and rows in place. ?map= opens on one; the default is the
// map he played most, first in D.maps.
const PLAYER = {{.Player}};
const mapTitle = n=>{ const s = n.replace(/^de_/,""); return s.charAt(0).toUpperCase()+s.slice(1); };
let M = D.maps.find(m=>m.name===new URLSearchParams(location.search).get("map")) || D.maps[0];
let rows = D.rows.filter(r=>r.map===M.name);
const F = { side:new Set(), teamBuy:new Set(), enemyBuy:new Set(), what:new Set(), weapon:new Set(), spawn:new Set(), demo:new Set() };
let groups;
const groupsFor = ()=>[
 ["side", "Side", ["T","CT"], (r,v)=>r.side===v],
 ["teamBuy", "Buy", ["pistol","eco","force","full"], (r,v)=>r.teamBuy===v],
 ["enemyBuy", "Against", ["pistol","eco","force","full"], (r,v)=>r.enemyBuy===v],
 ["what", "Round", ["opening kill","opening death","multikill","no kill","survived","save","won","lost"], (r,v)=>
   v==="opening kill"?r.openingKill : v==="opening death"?r.openingDeath : v==="multikill"?r.kills>=2 :
   v==="no kill"?r.kills===0 : v==="survived"?!r.died : v==="save"?r.saved : v==="won"?r.won : !r.won],
 ["weapon", "Kill with", ["rifle","awp","pistol","smg","heavy","sniper","grenade"], (r,v)=>r.classes.includes(v)],
 ["spawn", "Spawn", M.spawns.map(s=>s.name), (r,v)=>r.spawn===v],
 ["demo", "Demo", [...new Set(rows.map(r=>r.demo))], (r,v)=>r.demo===v, d=>d.replace(/^1-/,"").slice(0,8)],
];
// Within a group the chosen values are alternatives (any of); across groups
// all must hold. "Round" is the exception: its values are all required,
// so "opening kill" + "won" means both.
function pass(r, skip) {
 for (const [key,,,test] of groups) {
  if (key===skip || !F[key].size) continue;
  const vals=[...F[key]];
  if (key==="what" ? !vals.every(v=>test(r,v)) : !vals.some(v=>test(r,v))) return false;
 }
 return true;
}
// One dropdown of checkboxes per group. Each option shows how many rounds
// it would leave with the other filters as they are, so an empty choice is
// visible before it is made.
const filtersEl = document.getElementById("filters");
const dds = [];
const clear = document.createElement("button"); clear.className="chip"; clear.textContent="Clear all";
clear.onclick = ()=>{ for (const k in F) F[k].clear(); render(); };
// rebuilt on a map switch: the Spawn and Demo choices are that map's
function buildFilters() {
 groups = groupsFor(); filtersEl.innerHTML = ""; dds.length = 0;
 for (const [key,label,vals,test,name] of groups) {
 const w = document.createElement("div"); w.className="dd";
 const b = document.createElement("button"); b.type="button"; b.className="ddbtn";
 b.setAttribute("aria-haspopup","true"); b.setAttribute("aria-expanded","false");
 const p = document.createElement("div"); p.className="ddpanel"; p.hidden=true;
 if (key==="what") p.innerHTML = '<div class="ddnote">every one ticked must hold</div>';
 const labels = vals.map(v=>{
  const l = document.createElement("label");
  l.innerHTML = '<input type="checkbox"><span></span><em></em>';
  l.querySelector("span").textContent = name?name(v):v;
  const cb = l.querySelector("input");
  cb.onchange = ()=>{ cb.checked?F[key].add(v):F[key].delete(v); render(); };
  p.appendChild(l); return l;
 });
 b.onclick = e=>{ e.stopPropagation(); const open = p.hidden; closeDropdowns(); p.hidden = !open; b.setAttribute("aria-expanded", String(open)); };
 w.append(b,p); filtersEl.appendChild(w);
 dds.push({key,label,vals,test,name,b,p,labels});
 }
 filtersEl.appendChild(clear);
}
buildFilters();
function closeDropdowns(){ for (const d of dds) { d.p.hidden=true; d.b.setAttribute("aria-expanded","false"); } }
document.addEventListener("click", e=>{ if (!e.target.closest(".dd")) closeDropdowns(); });
document.addEventListener("keydown", e=>{ if (e.key==="Escape") closeDropdowns(); });
function syncFilters() {
 for (const d of dds) {
  const sel = d.vals.filter(v=>F[d.key].has(v));
  d.b.textContent = "";
  const l = document.createElement("span"); l.className="ddl"; l.textContent=d.label; d.b.appendChild(l);
  d.b.append((sel.length ? sel.map(v=>d.name?d.name(v):v).join(d.key==="what"?" + ":", ") : "any")+" ▾");
  d.b.title = sel.length ? d.label+": "+sel.join(d.key==="what"?" + ":", ") : "";
  d.b.classList.toggle("on", sel.length>0);
  // "Round" ticks combine with AND, so its counts are of the rounds left now
  const base = rows.filter(r=>pass(r, d.key==="what" ? undefined : d.key));
  d.vals.forEach((v,i)=>{
   const n = base.filter(r=>d.test(r,v)).length, lab = d.labels[i];
   lab.querySelector("input").checked = F[d.key].has(v);
   lab.querySelector("em").textContent = n;
   lab.classList.toggle("none", n===0 && !F[d.key].has(v));
  });
 }
}

const pct = (a,b)=>b?Math.round(100*a/b)+"%":"-";
let shown = [], playing = -1, auto = false;
function spawnCounts(base = rows.filter(r=>pass(r,"spawn"))) {
 const per = {};
 for (const r of base) (per[r.spawn] ??= []).push(r);
 return per;
}
function render() {
 syncFilters();
 shown = rows.filter(r=>pass(r)); playing = -1;
 // spawns: sized by the rounds the other filters leave at each
 const base = rows.filter(r=>pass(r,"spawn"));
 const per = spawnCounts(base);
 drawMap(per);
 const t = document.getElementById("bySpawn");
 let h = "<tr><th>Spawn</th><th>Rounds</th><th>Opening kill</th><th>Opening death</th><th>Won</th><th>Kills/rd</th></tr>";
 const names = M.spawns.map(s=>s.name).filter(n=>per[n]);
 const tot = base.length;
 for (const n of [...names, "all"]) {
  const rs = n==="all" ? base : per[n];
  if (!rs || !rs.length) continue;
  const ok = rs.filter(r=>r.openingKill).length, od = rs.filter(r=>r.openingDeath).length;
  const w = rs.filter(r=>r.won).length, k = rs.reduce((a,r)=>a+r.kills,0);
  h += '<tr class="'+(n==="all"?"":"click")+'" data-s="'+n+'"><td>'+(n==="all"?"<b>All</b>":n)+'</td><td>'+rs.length+'</td>'+
   '<td><span class="bar" style="width:'+Math.round(40*ok/rs.length)+'px"></span>'+pct(ok,rs.length)+'</td>'+
   '<td>'+pct(od,rs.length)+'</td><td>'+pct(w,rs.length)+'</td><td>'+(k/rs.length).toFixed(2)+'</td></tr>';
 }
 t.innerHTML = h;
 t.querySelectorAll("tr.click").forEach(tr=>tr.onclick=()=>pickSpawn(tr.dataset.s));

 const list = document.getElementById("list"); list.innerHTML="";
 shown.forEach((r,i)=>{
  const d = document.createElement("div"); d.className="inst"+(r.video?"":" novid");
  const hi = new Set(["opening kill","opening death","2k","3k","4k","ace"]);
  const tags = r.tags.slice(1).map(x=>'<span class="tag'+(hi.has(x)?" hi":"")+'">'+x+'</span>').join("");
  d.title = r.died ? "died "+fmt(r.deathSec)+(r.killedBy?" to "+r.killedBy+" ("+r.deathWeapon+")":"") : "alive at round end";
  d.innerHTML = '<div class="play">▶</div><div><div class="l1"><b>R'+r.round+'</b> · '+r.side+' '+(r.spawn||"")+' <span class="muted small">'+r.short.slice(0,8)+'</span></div><div class="l2">'+tags+'</div></div>'+
   '<div class="end small muted">'+(r.died ? "died "+fmt(r.deathSec) : "alive")+'</div>';
  if (r.video) d.onclick = ()=>{ auto=false; play(i); };
  d.dataset.i = i; list.appendChild(d);
 });
 const v = shown.filter(r=>r.video).length;
 document.getElementById("count").textContent = shown.length+" rounds · "+v+" recorded";
}
// ---- the whole map: every spawn, and the routes from the one picked ----
const SVGNS = "http://www.w3.org/2000/svg";
const SIDE = {T:"#e8a93a", CT:"#5fa8ef"};
// One click, one spawn: a click replaces the choice, a second click clears
// it. The Spawn dropdown still takes several, and then all their routes show.
function pickSpawn(name) {
 const only = F.spawn.size===1 && F.spawn.has(name);
 F.spawn.clear(); if (!only) F.spawn.add(name);
 render();
}
function el(tag, attrs) { const e = document.createElementNS(SVGNS, tag); for (const k in attrs) e.setAttribute(k, attrs[k]); return e; }
function roundLine(r) {
 return r.short.slice(0,8)+" · R"+r.round+" · "+r.teamBuy+" vs "+r.enemyBuy+" · "+(r.kills?r.kills+" kill(s)":"no kill")+
  (r.openingKill?" (opening)":"")+" · "+(r.died?"died "+fmt(r.deathSec)+(r.killedBy?" to "+r.killedBy:""):"alive at round end")+
  (r.video?(MODE==="map"?" - click to watch it from here":" - click to play"):"");
}
let hoverKey = null;
// The radar image has wide empty margins, so the view is cropped around
// everywhere he went in any round and every spawn - fixed, so it does not
// jump as filters change. VIEW is [x, y, height] of the whole view, which is
// ASP times as wide as it is high; zoom and pan keep that shape.
//
// One floor: a square. Two floors (Nuke, Vertigo): both shown at once, upper
// above lower, each a rectangle around where anyone went - on Nuke that is
// wide and short, so stacked each floor gets the column's full width. Both
// floors share the crop, so a spot below sits straight under the same spot
// above, and each stretch of a route is drawn on the floor he was on.
// setGeometry works all of that out for the map showing, M, and sets the
// map's images, floors and home view: at load and on every map switch.
let TWO, VIEW, ASP, PH, DY;
function setGeometry() {
 TWO = M.lower;
 [VIEW, ASP, PH, DY] = (()=>{
  let x0=Infinity, y0=Infinity, x1=-Infinity, y1=-Infinity;
  const add=(x,y)=>{ x0=Math.min(x0,x); y0=Math.min(y0,y); x1=Math.max(x1,x); y1=Math.max(y1,y); };
  for (const r of rows) if (r.path) { const P=r.path.pts; for (let i=0;i<P.length;i+=2) add(P[i]/10,P[i+1]/10); for (const k of r.path.kills||[]) add(k[2]/10,k[3]/10); }
  for (const s of M.spawns) add(s.x,s.y);
  if (!isFinite(x0)) return [[0,0,M.w], 1, M.w, 0];
  const cx=(x0+x1)/2, cy=(y0+y1)/2;
  if (!TWO) { const side = Math.max(x1-x0, y1-y0)*1.08 + 20; return [[cx-side/2, cy-side/2, side], 1, side, 0]; }
  const w = (x1-x0)*1.08 + 20, h = Math.max((y1-y0)*1.08 + 20, w*0.45), dy = h*1.04;
  return [[cx-w/2, cy-h/2, dy+h], w/(dy+h), h, dy];
 })();
 const svg = document.getElementById("map"), up = document.getElementById("upperImg"), lo = document.getElementById("lowerImg");
 for (const [im, href] of [[up, M.img], [lo, M.lowerImg||""]]) { im.setAttribute("href", href); im.setAttribute("width", M.w); im.setAttribute("height", M.h); }
 lo.style.display = TWO ? "" : "none";
 if (TWO) {
  const PW = VIEW[2]*ASP;
  for (const [id,dy] of [["clipURect",0],["clipLRect",DY]]) {
   const c = document.getElementById(id);
   c.setAttribute("x", VIEW[0]); c.setAttribute("y", VIEW[1]+dy); c.setAttribute("width", PW); c.setAttribute("height", PH);
  }
  up.setAttribute("clip-path", "url(#clipU)");
  lo.setAttribute("y", DY); lo.setAttribute("clip-path", "url(#clipL)");
  svg.style.aspectRatio = ASP;
 } else {
  up.removeAttribute("clip-path"); lo.removeAttribute("clip-path"); svg.style.aspectRatio = "";
 }
 svg.setAttribute("viewBox", VIEW[0]+" "+VIEW[1]+" "+VIEW[2]*ASP+" "+VIEW[2]);
 svg.classList.remove("zoomed");
}
setGeometry();
const floorY = (y, low)=> low ? y+DY : y;
const lowSet = p => p._low || (p._low = new Set(p.low||[]));
// ---- heatmap: where he was, over the rounds the filters leave ----
// Built once per set of rounds and mode on a grid over the home view, then
// placed as an image, so zooming and panning only move it.
const mapMode = Object.assign({view:"routes", heat:"time"}, JSON.parse(localStorage.getItem("povMap")||"{}"));
const HEAT_MODES = [["time","Time spent","where he was, every quarter second alive"],["kills","Kills","where he stood when he killed"],["deaths","Deaths","where he died"]];
let heatCache = {key:"", url:""}, heatNote = "";
function heatPoints(rs, mode) {
 const out = [];
 for (const r of rs) {
  if (!r.path) continue;
  const P = r.path.pts, low = lowSet(r.path);
  if (mode==="time") for (let i=0;i<P.length;i+=2) out.push(P[i]/10, floorY(P[i+1]/10, low.has(i/2)));
  else if (mode==="kills") for (const k of r.path.kills||[]) out.push(k[0]/10, floorY(k[1]/10, k[4]===1));
  else if (r.died) out.push(P[P.length-2]/10, floorY(P[P.length-1]/10, low.has(P.length/2-1)));
 }
 return out;
}
function drawHeat(on) {
 const hg = document.getElementById("heat");
 if (!on) { hg.innerHTML = ""; return; }
 const key = mapMode.heat+"|"+shown.map(r=>r.key).join(",");
 if (heatCache.key !== key) {
  // N columns across the view; as many rows as it is high (two floors and
  // the gap between them, on a two-floor map)
  const pts = heatPoints(shown, mapMode.heat), NX = 320, N = Math.round(NX/ASP), cell = VIEW[2]*ASP/NX;
  const g = new Float32Array(NX*N);
  for (let i=0;i<pts.length;i+=2) {
   const cx = Math.floor((pts[i]-VIEW[0])/cell), cy = Math.floor((pts[i+1]-VIEW[1])/cell);
   if (cx>=0 && cy>=0 && cx<NX && cy<N) g[cy*NX+cx]++;
  }
  // a Gaussian blur, rows then columns; kills and deaths are few, so wider
  const sig = mapMode.heat==="time" ? 2.2 : 4.5, R = Math.ceil(sig*3), ker = [];
  for (let d=-R; d<=R; d++) ker.push(Math.exp(-d*d/(2*sig*sig)));
  const tmp = new Float32Array(NX*N), b = new Float32Array(NX*N);
  for (let y=0;y<N;y++) for (let x=0;x<NX;x++) { let a=0; for (let d=-R;d<=R;d++){ const xx=x+d; if (xx>=0&&xx<NX) a+=g[y*NX+xx]*ker[d+R]; } tmp[y*NX+x]=a; }
  for (let y=0;y<N;y++) for (let x=0;x<NX;x++) { let a=0; for (let d=-R;d<=R;d++){ const yy=y+d; if (yy>=0&&yy<N) a+=tmp[yy*NX+x]*ker[d+R]; } b[y*NX+x]=a; }
  // the blur must not carry one floor into the gap or onto the other
  if (TWO) for (let y=Math.floor(PH/cell); y<Math.min(N, Math.ceil(DY/cell)); y++) for (let x=0;x<NX;x++) b[y*NX+x]=0;
  // Scaled to the 98th percentile of the cells he visited, not the peak: one
  // spot he stood in for long (a hold, the spawn) would otherwise leave the
  // rest of the map dim; the square root washed every route out to one level.
  const lit = []; for (const v of b) if (v>1e-3) lit.push(v);
  lit.sort((p,q)=>p-q);
  const max = lit.length ? lit[Math.floor(lit.length*0.98)] : 0;
  const cv = document.createElement("canvas"); cv.width = NX; cv.height = N;
  const ctx = cv.getContext("2d"), img = ctx.createImageData(NX,N);
  for (let i=0;i<NX*N;i++) {
   const v = max ? b[i]/max : 0;
   if (v < 0.03) continue;
   // one hue, dim to bright: amber rising to a pale highlight
   const t = Math.min(1, v);
   img.data[4*i]   = 255;
   img.data[4*i+1] = Math.round(140 + 96*t*t);
   img.data[4*i+2] = Math.round(20 + 170*t*t*t);
   img.data[4*i+3] = Math.round(255*(0.12 + 0.83*t));
  }
  ctx.putImageData(img,0,0);
  heatCache = {key, url: cv.toDataURL()};
  const n = mapMode.heat==="time" ? pts.length/2/4 : pts.length/2;
  heatNote = shown.length+" round(s) - "+(mapMode.heat==="time" ? Math.round(n)+" seconds alive" : n+" "+mapMode.heat)+
   (F.spawn.size ? " from "+[...F.spawn].join(", ") : "")+". Brighter is more; the brightest 2% of places all show at full.";
 }
 hg.innerHTML = "";
 hg.appendChild(el("image", {href:heatCache.url, x:VIEW[0], y:VIEW[1], width:VIEW[2]*ASP, height:VIEW[2], preserveAspectRatio:"none", "pointer-events":"none"}));
}
(function(){
 const ctl = document.getElementById("mapCtl");
 const chip = (label, title, on, click)=>{ const b=document.createElement("button"); b.className="chip"+(on?" on":""); b.textContent=label; b.title=title; b.onclick=click; return b; };
 function build() {
  ctl.innerHTML = "";
  for (const [v,label,title] of [["routes","Routes","each round's path from the spawn picked"],["heat","Heatmap","where he spends his rounds, over every round the filters leave"]])
   ctl.appendChild(chip(label, title, mapMode.view===v, ()=>{ mapMode.view=v; save(); }));
  if (mapMode.view==="heat") {
   const sep = document.createElement("span"); sep.className="sep"; ctl.appendChild(sep);
   for (const [v,label,title] of HEAT_MODES) ctl.appendChild(chip(label, title, mapMode.heat===v, ()=>{ mapMode.heat=v; save(); }));
   const k = document.createElement("span"); k.className="heatkey"; k.innerHTML = "less <i></i> more"; ctl.appendChild(k);
  }
 }
 function save(){ localStorage.setItem("povMap", JSON.stringify(mapMode)); build(); drawMap(lastPer); }
 build();
})();
// ---- zoom and pan: scroll zooms about the cursor, drag pans, double-click resets ----
const mapSvg = document.getElementById("map");
let cur = VIEW.slice(), lastPer = {};
function setView(side, x, y) {
 side = Math.min(VIEW[2], Math.max(VIEW[2]/8, side));
 // stay inside the home view: nothing to see beyond it. cur holds the
 // height; the view is ASP times as wide (two floors side by side).
 x = Math.min(VIEW[0]+(VIEW[2]-side)*ASP, Math.max(VIEW[0], x));
 y = Math.min(VIEW[1]+VIEW[2]-side, Math.max(VIEW[1], y));
 cur = [x, y, side];
 mapSvg.setAttribute("viewBox", x+" "+y+" "+side*ASP+" "+side);
 mapSvg.classList.toggle("zoomed", side < VIEW[2]);
 drawMap(lastPer);
}
mapSvg.addEventListener("wheel", e=>{
 e.preventDefault();
 const b = mapSvg.getBoundingClientRect(), fx = (e.clientX-b.left)/b.width, fy = (e.clientY-b.top)/b.height;
 const mx = cur[0]+fx*cur[2]*ASP, my = cur[1]+fy*cur[2];   // the map point under the cursor
 const side = Math.min(VIEW[2], Math.max(VIEW[2]/8, cur[2]*Math.exp(e.deltaY*(e.deltaMode ? 0.05 : 0.0015))));
 setView(side, mx-fx*side*ASP, my-fy*side);   // ...stays under the cursor
}, {passive:false});
let drag = null;
mapSvg.addEventListener("pointerdown", e=>{
 if (e.button!==0) return;
 drag = {x:e.clientX, y:e.clientY, v:cur.slice(), moved:false};
});
window.addEventListener("pointermove", e=>{
 if (!drag) return;
 const dx = e.clientX-drag.x, dy = e.clientY-drag.y;
 if (!drag.moved && Math.hypot(dx,dy) < 4) return;   // a click, not a drag, so far
 drag.moved = true; mapSvg.classList.add("panning");
 const k = drag.v[2]*ASP/mapSvg.getBoundingClientRect().width;
 setView(drag.v[2], drag.v[0]-dx*k, drag.v[1]-dy*k);
});
window.addEventListener("pointerup", ()=>{
 if (drag && drag.moved) {   // the click that ends a drag must not pick a spawn or play a round
  const stop = e=>{ e.stopPropagation(); e.preventDefault(); };
  window.addEventListener("click", stop, {capture:true, once:true});
  setTimeout(()=>window.removeEventListener("click", stop, {capture:true}), 0);
 }
 drag = null; mapSvg.classList.remove("panning");
});
mapSvg.addEventListener("dblclick", e=>{ e.preventDefault(); setView(VIEW[2], VIEW[0], VIEW[1]); });
mapSvg.setAttribute("viewBox", VIEW[0]+" "+VIEW[1]+" "+VIEW[2]*ASP+" "+VIEW[2]);
function drawMap(per) {
 lastPer = per;
 // sizes follow the zoom, so marks and lines stay the same size on screen
 // (by width: the view is ASP times as wide as cur[2], its height)
 const u = cur[2]*ASP/300, note = document.getElementById("mapNote");
 const pg = document.getElementById("paths"), sg = document.getElementById("spawnDots");
 pg.innerHTML = ""; sg.innerHTML = "";
 const fl = document.getElementById("floorLabels"); fl.innerHTML = "";
 if (TWO) for (const [name,dy] of [["Upper floor",0],["Lower floor",DY]]) {
  const t = el("text", {x:VIEW[0]+u*3, y:VIEW[1]+dy+u*7, "font-size":u*5, fill:"#ddd", stroke:"#111", "stroke-width":u*0.8, "paint-order":"stroke", "pointer-events":"none"});
  t.textContent = name; fl.appendChild(t);
 }
 const heatOn = mapMode.view==="heat";
 drawHeat(heatOn);
 const routes = !heatOn && F.spawn.size ? shown.filter(r=>r.path) : [];
 const playingKey = playing>=0 && shown[playing] ? shown[playing].key : null;
 const focus = hoverKey || playingKey;
 for (const r of routes) {
  const c = SIDE[r.side]||"#aaa", P = r.path.pts, low = lowSet(r.path);
  // one run per stretch on one floor; a single-floor map has one run
  const runs = []; let run = null, was = null;
  for (let i=0;i<P.length;i+=2) {
   const l = low.has(i/2);
   if (l!==was) { run = []; runs.push(run); was = l; }
   run.push((P[i]/10).toFixed(1)+","+floorY(P[i+1]/10, l).toFixed(1));
  }
  // the round playing has its route drawn by drawPlayhead, bright as far as
  // the video has got, so its own line steps back
  const g = el("g", {class:"r"+(focus ? (r.key===focus?" hi":" dim") : "")+(r.key===playingKey && track ? " ph" : "")});
  // solid when the round was recorded and plays on click, dashed when not
  for (const pts of runs) {
   // faint on the large map: there the moving trails are the subject
   const line = {class:"route", points:pts.join(" "), stroke:c, "stroke-width":u*0.7, opacity:MODE==="map" ? .3 : .75};
   if (!r.video) line["stroke-dasharray"] = (u*1.6)+" "+(u*1.1);
   g.appendChild(el("polyline", line));
  }
  const n = P.length, endLow = low.has(n/2-1);
  if (MODE==="map") {}   // the replay marks deaths and kills as they happen
  else if (r.died) {   // where he fell
   const x=P[n-2]/10, y=floorY(P[n-1]/10, endLow), d=u*1.6;
   g.appendChild(el("path", {d:"M"+(x-d)+" "+(y-d)+"L"+(x+d)+" "+(y+d)+"M"+(x+d)+" "+(y-d)+"L"+(x-d)+" "+(y+d), stroke:"#ff5a52", "stroke-width":u*0.7, "pointer-events":"none"}));
  } else {
   g.appendChild(el("circle", {cx:P[n-2]/10, cy:floorY(P[n-1]/10, endLow), r:u*1.3, fill:"none", stroke:c, "stroke-width":u*0.6, "pointer-events":"none"}));
  }
  if (MODE!=="map") for (const k of r.path.kills||[]) {   // from where he stood to where they fell
   const y1 = floorY(k[1]/10, k[4]===1), y2 = floorY(k[3]/10, k[5]===1);
   if (k[4]===k[5])   // across floors a line would cross the gap between the panels
    g.appendChild(el("line", {x1:k[0]/10, y1, x2:k[2]/10, y2, stroke:"#fff", "stroke-width":u*0.35, "stroke-dasharray":u+" "+u*0.8, opacity:.8, "pointer-events":"none"}));
   g.appendChild(el("circle", {cx:k[2]/10, cy:y2, r:u*1.1, fill:"#fff", stroke:"#111", "stroke-width":u*0.3, "pointer-events":"none"}));
  }
  // a wide invisible line over each stretch, so the route is easy to point at
  for (const pts of runs) {
   const hit = el("polyline", {class:"hit"+(r.video?" play":""), points:pts.join(" "), "stroke-width":u*3});
   hit.onmouseenter = ()=>{ hoverKey=r.key; note.textContent=roundLine(r); drawMap(per); };
   hit.onmouseleave = ()=>{ hoverKey=null; drawMap(per); };
   if (r.video) hit.onclick = MODE==="map"
    ? ()=>{   // to the POV tab, his view of that round from the replay's moment
       const t = aT; setMode("pov", true); auto = false; play(shown.indexOf(r));
       vid.addEventListener("loadedmetadata", ()=>{ vid.currentTime = t; }, {once:true});
      }
    : ()=>{ auto=false; play(shown.indexOf(r)); };
   g.appendChild(hit);
  }
  pg.appendChild(g);
 }
 for (const s of M.spawns) {
  if (F.side.size && !F.side.has(s.side)) continue;
  const n = (per[s.name]||[]).length, rad = u*(1.4+0.55*Math.sqrt(n));
  const g = el("g", {class:"spawn"+(F.spawn.has(s.name)?" on":"")+(F.spawn.size && !F.spawn.has(s.name)?" dim":"")});
  g.appendChild(el("title", {})).textContent = s.name+": "+n+" round(s)";
  g.appendChild(el("circle", {cx:s.x, cy:s.y, r:rad, fill:n?SIDE[s.side]:"#666", "stroke-width":u*(F.spawn.has(s.name)?0.7:0.35)}));
  // spawns sit a few units apart, so only the picked ones are labelled
  if (F.spawn.has(s.name)) {
   const t = el("text", {x:s.x, y:s.y-rad-u*0.8, "text-anchor":"middle", "font-size":u*4.5, "stroke-width":u*0.8}); t.textContent = s.name;
   g.appendChild(t);
  }
  g.onclick = ()=>pickSpawn(s.name);
  sg.appendChild(g);
 }
 if (heatOn) note.textContent = heatNote;
 else if (!hoverKey) note.textContent = !F.spawn.size ? (MODE==="map" ? shown.length+" round(s), every spawn at once. Click a spawn to follow its rounds and see their routes." : "Click a spawn to see the routes he took from it.") :
  MODE==="map" ? routes.length+" route(s) from "+[...F.spawn].join(", ")+" - faint: each whole round. Point at a route for the round; click a solid one to watch it from the replay's moment." :
  routes.length+" route(s) from "+[...F.spawn].join(", ")+" - solid: recorded, click to play; dashed: no clip. Red X: where he died, ring: alive at round end, white dot: an enemy he killed. Point at a route for the round.";
 drawPlayhead();   // its sizes follow the zoom too
 drawAnim();
}
function fmt(s){ s=Math.round(s); return Math.floor(s/60)+":"+String(s%60).padStart(2,"0"); }
const vid = document.getElementById("vid");
function play(i) {
 if (i<0 || i>=shown.length) return;
 playing = i; const r = shown[i];
 document.querySelectorAll(".inst.playing").forEach(e=>e.classList.remove("playing"));
 const el = document.querySelector('.inst[data-i="'+i+'"]'); if (el) { el.classList.add("playing"); el.scrollIntoView({block:"nearest"}); }
 document.getElementById("now").innerHTML = '<b>'+r.short+' · round '+r.round+'</b> · '+r.side+' '+r.spawn+' · '+r.teamBuy+' vs '+r.enemyBuy+
   ' · '+(r.kills?r.kills+" kill(s): "+r.weapons.join(", "):"no kills")+' · '+(r.died?"died "+fmt(r.deathSec)+(r.killedBy?" to "+r.killedBy:""):"alive at round end");
 vid.src = r.video; setTrack(r); vid.play();
 drawMap(spawnCounts());
}
function step(dir) { let i = playing; do { i += dir; } while (i>=0 && i<shown.length && !shown[i].video); play(i); }
vid.onended = ()=>{ if (auto) step(1); };
document.getElementById("playAll").onclick = ()=>{ auto=true; playing=-1; step(1); };
document.getElementById("next").onclick = ()=>step(1);
document.getElementById("prev").onclick = ()=>step(-1);
render();

// ---- radar: drawn from the demo's own positions, synced to the video ----
// Video time t is the clip's start tick + t*rate (measured: every clip runs
// exactly its tick span), so sample t*rate/step of the clip's track.
const radarImg = new Image(), lowerImg = new Image();
function setRadarImgs() { radarImg.src = M.img; if (TWO) lowerImg.src = M.lowerImg; }
setRadarImgs();
const cv = document.getElementById("radar"), cx = cv.getContext("2d");
// Off by default: CS2's own HUD radar is in the footage and is preferred,
// since it shows what he saw. Kept for whole-map context, all ten players.
const opt = Object.assign({keys:true, radar:false, enemies:true, follow:true, big:false}, JSON.parse(localStorage.getItem("povOverlay2")||"{}"));
const ctl = document.getElementById("overlayCtl");
for (const [k,label,title] of [["keys","Keys","the keys he is pressing: from the demo when it recorded them, else worked out from his movement"],["radar","Radar","show the radar over the video"],["enemies","Enemies","show the other team too: more than he could see"],["follow","Follow","centre on him; off shows the whole map"],["big","Large","a bigger radar"]]) {
 const b = document.createElement("button"); b.className="chip"+(opt[k]?" on":""); b.textContent=label; b.title=title;
 b.onclick = ()=>{ opt[k]=!opt[k]; b.classList.toggle("on",opt[k]); localStorage.setItem("povOverlay2",JSON.stringify(opt)); draw(); drawKeys(); };
 ctl.appendChild(b);
}
const COL = {T:"#e8a93a", CT:"#5fa8ef"};
// var, not let: drawMap draws the playhead from the first render, which runs
// above this line, and a let read there would throw
var track = null;
function setTrack(r){ track = r && D.tracks ? D.tracks[r.key] : null; draw(); drawKeys(); if (typeof showPos === "function") showPos(); }
function lerpAng(a,b,f){ let d=((b-a+540)%360)-180; return a+d*f; }
function draw() {
 const on = opt.radar && track;
 cv.style.display = on ? "block" : "none";
 cv.classList.toggle("big", opt.big);
 cv.classList.toggle("two", TWO);
 if (!on) return;
 // on a two-floor map, two panels side by side: upper, then lower
 const W = Math.round(cv.clientWidth*devicePixelRatio), H = TWO ? Math.round(W/2) : W;
 if (cv.width!==W || cv.height!==H) { cv.width=W; cv.height=H; }
 const PW = TWO ? W/2 : W;
 const T = track, n = T.players.length;
 const fi = Math.max(0, vid.currentTime*T.rate/T.step), i0 = Math.min(Math.floor(fi), T.frames.length-1), i1 = Math.min(i0+1, T.frames.length-1), fr = fi-Math.floor(fi);
 const A = T.frames[i0], B = T.frames[i1];
 const P = T.players.map((p,j)=>{
  const k=4*j, alive = (A[k+3]&1)===1, low = (A[k+3]&2)!==0;
  const f = (alive && (B[k+3]&1)===1 && ((B[k+3]&2)!==0)===low) ? fr : 0;   // never slide a corpse, or across floors
  return {...p, x:(A[k]+(B[k]-A[k])*f)/10, y:(A[k+1]+(B[k+1]-A[k+1])*f)/10, yaw:lerpAng(A[k+2],B[k+2],f), alive, low, seen:A[k]!==0||A[k+1]!==0};
 });
 const me = P.find(p=>p.self);
 // view: 2400 world units across around him, or the whole radar image
 const span = opt.follow && me ? 2400/(M.scale||5) : Math.max(radarImg.width,1024);
 const ox = opt.follow && me ? me.x-span/2 : 0, oy = opt.follow && me ? me.y-span/2 : 0;
 const s = PW/span, X = x=>(x-ox)*s, Y = y=>(y-oy)*s, u = PW/170;
 cx.clearRect(0,0,cv.width,cv.height);
 const t = vid.currentTime, mySide = me ? me.side : "";
 for (let floor=0; floor<(TWO?2:1); floor++) {
 cx.save(); cx.beginPath(); cx.rect(floor*PW,0,PW,H); cx.clip(); cx.translate(floor*PW,0);
 const img = floor ? lowerImg : radarImg;
 cx.save(); cx.globalAlpha=.85; cx.drawImage(img, -ox*s, -oy*s, img.width*s, img.height*s); cx.restore();
 for (const g of T.utility||[]) {
  if (t<g.from || t>g.to || (TWO && !!g.low!==!!floor)) continue;
  cx.beginPath(); cx.arc(X(g.x),Y(g.y),Math.max(g.r*s,3*u),0,7);
  cx.fillStyle = g.kind==="smoke" ? "rgba(210,210,210,.55)" : "rgba(255,105,40,.5)"; cx.fill();
 }
 for (const p of P) {
  if (!p.seen || (!opt.enemies && p.side!==mySide) || (TWO && p.low!==!!floor)) continue;
  const x=X(p.x), y=Y(p.y), c=COL[p.side]||"#aaa";
  if (!p.alive) {   // dead: an X where they fell
   cx.strokeStyle=c; cx.globalAlpha=.8; cx.lineWidth=1.4*u; const d=3*u;
   cx.beginPath(); cx.moveTo(x-d,y-d); cx.lineTo(x+d,y+d); cx.moveTo(x+d,y-d); cx.lineTo(x-d,y+d); cx.stroke(); cx.globalAlpha=1; continue;
  }
  const a = -p.yaw*Math.PI/180;   // world yaw is counter-clockwise from east; the radar's y points down
  if (p.self) {   // his field of view, roughly the 90 degrees on screen
   cx.beginPath(); cx.moveTo(x,y); cx.arc(x,y,40*u,a-Math.PI/4,a+Math.PI/4); cx.closePath();
   const gr = cx.createRadialGradient(x,y,0,x,y,40*u); gr.addColorStop(0,"rgba(255,255,255,.35)"); gr.addColorStop(1,"rgba(255,255,255,0)");
   cx.fillStyle=gr; cx.fill();
  }
  cx.strokeStyle=c; cx.lineWidth=1.2*u; cx.beginPath(); cx.moveTo(x,y); cx.lineTo(x+Math.cos(a)*7*u, y+Math.sin(a)*7*u); cx.stroke();
  cx.beginPath(); cx.arc(x,y,(p.self?4.2:3.4)*u,0,7); cx.fillStyle=c; cx.fill();
  cx.lineWidth=(p.self?1.6:1)*u; cx.strokeStyle=p.self?"#fff":"#111"; cx.stroke();
 }
 if (TWO) {
  cx.font = (7*u)+"px sans-serif"; cx.fillStyle = "#ddd"; cx.strokeStyle = "#111"; cx.lineWidth = 2*u;
  const label = floor ? "Lower" : "Upper"; cx.strokeText(label, 5*u, 11*u); cx.fillText(label, 5*u, 11*u);
 }
 cx.restore();
 }
 if (TWO) { cx.fillStyle = "rgba(255,255,255,.25)"; cx.fillRect(PW-1, 0, 2, H); }
}
// ---- the paths map follows the video: the clip's route, the part played so
// far bright, and him where the video is, facing where he faces ----
// Drawn from the clip's track (8 Hz, the overlay radar's), not the route's
// 4 Hz path, so the dot moves as smoothly as the radar does, and drawn
// whether or not a spawn is picked: the round playing is always on the map.
function drawPlayhead() {
 const g = document.getElementById("playhead"); g.innerHTML = "";
 const T = track; if (!T || !vid.src) return;
 const j = T.players.findIndex(p=>p.self); if (j<0) return;
 const k = 4*j, u = cur[2]*ASP/300, c = COL[T.players[j].side]||"#aaa", F = T.frames, last = F.length-1;
 const fi = Math.max(0, vid.currentTime*T.rate/T.step), i0 = Math.min(Math.floor(fi), last), i1 = Math.min(i0+1, last), fr = fi-Math.floor(fi);
 const alive = i=>(F[i][k+3]&1)===1 && (F[i][k]!==0 || F[i][k+1]!==0), low = i=>(F[i][k+3]&2)!==0;
 const xy = (i,f=0,n=i)=>(F[i][k]+(F[n][k]-F[i][k])*f)/10+","+floorY((F[i][k+1]+(F[n][k+1]-F[i][k+1])*f)/10, low(i)).toFixed(1);
 // runs of frames on one floor while alive; a frozen corpse is not a route
 const runs = []; let run = null;
 for (let i=0;i<=last;i++) {
  if (!alive(i)) { run = null; continue; }
  if (!run || low(i)!==low(run[run.length-1])) { run = []; runs.push(run); }
  run.push(i);
 }
 const moving = alive(i0) && alive(i1) && low(i0)===low(i1), f = moving ? fr : 0;
 for (const r of runs) {
  g.appendChild(el("polyline", {points:r.map(i=>xy(i)).join(" "), stroke:"#fff", "stroke-width":u*0.45, opacity:.35}));
  const done = r.filter(i=>i<=i0).map(i=>xy(i));
  if (r.includes(i0) && f) done.push(xy(i0,f,i1));
  if (done.length>1) {   // outlined, to stand off routes and floors of the same colour
   g.appendChild(el("polyline", {points:done.join(" "), stroke:"#111", "stroke-width":u*2, opacity:.8}));
   g.appendChild(el("polyline", {points:done.join(" "), stroke:c, "stroke-width":u*1.1}));
  }
 }
 if (!alive(i0)) return;   // dead: the route's red X already says where
 const [x,y] = xy(i0,f,i1).split(",").map(Number);
 const a = -lerpAng(F[i0][k+2], F[i1][k+2], f)*Math.PI/180, R = u*14;   // world yaw is counter-clockwise; the map's y points down
 // his field of view, roughly the 90 degrees on screen, then the dot
 g.appendChild(el("path", {d:"M"+x+" "+y+"L"+(x+R*Math.cos(a-Math.PI/4))+" "+(y+R*Math.sin(a-Math.PI/4))+"A"+R+" "+R+" 0 0 1 "+(x+R*Math.cos(a+Math.PI/4))+" "+(y+R*Math.sin(a+Math.PI/4))+"Z", fill:"rgba(255,255,255,.28)", stroke:"none"}));
 g.appendChild(el("line", {x1:x, y1:y, x2:x+Math.cos(a)*u*5.5, y2:y+Math.sin(a)*u*5.5, stroke:"#fff", "stroke-width":u*0.7}));
 g.appendChild(el("circle", {cx:x, cy:y, r:u*2.3, fill:c, stroke:"#fff", "stroke-width":u*0.7}));
}
// ---- the large map: every round the filters leave, played together ----
// Time is seconds after freeze end, the same moment in every round, so the
// dots leave their spawns together and the map shows what he does from each
// spawn, and when. Each route is 4 Hz (path.hz), eased between points.
// var, not let: drawMap draws this from the first render, above these lines.
var aT = 0, aMax = 0, aPlaying = false, aLast = 0;
var A = Object.assign({speed:2, trail:"3"}, JSON.parse(localStorage.getItem("povAnim")||"{}"));
function drawAnim() {
 const g = document.getElementById("anim"); g.innerHTML = "";
 if (MODE!=="map" || !A) return;   // !A: the first render, before the settings below are read
 const rs = shown.filter(r=>r.path);
 aMax = 0;
 for (const r of rs) aMax = Math.max(aMax, (r.path.pts.length/2-1)/(r.path.hz||4));
 const sl = document.getElementById("aSlider"); sl.max = aMax.toFixed(2); sl.value = aT;
 const tm = document.getElementById("aTime");
 tm.textContent = Math.floor(aT/60)+":"+(aT%60).toFixed(1).padStart(4,"0")+" after freeze end";
 document.getElementById("aNote").textContent = rs.length+" round(s)"+(F.spawn.size ? " from "+[...F.spawn].join(", ") : ", every spawn")+" · longest "+fmt(aMax);
 if (mapMode.view==="heat") return;
 // by the longer side: a tall two-floor map would otherwise get small dots
 const u = cur[2]*Math.max(ASP,1)/300;
 for (const r of rs) {
  const P = r.path.pts, n = P.length/2, hz = r.path.hz||4, low = lowSet(r.path), c = SIDE[r.side]||"#aaa";
  const fi = aT*hz, i0 = Math.min(Math.floor(fi), n-1), i1 = Math.min(i0+1, n-1);
  const f = low.has(i0)===low.has(i1) ? Math.min(1, fi-i0) : 0;   // never slide between floors
  const pt = (i,j=i,t=0)=>[(P[2*i]+(P[2*j]-P[2*i])*t)/10, floorY((P[2*i+1]+(P[2*j+1]-P[2*i+1])*t)/10, low.has(i))];
  const grp = el("g", {opacity: hoverKey && hoverKey!==r.key ? .25 : 1});
  // the trail: the last three seconds, or all of it; split where he changes floor
  const from = A.trail==="full" ? 0 : Math.max(0, Math.floor(fi-3*hz));
  const runs = []; let run = null;
  for (let i=from;i<=i0;i++) {
   if (!run || low.has(i)!==low.has(i-1)) { run = []; runs.push(run); }
   run.push(pt(i));
  }
  if (f && run) run.push(pt(i0,i1,f));
  for (const ps of runs) if (ps.length>1)
   grp.appendChild(el("polyline", {points:ps.map(q=>q[0].toFixed(1)+","+q[1].toFixed(1)).join(" "), stroke:c, "stroke-width":u*(A.trail==="full"?0.45:0.7), opacity:A.trail==="full"?.55:.9}));
  for (const k of r.path.kills||[]) {   // each kill from the moment he made it
   const at = k[6]/10; if (at>aT) continue;
   const y1 = floorY(k[1]/10, k[4]===1), y2 = floorY(k[3]/10, k[5]===1);
   if (aT-at < 1.5 && k[4]===k[5])   // the shot, briefly
    grp.appendChild(el("line", {x1:k[0]/10, y1, x2:k[2]/10, y2, stroke:"#fff", "stroke-width":u*0.4, opacity:1-(aT-at)/1.5}));
   grp.appendChild(el("circle", {cx:k[2]/10, cy:y2, r:u*0.9, fill:"#fff", stroke:"#111", "stroke-width":u*0.25}));
  }
  const [x,y] = pt(i0,i1,f);
  if (fi >= n-1 && r.died) {   // the round is over for him
   const d = u*1.3;
   grp.appendChild(el("path", {d:"M"+(x-d)+" "+(y-d)+"L"+(x+d)+" "+(y+d)+"M"+(x+d)+" "+(y-d)+"L"+(x-d)+" "+(y+d), stroke:"#ff5a52", "stroke-width":u*0.6}));
  } else if (fi >= n-1) {
   grp.appendChild(el("circle", {cx:x, cy:y, r:u*1.2, fill:"none", stroke:c, "stroke-width":u*0.5}));
  } else {
   grp.appendChild(el("circle", {cx:x, cy:y, r:u*1.5, fill:c, stroke:"#fff", "stroke-width":u*0.45}));
  }
  g.appendChild(grp);
 }
}
function aSet(t) { aT = Math.max(0, Math.min(aMax, t)); drawAnim(); }
function aToggle(on) {
 aPlaying = on===undefined ? !aPlaying : on;
 if (aPlaying && aT>=aMax) aT = 0;   // from the start again, once it has ended
 document.getElementById("aPlay").textContent = aPlaying ? "❚❚ Pause" : "▶ Play";
}
function aSpeed(v) { A.speed = v; localStorage.setItem("povAnim", JSON.stringify(A)); aChips(); }
const A_SPEEDS = [0.5,1,2,4,8];
function aChips() {
 const sp = document.getElementById("aSpeeds"), tr = document.getElementById("aTrails");
 sp.innerHTML = ""; tr.innerHTML = "";
 for (const v of A_SPEEDS) {
  const b = document.createElement("button"); b.className = "chip"+(A.speed===v?" on":""); b.textContent = v+"×";
  b.onclick = ()=>aSpeed(v); sp.appendChild(b);
 }
 for (const [v,label,title] of [["3","3 s","the last three seconds behind each dot"],["full","Full","everywhere he has been so far"]]) {
  const b = document.createElement("button"); b.className = "chip"+(A.trail===v?" on":""); b.textContent = label; b.title = title;
  b.onclick = ()=>{ A.trail = v; localStorage.setItem("povAnim", JSON.stringify(A)); aChips(); drawAnim(); }; tr.appendChild(b);
 }
}
aChips();
document.getElementById("aPlay").onclick = ()=>aToggle();
document.getElementById("aSlider").oninput = e=>{ aToggle(false); aSet(+e.target.value); };
(function loop(ts) {
 if (aPlaying && MODE==="map") {
  aSet(aT + (aLast ? (ts-aLast)/1000 : 0)*A.speed);
  if (aT>=aMax) aToggle(false);
 }
 aLast = ts; requestAnimationFrame(loop);
})(0);
drawAnim();
// ---- keys: spans of video seconds per key, lit while the video is inside one ----
const keysEl = document.getElementById("keys"), keyEls = [...keysEl.querySelectorAll(".k")], wasd = document.getElementById("kWASD");
const down = (k,t)=>(track.keys[k]||[]).some(([a,b])=>t>=a && t<b);
function drawKeys() {
 const on = opt.keys && track && track.keys;
 keysEl.classList.toggle("on", !!on);
 if (!on) return;
 const t = vid.currentTime;
 for (const e of keyEls) e.classList.toggle("down", down(e.dataset.k,t));
 const inferred = track.keySource==="inferred";
 wasd.classList.toggle("air", inferred && down("air",t));
 // Real keys need no caption; worked-out ones (a FACEIT folder parsed before
 // schema 1.7) are guesses, and say so.
 document.getElementById("kSrc").textContent = inferred ? "keys from movement" : "";
}
(function loop(){ if (track && !vid.paused) { if (opt.radar) draw(); if (opt.keys) drawKeys(); showPos(); } requestAnimationFrame(loop); })();
vid.addEventListener("seeked", ()=>{ draw(); drawKeys(); showPos(); }); vid.addEventListener("loadeddata", ()=>{ draw(); drawKeys(); showPos(); });

// ---- speed and frame stepping ----
// The browser resets playbackRate to defaultPlaybackRate whenever a new clip
// loads, which is every round here, so the choice lives in defaultPlaybackRate
// (and localStorage) rather than being set once.
const SPEEDS = [0.25, 0.5, 1, 2];
// Every clip is 60 fps: clip-list's -fps default, and what ffprobe reports.
const FPS = 60;
let speed = +localStorage.getItem("povSpeed") || 1;
if (!SPEEDS.includes(speed)) speed = 1;
const speedBtns = SPEEDS.map(v=>{
 const b = document.createElement("button"); b.className = "chip"; b.textContent = v+"×";
 b.title = v===1 ? "normal speed" : (v<1 ? "slow motion: " : "fast: ")+v+"×";
 b.onclick = ()=>setSpeed(v);
 document.getElementById("speeds").appendChild(b); return b;
});
function setSpeed(v) {
 speed = v; vid.defaultPlaybackRate = v; vid.playbackRate = v;
 localStorage.setItem("povSpeed", v);
 speedBtns.forEach((b,i)=>b.classList.toggle("on", SPEEDS[i]===v));
}
setSpeed(speed);
vid.addEventListener("loadedmetadata", ()=>{ vid.playbackRate = speed; });
// stepFrame lands in the middle of a frame, not on its edge, so the browser
// shows that frame rather than either neighbour.
function stepFrame(dir) {
 if (!vid.src) return;
 vid.pause();
 const n = Math.floor(vid.currentTime*FPS + 1e-3) + dir;
 vid.currentTime = Math.max(0, Math.min(vid.duration||Infinity, (n+0.5)/FPS));
 showPos(); // currentTime is the new position at once; seeked comes later
}
document.getElementById("frameBack").onclick = ()=>stepFrame(-1);
document.getElementById("frameFwd").onclick = ()=>stepFrame(1);
// showPos: where the video is, in clip time and in the demo's own ticks.
function showPos() {
 drawPlayhead();   // showPos runs on every frame played, seek and step, so the map follows
 const el = document.getElementById("pos");
 if (!track || !vid.src) { el.textContent = ""; return; }
 const t = vid.currentTime, tick = track.start + Math.round(t*track.rate);
 el.textContent = t.toFixed(2)+" s · frame "+Math.floor(t*FPS+1e-3)+" · tick "+tick;
}
document.addEventListener("keydown", e=>{
 if (e.ctrlKey || e.metaKey || e.altKey || /^(INPUT|SELECT|TEXTAREA)$/.test(e.target.tagName)) return;
 if (MODE==="map") {   // the large map has no video: the keys drive the replay
  const j = A_SPEEDS.indexOf(A.speed);
  switch (e.key) {
   case " ": aToggle(); break;
   case "ArrowLeft": aToggle(false); aSet(aT-1); break;
   case "ArrowRight": aToggle(false); aSet(aT+1); break;
   case "[": aSpeed(A_SPEEDS[Math.max(0,j-1)]); break;
   case "]": aSpeed(A_SPEEDS[Math.min(A_SPEEDS.length-1,j+1)]); break;
   default: return;
  }
  e.preventDefault(); return;
 }
 const i = SPEEDS.indexOf(speed);
 switch (e.key) {
  case ",": stepFrame(-1); break;
  case ".": stepFrame(1); break;
  case "[": setSpeed(SPEEDS[Math.max(0,i-1)]); break;
  case "]": setSpeed(SPEEDS[Math.min(SPEEDS.length-1,i+1)]); break;
  case " ":
   // The video's own controls already toggle on space; everywhere else,
   // including a button just clicked, space means play / pause here.
   if (e.target === vid) return;
   if (vid.src) vid.paused ? vid.play() : vid.pause();
   break;
  default: return;
 }
 e.preventDefault();
});
window.addEventListener("resize", draw);
// setMode switches tabs. Leaving one stops what it was playing: the video
// on the way to the replay, the replay on the way back.
// pageURL is the page as it stands: the map (unless the default) and the tab.
function pageURL() {
 const q = new URLSearchParams();
 if (M!==D.maps[0]) q.set("map", M.name);
 if (MODE==="map") q.set("view", "map");
 if (EMBED) q.set("embed", "1");
 return "?"+q.toString();
}
function setMode(m, push) {
 if (m===MODE) return;
 MODE = m;
 // pushState so Back returns to the other tab; refused on some file pages
 if (push) try { history.pushState(null, "", pageURL()); } catch (e) {}
 if (m==="map") vid.pause(); else aToggle(false);
 placeMode(); drawMap(lastPer); draw();
}
for (const b of document.querySelectorAll(".tabs button")) b.onclick = ()=>setMode(b.dataset.mode, true);
window.addEventListener("popstate", ()=>{
 const q = new URLSearchParams(location.search);
 setMap(q.get("map") || D.maps[0].name, false);
 setMode(q.get("view")==="map" ? "map" : "pov", false);
});
// ---- the map switch: the filters that mean the same on every map stay ----
function mapSwitch() {
 const w = document.getElementById("mapSw"); w.innerHTML = "";
 for (const m of D.maps) {
  const b = document.createElement("button"); b.type = "button";
  b.textContent = mapTitle(m.name);
  const n = document.createElement("span"); n.className = "n"; n.textContent = D.rows.filter(r=>r.map===m.name).length;
  b.appendChild(n); b.title = n.textContent+" rounds on "+m.name;
  b.setAttribute("aria-pressed", String(m===M));
  b.onclick = ()=>setMap(m.name, true);
  w.appendChild(b);
 }
}
function subText() {
 const demos = new Set(rows.map(r=>r.demo)).size, rec = rows.filter(r=>r.video).length;
 document.getElementById("subPov").innerHTML = "";
 document.getElementById("subPov").append("Every round "+PLAYER+" played on "+mapTitle(M.name)+" in "+demos+" demo(s): spawn, round type, what happened. "+rec+
  " recorded as POV clips (freeze end to death, or to round end if alive) - ", Object.assign(document.createElement("b"), {textContent:"Play filtered"}), " watches the rounds the filters leave, one after another.");
}
// setMap switches map. Spawn and demo choices are the old map's, so they go;
// side, buy, round and weapon mean the same everywhere and stay. What was
// playing belongs to the old map and stops.
function setMap(name, push) {
 const m = D.maps.find(x=>x.name===name);
 if (!m || m===M) return;
 M = m; rows = D.rows.filter(r=>r.map===M.name);
 F.spawn.clear(); F.demo.clear();
 auto = false; vid.pause(); vid.removeAttribute("src"); vid.load(); setTrack(null);
 document.getElementById("now").innerHTML = '<span class="muted">Pick a round from the playlist, or Play filtered.</span>';
 aToggle(false); aT = 0; hoverKey = null; heatCache.key = "";
 setGeometry(); setRadarImgs(); cur = VIEW.slice();
 buildFilters(); mapSwitch(); subText();
 if (push) try { history.pushState(null, "", pageURL()); } catch (e) {}
 render();
}
mapSwitch(); subText();
// #r=<demo>/<round>&t=<seconds> opens that round paused at that moment: a
// link to one moment of one clip.
(function(){
 const h = new URLSearchParams(location.hash.slice(1)), key = h.get("r");
 if (!key) return;
 const row = D.rows.find(r=>r.key===key); if (row) setMap(row.map, false);
 const i = shown.findIndex(r=>r.key===key && r.video); if (i<0) return;
 play(i); vid.pause();
 vid.addEventListener("loadedmetadata", ()=>{ vid.currentTime = +h.get("t")||0; }, {once:true});
})();
</script>
</body></html>`))
