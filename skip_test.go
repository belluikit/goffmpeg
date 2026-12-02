//go:build cgo

package goffmpeg

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"io"
	"math"
	"os"
	"runtime"
	"testing"
)

// skipFrame is a decoded frame, to find in the decode from the start.
type skipFrame struct {
	media MediaType
	at    float64
	end   float64 // an audio frame's
	sum   uint32
	pcm   []byte // an audio frame's
}

// same is true of the same frame: a picture to the bit, and audio to the sample
// count and time. How it sounds is soundsLike's.
func (f skipFrame) same(g skipFrame) bool {
	return f.media == g.media && math.Abs(f.at-g.at) < 1e-3 && f.sum == g.sum && len(f.pcm) == len(g.pcm)
}

// soundsLike correlates two audio frames. A decoder is not bit for bit the same
// after a flush, AAC's noise substitution above all.
func (f skipFrame) soundsLike(g skipFrame) float64 {
	var s, ef, eg float64
	for i := 0; i+1 < min(len(f.pcm), len(g.pcm)); i += 2 {
		a, b := float64(int16(binary.LittleEndian.Uint16(f.pcm[i:]))), float64(int16(binary.LittleEndian.Uint16(g.pcm[i:])))
		s += a * b
		ef += a * a
		eg += b * b
	}
	return (s + 1) / (math.Sqrt(ef*eg) + 1)
}

// nextFrame decodes one frame of dec, or ok is false at the end.
func nextFrame(t *testing.T, dec IDecoder) (f skipFrame, ok bool) {
	t.Helper()
	mt, err := dec.Next()
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	f = skipFrame{media: mt, at: dec.Position()}
	switch mt {
	case MediaTypeVideo:
		vi := dec.VideoInfo()
		img := image.NewRGBA(image.Rect(0, 0, vi.Width, vi.Height))
		if err := dec.GetRGBA(img); err != nil {
			t.Fatalf("GetRGBA: %v", err)
		}
		f.sum = crc32.ChecksumIEEE(img.Pix)
	case MediaTypeAudio:
		pcm, err := dec.GetAudio()
		if err != nil {
			t.Fatalf("GetAudio: %v", err)
		}
		ai := dec.AudioInfo()
		f.end = f.at + float64(len(pcm)/2/ai.Channels)/float64(ai.SampleRate)
		f.pcm = bytes.Clone(pcm)
	default:
		return f, false
	}
	return f, true
}

// forwardDecoder opens data through a reader that cannot seek.
func forwardDecoder(t *testing.T, data []byte) IDecoder {
	t.Helper()
	dec := openForward(t, data)
	t.Cleanup(dec.Close)
	return dec
}

// openForward is forwardDecoder for a caller that closes it.
func openForward(t *testing.T, data []byte) IDecoder {
	t.Helper()
	dec, err := OpenReader(struct{ io.Reader }{bytes.NewReader(data)})
	if err != nil {
		t.Fatal(err)
	}
	return dec
}

func framesOf(fs []skipFrame, media MediaType) []skipFrame {
	var out []skipFrame
	for _, f := range fs {
		if f.media == media {
			out = append(out, f)
		}
	}
	return out
}

