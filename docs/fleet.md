# Fleet v1 contracts

**Dormant.** A declaration describes work. It cannot place it, grant it, install tools, authorize a transfer, launch a
machine or change how a release runs. Warden decides admission. Even a fully satisfied offline check is not a grant.
The contracts below specify what readers and adapters must preserve. They add no dispatcher, executor, RPC, service,
settings file or project configuration.

## Managed pool requirements

Task, step, workflow and Done gates retain explicit pool names and counts. A worker must own the selected
members and have them available. Warden may choose an authorized remote worker when the only pool need
was the legacy default supplied for omitted needs. Command checks, portable builds, reproductions, evidence
captures and session commands likewise acquire no automatic pool member under Warden. Starting minima,
estimates, private routes and shell client requirements still apply.

Unruled execution keeps its one-member `gate` default. Stored step and node needs keep the resolver's
omission marker across restarts. An unmarked `gate = 1` remains a hard need even if the project now omits
it. A running grant keeps its identity and members through recovery.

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
The CLI reads existing private files and a read-only store snapshot where available. If the store is missing, busy
or predates the complete fleet snapshot, the explanation says **recorded observations unavailable**. That does not
mean the fleet is empty. Private configuration, declaration pins and synthetic checks still apply. A damaged current
snapshot stops validation with a redacted error, not a local fallback.

No class inventory, authenticated observations, capability catalog, private output policy or price data is invented
from the declaration. Missing facts remain unavailable. Unknown capability fields are errors; symbolic matches
require an independent catalog before use. The offline controls use only synthetic facts and are checked by the
same constraints as real candidates.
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

Managed transport selects the authenticated repository host again for each execution. The machine incarnation,
boot, mapping and installation pins must still match the binding. The work binder rechecks the request and workspace.
The same origin supplies immutable code, the installed declaration and the exact comparison history. Disclosure
policy checks each transferred object, including Git metadata, permitted edits and portable inputs. A missing or
changed origin stops the build. A controller checkout at the same path is never a substitute.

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

Pass `store.NewReader` for the controller database. `FleetInventory` checks the applied Goose version and SQLite
schema in the same read-only transaction that reads instance states, heartbeats and latest health. It never creates,
migrates or repairs the database. `host_reports` arrived in migration 173, `host_health` in 187 and `fleet_hosts`
in 221. A matching earlier schema lacks a complete snapshot: `StoreUnavailable` is true as for a missing or busy
store, and no partial readings are used. A successful current read with zero rows leaves it false. Inconsistent
schemas, invalid records and other read errors remain failures.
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

Migration `00242_fleet_rulings` adds controller state, not transport messages or authority. Applying it does **not** switch admission.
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

### Private cutover ports (not selected by startup)

`enginehost.OpenFleetCutover` takes `enginehost.FleetFactories` and opens **one** ruled controller. The daemon supplies
its store, service bindings, clock, judge and transport barriers; there are no default factories. Construct without
contact or dispatch. Bind completion and transport to the broker, restore the broker (including holds and legacy
holders), protect saved capacity, then reconcile intents and claims before resuming the judges or publishing services.
Keep inaccessible owners charged without waiting on the network. On failure return no controller. On shutdown drain
intake, close judges, transport subscriptions and broker, then release caller-owned sessions and storage.

| Factory / owner | Private inputs and durable responsibility |
| --- | --- |
| `Provider`, `Inventory` | Protect the existing slot on that broker. Missing launcher authority leaves observation only. Resolve current policy, authenticated reach, installed peer and owner readiness per candidate; check again before contact and use. |
| `Work` | Verify listener host and process incarnation for shell lookup. Resolve stored occurrence, keys, arrival, code and independent declaration pins, explicit edits and files. Keep comparison commit separate from optional step base, work argv separate from launch envelope, and verify release proof and postcondition independently. |
| Broker / `Completion` | Persist request ID and version, snapshot and ruling IDs, grant, lease, attempt, holder and machine incarnation before use. Claim the exact attempt before stop or shed. Stream end cannot win a second result. |
| `Transport` / destination `OwnerFactory` | Persist controller intent and full fence before bootstrap. Hand the checked helper a connected session only. The recovered destination persists owner, busy and scope IDs before effects and retains receipt and cleanup IDs across disconnect. Readopt by observation, never launch. |
| `Proof` | Extend the ordinary `CommandRuns` pool over that same ingress, binder, negotiator and journal. The command wrapper still observes Acquire. No proof adapter means no proof control, not a second queue. |

For managed attempts the broker is the **only** settlement writer. Transport stages verified bytes and proposes stable
receipt-derived readings and result IDs. Join them, the current release ruling and superseding lease ID, claim finish,
queue transition and grant removal in one fenced transaction. Neither the standalone transport append nor a separate
stream-end release runs alongside it. Only an exact committed reread permits result or artifact access and collection
acknowledgment, including on failure or a lost reply. Carry any pending cleanup charge through release and restart;
clear it only on matching cleanup including bootstrap or independent verified destruction. Publish link loss, unknown
effects and unresolved stops as observations, not exits. Keep their fences and charges. Destruction alone cannot prove
safe replay. Only positive predecessor evidence permits a new waiting revision with original age and keys; require a
fresh Warden decision and new attempt.

### Joined attempt recovery

Use `enginehost.FleetCompletionFactory()` for `FleetFactories.Completion`. The managed transport must expose the
executor's `BindCompletion` (embedding `*fleettransport.JournalController` does so). Recovery binds it once before
contact. Use `CancelClaim` with the winning durable claim for a stop or shed. A plain `Cancel` competes for its own
claim. Do not follow either with `ResolveFleetClaim`, a standalone journal append or `Settle`.

1. Restore grants, leases, allocations, operator and Warden holds and attempt claims from SQLite; protect the
   provider slot. A claimed grant is still an owner, not authority to start or stop again. Keep pre-cutover live
   leases in the same packing view. Verify the original holder to readopt historical work; never dispatch it anew.
2. Inventory all private intents, including tombstones, against the immutable admission board, ruling, grant,
   lease, attempt, holder and machine incarnation. Fail closed on a conflicting intent. Reapply saved disposal
   proofs locally. Start observation of the remaining charged attempts, then resume the judges and expose intake.
   A missing intent, inaccessible worker or disconnected observer does not imply exit. Do not block startup on
   network contact. Drain these local subscriptions at shutdown without signalling the worker.
3. Only the original execution may bootstrap work, stage or launch. Recheck the owner, claims and holds at the
   effect boundary. On recovery inspect or collect, including a receipt sealed before subscription. A verified
   exit resolves even a racing stop claim. Compare the admission, queue revision and journal head; commit readings,
   result, release ruling, superseding lease, finish, queue successor and grant removal together. Reread the exact
   publication before exposing bytes or acknowledging collection, even after a lost commit reply.
4. `cleaning` retains the original placement, members and allocation after lease release. Resume acknowledgement,
   worker cleanup and bootstrap disposal. Only a matching durable cleanup or verified destruction clears that charge;
   `uncertain` effects remain charged. Destruction is not evidence of safe replay. Inspect the claim, receipt and
   current owner rather than deleting rows or repeating a stop.
5. A proven no-launch or a verified interruption of work admitted as restartable, with disposal complete, can be
   offered again. Recheck that exact predecessor at enqueue, linking the original occurrence, pins, keys and age to
   a new waiting revision. Only a fresh Warden admission grants the next lease and attempt.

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
independent sets of declaration versions, not transport versions. Offline validation and an unconfigured node use
`ReadOnly` (`[1]` for reading, no executors). A node with a local `fleetagent.Executor` reads the installation and
recovered owner on each ten-second heartbeat. It adds `[1]` for execution only while the pinned fixed worker,
helper, runner, capabilities, policy and worker protocol match current authenticated owner support. Losing support
returns it to reader-only. No result enables dispatch or silent downgrade. Legacy work and updates
keep their existing wire semantics. Preserve reserved fields and numbers, enum vocabularies and raw-payload checks.
Additive evolution re-pins only the current descriptor fingerprint. No new `Work` variant carries these records.

A new agent talking to an old controller still reports transport 6; the old controller can skip field 8. In the other
direction a matching transport without field 8 is not a reader. `Keeper.FleetPeer` pairs the stored report with the
controller's full heartbeat receipt time. Pane and health updates cannot extend a claim; it expires at `OfflineAfter`
and must be refreshed after controller restart. `ReadOnly.Negotiate` requires an authenticated, current report,
matching transport and the exact requested version on both reader lists. Even a compatible read reports `inactive`:
there is no execution or fallback to legacy work through this offline negotiator.

`Active.Negotiate` also requires the requested version in both executor lists. This describes compatibility, not
permission. For a fixed node require both the keeper's current advertisement and the independently authenticated
owner's support. An agentless SSH worker has no heartbeat: use the recovered owner's own current features and
check the independent stdio version too. Neither a shared node secret nor a feature claim authenticates a worker.
A missing or incompatible installation excludes that route, not other projects or a later compatible installation.

## Controller-only spot capacity

These are contracts for cutover, **not an active executor**. Capacity can exist without a request (for example, an idle
machine or a launch with no reply). `fleet.CapacityJournal` therefore sits beside `Journal`, not inside any request's
history. Neither changes the fleet transport, protobuf identities, old host rows, settings, access or trust. The
controller requires explicit journal, broker and private adapter dependencies. `fleet.ErrCapacityUnavailable` is a
visible stop, not an empty list, permission to spend, or a reason to fall through to another launcher.

### Daemon boundary and recovery

`capacityInputs.Provider` is the daemon's `FleetFactories.Provider` factory. It prepares the protected slot without
creating a broker or contacting the provider. Only the historical coexistence fixture enables the old class launch
path. The old service constructor supplies no provider facts: it can recover holders but cannot buy or retire by
name. No option, environment variable, role or project selects a mode. Missing authority leaves unrelated fixed
routes intact. A private class file alone establishes neither a slot key nor permission.

#### Installed provider on vermissian

Read-only inspection on 2026-12-14 traced the controller declaration in Home Manager
`home-manager/orrery/default.nix` to the installed user-profile `orrery-fleet-class`
(`home-manager/ec2-fleet/default.nix`) and the Nix-store `ec2` script pinned in its PATH.
The controller declares one `orrery-gate` slot on vermissian, reach from vermissian and gnomon,
and a 1,800-second launch limit. The launcher node does not need a second controller class file.
Orrery uses these calls on the installed wrapper.

- `list orrery-gate` filters `ec2 ls` to pending and running names. A list cannot prove ownership or destruction.
- `launch orrery-gate OP` runs the spot-only adapter under a holder. The launcher claims OP once, writes each
  regional issuing token before CreateFleet and waits for affirmative termination before replacing a failed boot.
- `retire NAME OP REGION INSTANCE` compares the unique matching name against both reserved coordinates on
  vermissian and terminates only that ID. The old name-only command is outside protected operation.
- `operation OP` reads the durable action and ordered events. A replay refusal gives no occupancy information.

The private service supplies `fleetinstall.Provider` with its existing journal slot, class, inventory, budget ceiling
and freshness interval. The controller checks these against the current private files and independent worker
mapping. The EC2 incarnation is `REGION/INSTANCE`. The launcher host uses its local `EC2_FLEET_AWS_ENV_FILE` or the same
`$XDG_RUNTIME_DIR/agenix/ec2-fleet-aws` file under the node's user manager. It uses the existing read permissions for both regions, the ec2-fleet monthly USD budget and spot history.
No credentials leave the launcher. Budget data is the provider's reported spend and can lag billing. AWS denial,
the external fleet Warden and the guest idle and lifetime guards remain independent. No live operation was used.
The command-only daemon stays in observation mode without the private service and retains any saved barrier.

`bindInstallation` reads the private `fleetInstallation.capacity` through `productionFleetInputs` before
publishing the service. It rejects incomplete wiring. For recovery the same reader retains a complete slot
identity even when ports are missing. Check the daemon's provider diagnostic and the affected class's list
error (for example, `external provider guard unavailable`). An unresolved holder stays on the board.
Fixed routes remain independent. Restore the authorized service ports and restart to reconcile the saved
intent against fresh evidence before any new ruling. If only the wrapper is available, leave effects disabled.
A positive balance, list result or permission to retire cannot substitute for the missing service.

The service binds the following private ports together. It refuses mixed or incomplete installations.

- `authority`: the protected slot key, matching class name, launcher, reach, spot-only restriction, maximum one,
  existing budget and `InventoryReader` with independent worker and incarnation bindings;
- `facts`: the authorized `CapacityObserver` with the coverage, identity, freshness, occupants, billing, permission
  and shutdown evidence below;
- `guard`: the private `CapacityGuard` backed by journal reservation and the launcher’s one-use claim;
- `destruction`: for transport disposal after interruption, independent authenticated evidence for that exact
  machine and incarnation. The adapter checks a durable fence in this slot and fresh proof; transport checks the
  evidence reference. Without both, keep residue unresolved. A fence by itself is not a disposal receipt.

The daemon supplies its store, grants broker, time and wake relay. It takes list, held launch, limit and retire only
from the private class loaded against the hosts file. The resolver is the existing one on vermissian; holder state
is under the daemon state directory's `fleet-launches/holders`. The adapter matches the list against route names;
after verification the journal and barrier index the occupant by provider ID and keep the route in `Target.Name`.
No new executor, worker, provider access or credential is installed here.

