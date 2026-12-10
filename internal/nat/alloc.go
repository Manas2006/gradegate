// Package nat implements the source-address allocator that sits behind the
// egress gateway. Every outbound connection from a sandbox is translated to
// one (egress IP, source port) pair. The allocator decides which pair, under
// one of three strategies:
//
//   - static:  each sandbox reserves a fixed block of ports the first time it
//     connects anywhere, and can never use more. Simple and isolated, but the
//     number of sandboxes per egress IP is capped at rangeSize/blockSize no
//     matter how few ports each one actually uses.
//   - dynamic: each sandbox starts with one block and doubles its allocation
//     when every port it owns is busy for the destination it wants, up to a
//     cap. Blocks go back to the pool when the sandbox ends.
//   - pooled:  no reservations. Any sandbox may take any free port, subject to
//     a per-sandbox cap on concurrent connections so one noisy sandbox cannot
//     starve the rest.
//
// In all three strategies a source port is unique per destination, not
// globally: the same (IP, port) can carry connections to two different
// destinations at once because the 5-tuple still differs. After a connection
// closes, its (source, destination) pair is quarantined for TimeWait so a
// late packet from the old connection cannot be mistaken for a new one.
package nat

import (
	"errors"
	"fmt"
	"math/bits"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"
)

// Strategy selects how source ports are handed out.
type Strategy string

const (
	Static  Strategy = "static"
	Dynamic Strategy = "dynamic"
	Pooled  Strategy = "pooled"
)

// ParseStrategy accepts "static", "dynamic" or "pooled".
func ParseStrategy(s string) (Strategy, error) {
	switch Strategy(strings.ToLower(strings.TrimSpace(s))) {
	case Static:
		return Static, nil
	case Dynamic:
		return Dynamic, nil
	case Pooled:
		return Pooled, nil
	}
	return "", fmt.Errorf("nat: unknown strategy %q (want static, dynamic or pooled)", s)
}

// Errors returned by Allocate. All three mean the connection must be refused.
var (
	// ErrNoBlock: a new sandbox could not reserve its first block of ports.
	ErrNoBlock = errors.New("nat: no free port block for new sandbox")
	// ErrExhausted: no free source port exists for this destination.
	ErrExhausted = errors.New("nat: source ports exhausted for destination")
	// ErrSandboxCap: the sandbox already holds as many ports as it may.
	ErrSandboxCap = errors.New("nat: sandbox reached its port cap")
)

// IsExhaustion reports whether err is one of the allocator's refusal errors.
func IsExhaustion(err error) bool {
	return errors.Is(err, ErrNoBlock) || errors.Is(err, ErrExhausted) || errors.Is(err, ErrSandboxCap)
}

// Config describes the egress address space and the allocation policy.
type Config struct {
	IPs      []netip.Addr  // egress (NAT) addresses
	PortMin  uint16        // first usable source port, inclusive
	PortMax  uint16        // last usable source port, inclusive
	Strategy Strategy      // static, dynamic or pooled
	MinPorts int           // block size: static reservation and dynamic starting size
	MaxPorts int           // dynamic cap on owned ports; pooled cap on concurrent connections (0 = none)
	TimeWait time.Duration // quarantine for a (source, destination) pair after close
	// NaiveBlocks makes static/dynamic hand out the next free block without
	// looking at TIME_WAIT. By default the allocator prefers blocks whose
	// ports are cold for the destination being dialed (see grow).
	NaiveBlocks bool
	Now         func() time.Time
}

// Mapping is one translated connection: sandbox -> Src -> Dst.
type Mapping struct {
	Sandbox string
	Src     netip.AddrPort
	Dst     netip.AddrPort
	idx     int
}

// Stats is a point-in-time view of the allocator.
type Stats struct {
	Strategy        Strategy `json:"strategy"`
	EgressIPs       int      `json:"egress_ips"`
	PortsTotal      int      `json:"ports_total"`
	BlockSize       int      `json:"block_size"`
	BlocksTotal     int      `json:"blocks_total"`
	BlocksOwned     int      `json:"blocks_owned"`
	PeakBlocksOwned int      `json:"peak_blocks_owned"`
	Sandboxes       int      `json:"sandboxes"`
	Active          int      `json:"active"`
	PeakActive      int      `json:"peak_active"`
	Quarantined     int      `json:"quarantined"`
	Allocs          uint64   `json:"allocs"`
	Releases        uint64   `json:"releases"`
	FailNoBlock     uint64   `json:"fail_no_block"`
	FailExhausted   uint64   `json:"fail_exhausted"`
	FailCap         uint64   `json:"fail_cap"`
	KernelConflicts uint64   `json:"kernel_conflicts"`
}

