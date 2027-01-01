// Package rounds builds rounds.json: every player's every round in one demo,
// labelled so rounds can be found across many demos - side, where they
// spawned, what each team bought, the opening duel, kills, death - with the
// route they took, at 4 Hz, from freeze end until they died or the round
// ended.
//
// It is what a pro's Rounds tab reads. The tab loads one rounds.json per
// game and combines them in the browser, so the file holds one demo and
// nothing that depends on the others: spawn points in particular are stored
// as positions and named in the browser, from every game it loaded (spawn
// points are only recognisable as points across many rounds).
//
// It is a collector.Sink, as the payload builder is, so it is built in the
// same single parse, from a .dem or a CSV folder alike. It grew out of the
// moments proof of concept (docs/moments.md).
package rounds

import (
	"errors"
	"math"
	"sort"
	"strconv"

	"github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/common"

	"github.com/jeremyjang22/cs2-demo-analyzer/packages/collector"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/payload"
)

// Version is the file's format. A reader that finds a newer one than it
// knows should say so rather than guess.
const Version = 1

// DefaultHz is the route's sample rate: smooth at the scale of the whole map,
// and small enough that a game's every route is a few hundred KB.
const DefaultHz = 4

// File is rounds.json.
type File struct {
	Version  int               `json:"version"`
	Demo     string            `json:"demo"`
	Map      string            `json:"map"`
	Radar    payload.RadarJSON `json:"radar"`
	Sections []string          `json:"sections"` // floor names; a route's lvl indexes these
	TickRate float64           `json:"tick_rate"`
	Hz       float64           `json:"hz"` // route samples per second
	Players  []Player          `json:"players"`
	Rounds   []Round           `json:"rounds"`
	// Instances is every player's every round: a round instance each.
	Instances []Instance `json:"instances"`
}

// Player names a steamid. Ids are strings: a steamid is past the integers a
// JavaScript number holds exactly.
type Player struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Round is what one round was, the same for everyone in it.
type Round struct {
	N      int32  `json:"n"`
	Winner string `json:"winner"` // T, CT, or "" for a draw or unknown
	// FreezeEnd is the tick every time in the file counts from: a POV clip
	// (packages/povclips) says its start as a tick, and this places it in the
	// round.
	FreezeEnd int32 `json:"freeze_end"`
	// Plant is when the bomb was first planted, in seconds from freeze end,
	// and where; nil when it was not.
	Plant *Plant `json:"plant,omitempty"`
}

type Plant struct {
	T    float64 `json:"t"`
	Site string  `json:"site"`
}

// Instance is one player's round.
type Instance struct {
	Round int32  `json:"r"`
	ID    string `json:"id"`
	Side  string `json:"side"` // T or CT
	Won   bool   `json:"won"`

	// Buy and Vs are BuyType of the player's team and of the other team: what
	// they had to work with, and what they were up against. Equip is the
	// player's own equipment value at freeze end.
	Buy   string `json:"buy"`
	Vs    string `json:"vs"`
	Equip int32  `json:"equip"`

	// Spawn is where they stood at freeze end, in world units. Nobody can
	// move in freezetime, so it is the spawn point CS2 put them on. Nil when
	// they had no position then (they joined late).
	Spawn *[2]int `json:"spawn,omitempty"`

	// Kills is each enemy they killed, in order. A teamkill or a suicide is
	// nobody's kill (a kill is an enemy kill - see CLAUDE.md).
	Kills []Kill `json:"kills"`
	// OpeningKill and OpeningDeath: they made, or were, the round's first
	// enemy kill in live play - the rule analytics' openings use.
	OpeningKill  bool `json:"openingKill"`
	OpeningDeath bool `json:"openingDeath"`

	// Death is how they died; nil when they did not. A death after the round
	// was decided is still a death.
	Death *Death `json:"death"`
	// Saved: alive at the end of a round their team lost - kept the weapons
	// instead of dying for a round already gone.
	Saved bool `json:"saved"`

	// The route: x, y in whole world units and the floor of each point, one
	// point every 1/Hz seconds from freeze end, the first From points after
	// it (a late joiner's route starts late), up to their last living
	// moment.
	From int    `json:"from,omitempty"`
	X    []int  `json:"x"`
	Y    []int  `json:"y"`
	Lvl  string `json:"lvl"`
}