After grant restore, `Protect` restores stored instances and closes the barrier on the saved identity and fences
on that same broker before attempt recovery. A saved binding still protects the slot if private inputs disappear;
it cannot supply authority. A conflicting or unreadable binding closes launched classes and reports the error in
broker status. Before driving even a queued ruling, take up legacy holders and, for a managed slot, recover reserved
sessions, resample ownership including outstanding attempts, leases and collection holds, and restore Warden's due
look. Do not publish a partially restored controller. Repair the fault and restart.

On a protected class an unverified legacy end keeps its placeholder and evidence: reconcile that reservation
against private records before releasing it. Do not delete a reservation or slot to recover availability. Restore
the missing binding or evidence and resume; a fresh ruling is required to open eligibility. Never replay an
uncertain effect or fall back to the pre-cutover adapter.

A broker list for the managed class resamples the controller, never the legacy host writer. A link failure, exit 75
or unsolicited loss report sends an incident and wakes Warden. Keep the original placement identity when available;
a bare name is only a hint. Provider disappearance can also be found at a due look without a local incident. Do not
stop another run or retry by name. Inspect the capacity head's pending operation, receipts, wakes and next look and
the request's result and lease separately; only a fresh work ruling may authorize another attempt.

### Who decides and who acts

- The controller binds `CapacityAuthority` to existing private inventory. A `CapacitySlot` names **one protected
  provider limit**, shared across projects, aliases, routes, controller restarts and machine generations. Never derive
  it from a request, host name, class spelling or machine ID. Resolve all aliases to the same key before competing for
  it; unresolved bindings block effects. Keep the existing private launcher, spot-only limit of one, budget and reach.
- Warden judges demand, useful work, cost, priorities and recovery. `View` reconciles facts and exposes the current
  board ID, generation, slot revision and executable actions. `Apply` accepts a ruling against exactly that board and
  target. Reject stale decisions. A current refusal still records its explanation and Warden's next look. Wait chooses
  a look; reconcile investigates an existing effect or returns interrupted work for judgment. Neither issues a command.
  Launch reserves a new generation; replace does so only after the old one is fenced and vacancy proven. Reuse opens
  eligibility, not admission. Drain closes placement, not existing work. Retire targets the exact owned idle generation.
- The broker owns the placement race. Start managed slots closed. `CloseCapacity` excludes new placements and stale
  assignment publication under the placement lock and samples grants, holds and unresolved use there. An owner that
  won first remains visible and can finish. A list refresh cannot undo the latch. Release the lock before any store,
  wake or provider call. Only `OpenCapacity` for a newer verified reuse can reopen. Unknown owners block retirement.
- The controller serializes transitions per slot. Before effects, resample, close the barrier and compare its slot,
  target and revision with the head. The store rechecks durable occupancy and all affected request heads in one write.
  Retire requires no live grants, work, unresolved holders or uncollected results. Pending, ambiguous, external,
  draining and replacing occupancy all count against the same limit. Keep placement closed across any failed check.
  Commit the intent, stable holder/session and generation **before** I/O. Only the caller winning insertion can dispatch;
  never repeat an operation on duplicate delivery, lost reply or restart.

### Observation and recovery

`CapacityObserver` supplies authenticated facts, not Warden or a project. Match the private class, launcher, provider
ID, owning operation and exact `FleetMachine` incarnation. Apply the freshness interval above. `Provider` retains all
instances and billing unknowns. Guard permission must explicitly cover the action. Price is not permission. Denial and
independent safety shutdown stand even against a ruling. `Dispatch` serializes Orrery-controlled operations
and rechecks occupancy, ownership and spending before issue. Missing authority closes the route.

`CapacityAbsent` requires affirmative causal coverage: the trusted source resolves all possible in-flight effects through
`ThroughRevision`, including `CoveredOperation` for a reservation, for the exact target. For an initial vacancy it must
cover the whole protected slot, including legacy and external use. A later timestamp alone, missing holder, empty
names-only list, stale, failed or conflicting report, timeout, link loss or exit 75 leaves occupancy unresolved.
`Recover` only reattaches. Persist the redacted receipt before `Forget`; keep further corroboration as new observations,
not edits to the receipt. Never persist commands, credentials or raw launcher output. An owned orphan goes to Warden;
a stranger is occupancy, not an adoption or retirement candidate.

Confirmed loss fences the old generation even if a name returns. In the same transaction, link each affected outstanding
attempt to its actual result, evidence, independent effect uncertainty and recovery wake. Preserve prior results and
surviving leases; collection is separate from result arrival. Reject stale completions, new leases or attempts through
any fenced path, including ordinary request appends. A replacement inherits neither work nor leases. No automatic replay.

If the provider confirms loss after Warden sees a drain board but before the ruling commits, there is no boot left to
drain. Commit the drain ruling, refusal reason and chosen next look with the exact fence, interruption accounting and
new loss wake. Keep placement closed, clear the target and drain flag, and dispatch nothing. A replacement does not
inherit the drain.

### What the private adapter can establish

Supply `CapacityLauncher` as both observer and provider. Its `Class` is the controller's private `hosts.LoadClasses`
entry, its `Hosts` the existing launcher resolver on vermissian. Pin the same slot, class, reach, one-spot limit and
budget in `CapacityAuthority`. Use the private inventory reader with controller records and independent worker boot
bindings. The route name (`Instance.ID` in inventory) must agree with the existing list. It is **not** the provider ID,
launch operation or boot. Neither a last stdout line nor a newly discovered name supplies any of those. An unexpected
occupant, including an unresolved old launch, blocks another purchase. Unknown hourly price remains unknown. A positive
budget balance is necessary for purchase or reuse but never grants permission. Only independently authorized cleanup
can proceed on an exhausted balance; a shutdown or denial never authorizes a command.

The existing argv alone **cannot** prove safe dispatch. `Facts` must attest to the queried head (`ThroughRevision`),
the pending operation or otherwise the owning launch (`CoveredOperation`), all occupants and exact identity. An initial
covered absence is an affirmative statement about the whole slot. Coverage must exclude a delayed effect even from a
controller paused between reservation and dispatch. A missing operation record leaves that reservation charged.
The guard excludes competing Orrery dispatches. Independent manual callers share neither the journal nor its
reservation. They can still arrive after the last observation, even during a held launch. A subsequent overlap
closes placement and returns the conflict to Warden. It cannot undo or prevent that independent purchase.
The journal retains observed region and instance pairs across restart. A missing row leaves the conflict
unresolved. Wait for independent termination of foreign capacity, then reconcile the owned launch against its
operation and worker incarnation. Recheck owners and collection before retiring it. Never adopt or retire
a manual instance.

The guard's callback checks the exact latest intent, closed broker revision and both sets of owners, then rechecks the list,
private class (including argv and limit) and authenticated facts under that protection. Before purchase it checks
the name list again. Both effects recheck the current intent and owners after observation. A changed balance or hourly
quote needs fresh judgment before purchase or reuse. A controller lock, a successful command or a recent list is
no substitute. Leave these dependencies unset where unavailable; do not invent proof from the existing list.

The adapter appends the journal operation ID to the configured launch and binds retirement to the recorded
region and provider ID as well as the route. Recovery joins each regional token and instance to DescribeInstances,
including the first terminated attempt after fallback. A ready record alone cannot prove a running worker.
Partial, mismatched or unavailable history keeps the reservation charged. If terminated instances age out
before their destruction can be corroborated, restore independent evidence and keep the slot closed meanwhile.
The launcher detaches the holder after issue. On the next check it can reattach the reserved session; a live
or unreachable holder stays unresolved. A recorded exit supplies only status, operation, target and receipt time, never
output, argv or a provider error. Commit before clearing; a restart can finish that cleanup. Retire has no holder exit
to recover. A lost reply on either side of dispatch calls for corroboration, **not** another command. A retire still
listing the owned boot stays draining. If facts remain insufficient, consult the pending operation, receipt references,
fault and Warden's next look. There is no expiry of a reservation based on time, failed probes or retry count.

### Storage and injection

Migration `00240_fleet_capacity` adds only `fleet_capacity_entries` and `fleet_capacity_accounts` and their indexes and
triggers. Down discards only that capacity history. Never downgrade with live capacity. Each `entry_blob` is a private,
versioned encoding of `CapacityEntry`, including the resulting snapshot. Validate its version, links and projections
on read. Revision zero denotes no entries, **not** known vacancy. Insert the expected revision plus one; the trigger
rejects forks and gaps. Project new ruling, intent and receipt IDs only once. One ruling permits at most one intent;
one intent has at most one receipt, both linked within the slot. Account rows link attempt, result and wake from the
same request. Validate record kinds and ownership, and append every `fleet.Append` batch and account or roll back all.
Exact redelivery returns the recorded snapshot with `Inserted=false`; conflicting identities fail. Never replace rows.

Carry the outstanding look's Unix microsecond `due_usec` on every successor until consumed or superseded; NULL means
none. Only heads can be due. Reclaim in slot order, history in revision order, including unresolved legacy reservations
without a prior event. `Resume` restores ownership, fences, pending effects, collection and wakes before eligibility.
Re-arm the latest look, handle missed dues, recheck look identity on notification and resample before judgment. Failed
wake delivery does not acknowledge a wake. The clock supplies time and notifications, not a retry policy.

Tests can supply a `CapacityControl` double to Warden or build `enginehost.CapacityController` with a fake journal,
barrier, observer, provider and `CapacitySignals` (explicit time, cancellable due signal and wake sink). Cutover uses the
same `Resume`, `View` and `Apply` with the real store and broker, existing private adapter and Warden wake path. Route
transport incidents to `View` as hints only. Do not run a competing legacy effect or loss/requeue path for managed slots.
Keep unrelated fixed and legacy capacity unchanged. Missing dependencies never create defaults or new authority.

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

The daemon's `serviceInventory` factory supplies `enginehost.FleetInventory` with its service environment, open
store, clock, keeper, provider and private `fleetinventory.Lookup`. The lookup must read the already authorized
installation for **this request**: its independently bound request and immutable resolution, component and policy
pins, output ceilings, tools, devices, exact routes and existing authenticated channels. No installation means no
execution. Do not fill missing pins from a declaration, checkout, SSH discovery, heartbeat or probe reply. An
unconfigured command requires a separately authorized origin-only profile. There is no new fleet settings file.

`fleetinventory.Production` checks the current host address and class template against those pins, reads machine
pools and the service's `$XDG_STATE_HOME/orrery/orrery.db` (otherwise `$HOME/.local/state/orrery/orrery.db`),
and joins outstanding grants, leases and operator holds. The broker checks Warden holds and allocations. Only
verified, open, guarded spot occupancy can supply a launched worker. The route selector fences private mapping
changes; it does not carry an address or confer trust. Resolve the committed placement and unreleased attempt again
for `BeforeUse` and transport `Current`. Return safe reasons to the board when readings or prerequisites are missing.

`enginehost.FleetProbe` reads current private facts and checks readiness around each live observation. The candidate
selects endpoints but cannot supply authority. `Constraints.ProbeRoute` checks the exact route, roles, locality, private reach and membership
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

Migration `00243_fleet_signals` adds side tables only. Use the R1 journal and its ownership checks for real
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
(UUID, utilization percent, total and used MiB). Linux nodes also read each PCI function in
`/sys/bus/pci/drivers/amdgpu` once. The node uses `gpu_busy_percent`, `mem_info_vram_total` and
`mem_info_vram_used` for both admission totals and per-device samples. VRAM values are bytes.
GTT and visible VRAM are excluded from the sum. Incomplete readings remain visible in the sample
and contribute no capacity to admission. A matching typed sample can carry device and shared-heap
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
## Private granted-attempt transport (dormant)

`internal/fleettransport` executes **one already granted attempt** when called explicitly. Nothing connects it to
live dispatch. Packaging does not advertise an executor, change the node transport, open a listener, grant reach,
change fleet settings or authorize a retry. Missing trusted inputs or an unavailable adapter mean refusal, not
execution on the controller or fallback to another route.

- `NewExecutor(ExecutorConfig)` binds the journal controller to the real binder, checker, source builder, checked
  routes, private intent store and verified returns. Supply the journal, current private authority, bootstrap busy
  binding, a private durable directory and pinned executables. Call `Execute` with the original binding, grant,
  selected route, explicit source inputs and optional observer. Neither the executable location nor authority comes
  from the project. A disconnect ends the subscription, not destination ownership.
- Pin the installed standalone Linux `orrery-fleet-worker` by SHA-256 and version independently of the project.
  The only command is `fleet-stdio`. It requires the sealed running image on fd 3 and a connected Unix stream on
  fd 4. On a local route set `ExecutorConfig.Owner` to the existing destination handoff. The older `LocalSession`
  adapter is mutually exclusive, not a fallback. On SSH the fixed bootstrap verifies the private installation (or
  sealed cold transfer), connects **on the destination** and execs in place. No socket forwarding, new trust,
  project launcher, agent forwarding, remote node or TCP service. A missing or different owner fails the dial.
- On the trusted worker only, construct `NewOwnerFactory()` and call it with the **service** context and
  `WorkerConfig`. The private root for SSH is `~/.local/state/orrery/fleet-owner`, physical, owned and mode 0700.
  An exclusive lock on its `owner` directory protects recovery and publication of one `NewWorker` across sessions.
  The local socket pair or the private `owner/session` Unix socket is never mounted into a job. Before `Ready` the
  SSH owner checks the connecting UID and the actual sealed peer executable after exec. The bootstrap supplies a
  fenced `Inspect` and a comparison digest of the endpoint and grant records, not grant authority or policy.
- Supply `DestinationAuthority` with a clock, independently authenticated local sample, private site policy,
  journal and lookup of the authorized occurrence and transfer pin. Never populate lookup from the stream. Check
  the exact current lease, attempt, worker, reach, tool, inputs and output rules again on requests. New work also
  requires an active unexpired grant, eligibility and current pins. Missing facts close access. Provision the pinned
  isolation runner and locked export outside the checkout; verify lock, runner and closure even on reuse. Only the
  measured read-only generation can be shared by project, trust domain and closure. All writable caches are private.
