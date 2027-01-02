# Sandboxes and runtime

A sandbox is a microsandbox microVM that persists across stop and start. Code:
`internal/runtime` (the only package that imports the microsandbox Go SDK, which needs CGO),
`internal/sandboxes` (lifecycle, catalog, agent channel), `internal/resources` (limits).

Every call to msb's catalog goes through one SDK context per process (`sdkContext` in
`internal/runtime/sdkcontext.go`), which opens msb's database once. msb's package-level calls,
`msb.GetSandbox` and the like, open it anew each time under msb's install lease, and msb refuses
other work with "microsandbox install operation in progress" while one is held. A test keeps
those calls out of the code. A refusal drops the context, so that the next call opens the
database again and msb takes back a lease that a dead process left. msb's image calls
(`msb.Image.Get`, `Inspect`) have no context to be made on and open it each time.

## Identity and generations

- A Studio sandbox has a stable ID. Its VM is named `ss-<id>-g<generation>`
  (`sandboxes.VMName`); every VM Studio owns starts with `ss-`.
- Rebase (and restore, once enabled) creates generation `n+1` and retires `n`. The UI keeps
  one identity.
- Catalog rows also hold template build VMs, teammates' browser VMs and the system VMs of
  subscription logins (`store/system.go`). Only ordinary sandboxes appear in the sandbox API
  (`Manager.Public`).
- On start, `Manager.Reconcile` re-attaches agent listeners and recovers interrupted imports,
  rebases and restores. Detached VMs kept running meanwhile.

## Storage and mounts

| Path | What |
|---|---|
| `/` | the template's layered root; persists across stop and start |
| `/workspace` | owned disk, included in checkpoints |
| `/home/agent` | owned disk, 4 GiB, included in checkpoints; the agent user's home |
| `/var/lib/docker` | owned disk, so Docker's overlay isn't nested on the root overlay |
| `/opt/studio` | read-only bind of `<data>/guest`; the agent is `/opt/studio/bin/studio-agent`, so updating Studio updates every guest |
| `/opt/mise` | template toolchains and mise config, on the root layer; they are not in the home. The agent's `mise use -g` installs there too. The guest agent sets `MISE_TRUSTED_CONFIG_PATHS=/workspace`, so a project's `mise.toml` doesn't prompt, and `MISE_PYTHON_COMPILE=0` |

Owned (not named) volumes, because disk snapshots capture owned volumes and skip named ones
(spike S5).

