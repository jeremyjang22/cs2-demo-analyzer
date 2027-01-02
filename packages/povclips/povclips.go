// Package povclips publishes recorded POV clips beside the game they are of:
// each clip re-encoded and stored as data/<demo>/pov/<steamid>/<round>.mp4,
// and data/<demo>/clips.json listing them, which the Rounds tab reads to know
// which rounds have video.
//
// Clips are recorded on the owner's PC by CS Demo Manager from a clip list
// that clip-list wrote (docs/clip-capture.md), so they come from outside the
// export: the export never makes a clip, and publishing one is its own step
// (demo-catalog clips). A clip sits inside its game's folder so the Worker
// gates it exactly as it gates the game - clips follow their demo's
// visibility (#12).
package povclips

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"

	"github.com/jeremyjang22/cs2-demo-analyzer/packages/analytics"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/recording"
)

// Version is clips.json's format.
const Version = 1

// List is clips.json: every published clip of one game.
type List struct {
	Version  int     `json:"version"`
	Demo     string  `json:"demo"`
	TickRate float64 `json:"tick_rate"`
	Clips    []Clip  `json:"clips"`
}

// Clip is one published clip. Video time 0 is StartTick: CS Demo Manager's
// files run exactly (EndTick-StartTick)/tick rate seconds (measured on all 22
// of m0NESY's d4074bb7 clips), so a moment in the round is a moment in the
// video.
type Clip struct {
	SteamID   string `json:"steamid"`
	Round     int32  `json:"round"`
	File      string `json:"file"` // inside the game's folder: pov/<steamid>/<round>.mp4
	StartTick int32  `json:"start_tick"`
	EndTick   int32  `json:"end_tick"`
	Bytes     int64  `json:"bytes"`
	// Recording is the recording.Profile version the clip was recorded
	// with, from its clip list; absent (0) in a list published before clips
	// carried one, which reads as unknown, never as current (#37). Optional
	// rather than a Version bump: the page refuses a clips.json newer than
	// it knows, and this adds nothing it needs to read.
	Recording int `json:"recording,omitempty"`
}

// Kinds are the clip-list kinds that are a player's round seen from their own
// view, from freeze end: "round" (to round end) and "pov" (to their death or
// round end). Clips of a moment alone - an opening, a clutch - are not rounds
// and are not published here.
var Kinds = []string{analytics.ClipPOV, analytics.ClipRound}

// IsRound is whether a listed clip is a whole round of a player's.
func IsRound(c analytics.Clip) bool {
	return slices.ContainsFunc(c.Kinds, func(k string) bool { return slices.Contains(Kinds, k) })
}

// Stale is every clip not recorded with the current recording profile, an
// unknown one included: what a publish refuses unless told otherwise.
func Stale(clips []analytics.Clip) []analytics.Clip {
	var out []analytics.Clip
	for _, c := range clips {
		if c.Recording != recording.Current {
			out = append(out, c)
		}
	}
	return out
}

// File is where a clip goes inside its game's folder.
func File(steamid string, round int32) string {
	return fmt.Sprintf("pov/%s/%d.mp4", steamid, round)
}

// Key is a file of a game's folder in the bucket.
func Key(demo, file string) string { return "data/" + demo + "/" + file }

// ListKey is where a game's clips.json lives.
func ListKey(demo string) string { return Key(demo, "clips.json") }

// Merge puts clips into a list, replacing any of the same player and round -
// a clip recorded again - and keeping the rest, so publishing one player's
// clips never drops another's. Sorted by round, then player.
func Merge(l List, add []Clip) List {
	out := l
	out.Version = Version
	out.Clips = slices.DeleteFunc(slices.Clone(l.Clips), func(c Clip) bool {
		return slices.ContainsFunc(add, func(a Clip) bool { return a.SteamID == c.SteamID && a.Round == c.Round })
	})
	out.Clips = append(out.Clips, add...)
	slices.SortFunc(out.Clips, func(a, b Clip) int {
		return cmp.Or(cmp.Compare(a.Round, b.Round), cmp.Compare(a.SteamID, b.SteamID))
	})
	return out
}

