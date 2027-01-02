// Package keys builds keys.json: the keys each player held in each round -
// W, A, S, D, walk, crouch, jump and both mouse buttons - as spans of time,
// for the POV view's keys overlay.
//
// Where the demo recorded them they are the real keys: the user commands
// (collector.UserCmd) on a FACEIT demo, the pawn's button mask on a
// client-recorded one. Where it did not - a CSV folder parsed from a FACEIT
// demo before schema 1.7 - they are inferred from movement, and the file says
// so per player-round. An inference must never look like a measurement
// (CLAUDE.md), so the page labels every round's keys with their source.
//
// It is a file of its own, not part of rounds.json, because the Rounds tab
// loads every game's rounds.json at once and needs no keys to draw the map:
// keys.json is loaded only when a round is played.
package keys

import (
	"math"
	"sort"
	"strconv"

	"github.com/jeremyjang22/cs2-demo-analyzer/packages/collector"
	"github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/common"
)

// Version is keys.json's format. The page refuses a newer one.
const Version = 1

// Where a player-round's keys came from.
const (
	Recorded = "recorded" // the demo's own record of the keys
	Inferred = "inferred" // worked out from movement and state; see infer
)

// File is keys.json.
type File struct {
	Version  int        `json:"version"`
	Demo     string     `json:"demo"`
	TickRate float64    `json:"tick_rate"`
	Keys     []Instance `json:"keys"`
}

// Instance is one player's keys in one round. Each key's spans are
// [down, up] in seconds from the round's freeze end (negative in freeze
// time), alive only. A key never held is left out.
type Instance struct {
	Round  int32                   `json:"r"`
	ID     string                  `json:"id"`
	Source string                  `json:"source"`
	Spans  map[string][][2]float64 `json:"spans"`
}

// The keys, as bits of one tick's state.
const (
	keyW = 1 << iota
	keyA
	keyS
	keyD
	keyCrouch
	keyWalk
	keyJump
	keyLeft
	keyRight
	// keyAir marks an inferred tick where W/A/S/D could not be worked out: in
	// the air a player barely changes their own velocity, so the movement
	// says nothing about the keys.
	keyAir
)

// Names are the keys' names in the file, in the order the page draws them.
var names = []struct {
	bit  uint16
	name string
}{
	{keyW, "w"}, {keyA, "a"}, {keyS, "s"}, {keyD, "d"}, {keyWalk, "walk"}, {keyCrouch, "crouch"},
	{keyJump, "jump"}, {keyLeft, "left"}, {keyRight, "right"}, {keyAir, "air"},
}

// Builder is a collector.Sink that keeps each round's keys and lets the
// ticks go.
type Builder struct {
	demo     string
	tickRate float64
	keys     []Instance
}

var _ collector.Sink = (*Builder)(nil)

func NewBuilder(demo string) *Builder { return &Builder{demo: demo} }

func (b *Builder) SetTickRate(rate float64) { b.tickRate = rate }
func (b *Builder) Close() error             { return nil }

func (b *Builder) Round(r *collector.Round) error {
	rate := b.tickRate
	if !(rate > 0) {
		rate = 64
	}
	rows := map[uint64][]collector.PlayerTick{}
	for _, t := range r.Ticks {
		// A dead player's rows keep flowing, frozen, and a dead client still
		// sends commands: neither is the player's keys.
		if t.IsAlive && t.SteamID != 0 {
			rows[t.SteamID] = append(rows[t.SteamID], t)
		}
	}
	shots := map[uint64][]int32{}
	for _, s := range r.Shots {
		shots[s.SteamID] = append(shots[s.SteamID], s.Tick)
	}
	ids := make([]uint64, 0, len(rows))
	for id := range rows {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		pr := rows[id]
		sort.Slice(pr, func(i, j int) bool { return pr[i].Tick < pr[j].Tick })
		m, src := masks(pr, shots[id], rate)
		spans := Spans(m, pr[0].Tick, pr[len(pr)-1].Tick, r.Meta.FreezeEndTick, rate)
		if len(spans) == 0 {
			continue
		}
		b.keys = append(b.keys, Instance{Round: r.Meta.Number, ID: strconv.FormatUint(id, 10), Source: src, Spans: spans})
	}
	return nil
}

// Finish is keys.json.
func (b *Builder) Finish() *File {
	rate := b.tickRate
	if !(rate > 0) {
		rate = 64
	}
	keys := b.keys
	if keys == nil {
		keys = []Instance{}
	}
	return &File{Version: Version, Demo: b.demo, TickRate: rate, Keys: keys}
}

// recorded reports whether a player-round's rows carry the real keys: a
// user command was decoded for them, or the pawn's mask ever showed a key.
// A demo with neither is a FACEIT demo parsed before schema 1.7.
func recorded(rows []collector.PlayerTick) bool {
	for _, r := range rows {
		if r.CmdValid || r.Buttons != 0 {
			return true
		}
	}
	return false
}

// masks is each tick's keys for one player's alive rows, sorted by tick,
// and where they came from.
func masks(rows []collector.PlayerTick, shots []int32, rate float64) (map[int32]uint16, string) {
	m := make(map[int32]uint16, len(rows))
	if recorded(rows) {
		// A row's mask is the command before it (collector.PlayerTick.
		// HeldButtons), so a tick's keys are the next row's, as clip-overlay
		// reads them.
		for i := range rows {
			b := rows[i].HeldButtons()
			if i+1 < len(rows) && rows[i+1].Tick == rows[i].Tick+1 {
				b = rows[i+1].HeldButtons()
			}
			m[rows[i].Tick] = buttonKeys(common.ButtonBitMask(b))
		}
		return m, Recorded
	}
	infer(m, rows, shots, rate)
	return m, Inferred
}

