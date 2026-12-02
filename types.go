package goffmpeg

import (
	"errors"
	"fmt"
	"image"
	"io"
	"strconv"
	"strings"
)

type MediaType int

const (
	MediaTypeNone  MediaType = 0
	MediaTypeVideo MediaType = 1
	MediaTypeAudio MediaType = 2
)

type VideoInfo struct {
	// Width and Height are the video's size. Either can be 0 at open while
	// Stream is true: an input whose stream has no size yet (a capture device
	// that reports 0x0 until it delivers) takes the first frame's size, and
	// VideoInfo reports that once Next has returned the frame.
	Width     int
	Height    int
	Framerate float64
	// Stream is true when the input opened a video stream this build decodes,
	// whatever its size (#107). Decide whether video will arrive from this,
	// not from Width and Height. It is false with no video stream, for cover
	// art (an attached picture is not a video stream), for a video stream
	// MissingDecoder names, and in an audio-only build (goffmpeg_novideo). It
	// is read at open and does not change, Close included.
	Stream bool
	// MissingDecoder is the codec of the input's video stream ("hevc") when
	// this build has no decoder for it, and empty when the video decodes or
	// there is none. The input opens with the streams it can decode (#41), so
	// an MP4 whose video a build can't decode still plays its audio; this says
	// why no video arrives. An audio-only build (goffmpeg_novideo) names every
	// video stream here. It reads empty under CGO_ENABLED=0 with a libgoffmpeg
	// older than decoder_missing.
	MissingDecoder string
}

type AudioInfo struct {
	SampleRate int
	Channels   int
	// MissingDecoder is the codec of the input's audio stream when this build
	// has no decoder for it, and empty otherwise, as VideoInfo's.
	MissingDecoder string
}

type IDecoder interface {
	VideoInfo() VideoInfo
	AudioInfo() AudioInfo
	Position() float64
	// Duration returns the total media duration in seconds (0 if unknown).
	Duration() float64
	// Seek jumps to the given position in seconds: to the packet at or before
	// it, and for video to the last keyframe at or before it, which Next then
	// decodes from. In an MPEG-TS or an MPEG-PS with video, which have no
	// index, it reads the packets from that keyframe to the position, and the
	// audio starts within the second before it, as after SkipTo (#118; under
	// CGO_ENABLED=0 with a libgoffmpeg that has it).
	//
	// In H.264 a keyframe can be a recovery point, which x264's periodic intra
	// refresh marks as one: the decoder gives no picture from it until the
	// one its recovery SEI names, often after the next keyframe. Seek then
	// goes back to the last keyframe whose pictures start at or before the
	// position, in every container, so the pictures still come from the
	// position on (#119). HEVC's are not read yet (#126).
	//
	// Seek(0), or a time before 0, goes back to the stream's first packet,
	// even one stamped before 0 (an MP4's AAC priming), with a fresh audio
	// decoder, so what follows is what the open decoded, sample for sample
	// (#108, #109). On Android and iOS, whose AAC decoders are the platform's,
	// those are opened again too (#140); that was measured on Android, not on
	// iOS.
	Seek(seconds float64) error
	// SkipTo reads on to the given position in seconds without decoding, for
	// an input Seek does not work in: one that is only read forward, such as
	// a URL whose server ignores Range, or a reader that cannot seek. Next
	// then decodes from the last video keyframe whose pictures start at or
	// before the position, an H.264 recovery point's included as Seek has it,
	// or from where it was if there is none on the way, and the audio from a
	// second before it, so a caller decodes on to the position as after Seek.
	//
	// It goes forward only: ErrSkipPassed reports a position Next has already
	// given out frames past, which takes opening the input again. A position
	// past the end is the end. Between two keyframes it holds the packets,
	// up to 64 MB, and leaves what is past that to be decoded.
	//
	// Under CGO_ENABLED=0 it needs a libgoffmpeg that exports decoder_skip
	// (goffmpeg-libs v0.11.0 or later); against an older one it returns
	// ErrSkipUnavailable.
	SkipTo(seconds float64) error
	// SetAudioChannels rebuilds the resampler to emit n interleaved S16
	// channels; n <= 0 restores the stream's native layout. Call before
	// decoding starts — rebuilding discards buffered resampler state.
	// AudioInfo reports the resulting count, which may differ from n.
	SetAudioChannels(n int) error
	// SetAudioSampleRate rebuilds the resampler to emit audio at rate Hz;
	// rate <= 0 restores the stream's own rate. swresample does the
	// conversion, along with the channel and sample-format conversion it
	// already performs. Call before decoding starts — rebuilding discards
	// buffered resampler state. AudioInfo reports the resulting rate. The
	// channel count set by SetAudioChannels is kept, and the reverse.
	SetAudioSampleRate(rate int) error
	// Next advances to the next decoded frame and reports which stream it
	// came from. There are four outcomes, and a live source produces all
	// four:
	//
	//	MediaTypeVideo, nil  a video frame is ready — GetRGBA it
	//	MediaTypeAudio, nil  an audio frame is ready — GetAudio it
	//	MediaTypeNone,  nil  end of stream, cleanly
	//	MediaTypeNone,  err  ErrAgain if no data is ready yet, else a failure
	//
	// ErrAgain is not a failure: see its documentation for the loop shape a
	// capture device needs.
	//
	// A packet a decoder rejects as invalid data is dropped, with a warning in
	// the log, and decoding goes on, as the ffmpeg command line does: a seek
	// in an MPEG-PS can leave half an audio frame. Next reports the error once
	// a decoder has rejected 64 packets with no frame between them, or when a
	// stream ends having given out no frame since the open or the last seek.
	Next() (MediaType, error)
	// GetRGBA converts the video frame Next just produced into rgba, which must
	// be VideoInfo's size: a stride of 4*Width and at least Height rows. A
	// buffer of another size is refused before anything is written. On any
	// error the buffer is left as it was, so a caller reusing buffers drops
	// the frame rather than showing what the buffer held before. A stream
	// that changes resolution partway through gets ErrFrameSizeChanged for
	// every frame from the change on.
	GetRGBA(rgba *image.RGBA) error
	GetAudio() ([]byte, error)
	// Interrupt makes the decoder give up on the I/O it is blocked in, from
	// another goroutine: a Seek or Next stuck reading a network input returns
	// an error at FFmpeg's next interrupt check instead of when the read
	// finishes. It is for teardown. Every later read fails too, so the only
	// call that makes sense after it is Close. It is the one method that is
	// safe to call concurrently with the others, Close included, and calling
	// it more than once, or after Close, does nothing.
	//
	// FFmpeg checks for an interrupt between reads and while it waits on a
	// socket, so a URL opened with Open or OpenWithOptions stops promptly. A
	// decoder from OpenReader stops at its next call to r: a Read already in
	// progress is r's to end, so a reader that can block (an HTTP body, say)
	// should be cancelled by the caller as well.
	//
	// Under CGO_ENABLED=0 this needs a libgoffmpeg new enough to export
	// decoder_interrupt (goffmpeg-libs v0.3.4 or later); against an older one
	// it does nothing, and the blocked call finishes as it would have.
	Interrupt()
	// Close frees the decoder. Calling it again does nothing.
	Close()
}

