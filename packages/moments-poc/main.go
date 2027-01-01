// Command moments-poc is the proof of concept for docs/moments.md: it builds
// the moments index from parsed demo folders, checks the openings against
// analytics, loads the rows into a Postgres to measure what they really cost,
// optionally multiplies them to see how storage and queries scale, and draws
// the opening comparison and a utility library as one HTML page. With -pov
// it writes the round-instance page instead: every round one player played,
// labelled and filterable, with their recorded POV clips.
//
//	go run ./moments-poc -pov ../out/pov.html -clips clips.json -videos <dir> ../out/*/
//
//	go run ./moments-poc -db postgres://postgres@localhost:5433/postgres \
//	    -scale 60 -html ../out/moments-poc.html ../out/*/
//
// Throwaway: it creates and drops its own tables (schema moments_poc) and
// must never be pointed at a real database.
package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"html/template"
	"image"
	_ "image/png"
	"log"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/jeremyjang22/cs2-demo-analyzer/packages/analytics"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/collector/csvsource"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/moments"
)

type demo struct {
	Name     string
	Dir      string
	Map      string
	TickRate float64
	Names    map[uint64]string
	Set      moments.Set
	Took     time.Duration
	TickRows int
}

func main() {
	var (
		dbURL   = flag.String("db", "", "a THROWAWAY Postgres to measure real storage in (schema moments_poc is dropped and recreated)")
		scale   = flag.Int("scale", 1, "load every demo this many times over, as distinct demos, to see how size and queries grow")
		htmlOut = flag.String("html", "", "write the opening comparison and utility library here")
		mapName = flag.String("map", "de_mirage", "map for the page")
		sideF   = flag.String("side", "T", "side for the opening comparison")
		playerA = flag.Uint64("a", 76561198074762801, "first player (default m0NESY)")
		playerB = flag.Uint64("b", 0, "second player (default: the most frequent opener on the map who is not -a)")
		uplayer = flag.Uint64("utility", 76561198074762801, "whose throws the utility library shows (default m0NESY)")
		radar   = flag.String("radar", filepath.Join("..", "assets", "radar"), "radar images and .txt files")
	)
	povOut := flag.String("pov", "", "write the round-instance page for -a here, on -map: a comma-separated list, or all for every map -a played")
	clipsF := flag.String("clips", "", "with -pov: clip-list's clips.json holding -a's pov clips; several, comma-separated")
	videoD := flag.String("videos", "", "with -pov: the folder CS Demo Manager recorded those clips into")
	videoB := flag.String("video-base", "", "with -pov: link clips as this prefix + their path inside -videos, not as file URLs; /pov-videos/ for the web app's dev server")
	dump := flag.Bool("dump", false, "print the -utility player's smokes on -map, one per line, and exit")
	flag.Parse()
	log.SetFlags(0)
	if *dump {
		for _, dir := range flag.Args() {
			d, err := build(dir)
			if err != nil || d.Map != *mapName {
				continue
			}
			for _, t := range d.Set.Throws {
				if t.Thrower == *uplayer && t.Kind == "smoke" {
					fmt.Printf("%s r%-2d %5.1fs stand %7.0f %7.0f  land %7.0f %7.0f  yaw %7.2f pitch %6.2f  %s speed %.0f\n",
						short(d.Name), t.Round, t.Seconds, t.StandX, t.StandY, t.LandX, t.LandY, t.Yaw, t.Pitch, t.Technique, t.Speed)
				}
			}
		}
		return
	}

	var demos []*demo
	for _, dir := range flag.Args() {
		if _, err := os.Stat(filepath.Join(dir, "manifest.json")); err != nil {
			continue
		}
		d, err := build(dir)
		if err != nil {
			log.Printf("skip %s: %v", filepath.Base(filepath.Clean(dir)), err)
			continue
		}
		demos = append(demos, d)
	}
	if len(demos) == 0 {
		log.Fatal("no demo folders built")
	}

	if *povOut != "" {
		var clips []string
		if *clipsF != "" {
			clips = strings.Split(*clipsF, ",")
		}
		if err := povPage(*povOut, *radar, demos, povMaps(*mapName, demos, *playerA), *playerA, clips, *videoD, *videoB); err != nil {
			log.Fatalf("pov page: %v", err)
		}
		log.Printf("wrote %s", *povOut)
		if *htmlOut == "" && *dbURL == "" {
			return
		}
	}

	report(demos)
	checkOpenings(demos)

	var scaleRows []scaleRow
	if *dbURL != "" {
		var err error
		if scaleRows, err = measure(*dbURL, demos, *scale, *playerA, *uplayer, *mapName, *sideF); err != nil {
			log.Fatalf("database: %v", err)
		}
	}
	if *htmlOut != "" {
		if err := page(*htmlOut, *radar, demos, *mapName, *sideF, *playerA, *playerB, *uplayer, scaleRows); err != nil {
			log.Fatalf("page: %v", err)
		}
		log.Printf("\nwrote %s", *htmlOut)
	}
}

