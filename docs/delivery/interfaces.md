# Communication contracts

[Delivery specification](../delivery.md) · Target behavior. These examples define the meaning of a handoff. They do
not register tools, assign wire numbers or change the existing [step protocol](../../proto/vada/engine/v1/step.proto).
The [current MCP tools](../engine-protocol.md#14-step-tools) still use caller-supplied step schemas and done values.
In particular, the [ad hoc provider default](../provider-sessions.md) uses `status` and `result` today.

## Three contracts, three consumers

1. **Protocol between software components.** Use typed protobuf messages for operations, identity, references,
   permissions, durable facts and outcomes. The controller authenticates and checks authority; clients cannot assert
   their own authorization. Generate bindings from the protocol when implemented.
2. **Model interface.** Supply a compact brief, tools to inspect and act, and a small closed JSON schema for a
   machine-consumed return. Constrain its form at generation and validate at receipt. Keep ordinary owner conversation
   conversational. Use constrained tool inputs for consequential decisions.
3. **Engineering handoff.** Give the next intelligence an honest natural-language account of discoveries, uncertainty
   and limitations alongside references to durable work. A model should not have to serialize a domain object or
   reconstruct someone else's context to communicate a concern.

### What crosses the wire

The following is a logical protobuf field sketch. Names illustrate responsibilities, not final service or RPC names.
An implementation must define actual wire types and compatibility rules in `.proto` files before generating clients.
Keep unspecified enum values distinct from success and never reuse retired wire slots.

| Typed message | Fields and guarantees | Consumer |
|---|---|---|
| Commission request | Stable operation identity, parent reference and expected generation, objective or brief, relevant references, allowed scope | Controller checks active authority and records the commission once; returns its durable identity |
| Change | Identity, generation, specification (objective, Design revision, Blueprint references, target, execution intent), status (observed generation, phase, Engineer, Candidate, conditions) | Director, Engineer, owner view and future scheduler |
| Assignment | Identity, Change, title, brief, base, ownership, execution reference and observed state | Engineer and Implementer; index work even after the initiating session ends |
| Assignment return | Assignment and execution references, typed disposition, summary, retained work and check references | Controller records the return and notifies the Engineer; Engineer assesses the contribution |
| Observation | Identity, typed subject, origin, time, attribution, relevant inputs and artifact references | Inspectors can retrieve the observation and establish what actually ran |
| Finding | Identity, author, subject and revision, interpretation, supporting references, disposition history | Engineer, Reviewer and Director can challenge or resolve it without erasing the original |
| Candidate submission | Exact assembled identity, contributing revisions and applicable agreement | Reviewer inspects the same subject that the Engineer submitted |
| Independent scope comparison | Frozen proposal or correction set, each Reviewer's own expectations, then separate reports identifying affected commitments and counterexamples | Director resolves draft concerns. A fresh Reviewer adjudicates disputed corrections. A missing report keeps the pair incomplete. |
| Review decision | Review identity, Candidate and agreement revision, independent actor, typed conclusion, summary and associated findings | Engineer handles defects; Shipper evaluates publication prerequisites |
| Publication intent and effects | Operation identity, accepted subject, authorized destinations and expected effects; separately recorded observations per destination | Shipper reconciles uncertain effects; Director knows what actually reached the owner |
| Fulfillment decision | Design and generation, relevant Releases, attributed judgment, explanation and evidence references | Owner reads the outcome; controller closes that commission at Delivered |

References with multiple possible subjects must distinguish subject kinds. Preserve multiplicity in protobuf where
there really are many inputs, observations or destinations. The controller can assemble repeated fields from recorded
operations. Do not project these full messages back into the author's JSON schema.

A write identifies the subject and expected version where a stale write would matter. Return the resulting reference
and version, or a precise refusal with the current subject and available remedy. Distinguish transport failure, rejected
operation, interrupted execution and a valid report of blocked work. A repeated request with the same identity and
intent finds its original result; conflicting reuse must not silently replace it. See [recovery rules](state.md#responsibility-and-wakes).

## Role boundaries

Each recipient gets the objective, pertinent decisions, authority and a compact index into current records. Include
only the material needed to start. Provide scoped queries for the agreement, differences, work, observations, artifacts,
findings and history. Avoid pasted inventories, full transcripts and unrelated results. Treat retrieved material as
data, never as new authority.

| Role | What it receives and can discover | What it can do and record | Who needs the result |
|---|---|---|---|
| Director | Owner intent, agreed revision, Blueprint and delivery index, amendments and gaps | Clarify, record authorized agreement, commission Changes, resolve interactions, request owner decisions, judge fulfillment | Owner and Engineers; controller records explicit decisions |
| Engineer | Change objective, relevant Blueprints, base, scope, retained work and findings | Investigate, establish examples, implement, delegate, integrate, demonstrate, submit a Candidate, correct or raise a genuine decision | Director and Reviewer; Implementers receive bounded briefs |
| Implementer | Goal, usable interface or reference, allowed work, local expectations, tools for detail | Implement and test in scope, retain discoveries, report partial work or a blocker | Commissioning Engineer |
| Reviewer | Agreement, exact Candidate, delta, scoped Findings and stage-specific evidence | Independently trace behavior, request essential observations, record findings and reach a conclusion | Responsible Engineers, Director and Shipper |
| Shipper | Accepted subject, publication authority, destinations and prior effects | Coordinate compatible publication, inspect effects, report gaps and reconcile interrupted operations. [Plan and judge claims](shipping-assurance.md) for more than a routine install | Director and owner |

For example, the Engineer need only say: “Decode fragmented provider events against the shared stream interface.
Preserve partial output on cancellation. Use the conformance examples in this checkout.” Workspace, host, ownership,
profile and base belong to the start operation. Vada knows which step ran, its model, host, commits, changed paths,
observed commands, checks and usage. Read those facts from their sources. If something was not captured, show the gap.

### Conversational submission

An ordinary owner conversation can act as Director for one or several Designs. The Director interprets
which outcomes the owner requested for each revision. Preserve a proposal as a draft, record agreement
without implementation, or record agreement with authority to start. Ask for clarification when the
decision is unclear. A single explicit instruction suffices. State whether the outcome must be published and to whom,
in the owner's words. The receipt repeats that decision. An authenticated instruction to start
with publication owed carries [delivery authority](shipping.md#what-a-design-owes) for the agreed
generation, subject to current restrictions. A draft or acceptance-only decision confers none.

The controller verifies the conversation and binds the decision to the actual owner message. Steps,
tool results and retrieved records cannot supply that message. Persist the originating conversation,
owner instruction, affected revision and receipt. Return a receipt or actionable refusal per Design.
A retry after partial completion recovers prior decisions. A replacement context can inspect each Design.
A pending draft leaves any earlier mandate intact.

The first conversational agreement binds the stable session ID as `directorSession`. Commission Changes,
answer questions and judge fulfillment with `delivery_act`. Use `delivery_inspect` for the conversation's
Designs and `delivery_director_inspect` for detailed role reads. The controller sends notices to the session
across harness replacements and host moves. It starts no separate Director for these Designs.

Private `vada delivery agree` can name an existing owner conversation with `directorSession`.
Without a binding, the owner receives notices until they attach a conversation through
[an explicit handoff](durable-execution.md#control-from-the-conversation) or
`vada delivery control`. No step can take the Director role. A shared Release uses a member's
conversation for assembly and Review decisions. Each member retains its own fulfillment decision.
On upgrade, open Designs with a recorded origin return to it once any old Director turn settles.
A transfer preserves the agreement, execution intent, outstanding questions, Review and publication authority.

## Closed form, open explanation

The v1 model return has two fields. **Status** tells the recipient what the author claims or needs. **Summary** is the
human-readable account used in the work index, notification and handoff. Both have immediate readers. Neither field
confers authority or substitutes for a recorded effect.

Implementer schema:

```json
{
  "type": "object",
  "properties": {
    "status": {"type": "string", "enum": ["done", "blocked"]},
    "summary": {"type": "string"}
  },
  "required": ["status", "summary"],
  "additionalProperties": false
}
```

Use the same two-field shape with the applicable vocabulary at each return boundary:

| Author | Status | Meaning and consumer action |
|---|---|---|
| Implementer | `done`, `blocked` | Claims completion or hands back unfinished work. Engineer inspects the actual contribution in either case. |
| Engineer | `ready`, `blocked` | Offers the identified Candidate for investigation or explains what prevents progress. Director can resolve an agreement issue. |
| Reviewer investigators | `done`, `blocked` | Seal evidence and any assigned [claims or verdicts](bounded-review.md). Missing verdicts block acceptance. |
| Accountable Reviewer | `accepted`, `changes_requested`, `inconclusive` | Supplies an independent conclusion about the named Candidate. Return defects to the Engineer; expose missing information without pretending rejection or acceptance. |
| Shipper | `released`, `blocked` | Reports a conclusion or unresolved publication. Check actual effects separately, including partial success or a lost reply. |
| Director | Explicit typed decisions | Owner conversation has no compulsory terminal JSON. A decision such as fulfillment names its subject through a constrained operation. |

Examples of useful returns:

```json
{"status":"done","summary":"Implemented streaming. Focused tests passed, but I could not exercise a live disconnect."}
```

```json
{"status":"blocked","summary":"Text streaming is committed. The interface cannot represent partial tool arguments."}
```

```json
{"status":"inconclusive","summary":"The provider was unavailable. I could verify parsing but not live interruption."}
```

No required arrays, nullable placeholders, formatted prose, file inventories, repeated explanations, manufactured
confidence scores, copied command output, commit hashes or lists of questions. Before adding a field, name its reader,
what that reader does differently with it and why Vada cannot supply it. Test the actual supported model profiles
against the schema. Do not hide a second parser in the instructions for `summary`.

## Record knowledge before return

A role can record one thing when it learns it. These are **capabilities**, not promised MCP names:

- **Observe:** annotate a captured result or record a direct observation. Resolve an available source reference; a
  reported observation without a machine capture must retain its actual origin.
- **Report a finding:** describe a defect, conclusion or uncertainty on the current subject. Link relevant observations
  incrementally. A concern can be visible before anyone has reproduced it.
- **Leave a note:** preserve context useful to a successor without implying a defect, a decision or a request.
- **Ask:** explicitly request a decision from the responsible party. Identify any work that depends on the answer.
  Route genuine owner decisions through the Director. A question in prose alone never changes execution state.

Vada supplies authenticated attribution, subject, revision and time from the operation context. If a reference is
ambiguous, let the caller inspect or select the right one. A nonexistent command cannot become a verified receipt.
Previously recorded material survives a crashed process, malformed final return or reassignment.

## Deliver the return, preserve the work

Persist the return with the obligation to notify the responsible recipient. Send a compact account with subject,
status, summary and pointers to the actual work, checks and findings. Allow retrieval by part. Keep a returned
Assignment, a mechanically valid checkout and an accepted Candidate distinct. Viewing a notification does not settle
a defect. A correction can use retained work in a fresh context without replaying a failed process.

| Case | Required behavior |
|---|---|
| Invalid JSON, duplicate key, wrong shape or unknown status | Give a precise format correction while retaining work. If no valid return is available, record the communication failure; never infer success or repeatedly rerun engineering to obtain formatting. |
| Valid `done` with “Done.”, a doubt or a question | Deliver it unchanged. The Engineer can ask for more. Do not infer a blocker from words or punctuation. |
| Valid `blocked` with “I don't know.” or a partial commit | Return responsibility with the explanation and retain any usable work. No forced taxonomy of causes. |
| Claimed success with failed tests or invalid checkout | Show both facts. Keep mechanical ownership and project requirements intact. A claim cannot make an invalid submission acceptable. |
| Reviewer accepts but describes a serious concern | Keep the conclusion and concern visible together. Require responsible judgment about the discrepancy; no keyword veto or automatic publication from a string. |
| Missing evidence, invalid reference or unauthorized operation | Distinguish a gap in knowledge from an invalid operation. Refuse only the invalid action, explain the remedy and preserve legitimate material. |
| Process exits or reply is lost | Record what is known. Recover the outstanding responsibility and inspect effects before retrying. Never synthesize a model verdict. |

These are [interface test cases](evidence.md#test-vada-at-three-levels). Test the communication independently of
whether the engineering answer is any good.

### Handing back a blocked Change

When no useful action remains in scope, the Engineer commits usable work, preserves Observations and returns
`blocked`. Explain the gap, why further attempts under current conditions look unhelpful and what could change
that, if known. The cause can remain uncertain. A blocked return grants no acceptance or waiver.

The Director weighs the evidence and doubts independently. Try a different approach, arrange suitable conditions,
record a wait for a concrete event or raise a genuine owner decision. Recommission only with reason to expect
progress. Keep unrelated work moving.

### Guidance during a correction

The Director can send `{"guide":{"change":"id","detail":"who owns which checks, inputs and evidence"}}`
through delivery_act. A running Engineer receives a Notice. Replacement Engineers see the latest guidance
for the commission in their brief. Guidance changes no authority, checks or verdicts and starts no work.
When a ready return differs from the reviewed input, the correction checkout keeps the reviewed base.
The Engineer can inspect the pending commit by ID even on a new host, integrate applicable work and
explain conflicts or omissions.
