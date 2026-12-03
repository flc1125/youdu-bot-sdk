package youdubot

import (
	"cmp"
	"os"
	"runtime"
	"runtime/debug"
	"strings"
	"unicode"

	"github.com/flc1125/youdu-bot-sdk/internal/wire"
)

const modulePath = "github.com/flc1125/youdu-bot-sdk"

// Device describes the host reported to Youdu during authentication.
// Use [WithDevice] to override the values the client detects automatically.
type Device struct {
	// DisplayName defaults to the host name.
	DisplayName string
	// Platform defaults to macos, windows, linux, and so on.
	Platform string
	// Family defaults to macOS, Windows, Linux, and so on.
	Family string
	// Model defaults to the CPU architecture.
	Model string
	// Version defaults to the SDK version.
	Version string
}

func (d Device) withDefaults() Device {
	hostname, _ := os.Hostname()
	platform, family := runtime.GOOS, runtime.GOOS
	switch runtime.GOOS {
	case "darwin":
		platform, family = "macos", "macOS"
	case "windows":
		family = "Windows"
	case "linux":
		family = "Linux"
	}
	return Device{
		DisplayName: cmp.Or(d.DisplayName, hostname),
		Platform:    cmp.Or(d.Platform, platform),
		Family:      cmp.Or(d.Family, family),
		Model:       cmp.Or(d.Model, runtime.GOARCH),
		Version:     cmp.Or(d.Version, sdkVersion()),
	}
}

// wire truncates each field to the server's character limit.
func (d Device) wire() wire.Device {
	return wire.Device{
		DisplayName:     sanitize(d.DisplayName, 64),
		Platform:        sanitize(d.Platform, 64),
		DeviceFamily:    sanitize(d.Family, 64),
		ModelIdentifier: sanitize(d.Model, 32),
		Version:         sanitize(d.Version, 32),
	}
}

func sanitize(s string, limit int) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s))
	if runes := []rune(s); len(runes) > limit {
		return string(runes[:limit])
	}
	return s
}

func sdkVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, dep := range info.Deps {
		if dep.Path == modulePath {
			return dep.Version
		}
	}
	return ""
}
