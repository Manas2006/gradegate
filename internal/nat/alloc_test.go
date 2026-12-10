package nat

import (
	"errors"
	"math/rand"
	"net/netip"
	"testing"
	"time"
)

type fakeClock struct{ t time.Time }

func (c *fakeClock) Now() time.Time          { return c.t }
func (c *fakeClock) Advance(d time.Duration) { c.t = c.t.Add(d) }

var (
	ip1  = netip.MustParseAddr("10.0.0.1")
	ip2  = netip.MustParseAddr("10.0.0.2")
	dstA = netip.MustParseAddrPort("151.101.0.1:443")
	dstB = netip.MustParseAddrPort("151.101.0.2:443")
)

func newAlloc(t *testing.T, cfg Config) (*Allocator, *fakeClock) {
	t.Helper()
	clk := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	cfg.Now = clk.Now
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return a, clk
}

func TestStaticBlocksCapSandboxCount(t *testing.T) {
	// 8 ports, blocks of 4: exactly two sandboxes fit, however idle they are.
	a, _ := newAlloc(t, Config{IPs: []netip.Addr{ip1}, PortMin: 1000, PortMax: 1007, Strategy: Static, MinPorts: 4})
	if _, err := a.Allocate("s1", dstA); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Allocate("s2", dstA); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Allocate("s3", dstA); !errors.Is(err, ErrNoBlock) {
		t.Fatalf("third sandbox: got %v, want ErrNoBlock", err)
	}
	a.EndSandbox("s1")
	if _, err := a.Allocate("s3", dstA); err != nil {
		t.Fatalf("after s1 ended: %v", err)
	}
}

func TestStaticReusesPortsAcrossDestinations(t *testing.T) {
	a, _ := newAlloc(t, Config{IPs: []netip.Addr{ip1}, PortMin: 1000, PortMax: 1003, Strategy: Static, MinPorts: 4})
	seen := map[netip.AddrPort]bool{}
	for i := 0; i < 4; i++ {
		m, err := a.Allocate("s1", dstA)
		if err != nil {
			t.Fatal(err)
		}
		seen[m.Src] = true
	}
	if _, err := a.Allocate("s1", dstA); !errors.Is(err, ErrExhausted) {
		t.Fatalf("5th conn to same dst: got %v, want ErrExhausted", err)
	}
	// The same four ports still work toward a different destination.
	for i := 0; i < 4; i++ {
		m, err := a.Allocate("s1", dstB)
		if err != nil {
			t.Fatalf("dstB conn %d: %v", i, err)
		}
		if !seen[m.Src] {
			t.Fatalf("expected reuse of an existing source port, got %v", m.Src)
		}
	}
}

func TestDynamicDoublesUpToCap(t *testing.T) {
	a, _ := newAlloc(t, Config{IPs: []netip.Addr{ip1}, PortMin: 1000, PortMax: 1063, Strategy: Dynamic, MinPorts: 2, MaxPorts: 8})
	for i := 0; i < 8; i++ {
		if _, err := a.Allocate("s1", dstA); err != nil {
			t.Fatalf("conn %d: %v", i, err)
		}
	}
	if got := a.Stats().BlocksOwned; got != 4 {
		t.Fatalf("blocks owned = %d, want 4 (2 -> 4 -> 8 ports)", got)
	}
	if _, err := a.Allocate("s1", dstA); !errors.Is(err, ErrSandboxCap) {
		t.Fatalf("9th conn: got %v, want ErrSandboxCap", err)
	}
	a.EndSandbox("s1")
	if got := a.Stats().BlocksOwned; got != 0 {
		t.Fatalf("blocks owned after end = %d, want 0", got)
	}
}