// Failures is the total number of refused allocations.
func (s Stats) Failures() uint64 { return s.FailNoBlock + s.FailExhausted + s.FailCap }

type quarEntry struct {
	idx   int
	until time.Time
}

// dstState tracks, for one destination, which global port indexes are busy
// (active or quarantined) toward it.
type dstState struct {
	busy   []uint64
	cursor int
	quar   []quarEntry
	qhead  int
	active int
}

type sandboxState struct {
	blocks     []int
	active     int
	lastActive time.Time
}

// Allocator hands out source addresses. It is safe for concurrent use.
type Allocator struct {
	mu          sync.Mutex
	cfg         Config
	rangeSize   int
	total       int
	blockSize   int
	blocksPerIP int
	blockOwner  []string
	blockCursor int
	words       int
	tailMask    uint64

	dsts      map[netip.AddrPort]*dstState
	sandboxes map[string]*sandboxState

	portActive []uint16
	portQuar   []uint16

	st Stats
}

// New validates cfg and returns an allocator.
func New(cfg Config) (*Allocator, error) {
	if len(cfg.IPs) == 0 {
		return nil, errors.New("nat: at least one egress IP is required")
	}
	if cfg.PortMax < cfg.PortMin {
		return nil, errors.New("nat: PortMax < PortMin")
	}
	if cfg.Strategy == "" {
		cfg.Strategy = Dynamic
	}
	if _, err := ParseStrategy(string(cfg.Strategy)); err != nil {
		return nil, err
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	rangeSize := int(cfg.PortMax) - int(cfg.PortMin) + 1
	if cfg.MinPorts <= 0 {
		cfg.MinPorts = 64
	}
	if cfg.MinPorts > rangeSize {
		cfg.MinPorts = rangeSize
	}
	if cfg.Strategy == Dynamic && cfg.MaxPorts < cfg.MinPorts {
		cfg.MaxPorts = cfg.MinPorts
	}
	a := &Allocator{
		cfg:         cfg,
		rangeSize:   rangeSize,
		total:       rangeSize * len(cfg.IPs),
		blockSize:   cfg.MinPorts,
		blocksPerIP: rangeSize / cfg.MinPorts,
		dsts:        make(map[netip.AddrPort]*dstState),
		sandboxes:   make(map[string]*sandboxState),
	}
	a.blockOwner = make([]string, a.blocksPerIP*len(cfg.IPs))
	a.words = (a.total + 63) / 64
	if r := a.total % 64; r != 0 {
		a.tailMask = ^uint64(0) << uint(r) // bits past the end are permanently "busy"
	}
	a.portActive = make([]uint16, a.total)
	a.portQuar = make([]uint16, a.total)
	a.st = Stats{
		Strategy:    cfg.Strategy,
		EgressIPs:   len(cfg.IPs),
		PortsTotal:  a.total,
		BlockSize:   a.blockSize,
		BlocksTotal: len(a.blockOwner),
	}
	return a, nil
}

// Config returns the effective configuration.
func (a *Allocator) Config() Config { return a.cfg }

func (a *Allocator) addr(idx int) netip.AddrPort {
	ip := a.cfg.IPs[idx/a.rangeSize]
	port := int(a.cfg.PortMin) + idx%a.rangeSize
	return netip.AddrPortFrom(ip, uint16(port))
}

// blockBase maps a block number to its first global port index. Blocks are
// interleaved across egress IPs so successive reservations spread load.
func (a *Allocator) blockBase(b int) int {
	n := len(a.cfg.IPs)
	ip := b % n
	k := b / n
	return ip*a.rangeSize + k*a.blockSize
}

func (a *Allocator) dst(d netip.AddrPort) *dstState {
	s := a.dsts[d]
	if s == nil {
		s = &dstState{busy: make([]uint64, a.words)}
		if a.tailMask != 0 {
			s.busy[a.words-1] = a.tailMask
		}
		a.dsts[d] = s
	}
	return s
}

func (s *dstState) isBusy(idx int) bool { return s.busy[idx>>6]&(1<<uint(idx&63)) != 0 }
func (s *dstState) set(idx int)         { s.busy[idx>>6] |= 1 << uint(idx&63) }
func (s *dstState) clear(idx int)       { s.busy[idx>>6] &^= 1 << uint(idx&63) }

func (a *Allocator) expire(s *dstState, now time.Time) {
	for s.qhead < len(s.quar) {
		e := s.quar[s.qhead]
		if e.until.After(now) {
			break
		}
		s.clear(e.idx)
		a.portQuar[e.idx]--
		a.st.Quarantined--
		s.qhead++
	}
	if s.qhead > 64 && s.qhead*2 > len(s.quar) {
		s.quar = append(s.quar[:0], s.quar[s.qhead:]...)
		s.qhead = 0
	}
}

func (a *Allocator) maybeDropDst(d netip.AddrPort, s *dstState) {
	if s.active == 0 && s.qhead == len(s.quar) {
		delete(a.dsts, d)
	}
}

// grow reserves up to n more blocks for sb and returns how many it got.
//
// Block choice matters at a deadline. Every sandbox talks to the same few
// destinations, so a block freed by a sandbox that just finished still has
// its ports in TIME_WAIT toward Maven Central. A naive allocator hands that
// block to the next sandbox, which finds nothing usable, doubles into more
// warm blocks, and drains the pool while few ports are actually in use.
// Unless NaiveBlocks is set, grow first looks for blocks with no busy port
// toward d, then for blocks with at least one free port, and never reserves
// a block with nothing usable toward d (that would only hoard ports other
// sandboxes could use for other destinations).
func (a *Allocator) grow(sandbox string, sb *sandboxState, n int, d *dstState) int {
	got := 0
	total := len(a.blockOwner)
	take := func(b int) {
		a.blockOwner[b] = sandbox
		sb.blocks = append(sb.blocks, b)
		got++
		a.blockCursor = (b + 1) % total
	}
	if !a.cfg.NaiveBlocks && d != nil {
		for pass := 0; pass < 2 && got < n; pass++ {
			for i := 0; i < total && got < n; i++ {
				b := (a.blockCursor + i) % total
				if a.blockOwner[b] != "" {
					continue
				}
				busy := a.busyInBlock(b, d)
				if (pass == 0 && busy == 0) || (pass == 1 && busy < a.blockSize) {
					take(b)
				}
			}
		}
	}
	if a.cfg.NaiveBlocks || d == nil {
		for i := 0; i < total && got < n; i++ {
			b := (a.blockCursor + i) % total
			if a.blockOwner[b] == "" {
				take(b)
			}
		}
	}
	a.st.BlocksOwned += got
	if a.st.BlocksOwned > a.st.PeakBlocksOwned {
		a.st.PeakBlocksOwned = a.st.BlocksOwned
	}
	return got
}

func (a *Allocator) busyInBlock(b int, d *dstState) int {
	base := a.blockBase(b)
	busy := 0
	for i := 0; i < a.blockSize; i++ {
		if d.isBusy(base + i) {
			busy++
		}
	}
	return busy
}

func (a *Allocator) findInBlocks(sb *sandboxState, s *dstState) (int, bool) {
	for _, b := range sb.blocks {
		base := a.blockBase(b)
		for i := 0; i < a.blockSize; i++ {
			if idx := base + i; !s.isBusy(idx) {
				return idx, true
			}
		}
	}
	return 0, false
}

func (a *Allocator) findGlobal(s *dstState) (int, bool) {
	if a.total == 0 {
		return 0, false
	}
	start := s.cursor % a.total
	w := start >> 6
	// First word: ignore bits below start.
	word := s.busy[w] | (uint64(1)<<uint(start&63) - 1)
	for scanned := 0; scanned <= a.words; scanned++ {
		if word != ^uint64(0) {
			idx := w<<6 + bits.TrailingZeros64(^word)
			if idx < a.total {
				s.cursor = idx + 1
				return idx, true
			}
		}
		w++
		if w == a.words {
			w = 0
		}
		word = s.busy[w]
	}
	return 0, false
}

// Allocate picks a source address for a new connection from sandbox to dst.
func (a *Allocator) Allocate(sandbox string, dst netip.AddrPort) (Mapping, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.cfg.Now()

	sb := a.sandboxes[sandbox]
	if sb == nil {
		sb = &sandboxState{lastActive: now}
		a.sandboxes[sandbox] = sb
		a.st.Sandboxes = len(a.sandboxes)
	}
	s := a.dst(dst)
	a.expire(s, now)

	var idx int
	switch a.cfg.Strategy {
	case Static, Dynamic:
		if len(sb.blocks) == 0 && a.grow(sandbox, sb, 1, s) == 0 {
			a.st.FailNoBlock++
			a.maybeDropDst(dst, s)
			return Mapping{}, ErrNoBlock
		}
		for {
			var ok bool
			if idx, ok = a.findInBlocks(sb, s); ok {
				break
			}
			if a.cfg.Strategy == Static {
				a.st.FailExhausted++
				a.maybeDropDst(dst, s)
				return Mapping{}, ErrExhausted
			}
			maxBlocks := a.cfg.MaxPorts / a.blockSize
			if maxBlocks < 1 {
				maxBlocks = 1
			}
			if len(sb.blocks) >= maxBlocks {
				a.st.FailCap++
				a.maybeDropDst(dst, s)
				return Mapping{}, ErrSandboxCap
			}
			want := len(sb.blocks) // double
			if len(sb.blocks)+want > maxBlocks {
				want = maxBlocks - len(sb.blocks)
			}
			if a.grow(sandbox, sb, want, s) == 0 {
				a.st.FailExhausted++
				a.maybeDropDst(dst, s)
				return Mapping{}, ErrExhausted
			}
		}
	case Pooled:
		if a.cfg.MaxPorts > 0 && sb.active >= a.cfg.MaxPorts {
			a.st.FailCap++
			a.maybeDropDst(dst, s)
			return Mapping{}, ErrSandboxCap
		}
		var ok bool
		if idx, ok = a.findGlobal(s); !ok {
			a.st.FailExhausted++
			a.maybeDropDst(dst, s)
			return Mapping{}, ErrExhausted
		}
	}

	s.set(idx)
	s.active++
	sb.active++
	sb.lastActive = now
	a.portActive[idx]++
	a.st.Allocs++
	a.st.Active++
	if a.st.Active > a.st.PeakActive {
		a.st.PeakActive = a.st.Active
	}
	return Mapping{Sandbox: sandbox, Src: a.addr(idx), Dst: dst, idx: idx}, nil
}

func (a *Allocator) finish(m Mapping, hold time.Duration, kernel bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.cfg.Now()
	s := a.dsts[m.Dst]
	if s == nil || !s.isBusy(m.idx) {
		return // already released
	}
	s.active--
	a.portActive[m.idx]--
	a.st.Active--
	a.st.Releases++
	if kernel {
		a.st.KernelConflicts++
	}
	if sb := a.sandboxes[m.Sandbox]; sb != nil {
		sb.active--
		sb.lastActive = now
		if a.cfg.Strategy == Dynamic {
			a.shrink(m.Sandbox, sb, m.idx)
		}
	}
	if hold > 0 {
		s.quar = append(s.quar, quarEntry{idx: m.idx, until: now.Add(hold)})
		a.portQuar[m.idx]++
		a.st.Quarantined++
	} else {
		s.clear(m.idx)
	}
	a.maybeDropDst(m.Dst, s)
}

// blockOf maps a global port index back to its block number, or -1 for the
// leftover ports at the end of a range that do not fill a whole block.
func (a *Allocator) blockOf(idx int) int {
	ip := idx / a.rangeSize
	k := (idx % a.rangeSize) / a.blockSize
	if k >= a.blocksPerIP {
		return -1
	}
	return k*len(a.cfg.IPs) + ip
}

// shrink gives a burst block back as soon as none of its ports carries a
// live connection, so a sandbox that briefly needed 16 ports does not keep
// them for the rest of its run. The sandbox always keeps one block.
// Quarantined ports stay busy in their destinations' bitsets, so handing
// the block to someone else cannot break TIME_WAIT.
func (a *Allocator) shrink(sandbox string, sb *sandboxState, idx int) {
	if len(sb.blocks) <= 1 {
		return
	}
	b := a.blockOf(idx)
	if b < 0 || a.blockOwner[b] != sandbox {
		return
	}
	base := a.blockBase(b)
	for i := 0; i < a.blockSize; i++ {
		if a.portActive[base+i] > 0 {
			return
		}
	}
	for i, ob := range sb.blocks {
		if ob == b {
			sb.blocks = append(sb.blocks[:i], sb.blocks[i+1:]...)
			break
		}
	}
	a.blockOwner[b] = ""
	a.st.BlocksOwned--
}

// Release returns a mapping after its connection closed. The pair stays
// quarantined for TimeWait.
func (a *Allocator) Release(m Mapping) { a.finish(m, a.cfg.TimeWait, false) }

// MarkKernelBusy releases a mapping the kernel refused to bind or connect
// (EADDRINUSE / EADDRNOTAVAIL) and quarantines the pair so it is skipped.
func (a *Allocator) MarkKernelBusy(m Mapping) {
	hold := a.cfg.TimeWait
	if hold < time.Second {
		hold = time.Second
	}
	a.finish(m, hold, true)
}

// EndSandbox returns every block the sandbox owns to the pool.
func (a *Allocator) EndSandbox(sandbox string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.endLocked(sandbox)
}

func (a *Allocator) endLocked(sandbox string) {
	sb := a.sandboxes[sandbox]
	if sb == nil {
		return
	}
	for _, b := range sb.blocks {
		if a.blockOwner[b] == sandbox {
			a.blockOwner[b] = ""
			a.st.BlocksOwned--
		}
	}
	delete(a.sandboxes, sandbox)
	a.st.Sandboxes = len(a.sandboxes)
}

// ReapIdle ends sandboxes with no open connections for at least idle.
// keep, if non-nil, protects long-lived identities such as the mirror.
func (a *Allocator) ReapIdle(idle time.Duration, keep func(string) bool) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.cfg.Now()
	var reaped []string
	for id, sb := range a.sandboxes {
		if sb.active == 0 && now.Sub(sb.lastActive) >= idle && (keep == nil || !keep(id)) {
			reaped = append(reaped, id)
		}
	}
	sort.Strings(reaped)
	for _, id := range reaped {
		a.endLocked(id)
	}
	return reaped
}

