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