// The CS2 ground movement the inference undoes: each tick friction takes
// speed*friction*dt off (speed counted as at least stopSpeed), then the keys
// held accelerate the player towards where they point.
const (
	friction  = 5.2 // sv_friction
	stopSpeed = 80  // sv_stopspeed
	// keyAccel is how much velocity (units/second gained in one tick) the
	// player must have added beyond friction for a key to count as held.
	// Chosen on nukepug, a demo that recorded real buttons: 4 gave W/A/S/D
	// exactly right on 93.8% of ground ticks (92.4% on a Mirage demo); 2, 3
	// and 6 did worse.
	keyAccel = 4
	// inferLag is how many ticks the movement trails the key press: the
	// inferred keys matched the real ones best two ticks earlier.
	inferLag = 2
)

// infer works the keys out of a player's movement and state: W/A/S/D from
// the velocity added beyond friction, turned into their view; crouch, walk
// and scope from the state those keys produce; jump from leaving the ground
// going up; left mouse from a shot.
func infer(m map[int32]uint16, rows []collector.PlayerTick, shots []int32, rate float64) {
	dt := 1 / rate
	for i, r := range rows {
		var k uint16
		if r.IsDucking {
			k |= keyCrouch
		}
		if r.IsWalking {
			k |= keyWalk
		}
		if r.IsScoped {
			k |= keyRight
		}
		if r.IsAirborne {
			k |= keyAir
			if i > 0 && !rows[i-1].IsAirborne && r.VelZ > 0 {
				k |= keyJump
			}
		}
		m[r.Tick] |= k
		if i == 0 || r.IsAirborne || !r.VelValid || rows[i-1].Tick != r.Tick-1 {
			continue
		}
		p := rows[i-1]
		m[r.Tick-inferLag] |= moveKeys(float64(p.VelX), float64(p.VelY), float64(r.VelX), float64(r.VelY), float64(r.Yaw), dt)
	}
	for _, t := range shots {
		m[t] |= keyLeft
	}
}

// moveKeys is the W/A/S/D a player held to go from velocity (px, py) to
// (vx, vy) in one ground tick, looking along yaw (degrees).
func moveKeys(px, py, vx, vy, yaw, dt float64) uint16 {
	k := 0.0
	if sp := math.Hypot(px, py); sp > 0.1 {
		k = math.Max(0, 1-dt*friction*math.Max(sp, stopSpeed)/sp)
	}
	ax, ay := vx-px*k, vy-py*k // what the keys added
	c, s := math.Cos(yaw*math.Pi/180), math.Sin(yaw*math.Pi/180)
	fw, rt := ax*c+ay*s, ax*s-ay*c
	var m uint16
	if fw > keyAccel {
		m |= keyW
	} else if fw < -keyAccel {
		m |= keyS
	}
	if rt > keyAccel {
		m |= keyD
	} else if rt < -keyAccel {
		m |= keyA
	}
	return m
}

func buttonKeys(b common.ButtonBitMask) uint16 {
	var k uint16
	for _, x := range []struct {
		b common.ButtonBitMask
		k uint16
	}{
		{common.ButtonForward, keyW}, {common.ButtonMoveLeft, keyA}, {common.ButtonBack, keyS}, {common.ButtonMoveRight, keyD},
		{common.ButtonDuck, keyCrouch}, {common.ButtonSpeed, keyWalk}, {common.ButtonJump, keyJump},
		{common.ButtonAttack, keyLeft}, {common.ButtonAttack2, keyRight},
	} {
		if b&x.b != 0 {
			k |= x.k
		}
	}
	return k
}

// minPress is the shortest a shot or a jump is drawn, so a single tick of
// one is still visible; a held key keeps its measured length.
const minPress = 0.08

// Spans turns per-tick keys over ticks [first, last] into each key's
// [down, up] spans in seconds from freezeEnd. A gap of two ticks or less is
// merged: on inferred keys it is the inference flickering, and on recorded
// ones it is shorter than anything a page can show.
func Spans(m map[int32]uint16, first, last, freezeEnd int32, rate float64) map[string][][2]float64 {
	out := map[string][][2]float64{}
	sec := func(t int32) float64 { return float64(t-freezeEnd) / rate }
	for _, kn := range names {
		var spans [][2]float64
		on := int32(-1)
		held := false
		for t := first; t <= last+1; t++ {
			down := t <= last && m[t]&kn.bit != 0
			if down && !held {
				on, held = t, true
			}
			if !down && held {
				a, b := sec(on), sec(t)
				if kn.bit == keyLeft || kn.bit == keyJump {
					b = math.Max(b, a+minPress)
				}
				if n := len(spans); n > 0 && a <= spans[n-1][1]+2/rate {
					spans[n-1][1] = round3(math.Max(spans[n-1][1], b))
				} else {
					spans = append(spans, [2]float64{round3(a), round3(b)})
				}
				held = false
			}
		}
		if len(spans) > 0 {
			out[kn.name] = spans
		}
	}
	return out
}

func round3(x float64) float64 { return math.Round(x*1000) / 1000 }
