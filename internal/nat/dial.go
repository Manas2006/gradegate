package nat

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
	"syscall"
	"time"
)

// Dialer opens real TCP connections whose source address is the one the
// allocator picked. With KernelBind set, the socket is bound to that exact
// (IP, port) before connect, with SO_REUSEADDR/SO_REUSEPORT so one port can
// carry connections to several destinations at once, which is what a NAT does.
type Dialer struct {
	Alloc      *Allocator
	Timeout    time.Duration
	KernelBind bool
	Retries    int // kernel conflicts tolerated per dial
}

// Conn is a connection whose Close also returns its mapping to the allocator.
type Conn struct {
	net.Conn
	Mapping Mapping
	once    sync.Once
	alloc   *Allocator
}

// Close closes the socket and releases the mapping exactly once.
func (c *Conn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() { c.alloc.Release(c.Mapping) })
	return err
}

// DialContext connects sandbox to dst through a freshly allocated source.
func (d *Dialer) DialContext(ctx context.Context, sandbox string, dst netip.AddrPort) (*Conn, error) {
	retries := d.Retries
	if retries <= 0 {
		retries = 8
	}
	timeout := d.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	for attempt := 0; ; attempt++ {
		m, err := d.Alloc.Allocate(sandbox, dst)
		if err != nil {
			return nil, err
		}
		nd := net.Dialer{Timeout: timeout}
		if d.KernelBind {
			nd.LocalAddr = net.TCPAddrFromAddrPort(m.Src)
			nd.Control = reuseControl
		}
		c, err := nd.DialContext(ctx, "tcp4", dst.String())
		if err == nil {
			return &Conn{Conn: c, Mapping: m, alloc: d.Alloc}, nil
		}
		if d.KernelBind && isAddrConflict(err) && attempt < retries {
			// The kernel still holds this 4-tuple (usually TIME_WAIT on our
			// side). Park the pair and try another source port.
			d.Alloc.MarkKernelBusy(m)
			continue
		}
		d.Alloc.Release(m)
		return nil, err
	}
}

func isAddrConflict(err error) bool {
	return errors.Is(err, syscall.EADDRINUSE) || errors.Is(err, syscall.EADDRNOTAVAIL)
}

// ProbeIP reports whether this host can bind a TCP socket to ip. Egress IPs
// that fail (for example 127.0.0.2 on macOS without an lo0 alias) are dropped.
func ProbeIP(ip netip.Addr) error {
	l, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(netip.AddrPortFrom(ip, 0)))
	if err != nil {
		return err
	}
	return l.Close()
}
