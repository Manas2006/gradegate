//go:build linux || darwin || freebsd

package nat

import "syscall"

// reuseControl lets several sockets share one local (IP, port) as long as
// each connects to a different remote, mirroring how a NAT reuses a port
// across destinations.
func reuseControl(network, address string, c syscall.RawConn) error {
	var serr error
	err := c.Control(func(fd uintptr) {
		if serr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1); serr != nil {
			return
		}
		serr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, soReusePort, 1)
	})
	if err != nil {
		return err
	}
	return serr
}