func build(dir string) (*demo, error) {
	f, err := csvsource.Open(dir)
	if err != nil {
		return nil, err
	}
	b := &moments.Builder{TickRate: f.Manifest.TickRate}
	start := time.Now()
	if err := f.Run(b); err != nil {
		return nil, err
	}
	var man struct {
		TickRows int `json:"tick_rows"`
	}
	raw, _ := os.ReadFile(filepath.Join(dir, "manifest.json"))
	_ = json.Unmarshal(raw, &man)
	return &demo{
		Name: filepath.Base(filepath.Clean(dir)), Dir: dir, Map: f.Manifest.Map, TickRate: f.Manifest.TickRate,
		Names: f.Names, Set: b.Set, Took: time.Since(start), TickRows: man.TickRows,
	}, nil
}

func short(name string) string {
	if len(name) > 22 {
		return name[:22] + "…"
	}
	return name
}

func report(demos []*demo) {
	fmt.Printf("%-24s %-10s %8s | %6s %7s %6s %7s %6s | %8s %8s %8s | %s\n",
		"demo", "map", "ticks", "rounds", "players", "kills", "throws", "paths", "matched", "opening", "json KB", "build")
	var tot moments.Set
	var ticks int
	for _, d := range demos {
		s := d.Set
		matched, openings := 0, 0
		for _, t := range s.Throws {
			if t.Matched {
				matched++
			}
		}
		for _, k := range s.Kills {
			if k.Opening {
				openings++
			}
		}
		js, _ := json.Marshal(s)
		fmt.Printf("%-24s %-10s %8d | %6d %7d %6d %7d %6d | %7.0f%% %8d %8.0f | %s\n",
			short(d.Name), d.Map, d.TickRows, len(s.Rounds), len(s.RoundPlayers), len(s.Kills), len(s.Throws), len(s.Paths),
			100*float64(matched)/math.Max(1, float64(len(s.Throws))), openings, float64(len(js))/1024, d.Took.Round(time.Millisecond))
		tot.Rounds = append(tot.Rounds, s.Rounds...)
		tot.RoundPlayers = append(tot.RoundPlayers, s.RoundPlayers...)
		tot.Kills = append(tot.Kills, s.Kills...)
		tot.Throws = append(tot.Throws, s.Throws...)
		tot.Paths = append(tot.Paths, s.Paths...)
		ticks += d.TickRows
	}
	rows := len(tot.Rounds) + len(tot.RoundPlayers) + len(tot.Kills) + len(tot.Throws) + len(tot.Paths)
	fmt.Printf("\n%d demos: %d tick rows stay in files; %d index rows go in Postgres (%.0f tick rows per index row)\n",
		len(demos), ticks, rows, float64(ticks)/float64(rows))
}

// checkOpenings compares every demo's openings with analytics', which the
// stats pages and clip-list already use: the index must agree exactly.
func checkOpenings(demos []*demo) {
	bad := 0
	for _, d := range demos {
		m, err := analytics.LoadDir(filepath.Join("..", "out", d.Name))
		if err != nil {
			fmt.Printf("openings: %s: cannot load for analytics: %v\n", d.Name, err)
			continue
		}
		r := analytics.NewReport()
		r.Add(m, nil)
		want := map[string]bool{}
		for _, o := range r.Openings {
			want[fmt.Sprintf("%d/%d/%d", o.Round, o.Tick, o.Killer)] = true
		}
		got := map[string]bool{}
		for _, k := range d.Set.Kills {
			if k.Opening {
				got[fmt.Sprintf("%d/%d/%d", k.Round, k.Tick, k.Killer)] = true
			}
		}
		same := len(want) == len(got)
		for k := range want {
			if !got[k] {
				same = false
			}
		}
		if !same {
			bad++
			fmt.Printf("openings: %s: index has %d, analytics %d - DIFFERENT\n", d.Name, len(got), len(want))
		}
	}
	if bad == 0 {
		fmt.Printf("openings: all %d demos agree with analytics exactly\n", len(demos))
	}
}

// --- Postgres ---------------------------------------------------------------

