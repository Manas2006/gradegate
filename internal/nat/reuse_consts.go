//go:build linux || darwin || freebsd

package nat

import "runtime"

// SO_REUSEPORT is not exported by package syscall on every platform.
var soReusePort = func() int {
	switch runtime.GOOS {
	case "linux":
		return 0xf
	default: // darwin, freebsd
		return 0x200
	}
}()
