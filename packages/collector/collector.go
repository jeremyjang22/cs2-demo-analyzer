package collector

import (
	"errors"
	"fmt"
	"io"
	"math"

	"github.com/golang/geo/r3"
	demoinfocs "github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs"
	"github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/common"
	"github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/events"
	"github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/msg"
)

// Collector translates demoinfocs events into assembler calls and samples
// per-tick player state. It is the imperative shell around the pure core.
type Collector struct {
	parser demoinfocs.Parser
	sink   Sink
	asm    *assembler
	vel    *velocityTracker

	// matchStarted gates out warmup and the false-positive RoundStart at tick 0.
	// Set by begin_new_match or the match-start announcement, whichever
	// comes first - see register.
	matchStarted bool

	names     map[uint64]string
	maxRounds int
	onRound   []func(*Round)

	// tickGuard suppresses a duplicate sampleFrame for the same ingame tick.
	// See its doc comment for why this happens.
	tickGuard sampleGuard

	// timeout tracking: pollTimeout watches the game-rules timeout flags
	// across every frame. timeoutTActive/timeoutCTActive are the last
	// observed level state, used to detect the rising edge. pendingTimeout*
	// holds a team whose timeout was observed while no round was open yet,
	// to be consumed by the next roundStart. See pollTimeout's doc comment.
	timeoutTActive, timeoutCTActive bool
	pendingTimeoutTeam              common.Team
	havePendingTimeout              bool

	// openUtil maps a live grenade effect to its index in the open round, so
	// the matching expiry event can fill in EndTick. Indexes into a flushed
	// round are meaningless, so this is cleared at every roundStart.
	openUtil map[utilKey]int

	// liveInfernos are infernos whose fires may still be burning. demoinfocs
	// only reports an inferno as expired when its ENTITY is destroyed, which
	// CS2 does on a fixed ~20s timer long after the flames are out - measured
	// at 1280 ticks (exactly 20.0s) for 374 of 396 infernos across the
	// reference demos, against a real burn of roughly 7s. Polling the fire
	// state each frame is the only way to record when it actually stopped.
	liveInfernos map[int64]*common.Inferno

	// pendingFire remembers what each player last threw, so an inferno can be
	// labelled molotov or incendiary. The inferno entity itself cannot say:
	// CS2 does not network which grenade produced it, and demoinfocs reports
	// every one as EqIncendiary. The projectile does know, so the type is
	// captured at throw time and consumed when the fire starts.
	//
	// Thrower team is NOT a substitute. Players pick up dropped grenades, and
	// in the reference demos 19 of 380 infernos were thrown by the other side
	// - 5 Ts throwing incendiaries, 14 CTs throwing molotovs.
	pendingFire map[uint64]string

	// bomb watches the C4 across every frame and decides when its state is
	// worth a row. Reset at every roundStart, like openUtil.
	bomb bombTracker

	// kits reconstructs dropped defuse kits from per-player state, since CS2
	// does not network one as an entity at all. See KitEvent.
	kits *kitTracker

	// liveProjectiles are grenades currently in the air, sampled once per
	// frame by pollProjectiles. Keyed by demoinfocs' projectile unique id.
	liveProjectiles map[int64]*flightPath
	// nextProjectile numbers grenade flight paths within a round, so the
	// points of one throw can be grouped. Reset at every roundStart.
	nextProjectile int32

	// cmds decodes every player's input commands as they stream past, for
	// the UserCmd columns. See UserCmd for why these, not Buttons, are the
	// keys on a FACEIT demo.
	cmds *userCmds

	nRounds int
	nTicks  int64
	err     error // first sink error; aborts the parse
}

// utilKey identifies a live effect. Grenade entity IDs and inferno unique IDs
// are separate ID spaces that can collide numerically, so the source is part
// of the key.
type utilKey struct {
	inferno bool
	id      int64
}

// New wires a Collector to a parser. Taking the demoinfocs.Parser interface
// rather than an io.Reader keeps this constructible from a fake in tests.
func New(p demoinfocs.Parser, sink Sink) *Collector {
	c := &Collector{
		parser:          p,
		sink:            sink,
		vel:             newVelocityTracker(p.TickRate()),
		names:           make(map[uint64]string, 16),
		openUtil:        make(map[utilKey]int, 8),
		liveInfernos:    make(map[int64]*common.Inferno, 4),
		pendingFire:     make(map[uint64]string, 8),
		kits:            newKitTracker(),
		liveProjectiles: make(map[int64]*flightPath, 4),
		cmds:            newUserCmds(),
	}
	c.asm = newAssembler(c.emitRound)
	c.register()
	return c
}

// NewFromReader is the convenience path for callers that just have a file.
func NewFromReader(r io.Reader, sink Sink) *Collector {
	return New(demoinfocs.NewParser(r), sink)
}

// SetMaxRounds stops parsing after n complete rounds. Zero means no limit.
// A development affordance: iterating on a 667MB demo takes seconds, not minutes.
func (c *Collector) SetMaxRounds(n int) {
	c.maxRounds = n
	c.asm.setMaxRounds(n)
}

// OnRound registers an extra consumer, called before the sink writes. Future
// analyzers (counterstrafe, spray) hook in here without touching this file.
// May be called more than once; every registered consumer runs, in
// registration order.
func (c *Collector) OnRound(f func(*Round)) { c.onRound = append(c.onRound, f) }