func Open(url string) (IDecoder, error) {
	return openDecoder(url, "")
}

// OpenWithOptions is Open with per-open demuxer and protocol options, given as
// a comma-separated "key=value" list — the same shape OpenDevice takes. Pass
// "" for none.
//
// The string is handed to libavformat as-is, so anything FFmpeg accepts works
// without this package knowing about it. What matters for a network source:
//
//   - rw_timeout — without it a stalled server hangs the open indefinitely.
//   - reconnect, reconnect_streamed, reconnect_delay_max — without them any
//     dropped connection ends playback.
//   - user_agent, headers — some CDNs reject the default agent, and cookies,
//     auth and referer have nowhere else to go.
//   - http_persistent — HLS otherwise reopens a connection per segment.
//   - analyzeduration, probesize — slow or failed probing on sparse streams.
//
// Those two timeouts are what separate a working demo from unattended playback
// of a real stream:
//
//	d, err := goffmpeg.OpenWithOptions(u,
//		"rw_timeout=5000000,reconnect=1,reconnect_streamed=1,reconnect_delay_max=5")
//
// An option the input does not recognise is ignored rather than rejected, so
// the same string can be used for a URL and a local path. A malformed string
// is an error.
//
// Under CGO_ENABLED=0 this needs a libgoffmpeg new enough to export the entry
// point; an older one returns ErrOpenOptionsUnavailable for a non-empty
// options string and behaves exactly like Open for an empty one.
func OpenWithOptions(url, options string) (IDecoder, error) {
	return openDecoder(url, options)
}

// OpenReader decodes directly from r, without staging the media on disk.
//
// If r implements io.Seeker the returned decoder supports Seek and reports an
// accurate Duration; a plain reader is forward-only, and formats that need to
// read a trailing index (an unfragmented MP4 with its moov atom at the end,
// for example) may fail to open at all.
//
// A reader that is not an io.Seeker may still know how long it is, as an HTTP
// response does. If it has a Size() int64 method that reports 0 or more, the
// demuxer is told that length, which some formats need for a Duration (an MP3
// with no Xing header), and reads forward all the same. That is for a stream
// where seeking is possible but expensive: given an io.Seeker, libavformat
// looks at the end of many formats while it opens them.
//
// Requires cgo. Under CGO_ENABLED=0 this returns an error — use Open with a
// path or URL instead.
func OpenReader(r io.Reader) (IDecoder, error) {
	return openReaderDecoder(r, "")
}