- For recovery, restore both private roots and the journal; enumerate `Pending` (includes tombstones), inspect
  `ReadReceipt` and match history by request, attempt and incarnation. `Reconcile` reconnects and resumes verified
  custody; `Cancel` explicitly stops pending or running work. Do not resubmit, hand-delete a spool or free a lease
  because the link died. Keep unreachable residue until cleanup or verified destruction; refer uncertain effects to
  Warden. Report only redacted progress, typed status, identities, measurements and receipt digests, never raw logs,
  dumps, paths or private inputs. Use `ReadResult` and `OpenResult` for committed returns only.

### Stdio v1

`proto/orrery/fleettransport/v1/transport.proto` is a separate Go-to-Go protocol, not a service, node `Work` or
nested opaque payload. Each direction carries a sequence of `Frame`s: four-byte unsigned big-endian payload length
(1 through 4 MiB inclusive), then exactly that many bytes of deterministic Go protobuf. Version must equal 1. One
writer per direction. `ReadFrame` bounds the length before allocation; `WriteFrame` validates before writing. A
partial prefix or body, noncanonical encoding (including merged or competing operations), absent operation, unknown
field even in a shared nested message, unknown enum number or incompatible version ends the link. Do not scan for
another frame. EOF between frames ends the session, **not** the command. Never log frames, raw errors or payloads.

The controller opens an existing authenticated worker route. Before any work data, `Hello` carries a fresh challenge;
`Ready` echoes it with the measured helper, runner and machine incarnation. Neither frame has a fence. Compare to
independent current observations and private pins; the echo alone does not authenticate a worker. Repeat on every
connection. All other frames have the identical `Fence`: opaque request, board ID and generation (present even at
zero), grant ruling, grant, lease record, holder, attempt, machine and incarnation, and manifest SHA-256. No repository
keys, addresses, credentials, private roots, service configuration or journal travel. The endpoint must check direction,
phase, required fields, identities, current authority and content even after successful decoding. A `Refusal` carries
a typed reason only; a malformed or unauthenticated session can just close.

1. `Prepare` binds the manifest. `ManifestSHA256` hashes its deterministic protobuf bytes (no length prefix), not the
   R1 digest of all repository inputs. Include exact pins, origin restriction, literal argv, tree, regular files with
   Git modes and OIDs, optional requested base and merge base with approved comparison objects, ordered edits including
   deletion, portable inputs, opaque origin-local input IDs, installed tree digest, expected tool closure, cache scope,
   output paths, aggregate limit, delivery and dump rules, selected devices and lease expiry when set. A missing limit
   is not a zero allowance. Files below the selected tree use literal relative paths; R1 lock paths stay repository
   relative. Hashes use lowercase hex SHA-256; Git OIDs retain the repository's object format.
2. Wait for durable staging `Status` before `Upload`. Chunk offsets are byte positions from zero in one declared blob
   identified by digest. Send contiguous bytes once per digest; empty blobs need no chunk. Reject gaps, excess, bad
   lengths, hash conflicts and incomplete membership. `Launch` seals the upload and requests a single launch, not a
   shell. The supervisor reports `Status` through provisioning, running and collection. A repeated command can report
   the existing state, never create a second scope.
3. `Inspect` requests current status and any retained terminal receipt. `Resume` subscribes from the next verified
   byte of each redacted stream. `Progress` offsets count **redacted** bytes per channel; `Pulse` carries scoped R1
   readings. Missing measurements remain absent, distinct from measured zero. Reopen from durable offsets, not the
   last send. `Receipt` binds final stream hashes and lengths, actual source, base, closure, status, measurements and
   permitted artifact evidence to the fence. `ReceiptSHA256` hashes the deterministic **whole receipt Frame** without
   its prefix. Exit 75, for example, is a process status, not a transport error.
4. `Collect` names that receipt, a returnable digest and offset. `Download` ends at the independently checked size.
   Validate both directions including cumulative limits and paths. Never send local-only bytes even via diagnostics.
   Redact before spooling and check again before presentation; refuse unsafe exact reports rather than rewrite them.
   `Acknowledge` cites the committed result ID or an explicitly authorized discard of an unpublishable return.
   `Collected` echoes the durable disposition. `Cleanup` requests disposal; `Cleaned` proves it, not merely receipt
   of the request. Persist those answers outside transient storage for repeated queries.

### Composition and custody

These are the adapter entry signatures for independent implementations. The interfaces and local inputs live in
`internal/fleettransport/contract.go`; the constructors below implement the boundaries used by the dormant assembly.
Both sides take injected `Hooks` for time and signal-driven
phase barriers. Never treat a barrier, clock reading or timeout as proof of progress, exit, cleanup or loss.

| Adapter boundary | Inputs and responsibility |
| --- | --- |
| `NewBuilder(SourceConfig) Builder`, `NewInstaller() Installer` | Controller uses `fleet.LocalBinder.Revalidate` and `fleet.LocalResolver` implementing `fleet.Snapshotter`. Approve each use of every blob, mode and comparison object, including both revisions, metadata and explicit changes. No ambient delta, installed-ref code or history pack. Refuse an inexact Git comparison. Controller closes `Blobs` and readers. Installer verifies the complete set in the fresh owned root; resolve site-bound inputs only at the authenticated origin. |
| `NewTools(Hooks) Tools`, `NewRuntime(Hooks) Runtime` | Worker `Policy` supplies locked provisioning, independent expected closure, entry, runner, environment, device mapping and trust domain. Verify cold or reused tools before project code. Isolate argv, mounts, network, secrets and devices; own attempt caches or isolate shared caches by project, trust domain and tool pins. Reserve a unique scope before launch, drain guarded pipes, observe descendants and persist exit. |
| `NewEgress() Egress`, `NewResultStore(privateRoot string) ResultStore` | Worker opens a private `Spool` for redaction, live replay, sealing and collection. Controller `Import` verifies before forwarding observations or sealing immutable `Staged` evidence. Close drops handles, not durable data. Reclaim only uncommitted owned sets under exclusion with publishers; never delete committed or uncertain evidence. |
| `NewSupervisor(WorkerConfig) Supervisor`, `NewStdio(WorkerAuthority, Supervisor) Stdio` | Session validates identity and operations. Destination supervisor, independent of the session, holds `State[Ownership]`, busy marker, workspace, upload and return spools and process scope. Recover before serving. Local policy and authority never come from a manifest. |
| `NewLinker(LinkConfig) Linker` | Recheck exact private endpoint, worker role, origin, helper integrity and freshness on local or existing SSH reach. No forwarding or project executable. `Bootstrap` owns any temporary helper by fence until verified cleanup. Controller closes the duplex link; this reaps only session resources. |
| `NewController(ControllerConfig) Controller` | Compose `fleet.Journal`, binder, `fleet.Checker`, private authority, destruction verifier, intent state, builder, linker and result store. Check the selected `fleet.Candidate` without counting this holder twice or hiding other reservations. Only Warden supplies the grant and later release ruling. |

### Fences, interruption and restart

- `Execute` checks the immutable binding and current board, ruling, lease, holder, grant, attempt and incarnation in
  journal order. Save `Intent` **before bootstrap or any remote effect**. Each side owns a separate private durable
  `State` keyed by request and attempt, with revision-checked updates, no replacement of a fence, and terminal
  tombstones. The worker records exclusive ownership before mutation, acquires persistent busy protection before
  staging and retains it across disconnects through collection and safe disposal. Persist the scope before `Start`.
- Losing a reply, even before the first acknowledgment, leaves possible effects. `Reconcile` rereads history and
  authenticated destination state, never calls `Launch`. Distinguish proven never-started, matching live, exited and
  unknown by actual scope and durable records. Reattach or collect without replay. `Cancel` persists a request, fences
  pending launch, stops and drains only matching descendants and reconciles an exit race. Context cancellation or
  session loss alone proves neither cancellation nor completion. For an active grant the destination requires
  durable cancellation intent; closing a helper or losing SSH only detaches that observer.
- On explicit stop, request QUIT only for a declared dump permitted by both policies. Signal sandbox members
  through pidfds after rechecking the reserved cgroup and its membership. Allow the holder grace, then TERM,
  another grace and descriptor-scoped `cgroup.kill` if needed. Without permission skip QUIT. A named dump wins;
  for one unambiguous returning target with public streams, quarantine post-QUIT stderr as a fallback. Never
  truncate it to fit or stream a raw stack. Drain, redact, enforce the aggregate cap and seal evidence before
  publication. Only a verified commit or authorized discard permits removal of the uncollected spool.
- Contact can succeed before `Prepare` reaches the worker. With no ownership, `Inspect` reports `NOT_STARTED`
  without reserving the attempt. An authorized `Cancel` or `Cleanup` must win the same fenced ownership creation
  as `Prepare` before replying. It records a terminal tombstone with no manifest, workspace, scope, busy marker or
  collection. This bars delayed work and preserves the same `Cleaned` receipt across lost replies and restart.
  The controller still requests and verifies that receipt and disposes of bootstrap before clearing residue.
- Recheck ownership and pins before publication. Append result, readings and immutable evidence references in one
  expected-sequence journal batch. A lost append reply requires reading that exact commit before acknowledgment,
  reclamation or `ReadResult`/`OpenResult`. `ReadReceipt` exposes safe status separately. Supersession fences late
  publication and release, not responsibility for residue. Never acknowledge success for a discarded result.
- On success, failure, cancellation or restart, preserve an uncollected return until disposition. Remove only owned
  transient data after proving the scope empty, then release busy protection and persist cleanup proof. Reconcile lost
  acknowledgments by identity. Retain inaccessible residue for that incarnation until verified cleanup including
  bootstrap or independent authenticated destruction evidence. A missing link or stale listing is not evidence.
  `Settle` requires the matching **current** Warden release ruling and expected head, never a cleanup report alone.
  Report unresolved effects to Warden; the transport makes no placement, replay or retry decisions.

### Reviewed placement checkpoint

- Reviewed work carries a `ReviewedSelector` that only a successful reopen makes authorized. Work without one is ordinary
  and unchanged. Reviewed work runs only on the managed transport. On an ordinary launch, a non-managed course or a
  historical holder it is refused before any launch, start, transfer or accepted result, and so is a reviewed checkpoint
  with no live attempt (`ErrReviewedAuthority`).
- A new reviewed attempt is checkpointed after its placement is validated and before its grant is consumed or anything is
  staged. The check compares the selector's request, generation and approved argv with the attempt. A refused checkpoint,
  an unauthorized selector, incomplete ports or a substituted selector returns before any start. Each newly selected
  attempt gets one checkpoint and one grant consumption.
- The checkpoint is durable before `BeforeStart`. A crash between the two leaves a checkpoint with no grant consumed and
  no attempt. Restart refuses it and returns it to recovery judgment, which may reoffer. Nothing replays that window.
- A reattached reviewed attempt is compared with its durable identity through `Resume`, then observed. It is not
  checkpointed again, consumed or started.
- Composition: origin's proof store supplies `ReviewedPorts` through `FleetAdapters.Reviewed`, and sets `gateRun.reviewed`
  for reviewed proof work. The pre-main base has no reviewed producer, so reviewed refusal is exercised by tests alone.

### Reviewed material layout and ownership

- The wire carries only `ReviewedExchange`: the source blob, the reporter's request blob, the approved outputs and the
  transfer commitment, through the existing manifest digest and chunk protocol. Nothing new is serialized. An absent
  exchange is a legacy manifest and unchanged.
- Two requests, never one. The **Warden request** is the exact approved `FleetRequest` (`ReviewedRequest.Message`). It is
  authority: `Authorize` compares it byte for byte with the grant and checks the fence's request and attempt. It is never
  written to a blob and never reaches the reporter. The **reporter request** is the canonical private recipe JSON
  (`ReviewedRequest.Recipe`, the `proof.RecipeRequest` the reporter reads from stdin). It is the exchange's request blob,
  and the reporter reads only that blob.
- The recipe must be canonical JSON (no insignificant whitespace) and name destination sandbox paths only: `root`,
  `artifacts` and `pin.repository` are logical relative paths. Absolute or escaping host paths are refused before any
  blob is built. The shape is checked; the recipe's contents are never interpreted by the transport.
- The source is a canonical JSON tree: a reviewed revision and regular files in strictly ascending path order, each with
  mode, digest and size. The transfer commitment hashes only the version, the source blob, the recipe blob and the
  approved outputs (wire fields). The Warden request, candidate, proof, deployment, tool, reporter, selection, attempt,
  output mappings and bounds never enter it, so the permission cannot circularly feed the commitment it authorizes.
- The independently derived `ReviewedPermission` binds the transfer commitment, proof, deployment, tool, candidate,
  attempt ID, reporter digest, selection digest, and `ReviewedOutputsDigest`. That digest commits to each output's
  private member and its `MaxBytes` bound; private members and bounds never cross the wire. `Matches` requires equality
  on all of them.
- The origin owns the reviewed source, the approved recipe, the Warden request and the private approval projection
  (`ReviewedScope`, `orrery-reviewed-scope/1`). The projection holds digests, logical identities, the reviewed and
  candidate revisions as separate commits, the proof and deployment generations, the closure, the reporter, selection and
  mapping digests and the approved output paths. It holds no raw request or recipe bytes, local paths, secrets or
  callbacks. Its command is the ordinary authenticated scope.