// SetTickRate corrects the velocity tracker's tick rate once the real value
// is known. New() constructs the tracker before parsing starts, when
// TickRate() is not yet available (see velocityTracker.SetTickRate); the
// caller should invoke this from a CSVCMsg_ServerInfo net-message handler as
// soon as parsing reveals the real rate.
func (c *Collector) SetTickRate(rate float64) { c.vel.SetTickRate(rate) }

func (c *Collector) Stats() (int, int64) { return c.nRounds, c.nTicks }

// Names returns the observed steamid -> name map, for players.csv.
func (c *Collector) Names() map[uint64]string { return c.names }

func (c *Collector) Run() error {
	err := c.parser.ParseToEnd()

	// A demo that cuts off mid-stream is a partial success: flush what we have.
	if err != nil && !errors.Is(err, demoinfocs.ErrCancelled) {
		c.asm.finish()
		if c.err != nil {
			return c.err
		}
		return fmt.Errorf("parse: %w", err)
	}

	c.asm.finish()
	return c.err
}

func (c *Collector) emitRound(r *Round) {
	if c.err != nil {
		return
	}
	for _, f := range c.onRound {
		f(r)
	}
	if err := c.sink.Round(r); err != nil {
		c.err = err
		c.parser.Cancel()
		return
	}
	c.nRounds++
	c.nTicks += int64(len(r.Ticks))

	if c.maxRounds > 0 && c.nRounds >= c.maxRounds {
		c.parser.Cancel()
	}
}

func (c *Collector) live() bool {
	return c.matchStarted && !c.parser.GameState().IsWarmupPeriod()
}

func (c *Collector) tick() int32 {
	return int32(c.parser.GameState().IngameTick())
}

func (c *Collector) register() {
	// Either event starts the match. begin_new_match (MatchStart) fires just
	// before round 1's RoundStart; the announcement fires at the END of a
	// round's freezetime. Gating on the announcement alone lost round 1 of
	// tournament demos (faze-vs-spirit-m2-cache, 2026-11-27): there it comes
	// a minute into round 1, which was dropped as if it were warmup. Pugs got
	// away with it only because theirs fires during a stray round recorded
	// before the warmup.
	c.parser.RegisterEventHandler(func(events.MatchStart) {
		c.matchStarted = true
	})
	c.parser.RegisterEventHandler(func(events.AnnouncementMatchStarted) {
		c.matchStarted = true
	})

	c.parser.RegisterEventHandler(func(events.RoundStart) {
		if !c.live() {
			return
		}
		c.asm.roundStart(c.tick(), int32(c.parser.GameState().TotalRoundsPlayed()+1))
		c.vel.reset()            // players teleport to spawn; prior positions are meaningless
		c.tickGuard.reset()      // new round: the first tick sampled in it must never be treated as a repeat
		clear(c.openUtil)        // indexes point into the round we just left
		clear(c.liveInfernos)    // ditto
		c.bomb.reset()           // last round's plant says nothing about this one
		c.kits.reset()           // kits do not survive a round
		c.nextProjectile = 0     // projectile ids are per-round, like kit ids
		clear(c.liveProjectiles) // a grenade in the air at a round boundary is not this round's
		c.consumePendingTimeout()
	})

	c.parser.RegisterEventHandler(func(events.RoundFreezetimeEnd) {
		if !c.asm.active() {
			return // no open round (e.g. warmup): skip snapshotEconomy rather than walking every participant for a result that would be discarded
		}
		c.asm.freezeEnd(c.tick(), c.snapshotEconomy())
	})

	c.parser.RegisterEventHandler(func(e events.RoundEnd) {
		c.asm.roundEnd(c.tick(), e.Winner, e.Reason)
		c.markSurvivors()
	})

	c.parser.RegisterEventHandler(func(events.RoundEndOfficial) {
		c.asm.roundEndOfficial(c.tick())
	})

	c.parser.RegisterEventHandler(func(e events.Kill) {
		// Death leaves a gap; without forgetting, the respawn differences into
		// a teleport-sized velocity spike. This is deliberately ungated: it
		// must happen during warmup and between rounds too, where recordKill
		// drops the event.
		if e.Victim != nil {
			c.vel.forget(e.Victim.SteamID64)
		}
		c.recordKill(e)
	})

	// Utility. Smokes, decoys and infernos bracket an interval; HE and flash
	// are instantaneous. FireGrenadeStart is deliberately unused: demoinfocs
	// documents its Thrower as always nil and warns it may not fire at all on
	// Source 2 demos, so infernos come from InfernoStart/InfernoExpired, which
	// resolve the thrower off the owner-entity handle.
	c.parser.RegisterEventHandler(func(e events.SmokeStart) { c.openUtility(UtilSmoke, e.GrenadeEvent) })
	c.parser.RegisterEventHandler(func(e events.SmokeExpired) { c.closeUtility(grenadeKey(e.GrenadeEvent)) })
	c.parser.RegisterEventHandler(func(e events.DecoyStart) { c.openUtility(UtilDecoy, e.GrenadeEvent) })
	c.parser.RegisterEventHandler(func(e events.DecoyExpired) { c.closeUtility(grenadeKey(e.GrenadeEvent)) })
	c.parser.RegisterEventHandler(func(e events.HeExplode) { c.instantUtility(UtilHE, e.GrenadeEvent) })
	c.parser.RegisterEventHandler(func(e events.FlashExplode) { c.instantUtility(UtilFlash, e.GrenadeEvent) })
	c.parser.RegisterEventHandler(func(e events.GrenadeProjectileThrow) {
		c.noteFireGrenade(e.Projectile)
		c.openTrajectory(e.Projectile)
	})
	c.parser.RegisterEventHandler(func(e events.GrenadeProjectileDestroy) { c.closeTrajectory(e.Projectile) })
	c.parser.RegisterEventHandler(func(e events.InfernoStart) { c.openInferno(e.Inferno) })
	c.parser.RegisterEventHandler(func(e events.InfernoExpired) { c.closeInferno(e.Inferno) })

	c.parser.RegisterEventHandler(func(e events.WeaponFire) { c.recordShot(e) })
	c.parser.RegisterEventHandler(func(e events.PlayerHurt) { c.recordDamage(e) })

	// The bomb's position and carrier are entity state, read by pollBomb once
	// per frame. Only the three transitions that change what "nobody is
	// carrying it" MEANS need events of their own.
	c.parser.RegisterEventHandler(func(e events.BombPlanted) { c.onBombPlanted(e) })
	c.parser.RegisterEventHandler(func(e events.BombDefused) { c.onBombFinished(BombDefused, e.Player) })
	c.parser.RegisterEventHandler(func(e events.BombExplode) { c.onBombFinished(BombExploded, e.Player) })

	// A full packet's own message is queued ahead of the messages inside it,
	// and every frame is one or the other, so these two bracket its commands.
	c.parser.RegisterNetMessageHandler(func(*msg.CDemoFullPacket) { c.cmds.inFull = true })
	c.parser.RegisterNetMessageHandler(func(*msg.CDemoPacket) { c.cmds.inFull = false })
	c.parser.RegisterNetMessageHandler(c.cmds.handle)
	c.parser.RegisterEventHandler(func(e events.PlayerDisconnected) {
		if e.Player != nil {
			c.cmds.forget(cmdSlot(e.Player))
		}
	})

	c.parser.RegisterEventHandler(func(events.FrameDone) {
		c.pollTimeout()
		c.pollInfernos()
		c.pollBomb()
		c.pollProjectiles()
		c.sampleFrame()
	})
}