// OpenReaderWithOptions is OpenReader with the same options string
// OpenWithOptions takes.
//
// The protocol options do nothing here — there is no protocol, only r — but
// the probing ones matter more than anywhere else: a forward-only reader is
// exactly the case where libavformat struggles to identify the format, and
// raising analyzeduration and probesize is the only remedy.
//
// Requires cgo, as OpenReader does.
func OpenReaderWithOptions(r io.Reader, options string) (IDecoder, error) {
	return openReaderDecoder(r, options)
}

// OpenDevice opens a live capture device (camera/microphone) via libavdevice
// and returns a decoder over its stream. Read frames with Next + GetRGBA just
// like a file; Duration is 0 and Seek is unsupported on a live device.
//
//   - format: the input device name — "avfoundation" (macOS), "v4l2" (Linux),
//     "dshow" (Windows).
//   - url: the device selector — "0" (default avfoundation video device),
//     "/dev/video0" (v4l2), or a dshow "video=<name>".
//   - options: a comma-separated "key=value" list forwarded to the device
//     (e.g. "framerate=30,pixel_format=nv12"), or "" for defaults.
func OpenDevice(format, url, options string) (IDecoder, error) {
	return openDeviceDecoder(format, url, options)
}

// DeviceInfo is one capture device reported by ListInputSources.
type DeviceInfo struct {
	// Name is the selector to hand OpenDevice as its url: "/dev/video0" under
	// v4l2, a DirectShow unique name under dshow — dshow additionally wants the
	// "video="/"audio=" prefix, which it does not include.
	Name string
	// Description is the human-friendly name ("Logitech BRIO"). dshow accepts
	// it as a selector too, but it is not unique across identical cameras.
	Description string
	// MediaTypes is what the device can provide. Meaningful only when
	// MediaKnown is true; use HasMedia rather than reading it directly.
	MediaTypes []MediaType
	// MediaKnown reports whether MediaTypes was determined at all. False means
	// the backend could not say — not that the device provides nothing.
	MediaKnown bool
	// Default reports whether the format nominated this as its default device.
	Default bool
}

// HasMedia reports whether the device can provide mt. A device whose media
// could not be determined answers true: the caller must try it, since guessing
// "no" would drop a working camera.
//
// The inverse matters just as much. On Linux a node that is determined *not*
// to be video capture — the metadata node a UVC camera exposes alongside its
// real one — must be skipped, because opening it blocks indefinitely rather
// than failing.
func (d DeviceInfo) HasMedia(mt MediaType) bool {
	if !d.MediaKnown {
		return true
	}
	for _, t := range d.MediaTypes {
		if t == mt {
			return true
		}
	}
	return false
}

// ErrDeviceListUnsupported is returned by ListInputSources when the input
// format has no enumeration callback. avfoundation is the case that matters:
// macOS cameras are selected positionally ("0") instead, so a caller seeing
// this should fall back to a platform default rather than report no camera.
var ErrDeviceListUnsupported = errors.New("goffmpeg: input format does not support device enumeration")

// ErrDeviceListUnavailable is returned when the backend itself cannot
// enumerate, whatever the format. It is specific to purego: that backend
// dlopens the prebuilt libgoffmpeg the companion modules ship, and a library
// from a release before enumeration existed exports none of the symbols. The
// cgo backend compiles the bridge from source and never hits this.
//
// It is separate from ErrDeviceListUnsupported because the remedy differs —
// rebuild or update the shared library, rather than fall back to positional
// device selection.
var ErrDeviceListUnavailable = errors.New("goffmpeg: the loaded libgoffmpeg exports no device enumeration — rebuild the shared library, or build with cgo")

// ErrOpenOptionsUnavailable is returned by OpenWithOptions under purego when
// the loaded libgoffmpeg predates per-open options and exports no
// decoder_open_opts. Same cause and same remedy as ErrDeviceListUnavailable.
//
// It is reported only for a non-empty options string: with no options to lose,
// OpenWithOptions falls back to the plain entry point and succeeds.
var ErrOpenOptionsUnavailable = errors.New("goffmpeg: the loaded libgoffmpeg accepts no open options — rebuild the shared library, or build with cgo")

// ErrSkipPassed is returned by SkipTo for a position that has been passed.
var ErrSkipPassed = errors.New("goffmpeg: the position to skip to has been passed")

