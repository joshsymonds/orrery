# Starting Delivery

## From a conversation

Tell the Director what to record in an ordinary held conversation. One message can cover several Designs
and give each a different mandate. For example, “Keep search as a draft, agree the catalog Design without
starting work, and start implementation of the comparison Design.” The Director interprets your intent
and calls `delivery_submit`. Ask about the result in the same conversation. The Director can use
`delivery_inspect` to recover the records after a restart.

| Decision | Result |
|---|---|
| `DESIGN_DECISION_DRAFT` | Save a proposal. An existing agreement and its execution stay in force. A first draft has no agreement or work authority. |
| `DESIGN_DECISION_AGREE` | Record an agreed revision with implementation authority withheld. |
| `DESIGN_DECISION_START` | Record an agreement with implementation authority. First authorization queues a Director to commission Changes. A prior explicit pause on authorized work survives amendment. |

The controller checks the caller, the source and text of the latest owner message, the revision and prior
use of that message for this Design. **The Director judges the meaning of the message**, including which
Designs it covers. Use conversational submission with trusted agents and repositories. These decisions
cannot authorize publication. Use the private owner commands for publication settings and for control
of running work.

### Tool and CLI example

After the owner says “Save list as a draft”, the session can use the following CLI call or pass the
same JSON to the MCP tool. The owner does not need to run a command.

```sh
orrery tool delivery_submit <<'JSON'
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
echo '{}' | orrery tool delivery_inspect
echo '{"designId":"list","part":"agreement"}' | orrery tool delivery_inspect
```

For an agreement, include an absolute `repository` on the **controller**, a full Git commit in `base`,
`intent`, and `blueprints` with distinct IDs and expectations. Include any constraints and mandatory checks.
For a draft, supply intent, identifiers and the owner decision. The owner can withdraw a first draft
through `delivery control` with generation zero and `EXECUTION_INTENT_WITHDRAWN`. For any update supply
`expectedGeneration` (zero before agreement) and `expectedDraft` (the pending draft operation ID, if any).
Omit the content to use that draft or, when there is none, the current agreement. Otherwise provide the
complete replacement. The default role profiles below apply to new agreements.

Read every entry of `results`. A successful entry gives the decision, generation and execution state at
that commit. A refusal affects only that item. An identical retry with the same operation ID returns the
original receipt, including after restart. Inspect current state before amending. An owner message supports
one decision per Design. A later message can authorize another decision. Quote the latest full message in
`ownerInstruction`. A message predating support for verified prompts cannot be used for a new submission.

A commissioned Director can use the same tool for its own Design following an owner message sent by
`delivery tell`. Other commissioned roles and ordinary steps cannot submit. Upgrade the controller and
node together for remote conversations. The node verifies the session and the controller keeps the
repository, model profiles and execution on its own host.

## Private owner commands

Run the owner commands on the Linux controller host in a shell outside a held session. They use
`orreryd --sessions` and its private Unix socket. You can select a private daemon with
`orrery --socket PATH delivery …`. The [protobuf definitions](../../proto/orrery/engine/v1/delivery.proto)
give the complete request and response fields. The service accepts protobuf JSON through the CLI.

## Agree and authorize

Prepare a trusted Git checkout, a full base commit and named model profiles on the controller host.
This example records an agreement with execution paused and no publication grant. Substitute the actual
absolute repository path and commit before calling it.

```sh
orrery delivery agree <<'JSON'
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
  "checks": ["./check"],
  "authorizeWork": false
}
JSON
```

The controller keeps the agreed commit reachable under `refs/orrery/retained/`
in the private repository. Read the returned generation. An explicit `tell` can start a Director conversation
before work is authorized. Implementation remains paused. To authorize work, send the complete revised agreement under a new
operation ID with `expectedGeneration` set to that generation and `authorizeWork` true. The Director
can then commission Changes. For existing work the Director supplies its full commit as the Change's
`revision`. The agreement's base remains the comparison point. The Director can name other Change IDs in
`integrates` so an Engineer can read their contributions and submit a combination.

A publication grant adds `artifact`, a repository-relative executable tracked in Git, and `destinations`,
absolute local filenames in existing private directories. Each installation can replace the regular file
at that path. Omit destinations to withhold publication. A submission can select a subset. Give the
Shipper a profile explicitly in `profiles`. Other keys and defaults are Director (`astra-high`),
Engineer (`opus-high`), Implementer (`haiku-medium`) and Reviewer (`opus-high`). Choose names available
in the controller's role definitions. A missing profile is a launch failure.

If the agreement names the artifact and Shipper but withholds destinations, you can
authorize an accepted Candidate later without changing its agreement or repeating Review.

```sh
echo '{"designId":"list","generation":2,"operationId":"allow","grant":{"candidate":"fixed","destinations":["/private/bin/list"]}}' | orrery delivery control
```

