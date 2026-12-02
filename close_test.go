package goffmpeg

import (
	"image"
	"testing"
)

// openConverted opens testdata/sample.mp4 and converts its first picture with
// GetRGBA, which is what gives the decoder a picture converter (sws_ctx) to
// free.
func openConverted(t *testing.T) IDecoder {
	t.Helper()
	needVideo(t)
	dec, err := Open("testdata/sample.mp4")
	if err != nil {
		t.Fatal(err)
	}
	info := dec.VideoInfo()
	rgba := image.NewRGBA(image.Rect(0, 0, info.Width, info.Height))
	for i := 0; i < 100; i++ {
		mt, err := dec.Next()
		if err != nil {
			dec.Close()
			t.Fatalf("Next: %v", err)
		}
		if mt == MediaTypeNone {
			break
		}
		if mt != MediaTypeVideo {
			continue
		}
		if err := dec.GetRGBA(rgba); err != nil {
			dec.Close()
			t.Fatalf("GetRGBA: %v", err)
		}
		return dec
	}
	dec.Close()
	t.Fatal("no picture in the first 100 frames")
	return nil
}

// A second Close does nothing (#141). It used to free the picture converter
// again and crash the process. Untagged, so it runs on the cgo and purego
// backends alike; the purego one runs against the published libgoffmpeg,
// whose decoder_close may predate the fix in bridge.c.
func TestCloseTwice(t *testing.T) {
	dec := openConverted(t)
	dec.Close()
	dec.Close()
}
