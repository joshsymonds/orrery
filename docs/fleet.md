# Fleet v1 contracts

**Dormant.** A declaration describes work. It cannot place it, grant it, install tools, authorize a transfer, launch a
machine or change how a release runs. Warden decides admission. Even a fully satisfied offline check is not a grant.
The contracts below specify what readers and adapters must preserve. They add no dispatcher, executor, RPC, service,
settings file or project configuration.

## Offline validation

Run from the requesting worktree. The first form always inspects a regular file **as a draft**, even inside Git.
It needs neither installation nor a daemon. The pinned forms use full immutable commit IDs and the controller's
absolute common Git directory, not HEAD. Their final path identifies the repository; the file need not exist in
that checkout. For example, with shell variables holding independently recorded pins:

```sh
orrery fleet validate --explain .orrery/fleet.toml
orrery fleet validate --explain --code "$code" --common-dir "$common" .orrery/fleet.toml
orrery fleet validate --explain --code "$old_code" --common-dir "$common" \
  --installed "$installation" --profile weave --expect-sha256 "$manifest_digest" .orrery/fleet.toml
```

`--installed` requires the exact direct local ref described below. `--profile` requires a named profile in a pinned
source; all profiles are checked. `--expect-sha256` compares the raw declaration digest in either mode. Compare the
printed code, declaration and lock pins as well: even a change with identical commands can change the inputs. No
checkout edits are inferred. A missing required source, changed pin, ambiguous selection, unsupported field or
failed countercheck exits nonzero without trying another source or executing locally.

`--origin HOST` optionally checks configured reach in either mode. This is a topology question, **not** proof of
identity. With classes available each route must name a class; origin-only routes need a reachable fixed member.
The CLI reads existing private files and a read-only store snapshot where available. No class inventory, authenticated
observations, capability catalog, private output policy or price data is invented from the declaration. Missing facts
remain unavailable. Unknown capability fields are errors; symbolic matches require an independent catalog before
use. The offline controls use only synthetic facts and are checked by the same constraints as real candidates.
Each negative must match its own cause and field. Device checks enumerate identities; the offline simulator refuses
more than 1024 synthetic devices rather than allocating an untrusted integer count or silently weakening a minimum.

The explanation preserves argv order and boundaries (for example `make test` versus `make check --strict`). Only
public syntax and a small vocabulary print literally. Other tokens, including paths and symbolic names, appear as
short SHA-256 fingerprints to compare against the source, not as executable commands. Never put secrets in the
file. No private endpoints or provider commands are printed. A zero exit means valid **before activation**, not an
admission, reservation, live eligibility, permission to spend or support for execution. An old reader without the
required feature cannot carry out this work. Only a later cutover can change active routing or execution.

## Declaration grammar

The only document is `.orrery/fleet.toml`. This invented project has a single profile:

```toml
version = 1

[profiles.paper-test]
argv = ["paper", "test", "--strict"]
tree = "."
base = "commit"
edits = []
locality = "portable"
routes = [{class = "studio", name = "build"}]

[profiles.paper-test.toolchain]
lock = "paper.lock"
entry = "paper-env"
cache = "attempt"

[profiles.paper-test.inputs]
portable = ["fixtures/public"]
site_bound = []

[profiles.paper-test.outputs]
paths = ["out/report.txt"]
max_bytes = 65536
return = "return"
dump = "deny"

[profiles.paper-test.capabilities]
platform = "linux-amd64"
tools = ["paper-4"]

[profiles.paper-test.exclusive]
host = false
device = false
resources = []

[profiles.paper-test.minimum]
cpu_cores = 0.5
ram_bytes = 1073741824

[profiles.paper-test.estimate]
cpu_cores = 1.25
gpu_count = 0
```

Keys and enum spellings are exact and case-sensitive. Reject unknown or duplicate keys at every level, wrong TOML
types and versions other than integer `1`. The only root keys are `version` and `profiles`, both required. There must
be at least one named profile. Use nonempty symbolic names, not endpoints, host names, account names, credentials,
commands or paths for identifiers. Profiles have no inheritance, ordering preference or wildcard match.

The example shows all required keys except that `minimum` and `estimate` and all their fields are optional. The
additional optional keys are described below. Arrays are ordered strings unless specified otherwise; path, resource,
capability and route lists must not repeat an entry.

