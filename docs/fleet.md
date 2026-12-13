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

## Controller rulings (dormant until R9)

Migration `00241_fleet_rulings` adds controller state, not transport messages or authority. Applying it does **not** switch admission.
R9 owns production activation of the assembled controller and its authorized manual recovery procedure. Do not enable
pieces separately, add a bypass for repairs, or downgrade a live queue. Down removes the controller state but leaves the
00239 journal and pre-existing grants intact. No peer, launcher, trust, spend or settings change follows from this schema.

### Construction and ownership

Use `enginehost.OpenRuledController` once for the daemon, **not once per project**. This is an assembly point for R9,
not a second scheduler or a change to the running daemon. Before cutover supply the migrated SQLite store, clock,
trusted binding and shell lookup, fresh inventory and authorized route adapters, retry reconciliation, and the
independent read-only step sessions, home and owner services. For relief supply both the exact live-holder lookup
and a dump evidence sink. Do not advertise shedding without both. No runner, project hook or model return can
supply those authorities. Use the returned `Shell` for the pool service, `Managed` for build and capture callers,
and the returned steps, checks, commands and live registry together. Leave interactive and privileged activity on
its existing hosts. Stop intake before `Close`; close the caller-owned store only after callers have drained.

The constructor restores first, relays early watchdog and launcher events, and resumes the drivers. The durable
inbox covers earlier journal notifications. On a control outage inspect `RestoreFleet` for pending causes, due
times, queue revisions, operator and Warden holds, and outstanding claims. Follow the decision's pinned snapshot,
request latency, allocation, attempt, finish and reoffer rather than treating an absent connection as a failure.
Repair missing probes, bindings or judge access, then let the next look take a new board. An unresolved stop
needs positive holder and exit evidence before settlement. Never resend it from the claim, delete the lease,
force a grant or retry an ambiguous side effect. Owner stop and free do not wait on a judge; free is not admission.

- Construct one `grants.NewBroker` for all projects. Nil `Config.Rulings` keeps the existing behavior. A non-nil
  `grants.RulingConfig` selects ruled admission even with missing dependencies. Restore must succeed before admission.
  Missing private facts or bindings cannot grant work; neither Plan nor legacy Admit can override a ruling. The
  unselected broker also refuses a ruled occurrence. Do not infer mode from judge health or the presence of work.
- Inject the controller's `store.RulingJournal`, `fleet.Binder`, fresh inventory callback, stop and pre-start hooks.
  Use `Config.Clock` and its `Now` and `AfterFunc` for broker time; pass the same clock's `Now` and `After` to the
  Wardens. These are construction-time dependencies, not mutable globals. A recording implementation can withhold an
  answer, change facts between calls, reject a write or count stops without replacing the execution path.
- Pass that broker as `Queue` and `Incidents` in `enginehost.FleetWardenConfig.Rulings`. The driver owns invocation
  of `Judge` (step adapter or recorder) and submission of its proposal to `Apply`. Give the judge the pinned first
  page and read-only `PageReader`, never a grant. `Notify` is a post-commit nudge to the driver; install a relay
  before constructing the broker and drain `Pending` on startup even if no nudge arrived. The controller owns both
  lifetimes and closes the driver before the broker. No model, remote read, notification, stop or pre-start hook
  runs inside a writer transaction or under the broker lock. Control-plane steps and reads do not acquire work.
- `enginehost.FleetRuled` follows the optional `Ruled` capability through `commandQueue`. Continue to use the wrapper's
  `Acquire` so its queue and placement observers see every event. `Request.Fleet` and `Grant.Fleet` carry private
  occurrence and reservation data in process only. Keep `PoolCommands` and `RunControl` unchanged. Supply the optional
  `fleet.Watchdog` separately to the task judge and as `WardenConfig.Fleet` to the taskless judge. Do not offer
  handoff without a working port. The taskless judge raises fleet incidents directly, not through a task or Acquire.

### Fleet Warden step protocol

With `FleetRulingConfig` installed, connect post-commit notifications to `FleetWarden.Notify`. Restore the broker
and call `FleetWarden.Resume` before opening the notification relay. The driver coalesces wakes during a judgment,
not answers. It joins an open ruling step before draining due demand. Route re-adoption of pinned fleet-warden steps
to `FleetWarden.ReadoptCheck`; the stored prompt's first line identifies the original snapshot. An empty cursor on
`FleetPage` starts **that** snapshot, never the latest head. If it cannot be recovered, get a new ruling. Do not
replay finished steps. The legacy single-choice schema still applies with no ruling configuration.

