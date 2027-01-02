package recording

import (
	"strings"
	"testing"
)

// Versions only grow, each once, and Current is one of them: a version is
// what its clips were recorded with, so reusing or reordering one would
// relabel clips already published.
func TestProfilesAreOrderedAndCurrentExists(t *testing.T) {
	for i, p := range Profiles {
		if p.Version != i+1 {
			t.Errorf("Profiles[%d] is version %d, want %d", i, p.Version, i+1)
		}
	}
	if _, ok := Get(Current); !ok {
		t.Fatalf("Current %d is not a profile", Current)
	}
	if Profiles[len(Profiles)-1].Version != Current {
		t.Errorf("Current is %d, but the newest profile is %d", Current, Profiles[len(Profiles)-1].Version)
	}
}

// The two versions are the settings read back from the recorded jobs:
// m0nesy-pov (Dec 29) and m0nesy-pov-nuke / m0nesy-pov-mirage-hud.
func TestProfilesMatchTheRecordedJobs(t *testing.T) {
	v1, _ := Get(1)
	v2, _ := Get(2)
	if v1.FullHUD || !v1.VoiceBox {
		t.Errorf("version 1 = %+v, want kill feed only with the voice box", v1)
	}
	if !v2.FullHUD || v2.VoiceBox {
		t.Errorf("version 2 = %+v, want the full HUD without the voice box", v2)
	}
	for _, p := range []Profile{v1, v2} {
		if p.Width != 1920 || p.Height != 1080 || p.FPS != 60 || p.Codec != "libx264" || p.CRF != 18 || p.Recorder != "CS" {
			t.Errorf("version %d = %+v, want CS at 1920x1080, 60 fps, libx264 CRF 18", p.Version, p)
		}
	}
}

func TestDescribe(t *testing.T) {
	for v, want := range map[int]string{
		0:  "no recording profile",
		1:  "out of date: current is 2",
		2:  "full HUD, voice box off",
		99: "does not know",
	} {
		if got := Describe(v); !strings.Contains(got, want) {
			t.Errorf("Describe(%d) = %q, want it to say %q", v, got, want)
		}
	}
	if strings.Contains(Describe(Current), "out of date") {
		t.Errorf("Describe(Current) = %q, says out of date", Describe(Current))
	}
}
