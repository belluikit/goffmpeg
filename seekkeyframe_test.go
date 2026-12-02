//go:build cgo

package goffmpeg

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"runtime"
	"testing"
)

// openSkipTest opens path by its name, or skips the test where the codec set
// has no demuxer or no video decoder for it.
func openSkipTest(t *testing.T, path string) IDecoder {
	t.Helper()
	if testCodecSet == "audio" {
		t.Skip("the audio set has no video")
	}
	dec, err := Open(path)
	if errors.Is(err, ErrUnrecognizedInput) {
		t.Skip("not in the loaded codec set")
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dec.Close)
	if vi := dec.VideoInfo(); vi.MissingDecoder != "" {
		t.Skipf("no %s decoder in the loaded codec set", vi.MissingDecoder)
	}
	return dec
}

// restOf decodes dec from where it is to the end.
func restOf(t *testing.T, dec IDecoder) (out []skipFrame) {
	t.Helper()
	for {
		f, ok := nextFrame(t, dec)
		if !ok {
			return out
		}
		out = append(out, f)
	}
}

// TestSeekLandsOnAKeyframe pins #118: in an MPEG-TS and an MPEG-PS, a seek
// gives out the pictures from the last keyframe at or before its target, each
// as it is when decoding from the start, and the audio from before the target
// on; and Seek(0) gives out all of them. FFmpeg's seek takes every packet in
// those for a keyframe and landed between two, so the pictures up to the next
// were lost.
func TestSeekLandsOnAKeyframe(t *testing.T) {
	// A phone's own decoders are not bit for bit the same after a flush.
	phone := runtime.GOOS == "android" || runtime.GOOS == "ios"
	for _, c := range []struct {
		path   string
		gop    float64 // seconds between keyframes
		slack  float64 // how far past a keyframe a target may still start at the one before
		reader bool
	}{
		{path: "testdata/skip/sample.ts", gop: 1},
		{path: "testdata/skip/sample.ts", gop: 1, reader: true},
		{path: "testdata/skip/wrap.ts", gop: 1}, // its first timestamp is below 0
		{path: "testdata/skip/late.ts", gop: 1}, // its audio is first in the file
		{path: "testdata/skip/gop5.ts", gop: 5}, // no keyframe in the first 2 s looked at
		// Its keyframes have no presentation time, so are known only roughly.
		{path: "testdata/skip/gop5.mpg", gop: 5, slack: 1.2},
	} {
		name := c.path
		if c.reader {
			name += " through a reader"
		}
		t.Run(name, func(t *testing.T) {
			dec := openSkipTest(t, c.path)
			if c.reader {
				f, err := os.Open(c.path)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { f.Close() })
				if dec, err = OpenReader(f); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(dec.Close)
			}
			ref := restOf(t, dec)
			video, audio := framesOf(ref, MediaTypeVideo), framesOf(ref, MediaTypeAudio)
			base, last := video[0].at, 0.0
			for _, f := range video {
				last = max(last, f.at) // the last picture of the MPEG-PS has no time, and so 0
			}

			targets := []float64{0, -1, base - 0.1, base - 0.01, base, last}
			for at := base; at < last; at += 0.07 {
				targets = append(targets, at)
			}
			rand.New(rand.NewPCG(1, 1)).Shuffle(len(targets), func(i, j int) { // back and forth
				targets[i], targets[j] = targets[j], targets[i]
			})
			for i, target := range targets {
				what := fmt.Sprintf("Seek(%.3f)", target)
				if err := dec.Seek(target); err != nil {
					t.Fatalf("%s: %v", what, err)
				}
				if p := dec.Position(); p != max(0, target) {
					t.Errorf("%s: position %v", what, p)
				}
				if target <= 0 {
					target = math.Inf(-1) // the file's start, whatever its time
				}
				// Every third goes on mid-stream rather than from the end.
				var got []skipFrame
				if i%3 == 0 {
					for range 12 {
						if f, ok := nextFrame(t, dec); ok {
							got = append(got, f)
						}
					}
				} else {
					got = restOf(t, dec)
				}
				gotVideo, gotAudio := framesOf(got, MediaTypeVideo), framesOf(got, MediaTypeAudio)

				if len(gotVideo) == 0 {
					if i%3 != 0 {
						t.Errorf("%s: no pictures", what)
					}
				} else {
					start := 0
					for start < len(video) && video[start].at < gotVideo[0].at-1e-3 {
						start++
					}
					if first := gotVideo[0].at; first > max(target, base)+1e-3 {
						t.Errorf("%s: pictures from %.3f, past it", what, first)
					} else if n := math.Floor((max(target-c.slack, base)-base)/c.gop + 1e-6); first < base+n*c.gop-c.slack-1e-3 {
						t.Errorf("%s: pictures from %.3f; want the last keyframe, %.3f", what, first, base+n*c.gop)
					}
					if len(gotVideo) > len(video)-start || (i%3 != 0 && len(gotVideo) != len(video)-start) {
						t.Errorf("%s: %d pictures of the %d from %.3f", what, len(gotVideo), len(video)-start, gotVideo[0].at)
					} else {
						for j, f := range gotVideo {
							w := video[start+j]
							if phone {
								f.sum, w.sum = 0, 0
							}
							if !f.same(w) {
								t.Errorf("%s: picture %d is at %v (%x); want %v (%x)", what, j, f.at, f.sum, w.at, w.sum)
								break
							}
						}
					}
				}

				if len(audio) == 0 || i%3 == 0 {
					continue
				}
				if len(gotAudio) == 0 {
					if target < audio[len(audio)-1].at {
						t.Errorf("%s: no audio", what)
					}
					continue
				}
				if first := gotAudio[0].at; first > max(target, audio[0].at)+1e-3 {
					t.Errorf("%s: audio from %.3f, past it", what, first)
				} else if target-1.2 > audio[0].at && first < target-1.2 {
					t.Errorf("%s: audio from %.3f, long before it", what, first)
				}
				if len(gotAudio) > len(audio) {
					t.Errorf("%s: %d audio frames of %d", what, len(gotAudio), len(audio))
					continue
				}
				for j, f := range gotAudio {
					w := audio[len(audio)-len(gotAudio)+j]
					if !f.same(w) || (j >= 3 && f.soundsLike(w) < 0.9) {
						t.Errorf("%s: audio frame %d is at %v; want %v (correlation %.3f)", what, j, f.at, w.at, f.soundsLike(w))
						break
					}
				}
				if math.IsInf(target, -1) && len(gotAudio) != len(audio) {
					t.Errorf("%s: %d audio frames of %d", what, len(gotAudio), len(audio))
				}
			}
		})
	}
}

