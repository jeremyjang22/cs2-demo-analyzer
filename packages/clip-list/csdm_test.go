package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/jeremyjang22/cs2-demo-analyzer/packages/analytics"
	"github.com/jeremyjang22/cs2-demo-analyzer/packages/recording"
)

// Each profile writes the job its clips were recorded from. The wanted values
// are the ones read back from D:\nyadt\clips: m0nesy-pov (version 1, Dec 29)
// and m0nesy-pov-nuke (version 2, Dec 31).
func TestWriteCSDMFollowsTheProfile(t *testing.T) {
	clip := analytics.Clip{Demo: "d", TickRate: 64, Round: 1, SteamID: "7", PlayerName: "p", StartTick: 100, EndTick: 228, Sequence: 1}
	for _, tc := range []struct {
		version   int
		deathOnly bool
		cfg       string
	}{
		{1, true, ""},
		{2, false, "csdm_voice_indicator 0"},
	} {
		p, _ := recording.Get(tc.version)
		dir := t.TempDir()
		if err := writeCSDM([]analytics.Clip{clip}, csdmOptions{dir: dir, demoDir: `D:\demos`, ffmpeg: `C:\ff.exe`, profile: p}); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(dir, "d.json"))
		if err != nil {
			t.Fatal(err)
		}
		var got csdmConfig
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if got.RecordingSystem != "CS" || got.Framerate != 60 || got.Width != 1920 || got.Height != 1080 {
			t.Errorf("version %d: job %s at %dx%d/%d fps, want CS at 1920x1080/60", tc.version, got.RecordingSystem, got.Width, got.Height, got.Framerate)
		}
		if f := got.FfmpegSettings; f == nil || f.VideoCodec != "libx264" || f.ConstantRateFactor != 18 || f.CustomExecutableLocation != `C:\ff.exe` {
			t.Errorf("version %d: ffmpeg settings %+v, want libx264 CRF 18 with the given ffmpeg", tc.version, f)
		}
		s := got.Sequences[0]
		if s.ShowOnlyDeathNotices != tc.deathOnly || s.Cfg != tc.cfg {
			t.Errorf("version %d: showOnlyDeathNotices %v, cfg %q; want %v, %q", tc.version, s.ShowOnlyDeathNotices, s.Cfg, tc.deathOnly, tc.cfg)
		}
	}
}
