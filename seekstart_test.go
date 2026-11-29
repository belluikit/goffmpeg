//go:build cgo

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
	var out []int16
	for {
		mt, err := dec.Next()
		if err != nil {
			t.Fatalf("Next: %v", err)
		}
		if mt == MediaTypeNone {
			return out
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
// The clips here decode to the same samples either way, within 16 (0.05% of
// full scale): a flushed AAC decoder is not quite a fresh one, and
// sample.mp4's first frame differs by up to 8. The bug differed by thousands.
// HE-AAC, Opus and WebM audio differ by more, for reasons of their own (#109).
func TestSeekToTheStartDecodesWhatOpeningDoes(t *testing.T) {
	for _, path := range []string{
		"testdata/sample_51.m4a", // AAC in MP4, FFmpeg's: the case #108 is about
		"testdata/aac/lc.m4a",    // AAC in M4A, Apple's
		"testdata/aac/lc.aac",    // ADTS
		"testdata/sample.mp4",    // H.264 with AAC: the seek goes by the video's keyframe
		"testdata/sample_cover.mp3",
		"testdata/sample.wav",
	} {
		dec, err := Open(path)
		if errors.Is(err, ErrUnrecognizedInput) {
			continue // not in the loaded codec set
		}
		if err != nil {
			t.Fatalf("%s: Open: %v", path, err)
		}
		opened := decodeAllAudio(t, dec)
		if err := dec.Seek(0); err != nil {
			t.Fatalf("%s: Seek(0): %v", path, err)
		}
		if p := dec.Position(); p != 0 {
			t.Errorf("%s: Position %v after Seek(0)", path, p)
		}
		again := decodeAllAudio(t, dec)
		info := dec.AudioInfo()
		dec.Close()
		if len(again) != len(opened) {
			t.Errorf("%s: %d samples after Seek(0), %d from the open", path, len(again), len(opened))
			continue
		}
		// The first second: where a seek to the start went wrong. (The last
		// samples of sample.mp4 differ by up to 17 after any second pass,
		// fix or not: #109.)
		second := min(len(opened), info.SampleRate*max(1, info.Channels))
		for i := range opened[:second] {
			if d := int(again[i]) - int(opened[i]); d > 16 || d < -16 {
				t.Errorf("%s: sample %d is %d after Seek(0), %d from the open", path, i, again[i], opened[i])
				break
			}
		}
	}
}