- Each destination derives its own projection and permission. `ReviewedScopeVerifier` accepts bytes only when they equal
  its independent derivation. `VerifiedReviewedScope.Permission` refuses any transfer transcript other than the one
  approved, and takes the attempt from the authenticated command fence. The `ReviewedPermission` is produced locally and
  never trusted from the peer.
- The destination owns the installed layout. `Installed.Reports` is the reporter root. `ReviewedLayout` names a result
  file and a member directory beneath it, and must not overlap. Each approved output maps to a private member inside the
  layout. Only the approved output paths leave the destination.
- The binding gate is `Authorize`: a complete binding, a grant request byte-identical to the approved Warden request, a
  fence naming the approved request and attempt, and a permission that matches. Any failure refuses before a blob is read
  or a launch is attempted. `ReadReviewedBlob` verifies size and digest before any byte is used.
- Zero values are ordinary work. `Execution.Reviewed`, `Access.Reviewed` and `Installed.Reviewed` are nil for ordinary
  work. `PermitReviewed` returns the zero permission, `present` false and no error for ordinary work, and
  `CheckReviewedInstall` returns nil. Reviewed work with no permission (`present` false) or a present zero-value
  permission is refused with `ErrReviewedPermission`, and the zero permission is returned with it. A nil permitter, a
  nil permission or an incomplete binding never authorizes anything. `Matches` compares one present permission field by
  field with one binding; `Authorize` is the gate that also requires the grant request and fence to match the approved
  request and attempt before it calls `Matches`. Production execution is left to the consumers that own the launch.
- Known limits: the recipe's shape is checked, not its meaning, so the producer must map host paths to sandbox paths
  before the blob is built. The reporter digest and selection digest are checked for shape only. Nothing here starts a
  launch or reads a live authority.

## Private service installation

The daemon receives authorized host and repository bindings, installed component pins, an authenticated source
builder for each binding and a request lookup from the trusted installation. That lookup supplies permitted reach,
endpoint identities, authenticated channels, local transport policy and disclosure limits. Recheck these against
the current grant before use. The connected handoff must reach the same checked owner. Restore broker occupancy
and reconcile private intents before publishing command service.

The destination service owns the protected root across work sessions. Recover its supervisor before publishing
status or accepting a handoff. Each status read compares the current authenticated peer and recovered owner with
independent local pins. Each effect requires fresh destination-local journal, intent, identity and policy checks.
Disconnecting a subscriber leaves custody with the owner. Missing or changed authority yields a diagnostic and
no usable binding.

Heartbeats, inventory samples, measured components and provider observations describe current conditions.
They cannot grant access. Provider effects require the private slot journal, verified observations and a single-use launcher claim,
with independent verification of destruction. Exercise approval and proof inputs are separately installed and
optional for ordinary commands. These contracts install no credentials, owners or provider access. Managed
executor construction refuses until the binder and authenticated source resolver are wired through.

### Running the destination owner

Run `fleetinstall.WorkerInstallation.Recover` under the lifetime of the authorized worker service.
Supply a physical mode-0700 private root (for SSH, `~/.local/state/orrery/fleet-owner`), a live local probe,
the clock, site policy and an independent installation reader and sampler. Pin machine incarnation, kernel
boot, mapping, helper, isolation runner, capabilities and policy. Provision the offline export, delegated
cgroup scope, private cache and working space before service startup. Keep these bindings and the ownership
records, markers and receipts outside job mounts. Recovery locks the root and reopens ownership before the
service exposes status or accepts a session. Leave a failed recovery unavailable and preserve its files.

The fixed remote node stays read-only while offline or recovering. The service uses its installed
`OpenController` and pinned service identity to retry authentication on existing reach. Heartbeats only
read current authentication and local measurements. They never dial, exchange grant evidence or start
recovery. After exclusive recovery, link loss withdraws execution support while the same owner retains
the root lock, unresolved attempts and busy markers. Reconnecting to the same controller with matching
local pins restores availability. Each operation still needs fresh evidence for its exact grant. A changed
controller, machine or installation cannot take over. On restart, reopen the existing root and reconcile
durable custody before accepting new work.

The loopback fixed-service test uses the relay, journal, bootstrap marker and local owner handshake.
It supplies synthetic WhoIs, deployment, runtime and site data. It cannot establish the availability of
those inputs on a deployed machine.
The controller form never starts an owner.
Run the same destination service independently on authorized agentless capacity without installing a node.
For a local handoff use `Destination.BindOwner`. For SSH use `fleetinstall.BindSSH` with the authorized
inventory endpoint and its probe. The strict SSH client reads status and acquires bootstrap protection on
the same private destination socket before the sealed helper transfer. The owner verifies the bootstrap
lock at handoff. A distinct attempt marker remains through collection. Bootstrap release requires the
matching durable cleanup receipt.

### Spot owner bootstrap and recovery

The private launcher on vermissian makes the **only trust-on-first-use connection**. An attacker
who intercepts that connection can become the trusted endpoint. Provider ownership checks cannot
detect a false key accepted then. There is no independent console or guest attestation.

On vermissian, `LauncherPin` reads the protected operation's final launched and ready events and
the single exact entry in `ec2-fleet/known_hosts`. Keep its persistent binding directory private
and separate from project files. Bind the operation, region, instance, generation, machine,
incarnation, name and key there before publishing the scoped response. The vermissian origin
uses that local service. The gnomon origin receives the same response through authenticated
service reach. Neither needs the launcher credentials, operation tokens or other host mappings.
Both origins initiate SSH directly to the authorized destination. Neither forwards credentials,
enrolls an EC2 node or runs work on the controller.

Supply `SpotAuthority` from the protected capacity snapshot, authorized region and service deployment,
fresh independent provider observation and launcher service. Use `SpotRoute.Resolve` with the private
deployment and runtime readers. Keep the returned pin resolver on execution, probe, owner and cleanup
sessions. Each client ignores ambient SSH configuration and alternate key sources, disables connection
sharing and forwarding, and accepts only the scoped launcher key. A missing or changed pin, reused
identity, unverified ownership or stale measurement fences the route. Report the refusal to Warden.
Never rotate a stored key during reconnect. Reconcile the original operation and its residue first.

The controller creates a fresh `SpotSigner` for the full fence and retains its signing key. Send only
its public binding on the authenticated origin service. Use `SpotRoute.Bootstrap` over pinned SSH to
the private `orrery-fleet-owner-bootstrap` handler. The destination service calls `BootstrapSpot`
with its own live service proof, root, site restrictions, probe and installed measurement. It checks
the binding, recovers the exclusive owner and acknowledges before work. The service lifetime must
outlive the SSH subscriber. Restore the same root and durable launcher records on restart, authenticate
a fresh controller session and reconcile the old scope before retry. Keep bootstrap and attempt busy
custody through collection and verified cleanup. Inaccessible residue stays outstanding until cleanup
or independently verified destruction. Fixed owners have separate bindings and lifetimes.

### First fixed installation

Before either site has a published binding, register `Relay.RegisterInstallation` for the configured
worker and call `hostrelay.InstallFixed` from that worker. Use the existing relay address and private
service secret. Resolve each configured endpoint's stable ID independently and retain it across reconnects.
Supply fresh local observations of the verified installed release, service role, machine incarnation,
boot and permitted equipment. The controller supplies the protected deployment generation and derives
the destination commitment from current policy. Local output paths stay local.

The private owner route reserves the separate `install` purpose. Each connection checks both socket
addresses through WhoIs, the configured names, stable untagged devices and common login. Reciprocal
proofs cover both fresh nonces, the socket pair, release and protocol versions. Each authenticated
message binds the previous exchange. Only installation measurements, the deployment commitment and
confirmations cross this channel. There is no session forwarding, journal access, project installation,
tool preparation, work request or worker activation. Ordinary owner operations still require the
published binding. Peers without this capability retain their ordinary control and recovery paths.

Cancel the registration lifetime to withdraw the service. A change before confirmation aborts the
exchange. At publication, recheck local authority and fence rotation atomically in `Publish` and
`Complete`. Publish a complete local generation or leave it unavailable. Loss after confirmation can
mean the worker published but the receipt was lost. Reconcile durable state at both ends before retry,
treat the same committed generation idempotently and refuse stale or contradictory records. Never
replay a receipt. Reconnect with fresh proofs and measurements before opening managed readers.

### Independent controller reads

The private installation must supply a controller-authenticated `ControllerLink` over existing authorized
reach. Its `Peer` reports the current pinned controller without dialing. Each `Exchange` provides a fresh
connected duplex stream paired with `JournalController.ServeOwnerRead` on the ordinary managed controller.
Both ends obtain the peer binding from the authenticated transport. Never open a listener or forward a
credential to provide this. The controller reads the private intent and journal for the fenced occurrence,
checks current reach against the authenticated worker, and returns the decision with a fresh challenge.
The worker checks it against its own measurement and policy for each operation. A challenge alone proves
no identity. Neither the helper stream nor the shared node relay can supply this authority.

The node flags in `cmd/orrery/node.go` provide a shared relay secret or a local sessions socket.
For fixed workers, the installed service opens the controller link at the configured relay address
using the same secret file as the forwarder. Only the authenticated private exchange carries the
journal read. The local sessions socket cannot provide this authority.
The controller registers each authorized worker on its existing relay against the restored managed
executor. Without the installed peer bindings, local services and managed executor, the node stays
read-only. The SSH bootstrap in `internal/fleettransport/ssh.go` retains independent authentication.

The managed controller assembly point is `OpenFleetRuntime` with the deployed fixed peers.
On the remote node, `serveNode` calls `NewWorkerServices` before constructing the executor.
The controller form bypasses this step. The hostname, controller, relay and secret file come from
the running service. Private installation records live in `fleet-worker` under the node state
directory. Use a physical mode-0700 directory outside project mounts and private regular files.

* `fixed.json` contains the measured `Binding` (both machines and service identities), the
  local `Deployment`, independently derived restrictions and the authenticated commitment.
  The full project list, private paths and controller limits stay on the controller. Older
  installations with a complete local `Policy` still verify both component hashes and require
  their original binding. The node checks machine, boot and mapping again before use.
* `release.json` is the verified `RuntimeRelease` for this installation. Its output must be
  the immutable output containing the running node. The node verifies the descriptor, commit,
  helper and isolation runner against the release and installed pins.
* `site-<sha256>.json`, keyed by the lowercase SHA-256 of the request ID, holds the locally
  approved `SiteWork` for that occurrence and route. The node supplies the current deployment
  policy and verified provisioner. It rebuilds the site restrictions from that approval on use.
  Neither a grant nor an incoming export can supply a missing approval.

Missing deployment or release authority leaves ordinary reports, updates and forwarding available.
The next service start reconstructs a missing or interrupted installation from its original sources.
The owner reopens its existing state under the same private directory before publishing readiness.
On link loss it keeps custody and withdraws readiness. Reconnection rechecks the secret file,
socket identities, protocols and pinned deployment without replaying work.

For agentless workers, `fleetinstall.SpotExchanges` opens a separate SSH session from the authorized
origin for each read. The literal command runs `~/.local/libexec/orrery-fleet-owner-read`. Its only
job is to hand the connected stdio to the private destination service for `fleetinstall.SpotController`.
The destination requests one fenced read and acknowledges receipt before the origin reaps SSH. Work
stdio, owner status and bootstrap markers use their own sessions. Losing a subscriber grants no
cancellation, retry or cleanup authority. On control loss, reauthenticate and serve a fresh session.
Discard the old challenge and response. Service cancellation interrupts outstanding exchanges.

For delegated reads, use `RelaySpotRead` between `SpotRoute.Exchanges` and `SpotSigner.ServeSession` over
the existing authenticated service connection. The SSH login alone grants no journal authority.
Each signed reply covers the destination challenge, full bootstrap binding, fence and journal answer.
The destination uses the verifier installed during bootstrap. It accepts no key from a read. Revoke
the connection proof on loss of service authority, even if it later returns.

Synthetic handoffs do not establish deployment. The private service installation must supply independent
proof for the actual connection, controller process, destination service, origin reach and provider
incarnation at both ends. Signal revocation even on transient changes. An SSH alias, host check or
journal message alone cannot supply these proofs. External availability is unverified.

After a disconnect restore the same roots, service identity and private link. Reopen the original controller
journal and intent store, then reconcile the pending key against the recovered owner. Observe an existing
scope or recover its receipt. Keep unresolved ownership and busy protection when authentication or the link
fails. A restart, heartbeat or failed read never authorizes a second launch or a release.

### Private service derivation

These Go ports describe assembly only. No flag selects them. Each producer supplies a constructor to
the service that owns its lifetime. Construction binds readers without dialing, measuring, preparing
exports, entering a provider guard or starting an owner. A missing reader confers no authority.

