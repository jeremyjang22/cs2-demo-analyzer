package main

import (
	"math"

	"github.com/jeremyjang22/cs2-demo-analyzer/packages/collector"
	"github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/common"
)

// The keys the page shows, as bits of one tick's state.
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
	// keyAir marks a tick where W/A/S/D could not be inferred: in the air the
	// player barely changes their own velocity, so the movement says nothing.
	keyAir
)

var keyNames = []struct {
	bit  uint16
	name string
}{
	{keyW, "w"}, {keyA, "a"}, {keyS, "s"}, {keyD, "d"}, {keyCrouch, "crouch"}, {keyWalk, "walk"},
	{keyJump, "jump"}, {keyLeft, "left"}, {keyRight, "right"}, {keyAir, "air"},
}

// The CS2 ground movement the inference undoes: each tick friction takes
// speed*friction*dt off (with speed counted as at least stopSpeed), then the
// keys held accelerate the player towards where they point.
const (
	friction  = 5.2 // sv_friction
	stopSpeed = 80  // sv_stopspeed
	// keyAccel is how much velocity, in units/second gained in one tick, the
	// player must have added beyond friction for a key to count as held.
	// Holding a key at full speed still shows: friction takes ~17 u/s off a
	// rifle's 215 each tick and the key puts it back. Chosen on nukepug, a
	// demo that recorded real buttons: 4 gave W/A/S/D exactly right on 93.8%
	// of ground ticks (92.4% on the 05-11 Mirage demo); 2, 3 and 6 did worse.
	keyAccel = 4
	// inferLag is how many ticks the movement trails the key press: the
	// inferred keys matched the real ones best two ticks earlier.
	inferLag = 2
)

// keyMasks is each tick's keys for one player's rows (sorted by tick,
// alive only). Every demo parsed at schema 1.7 or later carries the real
// buttons - FACEIT's in the user commands, client-recorded ones in the pawn
// too (collector.PlayerTick.HeldButtons). A folder parsed earlier from a
// FACEIT demo has none, and then the keys are worked out:
// W/A/S/D from the velocity the player added beyond friction, turned into
// their view; crouch, walk and scope are the player's state, which is what
// those keys produce; jump is leaving the ground going up; fire is a shot.
func keyMasks(rows []collector.PlayerTick, shots []int32, rate float64) (map[int32]uint16, bool) {
	recorded := false
	for _, r := range rows {
		if r.HeldButtons() != 0 {
			recorded = true
			break
		}
	}
	m := map[int32]uint16{}
	if recorded {
		// Buttons is the previous command's mask, so tick i's keys are the
		// next row's (as clip-overlay reads them).
		for i := range rows {
			b := rows[i].HeldButtons()
			if i+1 < len(rows) && rows[i+1].Tick == rows[i].Tick+1 {
				b = rows[i+1].HeldButtons()
			}
			m[rows[i].Tick] = buttonKeys(common.ButtonBitMask(b))
		}
		return m, true
	}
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
	return m, false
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

// keySpans turns per-tick keys into, for each key, the [from, to] spans it
// is down in video seconds (tick start is 0). A shot or a jump lasts at
// least minPress, so a single tick of one is still visible; a held key keeps
// its measured length.
func keySpans(m map[int32]uint16, start, end int32, rate float64) map[string][][2]float64 {
	const minPress = 0.08
	out := map[string][][2]float64{}
	for _, kn := range keyNames {
		var spans [][2]float64
		on := int32(-1)
		for t := start; t <= end+1; t++ {
			down := t <= end && m[t]&kn.bit != 0
			if down && on < 0 {
				on = t
			}
			if !down && on >= 0 {
				a, b := float64(on-start)/rate, float64(t-start)/rate
				if kn.bit == keyLeft || kn.bit == keyJump {
					b = math.Max(b, a+minPress)
				}
				// a gap of a tick or two is the inference flickering, not a release
				if n := len(spans); n > 0 && a <= spans[n-1][1]+2/rate {
					spans[n-1][1] = round3(math.Max(spans[n-1][1], b))
				} else {
					spans = append(spans, [2]float64{round3(a), round3(b)})
				}
				on = -1
			}
		}
		if len(spans) > 0 {
			out[kn.name] = spans
		}
	}
	return out
}

func round3(x float64) float64 { return math.Round(x*1000) / 1000 }
