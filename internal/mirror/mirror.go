// Package mirror is a read-through Maven repository cache that lives inside
// the sandbox network. Sandboxes download dependencies from it instead of
// opening their own connections to Maven Central, so at the deadline a
// hundred builds asking for junit-jupiter-api cost one upstream fetch.
//
// Two ideas do the work:
//   - content addressing: bodies are stored by SHA-256, so identical bytes
//     published under two paths are kept once and a stored object can never
//     be silently replaced;
//   - request coalescing: concurrent misses for the same path wait on a
//     single in-flight upstream fetch instead of each starting their own.
package mirror

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"
)

// Outcome says how a request was served.
type Outcome string

const (
	Hit       Outcome = "hit"
	Miss      Outcome = "miss"
	Coalesced Outcome = "coalesced"
)

// ErrNotFound is returned when upstream answers 404.
var ErrNotFound = errors.New("mirror: not found upstream")

// Stats counts mirror activity.
type Stats struct {
	Requests        uint64 `json:"requests"`
	Hits            uint64 `json:"hits"`
	Misses          uint64 `json:"misses"`
	Coalesced       uint64 `json:"coalesced"`
	UpstreamFetches uint64 `json:"upstream_fetches"`
	UpstreamErrors  uint64 `json:"upstream_errors"`
	NotFound        uint64 `json:"not_found"`
	Objects         int    `json:"objects"`
	Paths           int    `json:"paths"`
	StoredBytes     int64  `json:"stored_bytes"`
	ServedBytes     int64  `json:"served_bytes"`
	FetchedBytes    int64  `json:"fetched_bytes"`
}

type call struct {
	done chan struct{}
	body []byte
	err  error
}

// Mirror is safe for concurrent use.
type Mirror struct {
	Upstream     string        // e.g. https://repo.maven.apache.org/maven2
	Client       *http.Client  // its transport decides how upstream connections are made
	FetchTimeout time.Duration // per upstream fetch
	MaxBytes     int64         // stop admitting new objects past this size (0 = unlimited)

	mu       sync.Mutex
	index    map[string]string // repo path -> sha256
	blobs    map[string][]byte // sha256 -> body
	inflight map[string]*call
	st       Stats
}

// New returns a mirror for upstream.
func New(upstream string, client *http.Client) *Mirror {
	if client == nil {
		client = http.DefaultClient
	}
	return &Mirror{
		Upstream:     strings.TrimRight(upstream, "/"),
		Client:       client,
		FetchTimeout: 30 * time.Second,
		index:        make(map[string]string),
		blobs:        make(map[string][]byte),
		inflight:     make(map[string]*call),
	}
}

// Clean validates a repository path such as
// "org/junit/jupiter/junit-jupiter-api/5.10.2/junit-jupiter-api-5.10.2.jar".
func Clean(p string) (string, error) {
	p = strings.TrimPrefix(p, "/")
	if p == "" || strings.Contains(p, "\\") {
		return "", fmt.Errorf("mirror: bad path %q", p)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("mirror: bad path %q", p)
		}
	}
	return path.Clean(p), nil
}

// Get returns the bytes for repo path p and how they were obtained.
func (m *Mirror) Get(ctx context.Context, p string) ([]byte, Outcome, error) {
	p, err := Clean(p)
	if err != nil {
		return nil, "", err
	}
	m.mu.Lock()
	m.st.Requests++
	if sum, ok := m.index[p]; ok {
		body := m.blobs[sum]
		m.st.Hits++
		m.st.ServedBytes += int64(len(body))
		m.mu.Unlock()
		return body, Hit, nil
	}
	if c, ok := m.inflight[p]; ok {
		m.st.Coalesced++
		m.mu.Unlock()
		select {
		case <-c.done:
		case <-ctx.Done():
			return nil, Coalesced, ctx.Err()
		}
		if c.err == nil {
			m.mu.Lock()
			m.st.ServedBytes += int64(len(c.body))
			m.mu.Unlock()
		}
		return c.body, Coalesced, c.err
	}
	c := &call{done: make(chan struct{})}
	m.inflight[p] = c
	m.st.Misses++
	m.mu.Unlock()

	// The fetch is not tied to the first requester's context: if that
	// sandbox gives up, the builds coalesced behind it still get the bytes.
	body, err := m.fetch(p)

	m.mu.Lock()
	delete(m.inflight, p)
	c.body, c.err = body, err
	if err == nil {
		m.store(p, body)
		m.st.ServedBytes += int64(len(body))
	}
	m.mu.Unlock()
	close(c.done)
	return body, Miss, err
}

func (m *Mirror) store(p string, body []byte) {
	sum := sha256.Sum256(body)
	key := hex.EncodeToString(sum[:])
	if _, ok := m.blobs[key]; !ok {
		if m.MaxBytes > 0 && m.st.StoredBytes+int64(len(body)) > m.MaxBytes {
			return
		}
		m.blobs[key] = body
		m.st.Objects++
		m.st.StoredBytes += int64(len(body))
	}
	m.index[p] = key
	m.st.Paths = len(m.index)
}

func (m *Mirror) fetch(p string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), m.FetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.Upstream+"/"+p, nil)
	if err != nil {
		return nil, err
	}
	m.count(func(s *Stats) { s.UpstreamFetches++ })
	resp, err := m.Client.Do(req)
	if err != nil {
		m.count(func(s *Stats) { s.UpstreamErrors++ })
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		io.Copy(io.Discard, resp.Body)
		m.count(func(s *Stats) { s.NotFound++ })
		return nil, ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, resp.Body)
		m.count(func(s *Stats) { s.UpstreamErrors++ })
		return nil, fmt.Errorf("mirror: upstream status %s", resp.Status)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		m.count(func(s *Stats) { s.UpstreamErrors++ })
		return nil, err
	}
	m.count(func(s *Stats) { s.FetchedBytes += int64(len(body)) })
	return body, nil
}

func (m *Mirror) count(f func(*Stats)) {
	m.mu.Lock()
	f(&m.st)
	m.mu.Unlock()
}

// Stats returns a snapshot.
func (m *Mirror) Stats() Stats {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.st
}

// ContentType guesses a response type from the artifact extension.
func ContentType(p string) string {
	switch path.Ext(p) {
	case ".jar":
		return "application/java-archive"
	case ".pom", ".xml":
		return "text/xml"
	case ".sha1", ".md5", ".sha256", ".sha512":
		return "text/plain"
	}
	return "application/octet-stream"
}
