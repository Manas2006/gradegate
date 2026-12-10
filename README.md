# gradegate

**An egress gateway for autograder sandboxes.** It enforces per-assignment allowlists, allocates NAT source ports so the 11:59 PM rush doesn't run out, and runs an in-network Maven mirror. It's written in Go with only the standard library.

![gradegate dashboard during a replayed deadline](docs/dashboard.png)

## The 11:59 PM problem

I'm a TA for ECE 422C (Software Design & Implementation II) at UT Austin, about 100 students, and I run the course's Gradescope autograders. Every assignment works the same way: a submission spins up a short-lived sandbox, the sandbox runs `mvn test` against hidden JUnit tests, and a large share of the class submits in the last hour before the deadline.

This project asks what the **network under those sandboxes** has to do if you run them yourself on serverless infrastructure:

1. **Keep the hidden tests in.** A submission must not be able to POST `HiddenTests.java` to a pastebin, pull a solution from GitHub, or read the cloud metadata server to steal the grader's credentials.
2. **Let the right traffic out.** The semester weather-app project's tests really do call the Open-Meteo API, and every build needs Maven Central. A data-structures assignment needs no network at all.
3. **Survive the burst.** Hundreds of sandboxes share a few egress IPs. Every outbound connection needs a NAT source port, and once closed, a (source, destination) pair can't be reused until TCP TIME_WAIT passes. At the deadline everyone talks to the *same* destinations at once.

gradegate is a working model of that layer: a real proxy that real sockets go through, with a load generator that replays a deadline and a simulator that pushes the same allocator to platform scale.

## Architecture

```mermaid
flowchart LR
  subgraph sandboxes["grading sandboxes (one per submission)"]
    S1["s042-1<br/>project-weather"]
    S2["s017-2<br/>a3-minispotify"]
  end
  subgraph gw["gradegate"]
    ID["identity<br/>sandbox + assignment"] --> POL["policy<br/>default deny"]
    POL --> RES["resolve<br/>refuse internal IPs"]
    RES --> NAT["NAT allocator<br/>static / dynamic / pooled"]
    NAT --> DIAL["kernel-bound dial<br/>exact source IP:port"]
    MIR["Maven mirror<br/>content-addressed,<br/>request coalescing"]
  end
  S1 -- "CONNECT api.open-meteo.com:443" --> ID
  S2 -. "CONNECT pastebin.com:443 (refused)" .-> ID
  S1 -- "GET /maven2/..." --> MIR
  S2 -- "GET /maven2/..." --> MIR
  MIR -- "misses only" --> NAT
  DIAL --> NET(("internet"))
```

| Package | What it does |
|---|---|
| [`internal/nat`](internal/nat) | The source-port allocator. **static** reserves a fixed block per sandbox. **dynamic** starts small, doubles under load and shrinks back after a burst. **pooled** reserves nothing and caps each sandbox. All three reuse a port across *different* destinations (the 5-tuple still differs) and quarantine a (source, destination) pair for TIME_WAIT after close. The dialer binds the chosen port in the kernel (`SO_REUSEADDR` + `SO_REUSEPORT`), so one port really does carry connections to several servers at once. |
| [`internal/policy`](internal/policy) | Default-deny allowlists per assignment, plus a shared list for what every build needs. Raw-IP destinations are refused, and the link-local metadata address is never reachable. |
| [`internal/gateway`](internal/gateway) | HTTP CONNECT and forward proxy. Sandboxes identify themselves with proxy basic auth (`sandbox:assignment`). After DNS, names that resolve to loopback, RFC 1918, link-local or CGNAT addresses are refused, which closes the DNS-rebinding route around a name-based allowlist. Also serves `/api/stats`, an SSE stream and the dashboard. |
| [`internal/mirror`](internal/mirror) | A read-through Maven cache inside the sandbox network. Bodies are stored by SHA-256. Concurrent misses for one artifact wait on a single upstream fetch instead of each opening their own connection. |
| [`cmd/deadline`](cmd/deadline) | Replays a deadline: a procrastination curve with resubmits. Each sandbox cold-starts, downloads a JUnit 5 build's dependencies, runs tests (weather tests call Open-Meteo, and 10% fetch 16 cities in parallel), and 5% try to cheat. |
| [`cmd/fakenet`](cmd/fakenet) | Offline stand-ins for Maven Central, Open-Meteo, a pastebin and GitHub raw, so the demo needs no internet. It prints `LEAK` if anything ever reaches the pastebin or GitHub. Nothing has. |
| [`cmd/natbench`](cmd/natbench) | A discrete-event simulation that drives the **same allocator** with a simulated clock at real scale: 64,512 ports per NAT IP, a 2-hour window, real TIME_WAIT. |

## Run it