// ErrSkipUnavailable is returned by SkipTo under purego when the loaded
// libgoffmpeg predates it. Same cause and same remedy as
// ErrDeviceListUnavailable.
var ErrSkipUnavailable = errors.New("goffmpeg: the loaded libgoffmpeg exports no decoder_skip — rebuild the shared library, or build with cgo")

// ErrDeviceListNoDevices is returned when the host produced no device list at
// all, which in practice means it has no capture hardware attached.
//
// It is separate from a generic failure because the remedy is different and
// because a caller usually wants to carry on: no camera on this machine is an
// ordinary state, not a fault, and it should be as distinguishable as
// avfoundation's "cannot enumerate" already is.
//
// Only dshow produces it. v4l2 walks /dev and reports an empty list with a nil
// error when it finds nothing; avfoundation cannot enumerate at all and
// reports ErrDeviceListUnsupported. dshow instead answers AVERROR(EIO) with
// "Could not enumerate %s devices (or none found)", conflating an absent
// device set with a broken enumerator — so this cannot promise the enumerator
// was healthy, only that nothing came back.
//
// It is deliberately not "no camera". dshow_get_device_list tolerates the
// video cycle's EIO and returns the audio cycle's result, so a machine with
// working cameras but no microphone reports this too, and libavdevice discards
// the devices it had already collected on the way out.
var ErrDeviceListNoDevices = errors.New("goffmpeg: no capture devices could be enumerated on this host")

// ErrAgain reports that no data was ready yet and Next should simply be called
// again. It is neither a failure nor an end of stream.
//
// It comes from live capture: a device read non-blockingly answers "no packet
// yet" with EAGAIN, which on a camera is the ordinary state between frames.
// Treated as fatal it ends a capture almost immediately — the run in #4 got two
// frames in ~30ms before the stream was declared over.
//
// A capture loop therefore has to distinguish three things:
//
//	for {
//		mt, err := dec.Next()
//		switch {
//		case errors.Is(err, ErrAgain):
//			time.Sleep(5 * time.Millisecond) // nothing yet; see below
//			continue
//		case err != nil:
//			return err // the device really is gone
//		case mt == MediaTypeNone:
//			return nil // end of stream
//		}
//		// ... mt is MediaTypeVideo or MediaTypeAudio
//	}
//
// The sleep is the caller's to choose and is not optional: Next does not block
// waiting for a frame, so a bare `continue` busy-waits a core between frames.
var ErrAgain = errors.New("goffmpeg: no data available yet")

// ErrVideoNotBuilt is GetRGBA's answer in a build with the goffmpeg_novideo
// tag, which decodes audio only: no video frame ever arrives there.
var ErrVideoNotBuilt = errors.New("goffmpeg: built without video (the goffmpeg_novideo tag)")

// ErrFrameSizeChanged is GetRGBA's answer for a frame whose size differs from
// VideoInfo's: a stream that changed resolution partway through (#63). The
// buffer was sized from VideoInfo, so the frame is not converted and the buffer
// is left as it was. Every frame after the change gets it too; the caller
// drops those frames.
var ErrFrameSizeChanged = errors.New("goffmpeg: the video frame's size no longer matches VideoInfo")

// checkRGBABuffer refuses a buffer the bridge would write past or garble.
// decoder_get_rgba writes VideoInfo's height rows of 4*width bytes each, packed,
// whatever the image says. With no video stream (width 0) the bridge writes
// nothing, so any buffer is accepted and the bridge reports why.
func checkRGBABuffer(rgba *image.RGBA, info VideoInfo) error {
	if rgba == nil || len(rgba.Pix) == 0 {
		return errors.New("goffmpeg: GetRGBA: invalid buffer")
	}
	if info.Width <= 0 || info.Height <= 0 {
		return nil
	}
	if rgba.Stride != 4*info.Width || len(rgba.Pix) < 4*info.Width*info.Height {
		return fmt.Errorf("goffmpeg: GetRGBA: buffer is %v with stride %d, want %dx%d (VideoInfo) with stride %d",
			rgba.Rect.Size(), rgba.Stride, info.Width, info.Height, 4*info.Width)
	}
	return nil
}

// rgbaResult turns decoder_get_rgba's result into GetRGBA's error. The bridge
// returns sws_scale's row count on success, -1 when there is no frame to
// convert or no scaler for its pixel format, -2 for a frame whose size differs
// from VideoInfo, -8 in a novideo build, and otherwise sws_scale's AVERROR.
func rgbaResult(rc int, info VideoInfo) error {
	switch {
	case rc > 0:
		return nil
	case rc == -8:
		return ErrVideoNotBuilt
	case rc == -2:
		return fmt.Errorf("%w (VideoInfo is %dx%d)", ErrFrameSizeChanged, info.Width, info.Height)
	case rc == -1:
		return errors.New("goffmpeg: GetRGBA: no decoded video frame to convert, or no scaler for its pixel format")
	case rc == 0:
		return errors.New("goffmpeg: GetRGBA: the scaler converted no rows")
	default:
		return fmt.Errorf("goffmpeg: GetRGBA: %w", AVError(rc))
	}
}

