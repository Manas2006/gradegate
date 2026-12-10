// Command natbench asks how big the deadline rush can get before egress
// breaks, at real scale: 64,512 source ports per NAT IP and real TIME_WAIT,
// for the whole submission window instead of a compressed demo.
//
// It is a discrete-event simulation that drives the exact allocator the live
// gateway uses (internal/nat) with a simulated clock, so the allocation
// logic is not re-implemented, only the passage of time.
//
//	go run ./cmd/natbench                 # default sweep, Markdown table
//	go run ./cmd/natbench -time-wait 120s # older Cloud NAT default
package main

import (
	"container/heap"
	"flag"
	"fmt"
	"math/rand"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/Manas2006/gradegate/internal/nat"
	"github.com/Manas2006/gradegate/internal/workload"
)

var (
	maven = netip.MustParseAddrPort("199.232.192.215:443")
	meteo = netip.MustParseAddrPort("65.108.0.1:443")
)

// model holds the per-sandbox network behavior, in real (not compressed) time.
type model struct {
	window      time.Duration
	cold        time.Duration // sandbox start before the first connection
	depsConns   int           // parallel dependency downloads
	depsHold    time.Duration // how long those connections stay open
	mirrorSpeed float64       // dependency phase length with the in-VPC mirror, as a fraction of direct
	testTime    time.Duration
	apiHold     time.Duration // one keep-alive connection for the forecast calls
	heavyShare  float64       // share of submissions fetching heavyConns cities in parallel
	heavyConns  int
	heavyHold   time.Duration
	timeWait    time.Duration
	mirror      bool
}

type strategy struct {
	name     string
	strat    nat.Strategy
	min, max int
	naive    bool
}

type outcome struct {
	submissions, failed int
	peakActive          int
	peakSandboxes       int
	failNoBlock         uint64
	failExhausted       uint64
	failCap             uint64
}

// --- event queue ----------------------------------------------------------

type event struct {
	at  time.Duration
	seq int
	fn  func()
}
type queue []*event

func (q queue) Len() int { return len(q) }
func (q queue) Less(i, j int) bool {
	if q[i].at == q[j].at {
		return q[i].seq < q[j].seq
	}
	return q[i].at < q[j].at
}
func (q queue) Swap(i, j int) { q[i], q[j] = q[j], q[i] }
func (q *queue) Push(x any)   { *q = append(*q, x.(*event)) }
func (q *queue) Pop() any     { old := *q; e := old[len(old)-1]; *q = old[:len(old)-1]; return e }
func (q *queue) at(t time.Duration, seq *int, fn func()) {
	*seq++
	heap.Push(q, &event{at: t, seq: *seq, fn: fn})
}

// simulate runs one submission window against one egress configuration.
func simulate(m model, s strategy, ips int, subs []workload.Submission, seed int64) outcome {
	var now time.Duration
	epoch := time.Unix(0, 0)
	addrs := make([]netip.Addr, ips)
	for i := range addrs {
		addrs[i] = netip.AddrFrom4([4]byte{34, 0, byte(i >> 8), byte(i)})
	}
	alloc, err := nat.New(nat.Config{
		IPs: addrs, PortMin: 1024, PortMax: 65535, Strategy: s.strat,
		MinPorts: s.min, MaxPorts: s.max, TimeWait: m.timeWait, NaiveBlocks: s.naive,
		Now: func() time.Time { return epoch.Add(now) },
	})
	if err != nil {
		panic(err)
	}
	rng := rand.New(rand.NewSource(seed))
	q := &queue{}
	seq := 0
	out := outcome{submissions: len(subs)}
	running := 0
	mirrorWarm, mirrorWarming := false, false

	for i, sub := range subs {
		id := fmt.Sprintf("s%d", i)
		heavy := rng.Float64() < m.heavyShare
		start := sub.At
		q.at(start, &seq, func() {
			running++
			if running > out.peakSandboxes {
				out.peakSandboxes = running
			}
			var held []nat.Mapping
			dead := false
			fail := func() {
				if dead {
					return
				}
				dead = true
				out.failed++
				for _, h := range held {
					alloc.Release(h)
				}
				held = nil
				alloc.EndSandbox(id)
				running--
			}
			open := func(dst netip.AddrPort, n int) []nat.Mapping {
				var got []nat.Mapping
				for k := 0; k < n; k++ {
					mp, err := alloc.Allocate(id, dst)
					if err != nil {
						for _, g := range got {
							alloc.Release(g)
						}
						return nil
					}
					got = append(got, mp)
				}
				return got
			}
			closeAll := func(ms []nat.Mapping) {
				for _, mp := range ms {
					alloc.Release(mp)
				}
			}
			depsStart := now + m.cold
			q.at(depsStart, &seq, func() {
				depsLen := m.depsHold
				if m.mirror {
					depsLen = time.Duration(float64(m.depsHold) * m.mirrorSpeed)
					if !mirrorWarm && !mirrorWarming {
						// The first build warms the mirror; the mirror's own
						// upstream connections go through the NAT too.
						mirrorWarming = true
						mc := open(maven, m.depsConns)
						q.at(now+m.depsHold, &seq, func() { closeAll(mc); mirrorWarm = true })
						depsLen = m.depsHold
					}
				} else {
					conns := open(maven, m.depsConns)
					if conns == nil {
						fail()
						return
					}
					held = conns
				}
				q.at(now+depsLen, &seq, func() {
					if dead {
						return
					}
					closeAll(held)
					held = nil
					n, hold := 1, m.apiHold
					if heavy {
						n, hold = m.heavyConns, m.heavyHold
					}
					api := open(meteo, n)
					if api == nil {
						fail()
						return
					}
					held = api
					q.at(now+hold, &seq, func() {
						if dead {
							return
						}
						closeAll(held)
						held = nil
					})
					q.at(now+m.testTime, &seq, func() {
						if dead {
							return
						}
						alloc.EndSandbox(id)
						running--
					})
				})
			})
		})
	}
	for q.Len() > 0 {
		e := heap.Pop(q).(*event)
		now = e.at
		e.fn()
	}
	st := alloc.Stats()
	out.peakActive = st.PeakActive
	out.failNoBlock, out.failExhausted, out.failCap = st.FailNoBlock, st.FailExhausted, st.FailCap
	return out
}