```sh
make demo                       # fake internet + gateway + dashboard + one replayed deadline
make compare                    # the same deadline against 7 egress configurations
make bench                      # platform-scale simulation
make test                       # go test -race ./...
```

Or by hand:

```sh
go build -o bin/ ./cmd/...
./bin/fakenet &
./bin/gradegate -strategy dynamic &        # dashboard at http://127.0.0.1:8080
./bin/deadline -deps direct -window 30s    # or -deps mirror
```

Talk to it like a sandbox would:

```sh
# allowed: the weather project may reach Open-Meteo
curl -p -x http://s001-1:project-weather@127.0.0.1:8080 \
  'http://api.open-meteo.com:443/v1/forecast?latitude=30.27&longitude=-97.74'

# refused (403): A3 has no network allowlist
curl -p -x http://s002-1:a3-minispotify@127.0.0.1:8080 http://api.open-meteo.com:443/

# refused (403): link-local address (cloud metadata server) is never reachable
curl -x http://s003-1:a3-minispotify@127.0.0.1:8080 http://169.254.169.254/computeMetadata/v1/

# dependencies through the mirror (X-Gradegate-Cache: miss, then hit)
curl -u s004-1:a3-minispotify -D - -o /dev/null \
  http://127.0.0.1:8080/maven2/org/junit/jupiter/junit-jupiter-api/5.10.2/junit-jupiter-api-5.10.2.jar
```

The demo uses `fakenet`, which speaks plain HTTP even on the hostnames' `:443`, because there's no TLS to terminate locally. `gradegate -real` (with `deadline -tls`) switches to real DNS and Maven Central over TLS. The tunnels are byte pipes, so TLS passes straight through.

## Results

### 1. Live: one deadline, seven egress designs

`./scripts/compare.sh`: 100 students, 139 submissions (with resubmits) over a 30-second compressed window, real sockets through the gateway. Every run uses the same seed, so the same students submit at the same moments; only the egress design changes. The port space is deliberately tiny (1 IP × 256 ports, TIME_WAIT 2 s) so that a 100-student class can exhaust it.

| strategy | block / cap | deps | succeeded | failed: no egress | heavy tests passed | peak ports in use | p95 sandbox time | cheating blocked / leaked |
|---|---|---|---:|---:|---:|---:|---:|---:|
| static | 4 / - | direct | 120 (86%) | 19 | 0/19 | 136/256 | 3.13s | 9 / 0 |
| static | 16 / - | direct | 76 (55%) | 63 | 6/19 | 44/256 | 3.12s | 9 / 0 |
| dynamic (naive blocks) | 4 / 64 | direct | 111 (80%) | 28 | 14/19 | 81/256 | 3.12s | 6 / 0 |
| dynamic | 4 / 64 | direct | 129 (93%) | 10 | 16/19 | 141/256 | 3.13s | 9 / 0 |
| pooled | - / 64 | direct | 139 (100%) | 0 | 19/19 | 152/256 | 3.14s | 12 / 0 |
| dynamic | 4 / 64 | mirror | 130 (94%) | 9 | 18/19 | 41/256 | 2.44s | 9 / 0 |
| pooled | - / 64 | mirror | 139 (100%) | 0 | 19/19 | 41/256 | 2.44s | 12 / 0 |

What I take from it:

- **Static allocation forces a bad choice.** With 4-port blocks, every "heavy" weather test that fetches 16 cities in parallel fails (0/19). With 16-port blocks those tests fit, but only 16 sandboxes can hold a block at once, so 45% of submissions fail during the rush while 212 of 256 ports sit unused at the peak.
- **TIME_WAIT-aware block choice matters.** At the deadline every sandbox talks to Maven Central. A block freed by a sandbox that just finished still has its ports in TIME_WAIT toward Maven. A naive allocator hands that block to the next sandbox, which finds nothing usable, doubles into more warm blocks, and drains the pool while few ports are actually busy. Preferring blocks that are cold for the destination being dialed takes dynamic from 80% to 93% on the same rush (`-naive-blocks` reproduces the before).
- **Reservation is the remaining cost.** Pooled allocation, with a per-sandbox cap for fairness, got every submission through on this rush.
- **The mirror cuts egress by 3.7x and makes builds faster.** Peak NAT ports fell from 152 to 41 and p95 sandbox time from 3.14 s to 2.44 s. About 8,800 dependency downloads were served from 64 upstream fetches.
- **Nothing leaked.** Every pastebin, GitHub and metadata-server attempt was refused. Cheating attempts only run in sandboxes that got that far, which is why the blocked count varies by row.

These are timing-dependent live runs, so individual counts move by a few submissions between runs. A second seed ([results/comparison-seed2.md](results/comparison-seed2.md): 161 submissions, a denser rush) keeps the same ranking and adds one thing. Even pooled-direct drops to 94% there, as TIME_WAIT toward Maven Central fills the port space, and only pooled + mirror gets every submission through (161/161).