- `argv` is a nonempty literal argument vector with a nonempty executable. No NUL, interpolation, shell splitting,
  implicit wrapper or appended arguments. Match the complete vector. Use distinct profiles for normal and strict
  invocations. Refuse ambiguous matches; selecting a name must not relax the command match.
- `tree` is the input directory in the requesting code revision. Only here may `.` mean the root. `base = "commit"`
  means that immutable tree with empty `edits`. `base = "edited"` requires a nonempty allowlist of paths for the
  explicit delta supplied with the request. Bind that delta to the base and resulting content digest. Do not infer a
  delta from the ambient checkout. Neither the declaration nor the toolchain lock is editable.
- `toolchain.lock` names a regular file in the code tree. Optional `lock_sha256` is the exact expected digest (64
  lowercase hexadecimal characters); always pin the observed digest. Reject conflicting locks for the same entry or
  inconsistent digests for the same lock. `entry` names the locked tool environment. `cache` is `attempt` (private
  per try) or `project` (isolated by project, lock, tool and trust boundary). No shared global writable cache.
- `inputs.portable` and `inputs.site_bound` name additional data paths. A site-bound input never moves, including
  via the tree, edits, cache, reports or dumps. It requires `locality = "origin"` and no returns off site. `portable`
  locality permits consideration of other authorized machines; it does not give transfer authority.
- `outputs.paths` allowlists regular artifacts. `max_bytes` is the nonnegative integer total size ceiling in bytes,
  including dumps. Zero is not unlimited. `return` and `dump` each take `deny` (no collection), `local` (stay at the
  producing site) or `return` (eligible for return to the authorized requester). Dumps must satisfy **both** rules;
  `dump` cannot widen `return`. No implicit return of unlisted files or raw diagnostic material.
- All paths below `tree` are relative to that tree. Use canonical slash-separated paths, never absolute paths, `..`,
  empty segments, patterns, Git metadata, links, special files or redirects. Reject overlapping input classifications,
  edit, lock and output paths, including ancestor aliases. Enforce containment and private restrictions both when
  preparing inputs and when accepting results. A broad tree is not permission to include private material. Even a
  different profile must not export a tree covering a site-bound path or make a protected lock writable.
- `routes` is a nonempty array of alternative `{class, name}` tables. Both values are abstract identifiers. Neither
  creates a class, route, pool, launcher or network permission. `exclusive.host` and `exclusive.device` are booleans
  requesting the entire eligible host or the selected devices respectively. `exclusive.resources` lists other named
  resources that must not be leased to another holder. A device scope requires an eligible device.
- `capabilities.platform` and each member of `tools` are required matches, not suggestions. Optional `gpu`, `icd`
  and `fork` are exact symbolic requirements on the **same** device, e.g. `"violet"`, `"ink-icd"`, `"ink-r7"`.
  Optional `heap` takes `dedicated`, `shared` or `either` (no dedication requirement). Device properties imply a
  device requirement; a count of zero cannot waive one. Reject unknown capabilities; never run a tool to discover it.
- `minimum` sets hard usable totals. `estimate` describes expected demand only. Both take independent `cpu_cores`
  (finite nonnegative number of cores, fractions allowed), `ram_bytes`, `gpu_count` and `vram_bytes` (nonnegative
  signed 64-bit integers). Do not coerce units, round a GPU fraction or fill missing fields. In the example estimated
  GPU count is explicitly zero; estimated RAM and VRAM are unknown. Neither an estimate nor a free reading changes
  eligibility.

## Selection, pins and binding

`internal/fleet` defines `Parser`, `Resolver` and `Binder`. An `Inspection` of untrusted draft bytes is separate from
trusted resolution. Read the regular declaration blob at the requesting project's pinned commit or at the explicitly
installed local `refs/orrery/fleet/warden-fleet` commit in **that repository's** controller-side common Git directory.
Linked worktrees share the common directory. The installed commit supplies only fleet data, never code, a lock,
release instructions or a runner. The code base can predate the declaration. Do not follow replacement objects,
redirects or lookalike refs, fetch missing objects or run project code. Ambiguity, a moved required ref, missing
required profile or unavailable pins are errors, not an invitation to try another source.

