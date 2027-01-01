package main

import (
	"fmt"
	"math"
	"sort"

	"github.com/jeremyjang22/cs2-demo-analyzer/packages/collector"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/collector/csvsource"
	"github.com/markus-wa/demoinfocs-golang/v5/pkg/demoinfocs/common"
)

// radarStep is the sampling interval of the page's radar, in ticks: 8 Hz at
// 64 ticks a second. The page interpolates between samples, so movement
// still reads as smooth; 64 Hz would make the page ~8x larger for nothing.
const radarStep = 8

// povTrack is what the page's radar draws over one recorded clip: every
// player's position from the clip's first tick to its last, so video time t
// is sample t*rate/step.
type povTrack struct {
	Start   int32         `json:"start"` // the clip's first tick = video time 0
	Step    int32         `json:"step"`
	Rate    float64       `json:"rate"`
	Players []trackPlayer `json:"players"`
	// Frames[i] holds, for each player in order, x and y in tenths of a radar
	// pixel, yaw in degrees, and a state: bit 1 alive, bit 2 on the lower
	// floor of a two-floor map. A dead player stays at the last place they
	// were alive: the collector's corpse rows are frozen there.
	Frames  [][]int32   `json:"frames"`
	Utility []trackUtil `json:"utility"`
	// Keys is when each of the player's keys is down, in video seconds (see
	// keySpans); KeySource says whether the demo recorded them or they were
	// worked out from the movement (keyMasks).
	Keys      map[string][][2]float64 `json:"keys,omitempty"`
	KeySource string                  `json:"keySource,omitempty"`
}

type trackPlayer struct {
	Name string `json:"name"`
	Side string `json:"side"`
	Self bool   `json:"self,omitempty"`
}