// cmdSlot is the player slot a user command names: the controller's entity
// index less one. Checked on a FACEIT demo, where every slot's decoded
// commands match demoparser2's (which maps through the pawn handle instead)
// for the same player.
func cmdSlot(p *common.Player) int32 { return int32(p.EntityID - 1) }

func grenadeKey(e events.GrenadeEvent) utilKey {
	return utilKey{id: int64(e.GrenadeEntityID)}
}

// utilityRow fills the fields every effect shares. The caller sets EndTick.
func (c *Collector) utilityRow(kind string, pos r3.Vector, thrower *common.Player) Utility {
	u := Utility{
		Round:     c.asm.cur.Meta.Number,
		StartTick: c.tick(),
		Phase:     c.asm.phase(),
		Kind:      kind,
		X:         float32(pos.X),
		Y:         float32(pos.Y),
		Z:         float32(pos.Z),
	}
	if thrower != nil {
		u.ThrowerSteamID = thrower.SteamID64
		u.ThrowerTeam = thrower.Team
	}
	return u
}

// openUtility records an effect that occupies space until it expires.
func (c *Collector) openUtility(kind string, e events.GrenadeEvent) {
	if !c.asm.active() {
		return
	}
	if idx := c.asm.appendUtility(c.utilityRow(kind, e.Position, e.Thrower)); idx >= 0 {
		c.openUtil[grenadeKey(e)] = idx
	}
}

// noteFireGrenade records that a player threw a molotov or an incendiary, so
// the inferno it becomes can be labelled correctly. Keyed by thrower, holding
// only the most recent: a player cannot have two fire grenades in flight at
// once, so the newest throw is always the one about to ignite.
func (c *Collector) noteFireGrenade(pr *common.GrenadeProjectile) {
	if pr == nil || pr.WeaponInstance == nil || pr.Thrower == nil {
		return
	}
	switch pr.WeaponInstance.Type {
	case common.EqMolotov:
		c.pendingFire[pr.Thrower.SteamID64] = UtilMolotov
	case common.EqIncendiary:
		c.pendingFire[pr.Thrower.SteamID64] = UtilIncendiary
	}
}

func (c *Collector) openInferno(inf *common.Inferno) {
	if !c.asm.active() || inf == nil {
		return
	}
	// Entity origin rather than the centroid of Fires(): the individual fires
	// spread outward from it over the grenade's life, so the origin is the
	// stable point and the one a viewer wants to draw.
	//
	// Falls back to molotov when the throw was never seen - a grenade already
	// in flight when the demo starts recording. Rare, and preferable to
	// inventing a third value that consumers would have to handle.
	kind := UtilMolotov
	if thrower := inf.Thrower(); thrower != nil {
		if seen, ok := c.pendingFire[thrower.SteamID64]; ok {
			kind = seen
			delete(c.pendingFire, thrower.SteamID64)
		}
	}
	row := c.utilityRow(kind, inf.Entity.Position(), inf.Thrower())
	if idx := c.asm.appendUtility(row); idx >= 0 {
		c.openUtil[utilKey{inferno: true, id: inf.UniqueID()}] = idx
		c.liveInfernos[inf.UniqueID()] = inf
	}
}