If publication stops short, inspect the actual effects first. A Director can exercise a confirmed destination while others are still pending. After the Shipper
ends, an owner can issue a fresh grant for remaining or additional destinations on
that accepted Candidate before Delivered. The new grant replaces the destination
list. Prior attempts and receipts remain visible, even for destinations removed
from the grant. Released applies once every currently requested destination is
confirmed. Orrery rechecks the files when relying on earlier receipts after a retry or a fresh grant.
A new agreement requires a current assessment or an
explicit retention decision before publication.

Use a private destination directory that supports Linux unnamed temporary files and
no-replace renames. The installer checks content under a directory lock and keeps staging files
in that same directory. Reserve the `.orrery-publication-` prefix for it. Coordinate with any
other writer to the directory. An unrelated writer can race replacement of an existing file.
A Release capture runs the destination itself. Orrery verifies its identity and content before and
after execution. Changes at either endpoint are detectable. A transient substitution in between
that leaves no trace is outside this guarantee.

Only grant work in projects you trust. Commands, checks and provider processes run as the controller
user. Git ownership checks constrain the retained contribution. They cannot confine a malicious process
running as that user. Keep credentials out of commands, arguments, prompts and captured material.
The controller bounds and redacts command output. Redaction cannot recognize every private value. It can also mask ordinary prose
that resembles a credential, including a word following `password:`. Check the
stored account for `[redacted]` if this distinction matters.

## Read, pause and recover

```sh
echo '{}' | orrery delivery inspect
echo '{"designId":"list"}' | orrery delivery inspect
echo '{"designId":"list","part":"history"}' | orrery delivery inspect
echo '{"designId":"list","part":"observations","id":"before"}' | orrery delivery inspect
echo '{"designId":"list","generation":2,"operationId":"pause","execution":"EXECUTION_INTENT_PAUSED"}' | orrery delivery control
```

The first read lists open Designs. Naming a Design retrieves its record even after closure.
Use `part` to read the index, agreement, work, observations, findings, history or releases.
For `diff` give the Candidate ID. A positive `afterVersion` waits for a later committed version.
The owner can resume authorized work with `EXECUTION_INTENT_ACTIVE`, or end the mandate with
`EXECUTION_INTENT_WITHDRAWN`. A pause prevents new discretionary work and survives amendments to authorized work. Use `stop` with an execution ID
to stop queued or running work, including a running step after withdrawal or Delivered. Withdrawal leaves confirmed external effects in place.
Stopping an Implementer reports the partial result to the Engineer. Stopping an Engineer leaves the Change blocked until a decision to retry or reassign it.
Orrery stops running work after withdrawal. At Delivered it stops omitted work and
lets the Director finish the closing turn. Running roles can record evidence, notes,
waits, questions, answers, acknowledgments, assessments and dispositions during pause.
A Director can record fulfillment from existing evidence. An Engineer can submit a committed revision. Review and checks stay queued until resume.
A wait for the event `resume` wakes on the owner's return to active execution. Read owner notices
in `work` and use `acknowledge` with the notice ID to mark one read. Answering a question uses
`signal` with the event ID, independently of that acknowledgment.

A control can instead set `replaceEngineer` to a Change ID, `retry` to a failed, blocked or inconclusive execution ID,
or `signal` to an object with the requested `event` and an explanatory `detail`. Repeat the same
operation ID and request to recover a lost response. A different decision needs a new ID. Inspect
uncertain publication attempts before requesting recovery. Installation compares the actual executable
with the accepted Git blob before replacing anything. If a capture started and its outcome is
unknown, inspect the command's effects before choosing a new operation. The controller will not
rerun it with the same ID.

In the original single-Reviewer protocol, if a Reviewer returns inconclusive and a mandatory check has failed, Orrery records the
answer to the Reviewer's question immediately. Automatic continuation waits for the
Candidate's mandatory checks to pass. The answer itself does not retry the check.

For a mandatory check, use the Candidate's `runningCheck` ID with `stop`.
Use the failed check Observation ID with `retry` to repeat that check on the same
current Candidate. The Director or an Engineer on that Candidate can do this with
`retryCheck` and the same Observation ID. The earlier result remains in history.
See [bounded parallel Review](bounded-review.md) for scope, targets and limits. On an incomplete
Review the owner through Control or the Director through Act may send
`{"discovery":{"candidate":"fixed","risk":"unverified interaction with interrupted writes"}}`
with the usual Design, generation and operation ID. Inspect the prior gap and remaining budget first.
Step retry cannot reopen discovery.

Only with the original single-Reviewer protocol, either role can use `retryReview` with the Candidate
ID to request a new Review of the same commit without repeating checks.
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
author's conclusion. Check exit codes, Findings, verdicts and publication effects remain separately
inspectable. For confirmed publication attempts, `changed` distinguishes installing a new file
from confirming the executable already in place. Released records publication. Delivered records the Director's judgment and closes the
mandate. Later regressions require a new commission. Owner messages and reported
Observations can still be recorded after closure without reopening work. For example,

