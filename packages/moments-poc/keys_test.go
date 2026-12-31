package main

import (
	"testing"

	"github.com/jeremyjang22/cs2-demo-analyzer/packages/collector"
	"github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/common"
)

const dt = 1.0 / 64

// afterFriction is a rifle at 215 u/s after one ground tick with no key held.
const afterFriction = 215 * (1 - dt*friction)

func TestMoveKeysHoldingWAtFullSpeed(t *testing.T) {
	// At full speed the velocity does not change: the key is visible only as
	// the friction it cancels.
	if got := moveKeys(215, 0, 215, 0, 0, dt); got != keyW {
		t.Fatalf("got %b, want W", got)
	}
}

func TestMoveKeysReleasedIsNoKey(t *testing.T) {
	if got := moveKeys(215, 0, afterFriction, 0, 0, dt); got != 0 {
		t.Fatalf("got %b, want none", got)
	}
}

func TestMoveKeysCounterStrafe(t *testing.T) {
	// Looking east (yaw 0), right is world -y. Moving right and slowing down
	// faster than friction alone is A held against the motion.
	if got := moveKeys(0, -215, 0, -afterFriction+20, 0, dt); got != keyA {
		t.Fatalf("got %b, want A", got)
	}
	if got := moveKeys(0, -215, 0, -215, 0, dt); got != keyD {
		t.Fatalf("got %b, want D", got)
	}
}

func TestMoveKeysTurnsIntoTheView(t *testing.T) {
	// The same world motion is S when looking the other way.
	if got := moveKeys(-215, 0, -215, 0, 0, dt); got != keyS {
		t.Fatalf("got %b, want S", got)
	}
	if got := moveKeys(-215, 0, -215, 0, 180, dt); got != keyW {
		t.Fatalf("got %b, want W", got)
	}
}

func TestKeyMasksAirborneHidesMovement(t *testing.T) {
	rows := []collector.PlayerTick{
		{Tick: 10, VelX: 215, VelValid: true, IsAlive: true},
		{Tick: 11, VelX: 215, VelZ: 250, VelValid: true, IsAlive: true, IsAirborne: true},
	}
	m, recorded := keyMasks(rows, nil, 64)
	if recorded {
		t.Fatal("no buttons, so inferred")
	}
	if m[11]&(keyW|keyA|keyS|keyD) != 0 || m[11]&keyAir == 0 || m[11]&keyJump == 0 {
		t.Fatalf("tick 11 = %b, want air + jump and no movement keys", m[11])
	}
}

func TestKeyMasksReadsRecordedButtonsOneTickLate(t *testing.T) {
	rows := []collector.PlayerTick{
		{Tick: 10, IsAlive: true},
		{Tick: 11, IsAlive: true, Buttons: uint64(common.ButtonForward)},
	}
	m, recorded := keyMasks(rows, nil, 64)
	if !recorded || m[10] != keyW {
		t.Fatalf("recorded=%v tick 10 = %b, want W from the next row", recorded, m[10])
	}
}

func TestKeySpans(t *testing.T) {
	m := map[int32]uint16{
		100: keyLeft,                    // one tick: stretched to be seen
		110: keyW, 111: keyW, 113: keyW, // a one-tick gap is not a release
	}
	got := keySpans(m, 100, 200, 64)
	if f := got["left"]; len(f) != 1 || f[0] != [2]float64{0, 0.08} {
		t.Fatalf("fire = %v", f)
	}
	if w := got["w"]; len(w) != 1 || w[0][0] != round3(10.0/64) || w[0][1] != round3(14.0/64) {
		t.Fatalf("w = %v", w)
	}
}