`Selection` binds the repository, common directory, code commit, edits, installation and required source/profile.
`Binding` adds trusted occurrence keys, arrival, argv, origin and versioned runner, capability and private policy
identities. `FleetPins` keeps code commit/tree and input SHA-256, declaration commit/tree/blob and content SHA-256,
source/ref, format version, profile, lock path/digest, tool entry and each component's version and SHA-256. Compare
all pins by resolving again, not just comparing ref names. Reject a changed binding. Only truly unconfigured work
can become `LEGACY_ORIGIN_ONLY`: an explicit request with the actual command, code and component provenance,
`origin_only` set, no invented declaration and no permission for local fallback. A refusal returns no request.

### Example: a local installation for old Loom revisions

Loom already runs `tools/loom test --label 'blue paper'` in `pkg`. Its controller can inspect this synthetic draft with
`TOMLParser.Parse` before installing anything. Parsing yields data, **not** a trusted revision, runner or request.
The label is one literal argument. The local raw samples and reports must stay at the origin.

```toml
version = 1
[profiles.weave]
argv = ["tools/loom", "test", "--label", "blue paper"]
tree = "pkg"
base = "edited"
edits = ["test/pattern"]
locality = "origin"
routes = [{class="lab", name="build"}, {class="studio", name="test"}]
toolchain = {lock="loom.lock", entry="loom-4", cache="attempt"}
inputs = {portable=["samples"], site_bound=["local/raw"]}
outputs = {paths=["out/log"], max_bytes=4096, return="local", dump="deny"}
capabilities = {platform="linux-amd64", tools=["loom"], gpu="violet", icd="ink-icd", fork="ink-r7", heap="shared"}
exclusive = {host=false, device=true, resources=["press"]}
minimum = {cpu_cores=0.5, ram_bytes=0, gpu_count=1, vram_bytes=512}
estimate = {cpu_cores=3, gpu_count=0}
```

`LocalResolver` uses this precedence, without searching or merging:

1. Start with the requesting worktree root, its controller-side common directory and the full code commit ID. Check the
   roots against Git, including the backlink for a linked worktree. Read objects only, ignoring dirty files and HEAD.
2. With no installation pin, only the code commit's declaration counts. A ref existing on disk is not an installation.
   With an explicit installation pin, the exact local ref must directly name that commit and **only** it may supply the
   declaration. If the code commit also contains a declaration the selection is ambiguous; do not pick a winner.
3. Check every profile and its lock against the **code** commit. Here `pkg/loom.lock` comes from the old revision,
   regardless of what the installation contains. No runner or release configuration is needed in either revision.
   The code SHA-256 covers the sorted repository file modes, paths and SHA-256 content digests plus the explicit
   tree-relative edits (path, deletion flag, new digest) in request order. The declaration SHA-256 covers its raw bytes.
4. `LocalBinder` matches the whole argv. Required source and profile are constraints, never tie breakers. A missing
   declaration or unmatched command with neither a required profile nor a required declaration and no edits can only
   request origin-constrained work. Invalid declarations, stale locks, moved refs and lookup failures block even this
   path. Rebuild from fresh controller inputs and compare the complete request on revalidation, including independent
   component versions and digests. Passing that check still starts nothing.

## Private facts and offline checks

`InventoryReader` combines the existing private hosts, classes and machine pools with injected observations and
recorded provider facts, not a project-supplied inventory. No new authority follows from discovery. Require a trusted
host mapping, authenticated machine ID and incarnation, authorized device IDs and fresh matching observations at the
supplied instant. Bind origin-only data and work to the actual authorized originating PC, not a similarly named host.
Missing, changed, stale or uncertain facts cannot prove a prerequisite. Preserve configured reach, membership, pool
caps, outstanding exclusive scopes, launcher restrictions and the existing spot, occupancy and budget guards. Count
pending and unresolved occupancy. A failed list does not mean zero instances. Show actual USD or billable duration
when supplied; never derive billing start from listing time. Missing price is unknown, not free or authority to spend.

For each hard dimension use the hardware total subject to enforced limits, not transient free amounts. Count distinct
eligible devices and check VRAM on each device, not the sum across cards. Identify shared heaps by machine incarnation
and heap ID. A shared heap draws on the same limited physical memory as RAM: account for it once, never add it as
extra RAM or require a dedicated heap when shared suffices. Keep raw, effective and advisory quantities distinct.

