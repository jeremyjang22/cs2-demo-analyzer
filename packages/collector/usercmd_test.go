package collector

import (
	"math"
	"testing"

	"github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/msg"
	"google.golang.org/protobuf/encoding/protowire"
)

// cmdBytes encodes a CSGOUserCmdPB whose base carries the given fields.
func cmdBytes(base []byte) []byte {
	return protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), base)
}

func baseBytes(held uint64, fwd, left float32, dx, dy int32) []byte {
	var btn []byte
	btn = protowire.AppendTag(btn, 1, protowire.VarintType)
	btn = protowire.AppendVarint(btn, held)
	var b []byte
	b = protowire.AppendTag(b, 3, protowire.BytesType)
	b = protowire.AppendBytes(b, btn)
	b = protowire.AppendTag(b, 5, protowire.Fixed32Type)
	b = protowire.AppendFixed32(b, math.Float32bits(fwd))
	b = protowire.AppendTag(b, 6, protowire.Fixed32Type)
	b = protowire.AppendFixed32(b, math.Float32bits(left))
	b = protowire.AppendTag(b, 11, protowire.VarintType)
	b = protowire.AppendVarint(b, uint64(int64(dx))) // int32 negatives are sign-extended
	b = protowire.AppendTag(b, 12, protowire.VarintType)
	b = protowire.AppendVarint(b, uint64(int64(dy)))
	return b
}

func TestApplyUserCmdWholeCommand(t *testing.T) {
	got, err := applyUserCmd(UserCmd{CmdButtons: 99}, cmdBytes(baseBytes(0x200|0x1, 0, 1, -3, 2)))
	if err != nil {
		t.Fatal(err)
	}
	want := UserCmd{CmdButtons: 0x201, CmdForward: 0, CmdLeft: 1, CmdMouseDX: -3, CmdMouseDY: 2}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

// A delta names only what changed; everything else is the previous command's.
func TestApplyUserCmdDeltaKeepsOmittedFields(t *testing.T) {
	prev := UserCmd{CmdValid: true, CmdButtons: 0x8, CmdForward: 1, CmdLeft: -1, CmdMouseDX: 5}
	var b []byte
	b = protowire.AppendTag(b, 11, protowire.VarintType)
	b = protowire.AppendVarint(b, 7)
	got, err := applyUserCmd(prev, cmdBytes(b))
	if err != nil {
		t.Fatal(err)
	}
	want := prev
	want.CmdMouseDX = 7
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

// The delta from demoparser2's expands_nested_clear_markers test: client
// tick, a wire-type-7 reset of buttonstate2 inside buttons_pb, random seed, a
// reset of the sub-tick moves, cmd flags. None of it touches what UserCmd
// keeps, so the previous state must come through whole - and the reset keys,
// which carry no payload, must not knock the walk out of step.
func TestApplyUserCmdValveResetMarkers(t *testing.T) {
	delta := []byte{0x0a, 0x12, 0x10, 0xa6, 0x54, 0x1a, 0x01, 0x17, 0x50, 0xed, 0xf1, 0xc9, 0xdd, 0x03, 0x97, 0x01, 0xa8, 0x01, 0x80, 0x01}
	prev := UserCmd{CmdValid: true, CmdButtons: 0x400, CmdLeft: -1}
	got, err := applyUserCmd(prev, delta)
	if err != nil {
		t.Fatal(err)
	}
	if got != prev {
		t.Fatalf("got %+v, want %+v unchanged", got, prev)
	}
}

// A sub-tick move list (base field 18) from demoparser2's July usercmd test:
// a count marker and one index-addressed element, all inside the entry.
func TestApplyUserCmdSkipsSubtickMoves(t *testing.T) {
	sub := []byte{0x92, 0x01, 0x17, 0x0f, 0x02, 0x14, 0x08, 0x80, 0x08, 0x10, 0x01, 0x1d, 0x00, 0x00, 0xd8, 0x3e, 0x45, 0x3c, 0x4e, 0x11, 0xbf, 0x4d, 0xf0, 0x6a, 0xd5, 0x40}
	b := append(append([]byte{}, sub...), baseBytes(0x400, 0, -1, 0, 0)...)
	got, err := applyUserCmd(UserCmd{}, cmdBytes(b))
	if err != nil {
		t.Fatal(err)
	}
	if got.CmdButtons != 0x400 || got.CmdLeft != -1 {
		t.Fatalf("got %+v, want D held after the sub-tick list", got)
	}
}

func TestApplyUserCmdResetsWholeButtons(t *testing.T) {
	b := protowire.AppendTag(nil, 3, wireReset)
	got, err := applyUserCmd(UserCmd{CmdButtons: 0x801, CmdForward: 1}, cmdBytes(b))
	if err != nil {
		t.Fatal(err)
	}
	if got.CmdButtons != 0 || got.CmdForward != 1 {
		t.Fatalf("got %+v, want buttons cleared and forward kept", got)
	}
}

func TestApplyUserCmdMalformedKeepsPrevious(t *testing.T) {
	prev := UserCmd{CmdValid: true, CmdButtons: 0x8}
	for _, b := range [][]byte{
		{0x0a, 0x05, 0x1a},        // base claims 5 bytes, has 1
		{0x0e},                    // wire type 6 does not exist
		cmdBytes([]byte{0x1a, 9}), // buttons_pb claims 9 bytes, has 0
	} {
		got, err := applyUserCmd(prev, b)
		if err == nil {
			t.Errorf("% x: no error", b)
		}
		if got != prev {
			t.Errorf("% x: state changed to %+v", b, got)
		}
	}
}

func userCmdMsg(slot int32, delta bool, body []byte) *msg.CSVCMsg_UserCommands {
	c := &msg.CMsgServerUserCmd{PlayerSlot: &slot}
	if delta {
		c.DeltaData = body
	} else {
		c.Data = body
	}
	return &msg.CSVCMsg_UserCommands{Commands: []*msg.CMsgServerUserCmd{c}}
}

func TestUserCmdsFullPacketSkippedOnceBaselined(t *testing.T) {
	u := newUserCmds()
	u.inFull = true
	u.handle(userCmdMsg(3, false, cmdBytes(baseBytes(0x8, 1, 0, 0, 0))))
	if got := u.bySlot[3]; !got.CmdValid || got.CmdButtons != 0x8 {
		t.Fatalf("first command in a full packet is the baseline, got %+v", got)
	}
	u.handle(userCmdMsg(3, true, cmdBytes(baseBytes(0x10, -1, 0, 0, 0))))
	if got := u.bySlot[3]; got.CmdButtons != 0x8 {
		t.Fatalf("full-packet command applied over a baseline: %+v", got)
	}
	u.inFull = false
	u.handle(userCmdMsg(3, true, cmdBytes(baseBytes(0x10, -1, 0, 0, 0))))
	if got := u.bySlot[3]; got.CmdButtons != 0x10 {
		t.Fatalf("ordinary delta not applied: %+v", got)
	}
	u.forget(3)
	if _, ok := u.bySlot[3]; ok {
		t.Fatal("forget kept the slot")
	}
}

func TestUserCmdsBadDeltaCounted(t *testing.T) {
	u := newUserCmds()
	u.handle(userCmdMsg(1, true, []byte{0x0e}))
	if u.failed != 1 {
		t.Fatalf("failed = %d, want 1", u.failed)
	}
	if _, ok := u.bySlot[1]; ok {
		t.Fatal("a failed first delta must not create a baseline")
	}
}