Login shells also get `STUDIO_SANDBOX_ID` and `STUDIO_SANDBOX_NAME`, sent with the
configuration push next to the secrets' placeholders. An agent learns the rest from the
`sandbox_info` tool on the `studio` MCP server, or `studio-agent info` in a shell: the sandbox
and its teammate, the listening ports with a `http://localhost:<port>/` link each (Studio's
chat turns it into a preview button), the security level that decides its connections and
what it means, and the rules that cover it (its own, its teammate's and the environment's,
without browser-only or expired rules, their configuration or notes; the first 50), and the
user's computer as it reaches it: `host.studio.internal` and the ports open on it
([network](network.md#this-machine)).

The home disk is seeded once, on the sandbox's first boot, from the skeleton the image keeps
at `/usr/share/sandbox-studio/home-skel` (the base image's home, or the template's home as
its last build step left it). Nothing seeds it again, so files you delete stay deleted. It
has 4 GiB unless the create request (`homeMiB`) or the template's spec (`home`) names another
size; the sandbox's record keeps it (`homeMiB`, absent without a home disk), and forks get
it. Browser VMs and template build VMs have no home disk.

While a tab is open, Studio asks each running sandbox's guest every minute how full its home,
workspace and Docker disks are (`KindDisk`, as the agent user sees them). A disk with less than a
tenth, up to 512 MiB, free is nearly full: the sandbox's `lowDisks` says so, Home names the
sandbox, and its page and its chats show a strip. Agents keep their sessions in the home,
and fail with errors of their own when it fills, so a failed request or agent start whose
sandbox has less than 64 MiB (or a fiftieth of the disk) free says which disk is full and
how to free it, and then the agent's error. A full Docker disk fails Docker's builds and
pulls, which say so themselves, and not the agent, so only its strip and Home warn about it;
the strip suggests `docker builder prune` and `docker image prune -a`, as the agent
instructions do. A guest older than v0.10.1 can't say.

The guest's answer also has the root disk (`/`, the image's layers under what the sandbox
wrote, such as apt's packages) and each disk's `used` bytes, counted as root does, so the
blocks ext4 keeps for root are neither used nor free. A nearly full one is one of the
`lowDisks` too, and the strip's advice is to [enlarge it](#disk-sizes); a failed request
doesn't name it, as what fills it fails with errors of its own. The root disk comes even when
the home is on it, as in a sandbox without a home disk, and is then told once, as the home. A
guest older than v0.34.0 leaves out the root disk and `used`, and Studio counts what isn't
free as used.

`GET /api/environments/{env}/sandboxes/{id}/disks` lists the workspace, home (with a home
disk), Docker and root disks, each with its mount, the size it was given (`sizeMiB`)
and, while the guest is connected and answers
within 3 s, `measured` with `used`, `free`, `total` and `low`. A sandbox that doesn't run
answers with the sizes alone. `outdated` says the root disk is missing because the guest's
hello names another version than Studio's (`internal/agentchan`'s usual check), so a restart
brings the rest. Each answer also updates `lowDisks`, so Details and the strip agree without
waiting for the minute. The Details tab's **Disks** card polls it every 10 seconds while the
sandbox runs and draws a bar per disk, used against its size, amber and "nearly full" while
`low` (`web/src/components/computer/disk-usage.tsx`).

A sandbox made from a template built before the home skeleton (exporter version 1) has no
home disk: its home stays on the root layer next to the toolchains that template keeps
there, and its forks stay that way. Rebuild the template to get a persistent home directory.
Rebasing such a sandbox onto a current template gives it a home disk and copies its home
over. Rebasing a sandbox that has a home disk onto a template without one is refused, and so
is a disk resize of a sandbox with no home disk, since the resize replaces the root layer.

### Disk layout

The microsandbox Studio uses since v0.23.0 (0.7.15) keeps a sandbox's disks in a protected layout. On Linux they move
when the sandbox next starts; until then a sandbox still running as the older msb started it
can't take checkpoints. On a Mac, microsandbox moves them only when told that nothing from
before the update still writes to them (`maintenance_required`). Until then it refuses to start
or copy the sandbox ("legacy storage requires explicit maintenance recovery").

Studio asks msb which sandboxes need that (`DiagnoseStorage`, trusted for 30 seconds), and their
`oldDiskLayout` says so. Start, rebase and fork are refused with `runtime.ErrMoveDisks` (409) before
they change anything. Without that check, a rebase would stop a running sandbox it then couldn't
start again. Home and Computers show a **Disk layout** notice with **Move disks…**, and so do the
stopped sandbox's screen and its chats. The rebase dialog says so too.

The move covers every VM Studio made whose disks are in the old layout, in every environment:
sandboxes, teammates' browsers, Studio's login and utility VMs, and template builds.
`GET /api/system/move-disks` lists them with their state. Studio's own VMs are named by
what they are for ("Iris's browser") and marked `own`. The notice and the dialog read that
list, asking again every 30 seconds while it isn't empty.

The dialog asks the person to confirm that no Studio or msb from before the update still runs
(`writersStopped`); without that, `POST /api/system/move-disks` refuses with 422. It also
refuses with 409, before it touches anything, while msb is already moving a VM's disks or a VM
of Studio's that no record has, such as one a failed fork or rebase left, still runs in the old
layout; that refusal names them with `msb remove --force <vm>…`. When msb itself refuses a move
because another VM seems to run ("cannot exclude a writer in sandbox '<vm>'"), the error names that
VM and the same command. Then Studio:

1. stops every one of those VMs that runs;
2. moves each one's disks with `RecoverStorage`, which keeps the originals beside them;
3. starts again the sandboxes that ran. Studio's own VMs stay stopped until Studio next needs
   them.

A VM that fails to stop or move is reported with the reason, and the rest still move. When msb finds more
than one version of a disk, the error says to run `msb self repair --sandbox <vm>` in a terminal,
which shows the versions. `studio doctor`'s `msb-storage` check names the same fix.

msb also refuses to move disks into a folder that another account could change ("is not
protected from other accounts"). That happened after an upgrade on Linux where
`~/.microsandbox` is a link and the older msb made its folders under umask 0002 (mode 775):
msb checks the path through the link as well, and the link doesn't keep others out of what is
below it. Studio takes group and other write off those folders as it starts when the home is a
link, and the `msb-storage` check names the folder with the `chmod` for it.

## Network

Fixed at creation (`runtime.Create`):

- egress: DNS to the sandbox's own resolver, TCP to public addresses only; everything else is
  denied (UDP and ICMP would bypass the gateway; QUIC falls back to TCP), and so is TCP to port 53
  of public addresses, which msb would send there past the gateway ([network](network.md#the-fence));
- TCP goes to the gateway as SOCKS5, user = sandbox ID, password from an env var;
- a vsock route from the host socket `<data>/run/<id>.sock` (a named pipe on Windows) to
  guest port 5000 for the [agent channel](guest-agent.md).

See [network](network.md) for what happens at the gateway.

## Boot and shutdown

- No init system. microsandbox's agentd stays PID 1, which lets msb freeze the guest for live
  checkpoints. With an init handoff (systemd) msb 0.7.7 refuses that.
- After each boot Studio runs `studio-agent boot` as root. It prepares the disks, seeds the
  home disk if it is new, and starts a supervisor for containerd, dockerd and the agent,
  restarting them with backoff. It is a no-op if systemd is PID 1 (older sandboxes) or a
  supervisor already runs.
- Before a stop Studio runs `studio-agent shutdown`, because msb gives the guest two seconds
  before it kills every process. Stop resumes a suspended VM first.
- msb then drains the VM: its guest agent unmounts the disks and powers off. In a VM that msb
  0.8.3 to 0.8.5 started, also one that runs on through the update to 0.8.7, that teardown can
  hang and never power off (msb 0.8.3 logs "teardown: deadline reached, skipping remaining
  mounts" in the VM's `kernel.log`, then nothing), and msb shows the VM `draining` and waits for
  it without end. So a stop that times out (30 s) doesn't fail at once: once the VM has drained
  for 40 s and msb's metrics show its disks quiet for 10 s, Studio kills it and logs `forced a VM
  off`. While the metrics haven't answered once it waits 50 s from the drain's start instead;
  once they have, a reading that fails never counts as quiet. A guest still writing gets 2 more
  minutes, and then the stop fails without a kill. A stop of a VM already `draining` does the
  same, counting from Studio's first stop request (`internal/runtime/drain.go`). Studio keeps
  that time in memory, so after a restart it counts from its first stop then, and forgets it
  once the VM is stopped, starts again or is made anew.
- msb 0.7.16 to 0.8.3 can't run a binary from a host mount ([#2121](https://github.com/superradcompany/microsandbox/issues/2121),
  fixed in 0.8.5): exec fails with EACCES, while scripts run. A computer that runs on through
  the update to 0.8.5 keeps its old msb until it restarts, so Studio still runs the agent from a shell script (`agentShell` in `internal/runtime/handle.go`). When
  `/opt/studio/bin/studio-agent` can't run, the script copies `/opt/studio/bin` to
  `/run/studio-bin` on the guest's root disk, replacing the last boot's copy, and binds it over
  `/opt/studio/bin` until the VM stops. The kernel's boot ID in `/run/studio-agent.boot` lets
  later calls in the same boot skip the check, which takes about 24 ms. VMs that the older msb started run the agent from the mount as before. In a VM
  running the copy, an update of Studio reaches hooks, the git helper and `studio` only when the
  VM restarts; the guest agent itself always kept its binary until then.

Runtime statuses: `absent`, `created`, `starting`, `running`, `draining`, `suspended`,
`stopped`, `crashed`. The API adds `creating` and `failed` for a create or fork (below).

A sandbox view's `startedAt` is when its VM last started: a create, fork, template create,
import, transfer, rebase, start or resume that Studio completed. It is kept in the catalog,
so Studio restarts don't change it, and it stays after a stop. Show uptime only while the
sandbox runs. Sandboxes started before this field existed have none until their next start.

## Creation progress

A create, a create from a template, a fork, a rebase and a disk resize return at once with the
sandbox in state `creating`. Its VM is pulled, started and booted in the background
(`Manager.bootSandbox`, `Manager.Fork`, `Manager.Rebase`, `Manager.ResizeDisks`). The sandbox
view's `progress` names the operation (`create`, `fork`, `rebase` or `disks`) and the step it
is on:

| Step | Meaning |
|---|---|
| `pull` | the image; the view carries layers and bytes while the pull reports them |
| `vm` | the VM starts |
| `prepare` | the sandbox stops, and starts again for the copy when anything is left to copy (rebase and disk resize), once its new VM runs |
| `copy` | the workspace and home copy (fork, and rebase for a disk it can't hand over), the tools a rebase keeps and Docker's data for a disk resize, then a rebase's [disk hand-over](rebase.md#disk-hand-over); the view carries the tree and its bytes |
| `boot` | `studio-agent boot` runs |
| `services` | the supervisor starts containerd, Docker and the agent |
| `agent` | the agent answers requests |
| `configure` | the guest acknowledges its CA and secret placeholders |

Every change publishes the `sandboxes` topic on `/api/events`, so open views refetch.

- A create or fork that fails keeps its record in state `failed`, with the step and the
  error. Its VM is removed. A failed sandbox can't be started; deleting it is the way out.
  A VM whose start just failed can still hold its sandbox for a moment (msb: "startup cleanup
  pending: runtime still owns sandbox"), so `Runtime.Remove` tries again for about 15 seconds
  while msb says the VM still runs or holds it, killing it before each new try, as
  `msb remove --force` does. A removal that still fails is logged with the VM's name, and
  deleting the sandbox tries again. Any VM msb keeps under Studio's names that no sandbox
  uses (its sandbox is gone, or it is an older generation) is listed by the `msb-leftovers`
  doctor check, with `msb remove --force <vm>…` as the fix: on macOS one msb still counts as
  running stops msb moving other disks ("cannot exclude a writer in sandbox …"), and Move
  disks names it too. Studio doesn't remove such VMs itself: after its data was reset or
  restored from an older copy, they may hold work no record knows of.
  The error of a create from a template never carries the private image or credential.
- A sandbox whose create, fork or rebase runs is busy: lifecycle actions, and forks and
  rebases of it, are refused until the operation ends.
- While a create or fork runs, Studio saves its progress under `sandbox.progress.<id>` in
  the settings. On start, `Reconcile` fails each create or fork that was still running, with
  the error "Studio stopped before this step finished", and removes its VM. So no sandbox
  stays `creating` after a restart.
- A rebase runs through the steps `pull`, `vm`, `prepare`, `copy` and, for a sandbox that
  was running, `boot`: its new VM is made while the sandbox stays as it was. The agent then connects and is configured as after any start. A
  failed rebase rolls back ([rebase](rebase.md#rebase)), so the sandbox keeps its status;
  only its `progress` stays, in state `failed` with the step and the error, until the next
  rebase, a delete, a restart of Studio, or `DELETE …/sandboxes/{id}/progress` (the
  Dismiss button). A rebase's progress isn't saved: its own rebase record recovers it. A
  disk resize is a rebase in all of this, with the operation `disks`.

## Resources

Defaults: 2 CPUs, 4 GiB memory, 20 GiB workspace, 20 GiB Docker disk, 4 GiB home disk. A
template's spec fixes the resources of sandboxes created from it, and a rebase builds the new
generation from the template, so it resets the CPUs and memory as well. A template that
names no home size keeps the sandbox's on a rebase. An export carries the sandbox's own
resources, which an import keeps even where they differ from its template's.

**Nested virtualization.** A sandbox created with `nestedVirt` boots with
`msb.WithNestedVirt(true)` and can run VMs of its own. msb fixes it when it makes the VM
(`Modify` can't change it), so the sandbox stores it (`sandboxes.nested_virt`, migration 073),
a fork and a disk resize keep it, and a rebase keeps it or changes it (`nestedVirt` on the
rebase, stored with the operation). Studio asks msb whether the host can
(`runtime.NestedVirt`, which runs `msb __launch-protocol` and reads its `nested_virt`: msb
asks the hypervisor) and refuses a create or rebase with it on a host without it, with 422 and
the reason; `GET /api/system/nested-virt` tells the web. It works on Linux and Windows on x86-64
with the hypervisor's nested virtualization on, and on M3 or later Macs with macOS 15; msb has
none on ARM64 Linux or Windows. An export doesn't carry it. The guest kernel makes `/dev/kvm`
0600 for root and no udev runs in the guest, so the agent's boot makes it 0666, as udev's
default rule does (`guest.openKVM`): the agent user, and a container given `--device
/dev/kvm`, start VMs without sudo.

**Boot-time room.** msb 0.7.8 resizes a running VM live, but only up to the CPU maximum and
the memory ceiling it booted with. So Studio boots every VM with room to grow
(`internal/runtime/capacity.go`):

- the memory ceiling is twice the memory, at most the host's memory, and never below the
  memory or a `max_memory` asked for;
- the CPU maximum is the CPUs plus as many again, at most 4 more and at most the host's
  cores: 1 CPU boots with room for 2, 2 for 4, 4 for 8 and 8 for 12.

The memory ceiling is free. The spare vCPUs are not: each one's thread keeps polling while the
vCPU is offline, which is why the CPU room is capped. Measured with [`spikes/live-resize`](https://github.com/lukaskoebe/sandbox-studio/tree/9080a56f/spikes/live-resize) on
2026-10-26 (msb 0.7.8, idle 1-CPU VMs, host CPU over 20 s):

| VM booted with | Host CPU idle |
| --- | --- |
| 1 CPU, 512 MiB | 0.8% of a core |
| 1 CPU, 512 MiB, ceiling 8 GiB | 0.8% |
| 1 CPU, max 4 CPUs | 4.2% |
| 1 CPU, max 16 CPUs | 17.8% |

The host RSS stayed the same with the larger ceiling, since the guest doesn't touch the memory
it doesn't use.

msb's `CPUPercent` metric counts that polling too, so an idle sandbox with spare vCPUs shows
a little CPU use.

`PUT /api/environments/{env}/sandboxes/{id}/resources` with `{"cpus", "memoryMiB"}` sets the
CPUs (1–64) and the memory size (at least 512 MiB). The Resources dialog in the computer's
menu calls it. Studio asks msb's `modify` for a dry run and applies each changed resource as
the plan says:

- **live**: a running sandbox's VM takes the change now, up or down, within its boot-time
  room. It takes about 3 seconds, and the guest keeps its boot ID: programs keep running.
- **nextStart**: the change is saved in the sandbox's config and used at its next start, and
  the running VM is left alone. Stopped and suspended sandboxes always get this, and so does a
  running sandbox's change past its boot-time room, which msb can't raise live. The next
  start boots with room for the new size.

The response's `applied` says how each resource changed: `live`, `nextStart` or `unchanged`.
Live changes are made one resource per call, and the rest in one call with msb's next-start
policy, so a resize alone never restarts a running VM. If a step fails, the steps before it
stay in effect, and the catalog records what took effect.

The catalog's `cpus` and `memory_mib` are what the VM starts with. While a change waits for
the next start of a running or suspended sandbox, `live_cpus` and `live_memory_mib` (migration
049; `liveCpus` and `liveMemoryMiB` in the API) say what the VM has now; 0 means it has the
former, and a start clears them. The computer's menu shows both, such as `2 CPU · 4 GiB ·
12 GiB after restart`, and the usage below is measured against what the VM has.

Two more fields:

- `"dryRun": true` answers the plan, what `applied` would be, without changing anything. The
  dialog asks for one a moment after a value changes and says per resource whether it applies
  now or needs a restart. A runtime without a dry run answers 501.
- `"restart": true` applies the change and then, if the running VM still waits for anything,
  stops and starts it, so all of it takes effect now. The dialog's **Save and restart** sends
  it, also with unchanged values to apply a change saved earlier. Running programs and
  terminal sessions end; the disks stay.

Verified on 2026-10-26 with msb 0.7.8 in a scratch `MSB_HOME`, on a VM booted with 1 CPU
(max 4) and 512 MiB (ceiling 1.5 GiB): 3 CPUs and 1 GiB, then 2 CPUs and 768 MiB, then
4 CPUs and 1.5 GiB applied live, each within about 3 seconds as the guest's `nproc` and
`MemTotal` showed, with the same boot ID; 6 CPUs and 2 GiB answered "requires restart" for
both and took effect at the next start. Under msb 0.7.7 every change to a running VM was
`nextStart`. The Studio side is also covered by fake-runtime, API and e2e tests (the e2e
runtime boots with room for twice its size).

### Disk sizes

The root disk grows in place. `PUT /api/environments/{env}/sandboxes/{id}/disks` with
`rootMiB` alone has msb enlarge it (`runtime.GrowRootDisk`): a running sandbox keeps running
and has the room at once, a stopped one at its next start, and nothing is copied or lost. msb
plans the change as unsupported for a suspended VM, so that is refused until the sandbox is
resumed, and msb never shrinks a root disk. Tried on 2026-12-22 with msb 0.8.7: 4 to 8 GiB in
0.2 s with the VM running, its files unchanged. Every VM starts with msb's own 4096 MiB; the
sandbox's `rootMiB` is set once it was enlarged, and each VM made from it later (a rebase, a
disk resize, a fork) is made with that size. A checkpoint from before is enlarged when it is
restored. An export doesn't carry the size, as it doesn't carry the root disk.

The workspace, Docker and home disks keep the size they were made with: msb 0.7.8 can grow a
VM's root disk but not its other volumes. `PUT /api/environments/{env}/sandboxes/{id}/disks`
with any of `workspaceMiB`, `dockerMiB` and `homeMiB` (each at least 1024) gives them new
sizes as a rebase onto the sandbox's own template does, and brings Docker's data along too:
see [disk resize](rebase.md#disk-resize). Only the resized disks are copied; the others are
handed over as they are. The **Disks** item in the computer's menu opens its
dialog, and so does the **Resize disks…** button on the strip that says a disk is nearly full.

### Live use

`GET /api/environments/{env}/sandboxes/{id}/usage` reports a running sandbox's CPU and memory
use from msb's metrics (`SandboxHandle.Metrics`, which msb samples every few seconds):

- `cpuPercent`: the share of all the sandbox's CPUs in use over the last sample window, 0 to
  100. msb reports vCPU time where 100 is one vCPU busy; Studio divides by the CPUs the VM has
  now (`liveCpus`, else `cpus`) and caps at 100.
- `memoryBytes`: the memory the guest uses, against `memoryTotalBytes`, the memory the VM has
  now (msb's limit when the catalog has none).

A sandbox that doesn't run answers 409, and a runtime without metrics 501. The computer's
menu polls it every 5 seconds while the sandbox runs. The e2e runtime reports half a
vCPU and 768 MiB for every running VM.

Verified vs. pending: the scaling and the API are covered by fake-runtime tests. On 2026-10-17
an idle sandbox with 3 CPUs and 2.5 GiB answered `cpuPercent` 0.1–0.4 and `memoryBytes` 173 MiB,
while the guest's `MemTotal − MemAvailable` was 137 MiB and the VM process's host RSS 314 MiB.
So `memoryBytes` follows the guest's own use, not the host's, but it is not exactly a
`/proc/meminfo` figure; what msb counts in it is still taken from its metrics crate.

### Host memory

Starting a computer, creating, forking or importing one counts what Studio's running VMs are
given, every kind of them (`Manager.RunningMemory`: running, starting, draining, suspended and
being created, each its `liveMemoryMiB` or else `memoryMiB`). When the new one takes that past
90% of the host's memory (`resources.MemoryShare`, `Manager.HostMemory` from
`doctor.HostMemory`), Studio starts it anyway, logs a warning, and the answer's
`memoryWarning` names the numbers; the web shows it as a toast (`warnMemory`). A computer rarely
uses all it is given, so this warns rather than refuses. The doctor's **Computers' memory**
check says the same of what runs now: in Studio from the manager, in `studio doctor` from the VM
processes msb runs (`msbdb.RunningVMs`). The e2e build's host has 1 TiB unless a test sets it
(`PUT /api/e2e/host-memory`).

A VM's process on the host keeps every page the guest ever touched until the guest's kernel
reports it free, and the kernel keeps the files it read cached while it has room. So a computer
that runs for days holds several times what its programs use: 3.0 GB for 0.55 GB, in one case.
When less than 20% of the host's memory is available, `Manager.WatchMemory` asks every running VM,
browsers and MCP brokers too, to give that cache back (`KindFreeMemory`). It looks every 15
seconds and asks each VM at most every 5 minutes. No program in the VM ends; files it reads again
come from the disk. The guest (`internal/guest/freememory.go`) writes 3 to
`/proc/sys/vm/drop_caches` and sets the kernel's `page_reporting_order` to 0 for a minute:
normally it reports free blocks of 2 MiB and up only, and a dropped cache leaves mostly smaller
ones. Measured on 2027-01-02 with a 1.5 GiB computer after it had read 900 MB of files, the
VM's anonymous memory on the host before and 6 s after:

| Blocks reported | Before | After |
|---|---|---|
| 2 MiB and up | 1575 MB | 1383 MB |
| 128 KiB and up | 1262 MB | 732 MB |
| every page | 1232 MB | 566 MB |

It goes on for about 20 s: with the guest's own code, 1269 MB were 278 MB after 18 s.

Only a Linux host does this: on others Studio doesn't read how much memory is available. A
computer started by an older Studio can't do it before its next start.

## Host disk

`internal/hostdisk` watches the fuller of the disks of the data directory and microsandbox's
home, every minute and on every look (`Watch.Check`, a `statfs`), and logs when its level
changes. Under 15 GB free (`WarnBelow`, as the docs ask to keep) Home and Computers show a
**Host disk** notice (`GET /api/system/host-disk`, `getHostDisk`, polled every 30 seconds).
Under 5 GB (`RefuseBelow`) Studio makes no new computers: a create, a create from a template, a
fork (a merge's scratch fork too), an import, a template's build and a disk resize that grows a
disk fail with 507 and a `LowDiskError` that says how much is free, where, and what to remove
(`Manager.RoomForNew`). Running computers keep going, and stopped ones still start: a computer
is how its files get out. What else writes a lot goes ahead with a warning in the log
(`Manager.LowDisk`, `Watch.Warn`): a rebase or resize that copies disks rather than handing them
over, a checkpoint's restore, and a teammate's browser, a login window's or an MCP server's VM.
`studio doctor`'s **Free disk space** check uses the same thresholds.

On macOS the free space `statfs` reports leaves out what the system can purge (caches, local
snapshots), which only Foundation's "available for important usage" adds back, and that takes
cgo. So there Studio only warns under 5 GB (`Watch.WarnOnly`, `hostdisk.Purgeable`, the state's
`refuses` false), and the notice and the doctor say the figure leaves purgeable space out.
The e2e build's disk has 100 GB free unless a test sets it (`PUT /api/e2e/host-disk`).

### Freeing space

microsandbox keeps every base image it ever pulled, over 1 GB each, and each Studio release
brings one. **Settings → General → Storage** and the **Host disk** notice remove the ones nothing
needs (`internal/imagecache`, `GET /api/system/images`, `POST /api/system/images/clean`), also
while computers run. An image stays when

- microsandbox refuses to remove it, as a VM, a stopped one too, or a checkpoint stands on it,
- new computers or browsers are made from it,
- a computer was made from it (`base_image`): repairing a lost VM makes it from that image again,
- a template was built on it: the template's own files hold only what it added, and the base's
  layers are in microsandbox's cache alone,
- it was built on this machine (`:dev`), as it can't be pulled again, or
- Studio didn't bring it: another program's images are its own.

Space a computer's disks once used stays with them: a disk file grows as the computer writes and
doesn't shrink when files in it are deleted. A copy into new disks, as a resize makes, gives it
back.

## Checkpoints

- A checkpoint is a disk snapshot of the root, workspace, Docker and home disks, of a running
  or a stopped sandbox. Since msb 0.8 a snapshot group takes checkpoints of the one VM that
  made its first, so a sandbox has a group per VM: `sbx-<id>.<VM>`, as `sbx-<id>.ss-<id>-g3`,
  and a new one at the next rebase or resize. A group bound to another VM of that name, as after
  msb's catalog was rebuilt, makes Studio use `sbx-<id>.<VM>.2`, then `.3`, up to `.8`. Studio
  finds a checkpoint by its name, its own ID, in any group of the sandbox. Checkpoints that msb
  0.7 took, in the one group `sbx-<id>` it had per sandbox, are still listed and can be deleted.
- A running guest is frozen while msb flushes its filesystems, so the capture is
  crash-consistent at the filesystem level, not at the application level.
- Sandboxes created with systemd as init must be stopped first
  (`ErrLiveCheckpointUnsupported`).
- Deleting a checkpoint moves the group head to a surviving member first, then removes it
  with force, so an older checkpoint can go before newer ones. That is safe: a snapshot's
  parent is lineage only, and each snapshot directory holds full copies of the disk layers.
  Checked on 2026-10-15 with msb 0.7.7: after force-removing the first two of three
  snapshots, the third restored with every file intact. The cost is disk space: each
  checkpoint takes about as much as the sandbox's used disks.
- A checkpoint can be renamed (`PUT .../checkpoints/{checkpoint}` with `{"name"}`). Its
  name is a catalog label; the disks are not touched.

### Scheduled checkpoints

A sandbox can take checkpoints on a schedule, off by default
(`GET`/`PUT .../checkpoint-schedule` with `{"everyHours"}`: 0, 1, 4, 12 or 24, or
`{"everyHours": 0, "afterTasks": true}` for one after every task). The table
`checkpoint_schedules` holds one row per sandbox with a schedule (`after_tasks` with
`every_hours` 0, or hours alone);
`Manager.RunCheckpointSchedules` checks them every minute, and setting a schedule wakes it
at once, so the first checkpoint is taken right away.

- A checkpoint is due when the schedule's newest one (`checkpoints.auto`) is `everyHours`
  old. A running sandbox gets one then. A stopped one gets one only if it started since the
  last, as its disks can't have changed otherwise; a suspended one waits.
- After every task, one is due when a chat turn that changed files ended since the newest:
  `chat.Service.OnTaskDone` calls `Manager.TaskDone` when the turn's undo snapshot found
  changes, or there was none to compare, and that wakes the schedule. Running or stopped,
  the sandbox gets it; a suspended one waits. A terminal turn has no snapshot and takes none.
  The time of the newest task is kept in memory, so a task that ended just before Studio
  stopped gets none.
- It is named `Auto YYYY-MM-DD HH:MM` in local time and records no history event, since it
  is deleted again.
- After each new one the schedule prunes its own: it keeps the newest 3 and the newest of each
  of the 7 days before today (local time), so at most 10. Checkpoints taken by hand are never
  pruned, and renaming a scheduled one makes it the user's (`auto` is cleared).
- A failed attempt is logged and saved as the schedule's `note`, shown in the UI; the
  schedule tries again after 15 minutes. `ErrBusy` (another operation on the sandbox) just
  waits for the next minute. A systemd sandbox, which can't be checkpointed while it runs,
  gets its note while running and its checkpoint once it stopped.
- Turning the schedule off keeps the checkpoints it took.

Verified on 2026-10-17 with msb 0.7.7, in a short run of a few minutes rather than a day: an
hourly schedule on a sandbox with 1 CPU and 1 GiB, with the scheduled checkpoints' times (and
once the sandbox's start time) moved back in the scratch catalog between ticks, so that each
minute tick, or a kick from setting the schedule again, found one due. Over 12 ticks the
schedule took 10 checkpoints of the running, then stopped, VM, each in under a second, and
pruned 5, none of them the group's head, so each went with force. It took the first at once
when turned on; took one on a plain minute tick; named a second one in the same minute
`Auto … (2)`; pruned the oldest of today beyond the newest 3, a 9-day-old one, and the older
of two from yesterday while keeping the newer; kept one from 2 days ago; took none while the
sandbox was suspended and one right after it resumed; took none of a stopped sandbox that had
not started since, and one after a start and stop. A checkpoint taken by hand and one renamed
during the run stayed. `studio checkpoints` and `GET .../checkpoints` listed the same 6
checkpoints as `msb snapshot ls` and the group's directory, and turning the schedule off kept
them. A day-long run on real time is still to be done.

**Restore is disabled.** With microsandbox 0.7.7 a restored VM gets msb's default network
(no resolver, no gateway proxy); restore options can't set either
([upstream #1736](https://github.com/superradcompany/microsandbox/issues/1736)).
`Runtime.CheckpointRestoreSupported` returns false, and the UI reads it from the sandbox
view. The restore path is implemented and tested with fakes: it needs a stopped sandbox,
restores a stopped replacement VM as a new generation, adopts it in the catalog, then
removes the old VM; a durable record lets startup finish or discard an interrupted restore.
As a guard, Studio refuses a candidate whose stored network config differs from Create's.

On 2026-10-22 the gate is still closed, and no microsandbox release can open it.
[Upstream #1736](https://github.com/superradcompany/microsandbox/issues/1736) was filed on
2026-10-02 and is still open, with no pull request linked to it. On 2026-10-02 a maintainer
said they were leaning towards exposing the flags on `msb restore` rather than on
`msb run --from-sandbox`, and that a fix was in progress. Neither released version carries it:
msb 0.7.7 and 0.7.8 (2026-10-09, Studio's since v0.6) have the same restore surface. The SDK's restore takes
a network policy with rules and default egress and ingress only, and the Rust `RestoreBuilder`
has no setter for a proxy or a DNS resolver.

On 2026-10-28 it was still open. Its last comment (2026-10-14) points at a maintainer's
branch, `toks/snapshot-guest-config`, that "still needs a few more changes"; it is 51 commits
behind main. msb 0.7.9, 0.7.10 and 0.7.11 (2026-10-22 to 2026-10-24) changed nothing here:
0.7.11's `RestoreConfig` still rejects DNS and proxy settings in its network policy, and takes
vsock routes as 0.7.8's already did. The open pull requests near it don't close the gap
either: #1888 (keep a sandbox's safe configuration in its snapshots) is a draft, and #1951
and #1954 add DNS rebind protection and strict hostname mode to restore, not a proxy or
resolver. So 0.7.11 alone doesn't unblock restore or copy-on-write forks.

Upstream closed #1736 on 2026-12-02 without a resolver for restore, so the gate stays closed on
the 0.8.7 Studio uses. Until then the CLI hides
`studio restore` from its help, and the UI says restoring comes in a later release.

msb 0.8.3 (2026-11-26) restores with a proxy (`WithRestoreProxy`) but still refuses DNS
settings in a restore's network policy, so restore stays off.

msb 0.8.4 and 0.8.5 (2026-12-11) don't change that: 0.8.5 lets a restore set the DNS rebind
protection, not a resolver, and upstream asked for a new issue about custom nameservers on restore.
Nor do 0.8.6 and 0.8.7 (2026-12-19): the issue is #2402, and #2431 proposes the change.

When a release adds restore options for the proxy and resolver,
the bump updates the `sdk/go` module in `go.mod` and `go.sum` and the msb runtime that
`runtime.Ensure` installs. Then `CheckpointRestoreSupported` can return true and
`RestoreCheckpoint` must pass Studio's egress to the restore. `checkEgress` and its tests stay
as the guard.

## Lineage

Each sandbox keeps its history in `sandbox_events` (`store.SandboxEvent`): one row per
successful step, in order. The kinds are `create` (also an import), `fork`, `rebase`,
`disks` (a disk resize), `restore`, `checkpoint`, `merge` and `delete`. A failed operation writes nothing. Code:
`internal/sandboxes/lineage.go` and `internal/store/lineage.go`.

- A fork refers to its source by ID, generation and time (`forked_from_*` on the sandbox,
  with no foreign key). The fork records a `fork` event on each side: the child's history
  starts with it, and the source's shows the child it branched off to. Both are recorded once
  the copy has booted.
- A rebase, disk resize or restore records its event in the same transaction as the generation switch
  (`CommitRebase`, `CommitRestore`), so it is recorded once, even when cleanup or recovery
  runs later.
- An accepted merge records a `merge` event on the source, with the fork as the other
  sandbox, in the same transaction that closes the merge.
- A delete records a tombstone: the event keeps the sandbox's name, template and fork
  source. A deleted sandbox's history stays, and its forks stay under it in the family tree.
  A sandbox whose create failed leaves no tombstone.
- Deleting a checkpoint records nothing. A checkpoint's history is its `checkpoint` event.
- Migration 023 backfills a `create` event for each existing sandbox (its template is known
  only at generation 1) and a `checkpoint` event for each ready checkpoint. Forks made
  before it have no source reference.

The API: `GET /api/environments/{env}/sandboxes/{id}/lineage` gives the events, the parent,
the children (live or tombstoned), the checkpoints with `restoreAllowed` (the runtime's
restore gate, see above, and the checkpoint being ready), and `checkpointRestoreSupported`.
`GET /api/environments/{env}/lineage` gives the family tree: sandboxes grouped by template,
each fork under its source. A node's `status` is `running`, `waiting` (still starting, or a
create or fork that runs), `failed`, `deleted`, or another runtime status.

The web sandbox page draws the history as a timeline, and Home shows the family tree once a sandbox was forked.

## Suspend and resume

An in-place pause (msb pause/resume): vCPUs stop, memory stays with the VM process, and
resume continues every process, TUIs and tmux included. It frees no memory and doesn't
survive a host reboot. The agent session is dropped on suspend and reconnects on resume.
Fork, rebase and checkpoints refuse a suspended sandbox; Stop and Delete resume it first.
A resize of a suspended sandbox is saved for its next start (see [resources](#resources)).

Verified on 2026-10-17 with msb 0.7.7 and base images v0.3.2 and v0.3.4: `studio suspend`
took 0.2 s and left the VM `paused` in `msb list`, with its process still resident. A tmux
session writing a counter and the time every second stopped while suspended and went on after
`studio resume` (0.4 s) with the same process and no restart: the log showed a gap the length
of the suspension and then one line a second again. The guest's clock matched the host's
right after resume, and the agent had reconnected by the time resume answered (the files API
worked at once). While suspended, a checkpoint and a fork answered 409, and a resize
`nextStart`. `studio stop` of a suspended sandbox stopped it in 2.6 s, and `studio rm` of one
deleted it with its VM and checkpoints. Resume resets the uptime shown, as a start does.
Rebase of a suspended sandbox was not tried.

Suspend to disk (a full memory snapshot, then the VM's process freed) is not built. A memory
snapshot resumes only through restore, and restore can't set the sandbox's gateway proxy or DNS
resolver (see [checkpoints](#checkpoints)). Studio never restores a VM without them, so the
feature waits for #1736. The restore would also need the source's vsock route, which
[spikes](spikes.md#s5--volumes-snapshots-and-forks) records as a device-layout requirement.
Studio therefore keeps suspend in place.

## Fork, rebase, export and import

- [Fork and rebase](rebase.md): the workspace is copied as a zstd tar over msb exec between
  two VMs, and the home at the same time where there is a home disk. A rebase hands each disk
  that keeps its size over to the new VM instead ([disk hand-over](rebase.md#disk-hand-over)). A fork can also copy Docker's
  data, from a stopped source, and a fork or rebase the tools from `mise use -g` in `/opt/mise`
  ([keeping tools](rebase.md#keeping-tools)). The rest of the root disk isn't copied: apt packages
  and `/etc` changes. A base is a sandbox whose forks take defaults for these ([fork](rebase.md#fork)).
- [Export and import](export-import.md): a `.studio-sandbox` file (manifest, home tar and
  workspace tar), recreated through a template build and the same copies.

## Merge a fork back

**Merge into <source>** in a fork's options menu brings what changed in the fork back into the
sandbox it was forked from. Studio does the merge in a scratch sandbox, a fresh fork of the
source named `<source>-merge-<n>`, and changes the source only on **Accept**. The rules for
what is merged and how are in [the design](design/fork-merge.md). Code: `internal/forkmerge`
(run in the guest by `studio-agent merge-*`, as the agent user), `internal/sandboxes/merge.go`
and `internal/store/merges.go`.

- Right after a fork boots, Studio records its base (`studio-agent merge-base`): what the
  fork, and so the source, held at fork time. A fork made before v0.6 has none, so its merge
  can't tell an addition from a deletion: nothing counts as deleted and every file the two
  sides hold differently is a conflict.
- The fork must be running, and only one merge into a sandbox can be open. A merge is
  `preparing` while Studio creates the scratch sandbox and merges into it, then `ready` or
  `conflicts`, or `failed` with its error.
- Conflicts are resolved in the scratch sandbox, by hand or by its teammate, which can also run
  the tests. A text file is resolved once it has no conflict markers; any other conflict once
  its artifact under `/workspace/.studio-merge` is deleted. **Check again** recounts them.
- **Accept** copies everything that changed in the scratch sandbox since it was made into the
  source. It takes no checkpoint first ([decisions](decisions.md)): one can't be restored while
  restore is off, and it costs about as much disk as the sandbox uses. If the
  source changed one of those paths in the meantime, nothing is copied, the merge stays open
  and the answer names the paths. A disk without room for the copy refuses it before anything
  changes. A copy that stops partway leaves the merge open, and Accept again finishes it: what
  it already copied counts as unchanged. Otherwise Studio records a `merge` event and deletes
  the scratch sandbox. The source must be running.
- **Abort** deletes the scratch sandbox; the source was never changed. It goes on if the client
  disconnects, as a merge it marked aborted can't be aborted again. Deleting the source,
  the fork or the scratch sandbox aborts an open merge; the scratch sandbox of one whose source
  or fork went stays, for what was done in it. A merge still preparing when Studio stopped
  fails on the next start, and the merge page offers to delete its scratch sandbox.

The API: `POST /api/environments/{env}/sandboxes/{id}/merge` starts merging fork `{id}` and
answers 202 with the merge; `GET .../sandboxes/{id}/merges` lists the merges a sandbox takes
part in; `GET /api/environments/{env}/merges/{merge}` gives one with its report, and `POST
.../merges/{merge}/check`, `/accept` and `/abort` act on it. A conflict with the merge's state
answers 409. The web shows a merge at `/e/{env}/merges/{merge}`, and a banner on each sandbox
an open merge involves.

## Opening pages from a terminal

A computer has no browser of the user's. Programs open pages with `xdg-open` or a kin of it
(`agentproto.MCPOpenCommands`), which are links to the guest agent in `/usr/local/bin` unless the
computer has its own in `/usr/bin` (`guest.linkBrowserStandIns`, at each start):

- **In a web terminal** the guest writes a terminal sequence with the address to each client of
  the tmux session (`agentcall.RunOpenURL`, `agentproto.OpenURLOSC`). The terminal then asks
  **Open example.com/…?**, and only the user's click opens the page in their browser: a page that
  opened by itself would carry whatever its address holds past the network rules. A `localhost`
  address opens the computer's port, as a click on such a link does.
- **With nobody at the terminal**, and for agents in a chat, the command fails and says so, so a
  program such as Claude Code prints the link instead. Agents are pointed to `browser_show`.
- Other terminals (SSH, `studio tui`) ignore the sequence.

MCP servers' VMs ask on a card instead (docs/mcp.md#signing-in-to-a-local-server).

## SSH access

Any SSH client reaches a sandbox as `<name>.studio`: `ssh`, `scp`, `sftp`, VS Code
Remote-SSH, Cursor, Zed and JetBrains Gateway. It is off until the user turns on **SSH access**
in Settings → General or runs `studio ssh enable` (`internal/sshconfig`, `cmd/studio/ssh.go`).

**The files.** Studio keeps an OpenSSH config in `<data>/ssh/config` and rewrites it whenever a
sandbox event changes the list of sandboxes (`sshconfig.Service.Follow`, 500 ms after the
last event; unchanged contents aren't written). It names a host per public sandbox, and a
wildcard block for all of them:

```
Host my-app.studio
    HostName k2x9….studio

Host *.studio
    User agent
    ProxyCommand "/path/to/studio" -addr 127.0.0.1:7878 ssh-proxy -data "<data>" %h
    IdentityFile "<data>/ssh/id_ed25519"
    IdentitiesOnly yes
    UserKnownHostsFile "<data>/ssh/known_hosts"
    StrictHostKeyChecking yes
```

The explicit hosts are what editors list; the wildcard reaches any `<name or ID>.studio`, so a
sandbox created a moment ago works before the file is rewritten. A name that sandboxes of
several environments share gets `-<id>` added in every one of them. The ProxyCommand names the
data directory, and `-msb-home` when Studio runs with `MSB_HOME`, because ssh runs it without
Studio's environment.

The same directory holds Studio's own ed25519 client key (`id_ed25519`, authorized in
`authorized_keys`) and host key (`host_ed25519`, the one key `known_hosts` lists for
`*.studio`), created on first start with 0600 files in a 0700 directory. No key of the user's is
used or touched. msb keeps a host key per VM (`sandboxes/<vm>/ssh/host_ed25519` in its home),
which would change on every rebase; Studio's stays.

**The Include.** Enabling adds two lines at the top of `~/.ssh/config`, a comment and
`Include "<data>/ssh/config"`: at the top, because an Include after a `Host` line only applies to
that host. It creates `~/.ssh` (0700) and the file (0600) when there are none, keeps an
existing file's mode, writes a symlinked file where the link points, and replaces the file
through a rename. Disabling removes the two lines and the blank line after them. When the file
can't be written, as with a read-only one from home-manager, the API answers 422 and the CLI
fails, both naming the line to add by hand (`sshconfig.WriteError`). The e2e build points the
user config at `<data>/e2e-home/.ssh/config`, so tests never touch the real one.

**The proxy.** `studio ssh-proxy <host>` signs in to the running Studio with the control
credential (as `studio tui` does), finds the sandbox by ID, by name, or by `name-<id>`, starts
a stopped one or resumes a suspended one, and waits up to 3 minutes for it to run. It writes
what it does to stderr ("Studio: starting my-app…"), signs out, and serves the connection over
its stdin and stdout with the SDK (`runtime.ServeSSH`: `PrepareServer` with Studio's host key and
authorized keys, SFTP on, no inactivity timeout, then `ServeConnection`). It detaches from the
VM afterwards and never stops it. The session's user is the one the client logs in as: `agent`
by the config, `root` with `ssh root@…`. A Studio that isn't running fails the connection with
"Studio is not running at …".

**The shell.** msb's SSH server runs the VM's configured shell, `/bin/sh` by default, which reads
no profile and starts in `/`. So `runtime.create` sets `/opt/studio/bin/login-shell`, which
`agentbin.Install` writes next to the agent:

- A command (`ssh host cmd`, and how an editor starts its backend) runs through `bash -l` in the
  home, so it has the CA variables (`SSL_CERT_FILE`, `NODE_EXTRA_CA_CERTS` and the others), the
  secret placeholders and mise (see
  [guest agent](guest-agent.md#ca-trust-and-placeholders-in-the-guest)). It's always bash, as for
  an agent's session, so someone's zsh setup can't get in the way of an editor.
- An interactive session starts the terminal shell, which the guest records in
  `/etc/sandbox-studio/terminal-shell` when it's configured, at `/workspace`.

msb reads the shell from the VM's config, so a sandbox created before this keeps `/bin/sh` until a
rebase or a disk resize, and there `bash -l` gives the same environment by hand:
`ssh -t my-app.studio bash -l`. A JVM doesn't read `SSL_CERT_FILE`, so a JDK needs a rule for a
host Studio intercepts or the CA in its own store, whichever shell started it
([network](network.md)).

**Limits.** These are msb's SSH server's (msb 0.7.8):

- The SFTP subsystem closes its channel without an exit status, so OpenSSH's `scp` (which uses
  SFTP) copies the files and then exits 1. `sftp` doesn't mind. `scp -O` needs `scp` in the
  guest, which the base image doesn't have. The base image has `rsync` from the next base
  release, for `rsync -e ssh`.

SSH sessions run inside the sandbox's VM, so the network policy applies to them as it does to
terminals: egress is fixed when the VM is created, and only what it allows gets out (see
[network](network.md)). An editor that installs a server in the guest, such as VS Code's, downloads it
through the gateway and may need an approval.

Verified on 2026-10-28 with msb 0.7.8, through a scratch Studio with its own data directory
and `MSB_HOME`, on a minimal Debian image with an `agent` user:

- `ssh my-app.studio` through the generated config and `studio ssh-proxy`, as `agent`, with the
  strict host key check against Studio's `known_hosts`;
- a connection to a stopped sandbox, which started it, and to a suspended one by its ID, which
  resumed it;
- `sftp` and `scp` uploads (scp exiting 1 as described);
- through `msb ssh serve --stdio` on an alpine VM: exit codes, stdin, a PTY (`ssh -tt`), `-L`
  and `-D` forwards;
- through `runtime.ServeSSH` with Studio's keys on the alpine VM: a key not in Studio's
  `authorized_keys` refused with "Permission denied (publickey…)", and the VM still running
  after the session.

`ssh -G` reading the generated config is a unit test (`TestOpenSSHReadsTheConfig`). The
Remote-SSH, Zed and JetBrains clients themselves were not tried.

The login shell was verified on 2026-11-06 with msb 0.7.8 on the v0.16.0 base image, which is older
than the wrapper since `/opt/studio` comes from the host. A command ran in `/home/agent` with
`SHELL=/bin/bash`, the CA variables and mise on its `PATH`, and its exit status came back. An
interactive session opened at `/workspace` with the same variables, in bash and, after the terminal
setting changed on the running VM, in zsh. A command runs through a login shell, which sshd wouldn't
do, so a profile that prints to stdout corrupts what `rsync` or a similar client reads. `sftp` still
connects, at `/`: msb's SFTP server doesn't go through the shell, so a client should use absolute
paths.

## Base image

`images/base`: Debian trixie with Docker CE (containerd, buildx, compose), git, tmux, bash
completion (git's too, in the login shells tmux starts), zsh, Node, build tools and Python, plus pinned mise, OpenCode, Claude Code, Codex and their ACP
adapters (versions in the Dockerfile and [harnesses](harnesses.md#versions)). User `agent`
(uid 1000, sudo, docker). It creates `/opt/mise` for template toolchains and keeps the
agent's home as the skeleton that home disks are seeded from. No init system. Releases
publish it to `ghcr.io/lukaskoebe/sandbox-studio-base` and pin it by digest
(`version.BaseImage`); dev builds use `sandbox-studio-base:dev` from `make image`. Templates
build on top of it: [template builds](template-builds.md).

A release pins the digest of the image's multi-platform index. msb takes such a pin since 0.8.4 and
keeps the platform's manifest digest as the image's identity.

Studio passes no credentials for its own public images, and microsandbox then uses the first
login it finds: its own, then Docker's config and credential helpers, with no anonymous
fallback. A pull it refuses ("Not authorized" for a manifest) is checked again without
credentials; if that works, the error is `runtime.StaleLoginError`, which names the registry and
says to `docker logout` it. `studio doctor` warns about a saved Docker login for the base image's
registry while the image isn't cached, reading only the hosts of Docker's config, never the
credentials. Pulling anonymously by default needs an anonymous option in microsandbox's Go
binding, which it doesn't have yet.

### Which base a sandbox runs

Each sandbox records the base image its VM was made from (`base_image`, an OCI reference)
and the Studio release that brought it (`base_version`, from `version.Version`): a new
sandbox, fork or import takes the default image and this release; a template sandbox, and a
rebase onto a template, take the template's `base_ref` with no release. Sandboxes from
before Studio recorded it learn their image at startup from msb's catalog
(`Runtime.ImageOf`), with the release unknown. A release pins the image by digest, so the
release is kept beside it instead of read from the tag.

A sandbox or template whose base differs from the default image, Docker Hub prefixes aside,
is `baseOutdated`. The computer's menu then has a dot on its trigger and a block with the
release it came from and a Rebase button; Home lists such sandboxes until the notice is
dismissed for this release, with **Rebase all…** ([rebase](rebase.md#rebase)). A template sandbox goes up to date by a rebase onto the current
base, which drops the template's tools, or onto its template rebuilt on it: a template
that is behind has **Rebuild on the current base** in Settings → Templates
(`POST /api/environments/{env}/templates/{id}/rebuild`), which builds its spec again as the
stack's next version. A sandbox created before network rules existed still needs to be
created again: a rebase keeps its missing network.

### Terminal shell

Terminals start bash unless **Settings → General → Terminal shell** says zsh. Studio sends
the choice in the guest's configuration (`agentproto.Config.Shell`) to every connected
sandbox; the guest sets tmux's `default-shell` each time a terminal attaches
(`internal/guest/shell.go`), since an agent session may have started the tmux server with
bash, so the setting also replaces a `default-shell` in `~/.tmux.conf`. Terminals that are
open keep their shell. Agents' sessions run their command directly, in `bash -lc`, either
way, and a guest without `/usr/bin/zsh`, such as a sandbox on an image from before v0.9,
starts bash.

zsh's login shell reads `/etc/profile` through `emulate sh` (a line the image appends to
`/etc/zsh/zprofile`), so it gets the CA variables, the secrets and mise's shims as bash
does; `/etc/zsh/studio.zsh`, sourced at the end of `/etc/zsh/zshrc`, sets up history,
completion, a prompt like bash's and `mise activate zsh`. Before starting zsh the guest
writes a short `~/.zshrc` into a home without zsh startup files, so zsh's first-run wizard
doesn't ask.