Supply either a `Judge` for a typed proposal or the normal read-only controller Steps, home and role for a real
model. Neither goes through work admission. Supply `Guidance` to resolve project IDs to trusted repository sources
across pages, never paths from diagnostic data. The step has a small index, exact omission counts and a detail
request. Return `status: "done"`, the exact `snapshot` object (`id`, `generation`, `factsVersion`), empty `actions`
and `ack` arrays and e.g. `"detail":{"section":"waiting","index":7,"offset":0}`. The return check sends the
record back in the same session, without applying anything. Indices are zero-based across pages. Continue at the
end rune offset for a long record. Use the printed section names, or `guidance` with the waiting index for current
owner guidance when mounted. Board durations are nanoseconds; absent readings are unknown.

A final answer has the same status and snapshot, no detail, an explicit `ack` list of due reason IDs addressed,
and an ordered `actions` array. Each action has `kind` and a nonblank `reason`. The following are its arguments:

- `admit`: `target` (copy the waiting Version with requestId, revision and sequence), `placement` (copy the eligible
  Placement including destination machine_id and incarnation, routeId, holderId, deviceIds and members; omit null
  lists). Repeat for each packed grant, in the desired order. Unmentioned requests are not decided.
- `defer`: target and `nextLook`; `decline`: target and `remedy`. `look` takes nextLook alone. All these batch
  deadlines and a hold's nextLook are absolute RFC3339 instants strictly in the future.
- `hold`: new `holdId`, explicit `scope` and nextLook. Fleet scope stands alone. `exception`: active holdId and
  target, before its admit. `lift`: active holdId. With `CanShed` set only for a wired fenced stop adapter,
  `shed` takes active holdId and `victim`, the complete restartable attempt fence. A new hold must come first.
- When offered, `capacity` is a separate optional object on the answer, using the legacy choice fields including
  status, reason and positive nextLook **seconds**. This requests a final durable look. Only after successful
  batch application does the driver carry out the choice through the standing notice, ledger or class adapters.
  Launch and retirement require explicit `Capacity` authorization, installed controls and unchanged class and
  instance facts. The launcher's list, most and provider checks still govern. No provider action is a grant.

The driver checks the whole proposal again at consumption, including after resume. The broker has final authority
at Apply. Failed, unavailable, invalid, stale or refused rulings and changed facts raise a durable recovery reason
with a due look, not a default grant or a replay. Omitted demand without a fleet look also gets a recovery look.
The incident clock owns delivery. Only a failed incident write needs a local fallback wake.

### Managed ingress

For ruled execution, pass `enginehost.FleetIngress` around that same broker to steps, checks, captures and commands.
Its controller-supplied `Resolve` receives the private invocation (including the actual work argv and the launch
wrapper separately). It must establish the origin, code and declaration selection, component pins, workspace support
and available execution routes. Use the original selection and arrival on recovery. Return `ErrFleetRoute` for an
unsupported invocation or impossible route. Missing inputs and binding failures submit only a diagnostic with opaque
repository identity, not a command, checkout, route or raw error. The broker must still revalidate at decision and use.

The occurrence is the step round, node check, evidence run, associated capture with all its briefs, or native command
row. Reproductions link their own check to the original proof. A release command uses the stored release work ID and
verified parameters; the release wrapper still runs its postcondition. Only a verified release act explicitly identified
as privileged by the trusted resolver may use `Background`, the existing host lock and load accounting path without
placement. Session and model processes, arbitrary shell activity and control reads stay where they are; their load is
part of host observations. Project work launched from those sessions still needs a ruling, even locally or unmeasured.

A live reclaim watches the same grant without launching. A confirmed exit supplies the report without replay. Wire
`Reoffer` to the shared attempt-fence authority: it must reconcile effects and atomically authorize the predecessor
before a stopped, lost or failed attempt may re-enter. No callback or uncertain outcome means no replay. A requested
move is context, not placement. Reoffers carry the same binding and arrival, the previous fence and no reclaimed grant;
only a new reservation can start a holder. Record its grant and holder, preserve the launch envelope and check the exact
reservation immediately before launch. This construction does not activate the controller.

### Durable order

