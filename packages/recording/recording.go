// Package recording names the settings a POV clip is recorded with, as
// numbered profiles, so a published clip says how it was made (#37).
//
// The settings used to live only in the CS Demo Manager jobs clip-list wrote
// on the recording PC, and nothing read them once a clip was recorded. So on
// 2027-01-01 m0NESY's Mirage POV, recorded with the kill feed alone and CS
// Demo Manager's voice box on screen, was published beside a Nuke POV
// recorded with the corrected settings: to the publisher and to the site the
// two sets were the same. A clip now carries its profile's version from the
// clip list to clips.json, and demo-catalog clips refuses one that is not
// Current.
//
// A profile is never edited once clips have been recorded with it: changing
// how clips are recorded is a new version, and Current moves to it, so every
// clip recorded the old way reads as out of date.
package recording

import "fmt"

// Profile is one set of recording settings.
type Profile struct {
	Version int
	// FullHUD keeps CS2's whole HUD, its radar included; off, only the kill
	// feed shows.
	FullHUD bool
	// VoiceBox is CS Demo Manager's "who is talking" box, which its CS2
	// plugin draws at the left middle of the picture. Voices are muted in the
	// recording, so it only covers the picture.
	VoiceBox bool
	// Recorder is CS Demo Manager's recording system: "CS" is CS2's own.
	Recorder      string
	Width, Height int
	FPS           int
	// Codec and CRF are the encode CS Demo Manager makes of the raw frames.
	// libx264 because h264_nvenc ignored the CRF and encoded at about 2 Mbps.
	Codec string
	CRF   int
}

// Profiles are every version, oldest first. Each is what the clips of its
// version were recorded with, read back from their CS Demo Manager jobs in
// D:\nyadt\clips.
var Profiles = []Profile{
	// m0NESY's first Mirage POV, 2026-12-29: before the settings were
	// corrected.
	{Version: 1, FullHUD: false, VoiceBox: true, Recorder: "CS", Width: 1920, Height: 1080, FPS: 60, Codec: "libx264", CRF: 18},
	// 2026-12-31 on: CS2's own HUD is what the player saw, so it is kept
	// (the page's radar overlay is optional on top); the voice box is hidden.
	// The Nuke POV (7b4936ff) and the re-recorded Mirage POV (d4074bb7).
	{Version: 2, FullHUD: true, VoiceBox: false, Recorder: "CS", Width: 1920, Height: 1080, FPS: 60, Codec: "libx264", CRF: 18},
}

// Current is the version new clips are recorded with, and the only one
// published without saying so.
const Current = 2

// Get is a version's profile.
func Get(version int) (Profile, bool) {
	for _, p := range Profiles {
		if p.Version == version {
			return p, true
		}
	}
	return Profile{}, false
}

// Describe says what a clip's version means, the unknown ones included: 0 is
// a clip whose list did not record a profile, because it was written before
// clips carried one or without CS Demo Manager jobs.
func Describe(version int) string {
	p, ok := Get(version)
	switch {
	case version == 0:
		return "no recording profile: recorded before clips carried one, or from a list written without -csdm"
	case !ok:
		return fmt.Sprintf("recording profile %d, which this build does not know", version)
	}
	hud, voice := "kill feed only", "voice box on"
	if p.FullHUD {
		hud = "full HUD"
	}
	if !p.VoiceBox {
		voice = "voice box off"
	}
	s := fmt.Sprintf("recording profile %d: %s, %s, %dx%d at %d fps, %s CRF %d", p.Version, hud, voice, p.Width, p.Height, p.FPS, p.Codec, p.CRF)
	if p.Version != Current {
		s += fmt.Sprintf(" (out of date: current is %d)", Current)
	}
	return s
}