// Seek(0) in an MPEG-TS gives the samples the open did, and every picture, as
// TestSeekToTheStartDecodesWhatOpeningDoes has it for other formats. That one
// runs on the published libgoffmpeg too.
func TestSeekToTheStartOfATS(t *testing.T) {
	dec := openSkipTest(t, "testdata/skip/sample.ts")
	opened, openedFrames := decodeStart(t, dec)
	if err := dec.Seek(0); err != nil {
		t.Fatal(err)
	}
	again, againFrames := decodeStart(t, dec)
	t.Logf("%d samples and %d pictures from the open, %d and %d after Seek(0)", len(opened), openedFrames, len(again), againFrames)
	if againFrames != openedFrames || openedFrames == 0 {
		t.Errorf("%d pictures after Seek(0), %d from the open", againFrames, openedFrames)
	}
	if len(again) != len(opened) || len(opened) == 0 {
		t.Fatalf("%d samples after Seek(0), %d from the open", len(again), len(opened))
	}
	if runtime.GOOS == "android" || runtime.GOOS == "ios" {
		return // flushed, not opened again (reopen_audio)
	}
	for i := range opened {
		if again[i] != opened[i] {
			t.Fatalf("sample %d is %d after Seek(0), %d from the open", i, again[i], opened[i])
		}
	}
}

// Where the video has ended long before the target, a seek lands by the audio,
// and gives no picture: it does not go back to the video's last keyframe, as
// it does where the video goes on to the target (#130). The clip's video ends
// at 3.6 s, and its audio starts at 601.4 s.
func TestSeekPastTheVideo(t *testing.T) {
	dec := openSkipTest(t, "testdata/skip/gap.ts")
	for _, target := range []float64{603, 605, 602} {
		if err := dec.Seek(target); err != nil {
			t.Fatalf("Seek(%v): %v", target, err)
		}
		pictures := 0
		f, ok := nextFrame(t, dec)
		for ok && f.media != MediaTypeAudio {
			pictures++
			f, ok = nextFrame(t, dec)
		}
		if pictures > 0 {
			t.Errorf("Seek(%v): %d pictures; want none", target, pictures)
		}
		if !ok || f.at > target || f.at < target-1.2 {
			t.Errorf("Seek(%v): audio from %v (%v); want up to a second before it", target, f.at, ok)
		}
	}
	// And back to the pictures.
	if err := dec.Seek(0); err != nil {
		t.Fatal(err)
	}
	if n := len(framesOf(restOf(t, dec), MediaTypeVideo)); n != 20 {
		t.Errorf("%d pictures after Seek(0); want 20", n)
	}
}

