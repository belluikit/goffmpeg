//go:build cgo

package goffmpeg

import "testing"

// decoder_close itself can be called twice (#141): it leaves every pointer it
// frees NULL, sws_ctx included. Close stops a second call before it reaches C,
// so this calls decoder_close directly to hold bridge.c to it; a libgoffmpeg
// built from this bridge.c is what other callers get.
func TestDecoderCloseTwiceInC(t *testing.T) {
	d := openConverted(t).(*cgoDecoder)
	d.Close()
	cDecoderClose(d)
}
