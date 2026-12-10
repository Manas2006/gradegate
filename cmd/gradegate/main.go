// Command gradegate runs the egress gateway for autograder sandboxes.
//
//	gradegate -strategy dynamic -ports 20000-20255 -egress-ips 127.0.0.1
//
// Open http://127.0.0.1:8080/ for the live dashboard.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Manas2006/gradegate/internal/gateway"
	"github.com/Manas2006/gradegate/internal/mirror"
	"github.com/Manas2006/gradegate/internal/nat"
	"github.com/Manas2006/gradegate/internal/policy"
	"github.com/Manas2006/gradegate/web"
)

// fakeHosts points real hostnames at cmd/fakenet so the demo runs offline.
const fakeHosts = "repo.maven.apache.org:443=127.0.0.1:9101,repo.maven.apache.org:80=127.0.0.1:9101," +
	"api.open-meteo.com:443=127.0.0.1:9102,geocoding-api.open-meteo.com:443=127.0.0.1:9102," +
	"pastebin.com:443=127.0.0.1:9103,raw.githubusercontent.com:443=127.0.0.1:9104"

func main() {
	var (
		listen     = flag.String("listen", "127.0.0.1:8080", "proxy, mirror and dashboard address")
		policyPath = flag.String("policy", "configs/policy.json", "egress policy file")
		strategy   = flag.String("strategy", "dynamic", "port allocation: static, dynamic or pooled")
		egressIPs  = flag.String("egress-ips", "127.0.0.1", "comma-separated egress (NAT) IPv4 addresses")
		portRange  = flag.String("ports", "20000-20255", "source port range per egress IP")
		minPorts   = flag.Int("min-ports", 4, "block size: static reservation / dynamic starting size")
		maxPorts   = flag.Int("max-ports", 64, "dynamic cap on owned ports / pooled cap on concurrent connections")
		timeWait   = flag.Duration("time-wait", 2*time.Second, "quarantine for a (source, destination) pair after close")
		kernelBind = flag.Bool("kernel-bind", true, "bind upstream sockets to the allocated source port")
		naive      = flag.Bool("naive-blocks", false, "static/dynamic: ignore TIME_WAIT when choosing blocks (for comparison)")
		upstream   = flag.String("mirror-upstream", "http://repo.maven.apache.org/maven2", "Maven repository the mirror reads through to (empty disables the mirror)")
		hosts      = flag.String("hosts", fakeHosts, "host:port=ip:port overrides (point at cmd/fakenet)")
		real       = flag.Bool("real", false, "use real DNS and Maven Central over TLS instead of cmd/fakenet")
		idle       = flag.Duration("idle", 10*time.Second, "end sandboxes idle this long")
		quiet      = flag.Bool("quiet", false, "do not log denials and exhaustion")
	)
	flag.Parse()
	logger := log.New(os.Stderr, "gradegate ", log.Ltime)

	pol, err := policy.Load(*policyPath)
	if err != nil {
		logger.Fatal(err)
	}
	strat, err := nat.ParseStrategy(*strategy)
	if err != nil {
		logger.Fatal(err)
	}
	ips, err := gateway.ParseIPs(*egressIPs)
	if err != nil {
		logger.Fatal(err)
	}
	var usable []netip.Addr
	for _, ip := range ips {
		if err := nat.ProbeIP(ip); err != nil {
			logger.Printf("dropping egress IP %s: %v (on macOS: sudo ifconfig lo0 alias %s)", ip, err, ip)
			continue
		}
		usable = append(usable, ip)
	}
	if len(usable) == 0 {
		logger.Fatal("no usable egress IPs")
	}
	lo, hi, err := parseRange(*portRange)
	if err != nil {
		logger.Fatal(err)
	}
	if *real {
		*hosts = ""
		if *upstream == "http://repo.maven.apache.org/maven2" {
			*upstream = "https://repo.maven.apache.org/maven2"
		}
	}
	overrides, err := gateway.ParseOverrides(*hosts)
	if err != nil {
		logger.Fatal(err)
	}

	alloc, err := nat.New(nat.Config{
		IPs: usable, PortMin: lo, PortMax: hi, Strategy: strat,
		MinPorts: *minPorts, MaxPorts: *maxPorts, TimeWait: *timeWait, NaiveBlocks: *naive,
	})
	if err != nil {
		logger.Fatal(err)
	}
	res := &gateway.Resolver{Overrides: overrides}
	dialer := &nat.Dialer{Alloc: alloc, KernelBind: *kernelBind}
	var mir *mirror.Mirror
	if *upstream != "" {
		mir = mirror.New(*upstream, &http.Client{Transport: gateway.MirrorTransport(res, dialer)})
	}
	gw := gateway.New(pol, res, alloc, dialer, mir)
	gw.Index = web.Index
	gw.IdleEnd = *idle
	if !*quiet {
		gw.Logger = logger
	}
	cfg := alloc.Config()
	gw.Info = map[string]any{
		"strategy": string(strat), "egress_ips": len(usable), "port_min": lo, "port_max": hi,
		"min_ports": cfg.MinPorts, "max_ports": cfg.MaxPorts, "time_wait": timeWait.String(),
		"mirror": *upstream, "kernel_bind": *kernelBind, "naive_blocks": *naive, "assignments": pol.Names(), "real": *real,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go gw.Run(ctx)

	srv := &http.Server{Addr: *listen, Handler: gw, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	st := alloc.Stats()
	fmt.Fprintf(os.Stderr, "gradegate listening on http://%s  (dashboard at /)\n", *listen)
	fmt.Fprintf(os.Stderr, "  strategy=%s  egress=%d IP(s) x %d ports = %d  block=%d  max=%d  time-wait=%s  kernel-bind=%v\n",
		strat, len(usable), int(hi)-int(lo)+1, st.PortsTotal, cfg.MinPorts, cfg.MaxPorts, *timeWait, *kernelBind)
	if mir != nil {
		fmt.Fprintf(os.Stderr, "  mirror -> %s\n", *upstream)
	}
	fmt.Fprintf(os.Stderr, "  assignments: %s\n", strings.Join(pol.Names(), ", "))
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		logger.Fatal(err)
	}
}

func parseRange(s string) (uint16, uint16, error) {
	a, b, ok := strings.Cut(s, "-")
	if !ok {
		return 0, 0, fmt.Errorf("port range %q: want lo-hi", s)
	}
	lo, err1 := strconv.Atoi(strings.TrimSpace(a))
	hi, err2 := strconv.Atoi(strings.TrimSpace(b))
	if err1 != nil || err2 != nil || lo < 1 || hi > 65535 || hi < lo {
		return 0, 0, fmt.Errorf("port range %q: want lo-hi within 1-65535", s)
	}
	return uint16(lo), uint16(hi), nil
}
