package mirror

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCoalescingAndHits(t *testing.T) {
	var upstreamCalls atomic.Int64
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		<-release // hold every fetch open until all requesters have arrived
		if strings.HasSuffix(r.URL.Path, "missing.jar") {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte("bytes of " + r.URL.Path))
	}))
	defer srv.Close()

	m := New(srv.URL+"/maven2", srv.Client())
	const n = 50
	p := "org/junit/jupiter/junit-jupiter-api/5.10.2/junit-jupiter-api-5.10.2.jar"
	var wg sync.WaitGroup
	outcomes := make(chan Outcome, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			body, out, err := m.Get(context.Background(), p)
			if err != nil || !strings.HasSuffix(string(body), p) {
				t.Errorf("get: %q %v", body, err)
			}
			outcomes <- out
		}()
	}
	// Wait until one request is fetching and the rest are parked behind it.
	deadline := time.Now().Add(2 * time.Second)
	for m.Stats().Coalesced < n-1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	close(release)
	wg.Wait()
	close(outcomes)
	count := map[Outcome]int{}
	for o := range outcomes {
		count[o]++
	}
	if upstreamCalls.Load() != 1 || count[Miss] != 1 || count[Coalesced] != n-1 {
		t.Fatalf("upstream=%d outcomes=%v, want 1 upstream fetch, 1 miss, %d coalesced", upstreamCalls.Load(), count, n-1)
	}
	if _, out, _ := m.Get(context.Background(), p); out != Hit {
		t.Fatalf("second round = %s, want hit", out)
	}
	if _, _, err := m.Get(context.Background(), "x/missing.jar"); err != ErrNotFound {
		t.Fatalf("missing: %v", err)
	}
	if _, _, err := m.Get(context.Background(), "x/missing.jar"); err != ErrNotFound {
		t.Fatalf("missing again: %v", err)
	}
	if got := upstreamCalls.Load(); got != 3 { // 404s are not cached
		t.Fatalf("upstream calls = %d, want 3", got)
	}
}

func TestContentAddressedDedupe(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("identical"))
	}))
	defer srv.Close()
	m := New(srv.URL, srv.Client())
	m.Get(context.Background(), "a/one.jar")
	m.Get(context.Background(), "b/two.jar")
	if st := m.Stats(); st.Paths != 2 || st.Objects != 1 {
		t.Fatalf("paths=%d objects=%d, want 2 paths sharing 1 object", st.Paths, st.Objects)
	}
}

func TestCleanRejectsTraversal(t *testing.T) {
	for _, p := range []string{"", "../etc/passwd", "a/../../b", "a//b", `a\b`} {
		if _, err := Clean(p); err == nil {
			t.Errorf("Clean(%q) accepted", p)
		}
	}
}