`Checker` tests one candidate. `Prober` compares a satisfiable synthetic control with a counterexample per restriction
using that same checker. A denial must identify the intended cause and field, not just an unrelated failure.
`Validator` separates declaration validity from current prerequisites and feature support. Explanations project safe
profile details, pins, checks, probe findings and billing uncertainty, never raw errors, addresses, secrets, launcher
arguments or arbitrary input values. Offline checks must not contact a machine or mutate the store.

### Controller sources and units

`fleetinventory.Reader` reads `hosts.toml`, `classes.toml` and the **machine** `pools.toml` from the controller's
`$XDG_CONFIG_HOME/orrery` (otherwise `$HOME/.config/orrery`). It uses the existing parsers, never project discovery,
and discards addresses and command vectors. `Reader.Trust` is an in-memory input from the controller, not TOML.
Supply independent bindings, exact endpoint routes, a capability catalog, policy, allowed outputs and any private
budget ceilings there. A fixed binding must name a configured host. A launched binding must name its private class
and match a live spot instance from that class's configured launcher. The controller is not a worker. Neither a
newly listed name nor a second spelling for an ID creates a binding. With no bindings the files still describe the
private topology, but no candidate is authorized.

Pass `store.NewReader` for the controller database. Its `FleetInventory` transaction reads recorded instance states,
heartbeats and latest health together. `StoreUnavailable` distinguishes missing or busy storage from an empty read.
Historical host readings and protocol advertisements lack incarnation pins and stay separate from authenticated
observations. Aggregate video memory is not a per-device measurement. Non-gone names not accounted for by the
trusted adapter remain unresolved occupancy, including launches in progress. A matching name contributes listing
time only. `Billable` is a supplied duration, `ActualUSD` is accrued dollars, and `HourlyUSD` is dollars per hour;
nil means unknown in each case. Even a known price does not supply a remaining budget. The class maximum counts
machines, not runs; checking reuse of an existing instance does not add a second machine.

`fleet.Constraints` checks one explicit `Candidate`. Supply the PC observation in `Facts.Origin` and the destination
in `Facts.Machines` (the same identity for local work). Time validity is `ObservedAt <= AsOf < ValidUntil`.
Device IDs identify **incarnations** within that machine boot, not bus slots, indices or model names. A replacement
requires a new ID and independent authorization. Each selected ID must match all requested device properties.
`Usable.GPUCount` bounds the distinct selection by hardware and enforced count; `Usable.VRAMBytes` reports its
weakest per-device heap, in bytes. CPU units are cores, not percentages. RAM and heap sizes are bytes. For example,
two devices referencing the same integrated heap with a 400-byte minimum and a 600-byte RAM minimum require 1000
physical bytes, not 1400. The RAM total never grows. Limits alone cannot establish a missing hardware total.

Named exclusive resources must be observed and privately bound or belong to a machine pool. Selected pool members
(resource names or device IDs) require the owning host and count toward its per-project cap. Include outstanding,
pending and unresolved holds in `Facts.PoolHolds`; identify known other-project holds explicitly. They still exclude
the member. Unreleased lease scopes stay occupied until resolved, not merely until a timestamp passes. Output
checks intersect private and declared paths, byte ceilings and delivery restrictions. A local artifact stays on its
producer; a dump must satisfy both delivery rules. These are offline checks of typed facts, not filesystem inspection.

## Protocol

The private `orrery.fleet.v1` transport stays at version 6. Heartbeat field 8, `fleet_features`, is an optional message.
Old readers can ignore it. Its absence means no advertised reader. `reader_versions` and `executor_versions` are
independent sets of declaration versions, not transport versions. The v1 reader may advertise `[1]` for reading only;
execution stays empty and inactive even if a peer claims otherwise. `Negotiator` must distinguish old, stale and
incompatible reports from readable ones. No result enables dispatch or silent downgrade. Legacy work and updates
keep their existing wire semantics. Preserve reserved fields and numbers, enum vocabularies and raw-payload checks.
Additive evolution re-pins only the current descriptor fingerprint. No new `Work` variant carries these records.