// Kill is one enemy killed: when, with what, and where both stood.
type Kill struct {
	T        float64 `json:"t"` // seconds from freeze end
	Victim   string  `json:"victim"`
	Weapon   string  `json:"weapon"`
	Headshot bool    `json:"hs"`
	// Positions are from the tick rows at the kill: the event carries none.
	// Pos is false when either player had no row then.
	Pos bool `json:"pos"`
	X   int  `json:"x"`
	Y   int  `json:"y"`
	L   int  `json:"l"`
	VX  int  `json:"vx"`
	VY  int  `json:"vy"`
	VL  int  `json:"vl"`
}

// Death is how one player died.
type Death struct {
	T      float64 `json:"t"`  // seconds from freeze end
	By     string  `json:"by"` // "" for the world, a fall or a suicide
	Weapon string  `json:"weapon"`
	Pos    bool    `json:"pos"`
	X      int     `json:"x"`
	Y      int     `json:"y"`
	L      int     `json:"l"`
}

// Round types, from a team's equipment value at freeze end.
const (
	BuyPistol = "pistol"
	BuyEco    = "eco"
	BuyForce  = "force"
	BuyFull   = "full"
)

// Team equipment thresholds. INFERRED, not measured: chosen from the
// distribution of team equipment at freeze end in the first eight parsed
// demos, where pistol rounds sat at $4,200-4,500 (each player's $800 plus
// the default pistol), full buys bunched at $20,000-32,000, and the rounds
// between were thinly spread. A team under $7,500 has at most a pistol and
// armour each.
const (
	ecoBelow = 7500
	fullFrom = 20000
)

// BuyType names a round for one team: the first round of each half is a
// pistol round, the rest go by equipment value. It assumes MR12 halves,
// which every demo here has; overtime starts with money for a full buy and
// is never a pistol round.
func BuyType(round, teamEquip int32) string {
	switch {
	case round == 1 || round == 13:
		return BuyPistol
	case teamEquip < ecoBelow:
		return BuyEco
	case teamEquip < fullFrom:
		return BuyForce
	}
	return BuyFull
}

// Builder is a collector.Sink that builds one demo's File.
type Builder struct {
	demo     string
	radarDir string
	hz       float64
	mapName  string
	tickRate float64
	radar    *payload.Radar
	rounds   []Round
	ins      []Instance
	seen     map[uint64]bool
}

var _ collector.Sink = (*Builder)(nil)

// NewBuilder starts one demo's rounds. radarDir is assets/radar: the floors
// of a two-floor map come from its overview, as the payload's do.
func NewBuilder(demo, radarDir string, hz float64) *Builder {
	if hz <= 0 {
		hz = DefaultHz
	}
	return &Builder{demo: demo, radarDir: radarDir, hz: hz, seen: map[uint64]bool{}}
}

func (b *Builder) SetMap(name string)       { b.mapName = name }
func (b *Builder) SetTickRate(rate float64) { b.tickRate = rate }
func (b *Builder) Close() error             { return nil }

func side(t common.Team) string {
	switch t {
	case common.TeamTerrorists:
		return "T"
	case common.TeamCounterTerrorists:
		return "CT"
	}
	return ""
}

func id(s uint64) string {
	if s == 0 {
		return ""
	}
	return strconv.FormatUint(s, 10)
}

// whole is a world coordinate to the unit: finer than the radar can show.
func whole(v float32) int { return int(math.Round(float64(v))) }

// tracks is a round's tick rows by player, each in tick order.
type tracks map[uint64][]collector.PlayerTick

func newTracks(ticks []collector.PlayerTick) tracks {
	t := make(tracks)
	for _, p := range ticks {
		t[p.SteamID] = append(t[p.SteamID], p)
	}
	for _, rows := range t {
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].Tick < rows[j].Tick })
	}
	return t
}

