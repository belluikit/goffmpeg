//go:build cgo

package goffmpeg

import (
	"errors"
	"math"
	"testing"
)

// TestPositionWithoutTimestamp pins #121: a frame with no timestamp is placed
// after the frame before it, by that frame's length, rather than at 0. A raw
// H.264 stream gives no picture a timestamp, and the last picture of the
// MPEG-PS here has none.
func TestPositionWithoutTimestamp(t *testing.T) {
	if testCodecSet == "audio" {
		t.Skip("the audio set has no video")
	}
	for _, c := range []struct {
		path        string
		first, step float64
		pictures    int
	}{
		{"testdata/raw/sample.h264", 0, 0.04, 100},
		{"testdata/raw/untimed.mpg", 0.54, 0.04, 50},
	} {
		dec, err := Open(c.path)
		if errors.Is(err, ErrUnrecognizedInput) {
			t.Logf("%s: not in the loaded codec set", c.path)
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", c.path, err)
		}
		var at []float64
		for {
			mt, err := dec.Next()
			if err != nil {
				t.Fatalf("%s: Next: %v", c.path, err)
			}
			if mt == MediaTypeNone {
				break
			}
			if mt == MediaTypeVideo {
				at = append(at, dec.Position())
			}
		}
		dec.Close()
		if len(at) != c.pictures {
			t.Errorf("%s: %d pictures; want %d", c.path, len(at), c.pictures)
			continue
		}
		for i, p := range at {
			if want := c.first + float64(i)*c.step; math.Abs(p-want) > 1e-6 {
				t.Errorf("%s: picture %d at %v; want %v", c.path, i, p, want)
				break
			}
		}
	}
}