func TestDynamicShrinksAfterBurst(t *testing.T) {
	a, _ := newAlloc(t, Config{IPs: []netip.Addr{ip1}, PortMin: 1000, PortMax: 1063, Strategy: Dynamic, MinPorts: 2, MaxPorts: 8})
	var ms []Mapping
	for i := 0; i < 8; i++ {
		m, err := a.Allocate("s1", dstA)
		if err != nil {
			t.Fatal(err)
		}
		ms = append(ms, m)
	}
	for _, m := range ms {
		a.Release(m)
	}
	if got := a.Stats().BlocksOwned; got != 1 {
		t.Fatalf("blocks owned after burst = %d, want 1 (burst blocks returned)", got)
	}
}

func TestDynamicEndReturnsBlocks(t *testing.T) {
	a, _ := newAlloc(t, Config{IPs: []netip.Addr{ip1}, PortMin: 1000, PortMax: 1063, Strategy: Dynamic, MinPorts: 2, MaxPorts: 8})
	for i := 0; i < 8; i++ {
		if _, err := a.Allocate("s1", dstA); err != nil {
			t.Fatal(err)
		}
	}
	a.EndSandbox("s1")
	if got := a.Stats().BlocksOwned; got != 0 {
		t.Fatalf("blocks owned after end = %d, want 0", got)
	}
}

