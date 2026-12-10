//go:build !(linux || darwin || freebsd)

package nat

import "syscall"

// On other platforms the kernel picks the source port; the allocator's
// mapping is still enforced logically.
func reuseControl(network, address string, c syscall.RawConn) error { return nil }
