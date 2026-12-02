//go:build cgo

package goffmpeg

import (
	"fmt"
	"math/rand/v2"
	"runtime"
	"strings"
	"testing"
)

// irClips are testdata/skip's x264 intra refresh: a recovery point every 1.2
// to 1.4 s, which x264 marks as a keyframe, in three containers.
var irClips = []string{"testdata/skip/ir.ts", "testdata/skip/ir.mkv", "testdata/skip/ir.mp4"}

// When irClips' recovery pictures are, after their first picture: the first
// picture each keyframe gives, the 10th reference picture after it, as its
// recovery_frame_cnt says. Its first keyframe is an IDR picture, which needs
// none. The others are at 1.4, 2.8, 4, 5.3, 6.5, 7.7, 9.1 and 10.3 s, so the
// one at 2.8 s is right only after the next; the one at 11.6 s is not right
// before the end. They were read with ffmpeg's trace_headers bitstream
// filter, and the decoder gives out the same.
var irRecovery = []float64{0, 2.6, 4.2, 5.6, 6.6, 8.0, 8.9, 10.6, 11.9}

// checkFromTarget checks the pictures got, given out after a seek or a skip to
// target, against video, those of a decode from the start: the first is the
// last recovery picture at or before target, and each is as it was.
func checkFromTarget(t *testing.T, what string, target float64, got, video []skipFrame) {
	t.Helper()
	// A phone's own decoders are not bit for bit the same after a flush.
	phone := runtime.GOOS == "android" || runtime.GOOS == "ios"
	if len(got) == 0 {
		t.Errorf("%s: no pictures", what)
		return
	}
	first := got[0].at
	if first > max(target, video[0].at)+1e-3 {
		t.Errorf("%s: pictures from %.3f, past it", what, first)
		return
	}
	want := video[0].at
	for _, r := range irRecovery {
		if video[0].at+r <= target+1e-3 {
			want = video[0].at + r
		}
	}
	if first < want-1e-3 {
		t.Errorf("%s: pictures from %.3f; want the last recovery picture, %.3f", what, first, want)
	}
	start := 0
	for start < len(video) && video[start].at < first-1e-3 {
		start++
	}
	if len(got) > len(video)-start {
		t.Errorf("%s: %d pictures of the %d from %.3f", what, len(got), len(video)-start, first)
		return
	}
	for j, f := range got {
		w := video[start+j]
		if phone {
			f.sum, w.sum = 0, 0
		}
		if !f.same(w) {
			t.Errorf("%s: picture %d is at %v (%x); want %v (%x)", what, j, f.at, f.sum, w.at, w.sum)
			return
		}
	}
}

// skipWhereNoRecoveryStart skips where dec's video decoder gives no picture
// after a seek to a recovery point that is not an IDR picture (#136):
// Android's software H.264 decoder, c2.android.avc, on the emulator and on a
// moto g power 2024 (Android 15), and the emulator's hardware decoder,
// c2.goldfish.h264, which fails at the first packet. Each decodes the stream
// from its start and after a seek to its IDR picture; a phone's hardware
// decoder (the moto's MediaTek) decodes these seeks. Called after the decode
// from the start, which on the emulator can fall back from one to the other.
func skipWhereNoRecoveryStart(t *testing.T, dec IDecoder) {
	t.Helper()
	if runtime.GOOS != "android" {
		return
	}
	name := dec.(interface{ videoDecoder() string }).videoDecoder()
	switch {
	case strings.Contains(name, "c2.android.avc"):
		t.Skipf("%s gives no picture after a seek to a recovery point (#136)", name)
	case androidEmulator():
		t.Skipf("the emulator's H.264 decoder, c2.goldfish.h264 (%s), fails after a seek to a recovery point (#136)", name)
	}
}

// pictures decodes on from where dec is, and gives out the pictures up to
// until.
func pictures(t *testing.T, dec IDecoder, until float64) (out []skipFrame) {
	t.Helper()
	for {
		f, ok := nextFrame(t, dec)
		if !ok {
			return out
		}
		if f.media != MediaTypeVideo {
			continue
		}
		out = append(out, f)
		if f.at > until {
			return out
		}
	}
}

// TestSeekToARecoveryPoint pins #119: a keyframe in H.264 can be a recovery
// point, whose pictures the decoder gives out only from the one its
// recovery_frame_cnt counts on to, about a keyframe interval later. A seek
// gives pictures from its target on, landing a keyframe further back where it
// takes that, in every container. Before, it landed on the last keyframe, and
// in 41 of 45 seeks the first picture was past the target.
func TestSeekToARecoveryPoint(t *testing.T) {
	for _, path := range irClips {
		t.Run(path, func(t *testing.T) {
			dec := openSkipTest(t, path)
			video := framesOf(restOf(t, dec), MediaTypeVideo)
			skipWhereNoRecoveryStart(t, dec)
			base, last := video[0].at, video[len(video)-1].at
			var targets []float64
			for at := base + 0.05; at < last; at += 0.13 {
				targets = append(targets, at)
			}
			rand.New(rand.NewPCG(1, 1)).Shuffle(len(targets), func(i, j int) {
				targets[i], targets[j] = targets[j], targets[i]
			})
			for _, target := range targets {
				what := fmt.Sprintf("Seek(%.3f)", target)
				if err := dec.Seek(target); err != nil {
					t.Fatalf("%s: %v", what, err)
				}
				checkFromTarget(t, what, target, pictures(t, dec, target+0.5), video)
			}
		})
	}
}

// SkipTo gives pictures from its target on in the same streams.
func TestSkipToARecoveryPoint(t *testing.T) {
	for _, path := range irClips {
		t.Run(path, func(t *testing.T) {
			dec := openSkipTest(t, path)
			video := framesOf(restOf(t, dec), MediaTypeVideo)
			skipWhereNoRecoveryStart(t, dec)
			base, last := video[0].at, video[len(video)-1].at
			for at := base + 0.05; at < last; at += 0.37 {
				what := fmt.Sprintf("Seek(0), then SkipTo(%.3f)", at)
				if err := dec.Seek(0); err != nil {
					t.Fatal(err)
				}
				if err := dec.SkipTo(at); err != nil {
					t.Fatalf("%s: %v", what, err)
				}
				checkFromTarget(t, what, at, pictures(t, dec, at+0.5), video)
			}
		})
	}
}

// FFmpeg's h264 gives out no picture of a recovery point's before its recovery
// picture, and MediaCodec does: after a seek, a phone showed partly drawn
// pictures for 1.4 to 1.8 s, from the keyframe the seek went back to (#132).
// The bridge drops those. GOFFMPEG_TEST_SHOW_ALL=1 makes FFmpeg's h264 give
// them out too (AV_CODEC_FLAG2_SHOW_ALL), so that is checked here on the
// desktop as well.
func TestRecoveryPointShowingEveryPicture(t *testing.T) {
	t.Setenv("GOFFMPEG_TEST_SHOW_ALL", "1")
	t.Run("Seek", TestSeekToARecoveryPoint)
	t.Run("SkipTo", TestSkipToARecoveryPoint)
}
