package moments

import (
	"slices"
	"testing"
)

func TestBuyType(t *testing.T) {
	for _, c := range []struct {
		round, equip int32
		want         string
	}{
		{1, 30000, BuyPistol}, {13, 4300, BuyPistol}, {2, 4400, BuyEco}, {14, 7499, BuyEco},
		{3, 7500, BuyForce}, {5, 19999, BuyForce}, {6, 20000, BuyFull}, {25, 30000, BuyFull},
	} {
		if got := BuyType(c.round, c.equip); got != c.want {
			t.Errorf("BuyType(%d, %d) = %s, want %s", c.round, c.equip, got, c.want)
		}
	}
}

// One round: me (T) opens with an AWP, takes a second with a Glock, and
// lives; a teammate dies, and a freezetime disconnect row is not a death.
func TestInstances(t *testing.T) {
	const me, mate, e1, e2 = 1, 2, 11, 12
	s := Set{
		Rounds: []Round{{Number: 4, Winner: "CT", TEquip: 26000, CTEquip: 6000}},
		RoundPlayers: []RoundPlayer{
			{Round: 4, SteamID: me, Side: "T", Equip: 6200, SpawnX: 10, SpawnY: 20, HasSpawn: true},
			{Round: 4, SteamID: mate, Side: "T"},
			{Round: 4, SteamID: e1, Side: "CT"},
		},
		Kills: []Kill{
			{Round: 4, Killer: me, Victim: e1, KillerSide: "T", VictimSide: "CT", Weapon: "AWP", Headshot: true, Opening: true, Death: true, Seconds: 9},
			{Round: 4, Killer: e2, Victim: mate, KillerSide: "CT", VictimSide: "T", Weapon: "M4A1", Death: true, Seconds: 20},
			{Round: 4, Killer: me, Victim: e2, KillerSide: "T", VictimSide: "CT", Weapon: "Glock-18", Death: true, Seconds: 30},
			{Round: 4, Killer: me, Victim: e2, KillerSide: "T", VictimSide: "CT", Weapon: "Glock-18"}, // not a death row
		},
	}
	ins := Instances(s, "d", "de_mirage")
	if len(ins) != 3 {
		t.Fatalf("got %d instances, want 3", len(ins))
	}
	in := ins[0]
	if in.Kills != 2 || in.Headshots != 1 || !in.OpeningKill || in.OpeningDeath || in.Died || !in.Saved ||
		in.TeamBuy != BuyFull || in.EnemyBuy != BuyEco || in.Won {
		t.Errorf("me = %+v", in)
	}
	want := []string{"T", "full", "vs eco", "lost", "opening kill", "2k", "awp kill", "pistol kill", "save"}
	if got := in.Tags(); !slices.Equal(got, want) {
		t.Errorf("tags = %v, want %v", got, want)
	}
	if m := ins[1]; !m.Died || m.KilledBy != e2 || m.DeathSeconds != 20 || m.Saved {
		t.Errorf("mate = %+v", m)
	}
	if e := ins[2]; !e.Died || !e.OpeningDeath || !e.Won || e.TeamBuy != BuyEco {
		t.Errorf("enemy = %+v", e)
	}
}

// Points are joined within the radius and numbered north to south, then
// west to east; the sides are numbered apart.
func TestNameSpawns(t *testing.T) {
	ins := []Instance{
		{Map: "m", Side: "T", SpawnX: 0, SpawnY: 0, HasSpawn: true},
		{Map: "m", Side: "T", SpawnX: 500, SpawnY: 1000, HasSpawn: true},
		{Map: "m", Side: "T", SpawnX: 2, SpawnY: 1, HasSpawn: true},
		{Map: "m", Side: "T", SpawnX: -300, SpawnY: 1010, HasSpawn: true},
		{Map: "m", Side: "CT", SpawnX: 0, SpawnY: 0, HasSpawn: true},
		{Map: "m", Side: "T"},
	}
	NameSpawns(ins)
	var got []string
	for _, in := range ins {
		got = append(got, in.Spawn)
	}
	if want := []string{"T3", "T2", "T3", "T1", "CT1", ""}; !slices.Equal(got, want) {
		t.Errorf("spawns = %v, want %v", got, want)
	}
}