const ddl = `
DROP SCHEMA IF EXISTS moments_poc CASCADE;
CREATE SCHEMA moments_poc;
SET search_path = moments_poc;
CREATE TABLE demos (id integer PRIMARY KEY, name text NOT NULL, map text NOT NULL);
CREATE TABLE rounds (
  demo_id integer NOT NULL REFERENCES demos ON DELETE CASCADE, number integer NOT NULL,
  freeze_end_tick integer, end_tick integer, winner_side text, reason smallint,
  t_equipment integer, ct_equipment integer,
  plant_tick integer, plant_site text, plant_x real, plant_y real,
  PRIMARY KEY (demo_id, number));
CREATE TABLE round_players (
  demo_id integer NOT NULL REFERENCES demos ON DELETE CASCADE, round integer NOT NULL, steamid bigint NOT NULL,
  side text, equipment integer, survived boolean,
  PRIMARY KEY (demo_id, round, steamid));
CREATE INDEX ON round_players (steamid);
CREATE TABLE kills (
  demo_id integer NOT NULL REFERENCES demos ON DELETE CASCADE, round integer NOT NULL, tick integer NOT NULL,
  seconds real, killer bigint, victim bigint, assister bigint, killer_side text, victim_side text,
  weapon text, headshot boolean, through_smoke boolean,
  killer_x real, killer_y real, killer_z real, victim_x real, victim_y real, victim_z real,
  opening boolean NOT NULL);
CREATE INDEX ON kills (demo_id, round);
CREATE INDEX ON kills (killer) WHERE opening;
CREATE INDEX ON kills (victim) WHERE opening;
CREATE TABLE throws (
  demo_id integer NOT NULL REFERENCES demos ON DELETE CASCADE, round integer NOT NULL,
  thrower bigint, side text, kind text, release_tick integer, seconds real,
  stand_x real, stand_y real, stand_z real, yaw real, pitch real, speed real,
  airborne boolean, ducking boolean, technique text, click text,
  land_x real, land_y real, land_z real,
  effect_tick integer, effect_x real, effect_y real, effect_z real, radius real);
CREATE INDEX ON throws (thrower, kind);
CREATE INDEX ON throws (demo_id, round);
CREATE TABLE duel_paths (
  demo_id integer NOT NULL REFERENCES demos ON DELETE CASCADE, round integer NOT NULL, steamid bigint NOT NULL,
  role text, from_tick integer, to_tick integer, points jsonb,
  PRIMARY KEY (demo_id, round, steamid));
`

type scaleRow struct {
	Demos   int
	Table   map[string]int64 // bytes, with indexes and TOAST
	Total   int64
	Queries map[string]float64 // ms
}

var tables = []string{"rounds", "round_players", "kills", "throws", "duel_paths"}

func measure(url string, demos []*demo, scale int, opener, thrower uint64, mapName, sideName string) ([]scaleRow, error) {
	if !regexp.MustCompile(`@(localhost|127\.0\.0\.1)[:/]`).MatchString(url) {
		return nil, fmt.Errorf("refusing %q: this drops tables, so it only runs against localhost", url)
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		return nil, err
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, ddl); err != nil {
		return nil, err
	}

	// Measure at each step of 1x, then multiples, so growth is visible.
	steps := []int{1}
	for _, s := range []int{5, 15, 30, 60, 125} {
		if s <= scale {
			steps = append(steps, s)
		}
	}
	if scale > 1 && steps[len(steps)-1] != scale {
		steps = append(steps, scale)
	}
	var out []scaleRow
	loaded := 0
	nextID := 1
	for _, target := range steps {
		for ; loaded < target; loaded++ {
			for _, d := range demos {
				if err := load(ctx, conn, nextID, d); err != nil {
					return nil, err
				}
				nextID++
			}
		}
		if _, err := conn.Exec(ctx, "ANALYZE"); err != nil {
			return nil, err
		}
		row := scaleRow{Demos: loaded * len(demos), Table: map[string]int64{}, Queries: map[string]float64{}}
		for _, t := range tables {
			var n int64
			if err := conn.QueryRow(ctx, "SELECT pg_total_relation_size('moments_poc."+t+"')").Scan(&n); err != nil {
				return nil, err
			}
			row.Table[t] = n
			row.Total += n
		}
		for name, q := range queries(opener, thrower, mapName, sideName) {
			ms, err := timeQuery(ctx, conn, q)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			row.Queries[name] = ms
		}
		out = append(out, row)
	}

	fmt.Printf("\nPostgres, real sizes with indexes (%s):\n", url)
	fmt.Printf("%7s | %9s %9s %9s %9s %9s | %9s %9s | %10s %10s\n", "demos", "rounds", "players", "kills", "throws", "paths", "total", "per demo", "openings", "lineups")
	for _, r := range out {
		fmt.Printf("%7d | %9s %9s %9s %9s %9s | %9s %9s | %8.1fms %8.1fms\n", r.Demos,
			mb(r.Table["rounds"]), mb(r.Table["round_players"]), mb(r.Table["kills"]), mb(r.Table["throws"]), mb(r.Table["duel_paths"]),
			mb(r.Total), kb(r.Total/int64(r.Demos)), r.Queries["openings"], r.Queries["lineups"])
	}
	last := out[len(out)-1]
	per := float64(last.Total) / float64(last.Demos)
	fmt.Printf("\nAt %.0f KB a demo, Supabase's free 500 MB holds about %.0f demos (before telemetry and the catalogue).\n",
		per/1024, 500*1024*1024/per)
	return out, nil
}