// SkipTo after a seek goes on from the keyframe it landed on, or says that the
// position is behind it.
func TestSkipToAfterSeek(t *testing.T) {
	dec := openSkipTest(t, "testdata/skip/gop5.ts")
	if err := dec.Seek(8); err != nil { // the keyframe at 6.6
		t.Fatal(err)
	}
	if err := dec.SkipTo(3); !errors.Is(err, ErrSkipPassed) {
		t.Errorf("SkipTo(3) after Seek(8): %v; want ErrSkipPassed", err)
	}
	if err := dec.SkipTo(12); err != nil { // the keyframe at 11.6
		t.Fatal(err)
	}
	for f, ok := nextFrame(t, dec); ; f, ok = nextFrame(t, dec) {
		if !ok {
			t.Fatal("no picture after SkipTo(12)")
		}
		if f.media == MediaTypeVideo {
			if math.Abs(f.at-11.6) > 1e-3 {
				t.Errorf("pictures from %v after SkipTo(12); want 11.6", f.at)
			}
			return
		}
	}
}

// Where the timestamps start over, as in two files joined, a seek that lands in
// the first does not read on into the second, whose keyframes are not on the
// way to its target. The clip is 100 pictures, at 25 a second from 1.48 s.
func TestSeekInASplicedTS(t *testing.T) {
	openSkipTest(t, "testdata/skip/sample.ts")
	data, err := os.ReadFile("testdata/skip/sample.ts")
	if err != nil {
		t.Fatal(err)
	}
	dec, err := OpenReader(bytes.NewReader(append(bytes.Clone(data), data...)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dec.Close)
	for _, c := range []struct {
		target, from float64
		pictures     int
	}{{2, 1.48, 200}, {4, 3.48, 150}, {5, 4.48, 125}, {5.4, 4.48, 125}, {5.6, 4.48, 125}} {
		if err := dec.Seek(c.target); err != nil {
			t.Fatal(err)
		}
		v := framesOf(restOf(t, dec), MediaTypeVideo)
		if len(v) != c.pictures || math.Abs(v[0].at-c.from) > 1e-3 {
			t.Errorf("Seek(%v): %d pictures from %.3f; want %d from %.3f", c.target, len(v), v[0].at, c.pictures, c.from)
		}
	}
}

// In an input that cannot seek, a seek is still an error.
func TestSeekForwardOnlyTS(t *testing.T) {
	openSkipTest(t, "testdata/skip/sample.ts")
	data, err := os.ReadFile("testdata/skip/sample.ts")
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []float64{1.6, 4} {
		dec := forwardDecoder(t, data)
		for range 150 {
			nextFrame(t, dec)
		}
		if err := dec.Seek(target); err == nil {
			t.Errorf("Seek(%v) reported no error", target)
		}
	}
}

// Where the last keyframe is further back than seek_keyframe looks at first,
// and the video goes on to the target, a seek lands on that keyframe, as one
// in Matroska and MP4 does (#130). It used to take the video for ended and seek
// by the audio, and gave no picture. The clip's only keyframe is its first
// picture, at 1.4 s, of one a second to 620.4 s; its audio is over its first 3 s
// and its last 40 s.
func TestSeekToAKeyframeFarBack(t *testing.T) {
	dec := openSkipTest(t, "testdata/skip/onekey.ts")
	ref := restOf(t, dec)
	video, audio := framesOf(ref, MediaTypeVideo), framesOf(ref, MediaTypeAudio)
	if len(video) != 620 || len(audio) == 0 {
		t.Fatalf("%d pictures and %d audio frames from the start; want 620 and some", len(video), len(audio))
	}
	for _, target := range []float64{600, 515, 530.5, 10, 590} {
		if err := dec.Seek(target); err != nil {
			t.Fatalf("Seek(%v): %v", target, err)
		}
		got := restOf(t, dec)
		gotVideo, gotAudio := framesOf(got, MediaTypeVideo), framesOf(got, MediaTypeAudio)
		if len(gotVideo) != len(video) {
			t.Errorf("Seek(%v): %d pictures; want the %d from the keyframe", target, len(gotVideo), len(video))
		} else if !gotVideo[0].same(video[0]) || !gotVideo[len(gotVideo)-1].same(video[len(video)-1]) {
			t.Errorf("Seek(%v): pictures from %v to %v; want them as from the start", target, gotVideo[0].at, gotVideo[len(gotVideo)-1].at)
		}
		// The audio has a gap, from 4.6 s to 581.3 s: one in it comes after.
		next := 0
		for next < len(audio) && audio[next].at < target-1.2 {
			next++
		}
		if len(gotAudio) == 0 {
			t.Errorf("Seek(%v): no audio", target)
		} else if first := gotAudio[0].at; first > max(target, audio[next].at)+1e-3 || first < target-1.2 {
			t.Errorf("Seek(%v): audio from %.3f; want up to a second before it, or the next, at %.3f", target, first, audio[next].at)
		}
	}
}
