package moments

import (
	"cmp"
	"fmt"
	"math"
	"slices"
)

// Instance is a round instance: one player's round in one demo, with the
// labels that make rounds findable across many demos. Everything here is
// derived from the Set; nothing is stored that the rows do not already say.
type Instance struct {
	Demo    string
	Map     string
	Round   int32
	SteamID uint64
	Side    string // T or CT
	Won     bool

	// TeamBuy and EnemyBuy are BuyType of each side's equipment at freeze
	// end: what the player had to work with, and what they were up against.
	TeamBuy  string
	EnemyBuy string
	Equip    int32 // the player's own equipment value at freeze end

	SpawnX, SpawnY float32
	HasSpawn       bool
	// Spawn names the spawn point, "T3" or "CT1". It is empty until
	// NameSpawns has seen every instance of the map.
	Spawn string

	Kills     int
	Headshots int
	Weapons   []string // weapon of each kill, in kill order
	// OpeningKill and OpeningDeath: the player made, or was, the round's
	// first enemy kill.
	OpeningKill  bool
	OpeningDeath bool

	Died         bool
	DeathSeconds float32 // from freeze end; 0 unless Died
	KilledBy     uint64  // 0 for world damage, a suicide, or not dying
	DeathWeapon  string
	Survived     bool
	// Saved: alive at the end of a round the team lost - kept the weapons
	// instead of dying for a round already gone (or failed to retake).
	Saved bool
}

// Round types, from a team's equipment value at freeze end.
const (
	BuyPistol = "pistol"
	BuyEco    = "eco"
	BuyForce  = "force"
	BuyFull   = "full"
)

// Team equipment thresholds. Inferred, not measured: chosen from the
// distribution of team equipment at freeze end in the first eight parsed
// demos, where pistol rounds sat at $4,200-4,500 (each player's $800 plus
// the default pistol), full buys bunched at $20,000-32,000, and the rounds
// between were thinly spread. A team under $7,500 has at most a pistol
// and armour each.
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

// WeaponClass groups a weapon name as the kills table spells it.
func WeaponClass(w string) string {
	switch w {
	case "AK-47", "M4A1", "M4A4", "Galil AR", "FAMAS", "AUG", "SG 553":
		return "rifle"
	case "AWP":
		return "awp"
	case "SSG 08", "SCAR-20", "G3SG1":
		return "sniper"
	case "Glock-18", "USP-S", "P2000", "P250", "Desert Eagle", "Five-SeveN", "Tec-9", "CZ75 Auto",
		"Dual Berettas", "R8 Revolver":
		return "pistol"
	case "MAC-10", "MP9", "MP7", "MP5-SD", "UMP-45", "P90", "PP-Bizon":
		return "smg"
	case "Nova", "XM1014", "MAG-7", "Sawed-Off", "M249", "Negev":
		return "heavy"
	case "HE Grenade", "Molotov", "Incendiary Grenade", "Flashbang", "Smoke Grenade", "Decoy Grenade":
		return "grenade"
	case "Knife", "Zeus x27":
		return "melee"
	}
	return "other"
}