func mb(n int64) string { return fmt.Sprintf("%.2f MB", float64(n)/(1<<20)) }
func kb(n int64) string { return fmt.Sprintf("%.0f KB", float64(n)/(1<<10)) }

// queries are the two the views run: one player's openings with routes on a
// map and side, and one player's smokes on a map grouped into lineups.
func queries(opener, thrower uint64, mapName, sideName string) map[string]string {
	return map[string]string{
		"openings": fmt.Sprintf(`SELECT k.demo_id, k.round, k.seconds, k.victim, p.points
			FROM moments_poc.kills k JOIN moments_poc.demos d ON d.id = k.demo_id
			JOIN moments_poc.duel_paths p ON p.demo_id = k.demo_id AND p.round = k.round AND p.steamid = k.killer
			WHERE k.opening AND k.killer = %d AND k.killer_side = '%s' AND d.map = '%s'`, opener, sideName, mapName),
		"lineups": fmt.Sprintf(`SELECT round(stand_x/16) sx, round(stand_y/16) sy, round(land_x/64) lx, round(land_y/64) ly,
				count(*), avg(yaw), avg(pitch), mode() WITHIN GROUP (ORDER BY technique)
			FROM moments_poc.throws t JOIN moments_poc.demos d ON d.id = t.demo_id
			WHERE t.thrower = %d AND t.kind = 'smoke' AND d.map = '%s'
			GROUP BY 1, 2, 3, 4 ORDER BY count(*) DESC`, thrower, mapName),
	}
}

// timeQuery is the server's own execution time, best of three, so the
// connection and the client's decoding are not what is measured.
func timeQuery(ctx context.Context, conn *pgx.Conn, q string) (float64, error) {
	best := math.MaxFloat64
	for i := 0; i < 3; i++ {
		var plan string
		if err := conn.QueryRow(ctx, "EXPLAIN (ANALYZE, FORMAT JSON) "+q).Scan(&plan); err != nil {
			return 0, err
		}
		var p []struct {
			Exec float64 `json:"Execution Time"`
		}
		if err := json.Unmarshal([]byte(plan), &p); err != nil || len(p) == 0 {
			return 0, fmt.Errorf("read plan: %v", err)
		}
		best = math.Min(best, p[0].Exec)
	}
	return best, nil
}

