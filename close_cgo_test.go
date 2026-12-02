//go:build cgo

package goffmpeg

import (
	"testing"
	"unsafe"
)

// decoder_close itself can be called twice (#141): it leaves every pointer it
// frees NULL, sws_ctx included. Close stops a second call before it reaches C,
// so this calls decoder_close directly to hold bridge.c to it; a libgoffmpeg
// built from this bridge.c is what other callers get.
func TestDecoderCloseTwiceInC(t *testing.T) {
	d := openConverted(t).(*cgoDecoder)
	d.Close()
	cDecoderClose(d)
}

// A second Close does not reach decoder_close at all (#141). decoder_close
// clearing its pointers covers calls one after another, not two Close calls
// racing, which would both free what neither had cleared yet. So after the
// first Close this plants a pointer decoder_close would free, and the second
// Close must leave it alone.
func TestCloseTwiceStaysOutOfC(t *testing.T) {
	dec, err := Open("testdata/sample.wav")
	if err != nil {
		t.Fatal(err)
	}
	d := dec.(*cgoDecoder)
	d.Close()
	if d.d.interrupt != nil {
		t.Fatal("decoder_close left the interrupt flag allocated")
	}
	// Freed by av_freep in decoder_close: an address it cannot free.
	*(*uintptr)(unsafe.Pointer(&d.d.interrupt)) = 0x10
	d.Close()
	d.d.interrupt = nil
}