| Producer and handoff | Verification at use |
| --- | --- |
| Controller deployment reader supplies `fleetinstall.EndpointSource` from deployed hosts, pools, class reach and service pins. | The route resolver compares the permitted endpoint with the authenticated connection. `Routes` compares principal, service protocol (SSH process for agentless reach) and revision, machine incarnation, mapping, boot, devices and resources around each owner read. |
| Fixed relay supplies `ServeExchanges` in orreryd and `OpenController` in the remote node. The agentless service supplies the same pair over authorized SSH reach. | Both ends verify the actual connection and service boundary on reconnect. Fixed admission retains WhoIs, login, untagged device, configured address and secret checks. SSH requires independent provider incarnation and host authentication. Each read pairs `ServeOwnerRead` with `ControllerSource`. |
| Destination measurement adapter supplies `Measurement` to `LocalServices.Worker`. The controller reader independently pins equipment before project contact. | `WorkerInstallation.Recover` binds the protected root and rechecks installation and probe against fresh local samples. The destination's own `Site.Current` applies local restrictions and device mapping on every authorization. Controller policy cannot supply this port. |
| Release adapter supplies `VerifyRuntime` from the durable release commit and immutable installed package descriptor. | Check helper, isolation runner, runtime dependencies and component digests against approved artifacts at installation and on revalidation. A received image cannot establish its own expected digest. |
| Controller work adapter supplies `deriveWork` in orreryd. It joins the authenticated origin, immutable job, repository, commits, accepted release and exact selection. | Rebuild private snapshots for `FleetOrigins`, inventory `Lookup`, source builder and `ResolveRoute` from the same provenance. Pin the actual policy and catalog. Recheck disclosure per material, limiting base, edits, outputs, redaction and local-only data to the intersection of approvals. Exclude history, secrets and game material. |
| Locked build adapter supplies `Exports.Prepare` under existing isolated build authority. | Pin entry, lock, expected closure and revision outside the checkout. `Deliver` checks the current grant, endpoint and disclosure before transfer. Destination verifies the closure again and supplies local `ToolConfig` paths and private attempt cache. |
| Protected spot adapter in orreryd supplies `capacityInputs` to `deriveInstallation`. | The private installation binds the configured vermissian launcher, independent inventory and EC2 evidence to the same journal slot. Only the winning intent may issue. Explicit `unavailable` carries the diagnostic and strips operational ports while retaining slot identity for `Protect`. Missing inputs alone still fail strict binding. |

#### Restricted fixed relay exchange

`hostrelay.Relay.ServeExchanges` registers a worker on the existing relay listener for the
service lifetime. The sessions forwarder refuses the reserved method and path before dialing.
A direct request still needs socket WhoIs admission and the fleet secret. Host and session
headers cannot select a worker. `hostrelay.OpenController` checks the controller before
proving possession of the secret and holds a live connection for peer checks. Each owner read opens a
fresh connection to that same configured relay and carries one JSON request and reply
between `ControllerSource` and `ServeOwnerRead`.

The fixed trust unit is the configured machine running installed Orrery. Each side checks the
actual socket with WhoIs, the configured peer address, matching login, untagged devices and stable
IDs. The private upgrade uses the fleet secret as a key without sending it in a request header.
Both sides contribute random challenges. Separate HMAC-SHA256 proofs for the journal, owner and
acceptance cover those challenges, both TCP endpoints, the link or read purpose, protocol versions
and both private machine and service bindings. Each side compares its own expectations, including
the service revisions. A different socket, replay or changed deployment cannot reuse an exchange.
Cancellation interrupts the stream. Each reconnect repeats admission and the proofs.

The node uses the distinct authenticated `services` purpose on its outbound control socket.
`WorkerService.Open` serves independent HTTP/2 streams on that socket. `Relay.Worker` selects
the authenticated session by configured binding. Only fixed probe modes, recovered owner status,
fenced bootstrap controls, site restrictions, export receipt and the installed build handler are
available. The worker reconstructs probe arguments locally. Staging requires the existing busy
marker and current journal authorization. It checks authorization again before accepting the
exchange as complete. A missing build handler refuses production. No service opens a network port.

This authenticates a service within the machine boundary. It makes no claim to distinguish processes
with access to the same credentials on that machine. Keep the owner root, service configuration and
secret outside project mounts. The isolation runner clears the environment and unshares the network
and PID namespaces. The generic forwarder also rejects the private path and method before dialing.
Never use a session claim or heartbeat as proof. A lost reply gives no permission to repeat an effect.

#### Service assembly

Pass the same `*fleetinstall.Routes` from the derived owner to cutover as `Owner` and to
`FleetTransportFactory` as `ExecutorConfig.BootstrapBusy`. Resolve every full fence against the
current journal, intent, grant and permitted path, including on release. Use the channel from
`Destination.BindOwner` for local custody or `BindSSH` for remote custody. SSH handoff stays in the
sealed helper. The owner verifies the marker and cleanup receipt. Never route by the last selected host.

The service context owns exchanges and recovery. Cancellation interrupts pending reads and closes
streams. Session cancellation detaches only that subscriber. Reauthenticate on each reconnect and
invalidate outstanding bindings on process, deployment, component, policy or endpoint rotation.
Rebuild from fresh independent sources before reuse. Publish only recovered owners with matching pins.
On the controller, restore the single broker, protect the slot and reconcile private intents before
resuming drivers. Keep ambiguous effects fenced through recovery. A closed spot route leaves fixed
services available and grants no permission to launch.

### Private installation measurement

Use one `fleetinstall.ServiceReader` per already authenticated session. Supply the current private
deployment for the selector, including eligible workload reach, service revision, installed component
pins, equipment and the workload's granted render nodes. Supply `Authenticate` independently from the
fixed device session or verified SSH peer and provider identity. It must identify the fixed protocol
or independently verified SSH process, stable principal, installation or instance incarnation, role and route on that very session. Never derive
these from a heartbeat, probe reply, checkout or SSH alias. A controller, an ineligible route, a launched
node or a disagreement with deployment stops before either measurement.

Use `Endpoint` as the controller's `EndpointSource` before project contact. On the destination pass the
same result of `Bind` to both measurement and probe ports of `LocalServices`. Supply `Runtime` from the
independent installed release verifier. Attach custody separately on the authenticated route. Retain the
derived device map when joining local site policy. The controller and destination each need their own
protected, durable, owner-only directory and the same deployment facts for the binding.

The protected service runs the fixed installation read. In a separate read the execution scope supplies
fresh inventory with a distinct sample ID. Linux machine and boot must match. Only granted DRM render
character devices inside the equipment scope can bind. Join their major and minor numbers to the same
Vulkan hardware block as the UUID and ICD. Unsupported or ambiguous devices leave the binding unavailable.
A CPU-only workload receives no device nodes. The ordinary inventory probe provides effective limits,
shared heaps and missing counters. Every worker sample repeats both reads and checks the installed runtime.

The mapping digest covers deployment, service identity, reach, pins, resources, machine incarnation,
boot and selected hardware. Each service retains the first verified identity per selector and revision.
A restart must reproduce it. On mismatch or lost authentication treat ownership as uncertain. Use
`LastKnown` only for private reconciliation. Never overwrite or delete the record to admit a replacement.
Verify the deployment and rotate the service revision after a confirmed change. For stale or missing reads
check clock agreement, cgroup visibility, DRM access and Vulkan driver support in both scopes. For a torn
record reconcile the prior occupant before issuing a new revision. Report only the failure category
publicly. Keep records, node paths, raw probe replies and peer identifiers out of logs and tracked files.

### Private Linux runtime provenance

The Linux default output includes the standalone worker, `libexec/orrery/bwrap` and its Nix loader and library
closure. After fixup, `share/orrery/fleet-runtime` records the format version, Nix system, worker protocol, release
commit and final worker and runner SHA-256 digests. Dirty builds lack a release commit and cannot authorize work.
Darwin has no execution runtime.

Supply `RuntimeReader.Deployment` from authenticated deployment state naming the canonical immutable output.
Supply `Release` separately from the accepted release record binding that output and its trusted Nix closure to
the commit and descriptor SHA-256. Install the complete verified closure on each destination. Never derive the
record from the installed descriptor, the running build, a project, PATH or transferred bytes. Use `Verify` for
controller preparation and `RuntimeMeasurement` around the local site measurement for recovery and revalidation.
The release commit versions both executable pins. Site policy and capabilities remain independently measured.
Transport seals the measured standalone worker before execution and checks the local runner again at launch.

Missing approval, an incompatible platform, descriptor or protocol, or changed pins make the peer unavailable.
Restore a matching approved deployment and revalidate the owner before advertising execution again. Do not
downgrade, substitute a host tool, replay ambiguous work or route work to the controller.

### Ordinary work and installation provenance

Supply `ReleasePolicy.Derive` to the controller assembly. Its protected deployment reader names the runtime
commit separately from each project's declaration. The job reader must reconstruct the authorized occurrence
and disclosure scope from private work state. A request ID, a checkout or a project declaration alone grants
nothing. The origin reader must authenticate the same host used by the work authority. The deployment binds
its machine incarnation, boot and mapping to one repository and canonical Git common directory.

For an installed declaration, record the agreement version, plan, change, repository, and shipped commit.
For a repo-local release, pin the command name and position. Its successful check must match the recorded
operation and commit after the final candidate. A missing tag or a candidate alone proves nothing. For a
tagged release, pin the unique release tag and verify its peeled commit. The store checks membership and
shipment in one delivery snapshot. If a newer plan retains an earlier shipment, the original and current
plans must agree on the change, its authorization version and plan, and its released commit.
The requesting host must still resolve the installed ref to that commit and the
approved declaration digest. Read code, lock and comparison from the job's own commits, including older bases.
A project joining with a declaration in its code tree uses a separate project binding and approved declaration
digest. Only explicitly authorized diagnostic vectors in a repository without a declaration can use the
origin-only profile. A missing required profile never selects that path.

Compute the policy and catalog pins with `PolicyDeployment.Pins` at deployment and verify them against the installed
components at use. Both services enforce purpose-specific object identities, paths and digests. Approve each
comparison tree and commit independently. Keep local input paths, device nodes and redaction values private.
Only opaque site identifiers travel. Site inputs require the original machine and prohibit returned artifacts.
The job, service and destination must each permit the output paths, combined byte ceiling, delivery and dumps.
Project cache reuse requires both services' approval and a matching repository, trust domain, tool and lock.

| Refusal | Check before retrying |
| --- | --- |
| Missing or ambiguous shipment or tag | Compare the protected deployment with the accepted plan and successful release evidence. Resolve conflicting tag records independently. |
| Changed origin, command or pins | Reauthenticate the host and inspect the job, code, declaration digest, exact argv, runtime and catalog revisions. Moving a ref cannot repair a missing approval. |
| Disclosure, site, device or output refusal | Inspect the independent job and local permissions for that use. Do not include private paths, bytes or redaction values in diagnostics. |

#### Daemon inputs and refusal diagnostics

`InstalledServices.Configure` constructs the factories before `OpenFleetRuntime`. It reads the
release from the private deployment, verifies the installed descriptor and executables, and rereads
the policy and catalog when resolving each occurrence. A changed release or executable location
requires reopening the service. The work binder uses the connection returned by the authenticated
origin reader. The managed builder reopens the authorized job by request ID for each execution.
Inventory reads the service's hosts, classes and pools without editing them. Missing private exercise
authority leaves the ordinary factories in place.

Owner handoff and bootstrap use the same route resolver. It reads the saved intent from the
executor's private root by request and attempt, compares the full fence, then checks the journal
owner and the current authorized route. Leave a missing or mismatched intent for reconciliation.
The protected launcher needs both its operation guard and SSH custody. The login comes from the
configured class address and must match the authenticated deployment. On reconnect, check the
current provider incarnation, ownership and pinned launcher key again. Losing these inputs closes
the spot route without granting work to another host.

The release reader uses the runtime release commit to select protected project agreements and the
installed capability catalog. A project agreement supplies its authenticated origin, repository and
common directory, declaration digest, command rules and any independent shipment pin. The delivery
journal must verify the selected shipment. On each lookup the daemon rebuilds the binding from
the stored request and the occurrence's private checkout, edits, comparison, estimates, output
requests and grants. It resolves the immutable objects on that origin and requires the reconstructed
request to match the journal. Only an explicitly authorized origin diagnostic with no declaration
can bypass locked export preparation.

The eligible build service supplies the exact roots, NAR digests, entry inputs, closure digest and
member measurements. Keep its independently verified receipt outside the checkout and cache.
`BuildEvidence.Digest` binds that receipt to the fixed worker and controller identities, installed
runtime and deterministic request bytes, including the code, lock, entry and policy. It also binds
the private checkout, comparison, edits and requested files. A missing receipt requires a cold preparation grant.
A changed root or substituted hash prevents use. The daemon reopens the fixed peer
and checks the binding again when obtaining inputs. The isolated evaluation transport must use
the eligible service's private staging and NAR verification. There is no controller evaluation fallback.

For each member, the authenticated occurrence, release rule and destination must independently
permit the path in `Limits.Tools`. The builder supplies measurements only. The service checks
the member's purpose, code commit, mode and content against those pins before publication.
A closure hit grants no disclosure rights. The same work and release intersection pins source,
comparison metadata and explicit inputs before applying destination limits and redactions.

### Building and delivering the offline entry

Bind `fleetinstall.NewExports` on the eligible build service under its existing unprivileged identity.
Give it a private mode-0700 root outside all checkouts. The controller's work adapter supplies the
authenticated binding, origin binder and snapshotter. `Prepare` binds the profile again, compares the
release through `VerifyRuntime`, and uses the pinned code commit for the entry files. The installed
declaration selects the profile when applicable. The lock bytes must hash to the request and policy pin.

The release and work reader `Inputs` selects the exact files relative to that profile's tree. Include
the lock, modules, imports and dependency manifests the entry reads. Select immutable build inputs
from the approved release and work, including locked input sources and fixed-output dependencies.
`BuildInputs.Store` maps each approved store object, including dependencies of the bootstrap tools,
to the independently expected hex SHA256 of its NAR. Supply the Nix, devenv, Bash and coreutils store
roots and the released nix-store executable digest. Additional runtime roots such as a locked offline
dependency repository go in `Requisites` and must also be approved inputs. Use the approved environment
to address them inside the job. A path mentioned by project code, found in a cache or listed by Nix
does not establish approval. Missing objects or pins stop preparation.