// pollInfernos closes any inferno whose fires have all gone out, so EndTick
// records the burn rather than the entity's lifetime. Reading Fires() touches
// entity properties, so a destroyed entity is skipped and left to
// closeInferno; the map is small (rarely more than three at once).
func (c *Collector) pollInfernos() {
	if len(c.liveInfernos) == 0 {
		return
	}
	for id, inf := range c.liveInfernos {
		if inf.Entity == nil {
			delete(c.liveInfernos, id)
			continue
		}
		key := utilKey{inferno: true, id: id}
		fires := inf.Fires()

		// Measure against every fire, lit or spent: the ground a molotov
		// covered stays covered for the purpose of drawing its footprint.
		if idx, ok := c.openUtil[key]; ok {
			if row := c.utilityAt(idx); row != nil {
				var peak float64
				for _, f := range fires.List() {
					dx := f.X - float64(row.X)
					dy := f.Y - float64(row.Y)
					if d := math.Hypot(dx, dy); d > peak {
						peak = d
					}
				}
				c.asm.growUtility(idx, float32(peak))
			}
		}

		if len(fires.Active().List()) > 0 {
			continue
		}
		delete(c.liveInfernos, id)
		c.closeUtility(key)
	}
}

// instantUtility records an effect with no duration. EndTick is set equal to
// StartTick so it is distinguishable from a zero meaning "never expired".
func (c *Collector) instantUtility(kind string, e events.GrenadeEvent) {
	if !c.asm.active() {
		return
	}
	u := c.utilityRow(kind, e.Position, e.Thrower)
	u.EndTick = u.StartTick
	c.asm.appendUtility(u)
}

// utilityAt exposes a row on the open round so pollInfernos can read the
// origin it recorded at ignition.
func (c *Collector) utilityAt(index int) *Utility {
	if c.asm.cur == nil || index < 0 || index >= len(c.asm.cur.Utility) {
		return nil
	}
	return &c.asm.cur.Utility[index]
}

// closeInferno is the fallback for an inferno whose entity was destroyed
// before pollInfernos saw its fires stop - and the only path for one that was
// still burning when the demo cut off. closeUtility is a no-op if the poll
// already closed it.
func (c *Collector) closeInferno(inf *common.Inferno) {
	if inf == nil {
		return
	}
	delete(c.liveInfernos, inf.UniqueID())
	c.closeUtility(utilKey{inferno: true, id: inf.UniqueID()})
}

// closeUtility stamps the expiry tick on a still-open effect. An unknown key
// means the effect started in a previous round or during warmup, so there is
// nothing to close.
func (c *Collector) closeUtility(key utilKey) {
	idx, ok := c.openUtil[key]
	if !ok {
		return
	}
	delete(c.openUtil, key)
	c.asm.closeUtility(idx, c.tick())
}

// recordKill translates a demoinfocs Kill into a Kill row on the open round.
//
// Killer and Assister are optional: the killer is nil for world damage (fall,
// bomb) and, per demoinfocs, for demos corrupt enough to report an unconnected
// player. Those become steamid 0. A nil Victim is different in kind - the row
// would join to nothing and describe no one - so the event is dropped instead.
func (c *Collector) recordKill(e events.Kill) {
	if !c.asm.active() || e.Victim == nil {
		return
	}

	k := Kill{
		Round:         c.asm.cur.Meta.Number,
		Tick:          c.tick(),
		Phase:         c.asm.phase(),
		VictimSteamID: e.Victim.SteamID64,
		VictimTeam:    e.Victim.Team,
		AssistedFlash: e.AssistedFlash,
		Headshot:      e.IsHeadshot,
		Penetrated:    int16(e.PenetratedObjects),
		NoScope:       e.NoScope,
		ThroughSmoke:  e.ThroughSmoke,
		AttackerBlind: e.AttackerBlind,
		Distance:      e.Distance,
	}
	if e.Killer != nil {
		k.KillerSteamID = e.Killer.SteamID64
		k.KillerTeam = e.Killer.Team
	}
	if e.Assister != nil {
		k.AssisterSteamID = e.Assister.SteamID64
	}
	if e.Weapon != nil {
		k.Weapon = e.Weapon.String()
	}

	c.asm.appendKill(k)
}

// recordShot translates a WeaponFire into a Shot row. A nil shooter means
// demoinfocs could not attribute the fire (a partially corrupt demo, per its
// own docs on the field) - unlike an unattributed grenade, an unattributed
// tracer has no origin to draw from, so the event is dropped rather than
// written as a shot from the world origin.
func (c *Collector) recordShot(e events.WeaponFire) {
	if !c.asm.active() || e.Shooter == nil {
		return
	}
	pos := e.Shooter.Position()
	s := Shot{
		Round:   c.asm.cur.Meta.Number,
		Tick:    c.tick(),
		Phase:   c.asm.phase(),
		SteamID: e.Shooter.SteamID64,
		Team:    e.Shooter.Team,
		X:       float32(pos.X),
		Y:       float32(pos.Y),
		Z:       float32(pos.Z),
		Yaw:     e.Shooter.ViewDirectionX(),
		Pitch:   e.Shooter.ViewDirectionY(),
	}
	if e.Weapon != nil {
		s.Weapon = e.Weapon.String()
	}
	c.asm.appendShot(s)
}

