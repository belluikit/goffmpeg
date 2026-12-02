package goffmpeg

import (
	"encoding/binary"
	"errors"
	"testing"
)

// decodeAllAudio decodes dec's audio from where it is to the end, as 16-bit
// samples, all channels.
func decodeAllAudio(t *testing.T, dec IDecoder) []int16 {
	t.Helper()
	out, _ := decodeStart(t, dec)
	return out
}

// decodeStart decodes dec from where it is to the end: its audio as 16-bit
// samples, all channels, and how many video frames it had.
func decodeStart(t *testing.T, dec IDecoder) (out []int16, frames int) {
	t.Helper()
	for {
		mt, err := dec.Next()
		if err != nil {
			t.Fatalf("Next: %v", err)
		}
		if mt == MediaTypeNone {
			return out, frames
		}
		if mt == MediaTypeVideo {
			frames++
		}
		if mt != MediaTypeAudio {
			continue
		}
		b, err := dec.GetAudio()
		if err != nil {
			t.Fatalf("GetAudio: %v", err)
		}
		for i := 0; i+1 < len(b); i += 2 {
			out = append(out, int16(binary.LittleEndian.Uint16(b[i:])))
		}
	}
}

// TestSeekToTheStartDecodesWhatOpeningDoes pins #108: Seek(0) goes back to the
// stream's first packet, so decoding after it gives the samples a decode from
// the open gives. For AAC in an MP4 that FFmpeg wrote, the first packet is the
// encoder's priming, stamped before 0 and dropped through the edit list once
// decoded; a seek to 0 landed on the packet after it, and the first frame
// came out with nothing to overlap, faded in. Measured on sample_51.m4a, the
// first 8192 samples differed by up to 4102 after Seek(0); on an FFmpeg-made
// M4A of noise (bellui's layer_aac.m4a), its first 10 ms correlated with the
// decode from the open at 0.000, and at 0.978 with the fix (the rest is the
// AAC decoder's random noise fill).
//
// And #109, three more ways a seek to the start came back different:
//   - Opus played its pre-skip: a fresh decoder skips it, a flushed one did
//     not, so after the seek the stream was 312 samples longer and started
//     that much early.
//   - WebM, seeking by its video, dropped the audio packet stamped before 0,
//     so its audio was 648 samples shorter and off by 101.
//   - HE-AAC's first 10 ms differed (correlation 0.30): a flushed decoder is
//     not a fresh one. So, by less, was every AAC clip: sample.mp4 by up to 8
//     at its start and 17 at its end.
//
// And #140: the phones' own AAC decoders were flushed, not opened again, and
// on the moto sample.mp4 came out with 12% of its samples off, by up to 15.
//
// The check is exact, over the whole of each clip, and the video frames are
// counted too: seeking by the audio must not cost a video its first frames.
// It runs on both backends: under purego it checks the published
// libgoffmpeg, which has the fix from goffmpeg-libs v0.10.1.
func TestSeekToTheStartDecodesWhatOpeningDoes(t *testing.T) {
	for _, path := range []string{
		"testdata/sample_51.m4a", // AAC in MP4, FFmpeg's: the case #108 is about
		"testdata/aac/lc.m4a",    // AAC in M4A, Apple's
		"testdata/aac/lc.aac",    // ADTS
		"testdata/sample.mp4",    // H.264 with AAC: the seek goes by the video's keyframe
		"testdata/sample_cover.mp3",
		"testdata/sample.wav",
		"testdata/sample.opus",     // Ogg Opus: its pre-skip after the seek (#109)
		"testdata/sample_vp9.webm", // WebM with Opus: its first packet, stamped before 0 (#109)
		"testdata/aac/he.m4a",      // HE-AAC: the decoder's state (#109)
		"testdata/aac/hev2.m4a",
		"testdata/aac/he.aac",
	} {
		dec, err := Open(path)
		if errors.Is(err, ErrUnrecognizedInput) {
			continue // not in the loaded codec set
		}
		if err != nil {
			t.Fatalf("%s: Open: %v", path, err)
		}
		opened, openedFrames := decodeStart(t, dec)
		if err := dec.Seek(0); err != nil {
			t.Fatalf("%s: Seek(0): %v", path, err)
		}
		if p := dec.Position(); p != 0 {
			t.Errorf("%s: Position %v after Seek(0)", path, p)
		}
		again, againFrames := decodeStart(t, dec)
		dec.Close()
		t.Logf("%s: %d samples and %d video frames from the open, %d and %d after Seek(0)",
			path, len(opened), openedFrames, len(again), againFrames)
		if againFrames != openedFrames {
			t.Errorf("%s: %d video frames after Seek(0), %d from the open", path, againFrames, openedFrames)
		}
		if len(again) != len(opened) {
			t.Errorf("%s: %d samples after Seek(0), %d from the open", path, len(again), len(opened))
			continue
		}
		for i := range opened {
			if again[i] != opened[i] {
				t.Errorf("%s: sample %d is %d after Seek(0), %d from the open", path, i, again[i], opened[i])
				break
			}
		}
	}
}