func TestPooledCapAndExhaustion(t *testing.T) {
	a, _ := newAlloc(t, Config{IPs: []netip.Addr{ip1, ip2}, PortMin: 1000, PortMax: 1001, Strategy: Pooled, MaxPorts: 3})
	for i := 0; i < 3; i++ {
		if _, err := a.Allocate("s1", dstA); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.Allocate("s1", dstA); !errors.Is(err, ErrSandboxCap) {
		t.Fatalf("got %v, want ErrSandboxCap", err)
	}
	if _, err := a.Allocate("s2", dstA); err != nil { // 4th and last port
		t.Fatal(err)
	}
	if _, err := a.Allocate("s3", dstA); !errors.Is(err, ErrExhausted) {
		t.Fatalf("got %v, want ErrExhausted", err)
	}
	if _, err := a.Allocate("s3", dstB); err != nil {
		t.Fatalf("other destination should still have ports: %v", err)
	}
}

func TestTimeWaitQuarantinePerDestination(t *testing.T) {
	a, clk := newAlloc(t, Config{IPs: []netip.Addr{ip1}, PortMin: 1000, PortMax: 1000, Strategy: Pooled, TimeWait: 2 * time.Second})
	m, err := a.Allocate("s1", dstA)
	if err != nil {
		t.Fatal(err)
	}
	a.Release(m)
	if _, err := a.Allocate("s1", dstA); !errors.Is(err, ErrExhausted) {
		t.Fatalf("reuse during TIME_WAIT: got %v, want ErrExhausted", err)
	}
	if _, err := a.Allocate("s2", dstB); err != nil {
		t.Fatalf("quarantine must be per destination: %v", err)
	}
	clk.Advance(2 * time.Second)
	if _, err := a.Allocate("s1", dstA); err != nil {
		t.Fatalf("after TIME_WAIT: %v", err)
	}
}

func TestBlockChoiceAvoidsTimeWait(t *testing.T) {
	// Two blocks of 2 ports. s1 uses block A toward dstA and ends; its ports
	// sit in TIME_WAIT toward dstA. s2 wants dstA: the quarantine-aware
	// allocator gives it the cold block B, the naive one gives it warm A and
	// it has to grow into B anyway.
	for _, naive := range []bool{false, true} {
		a, _ := newAlloc(t, Config{IPs: []netip.Addr{ip1}, PortMin: 1000, PortMax: 1003, Strategy: Dynamic,
			MinPorts: 2, MaxPorts: 4, TimeWait: time.Minute, NaiveBlocks: naive})
		m1, _ := a.Allocate("s1", dstA)
		m2, _ := a.Allocate("s1", dstA)
		a.Release(m1)
		a.Release(m2)
		a.EndSandbox("s1")
		a.Allocate("s0", dstB) // move the cursor back over block A
		a.EndSandbox("s0")
		if _, err := a.Allocate("s2", dstA); err != nil {
			t.Fatalf("naive=%v: %v", naive, err)
		}
		want := 1
		if naive {
			want = 2
		}
		if got := a.Stats().BlocksOwned; got != want {
			t.Errorf("naive=%v: s2 owns %d blocks, want %d", naive, got, want)
		}
	}
}

func TestReapIdle(t *testing.T) {
	a, clk := newAlloc(t, Config{IPs: []netip.Addr{ip1}, PortMin: 1000, PortMax: 1015, Strategy: Static, MinPorts: 8})
	m, _ := a.Allocate("busy", dstA)
	n, _ := a.Allocate("idle", dstA)
	a.Allocate("mirror", dstB)
	a.Release(n)
	_ = m
	clk.Advance(10 * time.Second)
	got := a.ReapIdle(5*time.Second, func(id string) bool { return id == "mirror" })
	if len(got) != 1 || got[0] != "idle" {
		t.Fatalf("reaped %v, want [idle]", got)
	}
}

// TestNoDuplicateFiveTuples hammers every strategy with random operations
// and checks that no two live connections ever share (source, destination).
func TestNoDuplicateFiveTuples(t *testing.T) {
	dsts := []netip.AddrPort{dstA, dstB, netip.MustParseAddrPort("8.8.8.8:53")}
	for _, strat := range []Strategy{Static, Dynamic, Pooled} {
		t.Run(string(strat), func(t *testing.T) {
			a, clk := newAlloc(t, Config{
				IPs: []netip.Addr{ip1, ip2}, PortMin: 2000, PortMax: 2063,
				Strategy: strat, MinPorts: 8, MaxPorts: 32, TimeWait: 3 * time.Second,
			})
			rng := rand.New(rand.NewSource(1))
			type key struct{ src, dst netip.AddrPort }
			live := map[key]Mapping{}
			var all []Mapping
			for step := 0; step < 20000; step++ {
				switch r := rng.Intn(10); {
				case r < 6:
					sb := "s" + string(rune('a'+rng.Intn(12)))
					m, err := a.Allocate(sb, dsts[rng.Intn(len(dsts))])
					if err != nil {
						if !IsExhaustion(err) {
							t.Fatal(err)
						}
						continue
					}
					k := key{m.Src, m.Dst}
					if _, dup := live[k]; dup {
						t.Fatalf("step %d: duplicate 5-tuple %v -> %v", step, m.Src, m.Dst)
					}
					live[k] = m
					all = append(all, m)
				case r < 9 && len(all) > 0:
					i := rng.Intn(len(all))
					m := all[i]
					all[i] = all[len(all)-1]
					all = all[:len(all)-1]
					delete(live, key{m.Src, m.Dst})
					a.Release(m)
				default:
					clk.Advance(time.Duration(rng.Intn(1500)) * time.Millisecond)
					if rng.Intn(4) == 0 {
						a.ReapIdle(time.Second, nil)
					}
				}
			}
			if st := a.Stats(); st.Active != len(all) {
				t.Fatalf("stats active %d, tracked %d", st.Active, len(all))
			}
		})
	}
}

func TestPortMap(t *testing.T) {
	a, _ := newAlloc(t, Config{IPs: []netip.Addr{ip1}, PortMin: 1000, PortMax: 1007, Strategy: Static, MinPorts: 4, TimeWait: time.Minute})
	m, _ := a.Allocate("s1", dstA)
	a.Allocate("s1", dstA)
	a.Release(m)
	cells, per := a.PortMap(64)
	if per != 1 || cells != "qaoo...." {
		t.Fatalf("port map = %q (per %d)", cells, per)
	}
	if cells, per := a.PortMap(2); per != 4 || len(cells) != 2 {
		t.Fatalf("bucketed map = %q (per %d)", cells, per)
	}
}

func BenchmarkPooledAllocateRelease(b *testing.B) {
	a, _ := New(Config{IPs: []netip.Addr{ip1}, PortMin: 1024, PortMax: 65535, Strategy: Pooled, TimeWait: 0})
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		m, err := a.Allocate("s", dstA)
		if err != nil {
			b.Fatal(err)
		}
		a.Release(m)
	}
}