// recordDamage translates a PlayerHurt into a Damage row.
//
// A nil Player is dropped for the same reason recordKill drops a nil victim:
// the row would describe no one and join to nothing. A nil Attacker is kept -
// that is world damage, and a fall is exactly the kind of damage worth
// showing.
func (c *Collector) recordDamage(e events.PlayerHurt) {
	if !c.asm.active() || e.Player == nil {
		return
	}
	pos := e.Player.Position()
	d := Damage{
		Round:           c.asm.cur.Meta.Number,
		Tick:            c.tick(),
		Phase:           c.asm.phase(),
		VictimSteamID:   e.Player.SteamID64,
		VictimTeam:      e.Player.Team,
		Weapon:          weaponName(e),
		Kind:            damageKind(e.Weapon, e.Attacker, e.Player),
		HealthDamage:    int16(e.HealthDamage),
		ArmorDamage:     int16(e.ArmorDamage),
		HealthRemaining: int16(e.Health),
		ArmorRemaining:  int16(e.Armor),
		HitGroup:        uint8(e.HitGroup),
		X:               float32(pos.X),
		Y:               float32(pos.Y),
		Z:               float32(pos.Z),
	}
	if e.Attacker != nil {
		d.AttackerSteamID = e.Attacker.SteamID64
		d.AttackerTeam = e.Attacker.Team
	}
	c.asm.appendDamage(d)
}

// openTrajectory starts recording a grenade's flight, with its first point at
// the thrower's hand.
func (c *Collector) openTrajectory(pr *common.GrenadeProjectile) {
	if !c.asm.active() || pr == nil || pr.WeaponInstance == nil || pr.Entity == nil {
		return
	}
	kind := grenadeKind(pr.WeaponInstance.Type)
	if kind == "" {
		return
	}

	// The id is taken at THROW time, so paths are numbered in the order they
	// were thrown. Numbering them on landing instead - which this did - sorts
	// a fast flash ahead of the smoke thrown before it, and any consumer that
	// walks the list expecting time order silently stops early.
	c.nextProjectile++
	path := &flightPath{pr: pr, kind: kind, id: c.nextProjectile}
	if pr.Thrower != nil {
		path.thrower, path.team = pr.Thrower.SteamID64, pr.Thrower.Team
	}
	path.sample(c.tick(), c.asm.phase(), pr.Entity.Position(), true)
	c.liveProjectiles[pr.UniqueID()] = path
}

// pollProjectiles samples every grenade still in the air. Reading Position()
// touches entity properties, so a destroyed entity is dropped and left to
// closeTrajectory; the map rarely holds more than a few at once.
func (c *Collector) pollProjectiles() {
	if len(c.liveProjectiles) == 0 {
		return
	}
	tick, phase := c.tick(), c.asm.phase()
	for _, path := range c.liveProjectiles {
		if path.done() || path.pr == nil || path.pr.Entity == nil {
			continue
		}
		path.sample(tick, phase, path.pr.Entity.Position(), false)
	}
}

// closeTrajectory stamps the final resting position and flushes the path.
//
// A path of one point is dropped: that is a grenade whose whole life fell
// inside a single frame, or one already in the air when recording started, and
// a one-point line is not a line.
func (c *Collector) closeTrajectory(pr *common.GrenadeProjectile) {
	if pr == nil {
		return
	}
	id := pr.UniqueID()
	path := c.liveProjectiles[id]
	delete(c.liveProjectiles, id)
	if path == nil || !c.asm.active() {
		return
	}

	// Only worth a final point if it was still moving. A settled path already
	// ends where the grenade stopped, and forcing one here would stamp the
	// entity's destruction tick onto it - which for a smoke is twenty seconds
	// after it landed.
	if !path.done() && pr.Entity != nil {
		path.sample(c.tick(), c.asm.phase(), pr.Entity.Position(), true)
	}
	if len(path.points) < 2 {
		return
	}

	c.asm.appendTrajectory(path.finish(c.asm.cur.Meta.Number, path.id))
}

// pollBomb reads the C4 once per frame and writes a row whenever the reading
// differs from the last one written. See bombTracker for why this is polled
// rather than driven by BombPickup/BombDropped.
func (c *Collector) pollBomb() {
	if !c.asm.active() || c.bomb.terminal {
		return
	}
	bomb := c.parser.GameState().Bomb()
	if bomb == nil {
		return
	}

	// A planted bomb sits where onBombPlanted already recorded it. Re-reading
	// the entity every frame would only add jitter to a fixed point.
	if c.bomb.planted {
		return
	}

	state, carrier := BombDropped, uint64(0)
	var team common.Team
	if bomb.Carrier != nil {
		state, carrier, team = BombCarried, bomb.Carrier.SteamID64, bomb.Carrier.Team
	}

	pos := bomb.Position()
	x, y, z := float32(pos.X), float32(pos.Y), float32(pos.Z)

	// A bomb nobody is carrying, at the exact world origin, is an entity that
	// has not been networked a real position yet - the same phantom-coordinate
	// tell isUnspawnedPawn keys on. Writing it would put a C4 marker in the
	// corner of every radar during the opening frames of a round.
	if state == BombDropped && x == 0 && y == 0 && z == 0 {
		return
	}
	if !c.bomb.shouldEmit(state, carrier, x, y, z) {
		return
	}

	c.asm.appendBomb(BombSample{
		Round: c.asm.cur.Meta.Number, Tick: c.tick(), Phase: c.asm.phase(),
		State: state, CarrierSteamID: carrier, CarrierTeam: team,
		X: x, Y: y, Z: z,
	})
}

