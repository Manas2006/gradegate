// Package gateway is the egress proxy every grading sandbox talks to. It
//
//  1. identifies the sandbox and the assignment it is grading (proxy basic
//     auth: user = sandbox id, password = assignment),
//  2. checks the destination against that assignment's allowlist,
//  3. resolves the name and refuses internal addresses,
//  4. opens the upstream connection from a source address chosen by the NAT
//     allocator, and
//  5. serves Maven dependencies from the in-network mirror.
//
// It also exposes /api/stats and a live dashboard.
package gateway

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Manas2006/gradegate/internal/mirror"
	"github.com/Manas2006/gradegate/internal/nat"
	"github.com/Manas2006/gradegate/internal/policy"
)

// MirrorID is the allocator identity used for the mirror's own upstream
// connections. Sandboxes may not use it.
const MirrorID = "mirror"

// Verdicts recorded in the event feed.
const (
	VerdictAllowed   = "allowed"
	VerdictDenied    = "denied"
	VerdictExhausted = "exhausted"
	VerdictError     = "error"
)

// Event is one egress decision.
type Event struct {
	Time       time.Time `json:"time"`
	Sandbox    string    `json:"sandbox"`
	Assignment string    `json:"assignment"`
	Dest       string    `json:"dest"`
	Verdict    string    `json:"verdict"`
	Reason     string    `json:"reason,omitempty"`
	Src        string    `json:"src,omitempty"`
}

// Counters are gateway-level totals.
type Counters struct {
	Requests      uint64 `json:"requests"`
	Allowed       uint64 `json:"allowed"`
	Denied        uint64 `json:"denied"`
	Exhausted     uint64 `json:"exhausted"`
	UpstreamError uint64 `json:"upstream_errors"`
	TunnelsActive int64  `json:"tunnels_active"`
	BytesUp       uint64 `json:"bytes_up"`
	BytesDown     uint64 `json:"bytes_down"`
	SandboxesSeen uint64 `json:"sandboxes_seen"`
	SandboxesEnd  uint64 `json:"sandboxes_ended"`
}

type sandboxInfo struct {
	Assignment string
	First      time.Time
	Last       time.Time
}

// Gateway is an http.Handler.
type Gateway struct {
	Policy   *policy.Policy
	Resolver *Resolver
	Alloc    *nat.Allocator
	Dialer   *nat.Dialer
	Mirror   *mirror.Mirror // nil disables /maven2/
	Info     map[string]any // static config echoed to the dashboard
	Index    []byte         // dashboard HTML
	Logger   *log.Logger
	IdleEnd  time.Duration // end sandboxes idle this long (0 = 10s)

	start time.Time

	requests, allowed, denied, exhausted, upErr atomic.Uint64
	bytesUp, bytesDown, seen, ended             atomic.Uint64
	tunnels                                     atomic.Int64

	mu        sync.Mutex
	sandboxes map[string]*sandboxInfo
	events    []Event
	evNext    int
	evFull    bool
	perAsg    map[string]*[3]uint64 // allowed, denied, exhausted
}

// New wires a gateway. Call Run to start background housekeeping.
func New(p *policy.Policy, r *Resolver, a *nat.Allocator, d *nat.Dialer, m *mirror.Mirror) *Gateway {
	return &Gateway{
		Policy: p, Resolver: r, Alloc: a, Dialer: d, Mirror: m,
		start:     time.Now(),
		sandboxes: make(map[string]*sandboxInfo),
		events:    make([]Event, 256),
		perAsg:    make(map[string]*[3]uint64),
	}
}

// MirrorTransport returns an HTTP transport whose connections leave through
// the NAT allocator under the mirror's identity.
func MirrorTransport(r *Resolver, d *nat.Dialer) *http.Transport {
	return &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, portStr, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			port, _ := strconv.Atoi(portStr)
			dst, override, err := r.Resolve(ctx, host, port)
			if err != nil {
				return nil, err
			}
			if !override && internalAddr(dst.Addr()) {
				return nil, fmt.Errorf("mirror upstream %s resolved to internal address %s", host, dst.Addr())
			}
			return d.DialContext(ctx, MirrorID, dst)
		},
		MaxConnsPerHost:     4,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     30 * time.Second,
	}
}

// Run ends idle sandboxes until ctx is done.
func (g *Gateway) Run(ctx context.Context) {
	idle := g.IdleEnd
	if idle <= 0 {
		idle = 10 * time.Second
	}
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			for _, id := range g.Alloc.ReapIdle(idle, func(id string) bool { return id == MirrorID }) {
				g.forget(id)
			}
			g.mu.Lock()
			now := time.Now()
			for id, sb := range g.sandboxes {
				if now.Sub(sb.Last) > 3*idle {
					delete(g.sandboxes, id)
				}
			}
			g.mu.Unlock()
		}
	}
}

var sandboxIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// identity reads "Basic base64(sandbox:assignment)" from header h.
func (g *Gateway) identity(r *http.Request, h string) (sandbox, assignment string, err error) {
	v := r.Header.Get(h)
	enc, ok := strings.CutPrefix(v, "Basic ")
	if !ok {
		return "", "", errors.New("missing credentials")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(enc))
	if err != nil {
		return "", "", errors.New("malformed credentials")
	}
	sandbox, assignment, ok = strings.Cut(string(raw), ":")
	if !ok || !sandboxIDRe.MatchString(sandbox) || sandbox == MirrorID {
		return "", "", errors.New("bad sandbox id")
	}
	if !g.Policy.Known(assignment) {
		return "", "", fmt.Errorf("unknown assignment %q", assignment)
	}
	g.touch(sandbox, assignment)
	return sandbox, assignment, nil
}

func (g *Gateway) touch(sandbox, assignment string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	sb := g.sandboxes[sandbox]
	if sb == nil {
		sb = &sandboxInfo{Assignment: assignment, First: now}
		g.sandboxes[sandbox] = sb
		g.seen.Add(1)
	}
	sb.Last = now
}

func (g *Gateway) forget(sandbox string) {
	g.mu.Lock()
	if _, ok := g.sandboxes[sandbox]; ok {
		delete(g.sandboxes, sandbox)
		g.ended.Add(1)
	}
	g.mu.Unlock()
}

func (g *Gateway) record(e Event) {
	e.Time = time.Now()
	g.mu.Lock()
	g.events[g.evNext] = e
	g.evNext = (g.evNext + 1) % len(g.events)
	if g.evNext == 0 {
		g.evFull = true
	}
	c := g.perAsg[e.Assignment]
	if c == nil {
		c = new([3]uint64)
		g.perAsg[e.Assignment] = c
	}
	switch e.Verdict {
	case VerdictAllowed:
		c[0]++
	case VerdictDenied:
		c[1]++
	case VerdictExhausted:
		c[2]++
	}
	g.mu.Unlock()
	if g.Logger != nil && e.Verdict != VerdictAllowed {
		g.Logger.Printf("%-9s %s (%s) -> %s: %s", e.Verdict, e.Sandbox, e.Assignment, e.Dest, e.Reason)
	}
}

// ServeHTTP dispatches proxy traffic, the mirror and the dashboard API.
func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodConnect:
		g.handleConnect(w, r)
	case r.URL.IsAbs():
		g.handleForward(w, r)
	case strings.HasPrefix(r.URL.Path, "/maven2/"):
		g.handleMirror(w, r)
	case r.URL.Path == "/api/stats":
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(g.Snapshot())
	case r.URL.Path == "/api/stream":
		g.handleStream(w, r)
	case strings.HasPrefix(r.URL.Path, "/api/sandboxes/") && strings.HasSuffix(r.URL.Path, "/end"):
		g.handleEnd(w, r)
	case r.URL.Path == "/healthz":
		io.WriteString(w, "ok\n")
	case r.URL.Path == "/" && g.Index != nil:
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(g.Index)
	default:
		http.NotFound(w, r)
	}
}

func proxyAuthRequired(w http.ResponseWriter, msg string) {
	w.Header().Set("Proxy-Authenticate", `Basic realm="gradegate"`)
	http.Error(w, msg, http.StatusProxyAuthRequired)
}

// admit runs policy, resolution and allocation for sandbox -> host:port.
// On failure it has already written the HTTP error.
func (g *Gateway) admit(ctx context.Context, w http.ResponseWriter, sandbox, asg, host string, port int) (*nat.Conn, bool) {
	g.requests.Add(1)
	dest := net.JoinHostPort(host, strconv.Itoa(port))
	ev := Event{Sandbox: sandbox, Assignment: asg, Dest: dest}
	deny := func(reason string) (*nat.Conn, bool) {
		g.denied.Add(1)
		ev.Verdict, ev.Reason = VerdictDenied, reason
		g.record(ev)
		w.Header().Set("X-Gradegate-Error", "policy-denied")
		http.Error(w, "egress denied: "+reason, http.StatusForbidden)
		return nil, false
	}
	dec := g.Policy.Check(asg, host, port)
	if !dec.Allowed {
		return deny(dec.Reason)
	}
	dst, override, err := g.Resolver.Resolve(ctx, host, port)
	if err != nil {
		g.upErr.Add(1)
		ev.Verdict, ev.Reason = VerdictError, "resolve: "+err.Error()
		g.record(ev)
		http.Error(w, "cannot resolve "+host, http.StatusBadGateway)
		return nil, false
	}
	if !override && internalAddr(dst.Addr()) {
		return deny(fmt.Sprintf("%s resolved to internal address %s", host, dst.Addr()))
	}
	conn, err := g.Dialer.DialContext(ctx, sandbox, dst)
	if err != nil {
		if nat.IsExhaustion(err) {
			g.exhausted.Add(1)
			ev.Verdict, ev.Reason = VerdictExhausted, err.Error()
			g.record(ev)
			w.Header().Set("X-Gradegate-Error", "egress-exhausted")
			http.Error(w, "no egress port available: "+err.Error(), http.StatusServiceUnavailable)
			return nil, false
		}
		g.upErr.Add(1)
		ev.Verdict, ev.Reason = VerdictError, err.Error()
		g.record(ev)
		http.Error(w, "upstream dial failed", http.StatusBadGateway)
		return nil, false
	}
	g.allowed.Add(1)
	ev.Verdict, ev.Reason, ev.Src = VerdictAllowed, dec.Rule, conn.Mapping.Src.String()
	g.record(ev)
	return conn, true
}

