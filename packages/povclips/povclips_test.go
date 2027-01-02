package povclips

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/jeremyjang22/cs2-demo-analyzer/packages/analytics"
)

func TestMergeReplacesARecordedAgainClipAndKeepsTheRest(t *testing.T) {
	l := List{Demo: "d", Clips: []Clip{
		{SteamID: "2", Round: 1, File: "old"},
		{SteamID: "1", Round: 3, File: "keep"},
	}}
	got := Merge(l, []Clip{{SteamID: "2", Round: 1, File: "new"}, {SteamID: "1", Round: 1, File: "add"}})
	var files []string
	for _, c := range got.Clips {
		files = append(files, c.File)
	}
	if !slices.Equal(files, []string{"add", "new", "keep"}) || got.Version != Version {
		t.Errorf("merged: %v (version %d)", files, got.Version)
	}
	if l.Clips[0].File != "old" {
		t.Error("Merge changed the list it was given")
	}
}

func TestWhereAClipGoes(t *testing.T) {
	if f := File("765", 18); f != "pov/765/18.mp4" {
		t.Errorf("File = %s", f)
	}
	if k := Key("demo", File("765", 18)); k != "data/demo/pov/765/18.mp4" {
		t.Errorf("Key = %s", k)
	}
	if k := ListKey("demo"); k != "data/demo/clips.json" {
		t.Errorf("ListKey = %s", k)
	}
}

func touch(t *testing.T, path string, size int, mod time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mod, mod); err != nil {
		t.Fatal(err)
	}
}

func TestFindTakesTheNewestRecordingWithTheClipsOwnTicks(t *testing.T) {
	dir := t.TempDir()
	day := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	touch(t, filepath.Join(dir, "d", "run1", "sequence-1-tick-100-to-200.mp4"), 10, day)
	touch(t, filepath.Join(dir, "d", "run2", "sequence-1-tick-100-to-200.mp4"), 10, day.Add(time.Hour))  // recorded again
	touch(t, filepath.Join(dir, "d", "run3", "sequence-1-tick-100-to-200.mp4"), 0, day.Add(2*time.Hour)) // an empty, failed run
	touch(t, filepath.Join(dir, "d", "run3", "sequence-2-tick-999-to-1000.mp4"), 10, day)                // number 2 of another list
	clips := []analytics.Clip{
		{Demo: "d", Round: 1, Sequence: 1, StartTick: 100, EndTick: 200},
		{Demo: "d", Round: 2, Sequence: 2, StartTick: 300, EndTick: 400},
	}
	found, missing, err := Find(dir, clips)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || filepath.Base(filepath.Dir(found[0].Path)) != "run2" {
		t.Errorf("found %+v", found)
	}
	if len(missing) != 1 || missing[0].Round != 2 {
		t.Errorf("clip 2's number matches a file of other ticks, which is not it: missing %+v", missing)
	}
}

func TestEncodeArgsStreamFromTheStart(t *testing.T) {
	args := EncodeArgs("in.mp4", "out.mp4")
	for _, want := range []string{"+faststart", "scale=-2:720", "libx264", "26", "aac"} {
		if !slices.Contains(args, want) {
			t.Errorf("EncodeArgs has no %q: %v", want, args)
		}
	}
	if args[len(args)-1] != "out.mp4" {
		t.Errorf("the output goes last: %v", args)
	}
}

// A clip list's profile survives the trip to clips.json, and only a clip
// recorded with the current profile is fresh: an older one and one that
// never said (a list written before clips carried it) are both stale.
func TestRecordingProfileRoundTripsAndStaleIsNotCurrent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "clips.json")
	list := `{"version":1,"clips":[
		{"demo":"d","round":1,"kinds":["pov"],"steamid":"7","start_tick":1,"end_tick":2,"recording":2},
		{"demo":"d","round":2,"kinds":["pov"],"steamid":"7","start_tick":3,"end_tick":4,"recording":1},
		{"demo":"d","round":3,"kinds":["pov"],"steamid":"7","start_tick":5,"end_tick":6}]}`
	if err := os.WriteFile(path, []byte(list), 0o644); err != nil {
		t.Fatal(err)
	}
	clips, err := ReadClipList(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := []int{clips[0].Recording, clips[1].Recording, clips[2].Recording}; !slices.Equal(got, []int{2, 1, 0}) {
		t.Fatalf("read recordings %v, want [2 1 0]", got)
	}
	var stale []int32
	for _, c := range Stale(clips) {
		stale = append(stale, c.Round)
	}
	if !slices.Equal(stale, []int32{2, 3}) {
		t.Errorf("stale rounds %v, want [2 3]: profile 1 and no profile", stale)
	}

	raw, err := json.Marshal(Merge(List{}, []Clip{{SteamID: "7", Round: 1, Recording: 2}, {SteamID: "7", Round: 3}}))
	if err != nil {
		t.Fatal(err)
	}
	var back List
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if back.Version != 1 || back.Clips[0].Recording != 2 || back.Clips[1].Recording != 0 {
		t.Errorf("clips.json = %s, want version 1 with recording 2 on round 1 and none on round 3", raw)
	}
}