// at is the player's last row at or before tick.
func (t tracks) at(who uint64, tick int32) (collector.PlayerTick, bool) {
	rows := t[who]
	i := sort.Search(len(rows), func(i int) bool { return rows[i].Tick > tick }) - 1
	if i < 0 {
		return collector.PlayerTick{}, false
	}
	return rows[i], true
}

func (b *Builder) seconds(tick, freezeEnd int32) float64 {
	return math.Round(float64(tick-freezeEnd)/b.tickRate*10) / 10
}

func (b *Builder) level(z float32) int { return b.radar.Level(float64(z)) }

func (b *Builder) Round(r *collector.Round) error {
	if b.tickRate <= 0 {
		return errors.New("rounds: no tick rate before the first round")
	}
	if b.radar == nil {
		if b.mapName == "" {
			return errors.New("rounds: no map name before the first round")
		}
		radar, err := payload.LoadRadar(b.radarDir, b.mapName)
		if err != nil {
			return err
		}
		b.radar = radar
	}
	m := r.Meta
	tr := newTracks(r.Ticks)

	round := Round{N: m.Number, Winner: side(m.Winner), FreezeEnd: m.FreezeEndTick}
	for _, s := range r.Bomb {
		if s.State == collector.BombPlanted {
			round.Plant = &Plant{T: b.seconds(s.Tick, m.FreezeEndTick), Site: s.Site}
			break
		}
	}
	b.rounds = append(b.rounds, round)

	var tEquip, ctEquip int32
	for _, p := range m.Players {
		switch side(p.Team) {
		case "T":
			tEquip += p.EquipValueAtFreezeEnd
		case "CT":
			ctEquip += p.EquipValueAtFreezeEnd
		}
	}

	deaths := deathOrder(r.Kills)
	opening := openingIndex(r.Kills, deaths)
	for _, p := range m.Players {
		s := side(p.Team)
		if s != "T" && s != "CT" {
			continue // a spectator or a coach
		}
		team, enemy := tEquip, ctEquip
		if s == "CT" {
			team, enemy = enemy, team
		}
		in := Instance{
			Round: m.Number, ID: id(p.SteamID), Side: s, Won: round.Winner == s,
			Buy: BuyType(m.Number, team), Vs: BuyType(m.Number, enemy), Equip: p.EquipValueAtFreezeEnd,
			Kills: []Kill{},
		}
		if t, ok := tr.at(p.SteamID, m.FreezeEndTick); ok {
			in.Spawn = &[2]int{whole(t.X), whole(t.Y)}
		}
		for _, i := range deaths {
			k := r.Kills[i]
			if k.KillerSteamID == p.SteamID && enemyKill(k) {
				kill := Kill{
					T: b.seconds(k.Tick, m.FreezeEndTick), Victim: id(k.VictimSteamID),
					Weapon: k.Weapon, Headshot: k.Headshot,
				}
				kp, kok := tr.at(k.KillerSteamID, k.Tick)
				vp, vok := tr.at(k.VictimSteamID, k.Tick)
				if kok && vok {
					kill.Pos = true
					kill.X, kill.Y, kill.L = whole(kp.X), whole(kp.Y), b.level(kp.Z)
					kill.VX, kill.VY, kill.VL = whole(vp.X), whole(vp.Y), b.level(vp.Z)
				}
				in.Kills = append(in.Kills, kill)
				in.OpeningKill = in.OpeningKill || i == opening
			}
			if k.VictimSteamID == p.SteamID {
				d := &Death{T: b.seconds(k.Tick, m.FreezeEndTick), Weapon: k.Weapon}
				if k.KillerSteamID != p.SteamID {
					d.By = id(k.KillerSteamID)
				}
				if vp, ok := tr.at(p.SteamID, k.Tick); ok {
					d.Pos, d.X, d.Y, d.L = true, whole(vp.X), whole(vp.Y), b.level(vp.Z)
				}
				in.Death = d
				in.OpeningDeath = i == opening
			}
		}
		// Survival comes from the death rows, not the round's survivor flag,
		// so it always agrees with Death.
		in.Saved = in.Death == nil && !in.Won && round.Winner != ""
		b.route(&in, tr[p.SteamID], m.FreezeEndTick, m.EndTick)
		b.ins = append(b.ins, in)
		b.seen[p.SteamID] = true
	}
	return nil
}

