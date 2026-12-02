//go:build !cgo

package goffmpeg

import (
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

type cDecoder struct {
	fmt_ctx        uintptr
	v_ctx          uintptr
	v_frame        uintptr
	sws_ctx        uintptr
	v_stream_idx   int32
	width          int32
	height         int32
	framerate      float64
	a_ctx          uintptr
	a_frame        uintptr
	swr_ctx        uintptr
	a_stream_idx   int32
	sample_rate    int32
	channels       int32
	audio_buf      uintptr
	audio_buf_size int32
	pkt            uintptr
	position       float64
	duration       float64
	// Mirrors the custom-IO tail of the C Decoder struct. The purego build has
	// no reader support, so these stay zero — but they must exist, because the
	// C side memsets sizeof(Decoder) bytes over this Go allocation and would
	// otherwise write past the end of it.
	avio_ctx      uintptr
	avio_buf      uintptr
	reader_handle int64
	swr_flushed   int32
	interrupt     uintptr
	// The hardware decoder's state (#65), a C allocation the bridge owns.
	hw uintptr
	// Packets sent to Android's audio decoder with no frame back (#95).
	a_unanswered int32
	// What SkipTo holds (#116), a C allocation the bridge owns.
	skip uintptr
}

// The bridge returns C int, which is 32 bits. These must be declared int32,
// not int: purego reads the full 64-bit return register, and on arm64 a C int
// comes back in w0 with the upper half of x0 unspecified — so a negative value
// arrives zero-extended. Declaring int turns a -1 into 4294967295 and silently
// kills every `if res < 0` check. Convert at the call site instead.
var (
	decoder_open      func(d *cDecoder, url *byte) int32
	decoder_open_opts func(d *cDecoder, url *byte, options *byte) int32
	// nil against a libgoffmpeg older than #41; openDecoder falls back to
	// decoder_open_opts and has no AVERROR to report.
	decoder_open_opts_err func(d *cDecoder, url *byte, options *byte, averr *int32) int32
	// nil against a libgoffmpeg older than #41; MissingDecoder then reads
	// empty, and ErrNoDecoder names no codec.
	decoder_missing func(d *cDecoder, media int32) string
	// nil against a libgoffmpeg older than #65; videoDecoder then reads empty.
	decoder_video_decoder func(d *cDecoder) string
	// nil against a libgoffmpeg older than #95; audioDecoder then reads empty.
	decoder_audio_decoder func(d *cDecoder) string
	decoder_open_device   func(d *cDecoder, format *byte, url *byte, options *byte) int32
	// nil against a libgoffmpeg older than #5; openDeviceDecoder falls back to
	// decoder_open_device and simply has no AVERROR to report.
	decoder_open_device_err func(d *cDecoder, format *byte, url *byte, options *byte, averr *int32) int32
	decoder_next            func(d *cDecoder) int32
	decoder_get_rgba        func(d *cDecoder, buffer *byte) int32
	decoder_get_audio       func(d *cDecoder, buffer **byte) int32
	decoder_close           func(d *cDecoder)
	decoder_seek            func(d *cDecoder, seconds float64) int32
	// nil against a libgoffmpeg older than #116; SkipTo then says so.
	decoder_skip func(d *cDecoder, seconds float64) int32
	// nil against a libgoffmpeg older than decoder_interrupt; Interrupt then
	// does nothing.
	decoder_interrupt func(d *cDecoder)
	// nil against a libgoffmpeg older than #64; GetYCbCr then reports that
	// the library cannot hand out planes, and GetRGBA still converts.
	decoder_get_yuv          func(d *cDecoder, y *byte, yStride int32, u, v *byte, cStride int32) int32
	decoder_frame_colorspace func(d *cDecoder) int32
	decoder_frame_full_range func(d *cDecoder) int32
	decoder_frame_pix_fmt    func(d *cDecoder) string

	decoder_set_audio_channels func(d *cDecoder, channels int32) int32

	// nil against a libgoffmpeg older than #24. Only TestDecoderStructSize
	// calls it, to catch cDecoder drifting from the C struct it mirrors.
	decoder_struct_size func() int32

	// These mirror the C signatures exactly, int32 for C int: the return
	// register's upper half is not sign-extended, so binding a C int as Go int
	// turns -2 into 4294967294. Convert after the call, not in the signature.
	device_list_open        func(format *byte, list *uintptr) int32
	device_list_count       func(list uintptr) int32
	device_list_name        func(list uintptr, i int32) string
	device_list_description func(list uintptr, i int32) string
	device_list_media_types func(list uintptr, i int32) int32
	device_list_default     func(list uintptr) int32

	// Capture-mode enumeration. Probed as its own group: it arrived after
	// device_list_*, so a library can export one and not the other.
	device_modes_open         func(format *byte, url *byte, modes *uintptr) int32
	device_modes_count        func(modes uintptr) int32
	device_modes_width        func(modes uintptr, i int32) int32
	device_modes_height       func(modes uintptr, i int32) int32
	device_modes_min_fps      func(modes uintptr, i int32) float64
	device_modes_max_fps      func(modes uintptr, i int32) float64
	device_modes_pixel_format func(modes uintptr, i int32) string
	device_modes_is_codec     func(modes uintptr, i int32) int32
	device_modes_free         func(modes uintptr)
	device_list_free          func(list uintptr)
)

func init() {
	libName := "libgoffmpeg.so"
	if runtime.GOOS == "darwin" {
		libName = "libgoffmpeg.dylib"
	} else if runtime.GOOS == "windows" {
		libName = "libgoffmpeg.dll"
	}

	// Artifacts are laid out per platform (see BUILDING.md), so the directory
	// carries the target triple. This path is relative to the working
	// directory, which really only holds while developing inside this module;
	// a deployed binary is expected to find the library through the system
	// search path, or to use the cgo backend instead.
	target := runtime.GOOS + "_" + runtime.GOARCH
	libPath, _ := filepath.Abs(filepath.Join("internal", "libav", "dist", target, "lib", libName))
	lib, err := loadLibrary(libPath)
	if err != nil {
		lib, err = loadLibrary(libName)
		if err != nil {
			fmt.Fprintf(os.Stderr, "failed to load %s: %v\n", libName, err)
			return
		}
	}

	purego.RegisterLibFunc(&decoder_open, lib, "decoder_open")
	purego.RegisterLibFunc(&decoder_open_device, lib, "decoder_open_device")
	purego.RegisterLibFunc(&decoder_next, lib, "decoder_next")
	purego.RegisterLibFunc(&decoder_get_rgba, lib, "decoder_get_rgba")
	purego.RegisterLibFunc(&decoder_get_audio, lib, "decoder_get_audio")
	purego.RegisterLibFunc(&decoder_close, lib, "decoder_close")
	purego.RegisterLibFunc(&decoder_seek, lib, "decoder_seek")
	purego.RegisterLibFunc(&decoder_set_audio_channels, lib, "decoder_set_audio_channels")

	// FFmpeg's log level, applied at once: the package's default level is
	// LogError (see SetLogLevel, #19). The bridge exports it as
	// decoder_log_*, because a libgoffmpeg that loads FFmpeg as shared
	// libraries does not export av_log_* on Windows (#40). A libgoffmpeg with
	// FFmpeg linked in, from before that, exports FFmpeg's own symbol instead.
	// Probed like the bridge's later additions.
	switch {
	case hasSymbol(lib, "decoder_log_set_level") && hasSymbol(lib, "decoder_log_get_level"):
		purego.RegisterLibFunc(&av_log_set_level, lib, "decoder_log_set_level")
		purego.RegisterLibFunc(&av_log_get_level, lib, "decoder_log_get_level")
		_ = setLogLevel(LogError)
	case hasSymbol(lib, "av_log_set_level") && hasSymbol(lib, "av_log_get_level"):
		purego.RegisterLibFunc(&av_log_set_level, lib, "av_log_set_level")
		purego.RegisterLibFunc(&av_log_get_level, lib, "av_log_get_level")
		_ = setLogLevel(LogError)
	}

	// Per-open options arrived after enumeration and have the same problem: a
	// library from an older release does not export the symbol, and
	// RegisterLibFunc panics rather than reporting that. Probed separately from
	// the enumeration block below so a library that has one but not the other
	// still binds what it has.
	if hasSymbol(lib, "decoder_open_opts") {
		purego.RegisterLibFunc(&decoder_open_opts, lib, "decoder_open_opts")
	}
	// Missing decoders (#41): newer than decoder_open_opts, and probed apart
	// from it for the same reason.
	if hasSymbol(lib, "decoder_open_opts_err") {
		purego.RegisterLibFunc(&decoder_open_opts_err, lib, "decoder_open_opts_err")
	}
	if hasSymbol(lib, "decoder_missing") {
		purego.RegisterLibFunc(&decoder_missing, lib, "decoder_missing")
	}
	if hasSymbol(lib, "decoder_video_decoder") {
		purego.RegisterLibFunc(&decoder_video_decoder, lib, "decoder_video_decoder")
	}
	if hasSymbol(lib, "decoder_audio_decoder") {
		purego.RegisterLibFunc(&decoder_audio_decoder, lib, "decoder_audio_decoder")
	}

	// Same probe for the device-open AVERROR out-param. Its absence is not
	// worth reporting to the caller the way ErrOpenOptionsUnavailable is —
	// nothing is lost but the detail in the error message, and the open itself
	// behaves identically.
	if hasSymbol(lib, "decoder_open_device_err") {
		purego.RegisterLibFunc(&decoder_open_device_err, lib, "decoder_open_device_err")
	}

	if hasSymbol(lib, "decoder_get_yuv") {
		purego.RegisterLibFunc(&decoder_get_yuv, lib, "decoder_get_yuv")
		purego.RegisterLibFunc(&decoder_frame_colorspace, lib, "decoder_frame_colorspace")
		purego.RegisterLibFunc(&decoder_frame_full_range, lib, "decoder_frame_full_range")
		purego.RegisterLibFunc(&decoder_frame_pix_fmt, lib, "decoder_frame_pix_fmt")
	}
	if hasSymbol(lib, "decoder_interrupt") {
		purego.RegisterLibFunc(&decoder_interrupt, lib, "decoder_interrupt")
	}
	if hasSymbol(lib, "decoder_skip") {
		purego.RegisterLibFunc(&decoder_skip, lib, "decoder_skip")
	}
	if hasSymbol(lib, "decoder_struct_size") {
		purego.RegisterLibFunc(&decoder_struct_size, lib, "decoder_struct_size")
	}

	// Device enumeration arrived after the shared bridge started shipping
	// prebuilt in the goffmpeg-libs companion modules, so a library from an
	// older release exports none of these symbols. RegisterLibFunc panics on a
	// missing symbol, hence the probe: an old library leaves the bindings nil
	// and ListInputSources reports that, rather than taking the process down.
	if !hasSymbol(lib, "device_list_open") {
		return
	}
	purego.RegisterLibFunc(&device_list_open, lib, "device_list_open")
	purego.RegisterLibFunc(&device_list_count, lib, "device_list_count")
	purego.RegisterLibFunc(&device_list_name, lib, "device_list_name")
	purego.RegisterLibFunc(&device_list_description, lib, "device_list_description")
	purego.RegisterLibFunc(&device_list_media_types, lib, "device_list_media_types")
	purego.RegisterLibFunc(&device_list_default, lib, "device_list_default")
	purego.RegisterLibFunc(&device_list_free, lib, "device_list_free")

	// Its own probe, for the same reason the block above has one: mode
	// enumeration is newer still, so a library can export device_list_* and
	// none of these. listDeviceModes reports ErrDeviceModesUnavailable then.
	if !hasSymbol(lib, "device_modes_open") {
		return
	}
	purego.RegisterLibFunc(&device_modes_open, lib, "device_modes_open")
	purego.RegisterLibFunc(&device_modes_count, lib, "device_modes_count")
	purego.RegisterLibFunc(&device_modes_width, lib, "device_modes_width")
	purego.RegisterLibFunc(&device_modes_height, lib, "device_modes_height")
	purego.RegisterLibFunc(&device_modes_min_fps, lib, "device_modes_min_fps")
	purego.RegisterLibFunc(&device_modes_max_fps, lib, "device_modes_max_fps")
	purego.RegisterLibFunc(&device_modes_pixel_format, lib, "device_modes_pixel_format")
	purego.RegisterLibFunc(&device_modes_is_codec, lib, "device_modes_is_codec")
	purego.RegisterLibFunc(&device_modes_free, lib, "device_modes_free")
}

// av_log_set_level and av_log_get_level are nil against a library that
// exports neither the bridge's decoder_log_* nor FFmpeg's av_log_*.
var (
	av_log_set_level func(level int32)
	av_log_get_level func() int32
)

// logLevel is FFmpeg's current level, or LogInfo, its default, when the
// library cannot report it.
func logLevel() LogLevel {
	if av_log_get_level == nil {
		return LogInfo
	}
	return LogLevel(av_log_get_level())
}

func setLogLevel(level LogLevel) error {
	if av_log_set_level == nil {
		return ErrLogLevelUnavailable
	}
	av_log_set_level(int32(level))
	return nil
}

// listDeviceModes mirrors the cgo backend, reading the list through the
// bridge's accessors.
func listDeviceModes(format, url string) ([]DeviceMode, error) {
	if device_modes_open == nil {
		return nil, ErrDeviceModesUnavailable
	}
	cFormat := []byte(format + "\x00")
	cURL := []byte(url + "\x00")

	var modes uintptr
	if rc := int(device_modes_open(&cFormat[0], &cURL[0], &modes)); rc < 0 {
		return nil, deviceModesError(format, url, rc)
	}
	defer device_modes_free(modes)

	n := int(device_modes_count(modes))
	out := make([]DeviceMode, 0, n)
	for i := 0; i < n; i++ {
		m := DeviceMode{
			Format: format,
			Width:  int(device_modes_width(modes, int32(i))),
			Height: int(device_modes_height(modes, int32(i))),
			MinFPS: device_modes_min_fps(modes, int32(i)),
			MaxFPS: device_modes_max_fps(modes, int32(i)),
		}
		name := device_modes_pixel_format(modes, int32(i))
		if device_modes_is_codec(modes, int32(i)) != 0 {
			m.Codec = name
		} else {
			m.PixelFormat = name
		}
		out = append(out, m)
	}
	return out, nil
}

// listInputSources mirrors the cgo backend, reading the list through the
// bridge's accessors — purego cannot walk AVDeviceInfoList itself, which is
// why the C side hands back a handle instead of the struct.
func listInputSources(format string) ([]DeviceInfo, error) {
	if device_list_open == nil {
		return nil, ErrDeviceListUnavailable
	}
	cFormat := []byte(format + "\x00")

	var list uintptr
	if rc := device_list_open(&cFormat[0], &list); rc < 0 {
		return nil, deviceListError(format, int(rc))
	}
	defer device_list_free(list)

	// The count comes from the list rather than from device_list_open's return
	// value; both report it, but reading the list cannot disagree with it.
	n := device_list_count(list)
	def := device_list_default(list)
	out := make([]DeviceInfo, 0, n)
	for i := int32(0); i < n; i++ {
		media, known := mediaTypesFromMask(int(device_list_media_types(list, i)))
		out = append(out, DeviceInfo{
			Name:        device_list_name(list, i),
			Description: device_list_description(list, i),
			MediaTypes:  media,
			MediaKnown:  known,
			Default:     i == def,
		})
	}
	return out, nil
}

type puregoDecoder struct {
	d cDecoder
	// audio holds the caller's channel and rate requests, so rebuilding the
	// resampler for one keeps the other.
	audio audioRequest
	// missing is decoder_missing's answer at open, video then audio.
	missing [2]string
	// video is VideoInfo.Stream, read at open (#107): the bridge allocates
	// the video frame only once a video decoder opened.
	video bool

	// mu orders Interrupt against Close, which frees the flag Interrupt sets.
	mu     sync.Mutex
	closed bool

	interrupted interruptState
}

func openDecoder(url, options string) (IDecoder, error) {
	if decoder_open == nil {
		return nil, errors.New("library not loaded")
	}
	// A library too old to take options can still open the url. Say so only
	// when options were actually asked for — silently dropping them would turn
	// a missing timeout into a hang with no explanation.
	if decoder_open_opts == nil && options != "" {
		return nil, ErrOpenOptionsUnavailable
	}

	d := &puregoDecoder{}
	cUrl := []byte(url + "\x00")

	var res int
	var averr int32
	cOpts := []byte(options + "\x00")
	switch {
	case decoder_open_opts_err != nil:
		res = int(decoder_open_opts_err(&d.d, &cUrl[0], &cOpts[0], &averr))
	case decoder_open_opts != nil:
		res = int(decoder_open_opts(&d.d, &cUrl[0], &cOpts[0]))
	default:
		res = int(decoder_open(&d.d, &cUrl[0]))
	}
	d.missing = puregoMissing(&d.d)
	if res != 0 {
		// A failed open can leave the interrupt flag, and a format context
		// whose streams could not be read, behind.
		decoder_close(&d.d)
		return nil, openError(fmt.Sprintf("%q", url), res, int(averr), options, d.missing)
	}
	d.video = d.d.v_frame != 0
	return d, nil
}

// puregoMissing reads decoder_missing for video and audio, before
// decoder_close frees what the names come from. Empty against a libgoffmpeg
// that doesn't export it.
func puregoMissing(d *cDecoder) [2]string {
	if decoder_missing == nil {
		return [2]string{}
	}
	return [2]string{decoder_missing(d, 1), decoder_missing(d, 2)}
}

// openReaderDecoder is unsupported on the purego backend: feeding libavformat
// from an io.Reader means C calling back into Go, which the cgo build does via
// //export. bridge_reader.c is therefore left out of the shared library, and
// libgoffmpeg exports no decoder_open_reader symbol to bind here.
func openReaderDecoder(r io.Reader, options string) (IDecoder, error) {
	return nil, errors.New("goffmpeg: OpenReader requires cgo — build with CGO_ENABLED=1, or use Open with a path or URL")
}

func openDeviceDecoder(format, url, options string) (IDecoder, error) {
	if decoder_open_device == nil {
		return nil, errors.New("library not loaded")
	}
	d := &puregoDecoder{}
	cFormat := []byte(format + "\x00")
	cURL := []byte(url + "\x00")
	cOpts := []byte(options + "\x00")
	var averr int32
	var res int
	if decoder_open_device_err != nil {
		res = int(decoder_open_device_err(&d.d, &cFormat[0], &cURL[0], &cOpts[0], &averr))
	} else {
		res = int(decoder_open_device(&d.d, &cFormat[0], &cURL[0], &cOpts[0]))
	}
	d.missing = puregoMissing(&d.d)
	if res != 0 {
		decoder_close(&d.d)
		if res == -9 {
			return nil, openError(fmt.Sprintf("device %q %q", format, url), res, 0, options, d.missing)
		}
		return nil, openDeviceError(format, url, res, int(averr))
	}
	d.video = d.d.v_frame != 0
	return d, nil
}

// videoDecoder is decoder_video_decoder: what decoded the last video frame
// (#65), empty with no video or against an older libgoffmpeg.
func (d *puregoDecoder) videoDecoder() string {
	if decoder_video_decoder == nil {
		return ""
	}
	return decoder_video_decoder(&d.d)
}

func (d *puregoDecoder) VideoInfo() VideoInfo {
	return VideoInfo{Width: int(d.d.width), Height: int(d.d.height), Framerate: d.d.framerate, Stream: d.video, MissingDecoder: d.missing[0]}
}

func (d *puregoDecoder) AudioInfo() AudioInfo {
	return AudioInfo{SampleRate: int(d.d.sample_rate), Channels: int(d.d.channels), MissingDecoder: d.missing[1]}
}

func (d *puregoDecoder) Position() float64 {
	return d.d.position
}

// audioDecoder is decoder_audio_decoder: the decoder the audio stream opened
// with, empty with no audio or against an older libgoffmpeg.
func (d *puregoDecoder) audioDecoder() string {
	if decoder_audio_decoder == nil {
		return ""
	}
	return decoder_audio_decoder(&d.d)
}

func (d *puregoDecoder) Next() (MediaType, error) {
	mt, err := d.interrupted.nextResult(d.bridgeNext())
	return nameDecoder(mt, err, d.audioDecoder, d.videoDecoder)
}

func (d *puregoDecoder) bridgeNext() int { return int(decoder_next(&d.d)) }

func (d *puregoDecoder) GetRGBA(rgba *image.RGBA) error {
	info := d.VideoInfo()
	if err := checkRGBABuffer(rgba, info); err != nil {
		return err
	}
	return rgbaResult(int(decoder_get_rgba(&d.d, &rgba.Pix[0])), info)
}

var _ YCbCrDecoder = (*puregoDecoder)(nil)

func (d *puregoDecoder) GetYCbCr(dst *image.YCbCr) (YCbCrInfo, error) {
	if decoder_get_yuv == nil {
		return YCbCrInfo{}, errYUVUnavailable
	}
	if d.d.v_frame == 0 {
		return YCbCrInfo{}, yuvResult(int(decoder_get_yuv(&d.d, nil, 0, nil, nil, 0)), "")
	}
	w, h := int(d.d.width), int(d.d.height)
	if err := checkYCbCr(dst, w, h); err != nil {
		return YCbCrInfo{}, err
	}
	res := int(decoder_get_yuv(&d.d, &dst.Y[0], int32(dst.YStride), &dst.Cb[0], &dst.Cr[0], int32(dst.CStride)))
	if res != 0 {
		return YCbCrInfo{}, yuvResult(res, decoder_frame_pix_fmt(&d.d))
	}
	return colorInfo(int(decoder_frame_colorspace(&d.d)), decoder_frame_full_range(&d.d) != 0, h), nil
}

func (d *puregoDecoder) GetAudio() ([]byte, error) {
	var ptr *byte
	size := int(decoder_get_audio(&d.d, &ptr))
	if size < 0 {
		return nil, fmt.Errorf("audio error: %d", size)
	}
	if size == 0 {
		return nil, nil
	}
	out := make([]byte, size)
	copy(out, unsafe.Slice(ptr, size))
	return out, nil
}

func (d *puregoDecoder) Interrupt() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed || decoder_interrupt == nil {
		return
	}
	decoder_interrupt(&d.d)
	d.interrupted.set.Store(true)
}

