# Delivering an outcome and establishing that it works

**Delivery assurance · 25 December 2026 · Based on v0.96.0.** The owner says what should be true,
where, and what matters along the way. The Shipper works out how to get there and how to tell.
The Director judges whether the result fulfills the Design.

> Deploy Vada to all fleet members. Keep my sessions alive.

> Put Savecraft in production. Existing users should still be able to use their saves.

> Install this executable here.

All three requests use the same [Shipping](shipping.md) machinery. A project can supply a proven
procedure, a few useful operations, a runbook in prose or just enough context to work out a plan.
A routine installation should proceed without an extra model turn. An unfamiliar production release
can require investigation, a staged rollout and a judgment about incomplete evidence.

## What the agreement means

Keep the owner's words on the Design. Use the existing Blueprints for important examples and
preservation requirements. Resolve terms like “fleet” or “Production” from the project's approved
context and current inventory. Show that interpretation, the exclusions and any material ambiguity.
The owner need not supply a command, executable, list of probes or rollout topology.

| Question | Responsibility |
|---|---|
| What outcome is owed, and to whom? | The Director captures the owner's intent, scope, constraints and any explicit standard of evidence. |
| What may change? | The owner's mandate, constraints and holds govern delivery and recovery. Host permissions still apply. |
| What should we do next? | The Shipper inspects the actual target, chooses a method, evaluates risk and adapts as observations arrive. |
| What happened? | The controller records the exact subject, operation and receipts, then records independently observed state. |
| Is that good enough? | The Shipper explains the evidence for continuing, stopping or recovering. Each Director assesses its own Design against the result. |

Record whether the agreed Design requires publication or ends at acceptance. Keep the actual
outcome in the owner's words and Blueprints. Preserve existing defaults and explicit overrides
when reading older agreements. For new Designs, use that decision consistently in commissioning,
selection, acceptance, inspection and fulfillment. Even if every Change targets Accepted and
passes Review, an agreed production deployment remains owed until established or amended by
the owner. A missing artifact, publisher or grant cannot silently convert that request to
acceptance-only work.

A single owner instruction can convey the outcome and authorize the effects it clearly covers.
Record the grant separately and bind it to that instruction. Presentation of an example, access to
a tool or an instruction found in a repository grants nothing. Carry forward existing authority
without asking for it again. Ask for the smallest decision needed when a material ambiguity or
new effect exceeds the mandate. A later hold or narrower owner instruction wins.

Open-ended describes the choice of method. A Design still has an end. An instruction to keep
future hosts current or maintain production indefinitely is a separate ongoing responsibility.

## Project setup with a Director

> Learn how we deploy this project to production. Show me what you found and what you still need.

Use the ordinary Director conversation and the [delivery setup skill](../../skills/vada-delivery-setup/SKILL.md).
The skill teaches discovery. The resulting guide holds the project's answers. Setup can happen
before the first Design, during a delivery request or when an existing procedure changes. A
project with adequate instructions can use them immediately.

The Director traces a real release from source to observed outcome using existing runbooks,
workflow definitions and receipts. Identify the target, indirect effects, required access,
preservation requirements, reliable observations, recovery options and how to reach the owner.
Resolve what the repository can answer first. Ask about consequential choices such as whether
a production request includes a database migration and an external announcement. Keep the
answer about this particular release separate from a standing instruction.

Leave a short, reviewable project guide. Prefer a link to an existing maintained runbook when
one suffices. The proposed default is [`.vada/delivery.md`](../../.vada/delivery.md).
A read-only Director can propose a patch for an authorized writer. Record the source revision,
remaining gaps and a rehearsal of one representative request and interruption. A guide can be
useful even when a required capability or permission is missing. Expose that gap to the owner.
Setup never grants access, starts a deployment or requires an otherwise unnecessary Design.

### Which instructions travel with a Release

