# Benchmarks

Numbers, measured on one machine, with the method published so you can refute
them. Where ConMan loses, this document says so.

If you only take one thing from this page: **control-plane memory is not a
reason to choose or reject ConMan.** Both ConMan and Portainer CE idle in the
tens of megabytes on a single host, and the difference is smaller than the noise
from what else is on your machine. The reasons to choose ConMan are on other
axes (raw `containerd` and Podman, offline operation, no Kubernetes dependency),
and the reasons to choose Portainer CE are too - see [the comparison in the
README](../README.md#how-it-compares).

## Test environment

Everything here was measured on one machine, so the numbers are comparable to
each other and should not be compared to numbers from anyone else's blog.

| | |
|---|---|
| Host | Windows 11, 12 logical CPUs, 31 GB RAM |
| Container runtime | Docker Desktop, Docker Engine 29.10.1, linux/amd64, WSL2 backend (`6.18.58.1-microsoft-standard-WSL2`) |
| ConMan | `conman-server` + `conman-local-agent` from `docker-compose.simple.yml`, built from `main` |
| Portainer CE | `portainer/portainer-ce:latest` and `portainer/agent:latest`, pulled at measurement time |
| Fleet size | **1 host.** This is the biggest limitation of this document |
| Workload on the managed host | Whatever else the author's laptop was running (several dev containers) |

Memory is `docker stats` RSS as reported for the container. CPU is the container
level percentage, so 100% means one full core, not one twelfth of the machine.
Because both products ran on the same engine, the WSL2 layer is shared and does
not bias the comparison in either direction - but it does mean these are not
bare-metal numbers.

## Idle

Both stacks started, were allowed to settle, were sampled three times five
seconds apart, then sampled again after a load burst.

| Component | ConMan | Portainer CE |
|---|---|---|
| Control plane, idle | 35.5 - 37.4 MiB | 19.9 MiB |
| Control plane, during API burst | 39.8 - 42.4 MiB | 22.5 - 27.7 MiB |
| Per-host agent, idle | 19.6 - 20.8 MiB | 19.8 MiB |
| Control-plane image (uncompressed) | 186 MB | 201 MB |
| Agent image (uncompressed) | 145 MB | 203 MB |
| Idle CPU | ~0.05% (one 10 s scrape cycle) | ~0.00% |

Read that honestly: **Portainer CE's control plane is smaller than ConMan's, by
roughly 15-17 MiB.** That is real, and it is the whole gap - about 0.1% of a
16 GB host. ConMan's control plane is a Go API server *and* the static React
bundle served from the same process; it is not obvious where the extra resident
memory is, so the honest statement is "we are about twice the size and it does
not matter at this scale". It may matter to you if you are squeezing a control
plane onto a 512 MB VPS next to everything else, in which case measure on your
host with the commands below.

**Per-host cost is where a fleet comparison actually happens, and it is a wash:**
20 MiB for ConMan's agent, 20 MiB for Portainer's. So a 20-host fleet costs about
`40 + 20x20 = 440 MiB` for ConMan and `20 + 20x20 = 420 MiB` for Portainer in
agent mode - a 5% difference, far below what your workload's own variability
produces.

(Note that a one-host Portainer CE usually runs **no agent at all**, talking to
the Docker socket directly, so a solo install is ~20 MiB for Portainer against
~56 MiB for ConMan's server-plus-agent. ConMan's server can also talk to a local
socket without an agent; the bundled compose runs both so that you see the
multi-host UX immediately.)

## API throughput and latency

A burst of authenticated requests against each product's own hottest realistic
endpoint, 8-12 concurrent clients, sampled with `docker stats` at the same time,
with a concurrent poller measuring how slowly an unrelated lightweight endpoint
answered *during* the burst - that is what "does it stay responsive under load"
actually means.

| | ConMan | Portainer CE |
|---|---|---|
| Requests / errors | 480 / 0 | 480 / 0 |
| Throughput | 828 req/s (repeat run: 619 req/s at lower concurrency) | 201 req/s |
| Concurrent latency p50 / p95 / max | 11.7 / 26.9 / 28.8 ms | 50.3 / 71.5 / 77.4 ms |
| Control-plane CPU during burst | 0.9 - 3.1% | 1.2 - 5.3% |

**These two rows are not a clean head-to-head, and you should discount them
accordingly.** Three confounders, in order of importance:

1. **TLS.** Portainer was reached on `https://:9443` because current releases no
   longer accept the `--http` flag that used to make it configurable; ConMan was
   plain HTTP on `:5173`. Per-request TLS work is plausibly most of Portainer's
   latency and a good share of its CPU. ConMan can and should be run behind TLS
   in production, which would cost it the same.
2. **Different endpoints doing different work.** ConMan was hit on
   `GET /api/v1/agents` (read a small table, return N hosts); Portainer on
   `GET /api/endpoints` (list environments *and* contact each one to report its
   status). Different amounts of work.
3. **Different amounts of data.** One fleet of one host versus one environment.

So the defensible summary is: **both stayed responsive and neither saturated
anything; the ~4x throughput figure is not a fair result and is not a claim we
are making.** What is worth keeping is that ConMan's p95 stayed under 30 ms while
under load, which is the property that matters for a dashboard you click on while
a fleet is misbehaving.

## Startup

Restarting an existing container and polling until it answers:

- ConMan server: **~0.29 s** to first successful `GET /api/v1/health`
  (`{"checks":{"database":"ok","docker":"ok"},"status":"healthy"}`), reported
  `healthy` by its Compose healthcheck shortly after.

Portainer's first run includes interactive administrator setup, so a comparable
"restart to serving" number was not measured. Both images pull in seconds on a
broadband connection; first-pull time is dominated by download, not by either
product.

## Consolidated logs: 100 containers × 200 lines/s

The load benchmark that the 2.0.0 release notes listed as not yet run. It runs
on a GitHub-hosted runner, not on a developer machine, from
[`.github/workflows/bench-logs.yml`](../.github/workflows/bench-logs.yml). Run
[48945363084](https://github.com/deziss/conman/actions/runs/48945363084), on
commit `8bffd00` of PR #6. One run so far; repeat runs will be added as they happen.

### Environment

| | |
|---|---|
| Runner | GitHub-hosted `ubuntu26` image (20261129.15.1), kernel 7.0.0-1020-azure |
| CPU | AMD EPYC 9V45, **4 vCPUs** (shared virtual machine, no pinning, neighbours unknown) |
| Memory | 15,983 MiB total, 14,815 MiB available at start |
| Docker | 29.4.2 server, overlayfs, json-file logging driver |
| Go | 1.24.0 (builds the agent, the hub harness and the generator) |
| Agent | `conman-agent` built from this commit, scrape mode, Docker runtime, `COLLECT_GPU=false`, push off |

The generators, the Docker daemon, the agent, the hub and the client all share
those four vCPUs. The numbers are what this shape of runner gives, not what a
dedicated host would.

### Method

- **Load:** 100 containers, each a static Go binary in a `FROM scratch` image.
  Each prints one line per emit, `<RFC3339Nano timestamp> seq=<n> gen=<id> <padding>`,
  paced to 200 lines/s by catching up to a schedule (a 5 ms tick, not a sleep per
  line). They all wait for one shared start instant, then emit for 60 s and print
  a final `done` line with the count they emitted and their achieved rate.
- **Path under test:** the real agent's `WS /api/logs/multi` (Docker runtime, scrape
  mode, dialed on the runner's private address as in the `replica-e2e` job) →
  the `logfanout` hub → one WebSocket client. The hub and the client are separate
  processes, so their CPU and memory are attributed separately. Latency is
  measured from the line's embedded timestamp to the moment the client reads the
  frame that carries it. Generator, agent, hub and client share one host clock, so
  there is no clock-skew term.
- **Sampling:** the client reads `/proc/<pid>/status` (`VmRSS`, `VmHWM`) and
  `/proc/<pid>/stat` (`utime + stime`) for the agent, the hub and itself once a
  second. Steady RSS is the median of samples from second 10 to second 60. CPU
  average is the tick delta over the 60 s window, so 100% is one core. The
  generators' Docker CPU is sampled separately every 5 s with `docker stats`.
- **Ring probe:** after the run, a second client subscribes with `tail=5000`
  and counts the replay it receives.

### What was included and what was bypassed

| Layer | Status |
|---|---|
| Agent binary, Docker runtime, `WS /api/logs/multi`, per-container rate limiter, agent queue | **Included** (real code, real process) |
| `logfanout` hub: merger, 300 ms watermark, ring buffer, subscriber fan-out, JSON encoding | **Included** (real code, real process) |
| Agent dialer code path (token header, query encoding) | Re-implemented in the harness: same header and query, but without the backend's SSRF allowlist or its token-strength check |
| Browser route `WS /api/v1/scopes/logs`, its frame writer | Replaced by a small loopback WebSocket handler with the same write loop (one text message per frame, close on drop) |
| HTTP authentication, the Pro licence gate, Casbin | **Bypassed** |
| Workloads read model, membership and scope classification | **Bypassed**: membership is a static list of the 100 benchmark containers |
| Browser rendering, the React viewer | **Not included**: the client only reads and parses frames |

### Results

Single run. Produced and delivered counts are per line, from the generators'
`done` lines and the client's parse of the stream.

| Metric | Result |
|---|---|
| Achieved production rate per container (min / mean / max) | 199.8 / 200.0 / 200.0 lines/s |
| Lines produced | 1,199,888 |
| Lines delivered to the client | 1,199,888 (100.000%) |
| Missing lines | 0 |
| Membership frame | 100 sources |
| Dropped markers (agent or hub) | 0 frames, 0 lines |
| Lines marked late | 0 |
| Largest `lines` frame | 3,176 lines |
| Latency p50 / p95 / p99 | 385.8 / 437.4 / 459.1 ms |
| Latency mean / max | 386.0 / 528.9 ms |
| Latency samples above 10 s | 0 |
| Ring replay (`tail=5000`) | 4,900 lines, covering 0.25 s of log time |

| Process | RSS steady | RSS sampled max | VmHWM peak | CPU avg (of one core) | CPU 1 s peak |
|---|---|---|---|---|---|
| Agent | 39.1 MiB | 39.9 MiB | 39.9 MiB | 29.5% | 34.0% |
| Hub (`server` role) | 23.4 MiB | 25.2 MiB | 26.2 MiB | 17.5% | 21.0% |
| Client (browser stand-in) | 14.0 MiB | 16.2 MiB | 16.2 MiB | 12.7% | 16.0% |
| 100 generators, summed (`docker stats`) | - | - | - | 16.9% mean | 120.2% peak |

Read these honestly:

- **Delivery.** Every produced line reached the client, with no drops at 20,000
  lines/s aggregate. The drop path was not exercised, so this says nothing about
  how the system behaves when it is over capacity. The agent's own cap (2000
  lines/s per container) and queue (4096 items) were not reached at 200/s.
- **Latency is the watermark.** p50 of about 386 ms is close to the 300 ms merge
  watermark plus the 100 ms flush cadence, which is the design: the merger holds
  lines until every container has passed the watermark so the output is in
  timestamp order. The latency that matters for a user is therefore set by that
  choice, not by the transport. The benchmark does not separate the two.
- **Ring buffer is small in time.** The hub's ring holds 5,000 merged lines
  (`LOG_FANOUT_BUFFER_LINES` default). At this aggregate rate that is a quarter of
  a second of history. A viewer that reconnects gets a quarter second of replay,
  not a minute. A deployment that wants more history must raise the buffer, and
  must pay for it in memory.
- **Memory is small and flat over 60 s.** The agent held about 39 MiB and the hub
  about 23 MiB; the peak and steady values are within 2 MiB of each other. A
  minute is too short to see a slow leak, so this does not rule one out.
- **Generator CPU shares the runner.** The 100 generators used a mean of 0.17
  cores and a peak of 1.2 cores. They ran on the same four vCPUs as the agent
  and hub, so the agent's and hub's CPU figures are inflated by contention, not
  just by their own work.
- **Client CPU is part of the path.** The client parses every line as JSON; a
  browser does the same and does it on a slower device. The client's 12.7% is
  a lower bound for a real viewer rendering the rows.
- **Status noise.** The stream carries one `closed` status per generator at the
  end of its 60 s, which is normal termination, not an error.

### Not measured

- Repeated runs, so there is no variance estimate. One run on one shared VM.
- Over-capacity behaviour: the drop markers, the eviction path and a slow
  subscriber being disconnected were not exercised. Their numbers are unknown.
- Longer runs (more than 60 s) and memory growth over time.
- More than one host. All 100 containers run on one runner and one agent.
- Real browser rendering, and the backend's own gate, auth and read model.
- Podman, containerd and Kubernetes sources.

## Reproducing this

Nothing here needs a script from this repository.

```bash
# ConMan control plane + local agent, then watch it idle
docker compose -f docker-compose.simple.yml up -d
docker stats --no-stream conman-server conman-local-agent

# Portainer CE, same engine, same host
docker run -d --name portainer-bench -p 9443:9443 \
  -v /var/run/docker.sock:/var/run/docker.sock portainer/portainer-ce:latest
docker stats --no-stream portainer-bench

# Portainer's per-host agent, for the fleet comparison
docker run -d --name pt-agent -v /var/run/docker.sock:/var/run/docker.sock \
  portainer/agent:latest
docker stats --no-stream pt-agent
```

For the load test, hit the endpoint you actually care about with a concurrency
that resembles your usage, and sample `docker stats` from another terminal while
it runs. `hey`, `k6`, or twenty lines of Python are all fine. What matters is
that you measure your fleet size and your endpoint, not ours.

## What is deliberately not measured yet

- **A real multi-host fleet.** Every number above is one host. Per-host agent
  cost is the best proxy, but scrape fan-out, heartbeat volume and metrics
  ingestion all grow with fleet size, and neither product has been measured at
  10-50 hosts here. Until they are, no fleet-scaling claim will be made.
- **Podman and raw `containerd` hosts.** The agent's footprint may differ
  against those sockets, and the `containerd` path in particular is
  monitor-only ([runtime support](../README.md#runtime-support)), so a mixed
  fleet is a different shape of workload.
- **Long-running memory growth.** These are minutes-scale samples. A leak shows
  up over days, not seconds, and the honest answer is that nobody has run that
  observation yet.
- **Metrics-store growth over time.** ConMan retains metric points and prunes
  them on a 6-hour ticker with 30-day retention; the steady-state database size
  that implies for a 50-host fleet has not been measured.
- **Bare metal, ARM, and non-Docker-Desktop engines.** All of it is one
  WSL2/amd64 machine.

If you run these numbers on a fleet you care about and get something different,
that is worth knowing - open an issue or a pull request with your environment and
your results.

## Agent binary size (containerd client migration, v1.8.0)

Measured with `CGO_ENABLED=0 go build ./cmd/agent` (plain dev build, no
`-ldflags -s -w`, so the numbers include symbols) on linux/amd64, Go 1.24.2.

| Build | Bytes | Delta |
|---|---|---|
| Before the migration (`containerd/containerd` v1.7.27 client) | 33,636,980 | - |
| v1.8.0 (`containerd/containerd/v2` v2.1.4 client, cgroups v3, typeurl v2, `k8s.io/cri-api` v0.33.0) | 37,370,579 | +3,733,599 (+11.1%) |

The increase is the cost of the v2 client plus the CRI API and grpc `credentials`
packages. The release binary is stripped by the packaging build, so its delta is
smaller in absolute terms.