A new agent talking to an old controller still reports transport 6; the old controller can skip field 8. In the other
direction a matching transport without field 8 is not a reader. `Keeper.FleetPeer` pairs the stored report with the
controller's full heartbeat receipt time. Pane and health updates cannot extend a claim; it expires at `OfflineAfter`
and must be refreshed after controller restart. `ReadOnly.Negotiate` requires an authenticated, current report,
matching transport and the exact requested version on both reader lists. Even a compatible read reports `inactive`:
there is no execution or fallback to legacy work.

## Durable identities and recovery

`Journal` uses the generated `FleetRequest` and `FleetRecord` messages directly. Migration `00239_fleet_records`
adds three tables. The indexed columns project message fields; validate the projection against the decoded message.
No legacy grant, member, wait or host row is converted.

- `fleet_requests.request_id` identifies the immutable request. `arrived_usec` is Unix microseconds of original arrival;
  order reclaim by that value then ID. Preserve the original timestamp and pins in `request_pb`.
- `fleet_work_pins` binds `(repository, work_kind, work_id)` to one request. Use actual occurrence IDs, not a shared
  gate name or argv hash. A capture and its evidence runs can have distinct keys pointing to one request. A reproduction
  has its own key and `reproduces` link. Read the original pins by joining to the request; never reconstruct from HEAD.
- `fleet_records.record_id` globally identifies the typed body in `record_pb`; `body_tag` is the protobuf oneof field
  number. `(request_id, sequence)` is unique, starting at one. Append against the observed sequence in a transaction.
  A non-null `supersedes` points to a prior record of that request with only one direct successor. Never replace rows.

A board identifies its generation and participating requests. A ruling links to that snapshot; a hold and next look
retain their ruling and reason. Wakes can point to a next look or pulse. A lease links ruling, grant, holder, machine
incarnation and exclusive scopes. An attempt references its lease and grant. Pulses link readings to attempts;
feedback retains the attempt, readings, result and revised estimate. Actual cores compare CPU microseconds to wall
microseconds; memory and VRAM are peaks, GPU count is distinct from utilization (fraction). Keep missing samples
absent. A result identifies attempt, lease and machine, distinguishes success, failure, interruption, cancellation,
loss and uncertainty, and can flag ambiguous effects independently of exit status. Evidence references identify an
immutable artifact by ID, SHA-256 and byte length.

Adapters must check ownership, linkage, supersession and pins before accepting writes, including late results. Reopen
by reading ordered histories, retaining unresolved effects and live reservations before considering new grants. Never
replay, release or reserve merely because a process restarted. An unknown record variant cannot establish safety.
The down migration drops only these new tables and their data; do not use it to recover live work.

## Destination signals and feedback contract

These are additive data and adapter contracts, not execution negotiation. No new observation, dispatch, lease,
placement or retry follows from their presence. An old host or holder can omit the entire extension. In particular,
legacy zeros and read flags retain their meanings: never backfill a presence-aware sample from them. An absent
optional quantity is unknown; a present zero was measured or supplied. Use field presence, not the getter's default.

- `HostReadings.sample`, pool `HostSample.sample` and `MachineReadings.sample` carry `FleetSample`. `source` records
  origin (node, SSH or scope); `observed` is the source clock and `received` the controller clock (protobuf timestamps).
  Show both for age and skew. `sample_id` identifies a reading, not a machine. Match `machine_id`, `incarnation`,
  `boot_id`, source and counter identity before differencing. In `missing`, each metric path maps to its own reason;
  `reset` lists independent counter discontinuities, e.g. `network.eth0.rx_bytes`. Do not bridge resets, unknown
  boots or nonpositive intervals. `interval_usec` is the observation interval, not queue time.
- CPU is busy cores. RAM and VRAM are bytes. `devices` identifies physical device and heap; utilization is a
  fraction per device. Count a device once, not once per heap. Shared RAM is not extra VRAM capacity; do not sum
  the same heap twice. CPU, memory and IO PSI `some_avg10`, `some_avg60`, `full_avg10`, `full_avg60` are kernel
  percentages. OOM kills count since boot. Network RX/TX count bytes; retransmits count events. Rates are per
  second. A host-wide counter need not have an interface ID. No per-device measurement follows from a host total.
