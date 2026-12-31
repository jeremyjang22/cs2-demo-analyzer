// Package moments builds the cross-demo index described in docs/moments.md:
// rounds, who played which side, kills (with the opening flagged), throws
// joined to their effects, and the routes to each opening duel.
//
// PROOF OF CONCEPT (2026-12-22). It is a collector.Sink, as the payload
// builder is, so it runs from a .dem or a CSV folder in the same single
// parse. What it measures and what it infers is marked on each field.
package moments

import (
	"math"
	"sort"

	"github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/common"

	"github.com/jeremyjang22/cs2-demo-analyzer/packages/collector"
)

// Round is one row of rounds.
type Round struct {
	Number        int32
	FreezeEndTick int32
	EndTick       int32
	Winner        string // T or CT; "" for a draw or unknown
	Reason        int
	TEquip        int32 // team equipment value at freeze end, summed from the roster
	CTEquip       int32
	PlantTick     int32 // 0 when the bomb was not planted
	PlantSite     string
	PlantX        float32
	PlantY        float32
}

// RoundPlayer is one row of round_players: a player's side in one round.
type RoundPlayer struct {
	Round    int32
	SteamID  uint64
	Side     string
	Equip    int32
	Survived bool
	// Spawn is where the player stood at freeze end. Nobody can move in
	// freezetime, so it is the spawn point CS2 put them on. HasSpawn is false
	// when they had no tick row then.
	SpawnX, SpawnY, SpawnZ float32
	HasSpawn               bool
}

// Kill is one row of kills.
type Kill struct {
	Round      int32
	Tick       int32
	Seconds    float32 // from freeze end
	Killer     uint64
	Victim     uint64
	Assister   uint64
	KillerSide string
	VictimSide string
	Weapon     string
	Headshot   bool
	Smoke      bool // through smoke
	// Positions come from the tick rows at the kill tick: the kill event
	// carries none. HasPos is false when a player had no tick row then.
	KillerX, KillerY, KillerZ float32
	VictimX, VictimY, VictimZ float32
	HasPos                    bool
	// Opening: the round's first enemy kill in live play, by the same rule
	// as analytics' Opening (checked against it by the proof-of-concept).
	Opening bool
	// Death: this row is the victim's death, as analytics' realDeaths has
	// it - outside freezetime, the first row per victim. The rest are
	// disconnects in freezetime and the parser's repeat at round end.
	Death bool
}

// Throw is one row of throws: a grenade from the hand to its effect.
type Throw struct {
	Round       int32
	Thrower     uint64
	Side        string
	Kind        string
	ReleaseTick int32   // MEASURED: the trajectory's first point
	Seconds     float32 // from freeze end, at release
	// MEASURED, from the thrower's tick row at the release tick.
	StandX, StandY, StandZ float32
	Yaw, Pitch             float32
	Speed                  float32
	Airborne, Ducking      bool
	// INFERRED: see Technique and Click.
	Technique string // stand, walk, run, jump; "+crouch" appended when ducking
	Click     string // left, right, both, or "" when no attack button was seen
	// MEASURED: where the flight ended.
	LandX, LandY, LandZ float32
	// The effect it became, matched after the fact (thrower, kind, nearest
	// landing) because utility rows do not yet carry the projectile id.
	// Matched is false for a throw with no effect found.
	Matched                   bool
	EffectTick                int32
	EffectX, EffectY, EffectZ float32
	Radius                    float32
}

// Path is one row of duel_paths: a route from freeze end to the opening kill.
type Path struct {
	Round    int32
	SteamID  uint64
	Role     string // killer or victim
	FromTick int32
	ToTick   int32
	Points   [][2]float32 // x, y at 4 Hz, rounded to whole units
}

// Set is everything one demo contributes.
type Set struct {
	Rounds       []Round
	RoundPlayers []RoundPlayer
	Kills        []Kill
	Throws       []Throw
	Paths        []Path
}

// Builder is a collector.Sink that fills a Set.
type Builder struct {
	TickRate float64
	Set      Set
}

var _ collector.Sink = (*Builder)(nil)

func (b *Builder) Close() error { return nil }

func side(t common.Team) string {
	switch t {
	case common.TeamTerrorists:
		return "T"
	case common.TeamCounterTerrorists:
		return "CT"
	}
	return ""
}