// ipsNeeded finds the fewest NAT IPs with zero failed submissions.
func ipsNeeded(m model, s strategy, subs []workload.Submission, seed int64, limit int) int {
	if simulate(m, s, limit, subs, seed).failed > 0 {
		return -1
	}
	lo, hi := 1, limit
	for lo < hi {
		mid := (lo + hi) / 2
		if simulate(m, s, mid, subs, seed).failed == 0 {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	return lo
}

func main() {
	var (
		studentsFlag = flag.String("students", "250,5000,25000,100000", "comma-separated course/platform sizes to sweep")
		window       = flag.Duration("window", 2*time.Hour, "submission window ending at the deadline")
		timeWait     = flag.Duration("time-wait", 30*time.Second, "TCP TIME_WAIT per (source, destination)")
		staticMin    = flag.Int("static-ports", 64, "static ports per sandbox")
		dynMin       = flag.Int("dyn-min", 32, "dynamic minimum ports per sandbox")
		dynMax       = flag.Int("dyn-max", 1024, "dynamic maximum ports per sandbox")
		poolCap      = flag.Int("pool-cap", 1024, "pooled cap on concurrent connections per sandbox")
		heavyConns   = flag.Int("heavy-conns", 16, "parallel API connections in a heavy test suite")
		heavyShare   = flag.Float64("heavy", 0.1, "share of heavy submissions")
		maxIPs       = flag.Int("max-ips", 32, "largest NAT IP count to try")
		resubmit     = flag.Float64("resubmit", 0.4, "chance of resubmitting after each attempt")
		seed         = flag.Int64("seed", 1, "random seed")
	)
	flag.Parse()
	base := model{
		window: *window, cold: 5 * time.Second, depsConns: 4, depsHold: 20 * time.Second, mirrorSpeed: 0.25,
		testTime: 60 * time.Second, apiHold: time.Second, heavyShare: *heavyShare, heavyConns: *heavyConns,
		heavyHold: 2 * time.Second, timeWait: *timeWait,
	}
	strategies := []strategy{
		{name: fmt.Sprintf("static %d", *staticMin), strat: nat.Static, min: *staticMin},
		{name: fmt.Sprintf("dynamic %d-%d, naive blocks", *dynMin, *dynMax), strat: nat.Dynamic, min: *dynMin, max: *dynMax, naive: true},
		{name: fmt.Sprintf("dynamic %d-%d", *dynMin, *dynMax), strat: nat.Dynamic, min: *dynMin, max: *dynMax},
		{name: fmt.Sprintf("pooled, cap %d", *poolCap), strat: nat.Pooled, min: 64, max: *poolCap},
	}

	fmt.Printf("natbench: %s window, TIME_WAIT %s, %d deps conns x %s, tests %s, %.0f%% heavy (%d conns)\n\n",
		*window, *timeWait, base.depsConns, base.depsHold, base.testTime, 100**heavyShare, *heavyConns)
	fmt.Println("| students | submissions | peak sandboxes | strategy | deps | failed on 1 NAT IP | peak ports in use (1 IP) | NAT IPs for zero failures |")
	fmt.Println("|---:|---:|---:|---|---|---:|---:|---:|")
	for _, f := range strings.Split(*studentsFlag, ",") {
		var n int
		fmt.Sscan(strings.TrimSpace(f), &n)
		subs := workload.DeadlineCurve{Students: n, Window: *window, ResubmitP: *resubmit, Seed: *seed}.Generate()
		for _, mirror := range []bool{false, true} {
			for _, s := range strategies {
				m := base
				m.mirror = mirror
				deps := "direct"
				if mirror {
					deps = "mirror"
				}
				one := simulate(m, s, 1, subs, *seed)
				need := ipsNeeded(m, s, subs, *seed, *maxIPs)
				needStr := fmt.Sprint(need)
				if need < 0 {
					needStr = fmt.Sprintf("> %d", *maxIPs)
				}
				fmt.Printf("| %d | %d | %d | %s | %s | %d (%.1f%%) | %d | %s |\n",
					n, len(subs), one.peakSandboxes, s.name, deps, one.failed,
					100*float64(one.failed)/float64(len(subs)), one.peakActive, needStr)
				os.Stdout.Sync()
			}
		}
	}
}
