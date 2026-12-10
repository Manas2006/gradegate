package gateway

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

// Resolver turns a (host, port) a sandbox asked for into an address to dial.
// Overrides let the demo point real hostnames at local stand-ins; anything
// not overridden goes through normal DNS.
type Resolver struct {
	Overrides map[string]netip.AddrPort // "host:port" -> address
	DNS       *net.Resolver
}

// ParseOverrides reads "host:port=ip:port,host:port=ip:port".
func ParseOverrides(s string) (map[string]netip.AddrPort, error) {
	out := map[string]netip.AddrPort{}
	for _, item := range strings.Split(s, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		k, v, ok := strings.Cut(item, "=")
		if !ok {
			return nil, fmt.Errorf("override %q: want host:port=ip:port", item)
		}
		host, port, err := net.SplitHostPort(strings.TrimSpace(k))
		if err != nil {
			return nil, fmt.Errorf("override %q: %w", item, err)
		}
		addr, err := netip.ParseAddrPort(strings.TrimSpace(v))
		if err != nil {
			return nil, fmt.Errorf("override %q: %w", item, err)
		}
		out[strings.ToLower(host)+":"+port] = addr
	}
	return out, nil
}

// Resolve returns the address to dial and whether it came from an override.
func (r *Resolver) Resolve(ctx context.Context, host string, port int) (netip.AddrPort, bool, error) {
	key := strings.ToLower(strings.TrimSuffix(host, ".")) + ":" + strconv.Itoa(port)
	if a, ok := r.Overrides[key]; ok {
		return a, true, nil
	}
	if ip, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		return netip.AddrPortFrom(ip.Unmap(), uint16(port)), false, nil
	}
	dns := r.DNS
	if dns == nil {
		dns = net.DefaultResolver
	}
	ips, err := dns.LookupNetIP(ctx, "ip4", host)
	if err != nil {
		return netip.AddrPort{}, false, err
	}
	if len(ips) == 0 {
		return netip.AddrPort{}, false, fmt.Errorf("no IPv4 address for %s", host)
	}
	return netip.AddrPortFrom(ips[0].Unmap(), uint16(port)), false, nil
}

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// internalAddr reports addresses a sandbox must never reach through public
// names: loopback, RFC 1918, link-local (the metadata server lives at
// 169.254.169.254), CGNAT, multicast and unspecified. This stops a student
// from registering evil.example -> 169.254.169.254 to get around the
// name-based allowlist (DNS rebinding).
func internalAddr(ip netip.Addr) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() || cgnat.Contains(ip)
}