// Instances lists every player's round instances in one demo's Set.
func Instances(s Set, demo, mapName string) []Instance {
	rounds := make(map[int32]Round, len(s.Rounds))
	for _, r := range s.Rounds {
		rounds[r.Number] = r
	}
	kills := make(map[int32][]Kill)
	for _, k := range s.Kills {
		if k.Death {
			kills[k.Round] = append(kills[k.Round], k)
		}
	}
	out := make([]Instance, 0, len(s.RoundPlayers))
	for _, rp := range s.RoundPlayers {
		r, ok := rounds[rp.Round]
		if !ok || (rp.Side != "T" && rp.Side != "CT") {
			continue
		}
		team, enemy := r.TEquip, r.CTEquip
		if rp.Side == "CT" {
			team, enemy = enemy, team
		}
		in := Instance{
			Demo: demo, Map: mapName, Round: rp.Round, SteamID: rp.SteamID, Side: rp.Side,
			Won:     r.Winner == rp.Side,
			TeamBuy: BuyType(rp.Round, team), EnemyBuy: BuyType(rp.Round, enemy), Equip: rp.Equip,
			SpawnX: rp.SpawnX, SpawnY: rp.SpawnY, HasSpawn: rp.HasSpawn,
			Weapons: []string{},
		}
		for _, k := range kills[rp.Round] {
			enemyKill := k.Killer != 0 && k.KillerSide != "" && k.VictimSide != "" && k.KillerSide != k.VictimSide
			if k.Killer == rp.SteamID && enemyKill {
				in.Kills++
				in.Weapons = append(in.Weapons, k.Weapon)
				if k.Headshot {
					in.Headshots++
				}
				in.OpeningKill = in.OpeningKill || k.Opening
			}
			if k.Victim == rp.SteamID {
				in.Died, in.DeathSeconds, in.DeathWeapon = true, k.Seconds, k.Weapon
				if k.Killer != rp.SteamID {
					in.KilledBy = k.Killer
				}
				in.OpeningDeath = k.Opening
			}
		}
		// Survived comes from the death rows, not the round's survivor flag:
		// it must agree with Died, and a death in post-round is still one.
		in.Survived = !in.Died
		in.Saved = in.Survived && !in.Won && r.Winner != ""
		out = append(out, in)
	}
	return out
}

// spawnRadius joins spawn positions into one spawn point. Spawn points on a
// map sit hundreds of units apart, while one point's recorded position varies
// by a unit or two between rounds.
const spawnRadius = 48

// NameSpawns names each instance's spawn point, per map and side, from every
// instance given: the points are found by joining positions within
// spawnRadius, then numbered in reading order on the radar - north to south,
// then west to east - so the same point gets the same name in every demo of
// the same map version. Instances without a spawn are left unnamed.
func NameSpawns(ins []Instance) {
	type point struct{ x, y float64 }
	type group struct {
		mapName, side string
		points        []point // running centres
		members       [][]int
	}
	groups := map[[2]string]*group{}
	for i := range ins {
		in := &ins[i]
		if !in.HasSpawn {
			continue
		}
		key := [2]string{in.Map, in.Side}
		g := groups[key]
		if g == nil {
			g = &group{mapName: in.Map, side: in.Side}
			groups[key] = g
		}
		x, y := float64(in.SpawnX), float64(in.SpawnY)
		found := -1
		for j, p := range g.points {
			if math.Hypot(p.x-x, p.y-y) <= spawnRadius {
				found = j
				break
			}
		}
		if found < 0 {
			g.points = append(g.points, point{x, y})
			g.members = append(g.members, nil)
			found = len(g.points) - 1
		}
		g.members[found] = append(g.members[found], i)
	}
	for _, g := range groups {
		order := make([]int, len(g.points))
		for i := range order {
			order[i] = i
		}
		// Radar north is +y; quantise so two points level with each other
		// read left to right instead of by a unit's difference.
		slices.SortFunc(order, func(a, b int) int {
			pa, pb := g.points[a], g.points[b]
			return cmp.Or(cmp.Compare(math.Round(pb.y/64), math.Round(pa.y/64)), cmp.Compare(pa.x, pb.x))
		})
		for n, j := range order {
			for _, i := range g.members[j] {
				ins[i].Spawn = fmt.Sprintf("%s%d", g.side, n+1)
			}
		}
	}
}

// Tags is the instance's labels as words, for filtering and for display.
func (in Instance) Tags() []string {
	t := []string{in.Side, in.TeamBuy, "vs " + in.EnemyBuy}
	if in.Won {
		t = append(t, "won")
	} else {
		t = append(t, "lost")
	}
	if in.OpeningKill {
		t = append(t, "opening kill")
	}
	if in.OpeningDeath {
		t = append(t, "opening death")
	}
	switch {
	case in.Kills == 5:
		t = append(t, "ace")
	case in.Kills >= 2:
		t = append(t, fmt.Sprintf("%dk", in.Kills))
	}
	seen := map[string]bool{}
	for _, w := range in.Weapons {
		if c := WeaponClass(w); !seen[c] {
			seen[c] = true
			t = append(t, c+" kill")
		}
	}
	if in.Saved {
		t = append(t, "save")
	} else if in.Survived {
		t = append(t, "survived")
	}
	return t
}
