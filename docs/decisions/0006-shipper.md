# 0006 · Coordinate publication across Designs

17 December 2026 · Proposed · [Decision index and source](README.md)

> So instead of release being the concern of a design, it goes to the release queue where a shipper decides what gets bundled together, what's coming down the pipeline, and when/why to release?

## Why consider this?

Several approved Changes can prepare against the same main. The first publication moves the target for the others. Integrating and reviewing every candidate again can delay delivery indefinitely. Conversely, waiting for a large batch can strand an interface that would unblock many engineers.

## Proposal

Keep each Change independently shippable. A Shipper considers ready and approaching work across Designs, repository targets, deployment constraints, urgency, risk and the cost of waiting. Record the chosen group and why. A release may contain one Change. A Design may span many releases.

1. Prepare a candidate from compatible approved Changes. Serialize publication to the same target. Respect any additional shared deployment constraints.
2. Preserve applicable review and proof. Check merge interactions and changed inputs. Isolate a problematic Change when the remaining set is still valid. Return findings to its Orchestrator.
3. New arrivals can wait for the next release. Revalidate actual target state and authority before each effect. Reconcile interrupted operations with the destination before retrying.
4. Track publication, version, deployment and actual postconditions separately. Link each included Change to the result. The Director judges combined fulfillment against each Design's agreement.

For Orrery, pushing main, tagging, pinning, updating the controller and queuing hosts remain [project-specific operations](../../.orrery/project.toml). A queued update and a running build are different facts. A newer version can cover earlier work only where the agreement and observed state allow it.

## Open decisions

How should the Shipper protect older work from starvation, coordinate shared deployment targets and recover a partially published group? Exercise continuous arrivals, external changes to main, an urgent dependency, an incompatible migration and a restart between push and tag before adopting the design. Avoid a fixed batching window.