func splitTarget(hostport string, defPort int) (string, int, error) {
	host, portStr, err := net.SplitHostPort(hostport)
	if err != nil {
		if defPort == 0 {
			return "", 0, err
		}
		return strings.Trim(hostport, "[]"), defPort, nil
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return "", 0, fmt.Errorf("bad port %q", portStr)
	}
	return host, port, nil
}

func (g *Gateway) handleConnect(w http.ResponseWriter, r *http.Request) {
	sandbox, asg, err := g.identity(r, "Proxy-Authorization")
	if err != nil {
		proxyAuthRequired(w, err.Error())
		return
	}
	host, port, err := splitTarget(r.Host, 0)
	if err != nil {
		http.Error(w, "CONNECT target must be host:port", http.StatusBadRequest)
		return
	}
	up, ok := g.admit(r.Context(), w, sandbox, asg, host, port)
	if !ok {
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		up.Close()
		http.Error(w, "hijacking not supported", http.StatusInternalServerError)
		return
	}
	client, rw, err := hj.Hijack()
	if err != nil {
		up.Close()
		return
	}
	if _, err := rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil || rw.Flush() != nil {
		client.Close()
		up.Close()
		return
	}
	g.pipe(client, rw.Reader, up)
}

// pipe shuttles bytes until either side finishes, then closes both.
func (g *Gateway) pipe(client net.Conn, clientR *bufio.Reader, up *nat.Conn) {
	g.tunnels.Add(1)
	defer g.tunnels.Add(-1)
	done := make(chan struct{}, 2)
	go func() {
		n, _ := io.Copy(up, clientR)
		g.bytesUp.Add(uint64(n))
		done <- struct{}{}
	}()
	go func() {
		n, _ := io.Copy(client, up)
		g.bytesDown.Add(uint64(n))
		done <- struct{}{}
	}()
	<-done
	client.Close()
	up.Close()
	<-done
}

var hopHeaders = []string{"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authorization", "Proxy-Authenticate", "Te", "Trailer", "Transfer-Encoding", "Upgrade"}