The service copies those objects into a disposable store, checks each copy with the pinned
`nix-store --dump` and reads registration records for only those paths. The verified isolation runner
starts a fresh unprivileged namespace with a private store, staged work at `/work`, a read-only lock,
empty home, private temporary storage and no external network. Inside it, `nix-store --load-db`
registers the inputs. Offline `devenv print-dev-env` builds the snapshot with local Nix, without a host
daemon, host store mount, host cache or credentials. The outer namespace confines evaluation and builds.
The service queries the shell output's requisites in that private store. It exports the selected objects,
snapshot and restricted commands, measures them with `MeasureClosure` and removes the build tree.
The offline devenv command serves only `print-dev-env`. The job shell loads the measured environment
and executes the declared argument vector. A snapshot refresh in a checkout therefore needs no evaluation.
The comparison base and approved variables come from the verified launch plan.

Bind the prepared digest into the controller and destination policies independently of the byte stream.
`Deliver` rebinds the work, checks the release, current grant and selected worker, and checks each
`ToolMaterial` path, mode and content against both controller disclosure and destination restrictions.
It rechecks authority before opening `Exchange`. The selected route pairs one authenticated duplex
stream with `ServeExport` for the same execution. The owner requests an archive only after a cache miss.
The sender checks the requested project, trust domain and digest before writing tar bytes. A successful
receipt binds those same pins to the owner's local tool paths. Keep the execution, expected pins,
cache root and provisioner on the private control path. No archive member supplies them.

The owner checks its current site grant and remeasures a hit before accepting it without reading bytes.
A miss goes into private staging. Only directories, regular files and link text are accepted. The owner
measures the received tree, checks current site policy again and publishes by rename without replacement.
A competing winner must measure identically. Invalid hits stop delivery. At launch the worker rechecks
the installed lock, runner and generation and mounts only the measured tools read-only. Project, trust
domain and digest separate generations. Home, temporary storage and writable caches belong to the attempt.

On interruption close the stream and discard incomplete staging. A lost acknowledgement leaves delivery
uncertain. Reconcile the original grant and owner before requesting another delivery. A verified published
generation can be reused even if its acknowledgement was lost. A temporary directory never counts as a hit.
After service loss remove abandoned staging only under exclusive service custody after builders and
receivers have drained. Delivery never starts or replays the workload.

## Private deployment and staging ports

T15 owns controller startup selection. Constructing the adapters gives
no permission to evaluate, transfer, launch or provision capacity. A missing dependency leaves
the operation unavailable with a diagnostic. Reports, cancellation, journal reads, owner recovery
and ordinary forwarding have independent lifetimes.

* The daemon calls `NewControllerServices` with the ordinary `FleetInstallation`, configured
  machines and existing relay. `Readers` derives service records, release verification and work
  authority. `Register` binds a configured fixed peer's restricted service client. The daemon
  passes the registered peers to `OpenFleetRuntime` and `serveFixed` owns journal registrations
  for the recovered controller. Keep each unavailable service visible in `Unavailable`.
* Remote node startup supplies `WorkerState` and local readers to `NewWorkerServices`. Bind
  `Open` to the measured peer through `hostrelay.WorkerService.Open`. Only the recovered fixed owner
  publishes status. Recheck the configured machine, login, protocol and authenticated connection
  on each exchange. Neither a project session nor a forwarded command can invoke these handlers.
  An absent build handler refuses production while leaving the owner usable.
* The protected provider adapter supplies `SpotInstallation.Current` from the current slot,
  launcher operation, observations and deployment through `SpotAuthority.Bind`. Resolve the same
  fenced route and SSH pin at use and reconnect. Keep the provider guard through uncertainty.
  The agentless owner uses separate authenticated SSH operations for bootstrap, journal reads
  and export. It never runs a node. Missing SSH custody leaves fixed routes independent.
* Each owner reads its own deployment, approved occurrence and local restrictions into
  `Site.Read`. The controller and builder consult the selected owner's restrictions before
  disclosure. The recovered owner reconstructs the execution from authenticated journal
  evidence and binds `NewReceiver` to its local site. Pair one `ExportStream` with this receiver
  for exactly that execution. Close on cancellation, disconnect or completion. Only the
  receiver resolves the verified generation to destination paths.

### Fixed build receipts

The Linux release descriptor's optional second line pins the SHA256 of
`fleet-bootstrap` and `fleet-disclosure`, in that order. The independently
accepted descriptor and immutable output must match the deployed release.
Older descriptors remain valid for existing runtime checks and cannot
supply a cold build. The bootstrap manifest selects entry files, tool
roots, registration digest and NAR hashes by system, lock and entry.
The worker checks each staged entry against both the authenticated job's
code pins and the released file hash. It copies approved store objects
into its private store, measures the copies and loads only released
registrations. The host daemon and the controller's checkout are unused.

The separate disclosure manifest pins each permitted path, mode and
content. The release, job and destination must each allow the path.
The worker verifies approved variables and tool directories in the
offline shell and exports the pinned assignments only. Shell hooks,
temporary directories and arbitrary evaluation output stay private.
The controller reconstructs the evidence from its own verified release
and compares the digest on a second authenticated exchange.

The recovered worker serves each operation on a fresh stream of its
existing authenticated control session. It reconstructs the builder and
installed pins locally. Before a grant, the worker checks the installed identity,
release, rule and separate disclosure manifest. An absent production directory can
then report cold without a site approval. A partial directory requires reconciliation.
Production and delivery require the local grant-bound site approval. The worker
checks the job's approved tool paths against both the rule and destination limits. Before evaluating, the worker exclusively
creates a private receipt directory and syncs the original request and
attempt. Only a completed publication gets a separate digest. A restart
reopens the intent, evidence and digest, rechecks current policy and
remeasures the published generation. A missing digest, damaged cache or
partial record stops reuse. Preserve the original fence and reconcile
with the owner under exclusive custody before removing any interrupted
staging. Do not replay an interrupted build or delivery.

The input-only preparation plan binds the grant to the occurrence digest.
During production, journal rechecks can still observe cold readiness on
the same live owner. The controller promotes the intent only after
verifying the protected receipt. The builder and selected fixed owner use
separate streams for delivery under the promoted fence. The relay forwards
the archive and acknowledgement without opening either store.

### Build and launch order

1. Inventory uses only `ReadTools` and independent receipt reads. Report cold readiness to
   Warden. A missing authority is an error. Neither case calls preparation. `NewBuildScope`
   binds the immutable request, occurrence digest, fixed identity and release pins. Keep
   checkout selectors, helper paths and service roots local.
2. For a cold build Warden must first grant preparation on the eligible fixed builder.
   Record durable intent for the authorized inputs. `Authorize` checks that live ruling,
   attempt, route and custody without reading a future receipt. The authenticated worker
   repeats those checks against its own evidence, isolates evaluation and retains the
   resulting `LockedExport` locally. It records `BuildReceipt.Digest` under independent
   protection outside the checkout and cache. Verify against the original production
   request and separately read digest, including on reuse. A receipt grants no disclosure.
3. `ControllerServices.Configure` binds the registered build services to inventory and
   execution. An empty registration has no locked route. A cold route names an eligible
   fixed builder. Warden sees that granting this route covers preparation and execution.
   A spot route can use a verified publication but cannot authorize a cold build.
4. The creating execution checks the journal, occurrence, lease, selected placement and
   predecessors. For cold work it saves an input-only manifest with the occurrence digest
   and no tool. The owner independently reconstructs it and accepts inspection for busy
   protection only. The creating writer checks its durable revision and live grant again
   after acquiring the marker, then requests production on that same fixed worker.
5. Verify the protected publication against the original journal grant, input fence,
   builder, lock and release. Rebuild the disclosure policy from the approved members.
   The input route key remains stable for this production attempt. The creator alone
   can advance its exact revision to the closure-bound manifest under the same grant.
   A warm execution creates that manifest directly. In both cases the owner acquires
   its final bootstrap marker before retiring any input marker.
6. Under that marker, recheck the attempt and site. The fixed builder's `Exporter.Stage`
   resolves its published generation and invokes `Deliver` through the single selected
   `OpenExport` stream. The receiving owner runs `ServeExport` against its own restrictions.
   Check its reply against the independent cache namespace, provisioner and generation.
   The owner resolves and measures that generation again before launch. A missing
   generation cannot trigger a copy from an unrelated local directory.
7. Failed saves, missing acknowledgements, cancellation or changed authority stop the
   creator. Restart loads the original revision. An input-only intent stays uncertain
   pending proof of disposal. A final intent may inspect the owner, collect results
   and finish cleanup. Only verified cleanup or independent destruction clears custody.
   Neither recovery path evaluates, sends an export, uploads source or launches again.

### Local installation publication and recovery

The normal release still pushes main and the signed tag, pins the system input, switches the
controller and checks or queues each host update. After the switch the services resolve
`/etc/profiles/per-user/<service-user>/bin/orrery` to the immutable Nix package. They read
`share/orrery/commit` and hash `share/orrery/fleet-runtime` there. Separately, each service
locates its own running executable and verifies the output path, commit, protocol, platform,
helper and isolation runner. A unit still running the previous package cannot publish.
No project evaluation or additional deployment command runs.

The controller reads the accepted delivery plans and recorded change hosts, repositories,
code revisions and gate argv from the store. It resolves declarations and lock objects through
the authenticated origin. For an older tree without a declaration it checks the exact installed
ref against shipment evidence, including the authorized tag or successful installation command
after the final candidate. Each profile must match an accepted vector. A stale project has its
own unavailable entry. Configured hosts, fixed class membership, reach, address templates and
pool ownership constrain the paths. Both services default to no device, site, cache or output
disclosure. Only the package's verified bootstrap and disclosure manifest can supply the locked
tool entry and members. Installation itself grants no work.

Before opening managed readers the controller registers the installation purpose on the
existing relay. The remote node initiates the exchange with its normal secret. Both ends
check configured addresses, stable untagged device identities, common login, live sockets
and reciprocal nonce proofs. They independently measure the worker's machine and boot.
The journal revision binds the generation to the normal fixed handshake. The controller
checks the complete private policy file hash separately from the work and capability hashes
and sends only the scoped commitment. It requires the worker's publication receipt before
the normal fixed peer can become current. Recovery and a live owner still gate execution.

The local publisher locks the private directory, replaces `generation.json` with a pending marker,
then replaces the policy or fixed record and the release record. It syncs each file and directory
replacement before publishing the final generation with both file digests. Readers pinned to a previous
generation must reopen. A pending marker or mismatched digest fences managed use. Recover by reissuing
the complete local generation from the authenticated inputs. Never repair a digest to match a surviving
file, copy a peer's private records or remove existing owner custody during recovery.

### Controller authority and recovery

`NewProductionController` takes the ordinary controller state and `ProductionConnections`.
Pass the existing keeper, authenticated channels, restricted relay registration, fixed tool
ports and protected spot constructor. Supply proof only from the independent proof installation.
Keep relay and journal service running when managed construction fails. Inspect `Unavailable`
for fixed registration, tool and protected slot failures separately. The constructor does
no provisioning, evaluation or transfer.

Under the daemon state directory, reserve `fleet-authority` for the existing service identity
(mode 0700, regular records mode 0600). Keep it outside workspaces, caches and repository
settings. Publish complete JSON records by atomic replacement under that identity. The private
record types in `cmd/orreryd/fleet_production_readers.go` define the fields.

* The controller publishes `release.json` (`acceptedRelease`) before sealing the generation. Use the verified
  whole Nix output path, build commit and SHA-256 of the final descriptor from accepted
  build evidence. Include the lowercase SHA-256 of the exact bytes of `policy.json`.
  Never derive approval from the running unit. The independent deployment read resolves
  the output of the running `bin/orreryd`. A changed approval requires reopening the service.
* `policy.json` (`servicePolicy`) contains approved projects, command vectors, capabilities,
  site restrictions, endpoint and measurement expectations, peer identities and permitted
  paths. Supply installed project shipment keys from the accepted delivery journal. Verify
  that the origin's installed ref still names that shipment even for older checkouts.
  A project declaration needs its own approved blob and command. An undeclared diagnostic
  requires explicit legacy origin-only authorization. No repository supplies a host mapping.
* The earlier work authority reads `work-<digest>.json` (`approvedOccurrence`) for the exact
  durable request. Repeat the lowercase SHA-256 of deterministic FleetRequest protobuf bytes
  and the policy file digest inside it. Include the authorized checkout and comparison,
  edits, minimum, requested files, disclosure and output limits. Supply only source selectors
  and gate metadata. The reader reopens the authenticated workspace for actual bytes.
  For cold preparation name the fixed builder and route and leave the fence absent.
  Verify any later publication against the preparation fence reconstructed from the journal.
  For reuse include the builder, original production fence and route. The fixed service
  must independently confirm the matching receipt. A cold result confers no build permission.

On refusal compare the active unit to the accepted release, restore the approved records from
their respective authorities and verify their ownership. Check the shipped change, installed
ref, authenticated machine and boot, service principal and current capabilities before reopening.
Reconcile a torn private measurement with the owner before a fresh deployment. Restore missing
work approval from the original occurrence only. Never generate one from a pending request alone,
replay a build or launch to fill a gap, or edit hosts, classes or pools to bypass a refusal.

### Private spot deployment and recovery

At daemon construction the controller reopens the single controlled slot in the
capacity journal. It compares the class and launcher in the private host inventory
with the operation, provider description, complete occupancy and remaining monthly
budget. Discovery only reuses an already owned instance. An empty slot, ambiguous
effect, foreign overlap or stale observation leaves discovery closed. Inspect the
spot entry in the controller installation diagnostics and reconcile those sources
before reopening the installation. Fixed services have their own registration.

