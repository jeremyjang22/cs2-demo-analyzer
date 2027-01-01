package rounds

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/common"

	"github.com/jeremyjang22/cs2-demo-analyzer/packages/collector"
)

const radarDir = "../../assets/radar"

const (
	tee   = common.TeamTerrorists
	ct    = common.TeamCounterTerrorists
	alice = 76561198000000001 // T
	bob   = 76561198000000002 // T
	carl  = 76561198000000003 // CT
	dave  = 76561198000000004 // CT
)

// row is a player's tick row: alive unless dead is set.
func row(who uint64, team common.Team, tick int32, x, y, z float32, dead bool) collector.PlayerTick {
	return collector.PlayerTick{Tick: tick, SteamID: who, Team: team, X: x, Y: y, Z: z, IsAlive: !dead}
}

// walk is a player's rows every tick from..to, moving one unit in x a tick,
// then dead (frozen where they fell) until end when diesAt is before it.
func walk(who uint64, team common.Team, from, diesAt, end int32, x0, y float32) []collector.PlayerTick {
	var out []collector.PlayerTick
	x := x0
	for t := from; t <= end; t++ {
		dead := t >= diesAt
		if !dead {
			x = x0 + float32(t-from)
		}
		out = append(out, row(who, team, t, x, y, 0, dead))
	}
	return out
}

func kill(tick int32, phase collector.Phase, killer uint64, kt common.Team, victim uint64, vt common.Team, weapon string, hs bool) collector.Kill {
	return collector.Kill{Tick: tick, Phase: phase, KillerSteamID: killer, KillerTeam: kt, VictimSteamID: victim, VictimTeam: vt, Weapon: weapon, Headshot: hs}
}