// ErrNoDecoder reports an input this build can decode none of: it has a video
// or audio stream, or both, and no decoder for any of them (#41). The error
// names the codecs. An input with one stream this build decodes opens anyway,
// and VideoInfo or AudioInfo names the other in MissingDecoder.
//
// Next returns an error wrapping it too, on Android and iOS, when the
// platform's own decoder opened and then returned no frame (#95, #77): their
// AAC decoders, and Apple's H.264 decoder on iOS. It names that decoder.
var ErrNoDecoder = errors.New("goffmpeg: this build has no decoder for any stream of the input")

// ErrUnrecognizedInput reports an input no demuxer in this build recognizes:
// a container format the build leaves out, or data that isn't media at all
// (#41). FFmpeg reports both as AVERROR_INVALIDDATA, which the error wraps.
var ErrUnrecognizedInput = errors.New("goffmpeg: no demuxer in this build recognizes the input, or it is not media")

// openError turns a failed open into an error. rc is the bridge's code and
// averr the AVERROR it reported for a -1 (0 when there is none, or the loaded
// libgoffmpeg is too old to report one). what names the input. missing names
// the codecs decoder_missing found for GOFFMPEG_NO_DECODER, video then audio,
// either one empty.
func openError(what string, rc, averr int, options string, missing [2]string) error {
	switch {
	case rc == -8:
		return fmt.Errorf("goffmpeg: malformed open options %q", options)
	case rc == -9:
		var names []string
		if missing[0] != "" {
			names = append(names, "video "+missing[0])
		}
		if missing[1] != "" {
			names = append(names, "audio "+missing[1])
		}
		if len(names) == 0 {
			return fmt.Errorf("%w (%s)", ErrNoDecoder, what)
		}
		return fmt.Errorf("%w (%s): %s", ErrNoDecoder, what, strings.Join(names, ", "))
	case rc == -1 && AVError(averr) == avErrorInvalidData:
		return fmt.Errorf("%w (%s): %w", ErrUnrecognizedInput, what, AVError(averr))
	case rc == -1 && averr != 0:
		return fmt.Errorf("goffmpeg: opening %s: %w", what, AVError(averr))
	default:
		return fmt.Errorf("goffmpeg: opening %s failed: %d", what, rc)
	}
}

// AVError is an FFmpeg AVERROR code reported by the decoder.
//
// It exists so a caller can classify a failure without parsing a formatted
// string, which used to be the only handle on it (#4):
//
//	var averr goffmpeg.AVError
//	if errors.As(err, &averr) && int(averr) == -16 { /* EBUSY */ }
//
// The value is FFmpeg's own convention: an errno-derived code is the negated
// errno (AVERROR(EBUSY) is -16), and the rest are FFmpeg's packed FFERRTAG
// constants, which are large negatives.
type AVError int

func (e AVError) Error() string {
	// FFERRTAG-packed constants are large negatives; errno-derived ones are
	// small, and for those the platform can usually name the code.
	if n := -int(e); n > 0 && n < 1024 {
		if s := errnoText(n); s != "" {
			return fmt.Sprintf("goffmpeg: decoder error: %d (%s)", int(e), s)
		}
	}
	if e == avErrorEOF {
		return fmt.Sprintf("goffmpeg: decoder error: %d (end of file)", int(e))
	}
	if e == avErrorInvalidData {
		return fmt.Sprintf("goffmpeg: decoder error: %d (invalid data)", int(e))
	}
	if e == avErrorProtocolNotFound {
		return fmt.Sprintf("goffmpeg: decoder error: %d (protocol not found)", int(e))
	}
	return fmt.Sprintf("goffmpeg: decoder error: %d", int(e))
}

// avErrorEOF mirrors AVERROR_EOF, which FFmpeg builds with FFERRTAG('E','O','F',' ').
// decoder_next maps it to a clean 0 before it reaches Go, so this is only for
// naming the value if it ever arrives by another route.
const avErrorEOF AVError = -('E' | 'O'<<8 | 'F'<<16 | ' '<<24)

// avErrorInvalidData mirrors AVERROR_INVALIDDATA, FFERRTAG('I','N','D','A'):
// what avformat_open_input returns when no demuxer recognizes the input.
const avErrorInvalidData AVError = -('I' | 'N'<<8 | 'D'<<16 | 'A'<<24)

