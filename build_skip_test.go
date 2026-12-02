package goffmpeg

import "testing"

// needVideo skips a test in the audio-only build (goffmpeg_novideo), which
// decodes no video (#128).
func needVideo(t *testing.T) {
	t.Helper()
	if testCodecSet == "audio" {
		t.Skip("the audio-only build has no video")
	}
}

// needAVDevice skips a test in the audio-only build, which has no libavdevice:
// every device call answers "built without libavdevice" there (#128).
func needAVDevice(t *testing.T) {
	t.Helper()
	if testCodecSet == "audio" {
		t.Skip("the audio-only build has no libavdevice")
	}
}

// The helpers skip in the audio-only build and nowhere else: a helper that
// always skipped would turn every test that calls it into a silent skip.
func TestBuildSkipsOnlyTheAudioSet(t *testing.T) {
	for name, need := range map[string]func(*testing.T){"needVideo": needVideo, "needAVDevice": needAVDevice} {
		var skipped bool
		t.Run(name, func(t *testing.T) {
			defer func() { skipped = t.Skipped() }()
			need(t)
		})
		if want := testCodecSet == "audio"; skipped != want {
			t.Errorf("%s skipped = %v in the %s build, want %v", name, skipped, testCodecSet, want)
		}
	}
}