// tracks indexes a round's tick rows by player, each in tick order.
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
func (t tracks) at(id uint64, tick int32) (collector.PlayerTick, int, bool) {
	rows := t[id]
	i := sort.Search(len(rows), func(i int) bool { return rows[i].Tick > tick }) - 1
	if i < 0 {
		return collector.PlayerTick{}, -1, false
	}
	return rows[i], i, true
}

func (b *Builder) seconds(tick, freezeEnd int32) float32 {
	if b.TickRate <= 0 {
		return 0
	}
	return float32(float64(tick-freezeEnd) / b.TickRate)
}

func (b *Builder) Round(r *collector.Round) error {
	m := r.Meta
	tr := newTracks(r.Ticks)

	row := Round{
		Number: m.Number, FreezeEndTick: m.FreezeEndTick, EndTick: m.EndTick,
		Winner: side(m.Winner), Reason: int(m.Reason),
	}
	for _, p := range m.Players {
		s := side(p.Team)
		switch s {
		case "T":
			row.TEquip += p.EquipValueAtFreezeEnd
		case "CT":
			row.CTEquip += p.EquipValueAtFreezeEnd
		}
		rp := RoundPlayer{
			Round: m.Number, SteamID: p.SteamID, Side: s,
			Equip: p.EquipValueAtFreezeEnd, Survived: p.Survived,
		}
		if t, _, ok := tr.at(p.SteamID, m.FreezeEndTick); ok {
			rp.SpawnX, rp.SpawnY, rp.SpawnZ, rp.HasSpawn = t.X, t.Y, t.Z, true
		}
		b.Set.RoundPlayers = append(b.Set.RoundPlayers, rp)
	}
	for _, s := range r.Bomb {
		if s.State == collector.BombPlanted && row.PlantTick == 0 {
			row.PlantTick, row.PlantSite, row.PlantX, row.PlantY = s.Tick, s.Site, s.X, s.Y
		}
	}
	b.Set.Rounds = append(b.Set.Rounds, row)

	b.kills(r, tr)
	b.throws(r, tr)
	return nil
}

func (b *Builder) kills(r *collector.Round, tr tracks) {
	m := r.Meta
	opening := openingIndex(r.Kills)
	deaths := deathRows(r.Kills)
	for i, k := range r.Kills {
		row := Kill{
			Round: m.Number, Tick: k.Tick, Seconds: b.seconds(k.Tick, m.FreezeEndTick),
			Killer: k.KillerSteamID, Victim: k.VictimSteamID, Assister: k.AssisterSteamID,
			KillerSide: side(k.KillerTeam), VictimSide: side(k.VictimTeam),
			Weapon: k.Weapon, Headshot: k.Headshot, Smoke: k.ThroughSmoke,
			Opening: i == opening, Death: deaths[i],
		}
		kp, _, kok := tr.at(k.KillerSteamID, k.Tick)
		vp, _, vok := tr.at(k.VictimSteamID, k.Tick)
		if kok && vok {
			row.HasPos = true
			row.KillerX, row.KillerY, row.KillerZ = kp.X, kp.Y, kp.Z
			row.VictimX, row.VictimY, row.VictimZ = vp.X, vp.Y, vp.Z
		}
		b.Set.Kills = append(b.Set.Kills, row)

		if row.Opening {
			step := int32(math.Max(1, math.Round(b.TickRate/4)))
			for _, who := range []struct {
				id   uint64
				role string
			}{{k.KillerSteamID, "killer"}, {k.VictimSteamID, "victim"}} {
				p := Path{Round: m.Number, SteamID: who.id, Role: who.role, FromTick: m.FreezeEndTick, ToTick: k.Tick}
				next := m.FreezeEndTick
				for _, t := range tr[who.id] {
					if t.Tick < next || t.Tick > k.Tick {
						continue
					}
					p.Points = append(p.Points, [2]float32{float32(math.Round(float64(t.X))), float32(math.Round(float64(t.Y)))})
					next = t.Tick + step
				}
				b.Set.Paths = append(b.Set.Paths, p)
			}
		}
	}
}

// openingIndex is the index in kills of the round's opening kill, or -1.
// The same rule as analytics (report.go): deaths outside freezetime with a
// victim, in tick order, each victim's first death only; of those in live
// play, the first whose killer is a real player on the other side.
// deathOrder is the indexes of the rows that are deaths, in tick order: not
// in freezetime, and only the first row per victim.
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

func deathRows(kills []collector.Kill) map[int]bool {
	out := map[int]bool{}
	for _, i := range deathOrder(kills) {
		out[i] = true
	}
	return out
}

