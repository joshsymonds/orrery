# Shipping across Designs

[Delivery specification](../delivery.md) · Running behavior, 25 December 2026.

A project with a delivery mandate or a shipping policy gets one release queue per repository. Vada decides from the current
records which accepted Candidates ship next, when, and why. The Shipper carries out that decision. Each Director
still judges fulfillment alone.

| Read | For |
|---|---|
| This page | The policy file, the owner's controls, what each role sees and the limits |
| [Selection](shipping-selection.md) | How work is ordered, how long it waits and when a batch freezes |
| [Acceptance and assembly](shipping-acceptance.md) | What makes a combination accepted, and how a conflict is corrected |
| [Guidance](shipping-guidance.md) | The project's own instructions, and how they travel with a Release |
| [Artifacts](shipping-artifacts.md) | Trusted packages and shared builds |
| [Publication and rollout](shipping-effects.md) | Guards, health checks, uncertain writes and rollback |
| [Plans and evidence](shipping-assurance.md) | What a Release owes, which claims hold a write back and what fulfillment sees |
| [Guarded operations](guarded-operations.md) | Commands of the project whose effects are no file on this host |
| [Journeys](journeys.md#shipping-acceptance--24-december-2026) | The evidence |

## Start from the conversation's checkout

With a committed [project configuration](../command-placement.md#schedule-from-a-new-project),
use `repository: "."` and the full current HEAD as `base` in `delivery_submit` from the checkout
root. For both local and remote projects the controller retains that commit and its history on submission,
including drafts. Later submissions from the same checkout add their bases to the same repository.
The Shipper associates the original location with that repository's queue when the
node reports the same Git checkout identity. A replacement at that path gets its own identity.

The agreed base supplies the environment. [Public scheduling](fleet-scheduling.md) follows the
original checkout’s project rules on compatible enrolled hosts. Later Designs refresh that
automatic configuration. An explicit Delivery environment takes precedence and remains under
owner control. When the policy names a branch under `refs/heads/` or `refs/remotes/`, Vada
stages the branch tip on submission and advances the shared ref only upon agreement. A divergent branch requires reconciliation. The optional
`.vada/shipping.json` still controls queue policy. Neither configuration file grants publication
authority. A verified [instruction to start](operator.md#from-a-conversation) delegates delivery
for that generation when the agreement requires publication.

## Talking to the Shipper

The inbox shows a Shipper while the project has an open, unarchived
conversation, a reported terminal pane, a pending schedule, an open Design
or an unfinished release batch. An idle queue or saved Shipper history alone
does not keep the project in the inbox. When the project becomes active again,
the same Shipper and conversation history return.

Open the purple Shipper row for the project. An empty thread has no holder.
Reading it shows the controller’s current queue without enrolling the project,
starting a model or waking a Release. A configured idle queue has no pending
work. An unconfigured project has no known queue. Neither grants publication
authority.

Both terminal panes and ordinary sessions use the controller’s project
key. A host reports checkout roots with its heartbeat. The controller
returns directories of ordinary sessions and saved conversations on that host. On the next heartbeat
the node checks admitted paths for deeper checkouts, so grouping can take
two heartbeats after a start. These reports only group checkouts on that
host. A recorded Delivery workspace can identify a
controller queue even after its Design closes if that queue still exists.
When separate queues share a physical checkout, the Shipper lists each
agreement path with a queue ID. Include one exact queue ID in each request
while those paths share the conversation. A follow-up can refer to a hold
in the last answer you saw when you name that same queue again. A stale ID
cannot redirect your request to a remaining queue.

The controller maps a local repository, its subdirectories and linked Git
worktrees to one project. Independent clones have distinct queues, even with
the same name. Delivery workspaces use their recorded host and repository.
A remote checkout without a verified mapping cannot change a queue.
A fresh inspection by its node can establish the project for defaults before
the first Design. Clients group by the opaque repository ID and
address the thread by its session ID. The displayed name, host and directory
are context only. Start and Schedule retain the selected checkout’s host
and directory even when the Shipper represents several checkouts.

You can send before checkout discovery finishes. Once the controller
identifies the project, the inbox shows one Shipper. Opening it includes
the earlier exchanges in event order. Marking the listed Shipper seen marks
the histories currently joined to it, even before the first send at that
address. A membership change replaces the open view. A reconnect can also
replace the view when the saved cursor could include another Shipper’s
messages. Earlier pages follow the current membership. The original addresses
and receipts still work for reading and retrying. A new message to an old
address cannot change the queue. Reopen the listed Shipper before asking
for a change. Conflicting workspace records leave the remote checkout
unconfigured.

### Before the first Design

Ask the project Shipper “How should we schedule and deliver here?” It checks
the committed scheduling configuration, shipping policy and delivery guide
when present and asks the Scheduler for current capabilities and preferences.
It can suggest terms. Opening a checkout, a suggestion or a project file
grants nothing. No extra configuration file is required for this conversation.

The Shipper can show a proposed set of changes. To accept the whole offer
in the answer you just saw, say “Adopt those shipping defaults.” You can
include a scheduling instruction in that reply. The offer applies only to
that checkout and version of its defaults. Ask for a new offer if they change.

One answer can address both services. For example, “Prefer builder for this
project. Keep private inputs there. Deliver future Designs to west, exclude
east, verify the smoke test and restore on failure.” The private input
restriction narrows existing grants to that enrolled machine. A preference
alone leaves access unchanged. The reply separates the shipping decision
from the Scheduler result. Before asking either model, Vada saves which
project defaults and scheduling policies the turn started with. If a restart
interrupts the answer, a newer spending limit still wins. The shipping part
can still succeed independently. Vada records both decisions before applying
either and reuses them on retry. If an interrupted prompt predates this
record and has no saved decision, Vada asks for a fresh instruction.
If either result is uncertain, ask about current settings before trying again.

Project defaults follow the original Git project across linked worktrees
and retained submissions. Another clone has separate terms. The owner can
ask for the current terms, set a project hold, change batching or release
windows, add or remove destinations and exclusions, change the verification
or recovery requirements, or revoke project delivery. Revocation prevents a
new automatic grant and stops pending publication, including file installs.
Rollback still needs its own approvals and respects holds. Ask to restore
the configured wait or batch limit to remove a timing override. Setting zero
instead requests no wait or an unlimited batch. Removing a preference leaves
unrelated limits in place.
A standing default is separate from authority for the current Design.
The Shipper receives the current constraints on starting a Release.

### Operating the queue

Ask “Why is publication held?” to see current instructions and next actions.
For a large audience, ask about an exact member by name for the current
decision, its source and destinations. If a member and a Design share a
name, distinguish them explicitly, as in “For Design list require audience
target west.”
After a single eligible hold, “lift that one” refers to the hold in that
reply, even after reconnecting. If several holds were shown, name the exact
ID from the reply. A stale reference cannot withdraw a replacement hold.
When the owner starts a follow-up with the latest answer in view, clients
copy its prompt’s `prompt_id` into `SayRequest.observed_prompt_id`. When
visibility is uncertain, they leave it empty. Retries keep the original
value, including an empty one.
If another reply has intervened or the sender saw none, the owner needs
to identify the target explicitly. A duplicate send returns its original
receipt. The model sees the preceding exchange and fresh queue facts.
Clients can still read earlier turns from the transcript.
For a compound instruction, name its exact ID. “Lift just the hold on
list/demo” keeps the batching, windows and approvals of that instruction.
If replacing the timing would override a later decision, specify the new
terms explicitly. Withdrawing it in full removes all its terms. A simple
implicit lift never withdraws a compound instruction.

Name the Design when granting a mandate, holding a Change, changing batch
size or wait, setting windows, approving an effect or command binding, or
dissolving an unfinished batch. Specify the exact command and its effects
for a binding. Put the command last and quote each argument containing
spaces, as in “For list bind inspect to git status -- ‘release notes.md’”.
A binding alone grants no writes. For a publication grant,
revocation or stopped rollout, name the Design/Candidate pair and the exact
destinations involved. For example, “Revoke list/list-candidate at /srv/app.”
A changed audience records what is owed. Existing checks and grants still
apply. The Shipper records the operation and generation or explains the
conflict. A changed Design may require a fresh request.
The conversation can also answer an outstanding owner question or retry a
blocked delegated Shipper under its existing mandate. Questions for a
Director stay with that Director.

Both the Shipper and [Scheduler](fleet-scheduling.md) use the registered
owner device’s ordinary message receipt and conversation history. A fresh
owner message supplies intent. Quotes and historical messages are context.
The controller records the selected operation before applying it and uses
the same identity across retries. An unconfirmed outcome calls for a fresh
status check. A message in chat never confirms publication.

## What a Design owes

An agreement can state `publication` and, in the owner's words, the `audience` that must have the outcome.

| `publication` | Meaning |
|---|---|
| `PUBLICATION_REQUIRED` | Accepted work is owed to the audience, even if every Change targets Accepted. Fulfillment is refused until each owed member has it, or the owner amends the agreement. |
| `PUBLICATION_ACCEPTANCE_ONLY` | The Design ends at Review. Nothing ships, and it cannot name destinations, an audience or a Change with the target Released. |
| Not stated | As in older agreements. Each Change's target decides, and without a target its artifact or destinations do. |

An amendment that does not mention them keeps both. The view gives the decision in force under `scope`.
For a new conversational agreement, omission selects the approved project default or ends at acceptance.
If the owner approved concrete destinations alone, those names supply the default audience.
Check the agreement's bounds and the current project limits. A later expansion of project permissions
does not expand an existing agreement.

The Director or the Shipper resolves the audience once with the action `audience`: its members, what established them
and when they were observed. The owner can use the same control. **That freezes the membership.** A host that joins later
is not owed anything. After that, a role can change it only with the owner's current message. It can still add a way to
reach a member, and never drops one that was named. A destination that two members share serves both.

| Member state | Meaning |
|---|---|
| `AUDIENCE_STATE_REQUIRED` | Owed. With `offline` it stays owed and gets the work when it reconnects. |
| `AUDIENCE_STATE_DEFERRED` | Still owed, but nothing is attempted there. The Design stays open. |
| `AUDIENCE_STATE_EXCLUDED` | Not owed by this Design. A Release stops waiting for it, unless a write there has started. |

The audience defines who is owed the outcome. A [standing owner mandate](operator.md#delegate-delivery)
covers its required destinations within any narrower authorization. An audience alone gives no authority.
Without authority a member shows as outstanding, and a grant for a place outside the audience
publishes nothing there. When a Design states its publication, a later grant adds to the earlier ones, and only `revoke`
takes a destination away. A Candidate whose submission names destinations is owed only there.

Accepted work that is owed gets a Shipper even when no artifact, publisher or grant exists. Its Release is marked
`discovery`. It can read, resolve the audience, propose a route and report what is missing, and cannot write. It runs
once for each Candidate, and again after an amendment. Its Director is told the result. When a write becomes possible, the same Release continues,
or the queue takes the Candidate into a batch.

## Projects without a policy

A [delivery mandate](operator.md#delegate-delivery) lets the Shipper choose its procedure
without registering a publisher or supplying a policy. A private owner instruction with
both `mandate` and `repository` set to true covers authorized Designs that explicitly require
publication in this repository, including later Designs. A Design-specific mandate covers
only its current generation. Joint publication requires effective authority for every source
and acceptance of the actual assembly. Existing checks, holds, windows and revocations
still apply. The Shipper records separate observations
and confirmations. Hosted checks follow confirmed source publication or the first confirmed
destination. They run alongside deployment.

### Without a delivery mandate

A project that never enters the queue ships as before. Each accepted Candidate with a destination starts its own Shipper
at once, by itself. No health check runs. A revoked or expired grant still stops a write.

An owner instruction or a relation between Changes puts the whole repository in the queue. **Its work then waits until a
policy defines the publisher, the health checks and their deadlines.** The view shows the blocker `publisher` with `no
shipping policy`. No Shipper starts, except to [investigate](#what-a-design-owes) work that its Design states is owed. A grant authorizes a destination and defines none of this. Withdrawing the
instruction, or closing the Design that recorded the relation, ends that constraint but leaves the project in the queue.
To release the work, commit a policy and agree a Design with a destination on a base that has it.

A Release that had already started is refused at its next write. If it wrote nothing, the queue ships it again under the
policy. If it had begun to write, it keeps its receipts and finishes without the policy's health checks once a publisher
is defined.

## The policy file

Track `.vada/shipping.json` in the project. Vada reads it **at the base of an agreed Design**, never from a
Candidate, so a Candidate cannot widen its own permissions. The newest agreed base that descends from the one in
force supplies the policy for the whole repository. The view names its Git blob as the version.

```json
{
  "waitSeconds": 1800,
  "limit": 3,
  "windows": [{"days": ["mon", "tue", "wed", "thu"], "start": "09:00", "end": "16:00", "zone": "Europe/Berlin"}],
  "base": "refs/heads/main",
  "interface": [{"id": "wire", "command": "./check-wire", "assertion": "Client and server read the same fields"}],
  "stages": [
    {"name": "canary", "destinations": [{
      "path": "/srv/canary/app", "publisher": "local-executable", "approvals": ["grant"],
      "verify": {
        "running": {"pidFile": "/srv/canary/app.pid"},
        "checks": [{"name": "smoke", "argv": ["/srv/canary/smoke"], "expect": "ready"}],
        "deadlineSeconds": 120, "retrySeconds": 10
      },
      "rollback": {"approvals": ["owner-rollback"], "verify": {"running": {"pidFile": "/srv/canary/app.pid"},
        "checks": [{"name": "smoke", "argv": ["/srv/canary/smoke"]}], "deadlineSeconds": 120}}
    }]}
  ],
  "artifact": {"configuration": "release", "build": "make dist", "output": "dist/app", "trusted": "/srv/packages"},
  "hosted": [{"id": "ci", "command": "scripts/hosted-ci.sh"}]
}
```

| Setting | Meaning | When it is absent |
|---|---|---|
| `waitSeconds` | The longest that ready work waits for a companion somebody named | No wait |
| `limit` | The most entries in one batch, subject to owner instructions. The tightest effective limit among members applies. | No limit |
| `windows` | When a write may start | Always |
| `base` | The full name of a ref whose commit a Candidate must contain | The revision that each destination has from here. Work that would need two unrelated ones waits, and the view asks for a `base`. |
| `local` | Array of shell commands required for each source and combined revision before publication | None |
| `interface` | Additional checks required when combining sources. Each has a unique ID, a command and an assertion. | No additional checks |
| `stages` | The [destinations](shipping-effects.md#a-destination) in rollout order. The path identifies one, and `id` is optional. Leave out `expect`: Vada reads it. | No publisher, so nothing ships |
| `artifact` | How to get an executable Git does not track. `trusted` is a directory of accepted packages named by their SHA-256. | Only a tracked executable ships |
| `hosted` | Commands that run beside the rollout and never hold it back | None |
| `integrator` | The command that makes [the commit to publish](shipping-acceptance.md#a-commit-that-the-project-prepared), for a project that signs its releases | An accepted revision ships as it is |
| `bindings` | Commands that a [guarded operation](guarded-operations.md) may use, with every effect they can have | Only those that an owner instruction defines |

A destination can list what it `exposes`: resources that pick up the content it holds by themselves, such as a machine
that installs whatever a shared pin names. `{"resource": "/srv/main/app", "how": "an ordinary switch"}` keeps a warning on a
stopped Release while the destination holds it and that resource does not. Name a later destination by its `id` or path.

A destination can also be a resource that only the project's own commands change:
`{"path": "service:api", "publisher": "guarded-transition"}`. The queue then decides when work for it ships and with what,
as for a file: companions, windows, holds, the current base, the `integrator` and the checks all apply. Its
Shipper plans [guarded operations](guarded-operations.md) instead of a `publish`, and each still needs its own permission. A
policy has either such destinations or files, because one batch cannot have both. Name what the audience gets, such as
each host's service. A push or a pin on the way there is an operation and no destination.

`"approvals": ["grant"]` requires publication grants from the Designs served at that destination. Any other
name needs an owner instruction with that name in `approve`. An unknown setting makes the whole policy invalid.
Work then waits, and the owner of each accepted Candidate gets a notice.

The policy's commands run as the controller user on this host. Agree only on bases whose policy you trust.

## The owner's controls

All go through `vada delivery control` with the usual Design, generation and operation ID.

```sh
echo '{"designId":"list","part":"shipping"}' | vada delivery inspect
echo '{"designId":"list","generation":1,"operationId":"freeze","shipping":{"text":"Nothing before the demo","hold":true,"repository":true,"until":1798200000000}}' | vada delivery control
echo '{"designId":"list","generation":1,"operationId":"thaw","shipping":{"text":"The demo is over","withdraw":"freeze"}}' | vada delivery control
echo '{"designId":"list","generation":1,"operationId":"urgent","shipping":{"text":"Ship outside the window","ignoreWindows":true}}' | vada delivery control
echo '{"designId":"list","generation":1,"operationId":"apart","shipping":{"text":"Ship these one by one","dissolve":"ship-1f0c…-batch-2"}}' | vada delivery control
echo '{"designId":"list","generation":1,"operationId":"later","audience":{"source":"The laptop is away until Monday","members":[{"target":"laptop","state":"AUDIENCE_STATE_DEFERRED","reason":"Away until Monday"}]}}' | vada delivery control
echo '{"designId":"list","generation":1,"operationId":"back","rollout":{"candidate":"fixed","reason":"Smoke fails","rollback":["/srv/canary/app"]}}' | vada delivery control
```

| Control | What it does |
|---|---|
| `shipping` | A [`mandate`](operator.md#delegate-delivery) covers a Design generation or the repository. Other instructions include `hold`, `waitSeconds`, `limit`, `windows`, `ignoreWindows`, `approve`, or the `effects` or `binding` of a [guarded operation](guarded-operations.md). These can cover the Design, one `change`, one `destination` or, with `repository`, every Design of the project. `from` and `until` bound it in Unix milliseconds. `withdraw` ends an earlier one by its operation ID, or by its ID in the view, such as `list/freeze`, from another Design. `dissolve` ends an unfinished batch by its ID. Its members then ship one at a time, and a single member waits for a new grant. |
| `grant` | As before, and decided for each destination by itself. `expires` ends it at a time. `revoke` removes authority for the named destinations. A grant for fewer destinations narrows a Release that has written nothing, unless its Design states its publication. |
| `audience` | Resolves who must have the outcome, or changes it. A change lists only the members that differ. See [What a Design owes](#what-a-design-owes). |
| `rollout` | Answers a stopped rollout. Without `rollback` it looks again, repeats a failed build or retrieves a named package again. If the rollout stopped because a destination had changed, it may then replace what is there now. None of these happens without a decision. With `rollback` it restores those destinations, once their own approval is there. A hold also stops a rollback. `incident` names the [incident](#release-incidents) it answers, and the decision is refused once that is over. With `verify` it repeats the health checks of what is confirmed and writes nothing. `transition` and `settled` answer a [guarded operation](guarded-operations.md#when-it-stops). |
| `deliveredElsewhere` | Records that a route outside this controller already told the owner of an incident. It decides nothing. See [below](#when-another-route-told-the-owner). |

A combination has no authority of its own. A `grant`, or a `shipping` instruction for one Design, is refused on its record
with the names of the Designs that can take it. Instructions with `repository`, `withdraw` or `dissolve` work there. To
pause a combination sets its batch aside. To withdraw it dissolves the batch, like `dissolve`.

The view shows for each target what is Ready and Coming, with exact Changes, blockers and dependencies. It gives the
decision, the reason, the rules with their sources and the next wake time. Its `version` counts the queue's decisions, so
`afterVersion` waits for the next one. Under `batches` it shows members, receipts,
health, and the builds, checks and Reviews that a combination took, for every unfinished batch and the latest ten. `obligations` lists what every open Design of the
repository still owes, and `scopes` its audience, member by member, with what each one has and lacks. A conversation that owns one Design can read this view, so it can see the names of others there.

## What the roles do

- **A Director or an Engineer** records with `relate` that a Change ships with another (`companion`), after it
  (`requires`) or apart from it (`conflicts`). The same role can end one with `withdraw`. Vada infers no relation from
  timing or file names.
- **An Engineer or a Shipper** reads what a Candidate lacks with part `acceptance` and its ID, and asks for it with
  `request`. A repeated request starts nothing.
- **A Shipper** starts when a write is permitted, not when the work is accepted. One `publish` carries the plan as far
  as it can go, through every stage. Vada continues after a wait without another model turn. For a stopped rollout
  the Shipper has `rollout`, within the approvals that exist. For more than a routine install it records a
  [plan and judges its claims](shipping-assurance.md).

## Combinations

The Shipper integrates the accepted Candidates with the target. The batch records the source revisions,
target, result and evidence under its ID. A batch grants no authority. Each source must still be accepted,
every required project check must pass on the revision to publish and the Release must satisfy all its grants.
A new signature, a merge or a moving target does not commission another Review.

Vada prepares a clean merge directly. For a conflict or failed check the Shipper uses a writable Engineer
turn to resolve the problem and submit the result. That turn cannot publish. The publication turn checks
the integration, including affected interactions and the project's own instructions. Seek independent
judgment on specific uncertainties. Directors resolve incompatible requirements and involve the owner for
changes to intent or authority. A Review already under way at upgrade keeps its obligations.

The frozen policy supplies local checks and, for multiple sources, interface checks. An identical command
occurrence on the same revision in the same environment may reuse its passing receipt. Evidence from the
sources and earlier attempts remains attributable to its original inputs and can inform focused testing.
Only checks actually run are counted in the queue. A failed check blocks publication.

A project can name an [integrator](shipping-acceptance.md#a-commit-that-the-project-prepared) to prepare
a signed commit with the proposed tree. Publish that exact checked revision. If the target advances, the
queue replans against it. A checked correction for the same ordered sources can merge forward with it.
The new result must still pass its checks. If the correction conflicts, the Shipper gets the retained revision.

**A batch that nobody can move on now does not hold up other work.** It may wait for a correction, a hold, a decision
about its Review or a stopped rollout, or sources that cannot be assembled. A build may have failed, a destination may be
unreadable, or no single base may contain what its destinations hold. If other work could ship meanwhile, the
batch is set `aside` and the target goes to that work. An earlier batch that was set aside goes before new work. The
batch comes back, with everything it has done, as soon as it can go on and the target is free or held by a batch that
cannot. During a second correction it keeps its place, so that later work cannot move the base under it again and again.
A hold or a pause still takes the place away, because the correction cannot go on then. Vada looks once a minute
whether a build or a destination that blocked a batch was repaired. The batch's `detail` says what it waits for.

A batch is set aside only while it has written nothing. Its Release is then withdrawn and planned again when it comes
back, so that it replaces what the destinations hold by then. Its acceptance stands and is not repeated. Its Shipper ends
with that Release: Vada stops it, refuses to retry it, and starts a new one for the new plan. A stopped rollout keeps
its plan until it is decided.

A single Candidate is also combined with the target when the target moved past its base. If the base moves while a
rollout is half done, the destinations that are left get a new combination. The sources need compatible approved
execution inputs, including private bindings. A joint delegated Release requires a mandate for each Design.
The file publisher installs one executable, so its sources must agree on that artifact. A delegated Shipper
can deliver distinct outputs under the respective mandates.

## One Release for several Designs

The batch freezes each Candidate's authorized destinations and takes their union for the Release. The record
that ships the batch keeps the complete ledger. A shared effect happens once and each member it serves gets
the same effect ID. A private destination gets authority and credit only from the Designs that cover it.
Receipt links commit independently. A restart in between continues with the Designs that lack them. **Released** and
health are separate facts. Each Director receives one notice, when both are known, and decides for its own Design. A receipt or
hosted result that arrives after Delivered is added to the history and starts nothing.

Each Design is Released when it has the receipts for its own audience. Its Director can then close it, retiring
its wakes and ending its mandate. The shared Release can continue under the remaining Designs' authority.
If the Design that holds the Release closes first, the batch ends and the remaining Designs ship what they
still lack in a new one.

## After a rollback

A batch whose software was removed everywhere is dissolved, and nothing counts as shipped by it. The same members do not
ship again until one of them changes or the owner grants one again. If some destination still has the software, the batch
names it, and it stays the base there.

A Release also finishes what it began after its Design was amended and its Candidate retained. If a Design ends while the
result of a write is unknown, Vada reads the destination and records the result, and writes nothing.

## Release incidents

An incident is one occurrence of something that a Release waits for and time alone does not bring. It is derived from
the saved rollout and queue, and committed before anyone hears of it. After a crash at any point the next pass finds the
same incident and raises the same alert.

| `condition` | What happened | Choices offered |
|---|---|---|
| `stopped` | A write, an activation or a health check failed or has no known result | Look or try again, replace a changed destination, restore what can be restored |
| `blocked` | A failed build, an unreadable policy, no publisher, a plan that cannot be made, or a guarded operation whose command is no longer approved as it was planned | Prepare the package again or start another Shipper, when that is possible |
| `authority` | A grant or a named approval is missing or expired | Give it, for each Design |
| `unresolved` | The Shipper ended before a confirmed result and named no event that it waits for | Start another Shipper |
| `unreported` | Another route told the owner, and no record here explains it yet | None until the outcome is known |

A hold and a revoked grant are the owner's own decisions, so they raise nothing. Neither does a window, a transient
retry or an offline destination.

Each incident has an `id` that stays the same however often it is found. The ID of a stop is that of its effect with the
number of decisions so far, so a decision followed by another failure is a new occurrence. The incident shows
the stage, destination, observed and expected facts, evidence IDs, and what is published, `untouched` or restored. Under
`exposures` it names what can still pick the version up. `actions` holds each choice as the exact control that carries it out,
with the approvals that it `needs` first.

- **The owner** gets one alert in the [inbox](../reference.md#client-inbox) for each occurrence, on every device, also while
  the Shipper still runs. A combined Release raises one that names every Design. The alert states the outcome
  and never what a command printed. That stays in the record. When the incident ends its alert is cleared. A verified
  recovery replaces it quietly. If a crash cut the raise short and the incident ended before it was repeated, the inbox
  decides: an alert that it took is cleared in the same way, and one that it never took is not raised any more.
- **Every member Design** links the same incident before anything is Released. For each stop its
  Director is notified once, when no Shipper works on the Release any more, and again when the software was
  taken back. The other conditions start nobody.
- **A Shipper and a Director** read open incidents in their brief, in part `index` and, with evidence and actions, in
  `releases`. The view of part `shipping` shows them with the batch. Engineers get defects as Findings.

Reading an alert decides nothing. An answer is checked again when it arrives, so one from an old device is refused after
the incident ended or a later stop replaced it. A stop with exposures stays open after its canary was restored, until the
destination that offers the version was restored too, with its own approval.

### When another route told the owner

A watch that does not depend on this controller can tell the owner that an activation did not report back. Arm it with the
ID that a stop of that effect would have: `<effect>/stopped/<decisions so far>`, from `attempts` and the rollout. Once the
controller is back, record the delivery before anything else.

```sh
echo '{"designId":"list","generation":1,"operationId":"watch","deliveredElsewhere":{"incident":"effect-1f0c…/stopped/0","candidate":"fixed","route":"standby-watch","detail":"no answer by the deadline","delivered":1798200000000}}' | vada delivery control
```

The incident then reaches the inbox quietly and rings no phone. If the controller finds the stop itself, both are the same incident.
A lost connection says nothing about the destination, so the report changes no rollout and offers no restoration. An alert
that the controller raised before the report arrived has already rung. A guarded operation can avoid that: its
[`told`](guarded-operations.md#a-transition) command reads the watch's own receipt before the controller pages anybody.

## Hosted checks

A `hosted` command starts once the first write of the Release is confirmed, on a clean checkout of the released revision.
Hosted CI can test only what was published, so a project that publishes source puts that destination first. When a
[guarded operation](guarded-operations.md) puts the released revision somewhere, the command waits for that receipt, and
no other write starts it. If no operation names the revision, it starts after the whole publication. This holds for a
Release that began as an investigation too.

A failure goes to the Engineer who assembled the Candidate, with the tested revision. For a combination that is the last
source in the batch whose Design is still open. When several Designs ship one identical commit, it is the Design that holds
the Release, or the last one that is still open once that one closed. When none is, the result is kept as history and wakes
nobody. The project’s `local` and `interface` checks must pass before publication. A Design limited to acceptance starts
neither. Historical agreements can still show retired commands. Those commands never become release checks.

A command that exits with 75 found nothing to report. That is `no result`, not a failure: the owner gets a notice and no
Engineer does. A combination stays open until its hosted checks end.

## Shipping Vada itself

Vada's [policy](../../.vada/shipping.json) uses [`vada-release`](vada-source.md#binding-it-to-a-release)
as integrator and binds the signed source, tag and pin operations. Its guarded service stages run in order
on Vermissian, Gnomon and Ultraviolet through [`vada-rollout`](vada-fleet.md#binding-it-to-a-release).
The owner approves and installs the [host configuration](../../.vada/helpers/fleet/site.md) separately.
Each write still needs a grant covering its effect.

By default, follow the [delivery guide](../../.vada/delivery.md) and record the audience once at rollout
selection using live online evidence. An excluded machine can still pick up the pin through an ordinary NixOS switch.
A selected machine that disconnects remains owed. The first online workstation serves as canary, builder
and independent watch for the controller.

After the push, [`scripts/hosted-ci.sh`](../../scripts/hosted-ci.sh) waits up to half an hour for the GitHub run
of the revision and then follows it. Investigate failures in parallel with deployment. **Do not wait for hosted CI.**

## Limits

- A required member that is offline keeps its batch open. Later work for the same destinations waits behind it until it
  returns, or the owner defers or excludes it.
- A Design gets receipts only for its own accepted Candidate. If another Design's Release happens to contain the same
  commit, that is not attributed to it.

- `local-executable` on the controller's host is the only publisher of files. The journeys use separate directories as hosts.
- `base` is read from a local ref. Something has to fetch it, or work is combined with an old base and refused at its push.
- A repository is recognized by the exact path in the agreement. Two checkouts of one project are two queues.
- Work competes for its first destination in stage order. Changes linked by requirements use their first common
  destination in stage order, breaking ties by name. Once frozen, they stay in that queue. Before each write,
  the grant, holds, windows and base of that destination are read again.
- A batch waits in place while its Review simply runs. Only one that needs somebody is set aside, or whose commit the
  project's `integrator` cannot examine. That one is examined again each minute, and its owner is told once for each
  cause, whatever detail the tool prints.
- A named package is tied to its source by the Engineer's submission and the Review. Vada verifies its digest only.
- A moved base is noticed at the next record change or before a write. No ref is watched.
- A destination that is offline is looked for once a minute. No incident says that its window is about to close.
- An alert names its Release and Design. The clients have no Release page to open from it.
- A changed revision gets fresh checks. The existing Reviews of the sources stand.
- Finished batches stay in the queue's record. Nothing prunes them, or the packages kept for rollback.