// route samples a player's round every 1/Hz seconds from freeze end: their
// last row at or before each moment, until a row says they are dead. The
// collector keeps emitting a dead player's rows, frozen where they fell, so
// IsAlive is what ends it, not running out of rows.
func (b *Builder) route(in *Instance, rows []collector.PlayerTick, from, to int32) {
	in.X, in.Y = []int{}, []int{}
	step := b.tickRate / b.hz
	var lvl []byte
	for i := 0; ; i++ {
		tick := from + int32(math.Round(float64(i)*step))
		if tick > to {
			break
		}
		j := sort.Search(len(rows), func(j int) bool { return rows[j].Tick > tick }) - 1
		if j < 0 {
			in.From = i + 1 // not in the round yet
			continue
		}
		p := rows[j]
		if !p.IsAlive {
			break
		}
		in.X = append(in.X, whole(p.X))
		in.Y = append(in.Y, whole(p.Y))
		lvl = append(lvl, byte('0'+b.level(p.Z)))
	}
	if len(in.X) == 0 {
		in.From = 0
	}
	in.Lvl = string(lvl)
}

func enemyKill(k collector.Kill) bool {
	ks, vs := side(k.KillerTeam), side(k.VictimTeam)
	return k.KillerSteamID != 0 && k.KillerSteamID != k.VictimSteamID && ks != "" && vs != "" && ks != vs
}

// deathOrder is the indexes of the rows that are deaths, in tick order: not
// in freezetime (a disconnect there), and only each victim's first row (the
// parser repeats some at round end) - analytics' realDeaths.
func deathOrder(kills []collector.Kill) []int {
	idx := make([]int, 0, len(kills))
	for i, k := range kills {
		if k.Phase != collector.PhaseFreeze && k.VictimSteamID != 0 {
			idx = append(idx, i)
		}
	}
	sort.SliceStable(idx, func(a, b int) bool { return kills[idx[a]].Tick < kills[idx[b]].Tick })
	seen := map[uint64]bool{}
	n := 0
	for _, i := range idx {
		if v := kills[i].VictimSteamID; !seen[v] {
			seen[v] = true
			idx[n] = i
			n++
		}
	}
	return idx[:n]
}

// openingIndex is the index in kills of the round's opening kill, or -1: of
// the deaths in live play, the first that is an enemy kill - the rule
// analytics' Opening uses (report.go).
func openingIndex(kills []collector.Kill, deaths []int) int {
	for _, i := range deaths {
		if k := kills[i]; k.Phase == collector.PhaseLive && enemyKill(k) {
			return i
		}
	}
	return -1
}

// Finish is the File, with names for every player in it.
func (b *Builder) Finish(names map[uint64]string) (*File, error) {
	if b.radar == nil {
		return nil, errors.New("rounds: no rounds")
	}
	f := &File{
		Version: Version, Demo: b.demo, Map: b.mapName,
		Radar:    payload.RadarJSON{PosX: b.radar.PosX, PosY: b.radar.PosY, Scale: b.radar.Scale, Size: b.radar.Width},
		Sections: b.radar.Sections, TickRate: b.tickRate, Hz: b.hz,
		Players: []Player{}, Rounds: b.rounds, Instances: b.ins,
	}
	for s := range b.seen {
		f.Players = append(f.Players, Player{ID: id(s), Name: names[s]})
	}
	sort.Slice(f.Players, func(i, j int) bool { return f.Players[i].ID < f.Players[j].ID })
	sort.SliceStable(f.Instances, func(i, j int) bool {
		a, c := f.Instances[i], f.Instances[j]
		if a.Round != c.Round {
			return a.Round < c.Round
		}
		return a.ID < c.ID
	})
	return f, nil
}