// TestSkipTo: what a skip leaves Next to decode is a stretch of the decode
// from the start that ends where that does. Its video starts at the last
// keyframe at or before the position, or goes on from where it was; its audio
// starts at most a second and a frame before it, with no gap.
func TestSkipTo(t *testing.T) {
	// A phone's own decoders are not bit for bit the same after a flush.
	phone := runtime.GOOS == "android" || runtime.GOOS == "ios"
	for _, c := range []struct {
		path string
		gop  float64 // seconds between keyframes; 0 for no video
	}{
		{"testdata/sample_stream.mp4", 1},
		{"testdata/skip/frag.mp4", 1},
		{"testdata/skip/sample.mkv", 1},
		{"testdata/skip/sample.ts", 1},
		{"testdata/sample_vp9.webm", 0.4},
		{"testdata/aac/lc.aac", 0},
		{"testdata/sample.opus", 0},
		{"testdata/sample.wav", 0},
	} {
		t.Run(c.path, func(t *testing.T) {
			if c.gop > 0 {
				if testCodecSet == "audio" {
					t.Skip("the audio set has no video")
				}
			}
			data, err := os.ReadFile(c.path)
			if err != nil {
				t.Fatal(err)
			}
			var ref []skipFrame
			for dec := forwardDecoder(t, data); ; {
				f, ok := nextFrame(t, dec)
				if !ok {
					break
				}
				ref = append(ref, f)
			}
			refVideo, refAudio := framesOf(ref, MediaTypeVideo), framesOf(ref, MediaTypeAudio)
			// Every clip here has audio. A decode that gave none, as a TS
			// did on Android (#131), says so rather than index past it.
			if len(refAudio) == 0 {
				t.Fatalf("the decode from the start gave %d frames and no audio", len(ref))
			}
			// Nor pictures, where it has video: a decoder that failed to
			// start, as one did on the emulator (#132).
			if c.gop > 0 && len(refVideo) == 0 {
				t.Fatalf("the decode from the start gave %d frames and no picture", len(ref))
			}
			base := ref[0].at
			if len(refVideo) > 0 {
				base = refVideo[0].at
			}
			last := ref[len(ref)-1].at

			landed, passed := 0, 0
			// Each target's decoder is closed when the next opens, not when
			// the test ends: the 136 that a 4 s clip opens were more than the
			// emulator could hold open at once (#139).
			var open IDecoder
			defer func() {
				if open != nil {
					open.Close()
				}
			}()
			for _, before := range []int{0, 1, 12, 60, len(ref) * 2 / 3} {
				for at := 0.0; base+at < last+0.5; at += 0.17 {
					target := base + at
					name := fmt.Sprintf("after %d frames, to %.2f", before, target)
					if open != nil {
						open.Close()
					}
					dec := openForward(t, data)
					open = dec
					var out []skipFrame
					for range before {
						f, ok := nextFrame(t, dec)
						if !ok {
							break
						}
						out = append(out, f)
					}
					wantPassed := false
					for _, f := range out {
						wantPassed = wantPassed || (f.media == MediaTypeVideo && f.at >= target) || (f.media == MediaTypeAudio && f.end > target+1e-4)
					}
					err := dec.SkipTo(target)
					if wantPassed != errors.Is(err, ErrSkipPassed) || (err != nil && !wantPassed) {
						t.Errorf("%s: %v; want passed %v", name, err, wantPassed)
						continue
					}
					if wantPassed {
						passed++
						// It goes on where it was.
						f, ok := nextFrame(t, dec)
						if !phone && len(out) == before && before < len(ref) && (!ok || !f.same(ref[before])) {
							t.Errorf("%s: after a refusal got %v at %v; want %v at %v", name, f.media, f.at, ref[before].media, ref[before].at)
						}
						continue
					}
					landed++
					var got []skipFrame
					for {
						f, ok := nextFrame(t, dec)
						if !ok {
							break
						}
						got = append(got, f)
					}
					gotVideo, gotAudio := framesOf(got, MediaTypeVideo), framesOf(got, MediaTypeAudio)

					if c.gop > 0 {
						start := len(framesOf(out, MediaTypeVideo))
						key := min(base+math.Floor(at/c.gop+1e-6)*c.gop, refVideo[len(refVideo)-1].at)
						key = base + math.Floor((key-base)/c.gop+1e-6)*c.gop // the last one, for a target past the end
						for start < len(refVideo) && refVideo[start].at < key-1e-3 {
							start++
						}
						// More than that are given out where the decoder had
						// taken that keyframe in already.
						if n := len(refVideo) - start; len(gotVideo) < n {
							t.Errorf("%s: %d pictures; want at least the %d from %.2f", name, len(gotVideo), n, key)
						}
						if len(gotVideo) > 0 && (len(out) == 0 || key > out[len(out)-1].at+1.1) && gotVideo[0].at < key-1e-3 {
							t.Errorf("%s: pictures from %.2f; want the keyframe at %.2f", name, gotVideo[0].at, key)
						}
						for i, f := range gotVideo {
							w := refVideo[len(refVideo)-len(gotVideo)+i]
							if phone {
								f.sum, w.sum = 0, 0
							}
							if !f.same(w) {
								t.Errorf("%s: picture %d is at %v (%x); want %v (%x)", name, i, f.at, f.sum, w.at, w.sum)
								break
							}
						}
					}

					if len(gotAudio) == 0 {
						if target < refAudio[len(refAudio)-1].at {
							t.Errorf("%s: no audio", name)
						}
						continue
					}
					first := gotAudio[0].at
					lo := target - 1.2
					if before > 0 && len(framesOf(out, MediaTypeAudio)) > 0 {
						lo = min(lo, framesOf(out, MediaTypeAudio)[len(framesOf(out, MediaTypeAudio))-1].at)
					}
					if target-1.2 > base && first < lo {
						t.Errorf("%s: audio from %.3f, long before it", name, first)
					}
					tail := refAudio[len(refAudio)-min(len(refAudio), len(gotAudio)):]
					if len(tail) != len(gotAudio) {
						t.Errorf("%s: %d audio frames of %d", name, len(gotAudio), len(refAudio))
						continue
					}
					if tail[0].at > target {
						t.Errorf("%s: audio from %.3f, past it", name, tail[0].at)
					}
					// A decoder that goes on where it was needs no frames first.
					warm := 3
					if len(gotAudio)+len(framesOf(out, MediaTypeAudio)) == len(refAudio) {
						warm = 0
					}
					for i, f := range gotAudio {
						w := tail[i]
						if i == 0 && warm > 0 { // Opus drops its pre-skip again after a flush, as after Seek
							f.pcm = w.pcm
						}
						if !f.same(w) || (i >= warm && f.soundsLike(w) < 0.9) {
							t.Errorf("%s: audio frame %d is at %v, %d bytes, correlation %.3f; want %v, %d bytes",
								name, i, f.at, len(f.pcm), f.soundsLike(w), w.at, len(w.pcm))
							break
						}
					}
				}
			}
			t.Logf("%d landed, %d passed", landed, passed)
			if landed < 15 || passed < 5 {
				t.Errorf("%d landed and %d had been passed; the test means to cover both", landed, passed)
			}
		})
	}
}