- `GateCost.execution` on both wires and `execution=` in runinfo carry `FleetReadings`. `wall_usec` measures just
  execution, `cpu_usec` accumulated process-tree CPU, never transfer or wrapper cost. In `actual`, cores are CPU
  divided by positive wall time, RAM and VRAM are peaks, GPU count is distinct attributable devices, **not**
  utilization. `destination_max` contains independent destination maxima during the execution window only;
  `scope` and `devices` report attributed observations. `FleetPulse` travels in runinfo `signal=` and live pulse
  `signal`. Both new runinfo keys use one line of compact protobuf JSON. Scope PSI full avg60 gives held shares;
  `progress.held_usec` is accumulated held time, not current or longest stall. IO and output are cumulative bytes;
  dumps are evidence references, not inline contents, executable paths or permission to read.
- The same `FleetInputs` and `Binding` carry `submitted` for gates, captures, direct evidence, reproductions and
  commands. `minimum` remains a floor; `FleetRequest.estimate` remains the pinned profile default. `provenance`
  identifies the verified session or role, project, workload and environment; `sizing` and `sizing_sources` record
  what sizing used per dimension, even when history displaced the submission. `prior` is a small authorized set of
  earlier pairs. Completion `FleetFeedback` links request, grant, attempt, readings and result; `signed_error` is
  actual minus submitted in the same units, only for known pairs. Positive means underestimated. The original
  feedback `estimate` remains a revision, not the submission. Keep outcomes distinct, including stopped work.

Requesters can submit any subset of estimated cores, peak RAM bytes, physical GPU count and peak VRAM bytes.
An omission has no signed error; an explicit zero does. For example, 300 CPU microseconds over 200 execution
microseconds is 1.5 cores. Against 2.5 submitted cores the error is −1 core; 900 peak bytes against 500 is +400.
A device with multiple observed heaps counts once. A utilization reading alone supplies no device count.
A measured size can displace a hint without erasing it. Sizing records the source for each dimension (history,
requester, profile, minimum, process_history or fallback). Older process-ledger sizing is not a comparable
execution pair. The broker preserves placement and active grant sizes. The Warden weighs
comparable measurements, uncertainty and contention; the numbers do not authorize a new machine or route.

Submission and pending command or capture are committed together. A fresh attempt has a new ordinal even on a
reused grant. Detach leaves the attempt open: readoption uses the stored request and attempt, not today's defaults.
The next request previews up to two successful, measured pairs with matching project, workload and environment.
Stopped, failed and uncertain attempts remain inspectable via `run_estimates` without becoming success examples.
A missing execution measurement is unknown, never queue or transfer time. A legacy occurrence creates no journal
lease or result. Journal-backed feedback is indexed only after the actual attempt, readings and result links pass
the journal's head and ownership checks. Replaying identical completion is harmless; conflicting data is refused.

### Execution evidence

The gate selects the measurement source before launching its holder. A locally placed command uses
`process-tree`. A placed runner uses `reported` from the start, including waits, missing or malformed reports,
stops and failed attempts. Its forwarding process, file copies and local sampler never supply execution counters.

A scoped command without placement (`unplaced`) may invoke its own runner. Its local tree is provisional:
once the holder sees either the pulse or run-info file, even at exit or mid-write, it discards that tree and
uses only reports. A complete legacy cost pair still replaces the tree; a partial report cannot inherit its
missing counters from the wrapper. With neither file, the unplaced command is measured as local.
Unplaced, unscoped legacy launches retain their no-scope behavior. The old run duration still measures the entire
attempt. `work_usec` and execution core ratios use only the command window, never elapsed transfer time.

On Linux, one-second observations follow the child's descendants across threads, checking PID and start ticks.
The exit combines sampled tree CPU and proportional resident bytes (PSS, so shared mappings are apportioned)
with kernel wait accounting, including reaped descendants and peak RSS. This is an observed peak, not a claim
that every transient allocation was sampled. The monotonic interval ends at wait, before pipe drainage. Scope
CPU, memory and I/O full avg60 maxima are percentages; CPU full total is microseconds. Neither is a stall.

DRM fdinfo engine deltas use nanoseconds for the measured interval. Duplicate descriptors of a device/client
count once. A changed owner generation, missing predecessor, reset or nonpositive interval supplies no delta.
NVIDIA process reports are joined to live tree PIDs and PCI devices, not whole-card utilization. Per-device
utilization is fractional and capped at one; simultaneous dedicated allocations contribute to the byte peak,
not the sum of historical peaks. System/shared heaps are not extra VRAM. Unknown counters remain absent.