// avErrorProtocolNotFound mirrors AVERROR_PROTOCOL_NOT_FOUND,
// FFERRTAG(0xF8,'P','R','O'): a URL whose scheme the build has no protocol
// for, as https on Android, which is built without TLS.
const avErrorProtocolNotFound AVError = -(0xF8 | 'P'<<8 | 'R'<<16 | 'O'<<24)

// avErrorExit mirrors AVERROR_EXIT, FFERRTAG('E','X','I','T'): what FFmpeg
// returns from an operation its interrupt callback stopped. Seek and Next
// report it after Interrupt even where FFmpeg did not check (#37).
const avErrorExit AVError = -('E' | 'X'<<8 | 'I'<<16 | 'T'<<24)

// goffmpegAgain mirrors GOFFMPEG_AGAIN in bridge.h.
const goffmpegAgain = 3

// goffmpegTruncated mirrors GOFFMPEG_TRUNCATED in bridge.h.
const goffmpegTruncated = 4

// goffmpegNoAudioFrame mirrors GOFFMPEG_NO_AUDIO_FRAME in bridge.h.
const goffmpegNoAudioFrame = 5

// goffmpegNoVideoFrame mirrors GOFFMPEG_NO_VIDEO_FRAME in bridge.h.
const goffmpegNoVideoFrame = 6

// goffmpegPassed mirrors GOFFMPEG_PASSED in bridge.h.
const goffmpegPassed = 7

// noFrameError is what Next returns when the phone's own decoder opened and
// returned no frame (#95, #77 decision A): it failed before its first frame,
// reached the end of the input without one, or took many packets and
// answered none, as it does for data it cannot decode. For audio that is
// Android's or Apple's AAC decoder, for video Apple's H.264 decoder on iOS.
// It wraps ErrNoDecoder, because the stream cannot play: the phones carry no
// FFmpeg decoder to try instead (#77). media is "audio" or "video"; decoder
// names it ("aac_mediacodec", "aac_at", "h264_videotoolbox"), empty when a
// backend cannot say.
type noFrameError struct{ media, decoder string }

func (e *noFrameError) Error() string {
	d := e.decoder
	if d == "" {
		d = "the " + e.media + " decoder"
	}
	return fmt.Sprintf("goffmpeg: %s: %s opened and returned no frame, and this build has no other decoder for it", e.media, d)
}

func (e *noFrameError) Unwrap() error { return ErrNoDecoder }

// nameDecoder fills in the decoder a noFrameError is about, which nextResult
// cannot see.
func nameDecoder(mt MediaType, err error, audio, video func() string) (MediaType, error) {
	if e, ok := err.(*noFrameError); ok && e.decoder == "" {
		if e.media == "video" {
			e.decoder = video()
		} else {
			e.decoder = audio()
		}
	}
	return mt, err
}

// ErrStreamTruncated reports that the input stopped before the end of the
// stream although FFmpeg called it the end of the file: over http, a
// connection that dropped mid-file and a reconnect the server refused, as it
// does once a signed link has expired (belluikit/player#237). Without it a
// player took a song that stopped a minute in as finished. FFmpeg keeps the
// server's answer to itself, so a caller that wants the status asks the
// server again.
var ErrStreamTruncated = errors.New("goffmpeg: the stream ended early: the input stopped before its end")

// nextResult maps decoder_next's return code onto what Next reports. Both
// backends go through it so they classify identically — the same reason
// deviceListError exists.
func nextResult(res int) (MediaType, error) {
	// A bridge new enough to know about #4 has already folded EAGAIN into
	// goffmpegAgain. The raw-code arm below is for purego against an older
	// prebuilt libgoffmpeg, which returns the bare AVERROR: that backend
	// dlopens whatever the companion module shipped, so it can be paired
	// with a bridge predating this fix. Normalising both here means callers
	// have one thing to check, and errnoEAGAIN is the platform-correct value
	// on every target (11 on Linux, 35 on macOS).
	switch {
	case res == goffmpegAgain, res == -errnoEAGAIN:
		return MediaTypeNone, ErrAgain
	case res == goffmpegTruncated:
		return MediaTypeNone, ErrStreamTruncated
	case res == goffmpegNoAudioFrame:
		return MediaTypeNone, &noFrameError{media: "audio"}
	case res == goffmpegNoVideoFrame:
		return MediaTypeNone, &noFrameError{media: "video"}
	case res < 0:
		return MediaTypeNone, AVError(res)
	default:
		return MediaType(res), nil
	}
}