1. Build `fleet.Binding` from trusted occurrence metadata (including associated keys), not argv matching. Bind with
   real pins or submit redacted `DiagnosticIntake` with no executable request. Never mint dummy pins. `fleet_queue`
   holds one revision per request across projects, linked to R1 **or** diagnostic-only. Preserve original arrival
   and previous attempt through reoffers. Reattachment to a verified surviving grant does not start another attempt.
2. Persist the complete redacted snapshot before judgment. All pages and the ordered batch use its ID, generation
   and facts version, including across resume. Page counts are presentation, not scheduling limits. Keep identities,
   queue age, latency, advisory estimates and free amounts distinct from minima, totals, exclusions and missing probes.
   `fleet_snapshots`, `fleet_decisions` and `fleet_decision_targets` are insert-only. Store safe projections and IDs,
   not copies of the R1 journal. Never serialize a binding, private inventory, execution route, environment, credential,
   raw error or process dump there. Display-safe findings and immutable evidence references cross this boundary.
3. The broker revalidates pins, authenticated route and incarnation, devices, members, holder, hard totals and holds
   against fresh facts and the entire proposed packing. Compare `fleet_ruling_head`, each affected queue revision and
   R1 sequence under one writer lock. Commit the immutable decision, affected versions and latency, linked R1 appends,
   exact reservations, reason acknowledgements and follow-ups together via `FleetCommit`. A zero-row compare, stale
   cancellation, conflict or write error aborts the transaction. Never merge, rerank, or grant omitted requests.
   Defer with reason and look; decline with remedy. A diagnostic can be judged but cannot own a lease.
4. Notify only after commit. Immediately before holder start call `Reservation.BeforeStart` with the live context;
   its `Check` belongs to the broker, which checks current ownership, cancellation and fresh facts again and invokes
   the injected pre-start hook. Use only the committed selection. Return changed facts to Warden, not a substitute.
   Restore the queue, histories, outstanding reservations, holds, pending looks and attempt fences before any grant.
5. `fleet_reasons` stores individual event IDs, independent arrival and distress lanes, incident grouping and absolute
   due times in Unix microseconds. Ack only the IDs actually covered; a later event or follow-up is a new row. A
   failed or unavailable judge leaves durable demand and needs a recovery look. Distinguish missing readings, counter
   resets and boot changes from measured zero. Successful windows inform judgment, not automatic eviction. A watchdog
   handoff deduplicates by ruling ID, retains process evidence and a recheck, and leaves the process running.
6. A fleet-wide reason, look or Warden hold needs no request. A hold stops nothing. Lift only the named Warden hold;
   exceptions name both hold and request and never waive hard or operator exclusions. Commit the hold and win the
   unique `fleet_attempt_fences` claim before shedding a verified restartable victim. Watchdog, completion, loss and
   cancellation contend on that same R1 attempt. Record dump evidence and one result; at most one safe reoffer can
   follow, requiring a new decision. Reconcile unresolved claims or uncertain effects instead of replaying them.

### Relief and recovery

Pass the queue's validated but **uncommitted** `FleetCommit` to `Broker.CommitFleetRelief` with the live run reader
and each reservation's `FleetSelection`. This is the commit, not a second transaction after admission. Include new
holds before the sheds that name them. A scope is either the fleet or the intersection of its named selectors;
machine includes incarnation. A hold and its absolute next look commit together. An exception accompanies the exact
request revision's admission in that decision. Check `FleetSelection.CheckHolds` again before launch against restored
holds and fresh hard facts. Never translate a Warden hold or lift to operator `Hold` or `Free`: lifting writes an
immediate reason for reconsideration, not a reservation.

A managed gate has two names. The original launch session owns the scope and the directory recorded on the grant,
used for the socket, pulse, exit record, cleanup and readoption. The live holder's `hello.session` is the full
`Reservation.Use.Attempt.HolderID`, fresh on each admission even if a retry reuses the directory. Gate launch strips
inherited and route values of `ORRERY_GATE_HOLDER_ID` and sets it only after `BeforeStart` succeeds. The holder
consumes it before starting the child. A missing peer or a different hello (including an older holder serving only
the directory name) gives no fleet stop authority. Never redial a directory to replace that peer on stop.