### 2. Simulated: how big can the rush get?

`go run ./cmd/natbench`: the same allocator at real scale, with 64,512 ports per NAT IP, a 2-hour window, TIME_WAIT 30 s, and the same sandbox behavior in real time (5 s cold start, 4 dependency connections for 20 s, 60 s of tests, 10% heavy). The last four columns are the fewest NAT IPs with zero failed submissions.

| students | submissions | peak concurrent sandboxes | static 64 | dynamic 32 to 1024 | pooled | pooled + mirror | peak ports, pooled: direct vs mirror |
|---:|---:|---:|---:|---:|---:|---:|---:|
| 250 (one course) | 355 | 35 | 1 | 1 | 1 | 1 | 60 vs 32 |
| 25,000 | 37,192 | 2,998 | 3 | 2 | 1 | 1 | 3,166 vs 311 |
| 100,000 | 149,370 | 11,673 | 11 | 6 | 1 | 1 | 11,937 vs 912 |
| 250,000 | 373,213 | 27,657 | 28 | 14 | 2 | 1 | 27,834 vs 1,817 |

- **For one course, one NAT IP is plenty under any strategy.** The design questions only bite at platform scale.
- **At scale, per-sandbox reservation is what runs out, not ports.** Static 64-port blocks fit at most 1,008 sandboxes per IP no matter how idle they are. At 100k students that's 11 IPs for static against 1 for pooled.
- **The mirror is the biggest single lever**: 10x to 15x fewer NAT ports at peak once you're past one course's scale.
- **TIME_WAIT is what makes the mirror necessary, not just nice.** With the older 120 s default, pooled allocation at 100k students fails 2% of submissions on one IP and needs a second. Ports parked in TIME_WAIT toward Maven Central pile up, because every build talks to the same destination. With the mirror, it stays at one IP.
- At real scale the TIME_WAIT-aware block choice made no difference (identical rows in [results/natbench-tw30.md](results/natbench-tw30.md)). It matters when the port space is tight relative to churn, as in the live demo, not when reservation is the binding limit.

Full tables: [results/comparison.md](results/comparison.md), [results/natbench-tw30.md](results/natbench-tw30.md), [results/natbench-tw120.md](results/natbench-tw120.md) (the older 120 s TIME_WAIT default).

## How this maps to Google Cloud

| gradegate | Google Cloud |
|---|---|
| grading sandbox | a Cloud Run job or service instance, reaching the VPC through Direct VPC egress or a Serverless VPC Access connector |
| NAT allocator, `static` / `dynamic` | Cloud NAT static port allocation (fixed minimum ports per VM) and dynamic port allocation (min/max ports per VM, doubling as a VM nears exhaustion) |
| TIME_WAIT quarantine | Cloud NAT can't reuse a 5-tuple within the TCP TIME_WAIT timeout. For new gateways the default dropped from 120 s to 30 s in 2026. |
| 64,512 ports per egress IP | the TCP source ports each Cloud NAT IP offers (ports 0 to 1023 are not used) |
| Maven mirror | an Artifact Registry remote repository in front of Maven Central |
| per-assignment allowlist | FQDN-based egress firewall rules or a forward proxy such as Secure Web Proxy |

The biggest difference is architectural, and it's the reason the `pooled` strategy isn't free. Cloud NAT is distributed and software-defined: Andromeda does the translation, with no proxy in the path. As I understand it, that's why ports are reserved per VM ahead of time: translation can then happen without per-connection coordination, so per-VM blocks are the price of having no chokepoint. gradegate *is* a proxy, so it can afford a central allocator on every connection. That buys utilization at the cost of putting one component on every connection's path. The middle ground (dynamic blocks, TIME_WAIT-aware block choice, fast shrink) is where I'd want to understand the real system better.

## Limitations and next steps

- **The deadline curve is a model.** Next I want to export real submission timestamps from a past 422C assignment on Gradescope and replay those instead.
- The dependency list approximates a JUnit 5 + Surefire build. A real cold `mvn test` also fetches checksums and a few more plugin dependencies.
- TCP only: no UDP, no IPv6. One process with one allocator lock. Dynamic doubling is modeled on the Cloud NAT behavior described above, not its exact thresholds.
- `-real` mode (real DNS and TLS through the tunnels) is implemented but not yet exercised. Every number above comes from runs against `fakenet`.

## Tests

```sh
go test -race ./...
```

Highlights: a 20,000-step randomized test asserting no two live connections ever share a 5-tuple under any strategy; a kernel test that opens two simultaneous connections from one source port to two servers and checks both servers see that exact address; mirror coalescing (50 concurrent requests, one upstream fetch); and gateway tests for policy refusals, DNS-rebinding refusal and block exhaustion.