// Stats returns a snapshot. Quarantine entries that have expired are not
// purged until the destination is next touched, so Quarantined can lag.
func (a *Allocator) Stats() Stats {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.cfg.Now()
	for d, s := range a.dsts {
		a.expire(s, now)
		a.maybeDropDst(d, s)
	}
	return a.st
}

// PortMap renders the port space for the dashboard. When the space has at
// most maxCells ports, each byte is one port: 'a' active, 'q' quarantined,
// 'o' reserved by a sandbox but idle, '.' free. Otherwise the space is split
// into maxCells buckets and each byte is '0'-'9', the busy fraction in tenths.
func (a *Allocator) PortMap(maxCells int) (cells string, perCell int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.cfg.Now()
	for d, s := range a.dsts {
		a.expire(s, now)
		a.maybeDropDst(d, s)
	}
	owned := make([]bool, a.total)
	for b, owner := range a.blockOwner {
		if owner != "" {
			base := a.blockBase(b)
			for i := 0; i < a.blockSize; i++ {
				owned[base+i] = true
			}
		}
	}
	if a.total <= maxCells {
		out := make([]byte, a.total)
		for i := range out {
			switch {
			case a.portActive[i] > 0:
				out[i] = 'a'
			case a.portQuar[i] > 0:
				out[i] = 'q'
			case owned[i]:
				out[i] = 'o'
			default:
				out[i] = '.'
			}
		}
		return string(out), 1
	}
	per := (a.total + maxCells - 1) / maxCells
	out := make([]byte, 0, maxCells)
	for start := 0; start < a.total; start += per {
		end := start + per
		if end > a.total {
			end = a.total
		}
		busy := 0
		for i := start; i < end; i++ {
			if a.portActive[i] > 0 || a.portQuar[i] > 0 || owned[i] {
				busy++
			}
		}
		out = append(out, byte('0'+busy*9/(end-start)))
	}
	return string(out), per
}
