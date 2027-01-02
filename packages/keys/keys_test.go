package keys

import (
	"reflect"
	"testing"

	"github.com/jeremyjang22/cs2-demo-analyzer/packages/collector"
	"github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/common"
)

const rate = 64

func row(tick int32, cmd uint64) collector.PlayerTick {
	t := collector.PlayerTick{Tick: tick, SteamID: 7, IsAlive: true}
	t.CmdValid = true
	t.CmdButtons = cmd
	return t
}

// A known sequence of commands: W from tick 1000 to 1063 (a second), then
// D for a tick, fire once. Each row's mask is the command before it, so the
// keys of tick t are row t+1's.
func TestRecordedSpans(t *testing.T) {
	var rows []collector.PlayerTick
	for tick := int32(1000); tick < 1130; tick++ {
		var b common.ButtonBitMask
		k := tick - 1 // the key held on the tick before this row
		if k >= 1000 && k < 1064 {
			b |= common.ButtonForward
		}
		if k == 1100 {
			b |= common.ButtonMoveRight | common.ButtonAttack
		}
		rows = append(rows, row(tick, uint64(b)))
	}
	b := NewBuilder("d")
	b.SetTickRate(rate)
	r := &collector.Round{Meta: collector.RoundMeta{Number: 3, FreezeEndTick: 1000}, Ticks: rows}
	if err := b.Round(r); err != nil {
		t.Fatal(err)
	}
	f := b.Finish()
	if len(f.Keys) != 1 {
		t.Fatalf("instances: %d", len(f.Keys))
	}
	k := f.Keys[0]
	if k.Source != Recorded || k.Round != 3 || k.ID != "7" {
		t.Fatalf("instance: %+v", k)
	}
	want := map[string][][2]float64{
		"w":    {{0, 1}},
		"d":    {{round3(100.0 / rate), round3(101.0 / rate)}},
		"left": {{round3(100.0 / rate), round3(100.0/rate + minPress)}}, // a one-tick shot, drawn for minPress
	}
	if !reflect.DeepEqual(k.Spans, want) {
		t.Fatalf("spans:\n got %v\nwant %v", k.Spans, want)
	}
}

// Dead rows are never keys, however the client kept sending.
func TestDeadRowsLeftOut(t *testing.T) {
	var rows []collector.PlayerTick
	for tick := int32(0); tick < 20; tick++ {
		r := row(tick, uint64(common.ButtonForward))
		r.IsAlive = tick < 10
		rows = append(rows, r)
	}
	b := NewBuilder("d")
	b.SetTickRate(rate)
	_ = b.Round(&collector.Round{Meta: collector.RoundMeta{Number: 1}, Ticks: rows})
	w := b.Finish().Keys[0].Spans["w"]
	if len(w) != 1 || w[0][1] != round3(10.0/rate) {
		t.Fatalf("w: %v, want up at the death", w)
	}
}

// A demo with no commands and no pawn mask - a FACEIT demo parsed before
// schema 1.7 - gets its keys inferred, and says so.
func TestInferredWithoutCommands(t *testing.T) {
	var rows []collector.PlayerTick
	// Looking east (yaw 0), speeding up eastward: W held.
	for i, tick := 0, int32(500); tick < 540; i, tick = i+1, tick+1 {
		rows = append(rows, collector.PlayerTick{
			Tick: tick, SteamID: 9, IsAlive: true, VelValid: i > 0,
			VelX: float32(min(250, 10*i)), Yaw: 0, IsWalking: tick >= 520,
		})
	}
	b := NewBuilder("d")
	b.SetTickRate(rate)
	_ = b.Round(&collector.Round{
		Meta:  collector.RoundMeta{Number: 2, FreezeEndTick: 500},
		Ticks: rows,
		Shots: []collector.Shot{{Tick: 530, SteamID: 9}},
	})
	k := b.Finish().Keys[0]
	if k.Source != Inferred {
		t.Fatalf("source %q", k.Source)
	}
	if len(k.Spans["w"]) == 0 || k.Spans["w"][0][0] > 0.05 {
		t.Fatalf("w not inferred from the start: %v", k.Spans["w"])
	}
	if len(k.Spans["a"])+len(k.Spans["s"])+len(k.Spans["d"]) != 0 {
		t.Fatalf("keys not pressed inferred: %v", k.Spans)
	}
	if got := k.Spans["walk"]; len(got) != 1 || got[0][0] != round3(20.0/rate) {
		t.Fatalf("walk: %v", got)
	}
	if got := k.Spans["left"]; len(got) != 1 || got[0][0] != round3(30.0/rate) {
		t.Fatalf("left: %v", got)
	}
}

// A pawn mask alone (a client-recorded demo parsed before 1.7) is recorded.
func TestPawnButtonsAreRecorded(t *testing.T) {
	rows := []collector.PlayerTick{
		{Tick: 0, SteamID: 1, IsAlive: true, Buttons: uint64(common.ButtonDuck)},
		{Tick: 1, SteamID: 1, IsAlive: true, Buttons: uint64(common.ButtonDuck)},
	}
	if !recorded(rows) {
		t.Fatal("pawn buttons not taken as recorded")
	}
	rows[0].Buttons, rows[1].Buttons = 0, 0
	if recorded(rows) {
		t.Fatal("no buttons and no commands taken as recorded")
	}
}

func TestSpansMergeShortGaps(t *testing.T) {
	m := map[int32]uint16{0: keyA, 1: keyA, 3: keyA, 10: keyA}
	got := Spans(m, 0, 20, 0, rate)["a"]
	want := [][2]float64{{0, round3(4.0 / rate)}, {round3(10.0 / rate), round3(11.0 / rate)}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}
