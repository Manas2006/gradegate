package gateway

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/Manas2006/gradegate/internal/mirror"
	"github.com/Manas2006/gradegate/internal/nat"
	"github.com/Manas2006/gradegate/internal/policy"
	"github.com/Manas2006/gradegate/internal/workload"
)

const testPolicy = `{
  "common": [{"host": "repo.maven.apache.org"}],
  "assignments": {
    "a3": {"description": "no network", "allow": []},
    "weather": {"description": "open-meteo", "allow": [{"host": "api.open-meteo.com"}]},
    "rebind": {"description": "allows a name that resolves to loopback", "allow": [{"host": "localhost"}]}
  }
}`

type env struct {
	gw       *Gateway
	addr     string
	upstream *httptest.Server
	upHits   chan string
}

func newEnv(t *testing.T, strat nat.Strategy, portMin, portMax uint16, block int) *env {
	t.Helper()
	hits := make(chan string, 100)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits <- r.RemoteAddr
		io.WriteString(w, "upstream:"+r.URL.Path)
	}))
	t.Cleanup(up.Close)
	upAddr := netip.MustParseAddrPort(up.Listener.Addr().String())

	pol, err := policy.Parse([]byte(testPolicy))
	if err != nil {
		t.Fatal(err)
	}
	res := &Resolver{Overrides: map[string]netip.AddrPort{
		"api.open-meteo.com:443":    upAddr,
		"repo.maven.apache.org:443": upAddr,
		"repo.maven.apache.org:80":  upAddr,
	}}
	alloc, err := nat.New(nat.Config{
		IPs: []netip.Addr{netip.MustParseAddr("127.0.0.1")}, PortMin: portMin, PortMax: portMax,
		Strategy: strat, MinPorts: block, MaxPorts: block * 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	dialer := &nat.Dialer{Alloc: alloc, KernelBind: true}
	mir := mirror.New("http://repo.maven.apache.org/maven2", &http.Client{Transport: MirrorTransport(res, dialer)})
	gw := New(pol, res, alloc, dialer, mir)
	srv := httptest.NewServer(gw)
	t.Cleanup(srv.Close)
	return &env{gw: gw, addr: srv.Listener.Addr().String(), upstream: up, upHits: hits}
}

func get(t *testing.T, c net.Conn, host, path string) string {
	t.Helper()
	io.WriteString(c, "GET "+path+" HTTP/1.1\r\nHost: "+host+"\r\nConnection: close\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

func TestAllowedTunnelUsesAllocatedSource(t *testing.T) {
	e := newEnv(t, nat.Pooled, 47100, 47131, 8)
	ctx := context.Background()
	c, err := workload.Connect(ctx, e.addr, "api.open-meteo.com:443", workload.Identity{Sandbox: "s-1", Assignment: "weather"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if body := get(t, c, "api.open-meteo.com", "/v1/forecast"); body != "upstream:/v1/forecast" {
		t.Fatalf("body = %q", body)
	}
	src := <-e.upHits
	ap := netip.MustParseAddrPort(src)
	if ap.Port() < 47100 || ap.Port() > 47131 {
		t.Fatalf("upstream saw source %s, outside the egress range", src)
	}
}

func TestPolicyRefusals(t *testing.T) {
	e := newEnv(t, nat.Pooled, 47200, 47231, 8)
	ctx := context.Background()
	cases := []struct {
		id     workload.Identity
		target string
	}{
		{workload.Identity{Sandbox: "s-1", Assignment: "a3"}, "api.open-meteo.com:443"}, // not this assignment's
		{workload.Identity{Sandbox: "s-1", Assignment: "a3"}, "pastebin.com:443"},
		{workload.Identity{Sandbox: "s-1", Assignment: "a3"}, "169.254.169.254:80"},
		{workload.Identity{Sandbox: "s-1", Assignment: "rebind"}, "localhost:443"}, // resolves to 127.0.0.1
	}
	for _, c := range cases {
		_, err := workload.Connect(ctx, e.addr, c.target, c.id)
		if !workload.Denied(err) {
			t.Errorf("%s as %s: got %v, want policy denial", c.target, c.id.Assignment, err)
		}
	}
	if _, err := workload.Connect(ctx, e.addr, "repo.maven.apache.org:443", workload.Identity{Sandbox: "s-1", Assignment: "nope"}); err == nil || !strings.Contains(err.Error(), "407") {
		t.Errorf("unknown assignment: got %v, want 407", err)
	}
	if got := e.gw.Snapshot().Gateway.Denied; got != 4 {
		t.Errorf("denied counter = %d, want 4", got)
	}
}

func TestStaticBlocksExhaustUnderBurst(t *testing.T) {
	// 8 ports in blocks of 4: only two sandboxes can hold egress at once.
	e := newEnv(t, nat.Static, 47300, 47307, 4)
	ctx := context.Background()
	var held []net.Conn
	for _, sb := range []string{"s-1", "s-2"} {
		c, err := workload.Connect(ctx, e.addr, "repo.maven.apache.org:443", workload.Identity{Sandbox: sb, Assignment: "a3"})
		if err != nil {
			t.Fatalf("%s: %v", sb, err)
		}
		held = append(held, c)
	}
	_, err := workload.Connect(ctx, e.addr, "repo.maven.apache.org:443", workload.Identity{Sandbox: "s-3", Assignment: "a3"})
	if !workload.Exhausted(err) {
		t.Fatalf("third sandbox: got %v, want egress-exhausted", err)
	}
	// Ending a sandbox frees its block for the next one.
	held[0].Close()
	req, _ := http.NewRequest(http.MethodPost, "http://"+e.addr+"/api/sandboxes/s-1/end", nil)
	if _, err := http.DefaultClient.Do(req); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond) // let the tunnel teardown release its mapping
	c, err := workload.Connect(ctx, e.addr, "repo.maven.apache.org:443", workload.Identity{Sandbox: "s-3", Assignment: "a3"})
	if err != nil {
		t.Fatalf("after s-1 ended: %v", err)
	}
	c.Close()
	held[1].Close()
}

func TestMirrorServesFromCache(t *testing.T) {
	e := newEnv(t, nat.Pooled, 47400, 47431, 8)
	id := workload.Identity{Sandbox: "s-1", Assignment: "a3"}
	fetch := func() string {
		req, _ := http.NewRequest(http.MethodGet, "http://"+e.addr+"/maven2/org/x/x/1/x-1.jar", nil)
		req.Header.Set("Authorization", id.Basic())
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		io.ReadAll(resp.Body)
		return resp.Header.Get("X-Gradegate-Cache")
	}
	if got := fetch(); got != "miss" {
		t.Fatalf("first fetch = %q, want miss", got)
	}
	if got := fetch(); got != "hit" {
		t.Fatalf("second fetch = %q, want hit", got)
	}
	if n := len(e.upHits); n != 1 {
		t.Fatalf("upstream requests = %d, want 1", n)
	}
}
