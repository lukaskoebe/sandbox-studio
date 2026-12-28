# Spikes and qualifications

The M0 spikes answered the risky questions before the build; later sections record live
qualifications of template builds. Host for all Linux results: Ryzen 5 3450U laptop (4
cores/8 threads, 14 GiB RAM), Linux 7.0, microsandbox 0.7.7, Go 1.26. Spike code is not
production code. Only `spikes/template-jobs` stays in the tree, as template builds still use it;
the others were archived on 2026-11-19 and live in git at
[9080a56f](https://github.com/lukaskoebe/sandbox-studio/tree/9080a56f/spikes): check that commit out to run one again, such as
S1 on a Mac. Sections are records of what was true when they were
written; current behavior is in the component pages linked from the [index](README.md).

| # | Question | Done when | Linux | macOS | Windows |
|---|---|---|---|---|---|
| S1 | Gateway and Docker-in-sandbox | nested container egress attributed to the sandbox, SNI deny works | ✅ | ⏳ needs the Mac | ⏳ no machine |
| S2 | Per-sandbox Studio DNS resolver, IP→name for non-TLS ports | ssh to `github.com:22` matched by name | ✅ (with caveats) | ⏳ | ⏳ |
| S3 | vsock host-socket channel with yamux, both directions (Unix socket vs named pipe) | terminal and port forward over the channel | ✅ | ⏳ | ⏳ (named pipes) |
| S4 | CA injection: guest trust store, runtimes, nested Docker | curl, node, python, git and a container trust intercepted hosts | ✅ | n/a (guest-side) | n/a |
| S5 | Owned vs named volumes in snapshots and forks; rebase mechanism | decision recorded | ✅ (one upstream gap) | ⏳ | ⏳ |
| S6 | Client timeouts while a connection is held | defaults chosen per client | ✅ | n/a (guest-side) | n/a |
| S7 | Harness hooks for the pinned versions, without trust prompts | context injection proven in all three harnesses | ✅ 2026-10-17 (OpenCode V2 pending) | n/a (guest-side) | n/a |
| S8 | Subscription auth (Claude OAuth token via placeholder, Codex ChatGPT login, headless utility calls) | a login-based teammate runs without the long-lived credential in the guest, or the fallback is documented | ⏳ built, awaiting the owner's accounts | | |
| S9 | yzma + embeddinggemma latency and memory | under 50 ms per short query on CPU | ✅ works; 70 ms per query, over the target | ⏳ | ⏳ |

S7 and S8 details: [harnesses](harnesses.md#verified-vs-pending).

## Risks

- **Windows support in microsandbox is a preview, and there is no Windows machine.**
  Windows gets CI builds and unit tests on every commit; VM-level checks (S1, S3) need a
  cloud Windows VM with nested virtualization. Release notes mark Windows as a preview.
- **CGO.** The SDK needs CGO, so releases build on native runners per OS and arch.
- **Hosted CI can't run VMs on macOS or Windows** (no nested virtualization on hosted
  runners). VM tests run by hand on Linux; macOS and Windows need real hardware or
  self-hosted runners.
- **Harness churn.** Config formats and hooks change often. The base image pins harness
  versions; adapters have contract tests against recorded payloads.
- **microsandbox is pre-1.0 (0.7.x).** The SDK version is pinned, wrapped in
  `internal/runtime` and upgraded deliberately. The SDK refuses to launch VMs on an older
  msb, so Studio upgrades the msb in its home when it starts (S11).

## S1 — Gateway and Docker in a sandbox

`go run ./spikes/s1-gateway`

- Sandbox boot about 1 s; `dockerd` ready about 1 s later (`docker:dind`, Docker data on an
  owned 8 GiB disk).
- Every TCP connection from the sandbox **and from containers inside its Docker** arrived at
  the SOCKS5 gateway tagged with the sandbox's SOCKS username.
- Hostnames recovered from TLS SNI and the HTTP Host header; denying `www.wikipedia.org`
  worked in the sandbox and in a nested container. Docker Hub pulls worked through the gateway.
- Gotcha: `MSB_HOME` must be short (Unix socket paths are limited to 108 bytes); the default
  `~/.microsandbox` is fine.
- Gotcha: microsandbox uses the host's resolver list by default, and the first resolver on this
  host (`127.0.0.1`) refuses connections, so DNS failed until resolvers were pinned. Studio
  always pins its own resolver (S2).

## S2 — Studio DNS resolver

`spikes/gw` + `msb run --dns-nameserver 127.0.0.1:15353 …`

- A loopback nameserver is accepted; every guest lookup reached the Studio resolver.
- NXDOMAIN for denied names works.
- IP→name mapping from DNS answers identified a non-TLS connection (`github.com:22`).
- microsandbox's rebind protection drops private answers (`10.1.2.3` never reached the guest),
  but `198.18.0.1` passes and the connection reaches the gateway with the right Host header.
  **Decision:** host services are virtual hosts under `*.studio.internal` resolving to
  `198.18.0.1` and served by the gateway itself.
- **Bug to avoid:** the spike waited 5 s for the client to speak before deciding; SSH servers
  speak first. The gateway must decide immediately on non-HTTP ports when the DNS map already
  knows the name (and use a short sniff timeout otherwise).
- Open: a single resolver port can't tell sandboxes apart. Use one resolver port per sandbox
  (cheap) so the name map and DNS-level decisions are per sandbox.

## S3 — vsock agent channel

`spikes/guest` (Linux, CGO off) mounted with `--mount-file`, `--vsock /path.sock:5000`

- The guest dials CID 2 port 5000; the host accepts on a Unix socket; yamux runs on top.
- Streams in both directions work: guest→host round trip about 5 ms, host→guest about 1.4 ms.
- Mounting the agent binary as a single read-only file works, so updating Studio updates the
  guest agent with no image rebuild. (Production binds the directory `<data>/guest`
  read-only at `/opt/studio` instead.)

## S4 — CA injection and TLS interception

`spikes/gw -mitm example.org,example.net -ca …`; the CA is copied into
`/usr/local/share/ca-certificates/` and `update-ca-certificates` runs at boot.

| Client | Result |
|---|---|
| curl | ✅ trusts the Studio CA |
| git (https) | ✅ |
| Python `urllib` | ✅ (upstream returned 403 to Python's user agent; TLS verified) |
| pip | ✅ |
| Node `fetch` with `NODE_EXTRA_CA_CERTS` | ✅ |
| Node `fetch` without it | ❌ `SELF_SIGNED_CERT_IN_CHAIN` (expected; the env var is required) |
| Containers inside the guest's Docker | ⏳ not covered: they have their own trust stores |

Decisions: the base image sets `NODE_EXTRA_CA_CERTS`, `SSL_CERT_FILE`, `REQUESTS_CA_BUNDLE`
and `GIT_SSL_CAINFO` system-wide. Container registries default to passthrough (`allow`)
rules so `docker pull` never needs the CA. For containers that call intercepted hosts, ship a
documented helper (`studio-ca mount`) that adds `-v /etc/ssl/certs:/etc/ssl/certs:ro` and the
env vars.

Update (M2): no helper after all. A `runc` shim in the guest adds the CA to every container
and build step; see [guest agent](guest-agent.md#ca-trust-and-placeholders-in-the-guest). Verified live with curl, wget, Python, git and Node in
`python`, `node` and `alpine/git` containers and in a `docker build` step.

## S5 — Volumes, snapshots and forks

`msb volume`, `msb snap`, `msb fork` with an owned disk at `/owned` and a named disk at `/ws`.

- Disk snapshots capture the root and **owned** volumes as a point-in-time copy; named
  volumes are excluded entirely. A restore without an explicit binding doesn't mount them,
  and a full restore refuses to start until they're bound or waived.
- A full snapshot of a running sandbox took about 1 s. The restore resumed a running
  background process from its captured state (counter continued 6 → 8).
- Forking a running sandbox requires that its resources are inherited when it uses an
  outbound proxy, TLS interception or secrets (`dangerously_inherit_resources`). The child
  then shares the parent's SOCKS identity and vsock route.

Decisions:
- `/workspace` and `/var/lib/docker` are **owned disks**. Checkpoints, suspend/resume and
  restores then capture everything consistently.
- Restore-as-new-generation inherits resources; that is exactly right because it is the same
  Studio sandbox. (Wrong for the network: see the M3 update below.)
- Fork: until microsandbox can re-key the proxy and vsock route on fork, a forked child shares
  its parent's network identity. Studio labels it as such in the UI, and the guest agent
  re-registers with a new token written via `msb exec` (the exec channel is per sandbox and
  trustworthy). **Upstream feature request:** allow overriding `outbound_proxy` credentials
  and vsock routes when forking or restoring.
- Rebase (new template) copies the workspace through the agent channel (tar stream);
  measure in M3.

M3 integration finding: disk-only capture with microsandbox 0.7.7's default guest flush
rejects the systemd base image: `workload freezer is unavailable: PID 1 handoff workloads
are not wholly owned by agentd's cgroup`. Studio therefore requires a stopped sandbox
for disk checkpoints, and does not fall back to `GuestFlushSkip`. Full execution snapshots
need separate validation with this base image before exposing suspend/resume.

Disk restore also loses the `WithInit(Init.Auto())` configuration: the replacement boots
with `init.krun` as PID 1, `systemctl` fails and the Studio agent does not reconnect. This
matches open upstream [#1676](https://github.com/superradcompany/microsandbox/issues/1676).
The v0.7.7 SDK exposes neither a restore init option nor an init modification API. Studio
therefore gates restore off before modifying either the VM or catalog. The candidate
adoption path additionally checks persisted init configuration as a regression guard.
Catalog/recovery tests use a supported fake runtime; they do not qualify real restore.

M3 update, guests without an init: with agentd as PID 1, microsandbox 0.7.7 freezes the guest
for every capture, so Studio dropped systemd (see [sandboxes](sandboxes.md#boot-and-shutdown)). On the base image, a
live disk checkpoint through Studio took 0.65 s (msb marks it crash-consistent), a full
snapshot 3 to 6 s while the source kept running, and a fork of a running sandbox 2.8 s.
#1676 no longer matters: Start runs `studio-agent boot` whether or not the VM has an init.

Restore stays gated, for another reason: a restored VM doesn't keep the source's network.
With `dangerously_inherit_resources`, a disk restore's stored config has no policy (msb's
default), no resolver, no outbound proxy and no vsock route; inheriting covers host mounts
only. The restore options take policy rules and vsock routes, but neither DNS nameservers nor
a proxy ([upstream #1736](https://github.com/superradcompany/microsandbox/issues/1736), open;
a maintainer says a fix is in progress). Started, such a VM would reach the internet without
the gateway. Studio keeps restore disabled and, as a regression guard, refuses a candidate
whose stored network config doesn't match Create's.

A full restore has the same gap, so suspend/resume waits for #1736 as well. It also needs the
source's vsock route: without one the device layout changes and the restore fails with
`incompatible virtio state: saved IRQ Some(18) does not match destination IRQ Some(17)`.
Meanwhile Studio suspends in place with msb pause/resume, which keeps the VM, its network
and its vsock route (`spikes/suspend`; live run pending).

Checkpoint deletion must move a group head to a surviving member before removing it.
Studio prefers the parent, keeps head changes within the sandbox's group, and always
removes without force. Indexed child dependencies return a conflict; sandbox deletion
removes children before retrying their parents. A singleton head can be removed directly.

## S6 — Hold-and-ask client timeouts

The gateway held TLS connections without answering, and measured when each client gave up:

| Client | Gives up after |
|---|---|
| Node `fetch` (undici) | 10 s (connect timeout includes TLS) |
| pip | 15 s per attempt; about 110 s in total with its 5 retries |
| apt | 30 s per connection, and `apt-get update` still exits 0 |
| curl | 300 s (connect timeout) |
| git over https | 300 s |
| npm | about 5.5 min (`fetch-timeout` 5 min) |

Decisions: hold for up to 60 s. That covers curl, git, npm and apt, and pip succeeds on a
retry after approval. The base image sets `PIP_DEFAULT_TIMEOUT=60` and
`Acquire::http::Timeout "60"`. Node `fetch` fails fast, so the UI popup must appear within a
second or two, and the agent sees a clear 403 message on retry if it's still pending.

## S9 — Local embeddings (yzma + llama.cpp + embeddinggemma-300m Q8_0)

`go run ./spikes/s9-embed -dir <cache>`

- Assets: llama.cpp CPU libraries (about 16 MiB) and the GGUF (334 MB, ungated on Hugging
  Face) downloaded on first run.
- Model load 0.8 s; 768 dimensions; process RSS about 450 MB.
- About 128 ms per document embedding and about 70 ms per short query (CPU, no tuning).
- Retrieval sanity check: 5/5 queries ranked the right note first, using embeddinggemma's
  `task: search result | query:` / `title: none | text:` prompt formats.
- yzma requires Go 1.26, so the module now targets Go 1.26.

Follow-ups: tune threads and context size for query latency; measure on the Mac (Metal) and
Windows.

## M3 — OCI template image spike

Written while M3 was in progress. Notes below that the builder, cache invocation, recovery
jobs, API or UI are "not wired" are superseded: all of them are built
([template builds](template-builds.md)).

### Historical disposable-registry spike

On microsandbox 0.7.7, a loopback registry served a derived image made from the installed
Studio base plus one small gzip layer. Creating a fresh deny-all sandbox took about
2.5 seconds. The registry received manifest, config and new-layer requests, with no base
layer blob requests. Assertions in the guest confirmed an added file, a whiteout hiding
an existing base file, an opaque directory hiding base entries, and an untouched base
file. The spike VM and image reference were removed afterward.

This qualifies image composition with a warm cache, not the template builder. Cached
EROFS layers are keyed by diff ID; if a base layer is missing, the template registry must
serve it or the base must be recovered first. A partial registry is not a portable OCI
image distribution service. The SDK also exposes only a subset of the base config, so
the initial implementation is restricted to Studio's controlled base image. Use a stable
authenticated endpoint and immutable image references in production, not the spike's
ephemeral port.

Source review confirms that `IfMissing` requires a complete valid EROFS/fsmeta/VMDK cache,
not just cached metadata. The v0.7.7 Go SDK has no standalone image-pull method; creating a
temporary deny-all base sandbox can validate/prewarm it. Use the digest-pinned upstream
reference with `IfMissing` for releases, or `Never` for the local-only dev base. This
recovery sequence is source-reviewed; cold-cache recovery was not exercised by the spike.

### Persistent registry qualification (2026-10-09)

Production Studio starts a read-only HTTP registry at `127.0.0.1:7880`, guarded by
an exact Host check and GET/HEAD only. Environment-scoped Basic credentials derive from the
vault-sealed install key. References are digest-only at
`/studio/<env>/<template>@<digest>`; artifacts are stored under private `<data>/templates`.
Publication stages artifacts, renames the completed directory, then marks the catalog entry
ready. Creating/ready/deleting states and startup reconciliation clean up interrupted work.
The service has no tags, uploads or catalog endpoint.

The pure `templateimage.Compose` path supports Studio-controlled bases and the common config
subset. It preserves base layer digests, sizes and diff IDs, normalizes media types, adds the
validated exported layer, and builds cache identity from normalized spec bytes, base digest,
platform and exporter version; catalog entries are environment-scoped. Missing, truncated
or symlinked ready artifacts
return explicit errors without silently replacing the ready record. Same-size corruption is
checked by the OCI client's digest verification. The builder/cache invocation, recovery
jobs, API and UI remain unwired; templates still depend on base layers already being
available in microsandbox's cache.

The production registry passed a live roundtrip on Linux amd64 with microsandbox 0.7.7.
The probe allocated a private loopback port and retained it across a full registry and
SQLite reopen. The digest reference and credentials survived; an unauthenticated manifest
request returned 401, a cross-environment request returned 404, and authenticated GET
returned the published bytes and OCI headers. A request counter confirmed that the SDK
itself authenticated and fetched the manifest before booting the destination VM.

The import preserved the previous filesystem assertions and exclusions: 20 entries,
27,648 tar bytes and 1,425 gzip bytes. Exporter and exact-watchdog SIGKILL probes again
failed without retaining an artifact, and guest writes resumed. Both disposable VMs and
the derived image reference were removed; existing VMs were untouched. The source warmed
the development base first, so this does not qualify cold-cache recovery or the builder.
Production race tests, registry lifecycle tests and the host build also pass.

### Spec and base preparation foundations

The strict YAML parser, deterministic canonical cache representation, shared resource
validation and persisted `max_memory` ceiling are implemented. Existing records migrate
with maximum memory equal to their initial memory. Inputs are validated before narrowing
to SDK integer sizes. The parser rejects unsupported YAML constructs and bounds input,
nesting and collection sizes; setup bytes are preserved except that NUL is rejected.

`PrepareTemplateBase` uses only the configured Studio base: `Never` for the exact local
dev alias and `IfMissing` for digest-pinned references. It creates a uniquely owned,
deny-all 512 MiB VM and inspects the image through the SDK. Cleanup uses an independent
context and checks VM identity and ownership before removal; ambiguous or unsuccessful
cleanup is returned as an error with the recovery name. The SDK exposes a resolved digest
and platform but no index resolution chain. Release digest selection, cold-cache pulls
and startup recovery jobs still need integration/qualification.

On 2026-10-09, `spikes/template-base` passed on Linux amd64 with msb 0.7.7 and the warm,
five-layer dev base. The prewarm left no new VM. A subsequent disposable sandbox retained
512 MiB initial memory and a 1 GiB ceiling in its SDK configuration. Production
`ConfigureGuest` acknowledged installation before the probe checked the CA, placeholder
file and login-shell environment. The probe removed its VM and private state; the three
preexisting VMs were unchanged. No real keychain or secret was used. See the
[qualification command and scope](../spikes/template-base/README.md).

The configuration gate is synchronous and environment-scoped. Control requests bound
pending streams and reply sizes and cancel without dropping the guest session. Real-yamux
tests cover ACK waits, guest/provider errors, oversized replies, saturation and recovery.
The review also exposed yamux's half-close behavior: closing a local stream alone does
not interrupt its read. Control cancellation now expires the stream deadline, and export
sources did the same on close.
This is groundwork for the template build worker, not a completed template-build API.

### Layer transfer and capture foundations

The implemented Go guest exporter sends bounded data frames and a completion trailer with
version, byte count and SHA-256. `templateexport.Receive` validates and normalizes the tar into a gzip
artifact without extracting it. It keeps the artifact only after framing, tar, gzip and
file completion succeed; failures close the source and discard the partial file.

Guest→host bulk data over a vsock route stalls after roughly 128–256 KiB on msb 0.7.7 and
0.7.8 ([vsock bulk probe](../spikes/vsock-bulk/README.md); the channel's narrower limits are in
[guest agent](guest-agent.md#limits-of-the-channel-on-msbs-vsock)), while msb exec stdout delivered
about 6.3 MB/s. Bulk data therefore goes over msb exec: the worker runs `studio-agent
export-layer` and streams its stdout into the receiver, and the agent channel carries no
exports. The persistent authenticated registry and pure image
composition/cache identity and base preparation helper are implemented; the template
builder, cache invocation, recovery jobs, API and UI are not wired.

Copies between VMs no longer use exec stdout: on 2026-10-31 it ran at 4.9 MB/s, while TCP
from the guest through a SOCKS5 proxy ran at 85 MB/s and more, so fork, rebase and disk
resize upload their archives through the gateway
([transfer speed](../spikes/transfer-speed/README.md), [rebase](rebase.md#workspace-and-home-copy)).

The capture probe in `spikes/layer-export` runs **inside a disposable guest**. On Linux
with msb 0.7.7, agentd retained descriptors to the hidden ext4 upper filesystem; their
device identity matched the managed root. Reading through those descriptors worked.
Binding the hidden mount into a private namespace failed, so the probe does not use that
approach. No host backing image was mounted or read.

An independent watchdog owns freeze/thaw and announces readiness only after freezing.
In the probe, a concurrent writer stopped advancing and the raw upper file's digest stayed
unchanged during capture. Normal completion, disconnect, worker SIGKILL and watchdog timeout
all thawed the filesystem and let the writer resume. Control files stayed in `/dev/shm`,
since `/run` is not tmpfs in this guest. Test fixtures were removed afterward. This is the
earlier Python lifecycle probe; it qualifies the freeze/thaw primitive only and is separate
from the production Go exporter roundtrip below.

### Full Go exporter roundtrip

On 2026-10-09, the Go guest exporter and host receiver passed a live source/import roundtrip
in disposable deny-all VMs on Linux amd64, microsandbox 0.7.7 and kernel 6.12.111. The
roundtrip removed the source VM before starting the destination to fit memory. Owner SIGKILL
after the first data frame and SIGKILL of the exact freeze watchdog both caused rejection
with no artifact; source writes resumed, including after emergency thaw.

The successful normal import contained 20 entries (27,648 tar bytes and 1,423 gzip bytes).
It preserved file contents and mode 0751, symlink and hardlink inode identity, the
`etc/issue.net` whiteout, the `/usr/share/doc/base-files` opaque directory, and untouched
base files. Workspace, Docker state, transients, Studio environment config and CA were
excluded; the system bundle matched the base. Its disposable registry relies on a warm
dev-base cache and does not qualify the current production registry or template-builder
integration.

Remaining live qualifications: macOS and Windows hosts, an arm64 guest, and oversized or
backpressured full captures. Userspace cannot guarantee automatic recovery if a kernel
freeze/thaw call never returns; stopping or rebooting the VM remains possible. This result
does not complete all M3 work.
See the [kernel overlay documentation](https://docs.kernel.org/filesystems/overlayfs.html)
and [filesystem freeze semantics](https://man7.org/linux/man-pages/man8/fsfreeze.8.html).

## S10 — Cursor's CLI behind the gateway (2026-10-22)

Read from the CLI's bundle, version `2026.10.22-27dcf5f` (`agent-cli-package.tar.gz` for
linux/x64: 185 MB, 558 MB unpacked, with its own Node). Nothing was run: there is no Cursor
key to run it with.

- `CURSOR_API_KEY` is only used once, sent as `Authorization: Bearer <key>` to
  `POST https://api2.cursor.sh/auth/exchange_user_api_key`. The gateway can swap a placeholder
  there. But the response body holds a real access token (a JWT) and a refresh token, and the
  CLI saves both in `~/.config/cursor/auth.json`. **A placeholder API key would put a real
  session token in the guest.** So `cursor_api` can't be a plain placeholder provider.
- Every later request sends `authorization: Bearer <access token>`, which a placeholder can
  carry. The agent's stream is Connect over HTTP/2. The gateway serves h2 to the guest and
  dials h2 upstream, so headers are swapped on it like on any other request.
- The CLI decodes the token's payload. It checks `exp` and refreshes when the token is less
  than 5 minutes from expiry or the payload doesn't parse. It reads `sub` too, and fails with
  "No auth ID found" without it. A guest token must be a JWT with the real header and
  payload. The Codex login does the same: its signature is the placeholder (`codexGuestAuth`).
- With `CURSOR_AUTH_TOKEN` and no API key, the CLI never refreshes. A refresh attempt finds no
  key, gives up and keeps the token. The CLI reads `auth.json` once and keeps the token in
  memory, so rewriting the file doesn't reach a running agent.
- Hosts: `api2.cursor.sh` for auth and the API. The agent URL comes from the server's config
  (`agentUrl`, `agentnUrl`), and `repo42.cursor.sh` and `api3.cursor.sh` also appear. The key
  must be bound to `*.cursor.sh`.
- Files: `~/.cursor/mcp.json`, `~/.cursor/hooks.json` and `~/.cursor/cli-config.json`.
  Instructions come from `AGENTS.md`, `CLAUDE.md` and `.cursor/rules/**/*.mdc` in the
  project. No global rules file was found in the home, so the managed block would have to go
  into `/workspace`, which every other harness avoids. The hook names include
  `beforeSubmitPrompt`, `stop`, `preCompact`, `afterAgentResponse` and `subagentStop`. No
  session-start hook was found.

What follows for the design:

1. Studio exchanges the key on the host, as it refreshes ChatGPT logins (`login/refresh.go`),
   and writes the guest an `auth.json` whose access token's signature is the placeholder.
2. A re-exchange changes the token's header and payload, which an agent that is already
   running keeps in memory. So each exchanged token needs a placeholder of its own, valid
   until the token expires, and Studio has to exchange well before that. How long the
   tokens live isn't documented. It needs one exchange with a real key to measure.
3. The managed instructions have no home in the home directory. Either Cursor reads them
   from an MCP prompt or the first prompt, or the block goes into `/workspace/AGENTS.md`.
   That is a product decision.

## S11 — Upgrading msb under running sandboxes (2026-10-22)

`spikes/msb-upgrade`, with the steps in its README

SDK 0.7.8 refuses to launch on msb 0.7.7 ("no tested sandbox launch contract"), and the SDK's
`EnsureRuntime` keeps an msb that is already installed. So `runtime.Ensure` runs
`msb --version` and, when that msb is older and in msb's home, installs the SDK's release
over it with `InstallRuntime(Force)`. That stages the new files and renames them over the old
ones.

On Linux amd64, a VM booted by msb 0.7.7 kept running through the upgrade to 0.7.8 (5.5 s).
SDK 0.7.8 ran commands in it and checkpointed it, running and stopped, and it started again
on msb 0.7.8 with its workspace intact. 0.7.8 has no database migrations. macOS and Windows
are untested, and restore is still disabled (#1736).

## S12 — Studio inside a Studio computer (2026-12-05)

A scratch Studio (v0.33.0-62, msb 0.8.4) on a 14 GB, 8-core Linux host made a computer with
`nestedVirt`, 4 CPUs, 8 GB and a 20 GB workspace, from the v0.33.0 base image.

- **Works:** `/dev/kvm` is there and 0666, sudo works, and the image has Node 24, git, make,
  gcc and Docker. Go isn't in the image: the go.dev tarball (1.26.7) went to `/usr/local/go`.
  `make web` took 20 s and `make build` 17 minutes from a cold cache (both agent binaries,
  then Studio). A Studio built there started with its data and msb home on `/workspace`,
  installed msb and served its login link.
- **Not reached: a computer inside it.** On the first try the outer VM died two minutes into
  the inner Studio's image pull, most likely killed by the host's OOM killer: 8 GB of guest
  memory on a host with about 7 GB free. msb's runtime logged no exit, and the host counted
  4 OOM kills since boot. Studio started it again on the next SSH login. The second try,
  at 4 GB, failed with a digest mismatch, because the pull the crash cut off had left a
  half-written layer in msb's `cache/tmp`. The third try ran the host's disk out of space:
  the outer VM's thin disks had grown to 11 GB (Go's caches, the inner msb install and
  image layers), and they don't shrink.
- **Findings:** the 4 GB default home disk is too small for Go's caches (85% full after one
  build): give it 16 GB, or point `GOMODCACHE` and `GOCACHE` at `/workspace`. A dev build
  needs `-image` with a published tag (or `make image` inside), since its own version has no
  image. Plan for about 30 GB of free host disk (the base image on the host, then again
  inside, plus the caches) and a host that can back the outer VM's memory with room to spare.

**Again on 2026-12-28**, on a GitHub Linux runner (4 cores, 16 GB, nested KVM), with a computer
from the Studio dev template (4 CPUs, 8 GB) on the v0.56.0 base image, msb 0.8.7, at Guarded:

- **The documented steps** pass, from cold caches: `make web` 15 s, `make e2e-bin` 2½ min,
  `make check` 13 min, `make e2e` 29 min. Afterwards the home held 5.5 GB and the workspace
  3.6 GB, and 6 GB of memory was available.
- **A computer inside it started once in five tries.** The runner is a VM itself, so this one was
  the third in the other. `make build` took half a minute with warm caches, and the inner Studio
  installed msb and pulled the base image. One guest agent connected; the other starts ran into
  their time limits (`boot guest: exec timed out after 30s`, `context deadline exceeded`), three of
  them in a row after the end-to-end tests, at a load of 7.5. Not tried with one VM fewer around
  it.
- **The outer Studio connected to the inner one** over the computer's SSH, and showed a preview of
  one of its (fake) computers and an artifact.
- **Found:** no template build had finished since msb 0.7.16
  ([template builds](template-builds.md)), and packages that bring D-Bus failed the export too.
  Debian's full `chromium` fails the test of a service worker in a framed preview, and calls
  Google's hosts, which ask; `chromium-headless-shell` does neither.
  `/tmp` is on the root's overlay, where a file's device number isn't its directory's.

## S13 — OpenCode 2.4.5 (2026-12-05)

The linux-x64 release binary (its sum checked against `SHA256SUMS`) ran on the Linux host with
a throwaway `HOME`. Its endpoint was a fake streaming Chat Completions server set up as
Studio's `studio` provider, and studio-agent was a stub that logs hooks and serves one MCP
tool. A throwaway Go driver rendered Studio's files with `harness.OpenCode` and drove
`opencode acp` through `internal/acp`, as chats do. The 2.4.5 source was read at the tag.

- **Unchanged and working:**
  - Studio's 1.x-style `opencode.json`, which 2.x normalizes; AGENTS.md reaches the system
    prompt; `{env:VAR}` keys; an output limit of 32000.
  - `initialize`, `session/new`, prompts, a shell tool call.
  - Set model (`session/set_config_option`); the switched model survives a resume.
  - Cancel, close, resume and load. Load replays the compaction too.
  - Errors still read "session not found" and "does not belong to cwd". Session IDs still
    start with `ses_`.
  - A 1.18.35 session opened in 2.4.5 with the same ID and its history, after the background
    migration to `session_v2`.
- **Changed, and ported:**
  - Steering: `_session/steering` is supported, answering `promptRequired` when idle and
    `injected` mid-turn. A second `session/prompt` mid-turn is refused. The steered message
    reached the plugin's prompt hook.
  - Compaction: `/compact` and auto-compaction (a 6000-token window) send `compaction_update`
    only when the client offers `session.compaction`. The `completed` update's summary is
    content blocks, which made Studio's decoder drop the whole update (fixed: `StringOnly`).
  - MCP: tools sit inside Code Mode (`execute`) unless `codemode: false` is set; with it,
    `studio_<tool>` is offered directly.
  - Plugin: V1 `server()` is never called. `session.idle` and `session.compacted` are gone,
    replaced by `session.execution.*` and `session.compaction.ended`. Tool hooks are
    `ctx.tool.hook("execute.before" | "execute.after")`.
  - Logged hooks after the port: session-start (startup, resume, compact), user-prompt,
    stop per turn, tool-end with a duration, and pre-compact with the transcript. Studio's
    note reached the model after the tool output.
  - Most commands, the TUI among them, start a background `opencode serve --service`
    (127.0.0.1:49374) unless `service.json` has `"disabled": true`. `opencode acp` always
    runs its own stdio server.
- **Config layers** (`opencode debug config`, source): the global
  `~/.config/opencode/opencode.json(c)` and the directory around it, then `OPENCODE_CONFIG`,
  then project files from every ancestor up to `/`, then `.opencode` dirs, then
  `OPENCODE_CONFIG_CONTENT`, then the managed `/etc/opencode/opencode.json(c)`.
  `OPENCODE_CONFIG_DIR` replaces the global directory. There is no environment override for
  `/etc/opencode`, so the managed layer ran under a bwrap `--tmp-overlay /etc`. There, a
  `policies` entry denying `mcp.use` for `*` and allowing `studio` removed an MCP server that
  a project `opencode.json` added, although that file allowed `mcp.use` for `*`.
- **Not verified:**
  - The image build: Dockerfile, arm64 binary, `/usr/local/lib/opencode/version`.
  - The plugin under the VM's OpenCode with the real studio-agent.
  - The TUI in tmux, `opencode --session` and terminal detection.
  - A real model.
  - 1.18.35 running the new plugin; its plugin dependency install stalled on this host.
  - Host-login import: 2.x keeps credentials in SQLite and only imports `auth.json` once, so
    `internal/hostlogins` finds no keys of a host that never ran 1.x.

## S14 — Claude Code and Codex MCP locks (2026-12-05)

The pinned npm packages (`@anthropic-ai/claude-code` 2.1.325 and `@openai/codex` 0.162.1, linux-x64)
ran on the Linux host. Each ran under bwrap with a tmp overlay of `/etc`, its own network
namespace, and a throwaway `HOME`, `CODEX_HOME` and XDG dirs. A go-sdk v1.9.0 server stood in
for Studio's endpoint: `StreamableHTTPHandler` with `Stateless: true`, over TLS from a throwaway CA,
at `https://mcp.studio.internal:9443/<slug>` (through `/etc/hosts` in the overlay), with one `echo`
tool per slug. The same binary in stdio mode stood in for `studio-agent mcp`, for
`studio-agent claude-permission` and for a `rogue` server, and it logged each start. A fake model
endpoint (Anthropic Messages and OpenAI Responses, with dummy keys) logged the MCP tools each
request offered and asked for one tool call. Port 443 can't be bound on this host, so the endpoint
listened on 9443. Portless URLs were checked against the allowlist by whether Claude dialed them.
At the end, OpenCode 2.4.5 (the release binary, its sum checked) ran the same way.

- **Works, Claude Code 2.1.325:**
  - `allowedMcpServers` filters `--mcp-config` and `--plugin-dir` servers. `serverCommand` matches
    `[command, ...args]` exactly. A plugin's `env` isn't compared, so `studio-agent claude-permission`
    with `STUDIO_PERMISSION_SOCKET` loads. A server off the list never starts:
    - For `--mcp-config`, stderr says `Warning: MCP servers blocked by enterprise policy: rogue, …`.
    - A plugin server is dropped silently, with no log line.
    - `claude mcp add` refuses: `Cannot add MCP server "rogue2": not allowed by enterprise policy`.
  - `serverUrl` patterns compare the scheme, the host (as a glob) and the port exactly, then glob the
    path (`D8` in the binary). So `https://mcp.studio.internal/*` admits
    `https://mcp.studio.internal/jira`. It refuses the same host on `:9443`, `127.0.0.1` and other
    hosts. `:*` would admit any port.
  - `managedMcpServers` exists and loads. `claude mcp list` shows
    `jira: https://mcp.studio.internal:9443/… (HTTP) - ✔ Connected`, and the stream-json `init`
    lists it with `source: "managed"`. It needs no allowlist entry: it connected on a port the
    pattern didn't cover. Only `http` and `sse` entries are accepted.
  - `allowManagedMcpServersOnly: true` keeps `--mcp-config` and plugin servers that are on the list.
    What it stops is a lower layer widening the list. Without it, `allowedMcpServers` in
    `~/.claude/settings.json` let `rogue` and a server on another host through. With it, both stayed
    blocked.
  - `env.MCP_TOOL_TIMEOUT` in the same file reaches MCP transports (`timeoutMs` 600000 instead of
    60000).
  - The stateless endpoint works. Claude negotiated 2026-07-28 (`server/discover`, `tools/list`,
    `tools/call`, `subscriptions/listen`), never sent or needed `Mcp-Session-Id`, and a call returned.
    Plugin sessions behave the same and also get the managed servers.
  - Hot reload works in the TUI. An added `managedMcpServers` entry connected 1.5 s after an atomic
    rename of the file (`Detected change to /etc/claude-code/managed-settings.json`). Its tool call
    worked without a restart. Removed entries dropped out
    (`excludeStalePluginClients: marking stale (removed)`).
  - `managed-mcp.json` makes `--mcp-config` exit with `You cannot dynamically configure MCP servers
    when an enterprise MCP config is present`, and plugin servers don't start. So, as planned, no
    `managed-mcp.json`.
- **Works, Codex 0.162.1:**
  - `/etc/codex/config.toml` is read below `$CODEX_HOME/config.toml` and merged per field.
    `codex mcp list` (and `--json`) shows both `jira` and `studio`. `codex mcp get jira` shows
    `startup_timeout_sec: 30`, `tool_timeout_sec: 120` and `default_tools_approval_mode: approve`.
    Neither command connects.
  - `codex exec` connects. It sends a 2025-06-18 `initialize`, then `notifications/initialized`
    (202), then `tools/list`, with no session ID. A `tools/call` ran without a prompt. MCP tools reach
    the model as namespaces (`mcp__jira` / `echo`).
  - CA trust: `CODEX_CA_CERTIFICATE` and `SSL_CERT_FILE` each work. With neither, the TLS handshake
    fails, Codex retries three times, and the session goes on without `jira`.
  - `requirements.toml` is an allowlist. Any server it doesn't name is shown as
    `disabled: requirements (/etc/codex/requirements.toml)`. So is `jira` moved to another URL, and
    `studio` pointed at another binary.
  - `identity.command = "<bin>"` checks only the executable: `args = ["mcp", "--evil"]` stays
    enabled. The matcher form `[mcp_servers.studio.identity.command]` with
    `executable` and `args = [{ match = "exact", value = "mcp" }]` pins the args too.
- **Differs from the design:**
  - Claude: drop the `serverUrl` entry. Managed entries don't need it. With it, a `--mcp-config`
    entry with the same name replaces the managed one: `jira` pointed at
    `https://mcp.studio.internal/other`, which fails only at Studio's gateway. Without the entry,
    that `jira` is blocked and the managed one stays. The user scope (`claude mcp add`) can't shadow
    a managed entry either way.
  - Claude: hot reload works only in the TUI. `claude -p --input-format stream-json` logs the change
    and updates its settings, but it neither connects an added server nor drops a removed one
    (watched for 60 s and for 15 s). That mode runs subscription chats and the ACP adapter's SDK, so
    chats need Restart to apply.
  - Codex: the user layer wins per field. `http_headers`, `bearer_token_env_var` (sent as
    `Authorization: Bearer …`), `tool_timeout_sec = 5` and `default_tools_approval_mode = "prompt"`
    all applied. The call still ran without a prompt under `approval_policy = "never"` with full
    access. Studio already drops `Authorization`, and only the agent's own calls suffer from a lower
    timeout.
  - Codex: a requirements typo stops Codex at startup (`failed to parse requirements layer … data
    did not match any variant of untagged enum RawMcpServerIdentity`). An unknown key in
    `config.toml` is ignored without a word. The golden files need to cover both.
  - Codex: use the matcher form for `studio` so that its args are pinned too.
- **OpenCode 2.4.5 (optional):**
  - The planned `/etc/opencode/opencode.json` with `policies` works in sessions. `opencode run`
    connected `jira` (2026-07-28, no session ID) and the user layer's `studio`. It never started a
    user-layer `rogue` or contacted a second remote. Without `policies`, both connected.
  - A remote `timeout: 120000` becomes `startup`, `catalog` and `execution`.
  - `opencode mcp list` printed `No MCP servers configured` in every case, with or without
    `--standalone`, so it can't serve as a check.
- **Not verified:**
  - Port 443 and the VM. The endpoint ran on 9443, and the portless pattern was checked only by
    whether Claude dialed it.
  - ACP `session/new` servers through `claude-agent-acp`. The SDK passes them as `--mcp-config`, so
    they should behave like that path.
  - A real model. A fake endpoint drove the tool calls.
  - Codex hot reload.
  - OpenCode's model turn (it waited for models.dev, offline here), and Bun's CA trust through
    anything but `NODE_EXTRA_CA_CERTS`.
- **In passing:**
  - A 401 with `WWW-Authenticate` made Claude retry with a 2025-11-25 `initialize`, then fetch the
    `resource_metadata` URL, and `claude mcp list` showed `✘ Failed to connect`. That agrees with
    the design's "never a 401".
  - The TUI with an API key asked "Make auto mode your default permission mode?" on its first
    start, and that dialog swallowed the first prompt.

## S15 — The desktop app and a pinned CA (2026-12-07)

The question: can the app's webview open another computer's Studio and trust that Studio's remote
CA for that one origin, without the system trusting it? That is what "Connect to another Studio"
needs (remote access, stage 3). The terminal does it in Go (`studio pair`). A webview does its own
TLS.

**Linux (WebKitGTK 4.1, 2.52.6): works.** A C prototype loaded a page from a loopback server with a
private CA and a leaf that the CA signs. The server sent the leaf alone, as Studio does. The view's
`load-failed-with-tls-errors` signal hands over the certificate the server showed.
`g_tls_certificate_verify(cert, identity, pinned_ca)` checks it against the pinned CA and the host
name. `webkit_web_context_allow_tls_certificate_for_host(context, cert, host)` then allows that
certificate for that host, and the page loads again. After that, the page's `fetch()` and its
`wss://` WebSocket both worked. Without the allowance, the load failed with "Unacceptable TLS
certificate". Nothing changes outside the web context.

- The allowance is for one certificate, not for the CA. Studio's leaf changes when it renews, when
  the names change and with a new CA. The signal fires only for page loads, so a leaf that changes
  under an open page breaks its fetches and its WebSocket until a reload. The app can check the
  leaf from Go ahead of time, or reload on a failed load.
- Wails v3 makes its views with the default web context, and `NativeWindow()` gives the
  `GtkWindow`. The app would find the `WebKitWebView` in the window's widgets for the signal. GTK4
  builds (WebKitGTK 6.0) have the same call on the network session:
  `webkit_network_session_allow_tls_certificate_for_host`.
- The offscreen window needed `WEBKIT_DISABLE_COMPOSITING_MODE=1` here (no GL). A real window
  doesn't.

**macOS (WKWebView): a likely path, not tried.** No Mac was at hand. WKWebView asks its navigation
delegate about server trust, through `webView:didReceiveAuthenticationChallenge:completionHandler:`.
The app would set the pinned CA as the only anchor (`SecTrustSetAnchorCertificates` and
`SecTrustSetAnchorCertificatesOnly`), evaluate, and answer with a credential for that trust. Wails
v3's `WebviewWindowDelegate` is the navigation delegate but doesn't have that method. The app
would need a Wails change, or to add the method to Wails' class at run time with the Objective-C
runtime. Whether the delegate is also asked for subresources and WebSockets is unverified.

**Windows (WebView2): no path without Wails.** WebView2 has `ServerCertificateErrorDetected`
(`ICoreWebView2_14`). It gives the server's certificate, which Go could check against the pinned
CA, and `AlwaysAllow` allows it for the session. go-webview2 has the bindings, but Wails v3 keeps
its `edge.Chromium` unexported and offers no hook. The app-wide alternative,
`--ignore-certificate-errors-spki-list` in `AdditionalBrowserArgs`, pins a leaf key. Studio makes a
new key with each leaf, and the flag holds for the whole browser process.

**Beyond TLS.** The app's bridge (`cmd/studio-app/bridge.go`) takes messages from Studio's own
origin. A remote origin must get no bridge, or only the window buttons. In the prototype's page,
`PublicKeyCredential` and `navigator.credentials` were undefined: WebKitGTK offers no passkeys, so
a Linux app would stay at the steer tier, like a terminal. The app would also need its own
pairing screens and its own list of remote Studios.

**Recommendation:** don't build it yet. Linux is easy, but macOS needs a Wails change or run-time
patching, and Windows needs a Wails change. The terminal (`studio pair`, `-connect`) and a paired
browser already cover another computer's Studio. Next step: ask Wails upstream for a server-trust
hook on every platform: a callback with the certificate and the host that answers allow or deny.
Then build all three on it, with the bridge closed to remote origins. The Linux prototype is
`webkit_web_context_allow_tls_certificate_for_host` behind `load-failed-with-tls-errors`, as
above.

## S16 — App previews on a paired phone (2026-12-07)

The question: how can a phone paired over remote access open a computer's app previews? A
preview runs an agent's code in the phone's browser. That code must not use or overwrite
Studio's cookies, read Studio's responses, reach Studio's API with the device's credentials, or
reach another computer's preview session. The phone must reach the preview at home and over
WireGuard to the router, where mDNS doesn't carry
([remote access](design/remote-access.md#previews-devtools-and-mcp-sign-ins-from-a-device)).

**How it was tested.** A throwaway Go server (standard library only) served TLS on 127.0.0.2,
standing in for the host's LAN address such as 192.168.178.20, on three ports. One leaf covered
every test name and the IP. Chromium 156 (Playwright 1.64) reached the names through
`--host-resolver-rules` and trusted the leaf through `--ignore-certificate-errors-spki-list`.
WebKit 27.2 (Playwright's WPE build, standing in for Safari) reached them through a CONNECT
proxy that sent every name to 127.0.0.2, with `ignoreHTTPSErrors`. A tagged request logged the
cookies, `Origin` and `Sec-Fetch-*` headers that reached the server. Each result below held in
both engines unless it says otherwise. The prototype isn't in the tree.

- **Trap:** Playwright's `goto` in WebKit treats the current page as the initiator. A goto from
  another site therefore sends no SameSite=Strict cookie. Chromium's `goto` acts like the
  address bar. So the script opened a page on the target origin before reading its cookies.
- **Caveat:** WebKit on Linux keeps cookies in libsoup's jar, not in CFNetwork's as iOS does. Its
  limits and its eviction can differ on an iPhone.

| Candidate | Studio's cookies and API | Other previews | Home Wi-Fi | WireGuard | Verdict |
|---|---|---|---|---|---|
| 5. Other ports of Studio's name | exposed | exposed | yes | yes | unsafe |
| 3. Paths with a CSP sandbox | safe if the proxy strips cookies | apart (opaque origins) | yes | yes | breaks apps |
| 1. Flat `.local` names | safe | apart | yes (mDNS) | no | home only |
| 2. The IP literal, a port each | safe | one cookie jar | yes | yes | recommended |
| 4. Own wildcard name, tailnet | `Domain=` cookies reach it | one site | owner's DNS | owner's DNS | setup, still one site |
| 6. The teammate's browser | safe | apart | yes | yes | works today, as a picture |

**5. Other ports of Studio's name: unsafe (confirmed).** Cookie jars and SameSite both ignore
ports.

- The device cookie (`__Host-`, HttpOnly, Strict) set on `:18443` went with every request to
  `:18444`. A preview's server there would get it unless the proxy stripped it.
- A `Set-Cookie` from `:18444` replaced it. JS on `:18444` couldn't overwrite it, since it is
  HttpOnly. But in Chromium, 300 cookies set by JS on `:18444` evicted it (5 of 5 runs). Linux
  WebKit kept all 301.
- A credentialed fetch from `:18444` to `:18443` was `same-site` and carried the Strict cookie.
  JS on `:18444` read Studio's non-HttpOnly cookies.

**3. Paths under Studio's name with `Content-Security-Policy: sandbox`, without
allow-same-origin: dropped.** It breaks apps, and Studio's cookies still need stripping.

- The page's origin was `null`. `document.cookie`, localStorage, sessionStorage, IndexedDB and
  service worker registration threw SecurityError. A dedicated worker failed.
- The app's own API failed without CORS headers. A module script without them failed in Chromium,
  while WebKit loaded it. `history.pushState` threw in WebKit, which breaks SPA routers on an
  iPhone. Dev servers also assume they are served at `/`, not under a path.
- The page's subresources were `cross-site` and carried only SameSite=None cookies. But the
  page's own navigation carried Studio's Strict cookies, and its `Set-Cookie` landed in Studio's
  jar.

**1. Flat per-preview `.local` names over mDNS: fully isolated, but home Wi-Fi only.**

- `web-3000-dev-studio-host.local` got none of `studio-host.local`'s cookies, on the same port.
  A fetch between the two was `cross-site` and carried no Strict cookie. `Domain=local` was
  refused, from JS and from `Set-Cookie`.
- Nested names aren't isolated. `a.studio-host.local` set a `Domain=studio-host.local` cookie that
  Studio got, and its requests were `same-site`. `local` isn't on the Public Suffix List, so
  the default rule makes `studio-host.local` the site.
- Publishing was read about but not run, and nothing was announced on the network:
  - **Linux:** Studio already links godbus (`internal/secrets/locked_linux.go`). On the system
    bus it would call Avahi's `Server.EntryGroupNew`, then
    `EntryGroup.AddAddress(interface, protocol, flags, name, address)` with the no-reverse
    flag, then `Commit`. `StateChanged` reports a name collision. Avahi's D-Bus policy lets any
    user call it except `SetHostName`, and the names go away when the connection closes. It
    needs avahi-daemon running; `disable-user-service-publishing=yes` would refuse it.
  - **macOS:** `DNSServiceRegisterRecord` from `dns_sd.h` in libSystem. The release build of
    `studio` already uses cgo. A `/usr/bin/dns-sd -P` child process per name would also work.
  - **Windows:** `DnsServiceRegister` (**unverified**).
- A DNS label holds at most 63 characters. `<port>-<computer id>-<host>` leaves about 40 for the
  host's name.
- mDNS stays on the local link, so the phone can't resolve these names over WireGuard. Whether
  Android resolves `.local` at all is still **unverified**.

**2. Previews on the listener's IP literal, a port each, with Studio on its name: isolated from
Studio, but not from each other.**

- The IP is a site of its own. The name's device cookie never reached `IP:18444`. JS and
  `Set-Cookie` on the IP couldn't touch it: neither a `__Host-` cookie of the same name nor
  `Domain=studio-host.lan` did. A flood of 300 cookies on the IP left it alone too.
- From the IP to the name, a fetch was `cross-site` and carried only SameSite=None cookies. A
  top-level navigation carried Lax and None cookies, never Strict ones.
- Two ports of the IP are one site:
  - The HttpOnly and JS cookies of `IP:18444` went to `IP:18445`'s server.
  - JS on `:18445` read and overwrote the non-HttpOnly one, but not the HttpOnly one.
  - Requests between the two were `same-site`.
  - `Clear-Site-Data: "cookies"` on one port cleared the other port's cookies too, while
    `"storage"` cleared only its own port's localStorage.
  - localStorage stayed apart per port.
- A gate can tell the senders apart:
  - Another port of the IP sends `Sec-Fetch-Site: same-site`. Studio's hand-over is
    `cross-site`, and the page's own requests are `same-origin`.
  - A WebSocket handshake from another port carried that port's Strict cookie. Chromium sends no
    `Sec-Fetch-Site` on a handshake, but both engines send its `Origin`.
- It reaches wherever the listener's address does: Wi-Fi, WireGuard to the router, or a tailnet
  address.

**4. The owner's wildcard name, or a tailnet: one site, unless the names sit under a public
suffix.**

- `3000-x.studio.example.com` and `studio.example.com` were `same-site`. A `Domain=example.com`
  cookie from the preview reached Studio, while a `__Host-` cookie with a Domain was refused.
- The same held for `web-3000.lan` beside `studio-host.lan`, and for two names in
  one tailnet. `ts.net` is on the Public Suffix List, so each tailnet is one site.
- `home.arpa` is on the list too. `3000-x.home.arpa` and `studio-host.home.arpa` were
  `cross-site`, and `Domain=home.arpa` was refused. So flat `home.arpa` names would be sites of
  their own, and the CA's name constraints already permit `home.arpa`. Each name would come
  from a DNS server the owner runs, with a wildcard. They would reach over WireGuard if the VPN
  hands out that server. A typical home router can't serve such a wildcard, and Studio can't publish the
  names.
- A wildcard under the owner's public domain also needs an exception in the router's rebind
  protection, and a wildcard certificate made outside Studio. `tailscale cert` covers only the
  node's own name.

**6. The teammate's browser in the live view (found while reading): works today.** A paired
phone already watches and drives the teammate's browser at the steer tier. That browser opens
`localhost:<port>` of the computer that drives it ([browser](browser.md#localhost)). No preview
code runs on the phone. But the phone sees a picture, not its own engine's rendering.

**Hand-over and revoke.** These are the same for a name or an address:

- **Ticket:** the device's Studio page asks for a one-time ticket. It lasts a minute and is bound
  to the device and to the preview's host and port. The page opens
  `https://<preview>/__studio/preview-login?token=…` top-level, in a tab of its own. A frame under
  Studio's page would need a third-party cookie, which Safari blocks.
- **SameSite:** a Strict cookie set on a 303 that a cross-site navigation reached wasn't sent on
  the redirected request, in either engine. A Lax one was. A same-origin meta refresh in between
  let the Strict cookie through. So: Strict, with a meta-refresh hop.
- **Cookie name:** on a shared IP, cookies ignore ports, so the cookie's name carries the port,
  such as `__Host-studio_preview_7901`.
- **Revoke:** the cookie names the device, and the gate checks that device on every request
  against the in-memory table the device check already keeps. A revoke ends it at the next
  request. The device's connection registry closes its preview sockets, such as HMR, at once.
  The cookie lasts 8 hours, as on loopback.
- With a CSP sandbox, the opaque origin sends no cookie, so a capability in the path would stand
  in for one. The live view uses the device's own session.

**Recommendation: previews on the IP (candidate 2), with Studio off the IP.** It is the only
candidate that keeps preview code away from Studio's cookies and API and still reaches the phone
at home and over WireGuard, with no setup. It takes:

- **Studio answers by name only.** Studio's own pages and API answer on the remote listener by
  name only, and the IP moves to the previews. Otherwise the device cookie sits in the IP's jar,
  and candidate 5's results apply. Pairing by address ends; passkeys already need the name.
- **A port per preview:** one TLS port per open preview on each bound address, from a range above
  the listener's port, such as 7900–7999. A computer and port keep their preview port, so the
  preview keeps its origin and storage. The listener's leaf already carries the IP. When a
  preview port goes to another preview, its first login sends `Clear-Site-Data: "storage"`,
  which stays on that port. It never sends `"cookies"`, which would clear every port.
- **The gate:** on a preview port, it refuses `Sec-Fetch-Site: same-site`. It also refuses an
  upgrade or an unsafe method whose `Origin` isn't the preview's own.
- **Cookies apart:** the proxy keeps each preview's app cookies to that preview. It renames a
  guest's `Set-Cookie` into the preview's own namespace and forwards only that preview's cookies.
  So one computer's HttpOnly cookies never reach another computer's server. Studio's cookies are
  stripped as today.
- **Sessions:** the hand-over, cookie and revoke above.

Trade-offs:

- **Script-readable cookies are shared.** On the same phone, one computer's preview JS can read
  and overwrite another computer's non-HttpOnly cookies. It can also flood the jar to evict that
  preview's cookies. The proxy can't stop what scripts do. Studio could narrow this to one
  computer's previews per device at a time, with `Clear-Site-Data: "cookies"` on each switch.
  That costs the apps' logins on every switch, and a tab left open across a switch still reads.
- **The CA:** the phone must trust Studio's CA for the IP, even if it opens Studio by the name of
  an owner's certificate.
- **Renamed cookies:** an app whose JS reads a cookie its server set would see the renamed one.
  Studio's injected preview script could translate the names for it.
- **Network:** the host's firewall must let the port range in. A new DHCP address moves every
  preview's origin.
- **Names later:** fully separate sites need names, such as per-preview `.local` names at home or
  flat `home.arpa` names from the owner's DNS. They can come later, with the same hand-over.

## S17 — Another Studio over SSH (2026-12-22)

For [connected Studios](design/connected-studios.md). A throwaway proxy forwarded a Unix socket to
the far Studio's port with the system's `ssh`, fetched a login with `studio login-url`, and served
that Studio at `studio-<name>.localhost`. It ran on GitHub's Linux runner against a Studio behind the
runner's own SSH server, the same with 20 ms added to the round trip, and Studio 0.52.0 inside a
Studio computer.

The forward is up after about 0.2 s and the login after another 0.3 s. Medians, over three runs:

| | Direct | Over SSH, same machine | 20 ms away | Inside a computer |
|---|---|---|---|---|
| Open a page | 0.45–0.58 s | 0.53–1.16 s | 1.52–1.57 s | 0.55–1.20 s |
| One request | 1 ms | 1–2 ms | 23–24 ms | 2–4 ms |
| A key until it shows | 9–10 ms | 9–10 ms | 21 ms | 9–10 ms |
| The same during an upload | 9.5 ms | 9 ms | 21 ms | 11 ms |
| Upload (one run) | 359 MB/s | 202 MB/s | 67 MB/s | 52 MB/s |

- **The browser tests through it:** of 98, 89 passed as they are. Three about artifacts failed until
  the proxy put its own address into `Content-Security-Policy` and `Allow-CSP-From`; then they
  passed. The other six are previews and DevTools, which use the far Studio's own `*.localhost`
  names.
- **Inside a Studio computer:** `ssh <computer>.studio` reaches it. `studio` there is the agent's
  command, which has no `login-url`, so the inner Studio needs its full path.
- **Browsers:** in Chromium 156 and Firefox 157, `studio-nas.localhost`, a preview's name,
  `localhost` and `127.0.0.1` are different sites, and no login crosses. WebKit 27.2 on Linux sends
  the login from a page on `localhost`, though it marks the request cross-site. Safari 27.2 resolves
  no `*.localhost` name on macOS 15. On macOS 26 it does and keeps logins apart, but a page there
  can set a cookie for `localhost` that every such name gets. It sends no strict cookie on the first
  navigation from another site.
- **`PATH`:** a command over SSH on Linux doesn't find `~/.local/bin/studio`. The macOS runner did,
  but its `PATH` is set up for that; zsh reads only `.zshenv` there.

Not tried: two real computers, a far Studio on Windows, a slow or lossy line.

## Still open

- S1–S3 on the Mac: GitHub's macOS runners have no Hypervisor.framework, so this needs a
  real Mac. Windows needs no cloud VM: the hosted `windows-2025` runner has the Windows
  Hypervisor Platform, and since 2026-10-17 the smoke workflow there boots a sandbox and runs
  the live browser test (Docker inside, the gateway and DNS with an approval, the guest
  agent, a preview), which covers S1–S3. S9's model runs in that workflow on Linux, macOS and
  Windows (`TestLlamaEmbeds`); its timing on the Mac (Metal) is still unmeasured.
- S7: the `gpt-6-luna` model ID and price, which need an OpenAI key
  ([harnesses](harnesses.md#verified-vs-pending)).
- S13: OpenCode 2.4.5 in the built image and a VM: the TUI, the plugin with the real
  studio-agent, arm64.
- S14: the MCP locks in a VM on port 443, with ACP `session/new` servers and a real model
  turn; Codex hot reload.
- S15: the desktop app's "Connect to another Studio". It waits on a server-trust hook in Wails
  for macOS and Windows. The macOS delegate path is untried.
- S16: previews on a phone aren't built. Still untried: a real iPhone and Android phone (an IP
  SAN under the CA's IP constraints, Safari's cookie limits, `.local` on Android), and mDNS
  publishing on a real network. Studio's gate and cookie namespacing for preview ports are
  unbuilt.
- S8: subscription logins are built, and the Claude sign-in worked on the owner's machine
  (2026-10-17). A Claude session and chat on it and the ChatGPT login are still to be run, with
  the steps in [harnesses](harnesses.md#subscription-logins-built-pending-live-verification).
- Template builds: live qualification of the exec export path including network installs,
  cold-cache base pulls, a build on a release base, arm64 guests, oversized or backpressured
  captures ([template builds](template-builds.md#current-qualification-boundary)).
- No live run of suspend/resume (`spikes/suspend`) is recorded.
- Browser broker items pending a live run, including arm64
  ([browser](browser.md#verified-vs-pending-live)).
- S11 on macOS and Windows: upgrading msb under a running sandbox.
- S10: an exchange with a real Cursor API key, to measure how long its access tokens live,
  and a session through the gateway.