`process_execution` is optional per process run, not per command spelling or grant. Old rows have no extension.
New `signal=` samples and `execution=` reports preserve explicit zero separately from omission. A partial result
never borrows a legacy wrapper counter. Legacy scalar cost still needs its original pair. The longest stall from
legacy runner pulses is kept in microseconds even if that pair is absent; it is not a resource charge. The exit
carries final progress and dump references even if a stop clears the directory. A controller-bound journal
attempt links the readings and pulse in the process insert's transaction; a report cannot choose its own journal identity.
Destination maxima use the authenticated sample ledger over destination start/end, not forwarding host load.

`fleetinventory.Observer` is bound to an already authenticated node or existing SSH connection, never an address
or program from a project. `fleet.Sampling` takes a clock, source, normalizer, sink and complete lifecycle demand.
Missing adapters must refuse: `ClosedObserver` and `ClosedSignals` do not confer eligibility, synthesize samples
or acknowledge writes. `grants.SignalSnapshot` is a private consistent cut including **all** waits, runs, holds,
settling and pending outcomes; `FleetBoard.First` cannot stand in for it. `JudgeEvidence` and `JudgePreview` are
the shared projection boundary. Raw snapshots are not tool responses.

### Live observation provenance and recovery

The dormant executor adapter is `enginehost.FleetProbe`. Its `Current` callback must read a fresh private
`fleetinventory.Reader` snapshot with current provider and hold facts. The candidate selects endpoints but cannot
supply authority. `Constraints.ProbeRoute` checks the exact route, roles, locality, private reach and membership
(including the existing provider checks for a launched worker) **before contact**. `Live` checks again after each
read, puts the PC and destination observations in the latest snapshot and returns a candidate, not a grant.
Run the ordinary `Constraints.Check` against that candidate. Use the same probe's `ReadSample` for destination
load and execution-window samples, never the forwarding PC's counters. Offline validation does none of these reads;
a heartbeat, stored health or an old list result is not a substitute.

- Supply a binding for the authenticated **connection**, independent of its replies. Pin the configured name,
  Linux machine ID, installation or instance incarnation, kernel boot ID, authorized device UUIDs and private
  `Mapping` revision. Rotate that revision when the binding, connection trust or policy (including tool pins)
  changes. A shared node token or inbox name alone does not identify a peer. Use `FleetNodeObserver` only with
  an already authorized fixed node and its private state directory. For an SSH-only destination supply the existing
  authenticated connection to `ProbePolicy.SSH`; it must preserve literal arguments and `/` as the working directory.
  Neither adapter dials, installs software, forwards credentials or chooses another channel.
- The embedded Linux request uses isolated Python 3 with an empty inherited environment and a fixed system PATH.
  It reads machine and boot IDs, a sample UUID, source time and kernel counters. The controller records receipt time;
  age at receipt is `Received - Observed`. Unknown counters have separate missing reasons. A future timestamp or
  age at least `MaxAge` invalidates the read. Do not extend validity by re-reading history.
- Inventory separates online logical CPUs and `MemTotal` from affinity and ancestor cgroup v2 `cpu.max` and
  `memory.max` ceilings. Unreadable limits or an unmapped device-memory ceiling are not unlimited. `vulkaninfo`
  associates each hardware UUID with its vendor/device pair, driver ID (ICD), driver name and device-local heap.
  Discrete cards use separate domains; integrated devices share one RAM domain limited by the smallest reported
  heap and the RAM ceiling. Never add that domain to RAM. GPU counters are filtered by pinned UUID, not ordinal.
  Tool discovery hashes system executables without running them. Only an exact private `ToolPin` digest can
  attest a tool; the locked environment and cache boundary come from the controller's verified association, not
  a project command or a filename on the destination.

On refusal, discard the observation. Check private reach and the authenticated peer first. After a reboot, machine
or device replacement, re-establish the independent pins and mapping before taking a fresh reading. For clock skew,
missing limits, missing ICD or a changed tool digest, verify the destination clock, controller visibility, driver or
trusted environment respectively, then observe and check again. Until then leave affected capabilities unknown;
do not loosen the profile, use a different host's data or enable another transport.

