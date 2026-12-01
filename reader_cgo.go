//go:build cgo

package goffmpeg

/*
#include "bridge.h"

#include <stdlib.h>
*/
import "C"

import (
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"unsafe"
)

// avseekSize is FFmpeg's AVSEEK_SIZE: a seek request that asks for the total
// stream length instead of repositioning.
const avseekSize = 0x10000

// readerState is one open io.Reader, reachable from C by integer handle.
//
// The handle indirection is deliberate: cgo forbids C code from storing Go
// pointers, so the AVIOContext's opaque field carries an integer that indexes
// this registry rather than the reader itself.
type readerState struct {
	r      io.Reader
	seeker io.Seeker
	size   int64 // -1 when unknown
	// interrupted is set by the decoder's Interrupt; the read and seek
	// callbacks then fail without calling into r.
	interrupted atomic.Bool
}

var (
	readerMu   sync.Mutex
	readers    = make(map[int64]*readerState)
	readerNext int64
)

func registerReader(rs *readerState) int64 {
	readerMu.Lock()
	defer readerMu.Unlock()
	readerNext++
	h := readerNext
	readers[h] = rs
	return h
}

func lookupReader(h int64) *readerState {
	readerMu.Lock()
	defer readerMu.Unlock()
	return readers[h]
}

func unregisterReader(h int64) {
	readerMu.Lock()
	defer readerMu.Unlock()
	delete(readers, h)
}

// interruptReader makes every later read and seek of h fail.
func interruptReader(h int64) {
	if rs := lookupReader(h); rs != nil {
		rs.interrupted.Store(true)
	}
}

// registrySize reports how many readers are currently held. Used by the tests
// to assert that Close releases them.
func registrySize() int {
	readerMu.Lock()
	defer readerMu.Unlock()
	return len(readers)
}

//export goffmpegReaderRead
func goffmpegReaderRead(handle C.int64_t, buf *C.uint8_t, bufSize C.int) C.int {
	rs := lookupReader(int64(handle))
	if rs == nil || bufSize <= 0 || rs.interrupted.Load() {
		return -1
	}
	dst := unsafe.Slice((*byte)(unsafe.Pointer(buf)), int(bufSize))

	// A reader is allowed to return (0, nil) without being at EOF, but C sees
	// 0 as end-of-stream — so keep pulling until there is data or a verdict.
	for !rs.interrupted.Load() {
		n, err := rs.r.Read(dst)
		if n > 0 {
			return C.int(n)
		}
		if errors.Is(err, io.EOF) {
			return 0
		}
		if err != nil {
			return -1
		}
	}
	return -1
}

//export goffmpegReaderSeek
func goffmpegReaderSeek(handle C.int64_t, offset C.int64_t, whence C.int) C.int64_t {
	rs := lookupReader(int64(handle))
	if rs == nil || rs.interrupted.Load() {
		return -1
	}

	// AVSEEK_SIZE is a query, not a move: report the total length and leave the
	// read position alone.
	if int(whence)&avseekSize != 0 {
		return C.int64_t(rs.size)
	}
	if rs.seeker == nil {
		return -2
	}

	pos, err := rs.seeker.Seek(int64(offset), int(whence))
	if err != nil {
		return -1
	}
	return C.int64_t(pos)
}

// How a reader is presented to libavformat; bridge_reader.c has the same
// values.
const (
	readerStream   = 0 // read forward, length unknown
	readerSeekable = 1
	readerSized    = 2 // read forward, length known
)

// openReaderDecoder decodes from r without staging it on disk; OpenReader says
// what a reader's methods change.
func openReaderDecoder(r io.Reader, options string) (IDecoder, error) {
	if r == nil {
		return nil, errors.New("goffmpeg: nil reader")
	}

	rs := &readerState{r: r, size: -1}
	seekable := readerStream
	if sk, ok := r.(io.Seeker); ok {
		// Measure the stream once so AVSEEK_SIZE can be answered, then restore
		// the original position — probing starts from wherever the caller left it.
		if start, err := sk.Seek(0, io.SeekCurrent); err == nil {
			if end, err := sk.Seek(0, io.SeekEnd); err == nil {
				if _, err := sk.Seek(start, io.SeekStart); err == nil {
					rs.seeker = sk
					rs.size = end
					seekable = readerSeekable
				}
			}
		}
	} else if sized, ok := r.(interface{ Size() int64 }); ok {
		if n := sized.Size(); n >= 0 {
			rs.size = n
			seekable = readerSized
		}
	}

	cOpts := C.CString(options)
	defer C.free(unsafe.Pointer(cOpts))

	handle := registerReader(rs)
	d := &cgoDecoder{handle: handle}
	var averr C.int
	res := C.decoder_open_reader_opts(&d.d, C.int64_t(handle), C.int(seekable), cOpts, &averr)
	d.missing = cMissing(&d.d)
	if res != 0 {
		// decoder_open_reader_opts leaves the AVIOContext allocated on failure.
		C.decoder_close(&d.d)
		unregisterReader(handle)
		return nil, openError("reader", int(res), int(averr), options, d.missing)
	}
	d.video = cHasVideo(&d.d)
	return d, nil
}