// ReadClipList reads a clip list as clip-list writes it.
func ReadClipList(path string) ([]analytics.Clip, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var l struct {
		Clips []analytics.Clip `json:"clips"`
	}
	if err := json.Unmarshal(raw, &l); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return l.Clips, nil
}

// CS Demo Manager records sequence N of a job as
// <videos>/<demo>/<run>/sequence-N-tick-<start>-to-<end>.mp4, a new <run>
// folder each time the job runs.
var recorded = regexp.MustCompile(`^sequence-(\d+)-tick-(\d+)-to-(\d+)\.mp4$`)

// Recording is a recorded file found for a clip.
type Recording struct {
	Clip analytics.Clip
	Path string
}

// Find is the recorded file of each clip in videoDir: the newest non-empty
// one when a clip was recorded more than once. The file's ticks must be the
// clip's, not only its sequence number - a job run from a different list
// numbers its clips the same way - so a file of the same number with other
// ticks is not the clip. missing lists the clips with no recording.
func Find(videoDir string, clips []analytics.Clip) (found []Recording, missing []analytics.Clip, err error) {
	for _, c := range clips {
		files, err := filepath.Glob(filepath.Join(videoDir, c.Demo, "*", "sequence-*-tick-*.mp4"))
		if err != nil {
			return nil, nil, err
		}
		var best string
		var bestT int64
		for _, f := range files {
			m := recorded.FindStringSubmatch(filepath.Base(f))
			if m == nil || m[1] != strconv.Itoa(c.Sequence) || m[2] != strconv.Itoa(int(c.StartTick)) || m[3] != strconv.Itoa(int(c.EndTick)) {
				continue
			}
			st, err := os.Stat(f)
			if err != nil || st.Size() == 0 {
				continue
			}
			if t := st.ModTime().UnixNano(); t > bestT {
				best, bestT = f, t
			}
		}
		if best == "" {
			missing = append(missing, c)
			continue
		}
		found = append(found, Recording{Clip: c, Path: best})
	}
	return found, missing, nil
}

// EncodeArgs is how a recording is re-encoded for the site: 720p60 H.264 at
// CRF 26, about 23 MB a minute against CS Demo Manager's 181 (measured in
// docs/moments.md: crosshair and a spray in smoke stay clean), with the game's
// sound kept - footsteps are part of what a POV shows - and the index moved to
// the front (faststart), so a browser can start playing before the whole file
// has arrived.
func EncodeArgs(in, out string) []string {
	return []string{
		"-hide_banner", "-loglevel", "error", "-y", "-i", in,
		"-vf", "scale=-2:720", "-r", "60",
		"-c:v", "libx264", "-preset", "medium", "-crf", "26", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-b:a", "128k",
		"-movflags", "+faststart",
		out,
	}
}

// Encode re-encodes a recording into out, skipping the work when out is
// already there and newer than the recording: publishing again after adding
// one clip re-encodes only that one.
func Encode(ffmpeg, in, out string) (skipped bool, err error) {
	src, err := os.Stat(in)
	if err != nil {
		return false, err
	}
	if dst, err := os.Stat(out); err == nil && dst.Size() > 0 && dst.ModTime().After(src.ModTime()) {
		return true, nil
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return false, err
	}
	tmp := out + ".part.mp4"
	cmd := exec.Command(ffmpeg, EncodeArgs(in, tmp)...)
	if b, err := cmd.CombinedOutput(); err != nil {
		os.Remove(tmp)
		var ee *exec.Error
		if errors.As(err, &ee) {
			return false, fmt.Errorf("ffmpeg not found (%s): pass -ffmpeg with its path", ffmpeg)
		}
		return false, fmt.Errorf("ffmpeg %s: %v: %s", filepath.Base(in), err, b)
	}
	return false, os.Rename(tmp, out)
}
