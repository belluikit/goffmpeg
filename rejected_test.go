//go:build cgo

package goffmpeg

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
)

// TestSeekInAnMPEGPSDecodesOn pins #120: a seek in an MPEG-PS can leave half
// an MP2 frame, which the decoder rejects as invalid data. The packet is
// dropped and decoding goes on; Next returned the error, on 178 of 187 seeks
// here.
func TestSeekInAnMPEGPSDecodesOn(t *testing.T) {
	dec, err := Open("testdata/ps/dvd.mpg")
	if errors.Is(err, ErrUnrecognizedInput) {
		t.Skip("not in the loaded codec set")
	}
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	if dec.AudioInfo().MissingDecoder != "" {
		t.Skipf("no %s decoder in the loaded codec set", dec.AudioInfo().MissingDecoder)
	}
	seeks := 0
	for at := 0.03; at < dec.Duration()-0.5; at += 0.031 {
		seeks++
		if err := dec.Seek(at); err != nil {
			t.Fatalf("Seek(%.3f): %v", at, err)
		}
		for got := false; !got; {
			mt, err := dec.Next()
			if err != nil {
				t.Fatalf("Seek(%.3f), then Next: %v", at, err)
			}
			if mt == MediaTypeNone {
				t.Fatalf("Seek(%.3f): the end before any audio", at)
			}
			got = mt == MediaTypeAudio
		}
	}
	t.Logf("%d seeks, audio after each", seeks)
}

// between is true of a frame from lo and before hi.
func between(lo, hi int) func(int) bool { return func(f int) bool { return f >= lo && f < hi } }

// noisyADTS is testdata/aac/lc.aac with each frame noise could say yes to made
// noise after its header, so FFmpeg's aac rejects it. The clip has 132 frames.
func noisyADTS(t *testing.T, noise func(frame int) bool) IDecoder {
	t.Helper()
	data, err := os.ReadFile("testdata/aac/lc.aac")
	if err != nil {
		t.Fatal(err)
	}
	frames := 0
	for i := 0; i+7 < len(data); {
		if data[i] != 0xff || data[i+1]&0xf0 != 0xf0 {
			i++
			continue
		}
		n := int(data[i+3]&3)<<11 | int(data[i+4])<<3 | int(data[i+5])>>5
		if noise(frames) {
			for j := i + 7; j < i+n && j < len(data); j++ {
				data[j] = byte(j * 7)
			}
		}
		frames++
		i += n
	}
	if frames != 132 {
		t.Fatalf("the clip has %d frames", frames)
	}
	dec, err := OpenReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dec.Close)
	if name := dec.(interface{ audioDecoder() string }).audioDecoder(); name != "aac" {
		t.Skipf("decoded by %q, not FFmpeg's aac", name)
	}
	return dec
}

// decodeToError decodes dec to its end or an error, and counts its frames.
func decodeToError(dec IDecoder) (int, error) {
	for decoded := 0; ; decoded++ {
		mt, err := dec.Next()
		if err != nil || mt == MediaTypeNone {
			return decoded, err
		}
	}
}

// A stream that does not decode still reports it, after 64 packets in a row:
// the clip's first 30 frames decode, and none of the 102 after them.
func TestRejectedPacketsInARowFail(t *testing.T) {
	decoded, err := decodeToError(noisyADTS(t, between(30, 132)))
	t.Logf("Next after %d frames: %v", decoded, err)
	if decoded != 30 || !errors.Is(err, avErrorInvalidData) {
		t.Errorf("Next after %d frames: %v; want invalid data after 30", decoded, err)
	}
}

// Fewer than 64 in a row are dropped, at the end of the input too: the clip's
// frames from 100 to 120 do not decode.
func TestRejectedPacketsDropped(t *testing.T) {
	decoded, err := decodeToError(noisyADTS(t, between(100, 120)))
	t.Logf("%d frames, then %v", decoded, err)
	if err != nil || decoded != 112 {
		t.Errorf("%d frames, then %v; want 112 and the end", decoded, err)
	}
	decoded, err = decodeToError(noisyADTS(t, between(120, 132)))
	t.Logf("%d frames, then %v, with the last 12 noise", decoded, err)
	if err != nil {
		t.Errorf("%d frames, then %v; want the end", decoded, err)
	}
}

// decodeClip opens path and decodes it to its end or an error, counting its
// frames of each kind.
func decodeClip(t *testing.T, path string) (video, audio int, err error) {
	t.Helper()
	video, audio, _, err = decodeClipBy(t, path)
	return video, audio, err
}