// TestSkipToTwiceAndSeek: a skip goes on from what an earlier one held, and a
// seek drops it.
func TestSkipToTwiceAndSeek(t *testing.T) {
	if testCodecSet == "audio" {
		t.Skip("the audio set has no video")
	}
	data, err := os.ReadFile(streamMedia)
	if err != nil {
		t.Fatal(err)
	}
	firstVideo := func(dec IDecoder) float64 {
		for {
			f, ok := nextFrame(t, dec)
			if !ok {
				t.Fatal("the end")
			}
			if f.media == MediaTypeVideo {
				return f.at
			}
		}
	}

	// A second skip starts with what the first held.
	dec := forwardDecoder(t, data)
	for _, at := range []float64{1.5, 1.7, 3.2} {
		if err := dec.SkipTo(at); err != nil {
			t.Fatal(err)
		}
	}
	if at := firstVideo(dec); at != 3 {
		t.Errorf("after skips to 1.5, 1.7 and 3.2 the picture is at %v; want the keyframe at 3", at)
	}
	dec = forwardDecoder(t, data)
	for _, at := range []float64{1.9, 1.2} { // back, but nothing has been given out
		if err := dec.SkipTo(at); err != nil {
			t.Fatal(err)
		}
	}
	if at := firstVideo(dec); at != 1 {
		t.Errorf("after skips to 1.9 and 1.2 the picture is at %v; want the keyframe at 1", at)
	}
	pictures := 1
	for {
		f, ok := nextFrame(t, dec)
		if !ok {
			break
		}
		if f.media == MediaTypeVideo {
			pictures++
		}
	}
	if pictures != 75 {
		t.Errorf("%d pictures from there; want the 75 of 3 seconds", pictures)
	}

	// Back past what the first dropped is not there any more.
	dec = forwardDecoder(t, data)
	if err := dec.SkipTo(3.2); err != nil {
		t.Fatal(err)
	}
	if err := dec.SkipTo(1.2); !errors.Is(err, ErrSkipPassed) {
		t.Errorf("a skip back to what was dropped: %v; want ErrSkipPassed", err)
	}

	// A seek drops what a skip held, and what had been given out.
	seekable, err := OpenReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer seekable.Close()
	if err := seekable.SkipTo(3.5); err != nil {
		t.Fatal(err)
	}
	firstVideo(seekable)
	if err := seekable.SkipTo(1); !errors.Is(err, ErrSkipPassed) {
		t.Errorf("a skip back: %v; want ErrSkipPassed", err)
	}
	if err := seekable.Seek(0); err != nil {
		t.Fatal(err)
	}
	if err := seekable.SkipTo(1.5); err != nil {
		t.Errorf("a skip after a seek back: %v", err)
	}
	if at := firstVideo(seekable); at != 1 {
		t.Errorf("after a seek back and a skip to 1.5 the picture is at %v; want the keyframe at 1", at)
	}
}