// trackUtil is a smoke or a fire while it is up, in seconds of video time.
type trackUtil struct {
	Kind   string  `json:"kind"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	R      float64 `json:"r"` // radar pixels
	From   float64 `json:"from"`
	To     float64 `json:"to"`
	Thrown string  `json:"side"`
	Low    bool    `json:"low,omitempty"` // on the lower floor
}

// povClip is one recorded clip: where its video is and which ticks it spans.
type povClip struct {
	URL        string
	Start, End int32
}

// pathStep is the spacing of a round's path on the whole-map view, in ticks:
// 4 Hz is smooth at that scale and keeps a hundred rounds' paths small.
const pathStep = 16

// povPath is the route one player took in one round, for the whole-map view.
type povPath struct {
	// Pts is x, y pairs in tenths of a radar pixel, every pathStep ticks
	// from freeze end until he died or the round ended.
	Pts []int32 `json:"pts"`
	// Low lists the points (by index into the x, y pairs) on the lower floor
	// of a two-floor map. Empty on a map with one.
	Low []int32 `json:"low,omitempty"`
	// Kills is, for each enemy he killed, where he stood and where they fell:
	// x, y, victim x, victim y in tenths of a radar pixel, then 1 if he and
	// 1 if they were on the lower floor, then when, in tenths of a second
	// after freeze end (the large map plays them at the moment they happen).
	Kills [][7]int32 `json:"kills,omitempty"`
	// Hz is how many points a second: pathStep ticks apart at the demo's own
	// tick rate, so point i is i/Hz seconds after freeze end.
	Hz float64 `json:"hz"`
}

// radarSink keeps, for the rounds that have a clip, the samples the radar
// needs, and for every round the player played, his path.
type radarSink struct {
	rd     radarInfo
	self   uint64
	names  map[uint64]string
	rate   float64
	clips  map[int32]povClip // by round number
	tracks map[int32]*povTrack
	paths  map[int32]*povPath
}

// at is the last of rows (sorted by tick) at or before tick.
func at(rows []collector.PlayerTick, tick int32) (collector.PlayerTick, bool) {
	i := sort.Search(len(rows), func(i int) bool { return rows[i].Tick > tick }) - 1
	if i < 0 {
		return collector.PlayerTick{}, false
	}
	return rows[i], true
}

func (s *radarSink) tenths(p collector.PlayerTick) (int32, int32) {
	x, y := s.rd.px(p.X, p.Y)
	return int32(math.Round(x * 10)), int32(math.Round(y * 10))
}

func (s *radarSink) path(r *collector.Round, byPlayer map[uint64][]collector.PlayerTick) *povPath {
	mine := byPlayer[s.self]
	if len(mine) == 0 {
		return nil
	}
	p := &povPath{Hz: s.rate / pathStep}
	for tick := r.Meta.FreezeEndTick; tick <= r.Meta.EndTick; tick += pathStep {
		row, ok := at(mine, tick)
		if !ok {
			continue
		}
		if !row.IsAlive {
			break
		}
		if s.rd.low(row.Z) {
			p.Low = append(p.Low, int32(len(p.Pts)/2))
		}
		x, y := s.tenths(row)
		p.Pts = append(p.Pts, x, y)
	}
	for _, k := range r.Kills {
		if k.KillerSteamID != s.self || k.VictimTeam == k.KillerTeam {
			continue
		}
		me, ok1 := at(mine, k.Tick)
		them, ok2 := at(byPlayer[k.VictimSteamID], k.Tick)
		if !ok1 || !ok2 {
			continue
		}
		x, y := s.tenths(me)
		vx, vy := s.tenths(them)
		when := int32(math.Round(float64(k.Tick-r.Meta.FreezeEndTick) / s.rate * 10))
		p.Kills = append(p.Kills, [7]int32{x, y, vx, vy, b01(s.rd.low(me.Z)), b01(s.rd.low(them.Z)), when})
	}
	if len(p.Pts) == 0 {
		return nil
	}
	return p
}

func (s *radarSink) Close() error { return nil }

func b01(v bool) int32 {
	if v {
		return 1
	}
	return 0
}

func (s *radarSink) Round(r *collector.Round) error {
	byPlayer := map[uint64][]collector.PlayerTick{}
	for _, t := range r.Ticks {
		byPlayer[t.SteamID] = append(byPlayer[t.SteamID], t)
	}
	for _, rows := range byPlayer {
		sort.Slice(rows, func(i, j int) bool { return rows[i].Tick < rows[j].Tick })
	}
	if p := s.path(r, byPlayer); p != nil {
		s.paths[r.Meta.Number] = p
	}
	c, ok := s.clips[r.Meta.Number]
	if !ok {
		return nil
	}
	var ids []uint64
	tr := &povTrack{Start: c.Start, Step: radarStep, Rate: s.rate}
	for _, p := range r.Meta.Players {
		sd := teamSide(p.Team)
		if sd == "" {
			continue
		}
		ids = append(ids, p.SteamID)
		tr.Players = append(tr.Players, trackPlayer{Name: s.names[p.SteamID], Side: sd, Self: p.SteamID == s.self})
	}
	for tick := c.Start; tick <= c.End; tick += radarStep {
		f := make([]int32, 0, 4*len(ids))
		for _, id := range ids {
			p, ok := at(byPlayer[id], tick)
			if !ok {
				f = append(f, 0, 0, 0, 0)
				continue
			}
			x, y := s.tenths(p)
			state := b01(p.IsAlive) | b01(s.rd.low(p.Z))<<1
			f = append(f, x, y, int32(math.Round(float64(p.Yaw))), state)
		}
		tr.Frames = append(tr.Frames, f)
	}
	for _, u := range r.Utility {
		if u.Kind != collector.UtilSmoke && u.Kind != collector.UtilMolotov && u.Kind != collector.UtilIncendiary {
			continue
		}
		from, to := float64(u.StartTick-c.Start)/s.rate, float64(u.EndTick-c.Start)/s.rate
		if to < 0 || u.StartTick > c.End {
			continue
		}
		x, y := s.rd.px(u.X, u.Y)
		rad := float64(u.Radius)
		if rad <= 0 {
			rad = 144 // a smoke's radius, when the collector did not measure one
		}
		kind := "smoke"
		if u.Kind != collector.UtilSmoke {
			kind = "fire"
		}
		tr.Utility = append(tr.Utility, trackUtil{Kind: kind, X: x, Y: y, R: rad / s.rd.Scale, From: from, To: to, Thrown: teamSide(u.ThrowerTeam), Low: s.rd.low(u.Z)})
	}
	var mine []collector.PlayerTick
	for _, t := range byPlayer[s.self] {
		if t.IsAlive && t.Tick >= c.Start-1 && t.Tick <= c.End+1 {
			mine = append(mine, t)
		}
	}
	var shots []int32
	for _, sh := range r.Shots {
		if sh.SteamID == s.self {
			shots = append(shots, sh.Tick)
		}
	}
	m, recorded := keyMasks(mine, shots, s.rate)
	tr.Keys = keySpans(m, c.Start, c.End, s.rate)
	tr.KeySource = "inferred"
	if recorded {
		tr.KeySource = "recorded"
	}
	s.tracks[r.Meta.Number] = tr
	return nil
}

// povTracks re-reads the player's demos on the map for his path in every
// round and, where a clip was recorded, the radar's samples, keyed like the
// page's rows ("<demo>/<round>"). The moments Set keeps no ticks, so this is
// a second pass over those demos.
func povTracks(rd radarInfo, demos []*demo, mapName string, player uint64, clips map[string]povClip) (map[string]*povTrack, map[string]*povPath, error) {
	out := map[string]*povTrack{}
	paths := map[string]*povPath{}
	for _, d := range demos {
		if d.Map != mapName {
			continue
		}
		if _, played := d.Names[player]; !played {
			continue
		}
		want := map[int32]povClip{}
		for _, r := range d.Set.Rounds {
			if c, ok := clips[fmt.Sprintf("%s/%d", d.Name, r.Number)]; ok {
				want[r.Number] = c
			}
		}
		f, err := csvsource.Open(d.Dir)
		if err != nil {
			return nil, nil, err
		}
		s := &radarSink{rd: rd, self: player, names: d.Names, rate: d.TickRate, clips: want, tracks: map[int32]*povTrack{}, paths: map[int32]*povPath{}}
		if err := f.Run(s); err != nil {
			return nil, nil, err
		}
		for n, t := range s.tracks {
			out[fmt.Sprintf("%s/%d", d.Name, n)] = t
		}
		for n, p := range s.paths {
			paths[fmt.Sprintf("%s/%d", d.Name, n)] = p
		}
	}
	return out, paths, nil
}

func teamSide(t common.Team) string {
	switch t {
	case common.TeamTerrorists:
		return "T"
	case common.TeamCounterTerrorists:
		return "CT"
	}
	return ""
}
