//go:build !goffmpeg_novideo

package goffmpeg

import "testing"

// VideoInfo.Stream says whether video will arrive, apart from the size (#107).
// Deliberately untagged beyond the codec set, so it runs under cgo and purego:
// Stream is read from the Decoder struct both backends share, and the purego
// leg proves the published libgoffmpeg needs no change for it. An audio-only
// build has its own cases in novideo_test.go.
func TestVideoInfoStream(t *testing.T) {
	for _, c := range []struct {
		name, path string
		want       bool
		missing    bool // needs decoder_missing to tell the codec is absent
	}{
		{"decodable video", "testdata/sample.mp4", true, false},
		{"cover art", coverArtMedia, false, false},
		{"video no build decodes", "testdata/sample_evc.mp4", false, true},
		{"audio only", "testdata/sample.wav", false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.missing {
				requireMissingDecoderSupport(t)
			}
			dec, err := Open(c.path)
			if err != nil {
				t.Fatal(err)
			}
			info := dec.VideoInfo()
			if info.Stream != c.want {
				t.Errorf("VideoInfo().Stream = %v, want %v (%+v)", info.Stream, c.want, info)
			}
			video := 0
			for i := 0; i < 2000; i++ {
				mt, err := dec.Next()
				if err != nil {
					t.Fatal(err)
				}
				if mt == MediaTypeNone {
					break
				}
				if mt == MediaTypeVideo {
					video++
				}
			}
			if c.want != (video > 0) {
				t.Errorf("Stream = %v but %d video frames arrived", info.Stream, video)
			}
			dec.Close()
			if got := dec.VideoInfo().Stream; got != c.want {
				t.Errorf("VideoInfo().Stream after Close = %v, want %v: it is read at open", got, c.want)
			}
		})
	}
}