// openDeviceError maps the bridge's device-open result onto a Go error. Shared
// by both backends so they fail identically, as deviceListError already is.
//
// rc is the bridge's own code; averr is the AVERROR from avformat_open_input,
// or 0 when there was none to report — which is also what an older purego
// libgoffmpeg gives, since it predates the out-param entirely.
//
// There is deliberately no "the device refused this configuration" sentinel
// here, because libavdevice does not preserve enough to build an honest one.
// Only v4l2 propagates the real errno from the ioctl that refused. avfoundation
// discards it — add_video_device's return is tested for truthiness and thrown
// away, so its fail path answers AVERROR(EIO) for a rejected framerate and for
// "no capture device found" alike — and dshow answers EIO for nearly
// everything too. A sentinel keyed on EIO would fire on unrelated failures, and
// one keyed on EINVAL would never fire at all on the backend #5 was reported
// against. ListDeviceModes is the reliable answer to "what would this device
// accept"; the AVERROR here is the honest amount of detail about why the open
// failed.
func openDeviceError(format, url string, rc, averr int) error {
	switch {
	case rc == -3:
		return fmt.Errorf("goffmpeg: unknown input format %q", format)
	case rc == -7:
		return errors.New("goffmpeg: built without libavdevice")
	case rc == -2:
		return fmt.Errorf("goffmpeg: opened device %q %q, but could not read its streams", format, url)
	case averr != 0:
		return fmt.Errorf("goffmpeg: opening device %q %q: %w", format, url, AVError(averr))
	default:
		// No AVERROR to report: either the failure was not an open failure, or
		// the loaded bridge predates decoder_open_device_err.
		return fmt.Errorf("goffmpeg: opening device %q %q failed: %d", format, url, rc)
	}
}

// ListInputSources enumerates the capture devices an input device format can
// see — the programmatic form of `ffmpeg -f dshow -list_devices true -i dummy`.
//
// It exists because the device url is not uniform across platforms and only
// one of the shapes is guessable: v4l2 takes a device node and dshow takes a
// name with no positional form at all, so on Windows a camera cannot be opened
// without first being enumerated.
//
// Both video and audio sources come back (dshow lists both); filter with
// HasMedia. Returns ErrDeviceListUnsupported for a format that cannot
// enumerate, and an error for an unknown format or a failed enumeration. A
// successful call with no devices is an empty slice and a nil error.
func ListInputSources(format string) ([]DeviceInfo, error) {
	return listInputSources(format)
}

// DeviceMode is one configuration a capture device will accept.
type DeviceMode struct {
	// Format is the input format this mode came from — "v4l2", "dshow",
	// "avfoundation". Options needs it: the option that selects a compressed
	// format is not spelled the same on every backend.
	Format string
	Width  int
	Height int
	// MinFPS and MaxFPS bound the framerates this mode supports. They are
	// equal for a fixed-rate mode, and both 0 when the backend reported no
	// rate — v4l2 does that for a driver without VIDIOC_ENUM_FRAMEINTERVALS.
	// A range is kept as a range because that is what the hardware says:
	// flattening 1–60fps into sixty modes would invent entries.
	MinFPS float64
	MaxFPS float64
	// PixelFormat is libav's name for the raw layout ("nv12", "yuyv422").
	// Empty when the mode is compressed, or when the device's format has no
	// libav equivalent — the mode is still usable, just not by that name.
	PixelFormat string
	// Codec is set instead of PixelFormat when the device delivers the mode
	// compressed ("mjpeg", "h264"). At most one of the two is ever set.
	//
	// They are separate fields because the distinction is not cosmetic:
	// dshow validates pixel_format strictly as a pixel layout and rejects
	// "mjpeg" outright, so the two need different options. v4l2 happens to
	// accept either through one option, and avfoundation never delivers
	// compressed at all.
	Codec string
}

// Options renders the mode as an options string OpenDevice accepts:
//
//	video_size=1920x1080,framerate=60,pixel_format=nv12
//
// The framerate is MaxFPS, the fastest the mode allows; a caller wanting a
// different rate within the range should build the string itself. Fields the
// device did not report are left out rather than guessed at.
func (m DeviceMode) Options() string {
	var parts []string
	if m.Width > 0 && m.Height > 0 {
		parts = append(parts, fmt.Sprintf("video_size=%dx%d", m.Width, m.Height))
	}
	if m.MaxFPS > 0 {
		parts = append(parts, "framerate="+strconv.FormatFloat(m.MaxFPS, 'g', -1, 64))
	}
	switch {
	case m.Codec != "":
		// dshow keeps these apart; v4l2 resolves pixel_format as a codec
		// descriptor before a pixel format, so one name serves both there.
		if m.Format == "dshow" {
			parts = append(parts, "vcodec="+m.Codec)
		} else {
			parts = append(parts, "pixel_format="+m.Codec)
		}
	case m.PixelFormat != "":
		parts = append(parts, "pixel_format="+m.PixelFormat)
	}
	return strings.Join(parts, ",")
}

