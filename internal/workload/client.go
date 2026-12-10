// Package workload models what one autograder sandbox does on the network
// and how submissions arrive before a deadline. It is shared by the live
// load generator (cmd/deadline) and the gateway tests.
package workload

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"time"
)

// Identity is how a sandbox authenticates to the gateway.
type Identity struct {
	Sandbox    string
	Assignment string
}

// Basic returns the HTTP basic credential for the identity.
func (id Identity) Basic() string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(id.Sandbox+":"+id.Assignment))
}

// GatewayError is a refusal from the gateway (403 policy, 503 exhausted...).
type GatewayError struct {
	Status int
	Kind   string // X-Gradegate-Error: policy-denied, egress-exhausted, or ""
	Target string
}

func (e *GatewayError) Error() string {
	if e.Kind != "" {
		return fmt.Sprintf("gateway refused %s: %d %s", e.Target, e.Status, e.Kind)
	}
	return fmt.Sprintf("gateway refused %s: %d", e.Target, e.Status)
}

// Exhausted reports whether err is a gateway port-exhaustion refusal.
func Exhausted(err error) bool {
	ge, ok := err.(*GatewayError)
	return ok && ge.Kind == "egress-exhausted"
}

// Denied reports whether err is a policy refusal.
func Denied(err error) bool {
	ge, ok := err.(*GatewayError)
	return ok && ge.Kind == "policy-denied"
}

type bufConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// Connect opens a CONNECT tunnel through gateway (host:port) to target.
func Connect(ctx context.Context, gateway, target string, id Identity) (net.Conn, error) {
	var d net.Dialer
	c, err := d.DialContext(ctx, "tcp", gateway)
	if err != nil {
		return nil, err
	}
	if dl, ok := ctx.Deadline(); ok {
		c.SetDeadline(dl)
	} else {
		c.SetDeadline(time.Now().Add(15 * time.Second))
	}
	req := fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\nProxy-Authorization: %s\r\n\r\n", target, target, id.Basic())
	if _, err := c.Write([]byte(req)); err != nil {
		c.Close()
		return nil, err
	}
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		c.Close()
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		c.Close()
		return nil, &GatewayError{Status: resp.StatusCode, Kind: resp.Header.Get("X-Gradegate-Error"), Target: target}
	}
	c.SetDeadline(time.Time{})
	return &bufConn{Conn: c, r: br}, nil
}

// TunnelTransport returns an http.Transport that reaches every host through
// CONNECT tunnels on the gateway. Each sandbox gets its own transport, so
// sandboxes never share upstream connections, as in real isolation.
func TunnelTransport(gateway string, id Identity, maxConns int) *http.Transport {
	return &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return Connect(ctx, gateway, addr, id)
		},
		MaxConnsPerHost:     maxConns,
		MaxIdleConnsPerHost: maxConns,
		IdleConnTimeout:     5 * time.Second,
		DisableCompression:  true,
	}
}
