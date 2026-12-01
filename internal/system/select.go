package system

import (
	"os"
	"runtime"
)

// New returns the appropriate SystemDriver: MockDriver when RESBERRY_MOCK=1
// or when not on Linux (dev on macOS), otherwise the real LinuxDriver.
func New() SystemDriver {
	if os.Getenv("RESBERRY_MOCK") == "1" || runtime.GOOS != "linux" {
		return NewMockDriver()
	}
	return NewLinuxDriver()
}