// onBombPlanted latches the plant and records it at the planter's position.
//
// The planter's own position is used rather than the bomb entity's: at this
// instant the C4 is transitioning from a carried weapon to a planted prop,
// and the planter is standing on the spot by definition. Both the site and
// who planted it are recorded on this row, so a consumer never has to join
// anything to attribute a plant.
func (c *Collector) onBombPlanted(e events.BombPlanted) {
	if !c.asm.active() {
		return
	}
	s := BombSample{
		Round: c.asm.cur.Meta.Number, Tick: c.tick(), Phase: c.asm.phase(),
		State: BombPlanted, Site: siteName(rune(e.Site)),
	}
	if e.Player != nil {
		pos := e.Player.Position()
		s.CarrierSteamID = e.Player.SteamID64
		s.CarrierTeam = e.Player.Team
		s.X, s.Y, s.Z = float32(pos.X), float32(pos.Y), float32(pos.Z)
	} else if bomb := c.parser.GameState().Bomb(); bomb != nil {
		pos := bomb.Position()
		s.X, s.Y, s.Z = float32(pos.X), float32(pos.Y), float32(pos.Z)
	}

	c.bomb.plant(s.CarrierSteamID, s.Site, s.X, s.Y, s.Z)
	c.asm.appendBomb(s)
}

// onBombFinished records a defuse or an explosion and stops polling for the
// round. Both sit at the plant position - the defuser is standing on it, and
// an explosion has nowhere else to be - so the last known coordinates are
// reused rather than re-read from an entity that is being destroyed.
func (c *Collector) onBombFinished(state string, player *common.Player) {
	if !c.asm.active() || c.bomb.terminal {
		return
	}
	s := BombSample{
		Round: c.asm.cur.Meta.Number, Tick: c.tick(), Phase: c.asm.phase(),
		State: state, Site: c.bomb.site,
		X: c.bomb.x, Y: c.bomb.y, Z: c.bomb.z,
	}
	if player != nil {
		s.CarrierSteamID = player.SteamID64
		s.CarrierTeam = player.Team
	}
	c.bomb.terminal = true
	c.asm.appendBomb(s)
}

func (c *Collector) sampleFrame() {
	if !c.asm.active() {
		return
	}
	tick := c.tick()
	if !c.tickGuard.shouldSample(tick) {
		return
	}
	phase := c.asm.phase()
	round := c.asm.cur.Meta.Number

	for _, p := range c.parser.GameState().Participants().Playing() {
		if !includeParticipant(p) {
			continue
		}
		if isUnspawnedPawn(p) {
			// A connected controller reconnecting mid-round whose pawn has
			// not been (re)spawned yet - see isUnspawnedPawn's doc comment.
			// Not a real sample: skip it entirely rather than record a
			// phantom row at the world origin.
			continue
		}
		if p.Name != "" {
			c.names[p.SteamID64] = p.Name
		}

		pos := p.Position()
		x, y, z := float32(pos.X), float32(pos.Y), float32(pos.Z)
		alive := isAlive(p)

		vx, vy, vz, speed, valid := float32(0), float32(0), float32(0), float32(0), false
		if alive {
			vx, vy, vz, speed, valid = c.vel.compute(p.SteamID64, tick, x, y, z)
		} else {
			c.vel.forget(p.SteamID64)
		}

		t := PlayerTick{
			Round: round, Tick: tick, Phase: phase,
			SteamID: p.SteamID64, Team: p.Team,
			X: x, Y: y, Z: z,
			Yaw: p.ViewDirectionX(), Pitch: p.ViewDirectionY(),
			VelX: vx, VelY: vy, VelZ: vz, Speed: speed, VelValid: valid,
			Buttons:    p.ButtonsPressedState,
			IsDucking:  p.IsDucking(),
			IsWalking:  p.IsWalking(),
			IsAirborne: p.IsAirborne(),
			IsScoped:   p.IsScoped(),
			Health:     int16(p.Health()),
			Armor:      int16(p.Armor()),
			Money:      int32(p.Money()),
			IsAlive:    alive,
			Place:      p.LastPlaceName(),
		}

		if fd := p.FlashDurationTimeRemaining(); fd > 0 {
			t.FlashRemaining = float32(fd.Seconds())
		}
		if w := p.ActiveWeapon(); w != nil {
			t.ActiveWeapon = w.String()
			// Players holding nothing (rare) and spectators both surface as a
			// nil weapon or a nil Entity on it; degrade to zero rather than
			// failing the run.
			if w.Entity != nil {
				if v, ok := w.Entity.PropertyValue("m_fAccuracyPenalty"); ok {
					t.AccuracyPenalty = v.Float()
				}
			}
		}

		t.Loadout = readLoadout(p)
		c.trackKit(&t)
		t.UserCmd = c.cmds.bySlot[cmdSlot(p)]

		c.readPawnProps(p, &t)
		c.asm.appendTick(t)
	}
}

