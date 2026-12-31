package collector

import (
	"errors"
	"math"

	"github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/msg"
	"google.golang.org/protobuf/encoding/protowire"
)

// UserCmd is the input a player's client sent: the keys held, the movement
// they asked for and how far the mouse moved. It comes from the svc_UserCmds
// messages the server re-broadcasts into the demo, NOT from the pawn's
// networked properties, and it is the only source of keys on FACEIT demos:
// there the pawn's button mask (PlayerTick.Buttons) is 0 on every row
// (1.46M rows of 1.46M), while the user commands carry every press.
//
// Measured against the pawn mask on nukepug, a demo that has both, CmdButtons
// agrees exactly on 98.9% of 616,714 alive rows, at the same alignment as
// Buttons - so it shares Buttons' one-tick lag behind position. Against
// demoparser2's decoding of the same messages on a FACEIT demo it agrees on
// 99.95% of alive rows. The 1-2% that differ are presses and releases landing
// a tick apart, not a different state.
//
// Like the rest of PlayerTick it keeps flowing after death: a dead player's
// client still sends commands. Filter on IsAlive as usual.
type UserCmd struct {
	// CmdValid is false when no command for this player has been seen yet in
	// the demo (or since their slot was last vacated). The other fields are
	// then zero, which must not be read as "nothing held".
	CmdValid bool

	// CmdButtons is the held mask (CInButtonStatePB.buttonstate1), in the
	// same bit layout as Buttons: see common.ButtonBitMask. Bit 0x800 is
	// right mouse, whatever it does with the weapon in hand - scope, knife
	// stab, silencer, an underhand grenade.
	CmdButtons uint64

	// CmdForward and CmdLeft are the movement the keys asked for, -1..1:
	// forward is W positive, S negative; left is A positive, D negative.
	CmdForward, CmdLeft float32

	// CmdMouseDX/DY are the raw mouse counts in the command, before
	// sensitivity - comparable across ticks for one player, not across
	// players with different sensitivities.
	CmdMouseDX, CmdMouseDY int32
}

// userCmds keeps each player slot's last decoded command. FACEIT demos send
// each command as a delta against the one before it (CMsgServerUserCmd's
// delta_data); client-recorded demos send whole commands (data). Both decode
// into the same state.
type userCmds struct {
	bySlot map[int32]UserCmd

	// inFull is set while the current demo frame is a full packet. A full
	// packet repeats the LIVE commands, tv_delay ahead of the replayed ones
	// the next deltas build on, so applying them once a slot has a baseline
	// would corrupt every delta after it. demoparser2 skips them for the same
	// reason. Three of the four FACEIT demos measured carry 299-380 such
	// commands; the client-recorded ones carry none.
	inFull bool

	failed int // deltas that did not decode; their slot keeps its last state
}

func newUserCmds() *userCmds { return &userCmds{bySlot: make(map[int32]UserCmd, 16)} }

func (u *userCmds) handle(m *msg.CSVCMsg_UserCommands) {
	for _, c := range m.GetCommands() {
		slot := c.GetPlayerSlot()
		if slot < 0 {
			continue
		}
		prev, have := u.bySlot[slot]
		if u.inFull && have {
			continue
		}
		var next UserCmd
		var err error
		switch {
		case len(c.GetData()) > 0:
			next, err = applyUserCmd(UserCmd{}, c.GetData())
		case len(c.GetDeltaData()) > 0:
			next, err = applyUserCmd(prev, c.GetDeltaData())
		default:
			continue
		}
		if err != nil {
			u.failed++
			continue
		}
		next.CmdValid = true
		u.bySlot[slot] = next
	}
}

// forget drops a slot's state when its player leaves, so the next occupant
// does not inherit the keys of the last one.
func (u *userCmds) forget(slot int32) { delete(u.bySlot, slot) }

// Wire type 7 does not exist in protobuf. CS2's delta encoder uses it to mean
// "reset this field to its default", with no payload after the key.
const wireReset protowire.Type = 7

var errUserCmd = errors.New("malformed user command")

// applyUserCmd applies one encoded CSGOUserCmdPB to prev and returns the
// result, or prev unchanged with an error. Only the fields UserCmd keeps are
// read; everything else, including the repeated input history and sub-tick
// moves, is skipped whole. Those repeated fields have their own delta layout
// (a count marker, then index-addressed elements) but it lives entirely
// inside each length-delimited entry, so skipping the entry is safe.
//
// Field numbers are CSGOUserCmdPB / CBaseUserCmdPB / CInButtonStatePB in
// demoinfocs' msg/proto/{cs_usercmd,usercmd}.proto. That proto is shipped but
// not compiled to Go there, hence the hand walk.
func applyUserCmd(prev UserCmd, b []byte) (UserCmd, error) {
	c := prev
	err := walk(b, func(num protowire.Number, typ protowire.Type, v uint64, sub []byte) error {
		if num != 1 { // base
			return nil
		}
		if typ == wireReset { // every field kept here lives in base
			c = UserCmd{}
			return nil
		}
		return walk(sub, func(num protowire.Number, typ protowire.Type, v uint64, sub []byte) error {
			switch num {
			case 3: // buttons_pb
				if typ == wireReset {
					c.CmdButtons = 0
					return nil
				}
				return walk(sub, func(num protowire.Number, _ protowire.Type, v uint64, _ []byte) error {
					if num == 1 { // buttonstate1: held
						c.CmdButtons = v
					}
					return nil
				})
			case 5:
				c.CmdForward = math.Float32frombits(uint32(v))
			case 6:
				c.CmdLeft = math.Float32frombits(uint32(v))
			case 11:
				c.CmdMouseDX = int32(v)
			case 12:
				c.CmdMouseDY = int32(v)
			}
			return nil
		})
	})
	if err != nil {
		return prev, err
	}
	return c, nil
}

// walk calls fn for each field of one encoded message. A reset (wire type 7)
// field arrives with v = 0 and no sub, which is also its default for every
// field applyUserCmd reads.
func walk(b []byte, fn func(num protowire.Number, typ protowire.Type, v uint64, sub []byte) error) error {
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 || num == 0 {
			return errUserCmd
		}
		b = b[n:]
		var v uint64
		var sub []byte
		switch typ {
		case protowire.VarintType:
			v, n = protowire.ConsumeVarint(b)
		case protowire.Fixed32Type:
			var x uint32
			x, n = protowire.ConsumeFixed32(b)
			v = uint64(x)
		case protowire.Fixed64Type:
			v, n = protowire.ConsumeFixed64(b)
		case protowire.BytesType:
			sub, n = protowire.ConsumeBytes(b)
		case wireReset:
			n = 0
		default:
			return errUserCmd
		}
		if n < 0 {
			return errUserCmd
		}
		b = b[n:]
		if err := fn(num, typ, v, sub); err != nil {
			return err
		}
	}
	return nil
}
