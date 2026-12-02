package goffmpeg

import (
	"os/exec"
	"runtime"
	"strings"
)

// androidEmulator reports Android's emulator. Its hardware H.264 decoder,
// c2.goldfish.h264.decoder, takes 15 packets and then stalls, so the bridge
// falls back to c2.android.avc.decoder, which decodes every picture (#132).
// Measured on sdk_gphone64_arm64, API 34. A phone's hardware decodes the same
// clips. Neither decoder starts at an H.264 recovery point (#136).
func androidEmulator() bool {
	if runtime.GOOS != "android" {
		return false
	}
	out, err := exec.Command("getprop", "ro.kernel.qemu").Output()
	return err == nil && strings.TrimSpace(string(out)) == "1"
}