At planning time start with current `main` (or the project's integration branch). Compare
the instructions and linked runbooks with the branch being shipped, using their common base.
Use the assembled revision for a shared Release. A fresh commit elsewhere in the tree says
nothing about the age of the instructions. Keep updates from main when the branch is stale.
Prefer applicable additions or updates from the branch, including a guide introduced there.
When both changed, reconcile the advice against the actual workflow and target. Surface only
consequential conflicts the Shipper cannot resolve. With no guide, discover the route directly.

Record the source revisions and effective guidance once on the Release. Give the Shipper a
short reference and access to the selected text across hosts without the setup skill. A
replacement resumes from this record even if main has advanced. If a trigger changes or new
instructions become relevant, reassess pending actions and record the reason for any revision.
Retain completed effects, applicable evidence and prior decisions. A prose refresh alone requires
no new Review. The [policy selection rule](shipping.md#the-policy-file), trusted helpers, grants,
holds and required checks remain independent of this guidance.

## How the Shipper works

An outstanding publication request on accepted work makes the Shipper eligible for read-only
investigation even when a publisher, artifact or write grant is missing. This changes the
[queue's current wait for a publisher](shipping.md#projects-without-a-policy). Allow the Shipper
to examine the agreement, accepted diff, earlier Releases, incidents, runbooks, existing results
and target state through authorized tools. It can propose a route without first obtaining write
access. A [standing mandate](operator.md#delegate-delivery) lets the Shipper choose arbitrary commands
in the configured project environment. Identify concrete resources and indirect effects.
If a trigger goes beyond the mandate, find another route or ask for the missing decision.

1. Establish the starting state and resolve the intended audience. Identify what will change,
   what could break and how to recover. If the desired state is already present, verify it and
   record that fact without a ceremonial write.
2. Choose the simplest authorized method that can establish the requested outcome. Use an existing
   project workflow, a provider operation, durable commands or a built-in operation. A new procedure
   can be devised in context. Inspect its consequences before execution, including indirect writes.
3. Before taking a risk, explain what would count as success, what would stop promotion and which
   evidence is missing. Reuse applicable Observations. Choose tests, probes or a human observation
   for the actual risk. A project may impose stronger requirements. A loose brief leaves the
   remaining judgment to the Shipper.
4. Execute authorized work and independently inspect the result. Adapt the remaining plan when
   reality differs. Record the reason and retain prior receipts. If software needs correction,
   send the gap to the accountable Engineer and establish acceptance of the changed Candidate.
5. Hand the Director the outcome by target, evidence, residual uncertainty and outstanding work.
   Persist the next obligation or concrete wake when unfinished. A replacement Shipper can continue
   from the Release even if its predecessor and conversation have disappeared.

The plan is a current explanation of the intended route. Freeze the accepted subject and each
specific transition before its execution. Changing a probe or choosing another authorized route
does not invalidate unrelated work. A weaker success criterion cannot erase a failure or waive an
owner requirement. Changing the audience, risk accepted by the owner or software being shipped
requires the corresponding scope, authority or acceptance decision. No fixed number of stages,
model calls, retries or universal assurance tiers.

Do not keep waking a model to rediscover the same blocker. Continue when a receipt arrives,
the world changes, a decision is due or there is a concrete new way to make progress. An
unsuccessful attempt should leave a useful next action, a named wait or a decision for the owner.

## What “it works” means

Distinguish **publication** (the intended state was observed), **health** (the relevant behavior
works) and **fulfillment** (the owner's goal was met). A deployment system can report success
while a client still fails. Conversely, an unchanged, already healthy destination may need no work.

For a loose request like “don't break production,” infer important behavior from the affected
code, project conventions and normal use. Compare with the actual baseline where it matters.
Record the observable claims and their limits in plain language. For example, an existing save
opened before and after deployment, but no paid chat was exercised. Keep contrary evidence visible.
A missing essential observation leaves the claim unknown. A peripheral gap can be reported as a
limitation with the reason it does not defeat the requested outcome. Escalate a consequential
tradeoff outside delegated judgment. Never equate a quiet dashboard with proof that nothing broke.

### Three examples of the same decision

**Vada across the fleet.** Resolve “all” against enrolled deployment targets at the start of the
Release. Show the membership and when it was observed. Include offline members and exclude temporary
compute workers unless the project defines them as installations. Reconcile membership changes
explicitly. A host joining afterwards creates no perpetual deployment obligation. If Gnomon is
offline, deploy to the others when safe and retain an obligation to resume on reconnect. An explicit
“leave it offline” stops that attempt. Distinguish deferring the host from removing it from scope.
“Every online member” has a different completion condition. Recheck the desired revision on return
so an older Release cannot downgrade a host.

**Savecraft in production.** Illustrative only. At Savecraft revision `09b2ecc5`, the Deploy Cloud
workflow distinguishes staging from production. A cloud release tag or a manual dispatch can start
production work including migrations, service and frontend deployments and announcements. Inspect
the current workflow and intended ref before acting. Account for all effects of the trigger and
the authority for each. A remote workflow that would outrun a required hold or approval needs a
different route. Reuse its publication evidence and reconcile partial completion by component.
Never blindly dispatch it again because one job failed.

For a change to save retrieval, the Shipper might compare a representative existing save and its
character data before and after, verify the intended service version, and inspect relevant errors.
For a copy change, seeing the intended content and exercising the affected route may suffice.
A schema change needs an assessment of compatibility, recoverability and data preservation. An
application rollback alone may leave a changed database. Use approved test data and observe privacy
and spending limits. This example authorizes no production access, deployment or paid inference.

**One file.** The existing `local-executable` publisher can install a known digest and read it back.
If installation is the whole request, this can be sufficient. If the request was to make the new
version serve traffic, inspect the running process and exercise the service. The same write can
satisfy the first request and leave the second unresolved.

### What the owner sees

The same inspection should work even when the project has no publisher configuration.
For example, a request covering all enrolled hosts could produce this view.

```text
Vada      Install the accepted revision on every fleet member and preserve sessions
Scope     3 enrolled hosts at selection
Observed  Vermissian and Ultraviolet running the revision, session continuity verified
Owed      Gnomon offline, installation and desktop health unverified
Next      Reconcile when Gnomon reconnects. No owner action needed.
```

Show the plan and decisions in the Director conversation and expose the same evidence by
Release through CLI and MCP. Record the resolved audience, exclusions and observation time
for each Design separately from its grants. A grant for two of three required hosts leaves
one outstanding. Permission for four adds no obligation. Preserve the resolution across
replanning and restart.

Compatible Designs can share a Release and its receipts. If the owner says “two is enough
for this Design,” record that amendment and retire only its obligation and wake for Gnomon.
Acknowledging an alert has no such effect. Preserve other Designs' obligations and recheck
their remaining authority before continuing. On reconnect, perform any still-required switch
once and retain its receipt without waking a Delivered Design.

## Mechanics shared across projects

Keep the existing queue, grants, [durable execution](durable-execution.md), ordered stages where
useful, recovery and [evidence](evidence.md). A Release links accepted software to effects and
Observations. A file digest, remote release, workflow run, fleet member or endpoint can participate
without pretending to be a local path. One action can affect several destinations. One target can
require several actions. Distinguish the execution host from the resource being changed.

Make the approved project context and optional helpers available to the Shipper. A pinned helper
can prepare, inspect, apply, verify or restore when those operations make sense. Projects need no
five-verb executable or configuration language. A trusted existing workflow can perform the work,
a different tool can inspect it and the Shipper can judge the assembled evidence. Preserve the
current file publisher as an efficient implementation under this same contract.

Pin policy, privileged helpers and approved environment independently of the Candidate. Keep
signing, push and activation access on the appropriate hosts. The Shipper chooses its commands.
Record the effective scope and check it at dispatch. Installing a privileged helper requires
actual host access and authority for the change. Credentials stay out of model
inputs, build environments and receipts. Reuse artifact records where applicable. Keep immutable
references and provenance available for recovery and authorized restoration.

### Who decides what happened

The [rollout controller](shipping-effects.md) saves the operation ID, resource, expected prior and
desired identities, subject, policy identity and evidence before dispatch. Compare stable structured
identities, never display text. Keep one outstanding write per resource across Releases. A checkout
lock alone cannot serialize two controllers or another operator changing the same remote.

1. Check the current subject, generation, grant, holds, window, approvals and prior stage health.
   Check again at dispatch after saving intent. A queued command whose permit expired cannot start.
   Inspect for drift and require the project to enforce the expected state at the write itself.
2. On recovery look up the durable operation ID. Recover its existing execution or receipt.
   Never satisfy an effect, read-back or health check from a computation cache. A lost connection
   alone authorizes no new attempt.
3. Read back independently. The desired identity confirms the outcome. If already present before
   dispatch, record it as pre-existing. A third value, a partial transition or unavailable proof
   leaves the stage stopped or waiting with the actual evidence visible.
4. The old identity alone cannot prove a remote write never happened. Retry only when the prior
   writer is settled and the operation is provably safe to repeat, or the external system deduplicates
   that operation. Otherwise require reconciliation. Recheck permission on every new attempt.
5. A hold or revocation prevents further writes. Retain late facts about a dispatched operation.
   Before the first effect, a changed base goes back through selection and affected acceptance.
   Afterwards keep the partial Release and its exact destinations. Distinguish the Release’s own
   confirmed ref advance from unrelated drift. Never silently substitute another revision.

If the expected state changes **before** a destination write, preserve the refused intent. A
replacement plan for that destination must reference its predecessor and establish the new inputs,
diff and authority. Only downstream preparation that depends on the change becomes stale. Once the
write may have started, reconcile it before allowing a replacement.

Expose these facts in the same Shipping inspection through CLI and MCP. Show the decision, missing
evidence, authority, each transition, last observation, next action and who can unblock it.
Reuse existing hold, retry and rollback controls. A retry addresses the unresolved stage.
Offer “retry verification” only for a confirmed effect. It reruns read-only probes against the
same revision. It cannot reactivate, adopt a changed destination or authorize a write.
A model can judge whether the evidence answers the question. Only an actual observation can
establish a fact, including an attributable owner report for behavior only the owner can see.

## Worked example · Vada’s own releases

For v0.96.0, the operator published signed merge `e6cd82b9f` and its tag, advanced `nix-config`
to `d93ee93c`, distributed one package and switched two different systems. The following two-host
example uses that request with Vada's command and input names. For current releases follow the
[delivery guide](../../.vada/delivery.md).
Ultraviolet has the project's signing access. The first online workstation in rollout order takes the builder,
canary and watch roles that Vermissian fills in this example.

The Shipper proposes a version with a reason from the Changes. An explicit owner version wins.
One possible standing delegation covers patch releases within the current minor line. Show the
choice, retain the signed objects and never silently increment or overwrite a conflicting tag.

1. **Integrate on Vermissian.** Start with the existing zero wait and single Candidate policy.
   Check actual host access, required destinations and available authority before publishing.
   Fetch the remote base and tags into an isolated workspace. Preserve
   contributor worktrees. Fast-forward to an already suitable signed Candidate where possible.
   Otherwise create and retain the exact signed integration commit before final acceptance.
   A moved base or changed assembly goes through [combined acceptance](shipping-acceptance.md).
   Reuse applicable behavioral Observations. Establish independent acceptance and run mandatory
   checks on the exact inputs they require. Follow [project requirements](../../CONTRIBUTING.md)
   and use uncovered risks to select discretionary checks. Preflight, changed and full suites
   need not accumulate on every Release. Count work performed inside other checks, including
   budget refreshes. Commit required budget changes before finalizing the subject.
   A schema change requiring [offline cutover](../../internal/store/postgres/README.md#cut-over-to-a-new-schema)
   needs its own authorized plan before publication.
2. **Publish source.** Persist the signed tag object and commit. Verify signatures. Require the
   expected remote main and an absent version tag in one atomic push. Refuse a non-atomic fallback.
   Read back main, tag object and peeled commit. Start the existing hosted check for that revision
   immediately. **Hosted CI never gates deployment.** A late failure goes to the responsible Engineer
   while authorized. After Delivered, retain it as historical evidence without reopening the Design.
3. **Advance the fleet pin.** In a separate clean checkout, update only the `vada` flake input and lock
   entry. Resolve the tag to the confirmed commit, verify the diff and sign the configuration commit.
   Publish against the expected configuration head and read it back. If that head moved, reassess
   the pin on the new base. Keep the source release intact. Record which hosts can pick up
   this pin through an ordinary system switch. If rollout stops while the pin remains live,
   warn on the Release and in the owner alert. Offer a forward pin reversal when authorized.
   Without permission leave the pin and warning in place. Reconcile the current head before
   any reversal and verify the resulting pin before clearing the warning.
4. **Prepare the hosts.** Build or reuse the production Vada package on Vermissian once per
   distinct build input and platform. Confirm its embedded revision, store path and content hash.
   Distribute through Attic and check the recipients’ hashes. Each host needs its own NixOS system
   closure. Realize it with the same applicable package, retain the previous closure, inspect the
   diff and dry-activate. An unavailable cache leaves distribution pending. Never quietly rebuild
   or repeat the test suite on every host.
5. **Canary on Vermissian.** Verify the expected current profile and running system under the host
   activation lock. Switch, read back both, check the node’s actual process executable and revision,
   and exercise it from the still-running controller. A stale process or failed command stops promotion.
6. **Replace Ultraviolet.** Hand one authorized switch to a host supervisor that survives the node
   and controller restarting. Persist the operation and its result outside those services. The new
   controller adopts the existing Release. Check the node, controller, serve and gateway processes,
   database identity and schema, outstanding sessions and Delivery continuity. Run a fresh remote
   command from Ultraviolet to Vermissian and recover the same receipt, checking edited and untracked
   files and an annotated tag. Require actual read-back and health evidence at both hosts.

Before switching Ultraviolet, put the operation ID, old and new closure references, health deadline
and any restoration permit on the host. The supervisor must be able to finish and report from
that record alone. Vermissian can inspect it while the controller is down. Preserve both closures
against garbage collection until the outcome is settled.

If Ultraviolet cannot resume, a surviving supervisor retains the result for recovery. It may restore
the previous system only under a separately preauthorized, narrowly scoped recovery decision, with
compatible storage and the failed system still current. Otherwise report the required intervention
through the surviving host. An external recovery command must work with the controller down.
Retain partial profile switches as uncertain until reconciled. Do not roll back Git history or
reuse a version. A pin reversal is a new authorized forward commit. Record restoration and health
separately from the original publication.

For the two-host example, those switches cover the request. For “all fleet members,” include
the other enrolled hosts and verify the services each actually runs. A required offline host
remains owed. A later catch-up after Delivered needs separate authority.

Report **Released** for each Design once publication is confirmed for all its required
destinations. A shared Release can still have work for another Design. Report health separately.
Each Director judges fulfillment from the shared evidence and its own Blueprints. Delivered retires
the Design’s outstanding work and wakes. Preserve the [state](state.md), [communication](interfaces.md)
and [evidence](evidence.md) contracts throughout.

### Deciding whether to promote Vada

Use one real node as a canary. Vermissian exercises the new node against the old controller.
That tells us about mixed versions and remote work. It cannot establish that a new controller
will reopen the store or preserve sessions. Test those risks directly. There is no traffic
split, minimum traffic volume, universal soak period or extra model approval in this proposal.

Use the project's established criteria where available. The Shipper fills the gaps from the
risks of this release and explains material choices in the preview. Routine transitions can
advance automatically when the evidence satisfies the agreed conditions and permission is
still current. Send ambiguous observations to the Shipper for assessment.

| Decision | Evidence for Vada |
|---|---|
| Safe to try the canary | Confirm the prior systems, expected package, intended activation diff and usable recovery path. Establish a baseline for the same remote operation if current evidence is missing. A broken baseline is a pre-existing blocker, with no claim about the new release. |
| Safe to replace the controller | Observe the intended running Vermissian process, its registration with the old controller and a fresh remote operation with its recoverable receipt. Recheck the running identity after the probe. If that pairing is incompatible, use a separately planned coordinated upgrade. |
| Controller-specific risk covered | For changes affecting persistence, resumption or protocol compatibility, use applicable acceptance evidence from an isolated restart or upgrade journey. Exercise missing coverage before activation. A live node cannot substitute for it. |
| Rollout healthy | From outside the replaced controller, verify its identity and services, read the same open Release, exercise cross-host work and check continuity of previously live sessions and outstanding receipts. Record genuine concurrent completions separately from losses. |

Use the existing rollout deadline across restarts. Retry transient readiness probes within that
deadline. An established contradiction such as the wrong package or a lost session stops promotion
immediately. Missing evidence at expiry is **unknown**. Both failed and unknown stop the next
write. Recheck stale facts after a hold or restart. Add a time window only for a named risk that
needs elapsed time, such as a reconnect cycle. A quiet fleet or a green hosted build proves none
of these conditions. For a rollback, verify the restored system and the original failing behavior.

## Who hears about a stopped Release

Keep the Shipper as a replaceable execution. The Release owns the timeline. Each affected Director
is the conversational contact for that Design. The owner must be able to learn about a failure
even if the Shipper died, no Director is running or the Release spans multiple Designs.

1. **Persist the event with the rollout.** Extend the existing unreported events to cover actionable
   waits before publication as well as stopped, restored and recovered outcomes. Save the stage,
   destination, observed and expected facts, evidence reference and available next actions.
   A stopped controller must not lose the obligation to notify on restart.
2. **Raise one owner alert directly.** Use the existing alert inbox and its device delivery and
   push rules. Give the incident a stable key for the Release, destination and unresolved condition.
   Use the recorded event ID for replay. Repeated probes and duplicate reports from member Designs
   cause no new alert. A new decision followed by another failure is a new occurrence. Record
   resolution in the same timeline and clear the stale action. Seeing an alert grants no authority.
3. **Link from the alert to the Release.** Show what changed, what remained untouched, the latest
   health evidence and the next authorized action. Offer only actions the current owner can take.
   Recheck authority and the outstanding decision on use, including from a stale device. Expose
   the same facts and decisions through CLI and MCP. Never copy raw logs or credentials into push.
4. **Inform each affected open Director.** Attach the shared event reference even before Released.
   Wake a Director for a decision, a material change in what the Design can deliver or an explanation
   requested by the owner. Route a demonstrated software defect to its accountable Engineer.
   A combined Release produces one owner alert, with links to all affected Designs. Reading or
   acknowledging it does not retry, roll back or close the Design.

| Event | Default visibility |
|---|---|
| Progress, expected hold or window, transient readiness retry | Release timeline only |
| Missing grant, unresolved publication, failed canary or rollback required | Actionable owner alert immediately when the decision is needed |
| Required destination offline | Show the wait and next check. Alert if intervention is required or the agreed window is at risk. |
| Successful authorized restoration | Update the incident with the restored revision and what remains unshipped. Preserve the failure. |
| Healthy completion | Quiet receipt on the Release and evidence for the Directors |

For example, the owner could receive this before the controller is touched.

> **Vada v0.97.0 stopped on Vermissian**
>
> The new node registered, but the remote command receipt could not be recovered. The tag and
> fleet pin are published. Ultraviolet is still on v0.96.0. Promotion is paused, but an
> ordinary system switch from the current configuration would install v0.97.0 there.
>
> Open the Release to inspect the receipt, retry verification or authorize a pin reversal.

### When the controller itself is unreachable

The current Alertmanager route ends at `vadad` on Ultraviolet. Before an unattended controller
switch, arm a one-shot watch on Vermissian with the operation ID, deadline, expected controller
identity and a tested owner alert route independent of Ultraviolet. Give it a way to read the
host supervisor's result. If that route is absent, show the gap before activation and offer a
supervised switch. The watch has no publication authority.

If the new controller cannot report, the watch reports the last confirmed state and the recovery
reference through the independent route. A network partition is an unknown outcome. Do not infer
that rollback is safe. Reconcile the incident with the inbox on recovery using the same identifier.
If the independent alert was delivered, record it quietly in Vada to avoid a second page.
Disarm on verified completion or transfer to explicit recovery. No permanent second controller.

## Acceptance journeys

Exercise the public daemon and CLI with disposable Git remotes, a test signer, isolated profiles
and independently restartable host fixtures. Inspect the same records through MCP. Count writes, builds and checks
against the work each case requires. Use negative controls that would fail if a guard were removed.

| Blueprint | What must be observable |
|---|---|
| Director setup | With only a prose request and a disposable repository, discover the staging and production triggers and identify a hidden migration. Ask only for the unresolved owner decision. Record the guide without triggering either workflow. |
| Fresh Shipper | Move to a host without the skill after main advances. Recover the selected guide and source revisions. Refresh only affected pending actions for a changed trigger. Preserve receipts and applicable evidence. No new Review for a guide alone. |
| Guide selection | Exercise a stale branch, a branch introducing a guide, a newer branch procedure and conflicting edits on main and the assembled revision. Inspect the selected instructions and reasons. An unrelated commit changes nothing. A grant or helper edited by the Candidate conveys no authority. |
| Same write, different request | An installed executable with the previous process still running satisfies “install this file” and leaves “serve the new version” open. |
| Publication obligation | Reopen older agreements with and without artifacts and explicit overrides. Preserve their meaning. In a new production Design without an artifact, accept every Change through Review. Inspection still shows publication owed. An explicit acceptance-only Design can close. |
| Fleet membership | Compare “all” and “all online” with one offline. Resolve three required hosts and grant two. Restart after a fourth joins. The third remains owed and the fourth stays outside scope even with a wider grant. Exercise deferral, an owner amendment and a superseding revision. Never downgrade or claim health for an absent host. |
| No artifact or publisher | From a prose brief discover a disposable production workflow with an implicit migration and announcement. Withhold announcement authority and observe investigation but zero writes. Grant it and confirm each accepted component through the existing tool. |
| Production assurance | Simulate a successful workflow with a stale component and a broken existing save. Find both gaps and correct the component without repeating migration. Once publication is confirmed show Released, failed health and an open Design until the save works. Use an appropriate probe for a copy-only edit. No real endpoints or paid calls. |
| One ready Candidate | Existing evidence is reused. One signed source push, one pin, one package per platform and one switch per required host. Hosted CI remains pending through healthy rollout. |
| Check reuse | Count executions for an unchanged signed Candidate, a prose-only revision and a merge introducing an interaction. Preserve independent acceptance and all mandatory checks on their required inputs. Cover the interaction without repeating unaffected discretionary work, including work inside budget refreshes. |
| Two Designs, moving main | Only the actual integrated revision earns acceptance. A conflict goes to one Engineer. Both Directors receive the same receipts and decide separately. |
| Independent scope | Two Designs share three hosts. While the third is offline, amend one Design to two. Its Director can close after confirmed healthy rollout there. Restart and reconnect the third host. Verify remaining authority, one switch for the other Design, shared receipts and no wake for the closed Design. |
| Policy and permission | A Candidate changes the helper, a grant expires while queued, or a hold lands after intent. No unauthorized write runs. A project with the file publisher still passes its existing journeys. |
| Interrupted publication | Kill the controller before dispatch, after push and after pin. Resume from remote state with no duplicate write. A conflicting tag, partial refs or unrelated config change stops the affected stage. |
| Bad distribution | A missing cache entry, mismatched hash, unexpected activation diff or required offline host prevents its switch. Reconnection reuses confirmed work. |
| Canary and controller failure | A stale canary process blocks Ultraviolet. Restart during switch, lose the reply and recover the receipt. Fail controller startup and exercise both permitted restoration and the no-permit recovery path. |
| Published pin | Fail the canary after publishing the fleet pin. The Release and alert identify the controller at risk from a normal switch. Without authority the pin and warning remain. After an authorized forward reversal a normal switch from the new head retains the previous version. |
| Session continuity | Keep a disposable live session with outstanding work through controller replacement. Resume that session and recover its original result once without redispatch. In a negative control lose the session holder while fresh commands succeed. Assurance must fail. |
| Health and closure | Publish successfully but fail a probe. Show Released when all required writes are confirmed and health failed. No automatic Delivered. A late CI failure after closure causes no wake. |
| Promotion decision | Try a broken baseline, a delayed registration, an incompatible old controller, a passing process check with a failed remote operation and missing evidence at deadline. Promote only the healthy case. Restart during the wait without extending the deadline. |
| Alert delivery | Stop a shared Release with the Shipper running and again after it exits. Crash between recording and raising the alert. Verify one inbox alert per occurrence, device deduplication, links to both Directors, safe stale actions and a recovery update. |
| Controller outage | Disable the controller and its alert intake during activation. Verify notification through a disposable independent receiver, reconcile on recovery and prove a partition alone cannot trigger restoration. |

## Adoption

Use deterministic fixtures for authority, effects and recovery. Separately give a Shipper the
same loose brief against different simulated conditions. Judge whether it discovers the problem,
respects authority and reaches a justified conclusion. Accept different valid routes. Rehearse
Vada against a disposable two-host installation.
Ship the capability and trusted helpers through the current operator path once. A subsequent agreement
based on that revision can select them. Preview the exact plan, obtain scoped grants and use the next
authorized Vada release as the first live trial. Creating this Design changes no live policy.
