//go:build cgo

package goffmpeg

import (
	"bytes"
	"errors"
	"io"
	"math"
	"os"
	"runtime"
	"syscall"
	"testing"
)

// countedReader reads forward only, counting, and knows its length.
type countedReader struct {
	r    io.Reader
	read int64
	size int64
}

func (c *countedReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.read += int64(n)
	return n, err
}

func (c *countedReader) Size() int64 { return c.size }

// TestOpenReaderWithSize: a reader that cannot seek but has a Size gets the
// Duration its length gives, without the demuxer looking at the end.
func TestOpenReaderWithSize(t *testing.T) {
	// ADTS AAC, with no header to say how long it plays, repeated past any
	// buffer of FFmpeg's.
	clip, err := os.ReadFile("testdata/aac/lc.aac")
	if err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat(clip, 1+(4<<20)/len(clip))
	seekable, err := OpenReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer seekable.Close()

	for _, size := range []int64{int64(len(data)), 0, -1} {
		r := &countedReader{r: bytes.NewReader(data), size: size}
		dec, err := OpenReader(r)
		if err != nil {
			t.Fatal(err)
		}
		want := seekable.Duration()
		if size <= 0 {
			want = 0
		}
		if got := dec.Duration(); math.Abs(got-want) > 0.01 {
			t.Errorf("size %d: Duration = %v, want %v", size, got, want)
		}
		if r.read > int64(len(data))/4 {
			t.Errorf("size %d: the open read %d of %d bytes", size, r.read, len(data))
		}
		// It is still forward-only.
		for range 400 {
			if _, err := dec.Next(); err != nil {
				t.Fatal(err)
			}
		}
		err = dec.Seek(0)
		if err == nil {
			_, err = dec.Next()
		}
		if err == nil {
			t.Errorf("size %d: a seek back worked; want an error", size)
		}
		var averr AVError
		// Go's ENOSYS on Windows is not the C runtime's.
		if size > 0 && runtime.GOOS != "windows" && (!errors.As(err, &averr) || averr != AVError(-int(syscall.ENOSYS))) {
			t.Errorf("size %d: a seek back failed with %v; want ENOSYS, as over http", size, err)
		}
		dec.Close()
	}
}

// TestOpenReaderSeekerBeatsSize: a reader with both is seekable, as
// bytes.Reader is.
func TestOpenReaderSeekerBeatsSize(t *testing.T) {
	data, err := os.ReadFile(sampleMedia) // its index is at the end
	if err != nil {
		t.Fatal(err)
	}
	dec, err := OpenReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	if _, err := dec.Next(); err != nil {
		t.Fatal(err)
	}
	if err := dec.Seek(1); err != nil {
		t.Errorf("Seek: %v", err)
	}
}

// TestOpenReaderWithSizeDoesNotSeek: the demuxer is told the reader cannot
// seek, not left to find out. An Ogg file's duration is at its end, which is
// not looked at then.
func TestOpenReaderWithSizeDoesNotSeek(t *testing.T) {
	data, err := os.ReadFile("testdata/sample.opus")
	if err != nil {
		t.Fatal(err)
	}
	dec, err := OpenReader(&countedReader{r: bytes.NewReader(data), size: int64(len(data))})
	if err != nil {
		t.Fatal(err)
	}
	defer dec.Close()
	if d := dec.Duration(); d != 0 {
		t.Errorf("Duration = %v, so the demuxer looked at the end", d)
	}
}