### Signal storage

Migration `00240_fleet_signals` adds side tables only. Use the R1 journal and its ownership checks for real
journal work. For legacy occurrences `signal_requests.request_pb` retains the request projection, keyed by
request and `signal_work_keys` (repository, kind, occurrence). `signal_attempts` fences attempt ID and ordinal
within request; grant is a lookup, not the idempotency key. Complete only once, checking the affected row count
and comparing retained data on replay. Never mint an R1 lease to record legacy feedback. Project/requester and
project/workload/environment pages use descending (arrival, request ID) with an exclusive cursor. Sample indexes
bind machine and incarnation: `signal_samples` references a node's existing `host_health` row (same retention),
or stores the independent remote sample protobuf, not both. Stored time columns are Unix microseconds. Down drops
only those side tables and their indexes; it does not rewrite health, process rows, grants or journal data.

### Reading destination pressure

`orrery pools` keeps the admission and gate-slice totals. Under them it shows origin, observation and receipt
ages, machine and boot identity, busy cores, available bytes, PSI, OOM kills, devices and network. A negative
observation age indicates clock skew. An age beyond the existing node offline interval is marked stale, not
turned into a fresh zero or used as a new admission rule. An old timed health identifies the clocks but supplies
no presence-aware measurements. Two reports without destination samples still give the gate slice's CPU
share over the broker poll interval. With destination samples the share uses observation time and requires
matching machine, boot and source. Switching between the two starts a new baseline.
A missing boot identity cannot bind a node observation. The controller stamps
the receipt and indexes the authenticated node's existing health row in the same transaction. Machine history
keeps per-sample detail in its receipt buckets; a partial report contributes detail, not zero legacy totals.

`hostload.Linux` reads `fleet.RawSample.Files` by root-relative Linux path (`proc/stat`, `proc/meminfo`,
`proc/pressure/{cpu,memory,io}`, `proc/vmstat`, `proc/net/{dev,snmp}`), plus `cpus` and `nvidia-smi`
(UUID, utilization percent, total and used MiB). A matching typed sample can carry device and shared-heap
identity. On receipt the controller binds the machine ID to the authenticated relay name,
not the node's OS hostname, and retains the node's boot ID as its incarnation. The first interval
or a missing predecessor has no rate. Reboot or replacement invalidates all baselines; a single counter drop
invalidates just its rate. TCP retransmits are host-wide, not assigned to each interface. A bound SSH source
must supply its own verified machine/incarnation and observation time. Without one there is no SSH poll.

For attempt completion use `Store.DestinationMax` with the attempt key and matching `FleetReadings` execution
endpoints, not the grant or transfer interval. It folds each PSI field independently on the destination clock;
late receipt does not move a sample into or out of the window. Rates spanning the start are excluded. Available memory is a low-water mark. Missing
and reset paths record gaps encountered in the window. No matching observation leaves the maximum absent.
This does not fill in scope or actual costs. `Store.SampleWindow` reads by controller receipt and incarnation.

## Reading a fleet snapshot

The broker copies the queue in order, counted grants, pool holds, machine readings and settling state together.
`FleetBoard.First` remains a five-wait preview. The daemon joins the private cut to the checked journal and
legacy request/attempt rows outside the broker lock. It verifies the session or pane and active step on every
read. Host and fleet Wardens can inspect the fleet; other callers see their own project. Without an explicit
request or grant, `run_estimates` defaults to the requesting session for project callers. Project comparison is a
filter, not a way to acquire access. The client never supplies a role, caller or authority.

Use the [machine tools](engine-protocol.md) to page the authorized projection. Snapshot and continuation tokens
expire on daemon restart. A changed generation or selection returns `failed_precondition`; missing authority or a
foreign identity returns `permission_denied`. Neither returns partial data. For current readings the authenticated
source must match the destination and incarnation and still be fresh. Instances can have SSH samples without a
node. An absent observation is not zero. History selects the same incarnation, and each peak uses only present
values. Execution argv is not rewritten: the response copy masks credentials before paging, including scripts
and separate flag values. Guidance is read from the board repository's fixed tracking-ref file. Retained process
output is returned as redacted text chunks with a digest of that text. A dump reference alone is not a path or a
grant to read a file.