```sh
echo '{"designId":"list","generation":2,"operationId":"device-report","observe":{"text":"The phone displays []","subject":{"kind":"SUBJECT_KIND_RELEASE","id":"fixed"}}}' | orrery delivery control
```

The index gives a recent selection and the total Observation count. Use `observations`
with an ID for a particular result or omit the ID for history.

## Checks, handoffs and evidence

Mandatory checks and captures run with a reduced environment. They keep
`PATH`, `HOME`, `USER`, `LOGNAME`, `SHELL`, `TMPDIR`, `XDG_CACHE_HOME`, locale
and time zone settings, `SSL_CERT_FILE`, `SSL_CERT_DIR`, `NIX_SSL_CERT_FILE`,
`NIX_LD` and `NIX_LD_LIBRARY_PATH`. Orrery sets the working directory,
`TERM=dumb` and `GIT_TERMINAL_PROMPT=0`. Set project-specific values such
as `GOFLAGS` in the check command or project script.

In bounded Review, the assembling Engineer handles failed checks after an accepting or waiting
decision. Use `retryCheck` on the Observation after repairing setup. For a code defect, submit
the correction for focused closure and fresh checks. Include failures in any Review correction
batch. An incomplete Review goes to the Director.

Each mandatory check starts with a fresh worktree of the Candidate. Dependencies installed in
the controller's main checkout or an Engineer's worktree stay there. For a trusted project, configure
a repeatable installation command in the controller repository's local Git configuration. For example,
a project with a committed npm lockfile at the root can use this command.

```sh
git config --local orrery.checkSetup 'npm ci --no-audit --no-fund'
```

Orrery reads this setting for each attempt, including retries and recovery. Global configuration and
includes do not supply it. Setup runs in the fresh worktree under `sh -ec`, with the same reduced
environment and time budget as the check. The check runs in a separate shell. Install only ignored
files and use the Candidate's locked inputs. Keep secrets out of the command and its output.

The check Observation links to a separate setup Observation with the command, output and exit status.
If setup fails, moves HEAD or leaves non-ignored changes, the check stays unsatisfied with no exit
observed. After fixing setup, retry the failed check by its original Observation ID. Changing the
setting alone does not repeat past checks. Remove the setting with `git config --local --unset orrery.checkSetup`.

Each mandatory check has a start and an outcome in history. Set `checkTimeoutSeconds`
in the agreement when the project requires a time limit per command. Omitting it leaves
the duration to the project. A timeout retains partial output and the reason. A controller
interruption leaves the start without an outcome. Recovery runs the check in a new
checkout, so use repeatable checks and keep publication in the Shipper's operations.
After a hard kill a child can outlive the controller. Dirty checkouts are retained.
Clean completed checkouts can be removed while the retained Git revisions remain reachable.
For a single Change, `{"submit":{"id":"fixed"}}` takes the committed revision.
For assembly, include the Change IDs in `changes`. An explicit destination subset must
still be authorized when offered for publication. Otherwise the current grant applies. The checkout checks separately record scratch files. If the verified
commit is unchanged, Review proceeds on that exact revision in its own workspace.
Later commits stay on the Engineer's return. Review examines the submitted revision.
A commit outside the assigned paths remains reachable with an explicit scope fault.
A revised commission can adopt it when the new scope covers the work.

Only an original single Reviewer can use `consult` with a focused question. The specialist works read-only on
that Candidate. The specialist can report disagreement in a Finding. The commissioning Reviewer
gets its answer and decides the Review. To end a turn while waiting for advice, use
the returned specialist ID as the wait event and return `inconclusive`. Routing a correction after an earlier disposition
preserves that assessment and leaves the new correction open until answered.
An Implementer asks its Engineer first. A running asker gets a notice of an answer,
and a wait that already has an answer returns it inline. A role can include source
references in `artifacts` on an observation or finding. A reported source is attributed
to its author. Orrery does not fetch arbitrary paths or treat the report as a capture.

Compare the timestamps in history for commission, submission, Review, check and Release.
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
echo 'How will the empty case behave?' | orrery delivery tell list 2 clarify-empty
echo '{"designId":"list","part":"history"}' | orrery delivery inspect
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
generation and execution. Changing only profiles or check timeouts
applies to future starts, including queued roles, without advancing the agreement generation. If an Engineer or original single Reviewer
cannot start, inspect the owner notice, correct the profile and retry that execution.

After an amendment the Director can retain a Change on the same base using `retain`
with a Change subject and explanation. Its running Engineer and Implementers receive
the new generation and a notice to consult the revised agreement.

The Director can also use `retain` with a Candidate subject and explanation
when independent acceptance still applies. Orrery reuses applicable passing
checks and runs uncovered commands on the retained revision. A failed
check remains outstanding. Use its Observation ID with `retryCheck` when
ready to repeat it without repeating Review. A new mandatory
check must pass before fulfillment, even for a previously published Release.
Removing a check preserves its historical result, including a failure.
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