func load(ctx context.Context, conn *pgx.Conn, id int, d *demo) error {
	if _, err := conn.Exec(ctx, "INSERT INTO moments_poc.demos VALUES ($1, $2, $3)", id, fmt.Sprintf("%s#%d", d.Name, id), d.Map); err != nil {
		return err
	}
	s := d.Set
	copyRows := func(table string, cols []string, n int, row func(i int) []any) error {
		_, err := conn.CopyFrom(ctx, pgx.Identifier{"moments_poc", table}, cols, pgx.CopyFromSlice(n, func(i int) ([]any, error) { return row(i), nil }))
		return err
	}
	nz := func(v uint64) any {
		if v == 0 {
			return nil
		}
		return int64(v)
	}
	str := func(v string) any {
		if v == "" {
			return nil
		}
		return v
	}
	if err := copyRows("rounds", []string{"demo_id", "number", "freeze_end_tick", "end_tick", "winner_side", "reason", "t_equipment", "ct_equipment", "plant_tick", "plant_site", "plant_x", "plant_y"},
		len(s.Rounds), func(i int) []any {
			r := s.Rounds[i]
			var pt, px, py any
			if r.PlantTick != 0 {
				pt, px, py = r.PlantTick, r.PlantX, r.PlantY
			}
			return []any{id, r.Number, r.FreezeEndTick, r.EndTick, str(r.Winner), int16(r.Reason), r.TEquip, r.CTEquip, pt, str(r.PlantSite), px, py}
		}); err != nil {
		return err
	}
	if err := copyRows("round_players", []string{"demo_id", "round", "steamid", "side", "equipment", "survived"},
		len(s.RoundPlayers), func(i int) []any {
			p := s.RoundPlayers[i]
			return []any{id, p.Round, int64(p.SteamID), str(p.Side), p.Equip, p.Survived}
		}); err != nil {
		return err
	}
	if err := copyRows("kills", []string{"demo_id", "round", "tick", "seconds", "killer", "victim", "assister", "killer_side", "victim_side", "weapon", "headshot", "through_smoke", "killer_x", "killer_y", "killer_z", "victim_x", "victim_y", "victim_z", "opening"},
		len(s.Kills), func(i int) []any {
			k := s.Kills[i]
			pos := []any{nil, nil, nil, nil, nil, nil}
			if k.HasPos {
				pos = []any{k.KillerX, k.KillerY, k.KillerZ, k.VictimX, k.VictimY, k.VictimZ}
			}
			return append([]any{id, k.Round, k.Tick, k.Seconds, nz(k.Killer), nz(k.Victim), nz(k.Assister), str(k.KillerSide), str(k.VictimSide), k.Weapon, k.Headshot, k.Smoke}, append(pos, k.Opening)...)
		}); err != nil {
		return err
	}
	if err := copyRows("throws", []string{"demo_id", "round", "thrower", "side", "kind", "release_tick", "seconds", "stand_x", "stand_y", "stand_z", "yaw", "pitch", "speed", "airborne", "ducking", "technique", "click", "land_x", "land_y", "land_z", "effect_tick", "effect_x", "effect_y", "effect_z", "radius"},
		len(s.Throws), func(i int) []any {
			t := s.Throws[i]
			eff := []any{nil, nil, nil, nil, nil}
			if t.Matched {
				eff = []any{t.EffectTick, t.EffectX, t.EffectY, t.EffectZ, t.Radius}
			}
			return append([]any{id, t.Round, nz(t.Thrower), str(t.Side), t.Kind, t.ReleaseTick, t.Seconds, t.StandX, t.StandY, t.StandZ, t.Yaw, t.Pitch, t.Speed, t.Airborne, t.Ducking, str(t.Technique), str(t.Click), t.LandX, t.LandY, t.LandZ}, eff...)
		}); err != nil {
		return err
	}
	return copyRows("duel_paths", []string{"demo_id", "round", "steamid", "role", "from_tick", "to_tick", "points"},
		len(s.Paths), func(i int) []any {
			p := s.Paths[i]
			pts, _ := json.Marshal(p.Points)
			return []any{id, p.Round, int64(p.SteamID), p.Role, p.FromTick, p.ToTick, string(pts)}
		})
}

// --- the page ---------------------------------------------------------------

type radarInfo struct {
	PosX, PosY, Scale float64
	W, H              int
	DataURI           template.URL

	// HasLower is set on a map with two floors (Nuke, Vertigo): its .txt
	// has a "lower" vertical section and a <map>_lower.png sits beside it.
	// Below Split (world z) a point belongs on Lower, the second image.
	HasLower bool
	Split    float64
	Lower    template.URL
}

// low is whether world height z is on the map's lower floor.
func (r radarInfo) low(z float32) bool { return r.HasLower && float64(z) < r.Split }

func readRadar(dir, mapName string) (radarInfo, error) {
	var r radarInfo
	txt, err := os.ReadFile(filepath.Join(dir, mapName+".txt"))
	if err != nil {
		return r, err
	}
	num := func(key string) float64 {
		m := regexp.MustCompile(`"` + key + `"\s+"(-?[0-9.]+)"`).FindSubmatch(txt)
		if m == nil {
			return 0
		}
		v, _ := strconv.ParseFloat(string(m[1]), 64)
		return v
	}
	r.PosX, r.PosY, r.Scale = num("pos_x"), num("pos_y"), num("scale")
	png, err := os.ReadFile(filepath.Join(dir, mapName+".png"))
	if err != nil {
		return r, err
	}
	cfg, _, err := image.DecodeConfig(strings.NewReader(string(png)))
	if err != nil {
		return r, err
	}
	r.W, r.H = cfg.Width, cfg.Height
	r.DataURI = template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(png))
	// The lower section's AltitudeMax is the floor's ceiling: the height
	// below which CS2 itself switches to the lower radar.
	if m := regexp.MustCompile(`"lower"[^{]*\{[^}]*"AltitudeMax"\s+"(-?[0-9.]+)"`).FindSubmatch(txt); m != nil {
		if low, err := os.ReadFile(filepath.Join(dir, mapName+"_lower.png")); err == nil {
			r.HasLower = true
			r.Split, _ = strconv.ParseFloat(string(m[1]), 64)
			r.Lower = template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(low))
		}
	}
	return r, nil
}