The authenticated host command `orrery fleet launcher-pin` runs on the existing
launcher (vermissian in the deployed fleet). It checks the operation record under
`$XDG_STATE_HOME/ec2-fleet/operations` and the matching entry in `ec2-fleet/known_hosts`
and returns only that public key. The controller and selected origin retain private
pins. A key conflict requires reconciliation with launcher custody. Never accept a
replacement from an SSH prompt or remove the remembered pin to bypass a conflict.

The origin must be listed in class reach, match the installed checkout machine
and boot, and have its existing authenticated node inbox and outbound relay.
A single-use relay exchange runs the fixed SSH operation there with the pinned
destination and forwarding disabled. Installation probes measure the guest before
publication. The release descriptor, approved profiles and matching attempt toolchain
constrain the advertised paths. Missing origin SSH authority closes that operation.
Restore the existing origin service and its authorized access before retrying.

The ordinary work publisher requires a matching fixed builder for preparation.
The controller reopens the protected original occurrence, live lease and attempt,
managed intent and verified build receipt before signing. Reconnect uses the managed
executor's journal and the same fenced session. If that evidence is absent or has
changed, inspect the saved occurrence, grant and intent together. A fresh discovery
or a successful probe alone cannot restore signing authority.

The Linux release carries the same standalone executable under two private names in
`libexec/orrery`. The authorized origin uses the launcher pin for every connection.
The fixed SSH installation command stages the measured worker, static isolation runner,
commit marker and descriptor under `~/.local/state/orrery/fleet-owner/runtime`. It installs
the two handler names as hard links under `~/.local/libexec`. A different existing image,
a changed host key or an occupied owner lock stops publication. This preserves the
launcher's original first-contact substitution risk. No additional keys or guest node
are installed.

Before reservation the bootstrap handler's `ready` mode takes the exclusive owner lock,
checks for unresolved attempts and busy markers, recovers local state and measures the
current machine. It returns only owner status. It publishes no socket or verifier. A
missing approval, stale sample or previous unresolved attempt leaves the spot route closed.
Check the protected operation, exact instance, machine boot and installation generation
before reopening. Never remove a marker to make inventory succeed.

The attempt bootstrap uses a separate record and a complete fence. The recovered process
retains the private socket after acknowledgement. The read command can exchange one
journal challenge and signed response. The export command requires the current session
and checks the staging grant and busy marker again before acknowledging the generation.
Reconnect to the same owner and retain its state directory through service restart.
Reconcile any uncertain launch or publication against the journal and destination before
continuing. Only confirmed cleanup or independently verified destruction clears custody.

The protected connection supplies the current launcher operation and independently authenticated
origin and process proofs. The controller uses `NewSpotJournal` to join the saved intent to
`ApprovalPorts.Observe` and the full installed policy. The origin independently derives the same
selection before provisioning and on reconnect. The session commits to the deployment generation,
request, attempt, launcher identity, selected rule and scoped evidence. Other projects, checkout
directories and signing keys stay private. The guest measures its own runtime and worker, resolves
its own device paths and export directory, and applies `Site.Current` on every authorization.
Only the controller answers the delegated journal challenge. A successful receipt-backed release
ends that attempt's owner. A lost SSH subscription leaves the owner and its busy protection intact.

The agentless installation uses `orrery-spot-install/2`. Its shared
`orrery-scoped-occurrence/1` projection binds the installed generation and complete policy
and catalog pins to one project digest, durable job, request, literal command, revisions,
comparison, builder, material and output scope, origin, destination, route and complete
attempt fence including the manifest hash. The controller recomputes both pins from
the full deployment and checks the exact rule and durable checkout before signing.
The origin repeats those checks against its protected sources and current launcher pin
before SSH. Repository and checkout paths, other projects, rules and private limits stay local.

The existing session verifier authenticates a separate controller seal over the approval
and session. A digest alone grants nothing. The guest checks the seal and the installed
record on each use, joins the canonical scope to the current signed grant, and checks
its measured toolchain and local device mappings. This owner supports attempt-local tools,
committed code and approved comparison blobs, trees and commits. Older literal commands
still deny collection. For a transfer-enabled release, the controller and authenticated
origin independently select the exact profile, ordered argv and report role from the
verified disclosure record and protected job. A multiword argument stays one argv element
throughout transport. The SSH shell never evaluates it.

Only exact selected paths may return, under the aggregate byte limit. The optional report
is the only non-dump output. Dumps require explicit return permission and pass through
the worker's redaction and verified collection path. A requirement for additional private
redaction patterns closes this route because the agentless owner has no local pattern
source. Portable or site-bound inputs, edits, project caches, ambient credentials and
wider outputs remain unavailable. The read and export handlers cannot replace the
installation or verifier.

### Occurrence issuance and recovery

Authentication identifies the two fixed services on the restricted relay. Deployment
binds an independently installed generation to the release, full service policy digest,
work policy and catalog pins, and destination machine. Neither step grants disclosure.
The controller retains every project and verifies the complete policy, authorized
repository, release, exact command vector and source against the durable job. A scoped
worker needs its own protected deployment pins, catalog, approved declaration and
local restrictions. Where a complete policy is installed, its recomputed pins still
have to match.

With a verified deployment generation, the ingress resolves the original producer row,
authenticated origin and workspace before submission. It publishes a private immutable
`approval-<key>.json` containing the deterministic request, original invocation selectors and
approved job. The key includes the generation and request identity. The job includes the
comparison, edits, file list, output and dump limits, policy digest and eligible fixed
preparation route. Workspace bytes stay at the origin. A record becomes usable only when
the committed broker request matches and the original producer is still current. The
installation reader reopens the declaration, lock and workspace on use. Inventory can
show a cold route before Warden grants an attempt. Reading readiness starts no evaluation
or transfer.

Only the creator of a durable granted intent can send scoped evidence over the existing
restricted worker service. Delivery follows the durable save and precedes acquisition
of the bootstrap marker, whose owner already requires local approval. It negotiates `orrery-occurrence/1` on that connection. A
different session or unsupported version requires fresh authorization. The fixed worker
reads the live grant and expected evidence digest separately from the authenticated
journal. The digest covers the canonical `orrery-scoped-occurrence/1` selection,
deployment commitment and exact fence. Repository identity and private build selectors
are committed by digest. The approval carries the selected command, revisions, logical
objects and outputs. Tool path commitments are checked against the released manifest.
Other projects, checkout directories, private limits and redaction strings stay local.

At every phase the worker checks the selection against its independently installed
facts, route, measurements, tools, devices, cache policy and output and dump limits.
Missing or changed scoped proof leaves the route unavailable. A passive receipt read
can verify earlier production without consulting the live journal or starting work.
The worker stores the scoped evidence and fence under a key including
the generation, request, attempt and manifest digest. Preparation and execution on the
same attempt have distinct fences. Reuse still requires the independently verified
original preparation receipt and a current grant.

A competing writer can confirm identical bytes but cannot replace an approval. After a
lost reply, reopen the matching record and check the journal again. Ignore incomplete
temporary files. A missing or conflicting record, stale producer, changed checkout,
revoked connection, rotated generation or narrower local limit leaves the affected work
unavailable. Reconcile with the original producer and owner before any further action.
Never regenerate evidence from the queue, repeat a build or resend content to discover
whether the earlier operation completed.

## Private transfer authority

Installation verifies the accepted runtime descriptor and both immutable tool records. The optional
`Transfer` member of `fleet-disclosure` contains canonical `TransferRestrictions` JSON (version
`orrery-transfer/1`). Its enclosing record selects the system, lock, entry and exact tool members.
A rule selects one profile name, ordered argv and report path (empty for reportless work). It limits
material uses, output paths, total bytes, return and dump delivery. Redaction `local` requires the
destination to obtain and apply protected patterns locally. `none` adds no release obligation and
cannot relax job or site redactions. The Linux default package builds these public ceilings
from reviewed data in `flake.nix`, independently of either requesting TOML file. Both gates may
return their respective JSON report and diagnostic dump. Capture and command are reportless
and may return only the dump. Each selection is capped at 268435456 bytes and requires local
redaction. Private policy, catalog and replacement patterns stay outside the package.

`fleet-runtime` binds the entire disclosure by SHA-256 alongside the separate bootstrap hash.
`RuntimeReader.ReleasedTransfer` reopens both records for the accepted commit and checks the
deployment descriptor, tool selector, exact rule and requested outputs. Rolling back requires
selecting the prior accepted output and matching descriptor together. A tool-only release
disables new transfers. Installation alone authorizes no work, source, cache or device access.
A passive
availability check can identify the deployment without disclosing a job, evaluating or transferring.

The protected job supplies the verified profile, report role and original source and comparison
selection. Check argv against private inputs before disclosure. Send only the selected facts in
`orrery-transfer-occurrence/1`. The profile digest and selected capabilities, report, redaction
obligation and digest of the canonical restrictions accompany the complete command projection.
That projection binds the deployment generation, policy and catalog, job, request, source pins,
comparison, per-use objects, outputs and full attempt fence. Keep checkout paths, host mappings,
other projects, private limits and secret values out of the transcript.

The destination verifies the exact journal bytes and live grant, reopens its own installation and
rechecks the selection against the independently authenticated profile. A verified snapshot is
input to local reconstruction only. Intersect all applicable limits and recheck current authority
before use. Missing inputs or incompatible versions leave transfer unavailable. Existing tool-only
records and legacy commands retain their original checks. A failed transfer check cannot downgrade
to a legacy command.

### Controller disclosure

At publication the controller reads the accepted delivery plan, change host, repository and
revision in one store snapshot. It reads Done gates and reports from that Git revision on the
authenticated origin. An installed declaration for older code also needs a verified shipment
and the matching installed ref. The declaration selects a profile. Its vector, lock, entry
and report must match an immutable release selector. Reportless selectors can be indexed
before a native caller arrives. An index entry never authorizes a submission.

The controller reopens the original step, check, capture or command row. A capture needs a
current evidence vector. A native command needs a live run and its caller on the accepted
host and repository. The protected occurrence binds the checkout, step base, comparison,
edits, files and eligible preparation route. The selected transfer rule bounds the report,
diagnostic dump, total bytes and delivery. The controller records the purpose, path, mode,
revision, object ID and content hash of each selected blob, approved edit or portable input.
Comparison uses the exact merge base, the endpoint trees and the commit chain required to
prove ancestry. It grants no intermediate file trees or unrelated branches.

A fresh read repeats those checks against the journal, release and origin, including after
restart. The endpoint independently reconstructs its permitted uses before preparation.
A cold observation needs no receipt and grants no right to send bytes or evaluate tools.
Ending a producer, changing the checkout, losing the shipment or changing a protected pin
invalidates the selection. Republishing with another accepted project recomputes the work
policy and capability catalog separately. A changed installation requires fresh approvals.

### Fixed worker lifecycle

An empty node measures its equipment and verifies the installed package before accepting the
controller's generation on the existing authenticated service connection. The private installation
keeps the worker binding, deployment commitments and offline tool defaults. It grants no project,
source, device, cache sharing or return permission. A cold inventory read checks that installation,
the running helper and runner, builder and locked entry. It can report a missing publication without
consulting the attempt journal, evaluating the entry or transferring material.

Preparation and execution each need their own manifest fence. The controller derives the transfer
transcript from the protected occurrence and selected rule. The worker obtains the selected profile,
capability catalog and fresh origin observation independently through the restricted journal. It
recomputes the catalog pin, rebinds the request and compares the transcript with the journal digest,
current grant and locally verified release. Older complete installations still recompute both policy
and catalog from their private records.

A missing or changed generation, peer, release, grant, route, origin, profile, comparison, lock,
object use or tool member stops approval. A stale measurement, missing required tool, origin-only
work, site input, device request or project cache also stops this fixed transfer. Execution must
match the approved source files and Git metadata, gate report, dump roles, paths, aggregate byte
limit and delivery permissions. The worker reads its service secret locally for literal redaction.
It never sends that pattern to obtain approval. Collection rejects oversized or undeclared files
and redacts returning dumps before sealing the receipt.

Only the protected selection and evidence are retained for passive receipt checks. A reconnect
rechecks the installation and reopens the original publication. Passive checks cannot authorize
production or execution. A live operation rechecks the restricted journal and local measurements
again. Missing, ambiguous or conflicting receipts confer no permission to replay work.

## Private client admission and custody

The relay verifies the origin of run, gate and kindless Acquire calls. Installed services pass the client
policy to the restored controller’s shell adapter through `OpenFleetRuntime`. Production construction must supply the complete
relay, authorization and custody ports before enabling a client effect.
The public Acquire messages and the existing pool, work and site interfaces stay unchanged. A missing port, old
peer, stale session or failed check leaves ruled intake diagnostic only. Ordinary forwarding remains readable.

Deploy the controller first. A new controller still serves ordinary traffic from old nodes, but ruled Acquire
without negotiated evidence produces a diagnostic. Old controllers cannot enforce this check. The node uses
the existing sessions socket and relay address. Each Acquire gets a dedicated HTTP/1 connection and a fresh
versioned challenge on that connection. The node signs the challenge, Unix peer observation, encoding headers,
after-stop intent and digest of the streamed request with the existing fleet secret. The relay accepts the
proof trailer only on the next request on that socket and rechecks WhoIs. A reconnect starts over.
The signed observation covers the same-user kernel PID and UID, live process start ticks, Linux boot ID and
machine ID. The relay supplies the configured host and stable device ID as incarnation. The controller compares
these selectors with its independent origin lookup. The assertion proves neither policy eligibility nor grant
ownership or completion. Caller terminal claims confer no authority. Controller-local calls retain their own
Unix peer checks. No worker enrollment or fixed-owner access is involved.