// handleForward proxies plain-HTTP absolute-URI requests (curl -x without TLS).
func (g *Gateway) handleForward(w http.ResponseWriter, r *http.Request) {
	sandbox, asg, err := g.identity(r, "Proxy-Authorization")
	if err != nil {
		proxyAuthRequired(w, err.Error())
		return
	}
	if r.URL.Scheme != "http" {
		http.Error(w, "use CONNECT for "+r.URL.Scheme, http.StatusBadRequest)
		return
	}
	host, port, err := splitTarget(r.URL.Host, 80)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	up, ok := g.admit(r.Context(), w, sandbox, asg, host, port)
	if !ok {
		return
	}
	defer up.Close()
	g.tunnels.Add(1)
	defer g.tunnels.Add(-1)
	out := r.Clone(r.Context())
	out.RequestURI = ""
	for _, h := range hopHeaders {
		out.Header.Del(h)
	}
	out.Close = true
	if err := out.Write(up); err != nil {
		http.Error(w, "upstream write failed", http.StatusBadGateway)
		return
	}
	resp, err := http.ReadResponse(bufio.NewReader(up), out)
	if err != nil {
		http.Error(w, "upstream read failed", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	for _, h := range hopHeaders {
		resp.Header.Del(h)
	}
	for k, vs := range resp.Header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	n, _ := io.Copy(w, resp.Body)
	g.bytesDown.Add(uint64(n))
}

func (g *Gateway) handleMirror(w http.ResponseWriter, r *http.Request) {
	if g.Mirror == nil {
		http.Error(w, "mirror disabled", http.StatusNotFound)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "read-only mirror", http.StatusMethodNotAllowed)
		return
	}
	if _, _, err := g.identity(r, "Authorization"); err != nil {
		w.Header().Set("WWW-Authenticate", `Basic realm="gradegate-mirror"`)
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}
	p := strings.TrimPrefix(r.URL.Path, "/maven2/")
	body, outcome, err := g.Mirror.Get(r.Context(), p)
	switch {
	case errors.Is(err, mirror.ErrNotFound):
		http.NotFound(w, r)
		return
	case err != nil:
		if nat.IsExhaustion(err) || strings.Contains(err.Error(), "nat:") {
			w.Header().Set("X-Gradegate-Error", "egress-exhausted")
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", mirror.ContentType(p))
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.Header().Set("X-Gradegate-Cache", string(outcome))
	if r.Method == http.MethodHead {
		return
	}
	w.Write(body)
}

func (g *Gateway) handleEnd(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/sandboxes/"), "/end")
	if !sandboxIDRe.MatchString(id) || id == MirrorID {
		http.Error(w, "bad sandbox id", http.StatusBadRequest)
		return
	}
	g.Alloc.EndSandbox(id)
	g.forget(id)
	w.WriteHeader(http.StatusNoContent)
}

// Snapshot is everything the dashboard shows.
type Snapshot struct {
	Time      time.Time            `json:"time"`
	UptimeSec float64              `json:"uptime_s"`
	Info      map[string]any       `json:"info"`
	NAT       nat.Stats            `json:"nat"`
	Ports     PortView             `json:"ports"`
	Gateway   Counters             `json:"gateway"`
	Mirror    *mirror.Stats        `json:"mirror,omitempty"`
	Sandboxes int                  `json:"sandboxes_active"`
	ByAsg     map[string][3]uint64 `json:"by_assignment"`
	Events    []Event              `json:"events"`
}

// PortView is the port map for the dashboard.
type PortView struct {
	Cells   string   `json:"cells"`
	PerCell int      `json:"per_cell"`
	IPs     []string `json:"ips"`
	Range   int      `json:"range"`
}

// Snapshot collects current state.
func (g *Gateway) Snapshot() Snapshot {
	cfg := g.Alloc.Config()
	cells, per := g.Alloc.PortMap(4096)
	ips := make([]string, len(cfg.IPs))
	for i, ip := range cfg.IPs {
		ips[i] = ip.String()
	}
	s := Snapshot{
		Time:      time.Now(),
		UptimeSec: time.Since(g.start).Seconds(),
		Info:      g.Info,
		NAT:       g.Alloc.Stats(),
		Ports:     PortView{Cells: cells, PerCell: per, IPs: ips, Range: int(cfg.PortMax) - int(cfg.PortMin) + 1},
		Gateway: Counters{
			Requests: g.requests.Load(), Allowed: g.allowed.Load(), Denied: g.denied.Load(),
			Exhausted: g.exhausted.Load(), UpstreamError: g.upErr.Load(), TunnelsActive: g.tunnels.Load(),
			BytesUp: g.bytesUp.Load(), BytesDown: g.bytesDown.Load(), SandboxesSeen: g.seen.Load(), SandboxesEnd: g.ended.Load(),
		},
		ByAsg: map[string][3]uint64{},
	}
	if g.Mirror != nil {
		ms := g.Mirror.Stats()
		s.Mirror = &ms
	}
	g.mu.Lock()
	s.Sandboxes = len(g.sandboxes)
	for k, v := range g.perAsg {
		s.ByAsg[k] = *v
	}
	n := g.evNext
	if g.evFull {
		n = len(g.events)
	}
	if n > 40 {
		n = 40
	}
	for i := 0; i < n; i++ {
		j := (g.evNext - 1 - i + len(g.events)) % len(g.events)
		s.Events = append(s.Events, g.events[j])
	}
	g.mu.Unlock()
	return s
}

func (g *Gateway) handleStream(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	t := time.NewTicker(250 * time.Millisecond)
	defer t.Stop()
	for {
		b, _ := json.Marshal(g.Snapshot())
		if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
			return
		}
		fl.Flush()
		select {
		case <-r.Context().Done():
			return
		case <-t.C:
		}
	}
}

// ParseIPs reads a comma-separated list of IPv4 addresses.
func ParseIPs(s string) ([]netip.Addr, error) {
	var out []netip.Addr
	for _, f := range strings.Split(s, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		ip, err := netip.ParseAddr(f)
		if err != nil || !ip.Is4() {
			return nil, fmt.Errorf("egress IP %q: want IPv4", f)
		}
		out = append(out, ip)
	}
	if len(out) == 0 {
		return nil, errors.New("no egress IPs")
	}
	return out, nil
}