func (d *puregoDecoder) Close() {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	d.closed = true
	d.mu.Unlock()
	decoder_close(&d.d)
}

func (d *puregoDecoder) Duration() float64 {
	return d.d.duration
}

func (d *puregoDecoder) SetAudioChannels(n int) error {
	if decoder_set_audio_channels == nil {
		return errors.New("library not loaded")
	}
	if res := int(decoder_set_audio_channels(&d.d, int32(n))); res < 0 {
		return fmt.Errorf("set audio channels to %d failed: %d", n, res)
	}
	d.audio.channels = n
	return nil
}

func (d *puregoDecoder) SetAudioSampleRate(rate int) error {
	if decoder_set_audio_channels == nil {
		return errors.New("library not loaded")
	}
	return d.audio.setRate(rate, &d.d.sample_rate, func(channels int) int {
		return int(decoder_set_audio_channels(&d.d, int32(channels)))
	})
}

func (d *puregoDecoder) Seek(seconds float64) error {
	if decoder_seek == nil {
		return errors.New("library not loaded")
	}
	return d.interrupted.seekResult(d.bridgeSeek(seconds))
}

func (d *puregoDecoder) bridgeSeek(seconds float64) int {
	return int(decoder_seek(&d.d, seconds))
}

func (d *puregoDecoder) SkipTo(seconds float64) error {
	if decoder_skip == nil {
		return ErrSkipUnavailable
	}
	return d.interrupted.skipResult(int(decoder_skip(&d.d, seconds)))
}

// missingDecoderSupported reports whether the loaded libgoffmpeg exports what
// #41's reporting needs: decoder_missing, and decoder_open_opts_err for the
// AVERROR. One built before them opens as before and names nothing.
func missingDecoderSupported() bool {
	return decoder_missing != nil && decoder_open_opts_err != nil
}