1. On the existing relay, negotiate client assertion support on the authenticated node session after the configured
   host, WhoIs, login, untagged device and secret checks. Renegotiate on reconnect. The node strips every caller
   assertion and reserved control field, including duplicate values, and refuses generic forwards to private
   operations. It observes the local Unix socket's kernel UID and PID, process start and boot, then associates
   a single-use assertion with this stream on the negotiated session. Only the node may register this association.
   A header or stream identifier alone cannot register or redeem it. No fixed-owner exchange is available here.
2. The controller's `ConsumeClient` atomically consumes that association from the authenticated stream context.
   `SelectClient` hashes deterministic Acquire protobuf bytes with only the grant cleared. Compare the grant
   and after-stop intent separately on every call. The stable digest covers project, PID, exact argv, pool
   definitions, needs and estimates. `FleetClientPorts.Admit` checks the stamped host and independently resolved
   checkout and process against the assertion. Authorize must verify the configured non-controller machine,
   incarnation, live peer, project, source, installed release, declaration, pools and applicable policy.
3. Carry the admission alongside the binding through the same ruled broker. `ClientAuthority.Bind` supplies
   the scoped binder for binding and revalidation. Read fresh inventory for selection and application.
   `Pack` confines the client check to the origin. CheckLocal must enforce shared constraints, hard capacity,
   exclusivity, holds and outstanding charges for the exact authorized local route. Only the original command
   and selected pool members can reach the client. Refuse runners, environment rewrites and device assignments.
   BeforeUse must recheck all live facts, pins and committed use immediately before first use. This grants
   no worker role, managed fallback, remote delivery or controller execution.
4. Record `clients` beside allocations in the same decision transaction, keyed by lease record ID. Persist
   process identity, directory and work digest only. Session credentials and assertion IDs never enter custody.
   A key in `managed` means transport custody even when its restart flag is false. Reject overlap and uncharged
   client entries on write and restore. Neither key means historical unknown custody. Preserve its charge and
   existing recovery semantics. Older readers can ignore the optional field without acquiring client authority.
5. Reclaim requires fresh evidence, equal durable selectors and the exact live journal grant. Reattach without
   starting work. For completion the node sends a distinct negotiated terminal observation on the existing
   session tied to the original authenticated peer, work and granted attempt. Consume its unique event once
   through `ClientCustody.Terminal`, never another Acquire. Compare with independent journal custody using
   `TerminalFor` and atomically settle once. Stop requests alone prove no exit. Disconnect, ambiguous effects
   and missing observations remain charged through restart. Reconcile against fresh evidence for that same
   grant before release. Only a positively verified stop permits an explicit after-stop reoffer.

### Private client service protocol v1

These are construction contracts. Defining them starts no listener, observer or command. Construct the
controller's `ClientExchange` and call `OpenClientService` before publishing `ClientConnections` to the
installed readers and before `Relay.Serve`. Pass the resulting lifecycle through `FleetClientPorts`.
Construction checks dependencies without waiting for a peer. A missing service, incomplete lifecycle or
absent current generation leaves negotiated work unavailable. Other control calls continue. Legacy
unnegotiated clients keep their existing behavior.

Call `Relay.OpenClientExchange` once and use its `Association` for admission and `Session` for recovery.
On the node call `OpenClientOrigin` before passing the same forwarder configuration to `Forward`. The
node service supplies the durable command handler and runs Dial and Serve serially, redialing after
Serve closes the socket. Call `Origin.Notify` after persisting new evidence. Notifications can coalesce,
so the controller should inspect all outstanding custody for that host.

The private upgrade uses `ORRERY /private/fleet/client/v1/control` on the existing relay. Both peers
check the actual socket identities and prove the fleet secret over fresh challenges, the endpoint
addresses, login, stable devices, protocol versions and generation. The upgrade carries no secret header.
Device changes invalidate the connection and fail reconnect checks against the running services' pins.
The forwarder blocks this method and path. The channel has no owner, installer or provider operations.
A peer without this upgrade can still forward ordinary requests. Missing observation support cannot
authorize negotiated execution. Only when both services are configured does Status
forward the terminal grant selector. Other reserved client headers are stripped.

The node opens `ClientNodeChannel` outbound over existing relay reach. Authenticate both ends using the
existing configured device and secret checks. Negotiate `ClientSession` with protocol 1, a fresh generation,
host and stable incarnation. Check these against live transport state on dispatch and again on reply.
Serialize calls per channel or correlate each response with its unique outstanding call. Never retry an
ambiguous effect. A reconnect invalidates pending calls and associations. `Connected` schedules reconciliation
on readiness and when retained evidence becomes available, outside the control request path.

* **Associate and read.** The node retains an ephemeral association between the dedicated Acquire challenge
  and its observed Unix peer. After `ConsumeAssertion`, the controller resolves that challenge on the same
  authenticated generation using `ClientAssociate`. Bind the assertion ID once to the verified peer and
  `SelectClient` selectors. Each `ClientCurrent` for that association must resample the kernel peer, start,
  boot, absolute cwd and actual node config directory. Reject changed identity, directory, work or intent.
  Drop the association at stream end. Never journal challenges, assertions, secrets, request bodies or argv.
* **Reserve and confirm.** Register the independently restored reserved `ClientGrant` as an inert
  `ClientAttempt`. Compare the full lease, decision, snapshot, request version, attempt, grant, holder,
  machine and placement including ordered members. Only after the broker's final compare and advance
  commits `FleetStarted` may Confirm reread the journal and send `ClientConfirm`. Require an exact started
  acknowledgement before delivering executable authority. BeforeUse cannot confirm. Lost confirmation
  leaves custody for inspection.
* **Arm and reap.** For negotiated work only, POST the private handshake to
  `/private/fleet/client/v1/local` on the existing sessions socket. Forward terminates it locally even
  when unavailable. Arm supplies `ClientHandoff` with a transient Acquire copy to recompute work locally, grant, request ID, members
  and blocked child's PID, start ticks and group. Verify the accepted socket peer, parentage, child and
  actual command against the confirmed attempt. Arm the independent kernel watch and bind one child
  before releasing the execution barrier. The CLI remains the parent. BeforeReap identifies that same
  binding and lets the observer collect exit status before wait reaps even an immediate exit. No private
  descriptor enters project code.
* **Stop and reconnect.** Only an authenticated controller may stop the exact registered attempt. Verify
  the child and group have terminated before recording stopped. A fresh admission for the original peer,
  grant and work can reclaim a live child without execution. An explicit after-stop reoffer must match
  the prior stopped attempt and settled stop claim. It goes through a new reservation and confirmation.
* **Redeem or inspect.** Save the independent terminal `ClientRecord` with a unique event ID before
  notification. Status selects the grant only. Redeem on a separate authenticated operation, checking the
  registered child and exact attempt. The node durably records redemption once across reconnects.
  `ClientEvents` also rejects duplicates within the generation. Convert verified evidence to
  `ClientObservation` for the broker's independent `TerminalFor` check and atomic settlement. Acknowledge
  the exact event only after durable settlement. On lost streams or replies, Inspect by restored attempt
  without an assertion, even after redemption. Keep evidence until durable acknowledgement and retain
  the charge whenever termination is uncertain.

### Recovering a client grant

Supply the unopened relay in `ControllerState.Relay` and its authenticated client exchange installer in
`ProductionConnections.ClientRelay`, alongside the ordinary origin channel. Construct the production
controller, configure and open the fleet runtime, then publish its shell service and serve the relay.
The installer receives the readiness callback for the exchange. Signal `Connected` on authenticated
connection and whenever the node retains new evidence. No per-command installation record is needed.

After a disconnect, leave the grant charged and restore the node observer and its existing outbound
relay connection. The restored broker inspects retained attempts at startup and on readiness. Owner
reads, stop and free remain available during inspection. Free removes a hold only. A stop request or
missing observer cannot prove termination. Check the journal for the matching result before treating
capacity as available. A failed acknowledgement leaves the committed result authoritative.

A still-running client can reclaim its own grant through a fresh authenticated Acquire. For a verified
stop, request after-stop explicitly with the old grant and identical work from the same client. The
controller checks current policy and the interrupted attempt, then queues the original occurrence at
its original age for a fresh Warden decision. Preserve the stopped record for this check. Never rerun
an uncertain command to recover a lost reply.

### Local client eligibility

A client can run only its own exact command on its authenticated, configured non-controller PC. The private
connection reader checks the consumed assertion against the live session and reads the peer's working directory
and node configuration location. The controller resolves the Git common directory, revision, working tree and
pool files there. It compares the complete request, including definitions, needs and estimates, on every bind.
A changed session, process incarnation, boot, project, source, policy or installed release invalidates the offer.

An installed project needs a unique command rule and the matching declaration and lock. A declared route needs
private reach to that same fixed PC and fresh evidence for its capabilities and locked tools. A remote route,
missing required profile or device assignment cannot be converted to local execution. An explicitly authorized
legacy diagnostic retains its restrictions. Outside installed projects the authenticated client's existing local
rights apply only when the checkout has neither a fleet declaration nor an installed ref. That path permits no
transfer. Neither path issues a managed job or gives the PC a worker role.

Fresh inventory and the broker check member ownership, holds, exclusivity, hard totals and outstanding charges
including shared memory. Unknown required capacity blocks placement. Before use and on reclaim, compare the
current authority with the exact journal attempt and durable client lease. Missing evidence leaves the work
visible to Warden without an executable placement.

### Recover a shell grant

1. Inspect the outstanding grant, its lease and its Warden decision. A disconnected or stopping client still
   occupies its members and allocation. Leave the journal and holds intact. Restore the existing authenticated
   node session and the same installed policy. The running client can reclaim by grant ID with fresh evidence
   of its process incarnation, directory and exact work. Reattachment starts nothing.
2. After daemon restart the single restored broker checks client custody separately from transport receipts.
   A reservation that never passed the durable start check can be withdrawn. For a started lease, provide
   the node's exact observation through the custody reconciler. Unknown, mismatched and running observations
   keep the charge. If the node was unavailable during restore, reconcile again when it has evidence.
3. With the lifecycle installed, Acquire adds the authenticated origin host in `Orrery-Client-Local`
   alongside `Orrery-Client-Terminal: 1` and fills the grant's existing request ID. Terminal alone
   retains the legacy notification path. Run, gate and kindless commands use the same local exchange.
   The original client's locked parent thread holds the Linux exec trap while the node checks the
   `Arm` JSON request against the confirmed grant, ordered members, peer and stopped child. A refused
   or mismatched reply kills the child before its first instruction. Detaching opens the barrier.
   No socket, token or barrier descriptor is passed to the command. At exit, `waitid(WNOWAIT)` keeps
   kernel status readable while `BeforeReap` posts the live binding on the same sessions socket.
   The client checks the returned terminal record, reaps and sends only the grant selector to Status.
   Only the private observer's authenticated event can settle the matching process,
   decision, attempt and lease. Check the journal for one result and release. If acknowledgement is missing,
   reconcile against that same attempt before doing anything that could repeat the command.
4. To stop work, hold its member and wait for verified stop. The stop claim survives restart. Free the
   member when it may run again. Only an explicit after-stop request from the authenticated client can
   return the occurrence to Warden at its original age. A new start requires a new decision and grant.

### Origin node custody on Linux

The remote node builds its observer with the sessions forwarder and the same config directory as its
agent. This does not enroll a worker. The controller form has no observer. The authenticated outbound
channel activates a generation and calls `ClientObserver.Dispatch`. Without that channel, local requests
cannot authorize a start. The forwarder ties the Acquire challenge to its original Unix connection until
the stream ends. Association consumes the challenge once. Current checks the live same-user socket peer,
start ticks, boot, machine and absolute cwd again. A lost confirmation cannot be used to launch after
reconnect.

On sessions.sock, POST JSON `ClientLocalRequest` to `ClientLocalPath` with exactly one of `arm` and
`beforeReap`. Success returns a `ClientRecord`. The CLI starts its own process group under a parent
ptrace exec stop and waits for the trap on the spawning thread. Keep the child stopped until Arm returns
the exact live binding. The node checks the tracer thread, parent, pidfd credentials, group leader, start
ticks, cwd, executable file and complete argv. Only the parent detaches. A substituted image, an
interpreter rewrite of script argv or an unresolvable PATH fails closed. Invoke an interpreter explicitly
when its identity and arguments must be observed. No attach privilege or change to ptrace policy is needed.

BeforeReap sends back the live binding without a result. The node polls a pidfd independently of the
stream and reads the zombie's kernel wait status before the parent reaps. This requires Linux pidfd
information and same-user procfs access, including the ptrace read check on the child's io file.
A stop pins the leader and its observed group descendants individually. An unrelated group member
blocks stop. Settlement requires positive termination evidence and no remaining live group member.
Processes escaping the group are outside this mechanism. It is not a sandbox for hostile same-UID code.

Keep the node state directory and its private `client-custody` subdirectory intact. Each grant has a
hashed filename and an owner-only record replaced atomically under a directory lock. Reconnect using the
same machine and inspect the exact journal attempt. The original peer may reclaim a matching live
child. A retained exit or stop survives restart and redemption, including a lost reply. Acknowledgement
leaves a tombstone with the event and attempt to prevent reuse. A stopped occurrence needs explicit
reoffer. A missing process, premature reap, changed identity, unreadable state or incomplete group
observation leaves the charge unresolved. Restore access and inspect again. Never delete the record
or repeat work to manufacture evidence.