Register a dedicated, connected stop peer with each live attempt, its authenticated destination, trusted restart
authority and its own exit stream. Use `enginehost.FleetShed.Current` and `FleetShed.Stop` for the reader and stop
port. Pin the peer to that lifetime, not to a PID, directory or grant name. The holder sends QUIT, retains output
and escalates through TERM and KILL only while necessary. `Keep` saves the exit before cleanup; R1 gets the artifact
reference, not the dump. Watchdog stop, cancellation, loss and completion use `Broker.ClaimFleetEnd` before acting
(or the identical claim in their queue transaction). Losing the compare gives no authority to stop or requeue.

On restart compare `FleetRestore.Claims` with `Finishes`. A stop error **can follow a committed decision**. Do not
resubmit the batch or call Stop for a restored claim. Keep unresolved ownership fenced while checking the exact
attempt's retained exit and evidence. For a proven exit use `FleetShed.Record` and `Broker.ResolveFleetClaim` to
finish without signalling; if the exit cannot be established, report the unresolved claim for reconciliation. A
finish commits result, lease release and queue revision together. Only a confirmed interruption of a restartable
shed with no effect uncertainty returns to waiting, on the same immutable request and original arrival, linked by
previous attempt and result. A new Warden decision is required for the next attempt. Completion or uncertain effects
never authorize that reoffer.

### Incident delivery and recovery

Feed destination observations to `Broker.Observe` even without waiters. This is a push input, separate from host
sampling for placement and from the process watchdog's stall and let-run clocks. Supply the actual incarnation,
boot, sample time, passing windows and missing/reset fields. Include `Broker.FleetSignals()` in the board for the
latest readings, even quiet ones. Each pressure reason also pins its triggering sample. For each of CPU, occupied
memory, IO, GPU and occupied VRAM the comparison uses the latest applicable successful window ending by the sample,
not an all-time maximum. The reason reports range, source, run count, age at observation and confidence. Inspect the
windows for gaps and other evidence. A crossing above that range, a change while above it or relief merits a look.
Without history the first reading supplies a reference, then changes show direction, not a diagnosis. A missing
reading is not zero. Neither pressure nor a lack of history admits, stops or moves work.

An OOM increment needs two counts on the same destination incarnation and known boot. A falling count, declared
reset or new boot establishes a new reference. Network traffic alone never wakes. The last judged board and newer
pending reasons supply comparison points after restart; quiet samples not yet on a board are not a durable counter
log. Feed current evidence again after reconnect. Do not treat an old reading as a fresh probe.

`Raise` appends a display-safe reason with a stable event ID (supply one on replay). Arrival and distress have
separate nudges. One unread nudge covers concurrent ready reasons in that lane. Guidance changes, operator holds and
relief, loss and watchdog handoffs need no waiter. A handoff with a later recheck gets a separate reason in the same
write. The driver drains `Pending` at startup, on notification and after each decision commit. Reading cuts a batch,
not an acknowledgement: a new event during judgment can nudge again. Acknowledge only covered IDs, not a whole
incident. Never acknowledge a future check just because it appeared on the board.

Commit the model's absolute next looks for deferred, held and observation-pending work as separate reasons with the
decision. On unavailable or failed judgment leave demand pending; raise a visible fault with the recovery opportunity
as `Due`. The broker supplies no retry interval, count or fallback decision. One independent timer follows the
earliest future reason. A drain restores the timer and nudges once per lane of unseen overdue work. The callback
rechecks the inbox, so an acknowledgement or replacement while it was queued cannot consume another look. A nudge
is never authority: if a read fails, even a previously armed wake needs a fresh board before judgment.

### Ruled restart and contention

`RestoreFleet` reads one local SQLite snapshot. The broker reserves even legacy grants before it accepts work;
no remote process check delays startup. A pending occurrence without a live stream remains visible but cannot run.
Resubmit the same bound occurrence to reconnect it, preserving arrival and advancing its revision. Reclaiming an
existing grant instead requires matching identity and a live holder or original process. A reattached reservation
is not a start token. Reconcile disconnected grants and unfinished stop claims; do not infer death or replay a start.

Operator hold writes, releases and cancellations advance the same generation as a ruling. A probe in flight can
finish, but cannot commit against the old generation. Reading the operator holds again inside the reservation write
also excludes already-held members. Freeing a member grants nothing. A successful admission records hard charges
by lease (including each distinct shared heap once per allocation); the next selection counts those charges even
before a holder starts. The final start compare consumes only that reserved revision, never a replacement route.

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
