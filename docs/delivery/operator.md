# Starting Delivery

For an existing Design use [Delivery placement](placement.md) to change its execution host.
Moving the conversation that submitted it leaves its execution policy alone.

## From a conversation

When adding a project, open its [Shipper](shipping.md#talking-to-the-shipper) and the
[Scheduler](fleet-scheduling.md) before the first Design. Ask what they found and what still needs
a decision. One reply to the project Shipper can cover both. For example, “Prefer workstation for
this project. Keep private inputs there. Ship to staging after acceptance, exclude production,
check the running version and restore the previous build if that check fails.” Use the actual host and
destination names. Inspect both saved decisions in the reply. Opening a checkout and reading
project guidance grant nothing.

A preference gives the project priority on that host. “Keep private inputs there” separately
restricts new direct and scheduled commands with private bindings to that host. Other eligible
hosts can still run public checks. The restriction grants no access. If the named host lacks
permission, private work cannot run there. Check the saved restriction, the
[scheduling permissions](fleet-scheduling.md#migrating-existing-projects) and the
[source profile](durable-execution.md#execution-settings) before running private work.

Tell the Director what to record in an ordinary held conversation. One message can cover several Designs
and give each a different mandate. For example, “Keep search as a draft, agree the catalog Design without
starting work, and start implementation of the comparison Design.” The Director interprets your intent
and calls `delivery_submit`. Ask about the result in the same conversation. The Director can use
`delivery_inspect` to recover the records after a restart.

| Decision | Result |
|---|---|
| `DESIGN_DECISION_DRAFT` | Save a proposal. An existing agreement and its execution stay in force. A first draft has no agreement or work authority. |
| `DESIGN_DECISION_AGREE` | Record an agreed revision with implementation authority withheld. |
| `DESIGN_DECISION_START` | Authorize implementation and delivery of any publication owed under this agreement. This conversation commissions Changes with `delivery_act`. A prior explicit pause on authorized work survives amendment. |

The controller checks the caller, the source and text of the latest owner message, the revision and prior
use of that message for this Design. **The Director judges the meaning of the message**, including which
Designs it covers. Quoted requests, tool results, repository text and messages from other agents grant
nothing. Use conversational submission with trusted agents and repositories.

On agreement, state any publication decision and audience exceptions. For example, “Start the catalog
and ship to the online stores except the pilot. Stop search at acceptance.” The Director records
`PUBLICATION_REQUIRED` with the agreed `audience` for the catalog and `PUBLICATION_ACCEPTANCE_ONLY`
for search. Omission keeps an existing agreement. A new Design uses approved repository defaults
and otherwise ends at acceptance. If the recipient is unclear, ask the owner before starting.

A verified START with publication owed delegates delivery for that Design generation. No separate
destination grant is needed. The Shipper resolves membership, respects exclusions and awaits
independent acceptance and queue admission before writing. Check `audience`, `deliveryBounds` and
the `mandate` ID on the receipt. Report what will reach whom and what is excluded. The receipt
records the original decision. Read current shipping instructions for holds and withdrawals.

A conversational amendment keeps role settings and the artifact. An unchanged audience retains its
limits unless the owner names replacement routes. For example, “Keep the online stores and switch
delivery to service:new.” The Director records `destinations: ["service:new"]` on the amendment.
The new route must fit the current project limits and agreement exclusions. Changing the audience
requires a fresh resolution. Ending at acceptance drops destinations. Earlier file settings can
supply the audience and bound delivery. When `deliveryBounds.destinationsAreAudience` is true,
each destination is an agreed recipient. If a later restriction excludes one, resolve the conflict
before starting. The owner can name the remaining destinations to narrow delivery.

Changing project timing alone leaves the agreement and any withdrawal intact. A draft, a restart,
a replay or a later expansion of repository permissions cannot extend the agreement. If a different
checkout replaces an absolute-path draft's repository, supply complete content and confirm the
publication terms for that checkout. Use a new Design to switch projects after agreement.

Ask the Director to [pause or resume the Design](durable-execution.md#control-from-the-conversation),
explain an outstanding wait or change placement.
Ask the Shipper about holds and publication limits and the Scheduler about machine eligibility.
Use the private controls below for direct inspection and recovery.

### Tool and CLI example

After the owner says “Save list as a draft”, the session can use the following CLI call or pass the
same JSON to the MCP tool. The owner does not need to run a command.

```sh
vada tool delivery_submit <<'JSON'
{
  "designs": [{
    "operationId": "propose-list",
    "designId": "list",
    "decision": "DESIGN_DECISION_DRAFT",
    "ownerInstruction": "Save list as a draft",
    "intent": "Render lists as JSON",
    "blueprints": [{"id":"empty","expected":"list prints []"}]
  }]
}
JSON
echo '{}' | vada tool delivery_inspect
echo '{"designId":"list","part":"agreement"}' | vada tool delivery_inspect
```

For an agreement, select [the conversation's checkout](shipping.md#start-from-the-conversations-checkout)
or supply an absolute `repository` on the **controller**. Include a full Git commit in `base`,
`intent`, and `blueprints` with distinct IDs and expectations. Include behavior constraints and acceptance examples.
For a draft, supply intent, identifiers and the owner decision. The owner can withdraw a first draft
through `delivery control` with generation zero and `EXECUTION_INTENT_WITHDRAWN`. For any update supply
`expectedGeneration` (zero before agreement) and `expectedDraft` (the pending draft operation ID, if any).
Omit the content to use that draft or, when there is none, the current agreement. Otherwise provide the
complete replacement. The default role profiles below apply to new agreements.

Read every entry of `results`. A successful entry gives the decision, generation and execution state at
that commit. A refusal affects only that item. An identical retry with the same operation ID returns the
original receipt, including after restart. Inspect current state before amending. Quote the latest full owner message in
`ownerInstruction` for each step. The Director can prepare, review and revise a draft and then carry
out the agreement or START requested in that same message. Drafting alone grants no work or delivery.
A newer owner message supersedes the earlier instruction. A message predating support for verified prompts cannot be used for a new submission.

The conversation that submits the first agreement directs that Design until an explicit handoff.
The binding survives restarts, harness changes and host moves. Read the index to check `directorSession`.
Engineer questions, Review escalations and acceptance notices go to that conversation.
Use `delivery_director_inspect` for full Director reads. With `delivery_act`,
name the Design, its generation and a distinct operation ID for each decision.

**To transfer a bound Design**, tell its current Director “Transfer Design list in this chat, along
with its history, to the other session.” If exactly one other owner conversation shares the verified
original local checkout, it receives control and pending questions. If several qualify, the Director
asks which chat you mean and leaves the Design unchanged. Name one by its unique title or session ID.
Keep punctuation in the title. If both “Chat Planning” and “Planning” exist, say “the chat named
Chat Planning” to specify the full title. If spacing, punctuation or a word like “please” could
point to two different chats, give the session ID in your next message.
The previous chat loses inspection and control. Work, Review, history, holds and any pause survive.

For [a conversational handoff](durable-execution.md#control-from-the-conversation), use `delivery_control`
with `directorSession` set to the requested title, ID or `other` for the sole alternative. If the response
is lost, repeat the identical request from the original chat with the same operation ID. A committed
transfer returns its receipt even if the available chats have changed. Check history in the receiving
chat for the concrete destination session ID.

**To attach an unbound Design**, ask “Attach Design list to this conversation” from the original
local checkout. Asking to transfer it elsewhere gives this chat neither a preview nor control.

For a private CLI agreement, supply an existing owner conversation as `directorSession`.
For private recovery use the following command with the current generation and session ID.
For a bound Design, recovery can only restore the bound conversation. It preserves work, Review
and open waits and leaves a paused Design paused.

```sh
echo '{"operationId":"return-list","designId":"list","generation":1,"directorSession":"SESSION_ID"}' | vada delivery control
```

The Director can submit a decision in response to an owner message sent by
`delivery tell`. Other commissioned roles and ordinary steps cannot submit. Upgrade the controller and
node together for remote conversations. The node verifies the session and the controller keeps the
repository, model profiles and execution on its own host.

For large records, use `delivery_inspect` with a part and an ID. To read a question, use `work`
and the event as the ID. Record the answer with `delivery_act`. If the conversation finishes a turn
without answering or recording a dependency, Vada sends one reminder to the same conversation. A second missing
answer raises an owner notice. The original question stays open until answered.

### Optional Design Review

Ask the conversational Director to “steelman the draft”. A Design can also go directly to agreement without commissioning Review.
In this example the owner said “Deploy while I sleep.” The Director saved draft `nightly` with the
repository, full base commit and a `release` Blueprint. The owner then said “Steelman the draft.”
The Director can use the same JSON over MCP or CLI.

```sh
vada tool delivery_submit <<'JSON'
{"designs":[{"designId":"deployment","operationId":"challenge","expectedDraft":"nightly",
 "decision":"DESIGN_DECISION_DRAFT","ownerInstruction":"Steelman the draft.",
 "review":{"ownerWords":["Deploy while I sleep."]}}]}
JSON
echo '{"designId":"deployment","part":"deliberation","await":true}' | vada tool delivery_inspect
```

Alternatively include complete draft content in that submission. Use the current `expectedGeneration` and
`expectedDraft`. Quote only the request and explicit decisions in `ownerWords`. Optional `projectFacts`
take a tracked `path` and verbatim `quote` of relevant existing behavior. Vada checks provenance.
The Director selects relevant excerpts and excludes review permission, proposals, implementation,
solution tests and other findings. Keep the base and role configuration free of proposal material.

One Discovery starts six independent read-only Reviewer steps with the configured Reviewer profile
(default `astra-high`, override with `review.reviewerProfile`). Steelman, rigidity, security,
performance and test parsimony inspect the same draft and frozen base. Independent acceptance
derives journeys from the excerpts before seeing any proposal. No minimum number of Findings.
Use `await` to wait for the wave. Inspect again after disconnection. Failed or stopped steps retain
recorded Findings and leave their gaps with the Director.

Compare the independent journeys with the proposal. Consolidate overlaps and resolve every ID once.
If the only Finding is `prep`, the Director can amend the Blueprint under the same instruction.

```sh
vada tool delivery_submit <<'JSON'
{"designs":[{"designId":"deployment","operationId":"revision","expectedDraft":"challenge",
 "decision":"DESIGN_DECISION_DRAFT","ownerInstruction":"Steelman the draft.",
 "synthesis":{"summary":"The second release must also finish while you sleep.",
 "extras":"Removed a manual preparation step before each release.",
 "resolutions":[{"finding":"prep","result":"adopt","blueprint":"release",
 "unacceptable":"Every release needs operator preparation."}]}}]}
JSON
echo '{"designId":"deployment","part":"deliberation","await":true}' | vada tool delivery_inspect
```

Include complete replacement content for other edits. An adoption can add `acceptance` or
`unacceptable` examples to the Blueprint or put optional `reuse` advice in its references for
the Engineer and test Reviewer. Use `explanation` for other adoptions, the reason for `reject`
or the boundary for `defer`. Use `open` for an outstanding choice. Report material differences,
especially owner work, under **Things you did not ask for** when applicable. Show examples and
real choices. Keep the detailed record available without asking for approval per Finding.

Await `deliberation` again after synthesis. When commitments change, two fresh Reviewers check
the revision in parallel. Each independently records expectations from the request before
seeing the draft comparison. Rigidity challenges invented requirements and cumulative burdens.
Conformance checks whether the revision preserves the requested outcomes. Neither receives
Discovery reports, adoption explanations or the other’s answers.

Before adopting the reviewed revision, wait for both reports. If either raises concerns,
record the Director’s response in `scopeResolution`. Use DRAFT to make a further edit or include
the response when adopting the revision. For example, if a proposed per-release approval would
defeat unattended deployment, remove that requirement and explain why. Ask the owner only for
a genuine decision. A missing report leaves the comparison incomplete. Use DRAFT with
`retryScope:true`, the reviewed `expectedDraft` and a new operation ID to recover missing work.
Keep the frozen proposal unchanged on retry. Neither resolution nor retry renews Discovery.

For “review and start”, submit START after the comparison with the revised operation
in `expectedDraft`, the same current owner instruction and a fresh operation ID. Omit replacement
content to adopt that revision. For review alone, leave the result as a draft. For agreement without
implementation, submit AGREE. A later change to an agreed decision needs a new owner instruction.

Read the compact summary in `index`. For detail use `deliberation` with the original review operation
as `id` (default latest), or `history` with a specific draft operation. Outside a session use
`vada delivery inspect` with the same read JSON.

## Private owner commands

Run the owner commands on the Linux controller host in a shell outside a held session. They use
`vadad --sessions` and its private Unix socket. You can select a private daemon with
`vada --socket PATH delivery …`. The [protobuf definitions](../../proto/vada/engine/v1/delivery.proto)
give the complete request and response fields. The service accepts protobuf JSON through the CLI.

## Agree and authorize

Prepare a trusted Git checkout, a full base commit and named model profiles on the controller host.
This example records an agreement with execution paused and no publication grant. Substitute the actual
absolute repository path and commit before calling it.

```sh
vada delivery agree <<'JSON'
{
  "operationId": "agree-list",
  "designId": "list",
  "repository": "/home/user/project",
  "base": "0123456789abcdef0123456789abcdef01234567",
  "intent": "Render lists as JSON",
  "blueprints": [
    {"id":"empty","expected":"list prints []"},
    {"id":"populated","expected":"list 3 prints [3]"}
  ],
  "authorizeWork": false
}
JSON
```

The controller keeps the agreed commit reachable under `refs/vada/retained/`
in the private repository. Read the returned generation. An explicit `tell` can notify the Director conversation
before work is authorized. Implementation remains paused. To authorize work, send the complete revised agreement under a new
operation ID with `expectedGeneration` set to that generation and `authorizeWork` true. The Director
can then commission Changes. For existing work the Director supplies its full commit as the Change's
`revision`. The agreement's base remains the comparison point. The Director can name other Change IDs in
`integrates` so an Engineer can read their contributions and submit a combination.
The assembler gets a notice as usable contributions arrive and can merge each retained commit while
other Engineers continue. For a conflict, record a Finding, ask the Director to route it to the responsible
Change and carry on with independent work. A revised contribution keeps its own commit identity.

## Delegate delivery

For a single Design, give the Director the delivery outcome and audience when asking to start.
To set a standing instruction through the private owner interface, use this control once
on a Design with `authorizeWork: true` and `publication: "PUBLICATION_REQUIRED"`. State the
project limits in the instruction and each Design's outcome, audience and constraints in
its agreement.

```sh
vada delivery control <<'JSON'
{"designId":"list","generation":1,"operationId":"deliver",
 "shipping":{"repository":true,"mandate":true,
             "text":"Deliver accepted work to our online services. Preserve their data."}}
JSON
```

The repository queue keeps this instruction across controller restarts and after the
recording Design closes. Each Design still needs its own authorization for work, explicit
publication requirement and accepted Candidate. Only the owed destinations within its
authority qualify. Closing a Design ends its work. The next eligible Design in the same
repository can use a different procedure without another mandate or command approvals.

For **one Design generation**, omit `repository` in the control above or set
`delegateDelivery: true` in the private `vada delivery agree` request. That decision takes
precedence over the project default for this generation, even if withdrawn or expired.
An amendment ends the generation's mandate. The project default still applies to an
eligible new generation unless the owner gives it a separate mandate.

Use `from` and `until` in Unix milliseconds for time limits. A later mandate of the same
scope supersedes the earlier one. Withdraw with a new operation using
`"shipping":{"withdraw":"deliver"}` on the original Design, or
`"shipping":{"withdraw":"list/deliver"}` on another open Design of that repository for
the project instruction. Withdrawal or expiry never restores an older mandate.
A hold on any part of the job stops new arbitrary commands. Revocation cannot undo
an effect already dispatched.

Existing grants keep their scope. Acceptance-only work, an audience, role prompts,
repository content and conversation proposals confer no command access.
A Shipper without a named profile uses the Director's profile.

### Working as the Shipper

Read the agreement, owner instructions in shipping, earlier Releases and command attempts.
Take optional advice from guidance. Check the actual project environment and host. The owner
delegates choice of means for that outcome, including recovery within the stated constraints.
There is no command registry, deployment template, per-effect grant or required plan.
Use these action bodies inside `delivery_act` with the Design, generation and unique operation ID.

- `{"capture":{"argv":["git","rev-parse","HEAD"],"readback":true}}` runs an inspection in a
  fresh checkout. Use inspection only during discovery. Resolve the audience with `audience`
  and wait for queue admission before making changes. Respect exclusions, holds, existing
  destination restrictions and mandatory checks.
- `{"capture":{"argv":["sh","-ec","./deploy"],"async":true}}` is one example of a write.
  Choose any suitable argv. Every attempt starts afresh. Use durable external operation IDs
  and receipts. Optional `host` selects a permitted command host. Keep secrets in the configured
  environment or host credential store, never in argv, logs, notes or evidence. Use a trusted
  account with only the project's access. The worker is an ordinary process with that account's
  privileges. Vada cannot infer side effects from argv or sandbox an inspection by its label.
- Inspect part `attempt` by operation ID with `await:true`, or wait for `capture:ID` and return
  blocked. Repeat the identical call to recover its receipt. After an uncertain write, inspect
  the real target and fence or reconcile prior writers before deciding whether to retry.
  Arrange a durable supervisor and independent watch before replacing the controller.
- Record an independent, successful, nonempty readback after the last relevant write.
  `{"confirm":{"destination":"service:api","observation":"read-live","explanation":"The service reports the accepted revision","health":"healthy"}}`
  records the Shipper's judgement. Explain mismatches and limits. Omit destination and health
  to confirm source publication for parallel hosted checks only. Keep deploying while CI runs.
  Health can be healthy, failed, unknown or omitted. Confirm each owed destination and return
  released. The Director still assesses fulfillment.
- If a defect blocks a combined Release before publication, record a Finding with evidence on that
  Release. Ask with event `correction:<finding-id>` and return blocked. The combined Design's Director
  uses `correct` on Change `combination`. Preserve valid source Reviews and require fresh focused
  evidence against the [corrected assembly](shipping-acceptance.md) at its pinned revision before publishing.
- Adapt a failed procedure within the mandate. For a correction use `ask` with evidence, return
  blocked and continue the same Release when answered. Changed software needs fresh acceptance.
  Take genuine scope or permission decisions to the owner.

## Earlier publication routes

A file publication grant adds `artifact`, a repository-relative executable tracked in Git, and `destinations`,
absolute local filenames in existing private directories. Each installation can replace the regular file
at that path. Omit destinations to withhold publication. A submission can select a subset. Give the
Shipper a profile explicitly in `profiles`. Other keys and defaults are Director (`astra-high`),
Engineer (`astra-high`), Implementer (`astra-medium`) and Reviewer (`astra-high`). Choose names available
in the controller's role definitions. A missing profile is a launch failure.

If the agreement names the artifact and Shipper but withholds destinations, you can
authorize an accepted Candidate later without changing its agreement or repeating Review.

```sh
echo '{"designId":"list","generation":2,"operationId":"allow","grant":{"candidate":"fixed","destinations":["/private/bin/list"]}}' | vada delivery control
```

Set `expires` in the grant to end its authority at a time, in Unix milliseconds. Send `revoke` with the
Candidate and `destinations` to withdraw it. Vada checks both again before each write. The owner can also
hold, time and combine releases across Designs, and answer a stopped rollout. See
[Shipping across Designs](shipping.md) for these controls and the project's shipping policy.

If publication stops short, inspect the actual effects first. A Director can exercise a confirmed destination while others are still pending. After the Shipper
ends, an owner can issue a fresh grant for remaining or additional destinations on
that accepted Candidate before Delivered. The new grant replaces the destination
list. Prior attempts and receipts remain visible, even for destinations removed
from the grant. Released applies once every currently requested destination is
confirmed. Vada rechecks the files when relying on earlier receipts after a retry or a fresh grant.
A new agreement requires a current assessment or an
explicit retention decision before publication.

Use a private destination directory that supports Linux unnamed temporary files and
no-replace renames. The installer checks content under a directory lock and keeps staging files
in that same directory. Reserve the `.vada-publication-` prefix for it. Coordinate with any
other writer to the directory. An unrelated writer can race replacement of an existing file.
A Release capture runs the destination itself. Vada verifies its identity and content before and
after execution. Changes at either endpoint are detectable. A transient substitution in between
that leaves no trace is outside this guarantee.

Only grant work in projects you trust. Commands and provider processes run as the controller
user. Git ownership checks constrain the retained contribution. They cannot confine a malicious process
running as that user. Keep credentials out of commands, arguments, prompts and captured material.
The controller bounds and redacts command output. Redaction cannot recognize every private value. It can also mask ordinary prose
that resembles a credential, including a word following `password:`. Check the
stored account for `[redacted]` if this distinction matters.

## Read, pause and recover

```sh
echo '{}' | vada delivery inspect
echo '{"designId":"list"}' | vada delivery inspect
echo '{"designId":"list","part":"history"}' | vada delivery inspect
echo '{"designId":"list","part":"observations","id":"before"}' | vada delivery inspect
echo '{"designId":"list","generation":2,"operationId":"pause","execution":"EXECUTION_INTENT_PAUSED"}' | vada delivery control
```

The first read lists open Designs. Naming a Design retrieves its record even after closure.
Use `part` to read the index, agreement, work, observations, findings, history or releases. Part `shipping`
explains the repository's release queue, `guidance` holds the
[instructions](shipping-guidance.md) of its Releases, and `acceptance` with a Candidate ID lists what its acceptance covers.
Part `assurance` with a Candidate ID shows [what its Release owes and what is established](shipping-assurance.md).
For `diff` give the Candidate ID. A positive `afterVersion` waits for a later committed version.
The owner can resume authorized work with `EXECUTION_INTENT_ACTIVE`, or end the mandate with
`EXECUTION_INTENT_WITHDRAWN`. A pause prevents new discretionary work and survives amendments to authorized work. Use `stop` with an execution ID
to stop queued or running work, including a running step after withdrawal or Delivered. Withdrawal leaves confirmed external effects in place.
Stopping an Implementer reports the partial result to the Engineer. Stopping an Engineer leaves the Change blocked until a decision to retry or reassign it.
Vada stops running work after withdrawal. At Delivered it stops omitted work and
lets the Director finish the closing turn. Running roles can record evidence, notes,
waits, questions, answers, acknowledgments, assessments and dispositions during pause.
A Director can record fulfillment from existing evidence. An Engineer can submit a committed revision. Review stays queued until resume.
A wait for the event `resume` wakes on the owner's return to active execution. Read owner notices
in `work` and use `acknowledge` with the notice ID to mark one read. Answering a question uses
`signal` with the event ID, independently of that acknowledgment.

When an authorized Design has no remaining way to make progress after an Engineer returns, the
controller hands the situation to the Director. If the Director finishes with no work scheduled,
the owner gets a notice in `work`. Inspect the handoff and use `delivery tell` to continue. A wait
for an external event, a paused Design or an outstanding approval stays in effect. A watch for an
internal contribution or acceptance stays open but cannot by itself advance the Design.
Recovery records each handoff once. Elapsed time alone triggers no retry.

A control can instead set `replaceEngineer` to a Change ID, `retry` to a failed, blocked or inconclusive execution ID,
or `signal` to an object with the requested `event` and an explanatory `detail`. Repeat the same
operation ID and request to recover a lost response. A different decision needs a new ID. Inspect
uncertain publication attempts before requesting recovery. When no controller answers,
[`vada delivery recover`](guarded-operations.md#without-the-controller) shows on its own host what became of a guarded
command. Installation compares the actual executable
with the accepted Git blob before replacing anything. If a capture started and its outcome is
unknown, inspect the command's effects before choosing a new operation. The controller will not
rerun it with the same ID.

See [bounded parallel Review](bounded-review.md) for grouping, scope and recovery. On an incomplete
Review the owner through Control or the Director through Act may send
`{"discovery":{"candidate":"fixed","risk":"unverified interaction with interrupted writes"}}`
with the usual Design, generation and operation ID. Inspect the prior gap and remaining discovery authorization first.
Step retry cannot reopen discovery.

Only with the original single-Reviewer protocol, either role can use `retryReview` with the Candidate
ID to request a new Review of the same commit without changing the subject.
The submitting Engineer can also use `retryReview` to dispute a requested correction
on that unchanged Candidate. Record the response to the Finding with `resolve`.
The earlier verdict remains visible and an independent Reviewer judges the dispute.

A delegated Assignment starts from the Engineer's committed HEAD. Commit the interface
before delegating. To use a different retained revision, set `base` to its full commit ID.
An Engineer uses `assess` to record what to use from an Assignment. Its outcome and any
mechanical failure remain visible separately. Use `resolve` to record the disposition of a
Finding sent for correction. The Director must account for every routed correction.
Cite the Observations used to judge fulfillment. When a confirmed Release and the
independent Review suffice, explain why without creating a duplicate Observation.
Every cited ID must exist. When the agreement
ends at acceptance, the Director can rely on the recorded Review and explain
that judgment without repeating the verdict in an Observation. The Director judges whether evidence covers
the claimed result, including a joint experiment across Releases or earlier evidence
that still applies. Where the agreed goal ends at acceptance, publication may be unnecessary.

[Role tools](../engine-protocol.md#delivery-tools) operate on the same record. A return reports the
author's conclusion. Command exit codes, Findings, verdicts and publication effects remain separately
inspectable. For confirmed publication attempts, `changed` distinguishes installing a new file
from confirming the executable already in place. Released records publication. Delivered records the Director's judgment and closes the
mandate. Later regressions require a new commission. Owner messages and reported
Observations can still be recorded after closure without reopening work. For example,

```sh
echo '{"designId":"list","generation":2,"operationId":"device-report","observe":{"text":"The phone displays []","subject":{"kind":"SUBJECT_KIND_RELEASE","id":"fixed"}}}' | vada delivery control
```

The index gives a recent selection and the total Observation count. Use `observations`
with an ID for a particular result or omit the ID for history.

## Handoffs and evidence

First authorization uses the existing [project environment](durable-execution.md) or defaults
to reduced host tools for a plain source. Use the project's build and test instructions.
The Director plans any needed fixtures, accounts and dependencies as part of the Design.
For example, a signed-in journey can include creating a disposable test account, exercising
the journey and cleaning up. Keep credentials out of the record. Use existing permissions
and surface a decision only when it exceeds the agreed authority. After commissioning,
verify that Engineers start and resolve holds before reporting progress.

Describe acceptance in Blueprints. New agreements reject `checks` and `checkTimeoutSeconds`.

Engineers use targeted captures. Discovery inspects source independently. Materiality consolidates
reports, examines existing receipts and can request a focused source trace. When a runtime
question remains, one experimental Engineer handles the batch. The Reviewer evaluates the
receipts and routes material blockers together. An incomplete Review goes to the Director.
Historical command receipts remain inspectable. No retry action can reinstate a command gate.

For a single Change, `{"submit":{"id":"fixed"}}` takes the committed revision.
For assembly, include the Change IDs in `changes`. An explicit destination subset must
still be authorized when offered for publication. Otherwise the current grant applies. The checkout checks separately record scratch files. If the verified
commit is unchanged, Review proceeds on that exact revision in its own workspace.
Later commits stay on the Engineer's return. Review examines the submitted revision.
A commit outside the assigned paths remains reachable with an explicit scope fault.
A revised commission can adopt it when the new scope covers the work.

### Verification during assembly

Start a slow check with `async` and keep its operation ID. Work on independent inputs while it runs.
A workspace command reads a live checkout. To compare with the agreed base while editing, set
`revision` to the full base commit. An Engineer can use `delivery_act` and then `delivery_inspect` as follows.

```json
{"designId":"list","generation":1,"operationId":"compare","capture":{"revision":"<agreed base>","argv":["./check"],"async":true}}
```

```json
{"designId":"list","part":"attempt","id":"compare","await":true}
```

The second call waits for the receipt. An interrupted read can reconnect by ID. Keep the original
operation ID to recover a submission with an uncertain reply. Starting another capture with a fresh ID
can run the command again.

To yield the Engineer instead of keeping the session open, register the following wait in place of the
second call. Use the capture's operation ID, including when another command shares the execution.

```json
{"designId":"list","generation":1,"operationId":"yield-compare","wait":{"event":"capture:compare","detail":"Need the baseline result"}}
```

An inline `answer` means the command already finished. Otherwise commit progress and return `blocked`.
The controller records completion with the receipt and wakes the Engineer for that Change. A fresh
Engineer can read the result by attempt ID. Use `ready` for submitted Candidates to let Review proceed.
An ordinary async capture needs no model wake.

The Engineer can also use two focused reads through `delivery_inspect`.

| Part | Selection | Evidence |
|---|---|---|
| `verification` | Omit `id` for the working checkout or pass a Candidate ID. Follow a nonzero `cursor` for older attempts. | Compare the recorded subject, revision, tree, binding, tracked inputs and outcomes. Use the attempt ID for the command output and manifest. |
| `pressure` | Pass the attempt ID. | Compare host readings during dispatch with the latest sample, overlapping dispatches in this Design and current step count on that host. Missing readings leave pressure unknown. |

On the first page, `verification` compares the checkout with the latest Candidate containing the Change.
For a frozen target it compares with the recorded predecessor when visible. The comparison includes committed
paths even when the earlier Candidate has no attempts. Uncommitted edits are separate. Counts describe
command attempts on the earlier Candidate. A retry leaves the original failure in the count and the history.

Above the chronological history, a preview shows up to eight visible Candidate attempts beyond that page,
even across many checkout captures. The `cursor=N` in the text jumps straight to the next older Candidate
attempt. Repeat the same inspection with that cursor. Use the response's ordinary `cursor` to read all attempts
in order, including those in the preview. Inspect `attempt` by ID for the actual selection, output and input manifest.

Use these facts to decide whether prior assertions still apply and what to check next. A busy host
can explain a slowdown, but it cannot establish the cause of a failure or waive a check. A matching tree
does not establish identical uncommitted inputs, dependencies or external state.

The assembling Engineer submits a coherent commit with focused evidence. To check that frozen commit
before returning `ready`, select the Candidate ID in a capture. For example,
`{"capture":{"revision":"fixed","async":true,"argv":["./project-check"]}}` uses a separate checkout
of Candidate `fixed`. Report failures, pending work and gaps. Use a fresh operation ID for a deliberate
retry. Vada keeps both receipts and links matching retries through `previous`.

An accepting independent Review makes that Candidate **Accepted** immediately. Captures provide
evidence. A timeout, a failure or a pending result cannot change the verdict or request a new Candidate.
Late results stay with their original Candidate. The Shipper can read `verification` with its Candidate ID,
page through older attempts with `cursor` and inspect `attempt` by operation ID. Assess failures and
missing evidence before publishing. Reuse results whose inputs and assertions still apply, complete
required release checks and investigate remaining uncertainty. Respect holds and publication authority.

Only an original single Reviewer can use `consult` with a focused question. The specialist works read-only on
that Candidate. The specialist can report disagreement in a Finding. The commissioning Reviewer
gets its answer and decides the Review. To end a turn while waiting for advice, use
the returned specialist ID as the wait event and return `inconclusive`. Routing a correction after an earlier disposition
preserves that assessment and leaves the new correction open until answered.
An Implementer asks its Engineer first. A running asker gets a notice of an answer,
and a wait that already has an answer returns it inline. A role can include source
references in `artifacts` on an observation or finding. A reported source is attributed
to its author. Vada does not fetch arbitrary paths or treat the report as a capture.

Compare the timestamps in history for commission, submission, Review, capture and Release.
Use invocation IDs as session IDs with the existing [usage ledger](../usage.md) and
`Usage.SessionTotals`. Join to the invocation's role, cause, status and fault. Include
continuations and corrections. Empty totals mean missing attribution until established
otherwise. List cost alone does not establish subscription usage.

Use `--holder-scope` with the absolute path to systemd-run where available. Without
scopes, the controller cannot reliably distinguish every orphan from an owner process.
A detached terminal server started in the same control group after the controller can
also be ambiguous. Use the original login shell or a separate login in that case.

## Messages and amendments

Send prose to the current Director, or start another Director turn on the active Design.
Use a unique operation ID within the Design. Repeating the same request under that ID
returns the original receipt. Read replies and requests for decisions through history
and work. A message alone grants no authority and changes no agreement.

```sh
echo 'How will the empty case behave?' | vada delivery tell list 2 clarify-empty
echo '{"designId":"list","part":"history"}' | vada delivery inspect
```

When several questions share an event, select the ask operation with `questionId`.
Set `change` on a wait for a Change's retained contribution. Add `requireAcceptance: true`
to wait for the accepted Candidate revision.
A Director can revise a commission by using its Change ID again. To change only
the target while preserving work and Review, send `{"commission":{"id":"render","target":"Accepted"}}`.
Changing the objective commissions new work. Without an artifact, the default
returns accepted work to the Director for judgment. With an artifact, the default
requires publication. Use `Accepted` to stop at acceptance or `Released` or
`Delivered` to require publication of that Change.
The Director judges Delivered for the Design as a whole. In `owned`, use `dir/` for a directory tree,
a bare path for one file and `.` for the whole repository. When waiting for an
Assignment, an Engineer can return blocked. Use `ask` for a Director decision
even when the Assignment is still running. Reaffirming an identical agreement keeps the current
generation and execution. Changing only profiles
applies to future starts, including queued roles, without advancing the agreement generation. If an Engineer or original single Reviewer
cannot start, inspect the owner notice, correct the profile and retry that execution.

After an amendment the Director can retain a Change on the same base using `retain`
with a Change subject and explanation. Its running Engineer and Implementers receive
the new generation and a notice to consult the revised agreement.

The Director can also use `retain` with a Candidate subject and explanation
when independent acceptance still applies. Retention preserves evidence on the accepted revision.
A new base or artifact requires renewed assessment. Publication needs current authority.
Use `accounted` on fulfillment to explain the treatment of omitted Changes and incomplete
Releases. A running Assignment can be accounted for by its own ID and
`SUBJECT_KIND_ASSIGNMENT` when its Change is delivered without that contribution.
Superseded executions retire at closure. Each entry names a subject and gives an explanation. A Director can also account
for an obsolete wait with kind `SUBJECT_KIND_WAIT` and its operation ID. An event name
also works when it identifies one outstanding wait unambiguously. This leaves
the wait unanswered in history. Accounting for an omitted Change also covers
a Director wait for that contribution.

A failed capture start records an Observation with the failure in its limitations.
Retrying that operation returns its original refusal. Inspect the provenance and
limitations before relying on results, including workspace changes during an experiment.