func openingIndex(kills []collector.Kill) int {
	for _, i := range deathOrder(kills) {
		k := kills[i]
		if k.Phase != collector.PhaseLive {
			continue
		}
		ks, vs := side(k.KillerTeam), side(k.VictimTeam)
		if k.KillerSteamID != 0 && ks != "" && vs != "" && ks != vs {
			return i
		}
	}
	return -1
}

// effectKind is the utility.csv kind a thrown grenade becomes.
func effectKind(k string) string { return k } // the vocabularies are shared

func (b *Builder) throws(r *collector.Round, tr tracks) {
	m := r.Meta
	type flight struct{ first, last collector.TrajectoryPoint }
	flights := map[int32]*flight{}
	var order []int32
	for _, p := range r.Trajectories {
		f := flights[p.ProjectileID]
		if f == nil {
			f = &flight{first: p, last: p}
			flights[p.ProjectileID] = f
			order = append(order, p.ProjectileID)
		}
		if p.Seq < f.first.Seq {
			f.first = p
		}
		if p.Seq > f.last.Seq {
			f.last = p
		}
	}
	used := make([]bool, len(r.Utility))
	for _, id := range order {
		f := flights[id]
		t := Throw{
			Round: m.Number, Thrower: f.first.ThrowerSteamID, Side: side(f.first.ThrowerTeam),
			Kind: f.first.Kind, ReleaseTick: f.first.Tick,
			Seconds: b.seconds(f.first.Tick, m.FreezeEndTick),
			LandX:   f.last.X, LandY: f.last.Y, LandZ: f.last.Z,
		}
		if p, i, ok := tr.at(t.Thrower, t.ReleaseTick); ok {
			t.StandX, t.StandY, t.StandZ = p.X, p.Y, p.Z
			t.Yaw, t.Pitch, t.Speed = p.Yaw, p.Pitch, p.Speed
			t.Airborne, t.Ducking = p.IsAirborne, p.IsDucking
			t.Technique = technique(p)
			t.Click = click(tr[t.Thrower], i, b.TickRate)
		}
		// Fallback join: same thrower and kind, effect starting at or after
		// release, nearest to where the flight ended.
		best, bestD := -1, math.MaxFloat64
		for j, u := range r.Utility {
			if used[j] || u.ThrowerSteamID != t.Thrower || u.Kind != effectKind(t.Kind) || u.StartTick < t.ReleaseTick {
				continue
			}
			d := math.Hypot(float64(u.X-t.LandX), float64(u.Y-t.LandY))
			if d < bestD {
				best, bestD = j, d
			}
		}
		if best >= 0 && bestD < 300 {
			u := r.Utility[best]
			used[best] = true
			t.Matched = true
			t.EffectTick, t.EffectX, t.EffectY, t.EffectZ, t.Radius = u.StartTick, u.X, u.Y, u.Z, u.Radius
		}
		b.Set.Throws = append(b.Set.Throws, t)
	}
}

// technique is INFERRED from the release tick's row. Thresholds are guesses
// to check against throws whose technique is known: 250 is a knife-out run,
// so anything over 200 is running; walking a grenade out is ~130.
func technique(p collector.PlayerTick) string {
	var s string
	switch {
	case p.IsAirborne:
		s = "jump"
	case p.Speed > 200:
		s = "run"
	case p.Speed > 15:
		s = "walk"
	default:
		s = "stand"
	}
	if p.IsDucking {
		s += "+crouch"
	}
	return s
}

// click is INFERRED: a grenade leaves the hand when the attack button is let
// go, so the throw is read from the last half-second before release - which
// attack buttons were held on the last row that held any. The buttons are one
// row behind their tick (collector/tick.go), which a half-second window
// absorbs. On a FACEIT demo they come from the user commands (HeldButtons);
// a CSV folder parsed before schema 1.7 has none, and click is "" there.
func click(rows []collector.PlayerTick, release int, tickRate float64) string {
	if release < 0 {
		return ""
	}
	window := int(tickRate / 2)
	for i := release; i >= 0 && i >= release-window; i-- {
		btn := common.ButtonBitMask(rows[i].HeldButtons())
		l, r := btn&common.ButtonAttack != 0, btn&common.ButtonAttack2 != 0
		switch {
		case l && r:
			return "both"
		case l:
			return "left"
		case r:
			return "right"
		}
	}
	return ""
}