func (r radarInfo) px(x, y float32) (float64, float64) {
	return (float64(x) - r.PosX) / r.Scale, (r.PosY - float64(y)) / r.Scale
}

type route struct {
	Who     string // a or b
	Label   string
	Points  string // SVG polyline points
	KillX   float64
	KillY   float64
	VictimX float64
	VictimY float64
	Seconds float32
}

type lineup struct {
	SX, SY, LX, LY float64
	Count          int
	Technique      string
	Click          string
	Setpos         string
	Title          string
	R              float64
}

type pageData struct {
	Map, Side        string
	Radar            radarInfo
	NameA, NameB     string
	CountA, CountB   int
	MedianA, MedianB string
	Routes           []route
	UtilName         string
	Smokes           int
	Lineups          []lineup
	Scale            []scaleRow
	Demos            int
	MapDemos         int
}

func page(out, radarDir string, demos []*demo, mapName, sideName string, a, b, util uint64, scale []scaleRow) error {
	rd, err := readRadar(radarDir, mapName)
	if err != nil {
		return err
	}
	names := map[uint64]string{}
	var onMap []*demo
	for _, d := range demos {
		for id, n := range d.Names {
			names[id] = n
		}
		if d.Map == mapName {
			onMap = append(onMap, d)
		}
	}
	if b == 0 { // the most frequent opener on this map and side, other than a
		counts := map[uint64]int{}
		for _, d := range onMap {
			for _, k := range d.Set.Kills {
				if k.Opening && k.KillerSide == sideName && k.Killer != a {
					counts[k.Killer]++
				}
			}
		}
		for id, n := range counts {
			if n > counts[b] {
				b = id
			}
		}
	}

	data := pageData{Map: mapName, Side: sideName, Radar: rd, NameA: names[a], NameB: names[b], UtilName: names[util], Scale: scale, Demos: len(demos), MapDemos: len(onMap)}
	var secsA, secsB []float64
	for _, d := range onMap {
		paths := map[string]moments.Path{}
		for _, p := range d.Set.Paths {
			paths[fmt.Sprintf("%d/%d", p.Round, p.SteamID)] = p
		}
		for _, k := range d.Set.Kills {
			if !k.Opening || k.KillerSide != sideName || (k.Killer != a && k.Killer != b) || !k.HasPos {
				continue
			}
			who := "a"
			if k.Killer == b {
				who = "b"
			}
			p := paths[fmt.Sprintf("%d/%d", k.Round, k.Killer)]
			var pts []string
			for _, xy := range p.Points {
				x, y := rd.px(xy[0], xy[1])
				pts = append(pts, fmt.Sprintf("%.1f,%.1f", x, y))
			}
			kx, ky := rd.px(k.KillerX, k.KillerY)
			vx, vy := rd.px(k.VictimX, k.VictimY)
			data.Routes = append(data.Routes, route{
				Who: who, Points: strings.Join(pts, " "), KillX: kx, KillY: ky, VictimX: vx, VictimY: vy, Seconds: k.Seconds,
				Label: fmt.Sprintf("%s · %s round %d · kill at %.1fs (%s) on %s", names[k.Killer], short(d.Name), k.Round, k.Seconds, k.Weapon, names[k.Victim]),
			})
			if who == "a" {
				data.CountA++
				secsA = append(secsA, float64(k.Seconds))
			} else {
				data.CountB++
				secsB = append(secsB, float64(k.Seconds))
			}
		}
	}
	data.MedianA, data.MedianB = median(secsA), median(secsB)

	// Lineups: a throw joins a group when he stood within 32 units of the
	// group's first throw and it landed within 128. Distance, not a grid: a
	// grid splits two near-identical throws that straddle a cell edge, which
	// on the m0NESY demos turned 48 smokes into 45 "lineups".
	var groups [][]moments.Throw
	near := func(ax, ay, bx, by float32, r float64) bool {
		return math.Hypot(float64(ax-bx), float64(ay-by)) <= r
	}
	for _, d := range onMap {
		for _, t := range d.Set.Throws {
			if t.Thrower != util || t.Kind != "smoke" || t.Technique == "" {
				continue
			}
			data.Smokes++
			joined := false
			for i, g := range groups {
				if near(t.StandX, t.StandY, g[0].StandX, g[0].StandY, 32) && near(t.LandX, t.LandY, g[0].LandX, g[0].LandY, 128) {
					groups[i] = append(g, t)
					joined = true
					break
				}
			}
			if !joined {
				groups = append(groups, []moments.Throw{t})
			}
		}
	}
	for _, g := range groups {
		t := g[0]
		sx, sy := rd.px(t.StandX, t.StandY)
		lx, ly := rd.px(t.LandX, t.LandY)
		tech, clk := mode(g, func(t moments.Throw) string { return t.Technique }), mode(g, func(t moments.Throw) string { return t.Click })
		setpos := fmt.Sprintf("setpos %.2f %.2f %.2f; setang %.2f %.2f 0", t.StandX, t.StandY, t.StandZ, t.Pitch, t.Yaw)
		data.Lineups = append(data.Lineups, lineup{
			SX: sx, SY: sy, LX: lx, LY: ly, Count: len(g), Technique: tech, Click: clk, Setpos: setpos,
			R:     3 + 2*math.Sqrt(float64(len(g))),
			Title: fmt.Sprintf("thrown %d× · %s · %s · ~%.0fs into the round\n%s", len(g), tech, clickText(clk), g[0].Seconds, setpos),
		})
	}
	sort.Slice(data.Lineups, func(i, j int) bool { return data.Lineups[i].Count > data.Lineups[j].Count })

	f, err := os.Create(out)
	if err != nil {
		return err
	}
	defer f.Close()
	return tmpl.Execute(f, data)
}