// stopReader stops giving bytes after n, until it is told to.
type stopReader struct {
	r       io.Reader
	n       int
	stopped chan struct{}
	resume  chan struct{}
}

func (s *stopReader) Read(p []byte) (int, error) {
	if s.n <= 0 {
		close(s.stopped)
		<-s.resume
		return 0, io.ErrUnexpectedEOF
	}
	n, err := s.r.Read(p[:min(len(p), s.n)])
	s.n -= n
	return n, err
}

// TestSkipToStopsOnInterrupt: with the reader's help, as any read.
func TestSkipToStopsOnInterrupt(t *testing.T) {
	data, err := os.ReadFile("testdata/aac/lc.aac")
	if err != nil {
		t.Fatal(err)
	}
	data = bytes.Repeat(data, 40)
	r := &stopReader{r: bytes.NewReader(data), n: len(data) / 2, stopped: make(chan struct{}), resume: make(chan struct{})}
	dec, err := OpenReader(struct{ io.Reader }{r})
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	done := make(chan error, 1)
	go func() { done <- dec.SkipTo(1e6) }()
	<-r.stopped
	dec.Interrupt()
	close(r.resume)
	if err := <-done; !errors.Is(err, avErrorExit) {
		t.Errorf("SkipTo after Interrupt: %v; want AVERROR_EXIT", err)
	}
	if err := dec.SkipTo(1e6); !errors.Is(err, avErrorExit) {
		t.Errorf("another: %v; want AVERROR_EXIT", err)
	}
}

// TestSkipToStopsThere: it reads no further than the position, with audio, with
// video, and with one of them alone.
func TestSkipToStopsThere(t *testing.T) {
	for _, c := range []struct {
		path  string
		video bool
	}{
		{"testdata/sample_size_change.ts", true},
		{"testdata/skip/sample.ts", true},
		{"testdata/aac/lc.aac", false},
	} {
		if c.video && testCodecSet == "audio" {
			continue
		}
		clip, err := os.ReadFile(c.path)
		if err != nil {
			t.Fatal(err)
		}
		r := &readCounter{r: bytes.NewReader(bytes.Repeat(clip, 1+(16<<20)/len(clip)))}
		dec, err := OpenReader(struct{ io.Reader }{r})
		if err != nil {
			t.Fatal(err)
		}
		opened := r.n
		if err := dec.SkipTo(2); err != nil {
			t.Fatal(err)
		}
		if n := r.n - opened; n > 1<<20 {
			t.Errorf("%s: read %d bytes on to 2 s of a %d byte clip", c.path, n, len(clip))
		}
		dec.Close()
	}
}

type readCounter struct {
	r io.Reader
	n int
}

func (c *readCounter) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}
