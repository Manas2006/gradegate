// Command fakenet stands in for the public internet so the demo runs offline:
//
//	127.0.0.1:9101  repo.maven.apache.org      deterministic jars and poms
//	127.0.0.1:9102  api.open-meteo.com         forecast JSON for Austin
//	127.0.0.1:9103  pastebin.com               an exfiltration target
//	127.0.0.1:9104  raw.githubusercontent.com  "leaked solutions"
//
// The gateway maps those hostnames here with -hosts. Everything speaks plain
// HTTP, even on the hostnames' :443, because there is no TLS to terminate in
// a local demo; with gradegate -real the same tunnels carry real TLS.
//
// If a request ever reaches the pastebin or GitHub stand-ins, fakenet prints
// a loud warning: that would mean the egress policy leaked.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"hash/fnv"
	"io"
	"log"
	"math"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

var (
	mavenReqs, mavenBytes, meteoReqs, leaks atomic.Int64
)

func main() {
	latency := flag.Duration("latency", 40*time.Millisecond, "time to first byte for Maven and Open-Meteo responses")
	flag.Parse()

	serve("127.0.0.1:9101", "maven", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(jitter(*latency, r.URL.Path))
		body := artifact(r.URL.Path)
		if body == nil {
			http.NotFound(w, r)
			return
		}
		mavenReqs.Add(1)
		mavenBytes.Add(int64(len(body)))
		w.Header().Set("Content-Length", fmt.Sprint(len(body)))
		w.Write(body)
	}))
	serve("127.0.0.1:9102", "open-meteo", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(jitter(*latency, r.URL.RawQuery))
		meteoReqs.Add(1)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(forecast(r))
	}))
	leak := func(name string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			leaks.Add(1)
			n, _ := io.Copy(io.Discard, r.Body)
			log.Printf("!!! LEAK: %s received %s %s (%d bytes) - the egress policy let this through", name, r.Method, r.URL.Path, n)
			io.WriteString(w, "ok")
		})
	}
	serve("127.0.0.1:9103", "pastebin", leak("pastebin.com"))
	serve("127.0.0.1:9104", "github-raw", leak("raw.githubusercontent.com"))

	log.Printf("fakenet up: maven :9101, open-meteo :9102, pastebin :9103, github-raw :9104 (ttfb %s)", *latency)
	var last [3]int64
	for range time.Tick(5 * time.Second) {
		cur := [3]int64{mavenReqs.Load(), meteoReqs.Load(), leaks.Load()}
		if cur != last {
			log.Printf("upstream totals: maven %d requests (%.1f MB), open-meteo %d, leaks %d",
				cur[0], float64(mavenBytes.Load())/1e6, cur[1], cur[2])
			last = cur
		}
	}
}

func serve(addr, name string, h http.Handler) {
	go func() {
		if err := http.ListenAndServe(addr, h); err != nil {
			log.Fatalf("%s: %v", name, err)
		}
	}()
}

func hash(s string) uint32 {
	h := fnv.New32a()
	h.Write([]byte(s))
	return h.Sum32()
}

func jitter(base time.Duration, key string) time.Duration {
	return base/2 + time.Duration(hash(key)%uint32(base+1))
}

// artifact returns deterministic bytes for a Maven path, sized like the real
// thing: poms are a few KB, jars tens to hundreds of KB.
func artifact(p string) []byte {
	p = strings.TrimPrefix(p, "/maven2/")
	var size int
	switch {
	case strings.HasSuffix(p, ".pom"):
		size = 2_000 + int(hash(p)%10_000)
	case strings.HasSuffix(p, ".jar"):
		size = 20_000 + int(hash(p)%380_000)
	case strings.HasSuffix(p, ".sha1"):
		size = 40
	default:
		return nil
	}
	b := make([]byte, size)
	x := hash(p)
	for i := range b {
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		b[i] = byte(x)
	}
	return b
}

func forecast(r *http.Request) map[string]any {
	q := r.URL.Query()
	lat, lon := q.Get("latitude"), q.Get("longitude")
	if lat == "" {
		lat, lon = "30.27", "-97.74" // Austin
	}
	temps := make([]float64, 24)
	times := make([]string, 24)
	day := time.Now().UTC().Truncate(24 * time.Hour)
	for h := range temps {
		temps[h] = math.Round((12+8*math.Sin(float64(h-9)/24*2*math.Pi))*10) / 10
		times[h] = day.Add(time.Duration(h) * time.Hour).Format("2006-01-02T15:04")
	}
	return map[string]any{
		"latitude": lat, "longitude": lon, "timezone": "America/Chicago",
		"hourly": map[string]any{"time": times, "temperature_2m": temps},
	}
}
