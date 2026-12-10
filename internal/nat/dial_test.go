package nat

import (
	"context"
	"net"
	"net/netip"
	"runtime"
	"testing"
	"time"
)

// TestKernelBindSharesPortAcrossDestinations opens two simultaneous
// connections from ONE source port to two different servers and checks the
// servers really see that source address.
func TestKernelBindSharesPortAcrossDestinations(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("kernel binding is only wired up on linux and darwin")
	}
	lo := netip.MustParseAddr("127.0.0.1")
	seen := make(chan string, 2)
	var dsts []netip.AddrPort
	for i := 0; i < 2; i++ {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		go func() {
			c, err := l.Accept()
			if err == nil {
				seen <- c.RemoteAddr().String()
				time.Sleep(200 * time.Millisecond)
				c.Close()
			}
		}()
		dsts = append(dsts, netip.MustParseAddrPort(l.Addr().String()))
	}
	// Pick a free port to use as the single egress port.
	probe, _ := net.Listen("tcp4", "127.0.0.1:0")
	port := uint16(probe.Addr().(*net.TCPAddr).Port)
	probe.Close()

	a, err := New(Config{IPs: []netip.Addr{lo}, PortMin: port, PortMax: port, Strategy: Pooled})
	if err != nil {
		t.Fatal(err)
	}
	d := &Dialer{Alloc: a, KernelBind: true}
	var conns []*Conn
	for _, dst := range dsts {
		c, err := d.DialContext(context.Background(), "s1", dst)
		if err != nil {
			t.Fatalf("dial %v: %v", dst, err)
		}
		conns = append(conns, c)
	}
	want := netip.AddrPortFrom(lo, port).String()
	for i := 0; i < 2; i++ {
		if got := <-seen; got != want {
			t.Fatalf("server saw %s, want %s", got, want)
		}
	}
	if st := a.Stats(); st.Active != 2 {
		t.Fatalf("active = %d, want 2", st.Active)
	}
	for _, c := range conns {
		c.Close()
	}
	if st := a.Stats(); st.Active != 0 {
		t.Fatalf("active after close = %d, want 0", st.Active)
	}
}