// clickText: FACEIT's demos carry no button data at all (0 of 1.46M tick
// rows in 1-604132bd), so for them the click cannot be known.
func clickText(c string) string {
	if c == "" {
		return "click not recorded in this demo"
	}
	return c + "-click"
}

func median(v []float64) string {
	if len(v) == 0 {
		return "-"
	}
	sort.Float64s(v)
	return fmt.Sprintf("%.1fs", v[len(v)/2])
}

func mode(g []moments.Throw, f func(moments.Throw) string) string {
	c := map[string]int{}
	best := ""
	for _, t := range g {
		c[f(t)]++
		if c[f(t)] > c[best] {
			best = f(t)
		}
	}
	return best
}

var tmpl = template.Must(template.New("page").Funcs(template.FuncMap{
	"mb": func(n int64) string { return fmt.Sprintf("%.1f MB", float64(n)/(1<<20)) },
	"kb": func(n int64, d int) string { return fmt.Sprintf("%.0f KB", float64(n)/float64(d)/1024) },
	"ms": func(v float64) string { return fmt.Sprintf("%.1f ms", v) },
}).Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><title>Moments proof of concept - {{.Map}}</title>
<style>
:root { --surface:#191919; --panel:#222; --text:#efefef; --muted:#9c9c9c; --a:#338ced; --b:#e76624; --util:#00a888; --line:#383838; }
body { margin:0; background:var(--surface); color:var(--text); font:14px/1.45 system-ui, sans-serif; }
main { max-width:1500px; margin:0 auto; padding:24px; }
h1 { font-size:20px; margin:0 0 4px; } h2 { font-size:16px; margin:0 0 8px; }
p.sub { color:var(--muted); margin:0 0 20px; }
.grid { display:grid; grid-template-columns:1fr 1fr; gap:24px; }
.card { background:var(--panel); border:1px solid var(--line); border-radius:8px; padding:16px; }
svg { width:100%; height:auto; display:block; border-radius:4px; }
.legend { display:flex; gap:18px; margin:8px 0; color:var(--muted); }
.legend b { color:var(--text); font-weight:600; }
.sw { display:inline-block; width:12px; height:12px; border-radius:2px; margin-right:6px; vertical-align:-1px; }
.route { fill:none; stroke-width:2; stroke-linejoin:round; opacity:.75; }
.route:hover { stroke-width:4; opacity:1; }
table { border-collapse:collapse; width:100%; font-variant-numeric:tabular-nums; }
th, td { text-align:right; padding:4px 8px; border-bottom:1px solid var(--line); }
th:first-child, td:first-child { text-align:left; } th { color:var(--muted); font-weight:500; }
code { background:#111; padding:2px 6px; border-radius:4px; font-size:12px; }
#tip { position:fixed; pointer-events:none; background:#000d; border:1px solid var(--line); border-radius:6px; padding:6px 8px; font-size:12px; white-space:pre; display:none; max-width:520px; }
.note { color:var(--muted); font-size:12px; margin-top:8px; }
</style></head><body><main>
<h1>Moments proof of concept · {{.Map}}</h1>
<p class="sub">Built from {{.Demos}} parsed demos ({{.MapDemos}} on {{.Map}}). Everything below is a query over the new index tables; routes are the 4 Hz duel_paths rows.</p>

<div class="grid">
<section class="card">
<h2>Opening kills as {{.Side}}: routes from freeze end to the kill</h2>
<div class="legend">
 <span><span class="sw" style="background:var(--a)"></span><b>{{.NameA}}</b> {{.CountA}} openings, median {{.MedianA}}</span>
 <span><span class="sw" style="background:var(--b)"></span><b>{{.NameB}}</b> {{.CountB}} openings, median {{.MedianB}}</span>
</div>
<svg viewBox="0 0 {{.Radar.W}} {{.Radar.H}}">
 <image href="{{.Radar.DataURI}}" width="{{.Radar.W}}" height="{{.Radar.H}}" opacity=".55"/>
 {{range .Routes}}<g data-tip="{{.Label}}">
  <polyline class="route" points="{{.Points}}" stroke="var(--{{.Who}})"/>
  <line x1="{{.KillX}}" y1="{{.KillY}}" x2="{{.VictimX}}" y2="{{.VictimY}}" stroke="var(--{{.Who}})" stroke-dasharray="3 3" opacity=".6"/>
  <circle cx="{{.KillX}}" cy="{{.KillY}}" r="5" fill="var(--{{.Who}})" stroke="#191919" stroke-width="2"/>
  <path d="M{{.VictimX}} {{.VictimY}} m-4 -4 l8 8 m0 -8 l-8 8" stroke="var(--text)" stroke-width="2"/>
 </g>{{end}}
</svg>
<p class="note">Dot: where the killer stood at the kill. ✕: the victim. Dashed: the line of the duel. Hover a route for the round.</p>
</section>

<section class="card">
<h2>{{.UtilName}}'s smokes: {{len .Lineups}} lineups from {{.Smokes}} throws</h2>
<div class="legend"><span>Small dot: where he stood · large dot: where it landed · size: how often</span></div>
<svg viewBox="0 0 {{.Radar.W}} {{.Radar.H}}">
 <image href="{{.Radar.DataURI}}" width="{{.Radar.W}}" height="{{.Radar.H}}" opacity=".55"/>
 {{range .Lineups}}<g data-tip="{{.Title}}">
  <line x1="{{.SX}}" y1="{{.SY}}" x2="{{.LX}}" y2="{{.LY}}" stroke="var(--util)" stroke-width="1.5" opacity=".55"/>
  <circle cx="{{.SX}}" cy="{{.SY}}" r="3" fill="var(--util)"/>
  <circle cx="{{.LX}}" cy="{{.LY}}" r="{{.R}}" fill="var(--util)" fill-opacity=".35" stroke="var(--util)" stroke-width="2"/>
 </g>{{end}}
</svg>
<p class="note">Hover for the technique (inferred from speed, airborne and buttons) and the practice command. Treat it as where he stood and aimed: confirm in game.</p>
</section>
</div>

{{if .Scale}}
<section class="card" style="margin-top:24px">
<h2>How it scales: real Postgres sizes, with indexes</h2>
<table>
<tr><th>demos</th><th>rounds</th><th>round_players</th><th>kills</th><th>throws</th><th>duel_paths</th><th>total</th><th>per demo</th><th>openings query</th><th>lineups query</th></tr>
{{range .Scale}}<tr><td>{{.Demos}}</td><td>{{mb (index .Table "rounds")}}</td><td>{{mb (index .Table "round_players")}}</td><td>{{mb (index .Table "kills")}}</td><td>{{mb (index .Table "throws")}}</td><td>{{mb (index .Table "duel_paths")}}</td><td>{{mb .Total}}</td><td>{{kb .Total .Demos}}</td><td>{{ms (index .Queries "openings")}}</td><td>{{ms (index .Queries "lineups")}}</td></tr>
{{end}}</table>
<p class="note">Beyond the first row, the same demos are loaded again as distinct demos, so sizes grow as real ones would; query times are the server's own, best of three.</p>
</section>
{{end}}
</main>
<div id="tip"></div>
<script>
const tip = document.getElementById('tip');
document.querySelectorAll('[data-tip]').forEach(g => {
  g.addEventListener('mousemove', e => { tip.textContent = g.dataset.tip; tip.style.display = 'block'; tip.style.left = (e.clientX + 14) + 'px'; tip.style.top = (e.clientY + 14) + 'px'; });
  g.addEventListener('mouseleave', () => tip.style.display = 'none');
});
</script>
</body></html>`))
