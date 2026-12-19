# 0006 · Coordinate publication across Designs

18 December 2026 · Agreed direction · [Decision index and source](README.md)

> So instead of release being the concern of a design, it goes to the release queue where a shipper decides what gets bundled together, what's coming down the pipeline, and when/why to release?

**History.** The owner asked the question above on 17 December 2026. The Shipper was proposed that day. On 18 December the owner [adopted the end-to-end path](0009-delivery.md), including coordinated publication across Designs. At that point delivery still released each Change separately. [Current delivery](../designs.md) describes the shared queue.

## Why coordinate publication?

Several approved Changes can prepare against the same main. The first publication moves the target for the others. Integrating and reviewing every candidate again can delay delivery indefinitely. Conversely, waiting for a large batch can strand an interface that would unblock many engineers.

## Decision

Keep each Change independently shippable. Put approved Changes in a shared release queue. The Shipper considers ready and approaching work across Designs, repository targets, deployment constraints, urgency, risk and the cost of waiting. Record the chosen group and why. A release may contain one Change. A Design may span many releases. The responsibility can be exercised without a separate model start when an existing decision already covers the group.

1. Prepare a candidate from compatible approved Changes. Serialize publication to the same target. Respect any additional shared deployment constraints.
2. Preserve applicable review and proof. Check merge interactions and changed inputs. Isolate a problematic Change when the remaining set is still valid. Return findings to its Orchestrator.
3. New arrivals can wait for the next release. Revalidate actual target state and authority before each effect. Reconcile interrupted operations with the destination before retrying.
4. Track publication, version, deployment and actual postconditions separately. Link each included Change to the result. The Director judges combined fulfillment against each Design's agreement.

For Orrery, pushing main, tagging, pinning, updating the controller and queuing hosts remain [project-specific operations](../../.orrery/project.toml). A queued update and a running build are different facts. A newer version can cover earlier work only where the agreement and observed state allow it.

## Open decisions

How should the Shipper protect older work from starvation, coordinate shared deployment targets and recover a partially published group? Exercise continuous arrivals, external changes to main, an urgent dependency, an incompatible migration and a restart between push and tag before rolling out the queue. Reconsider grouping if it strands ready work or cannot preserve authority and attribution for every contribution. Avoid a fixed batching window.

## Owner agreement on shape · 19 December 2026

> Agreed on the Shipper design.

The durable queue holds independently reviewed contributions by publication target. The Shipper chooses the group **before** final integration against the moving target. It sees ready and approaching work across Designs, dependencies, recent releases, destination state, fleet skew, operational risk and the owner's priorities. Record a stable selection or the reason for waiting and the event or time that should trigger reconsideration.

Use standing release authority. Conversational instructions can hold, expedite or group work with explicit scope and lifetime. Show the intended group, reason and expected timing. Let the owner ship ready work, hold or discuss the decision. Honor existing holds and escalate material changes, irreversible choices and missing authority. A release instruction cannot waive required checks.

Wake a fresh decision maker on relevant arrivals, awaited results, changed destinations, reconsideration deadlines, owner instructions or unexpected effects. Ordinary progress follows the recorded decision without another model call per publication step. Avoid periodic polling, fixed batching windows and reopening a selected group for every arrival. Preserve independent review of new interactions and verify running builds per destination.