// decodeClipBy is decodeClip, and gives the video decoder it ended with too.
func decodeClipBy(t *testing.T, path string) (video, audio int, decoder string, err error) {
	t.Helper()
	dec, err := Open(path)
	// A clip with video alone has nothing an audio-only build decodes.
	if errors.Is(err, ErrUnrecognizedInput) || errors.Is(err, ErrNoDecoder) {
		t.Skip("not in the loaded codec set")
	}
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	if a := dec.(interface{ audioDecoder() string }).audioDecoder(); a != "" && a != "aac" || dec.VideoInfo().MissingDecoder != "" {
		t.Skip("not FFmpeg's aac and a video decoder")
	}
	for {
		mt, err := dec.Next()
		if err != nil || mt == MediaTypeNone {
			return video, audio, dec.(interface{ videoDecoder() string }).videoDecoder(), err
		}
		if mt == MediaTypeVideo {
			video++
		} else {
			audio++
		}
	}
}

// Audio that does not decode is reported though the video beside it does: the
// clip's audio from 1 s on is noise, and its 100 pictures are intact. Pictures
// coming out in between do not count as the audio's frames.
func TestRejectedAudioBesideVideo(t *testing.T) {
	video, audio, err := decodeClip(t, "testdata/broken/audio.mp4")
	t.Logf("%d pictures and %d audio frames, then %v", video, audio, err)
	if !errors.Is(err, avErrorInvalidData) {
		t.Errorf("%d pictures and %d audio frames, then %v; want invalid data", video, audio, err)
	}
}

// Video that never decodes is reported at the end, though fewer than 64 of its
// packets were: the clip's 25 pictures are noise, and its audio is intact.
// FFmpeg's h264 reports them as it gives out frames, not as it is sent them.
func TestRejectedVideoAtTheEnd(t *testing.T) {
	video, audio, err := decodeClip(t, "testdata/broken/video.mp4")
	t.Logf("%d pictures and %d audio frames, then %v", video, audio, err)
	if video != 0 || audio == 0 || !errors.Is(err, avErrorInvalidData) {
		t.Errorf("%d pictures and %d audio frames, then %v; want none, the audio, and invalid data", video, audio, err)
	}
}

// Packets rejected with frames between them do not add up: two in every three
// of the clip's frames after its first 10 are noise, 81 in all.
func TestRejectedPacketsBetweenFrames(t *testing.T) {
	decoded, err := decodeToError(noisyADTS(t, func(f int) bool { return f >= 10 && f%3 != 0 }))
	t.Logf("%d frames, then %v", decoded, err)
	if err != nil || decoded < 40 {
		t.Errorf("%d frames, then %v; want the end", decoded, err)
	}
}

// A seek starts the count again: 12 frames at the end of the clip are noise,
// and after a seek into frames 30 to 85, which are too, 54 more, which with
// those 12 make 66.
func TestRejectedPacketsCountFromASeek(t *testing.T) {
	dec := noisyADTS(t, func(f int) bool { return f >= 30 && f < 86 || f >= 120 })
	decoded, err := decodeToError(dec)
	t.Logf("%d frames, then %v", decoded, err)
	if err != nil || decoded < 60 {
		t.Fatalf("%d frames, then %v; want the end", decoded, err)
	}
	// Frame 32 of AAC at 44.1 kHz, 1024 samples a frame.
	if err := dec.Seek(32 * 1024 / 44100.0); err != nil {
		t.Fatal(err)
	}
	decoded, err = decodeToError(dec)
	t.Logf("after the seek, %d frames, then %v", decoded, err)
	if err != nil || decoded < 30 {
		t.Errorf("after the seek, %d frames, then %v; want the end", decoded, err)
	}
}

// Pictures that do not decode at the end of a stream that did are dropped: the
// clip's last 3 pictures are noise. FFmpeg's h264 with frame threads reports
// those when it is asked for a frame, not when it is sent the packet.
func TestRejectedVideoTail(t *testing.T) {
	video, audio, err := decodeClip(t, "testdata/broken/tail.mp4")
	t.Logf("%d pictures and %d audio frames, then %v", video, audio, err)
	if err != nil || video < 20 {
		t.Errorf("%d pictures and %d audio frames, then %v; want the end", video, audio, err)
	}
}

// Video packets rejected with pictures between them do not add up: two in
// every three of the clip's 100 pictures after its first are noise, and it has
// no audio.
//
// Of the 34 pictures that are not noise, Android's software H.264 decoder,
// c2.android.avc, gives out 16, and not in order: 0 to 0.48 s, then 3 and
// 3.04, then 0.8 and 0.96, then 3.24 to 3.92 s. The same 16 on the emulator,
// where the bridge falls back to it, and on the moto (Android 15) opened on it
// by name; the moto's own decoder gives all 34 (#139). It still decodes to the
// end, which is what this checks.
func TestRejectedVideoBetweenPictures(t *testing.T) {
	video, audio, decoder, err := decodeClipBy(t, "testdata/broken/thirds.mp4")
	t.Logf("%d pictures and %d audio frames from %s, then %v", video, audio, decoder, err)
	want := 30
	if strings.Contains(decoder, "c2.android.avc") {
		want = 16
	}
	if err != nil || video < want || audio != 0 {
		t.Errorf("%d pictures and %d audio frames from %s, then %v; want %d or more, and the end", video, audio, decoder, err, want)
	}
}