// trackKit turns this player's has-defuser transition, if any, into a kit
// event. Called from inside sampleFrame's loop so it sees every sampled player
// exactly once per tick, which is the contract kitTracker.observe requires -
// and so it reuses the position and loadout already read rather than walking
// the roster a second time.
func (c *Collector) trackKit(t *PlayerTick) {
	change := c.kits.observe(t.SteamID, t.HasKit, t.X, t.Y)
	if change.event == "" {
		return
	}
	c.asm.appendKit(KitEvent{
		Round: t.Round, Tick: t.Tick, Phase: t.Phase,
		Event: change.event, KitID: change.id,
		SteamID: t.SteamID, Team: t.Team,
		X: t.X, Y: t.Y, Z: t.Z,
	})
}

// readPawnProps pulls the two pawn properties demoinfocs does not wrap.
// Missing properties degrade to zero rather than failing the run - a demo
// from a different CS2 build may not carry all of them. AccuracyPenalty is
// read separately in sampleFrame, off the active weapon's entity rather than
// the pawn's.
func (c *Collector) readPawnProps(p *common.Player, t *PlayerTick) {
	ent := p.PlayerPawnEntity()
	if ent == nil {
		return
	}
	if v, ok := ent.PropertyValue("m_iShotsFired"); ok {
		t.ShotsFired = int16(v.Int())
	}
	if v, ok := ent.PropertyValue("m_pCameraServices.m_vecCsViewPunchAngle"); ok {
		punch := v.R3Vec()
		t.PunchPitch = float32(punch.X)
		t.PunchYaw = float32(punch.Y)
	}
}

// snapshotEconomy runs from the RoundFreezetimeEnd handler and reads
// EquipmentValueCurrent (m_unCurrentEquipmentValue), the live equipment
// value, NOT EquipmentValueFreezeTimeEnd (m_unFreezetimeEndEquipmentValue).
// The latter looks purpose-built for this but is a trap: the server writes
// that field AT the moment freezetime ends, which is AFTER demoinfocs
// dispatches RoundFreezetimeEnd to handlers - so reading it here returns the
// PREVIOUS round's value, one round stale, every round. m_unCurrentEquipmentValue
// is instead kept live throughout, so at this exact instant (freezetime just
// ended, nothing bought or lost yet) it already reflects what the player
// bought this round.
func (c *Collector) snapshotEconomy() []PlayerRound {
	players := c.parser.GameState().Participants().Playing()
	out := make([]PlayerRound, 0, len(players))
	for _, p := range players {
		if !includeParticipant(p) {
			continue
		}
		out = append(out, PlayerRound{
			SteamID:               p.SteamID64,
			Team:                  p.Team,
			MoneyAtFreezeEnd:      int32(p.Money()),
			EquipValueAtFreezeEnd: int32(p.EquipmentValueCurrent()),
		})
	}
	return out
}

// markSurvivors runs from the RoundEnd handler and records, per player in
// this round's roster, whether they were observed alive at that instant.
// Participants().Playing() only returns currently-connected players, so a
// player who disconnected mid-round is simply absent from it - exactly the
// same as a player who is present but dead. Distinguish the two: `present`
// tracks who was actually observed (connected) at RoundEnd; a roster entry
// absent from `present` gets Disconnected=true, marking its Survived=false as
// "unknown" rather than "died". See PlayerRound's doc comment.
func (c *Collector) markSurvivors() {
	if !c.asm.active() {
		return
	}
	alive := make(map[uint64]bool, 10)
	present := make(map[uint64]bool, 10)
	for _, p := range c.parser.GameState().Participants().Playing() {
		if p == nil {
			continue
		}
		present[p.SteamID64] = true
		if isAlive(p) {
			alive[p.SteamID64] = true
		}
	}
	players := c.asm.cur.Meta.Players
	for i := range players {
		id := players[i].SteamID
		players[i].Survived = alive[id]
		players[i].Disconnected = !present[id]
	}
}

// pollTimeout watches timeout state on the game rules entity across every
// frame. demoinfocs has no timeout support (see datatables.go:1279 "TODO:
// timeout data"), but the raw properties are present - reachable only under
// the "m_pGameRules" prefix demoinfocs resolves every game-rules property
// through (confirmed empirically: the unprefixed names always report
// ok=false; "m_pGameRules.m_bTerroristTimeOutActive" and
// "m_pGameRules.m_bCTTimeOutActive" resolve fine).
//
// A timeout is a window, not an instant, so this can't be a single read at
// RoundStart: it has to watch the flag's transitions across every frame and
// fire on the rising edge (false -> true), once per timeout, remembering
// which team called it.
//
// Empirically (mega_ot_mirage.dem), demoinfocs fires RoundEndOfficial and the
// next RoundStart back to back on the same tick - well before that next
// round's freezetime actually elapses - so by the time a timeout's flag goes
// high, the round it precedes has *usually already opened*. In both real
// timeouts in that demo, the rising edge landed a few ticks after the
// enclosing round's RoundStart and the falling edge landed before that
// round's RoundFreezetimeEnd: the timeout sits inside that round's
// freezetime, not in a gap between RoundEndOfficial and RoundStart. So the
// rising edge is attributed to whatever round is currently open, if any. If
// none is open yet (the ordering the original design doc assumed, and the
// only case where "wait for the next round" is the right shape), the team is
// queued and consumed by the next roundStart - see the RoundStart handler.
func (c *Collector) pollTimeout() {
	rules := c.parser.GameState().Rules()
	if rules == nil {
		return
	}
	ent := rules.Entity()
	if ent == nil {
		return
	}

	tActive := false
	if v, ok := ent.PropertyValue("m_pGameRules.m_bTerroristTimeOutActive"); ok {
		tActive = v.BoolVal()
	}
	ctActive := false
	if v, ok := ent.PropertyValue("m_pGameRules.m_bCTTimeOutActive"); ok {
		ctActive = v.BoolVal()
	}

	if tActive && !c.timeoutTActive {
		c.onTimeoutCalled(common.TeamTerrorists)
	}
	if ctActive && !c.timeoutCTActive {
		c.onTimeoutCalled(common.TeamCounterTerrorists)
	}
	c.timeoutTActive, c.timeoutCTActive = tActive, ctActive
}

