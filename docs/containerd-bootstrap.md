# Installing containerd from conman

Some hosts have no container engine at all. Conman can install one, on bare metal
only, behind an opt-in that is **off by default**.

This page is the honest version: what gets downloaded, what actually gets
installed, what will and will not work afterwards, and why the Windows path
cannot do what the Linux path does.

## What you get

```
Linux   containerd + an OCI runtime engine (crun by default)   -> native containers
Windows containerd + the OS Host Compute Service                -> Windows containers only
```

The two are different subsystems behind one API. There is no configuration that
makes them the same thing.

## Enabling it

```bash
CONMAN_CONTAINERD_BOOTSTRAP=true    # on the AGENT, not the server
```

Without it the setup endpoint refuses and the UI shows no action at all. It is
off by default because installing software on a host is new outbound traffic and
a new root-level write path, and neither should happen by accident.

Every gate must pass before anything is touched, each with its own refusal
reason: the host is *known* to be bare metal (see
[base-metal detection](#base-metal-detection) below), containerd is genuinely
absent, the platform is supported, the agent is elevated, and on Windows the SKU
and container features are right. A host whose verdict is **unknown** is refused:
conman fails closed rather than guessing.

Progress streams as NDJSON (`plan` → `download` → `verify` → `extract` → `engine`
→ `service` → `verify` → `smoke` → `complete`), so an operator watches it rather
than waiting blind.

## The install ends by running a container

The last step, `smoke`, is not a formality. containerd will serve its endpoint
happily while being unable to start anything: the shim `exec`s an engine binary it
does not contain, so a host can have a healthy-looking daemon and fail every
container start. Reporting "installed and serving" on the strength of a listening
socket is how that host gets declared working.

So the agent pulls a small image, creates its own `conman-smoke` namespace, runs
`true`, waits for exit status 0, and then deletes the namespace, the container and
the snapshot. Three outcomes, each reported differently:

| Outcome | What the stream says |
|---|---|
| Exit status 0 observed | *verified by running `<image>` to exit 0* |
| Task could not start | installed and serving, **but a container could NOT start**, plus the reason. A missing engine is named as such and answered with what to install |
| Image unreachable, or no image is safe to pick | installed and serving, **container start NOT verified**, plus why |

The third case is deliberately not called a failure. Pulling needs outbound
registry access, which is a property of the network rather than of containerd, and
a host that was merely unreachable is not a broken host. It is also not called
verified.

On Windows the probe refuses to guess an image: a Windows container's base image
must match the host's OS build revision, so any default would fail on a perfectly
healthy host. Set `CONMAN_SMOKE_IMAGE` to an image matching the host to get a real
verdict there; without it the Windows install reports *not verified*.

## What actually gets installed on Linux

Containerd's release tarball contains:

```
bin/containerd
bin/containerd-shim-runc-v2     # a listener that execs an engine binary
bin/ctr
bin/containerd-stress
```

That second file is the trap. It is a ttrpc shim that `fork/exec`s an OCI engine —
and **the engine is not in the archive**. `BUILDING.md` in containerd says it
outright: *"Runc is the default container runtime used by containerd and is
required to run containerd."* Their `getting-started.md` says you will have to
install runc and the CNI plugins separately.

So conman installs two things, each pinned and each checked against a SHA-256
taken from the upstream published checksum file. An install is **refused** if a
digest is not pinned: this runs as root, and an unverified download-then-exec is
a supply-chain hole, not a shortcut.

| Piece | Default | Size | Pinned |
|---|---|---|---|
| containerd | `v2.4.3` | 34.29 MB download | yes |
| crun | `1.31` | 3.65 MB | yes |
| runc (alternative) | `v1.6.0` | 8.28 MB | yes |

```bash
CONMAN_OCI_ENGINE=auto|crun|runc    # default auto = crun
```

`auto` picks **crun**: 3.65 MB of C against runc's 8.28 MB of Go, with crun's own
benchmark showing roughly half the wall time of runc for 100 container
creations. Set `runc` explicitly if your tooling assumes that name. An
unrecognised value is a hard error, not a silent fallback.

**An existing engine is reused, never replaced.** If `crun`/`runc` is already on
`PATH` — from a distro package, Docker, Podman, k3s — conman installs nothing
extra and says so. And if `/etc/containerd/config.toml` already names a runtime
(a `runtimes` table, or `default_runtime_name` set to anything other than the
generated `"runc"`), conman installs no engine and names none at container
creation: **overriding a deliberate operator choice would be worse than not
offering the feature.**

## Why installing the engine is not enough

Installing `crun` into `/usr/local/bin` changes *nothing* by itself. The runc-v2
shim execs the binary called `runc` unless it is handed a `BinaryName` option
naming another
(`cmd/containerd-shim-runc-v2/runc/container.go` sets `CreateConfig.Runtime` from
`opts.BinaryName`). A downloaded-but-unused crun would leave every container
failing with `exec: runc: executable file not found in $PATH` — the original bug
wearing a new hat.

So the install writes a record into the agent's own state directory, and
`POST /containers` passes that path as `BinaryName` on every container it
creates. That record is why two details matter:

- **Nothing is recorded over an operator's config**, as above.
- **The cgroup driver is read from your `config.toml`, never guessed.** Setting
  `SystemdCgroup = true` because systemd is PID 1 would override a working host's
  choice and produce the classic `containers will not start` failure. No config,
  or no value, means `false` — exactly what `containerd config default` emits.

Conman **never writes** `config.toml`. On a Kubernetes node that file holds the
CRI configuration, and overwriting it would take the node's workloads with it.

## What "installed" is verified to mean

`WaitEndpoint` proves a socket exists. That is a weak promise — it was exactly the
check that let a containerd-with-no-engine install report success. So the flow
also:

- runs `crun --version` from the **absolute installed path**, proving the verified
  bytes are a real executable for this CPU (catches a truncated download, a
  wrong-architecture asset, a missing loader);
- probes for an engine in the install directory and on `PATH`, and in the tarball
  path **fails the install** if none exists;
- in the distro-package path, reports the same probe as a **warning**: there the
  packaging decision belongs to your distribution, and a probe that cannot see the
  file should not abort an install that would have worked.

This is deliberately *not* "a container started". Cgroup mismatch, missing kernel
features and network setup all still bite later. It is the strongest check that
needs no image, no network and no disruption to running workloads, and the
progress line says precisely that.

## Windows: what is and is not possible

Conman will not pretend here, so read this before enabling the bootstrap on a
Windows fleet.

**A Linux container needs kernel primitives Windows does not have**: mount, PID,
net, UTS, IPC and user namespaces, cgroups, overlayfs, `pivot_root`, procfs.
**Every OCI engine in existence is a Linux binary** — runc, crun and youki publish
no Windows build, for exactly this reason. There is no production-ready syscall
translator: WSL1 (the only VM-free Linux layer Windows shipped) never ran
containers and is retired; gVisor requires Linux 5.6+. So no wrapper smuggles
Linux containers onto Windows.

What Windows *can* run is **Windows containers**, and even those are gated:

| Requirement | Detail |
|---|---|
| Edition | **Pro / Enterprise / Education.** Windows 11 **Home cannot run Windows containers** — it is excluded at the edition level, and conman cannot enable it for you |
| Feature | The `Containers` optional feature (and Hyper-V for Hyper-V isolation). Enabling it often needs a **reboot, which conman never performs** — it reports `reboot_required` and stops |
| Base images | Windows couples image to host **build number**. Outside the WS2022/Windows 11 exception, a mismatched build is blocked outright: `The operating system of the container does not match the operating system of the host. (0xc0370101)`. The `latest` tag has not been published for Windows base images since April 2019 — you must tag explicitly. Nano Server is the small option; Server Core images are 3+ GB |
| Architecture | `windows/arm64` has **no containerd release artifacts** (Tier 3). Conman refuses it up front instead of 404ing mid-install |

**Linux containers on Windows require a VM** — WSL2 or Hyper-V. Docker Desktop and
`podman machine` both do this. Conman does not install WSL2, a hypervisor, or a
distro: that is a reboot, a hypervisor and an OS distribution, i.e. a different
product decision. If you need Linux containers on a Windows host, run one of
those and conman will manage the engine they expose.

Also documented and true on Windows containerd: browsing files inside a container
needs `/proc` and `O_NOFOLLOW` handles, POSIX signals beyond `KILL`/`TERM`/`INT`
do not exist, and CPU/network percentages come from `/proc` and cgroup metrics the
Windows shim does not produce. The agent reports all of these as unsupported
rather than charting zeros as if they were readings.

## Footprint, stated honestly

| Stack | Download | Unpacked (minimum viable) |
|---|---|---|
| containerd daemon + shim | 34.29 MB | 50.43 MB |
| + crun | +3.65 MB | **54.08 MB** |
| + runc instead | +8.28 MB | 58.71 MB |
| Docker Engine (static, for comparison) | 78.22 MB | 211.6 MB |

So: **roughly a quarter of Docker's disk footprint**, plus one shim process per
container. Idle RSS is *not* published by any of these projects and conman has not
measured it on representative hardware, so no RAM figure is claimed here.

## Air-gapped and restricted hosts

- The Linux path **prefers your package manager** (`apt-get`/`dnf`/`yum`/`zypper`/
  `apk`, first on `PATH`) when one exists, so containerd comes from your mirrors.
- There is no background update check. Nothing re-downloads anything unless an
  operator clicks *Install containerd*.
- Digests are compiled into the agent, so verification works without reaching the
  checksum files.
- To support air-gapped installs today: pre-install containerd and an engine
  yourself. Conman detects both and offers nothing, which is the correct answer.

## Base-metal detection

The install only runs on hardware it can **prove** is not a container, because
installing containerd inside a container is always wrong. Detection follows
systemd's `detect_container()` precedence (`/proc/1/cgroup`, `container_type`,
`systemd-detect-virt`) and checks `/.dockerenv` last. **WSL counts as a container
here**, deliberately.

There is no reliable user-mode "am I in a container" API on Windows
(`IoGetSiloParameters` is kernel-mode; `/.dockerenv` is never created;
`Win32_ComputerSystem` is SMBIOS-inherited and lies). Where the environment
cannot be decided, the verdict is `Known=false` and the install is **refused**.
`CONMAN_BASE_IS_METAL=true` overrides it for a host you know is bare metal.