// String renders the mode the way FFmpeg prints its "Supported modes" list.
func (m DeviceMode) String() string {
	s := fmt.Sprintf("%dx%d", m.Width, m.Height)
	if m.MaxFPS > 0 {
		if m.MinFPS == m.MaxFPS {
			s += fmt.Sprintf("@%gfps", m.MaxFPS)
		} else {
			s += fmt.Sprintf("@[%g %g]fps", m.MinFPS, m.MaxFPS)
		}
	}
	if m.PixelFormat != "" {
		s += " " + m.PixelFormat
	} else if m.Codec != "" {
		s += " " + m.Codec
	}
	return s
}

// ErrDeviceModesUnsupported is returned by ListDeviceModes for a format with
// no mode query behind it. Every format libavdevice offers is in this position
// by default: none of avfoundation, v4l2 or dshow implements FFmpeg's
// create_device_capabilities, so each supported backend is queried natively,
// and one that has not been written yet says so here.
var ErrDeviceModesUnsupported = errors.New("goffmpeg: no capture-mode query for this input format")

// ErrDeviceModesUnavailable is the purego counterpart of
// ErrDeviceListUnavailable: the loaded libgoffmpeg predates mode enumeration
// and exports none of the symbols. Rebuild the shared library, or use cgo.
var ErrDeviceModesUnavailable = errors.New("goffmpeg: the loaded libgoffmpeg exports no capture-mode query — rebuild the shared library, or build with cgo")

// ErrDeviceNotFound is returned by ListDeviceModes when the selector names no
// device it can reach — a v4l2 node that does not exist or cannot be opened,
// an avfoundation index past the end of the camera list.
var ErrDeviceNotFound = errors.New("goffmpeg: no such capture device")

// ListDeviceModes reports the configurations one capture device will accept.
//
// It answers the question a failed OpenDevice cannot: libavdevice knows what
// the device supports, prints it to the log, and then fails with a code that
// carries none of it (#5). Rather than guess at a framerate the device might
// take, ask:
//
//	modes, err := goffmpeg.ListDeviceModes("avfoundation", "0")
//	if err == nil && len(modes) > 0 {
//		dec, err = goffmpeg.OpenDevice("avfoundation", "0", modes[0].Options())
//	}
//
// url is the same selector OpenDevice takes: "0" under avfoundation,
// "/dev/video0" under v4l2, a "video=<name>" under dshow.
//
// A device that opens but advertises nothing is an empty slice and a nil
// error. Returns ErrDeviceModesUnsupported for a format with no query behind
// it, and ErrDeviceNotFound when the selector matches no device.
func ListDeviceModes(format, url string) ([]DeviceMode, error) {
	return listDeviceModes(format, url)
}

// deviceModesError maps the bridge's GOFFMPEG_DEVICE_MODES_* codes onto Go
// errors. Shared by both backends, as deviceListError is.
func deviceModesError(format, url string, rc int) error {
	switch rc {
	case -2:
		return fmt.Errorf("goffmpeg: unknown input format %q", format)
	case -3:
		return ErrDeviceModesUnsupported
	case -4:
		return errors.New("goffmpeg: built without libavdevice")
	case -5:
		return fmt.Errorf("goffmpeg: %q %q: %w", format, url, ErrDeviceNotFound)
	default:
		return fmt.Errorf("goffmpeg: querying %q %q modes failed: %d", format, url, rc)
	}
}

// deviceListError maps the bridge's GOFFMPEG_DEVICE_LIST_* codes onto Go
// errors. Shared by both backends so they fail identically.
func deviceListError(format string, rc int) error {
	switch rc {
	case -2:
		return fmt.Errorf("goffmpeg: unknown input format %q", format)
	case -3:
		return ErrDeviceListUnsupported
	case -4:
		return errors.New("goffmpeg: built without libavdevice")
	case -5:
		return ErrDeviceListNoDevices
	default:
		return fmt.Errorf("goffmpeg: listing %q devices failed: %d", format, rc)
	}
}

// The bridge reports a device's media as a bitmask; these mirror the bit
// positions device_list_media_types sets, plus its "could not determine"
// answer, which is distinct from a mask of 0.
const (
	deviceMediaVideo   = 1 << 0
	deviceMediaAudio   = 1 << 1
	deviceMediaUnknown = -1
)

// mediaTypesFromMask expands that bitmask into what DeviceInfo carries: the
// media types, and whether they were determined at all.
func mediaTypesFromMask(mask int) ([]MediaType, bool) {
	if mask == deviceMediaUnknown {
		return nil, false
	}
	var out []MediaType
	if mask&deviceMediaVideo != 0 {
		out = append(out, MediaTypeVideo)
	}
	if mask&deviceMediaAudio != 0 {
		out = append(out, MediaTypeAudio)
	}
	return out, true
}