// onTimeoutCalled runs once, on the rising edge of a team's timeout flag.
func (c *Collector) onTimeoutCalled(team common.Team) {
	if c.asm.active() {
		c.asm.setTimeout(team)
		return
	}
	c.pendingTimeoutTeam = team
	c.havePendingTimeout = true
}

// consumePendingTimeout applies a timeout queued by onTimeoutCalled (observed
// while no round was open) to the round that just opened, and clears the
// pending state so it is never applied to more than one round. Called from
// the RoundStart handler, after asm.roundStart. A no-op when nothing is
// pending, which is the common case in mega_ot_mirage.dem where the rising
// edge is observed after the round has already opened and onTimeoutCalled
// applies it directly instead of queuing it.
func (c *Collector) consumePendingTimeout() {
	if !c.havePendingTimeout {
		return
	}
	c.asm.setTimeout(c.pendingTimeoutTeam)
	c.havePendingTimeout = false
}

// includeParticipant reports whether p is a real player worth sampling.
// Participants().Playing() can return a non-player entity alongside real
// players - observed in practice as a "Crew" participant with SteamID64 0 -
// which would otherwise collide with every other unauthenticated entity
// under the (round, tick, steamid) key and inflate roster counts. Nil
// entries are also guarded against defensively.
func includeParticipant(p *common.Player) bool {
	return p != nil && p.SteamID64 != 0
}

// isAlive reports whether p is genuinely alive, reading m_lifeState directly
// off the player's pawn entity rather than trusting p.IsAlive(). p.IsAlive()
// short-circuits true whenever p.Health() > 0 - and a player reconnecting
// mid-round, whose pawn has not been (re)spawned yet, reads a baseline
// Health() of 100 despite never having been placed in the world, so that
// short-circuit reports them alive when they are not. LIFE_ALIVE is 0. Falls
// back to p.IsAlive() when the pawn has no m_lifeState property available
// (including "no pawn at all"), which is the case p.IsAlive() already
// handles correctly via m_bPawnIsAlive.
func isAlive(p *common.Player) bool {
	ent := p.PlayerPawnEntity()
	if ent == nil {
		return p.IsAlive()
	}
	v, ok := ent.PropertyValue("m_lifeState")
	if !ok {
		return p.IsAlive()
	}
	return v.UInt64() == 0
}

// isUnspawnedPawn reports whether p is a connected controller whose pawn has
// not been placed in the world this life - the state a player sits in after
// reconnecting mid-round, since the server does not spawn them until the
// next round starts. Confirmed against mega_ot_mirage.dem: SteamID
// 76561199564151150 in round 11 produced 3,164 rows at the exact world
// origin (x=y=z=0.00) with is_alive=1, health=100, before this check existed
// - Participants().Playing() returns them and includeParticipant only
// rejects nil/SteamID-0, so nothing else filtered them out.
//
// m_lifeState alone (see isAlive) is NOT a sufficient signal to gate
// sampling on: a genuinely dead player mid-round (real kill, frozen last
// position) also reads a non-zero m_lifeState and must still be sampled -
// dropping those rows would silently break the documented dead-row behavior
// (see PlayerTick's doc comment). What actually distinguishes the phantom
// reconnect case is that its pawn has never received a real position update
// at all: it sits at the exact coordinate origin, which no real player - dead
// or alive - lands on by coincidence. So this requires BOTH signals: not
// alive per m_lifeState, AND position exactly (0, 0, 0).
func isUnspawnedPawn(p *common.Player) bool {
	ent := p.PlayerPawnEntity()
	if ent == nil {
		return false
	}
	v, ok := ent.PropertyValue("m_lifeState")
	if !ok || v.UInt64() == 0 {
		return false
	}
	pos := ent.Position()
	return pos.X == 0 && pos.Y == 0 && pos.Z == 0
}

// sampleGuard suppresses a duplicate sampleFrame call for the same ingame
// tick. FrameDone fires once per demo frame, and demoinfocs emits a frame
// for DEM_FullPacket as well as DEM_Packet - both carrying the same ingame
// tick on periodic keyframe ticks. Without this, every (round, tick,
// steamid) row on such a tick would be written twice, and the second
// velocityTracker.compute() call would zero out (it hits the tick <=
// prev.tick guard), so a naive downstream de-dup on the full row would not
// collapse the pair back to one correct sample.
type sampleGuard struct {
	lastTick int32
	have     bool
}

// shouldSample reports whether tick is new since the last call, recording it
// if so.
func (g *sampleGuard) shouldSample(tick int32) bool {
	if g.have && tick == g.lastTick {
		return false
	}
	g.lastTick = tick
	g.have = true
	return true
}

// reset drops the tracked tick, called at round boundaries so a new round's
// first sampled tick is never mistaken for a repeat of whatever tick the
// prior round last sampled.
func (g *sampleGuard) reset() { g.have = false }