// game is one round on Mirage at 64 ticks a second, freeze end at tick 1000:
// Alice kills Carl at +2 s (the opening) and Dave at +3 s, Bob dies to the
// world at +1 s, which is a death but nobody's kill and so not the opening.
// The T side wins on an eco ($6,000) against a force ($11,400); Dave's repeat
// row at round end is not a second death.
func game(t *testing.T) *File {
	t.Helper()
	b := NewBuilder("testdemo", radarDir, 4)
	b.SetMap("de_mirage")
	b.SetTickRate(64)
	var ticks []collector.PlayerTick
	ticks = append(ticks, walk(alice, tee, 990, 9999, 1320, -1600, 200)...)
	ticks = append(ticks, walk(bob, tee, 990, 1064, 1320, -1700, 300)...)
	ticks = append(ticks, walk(carl, ct, 990, 1128, 1320, 400, -2000)...)
	ticks = append(ticks, walk(dave, ct, 990, 1192, 1320, 500, -2100)...)
	r := &collector.Round{
		Meta: collector.RoundMeta{
			Number: 2, FreezeEndTick: 1000, EndTick: 1320, Winner: tee,
			Players: []collector.PlayerRound{
				{SteamID: alice, Team: tee, EquipValueAtFreezeEnd: 5000},
				{SteamID: bob, Team: tee, EquipValueAtFreezeEnd: 1000},
				{SteamID: carl, Team: ct, EquipValueAtFreezeEnd: 5700},
				{SteamID: dave, Team: ct, EquipValueAtFreezeEnd: 5700},
				{SteamID: 99, Team: common.TeamSpectators},
			},
		},
		Ticks: ticks,
		Kills: []collector.Kill{
			kill(1064, collector.PhaseLive, 0, common.TeamUnassigned, bob, tee, "world", false),
			kill(1128, collector.PhaseLive, alice, tee, carl, ct, "AK-47", true),
			kill(1192, collector.PhaseLive, alice, tee, dave, ct, "AK-47", false),
			kill(1320, collector.PhaseLive, alice, tee, dave, ct, "AK-47", false),
		},
		Bomb: []collector.BombSample{{Tick: 1100, State: collector.BombPlanted, Site: "A"}},
	}
	if err := b.Round(r); err != nil {
		t.Fatal(err)
	}
	f, err := b.Finish(map[uint64]string{alice: "alice", bob: "bob", carl: "carl", dave: "dave"})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func instance(t *testing.T, f *File, who string) Instance {
	t.Helper()
	for _, in := range f.Instances {
		if in.ID == who {
			return in
		}
	}
	t.Fatalf("no instance for %s", who)
	return Instance{}
}

func TestInstancesLabelTheRound(t *testing.T) {
	f := game(t)
	if len(f.Instances) != 4 {
		t.Fatalf("instances: got %d, want 4 (the spectator is nobody's round)", len(f.Instances))
	}
	a := instance(t, f, id(alice))
	if a.Side != "T" || !a.Won || a.Buy != BuyEco || a.Vs != BuyForce || a.Equip != 5000 {
		t.Errorf("alice: %+v", a)
	}
	if len(a.Kills) != 2 || !a.OpeningKill || a.OpeningDeath || a.Death != nil || a.Saved {
		t.Errorf("alice: kills %d opening %v/%v death %v saved %v", len(a.Kills), a.OpeningKill, a.OpeningDeath, a.Death, a.Saved)
	}
	if k := a.Kills[0]; k.T != 2 || k.Victim != id(carl) || k.Weapon != "AK-47" || !k.Headshot || !k.Pos || k.X != -1462 || k.VX != 537 {
		t.Errorf("alice's first kill: %+v", k)
	}

	b := instance(t, f, id(bob))
	if b.Death == nil || b.Death.T != 1 || b.Death.By != "" || b.OpeningDeath {
		t.Errorf("bob died to the world, which is not the opening: %+v %+v", b, b.Death)
	}
	c := instance(t, f, id(carl))
	if !c.OpeningDeath || c.Death == nil || c.Death.By != id(alice) || c.Won {
		t.Errorf("carl: %+v", c)
	}
	d := instance(t, f, id(dave))
	if d.Death == nil || d.Death.T != 3 {
		t.Errorf("dave's death is his first row, not the repeat at round end: %+v", d.Death)
	}
	if f.Rounds[0].FreezeEnd != 1000 {
		t.Errorf("freeze end tick: %d", f.Rounds[0].FreezeEnd)
	}
	if f.Rounds[0].Plant == nil || f.Rounds[0].Plant.Site != "A" || f.Rounds[0].Plant.T != 1.6 {
		t.Errorf("plant: %+v", f.Rounds[0].Plant)
	}
	if len(f.Players) != 4 || f.Players[0].Name != "alice" {
		t.Errorf("players: %+v", f.Players)
	}
}

func TestRouteStopsAtDeath(t *testing.T) {
	f := game(t)
	a := instance(t, f, id(alice))
	// 320 ticks at 16 a sample: 0, 16, ... 320 is 21 points
	if len(a.X) != 21 || len(a.Lvl) != 21 || a.From != 0 {
		t.Fatalf("alice's route: %d points, lvl %q, from %d", len(a.X), a.Lvl, a.From)
	}
	if a.X[0] != -1590 || a.X[1] != -1574 || a.Y[0] != 200 {
		t.Errorf("alice's route starts %d,%d then %d", a.X[0], a.Y[0], a.X[1])
	}
	if sp := a.Spawn; sp == nil || sp[0] != -1590 || sp[1] != 200 {
		t.Errorf("alice's spawn: %v", sp)
	}
	b := instance(t, f, id(bob))
	// dead from tick 1064 = +64: samples at +0, +16, +32, +48 are alive
	if len(b.X) != 4 {
		t.Errorf("bob's route should end at his last living sample: %d points", len(b.X))
	}
}

func TestRouteOfALateJoiner(t *testing.T) {
	b := NewBuilder("late", radarDir, 4)
	b.SetMap("de_mirage")
	b.SetTickRate(64)
	r := &collector.Round{
		Meta: collector.RoundMeta{Number: 1, FreezeEndTick: 0, EndTick: 64, Players: []collector.PlayerRound{{SteamID: alice, Team: tee}}},
		// no row until tick 40: samples 0, 16 and 32 are before it
		Ticks: walk(alice, tee, 40, 999, 64, 0, 0),
	}
	if err := b.Round(r); err != nil {
		t.Fatal(err)
	}
	f, _ := b.Finish(nil)
	in := f.Instances[0]
	if in.From != 3 || len(in.X) != 2 || in.Spawn != nil {
		t.Errorf("late joiner: from %d, %d points, spawn %v", in.From, len(in.X), in.Spawn)
	}
	if in.Buy != BuyPistol {
		t.Errorf("round 1 is a pistol round: %s", in.Buy)
	}
}

func TestRouteFloors(t *testing.T) {
	b := NewBuilder("nuke", radarDir, 4)
	b.SetMap("de_nuke")
	b.SetTickRate(64)
	r := &collector.Round{
		Meta: collector.RoundMeta{Number: 3, FreezeEndTick: 0, EndTick: 16, Players: []collector.PlayerRound{{SteamID: alice, Team: tee}}},
		Ticks: []collector.PlayerTick{
			row(alice, tee, 0, 0, 0, 0, false),
			row(alice, tee, 16, 0, 0, -700, false), // the lower floor on Nuke
		},
	}
	if err := b.Round(r); err != nil {
		t.Fatal(err)
	}
	f, _ := b.Finish(nil)
	if !reflect.DeepEqual(f.Sections, []string{"default", "lower"}) || f.Instances[0].Lvl != "01" {
		t.Errorf("sections %v, lvl %q", f.Sections, f.Instances[0].Lvl)
	}
}

func TestBuyType(t *testing.T) {
	for _, c := range []struct {
		round, equip int32
		want         string
	}{
		{1, 30000, BuyPistol}, {13, 30000, BuyPistol}, {25, 4000, BuyEco},
		{2, 7499, BuyEco}, {2, 7500, BuyForce}, {2, 19999, BuyForce}, {2, 20000, BuyFull},
	} {
		if got := BuyType(c.round, c.equip); got != c.want {
			t.Errorf("BuyType(%d, %d) = %s, want %s", c.round, c.equip, got, c.want)
		}
	}
}

// The web app reads these names (web/src/rounds.ts): renaming one is a
// format change.
func TestJSONNames(t *testing.T) {
	raw, err := json.Marshal(game(t))
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"version", "demo", "map", "radar", "sections", "tick_rate", "hz", "players", "rounds", "instances"} {
		if _, ok := top[k]; !ok {
			t.Errorf("rounds.json has no %q", k)
		}
	}
	var ins []map[string]json.RawMessage
	if err := json.Unmarshal(top["instances"], &ins); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"r", "id", "side", "won", "buy", "vs", "equip", "spawn", "kills", "openingKill", "openingDeath", "death", "saved", "x", "y", "lvl"} {
		if _, ok := ins[0][k]; !ok {
			t.Errorf("an instance has no %q", k)
		}
	}
}
