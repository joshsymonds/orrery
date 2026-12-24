# Promoting accepted artifacts

Package `internal/delivery/artifacts` takes one accepted Candidate configuration to verified bytes and
carries those bytes unchanged to each destination store. Destinations receive content. They never build
or run a suite. The [shipping controller](shipping.md) uses it to establish an executable that Git does not
track. It then installs through the [rollout](shipping-effects.md) and does not call `Distribute`. [Durable execution](durable-execution.md) describes the command service it builds on.

## What is pinned

An `Input` is the full source revision, the project's configuration name, build command and output path,
the approved environment version and the platform. Its key is a digest of all six. Two requests with the
same key share one Record and one build. A change to any of them is another artifact.

The build command, output and configuration name come from project policy. The package has no defaults.

An `Artifact` is a SHA-256 digest and size with its `Input`, source tree and evidence. A `Request` names
its consumer and the Candidate that was accepted. The caller has established that acceptance. The package
checks only that it is for the requested revision, and that an accepted artifact came from the same `Input`.

## From request to ready

| Phase | What happens next |
|---|---|
| `retrieving` | `Advance` looks in the holdings, then reads trusted storage once and verifies the content. |
| `building` | `Advance` submits the decided build, or collects its result. It never waits for it. |
| `ready` | The digest is established and verified. `Distribute` and `Open` work. |
| `failed` | Nothing, until `Retry` names the last build or a request brings an accepted artifact. |
| `uncertain` | The same. The end of the build was not seen, so it may have had effects. |

A request with an accepted artifact starts in `retrieving`. One without starts in `building`. If storage
has lost accepted bytes, one build can supply them, but only by reproducing the accepted digest. Corrupt
bytes are a failure and start no build.

A build runs in a clean checkout and leaves its output in staging with a final rename. The result counts
when the exit is 0, the reported revision, environment and platform match the `Input`, and the output is a
regular file. The controller then copies it into its holdings under its digest.

`Distribute` takes the digest the caller decided to publish. Each destination is read first, sent the
content only if it lacks it, and read back afterwards. The read decides the outcome, so a lost reply does
not cause a second send. One destination's failure leaves the others alone. `Open` gives a publisher a file
that was verified through the same descriptor.

## What the controller supplies

- **`Ledger`.** `Update` loads one Record, applies a change and commits it, serialized per key across all
  Designs. A Record is plain JSON values. A Design's own row is too narrow, since two Designs can share a key.
- **`Commands`.** `Submit` must start nothing when it sees an ID again. `Inspect` reports `unknown`, `running`,
  `exited` or `lost`. Report a stopped or uncertain attempt as `lost`. The released capture action provides
  this for the agreed base only. A Candidate revision needs an attempt that the controller creates.
- **Directories.** Keep the holdings, and staging that the build host can write, private and across upgrades.
- **Wakes.** Call `Advance` after `Request`, when a build ends, and on startup for each Record whose
  `Outstanding` is true. Commit notices to the listed consumers in the controller's own transaction.
- **Authority.** Check that the acceptance is current and publication is authorized before `Distribute`. Pause
  by not calling. `Retry` carries a decision that somebody made.

A scheduler can implement `Commands` later. The local command service is enough.

## Recovery

The build ID is derived from the key and the build's number and is committed before submission. A restart on
either side of the submission finds the same ID. Once the service has confirmed a build, forgetting it makes
the Record uncertain and never starts another. A deadline is fixed when the build is decided. An unreachable
storage or command service is an error from `Advance`, and calling again is safe.

Builds, fetches and sends are counted before each starts. A crash can count one that never began. It cannot
omit one.

## Evidence

Tests are in `internal/delivery/artifacts` and use only exported interfaces and disposable directories. They
count effects at the boundary: lines a build appends, opens of trusted storage and receives at each store.

| Test | Measured |
|---|---|
| TestAcceptedBytesReachEveryStoreUnchanged (J1, J7) | Eight concurrent advances and two distributions: 1 fetch, 0 builds, 3 stores with the accepted digest, 1 send each. |
| TestSourceBuildsOnceAcrossARestart (J7) | 18 requests for 3 consumers, 12 before and 6 after a controller restart during the build: 1 build, 0 fetches, 3 verified stores. |
| TestEachConfigurationBuildsOnce | 2 configurations with 2 consumers each: 2 builds. |
| TestRequestRefusals | Stale acceptance, another platform, a second digest or a reused consumer: refused with no effect. |
| TestCorruptStorageIsRefused, TestMissingAcceptedBytes | Tampered bytes are never sent. Lost bytes come back only from a build that reproduces them. |
| TestUncertainBuildWaitsForADecision | A lost build stays uncertain through restarts. One decision gives one more build. |
| TestBuildResultMustMatchItsInputs | Wrong revision, platform or environment, a nonzero exit and a missing output all fail. |
| TestSubmissionSurvivesALostCommit, TestCollectionSurvivesACrash | 1 build after a crash on either side of submission and of collection. |
| TestDeadlineDoesNotMoveOnRestart | On a driven clock the deadline holds, and nothing is submitted after it. |
| TestDistributionReadsBackEveryStore, TestRetrievalRecovers | A lost reply costs no second send. A damaged store is reported and repaired by one. Lost holdings cost one fetch. |

The first run failed in every test, against an interface with no behavior. After the implementation, eleven
single faults were put into it one at a time, such as building per consumer, always fetching, trusting a
reply and repeating a lost build. Each made at least one of these tests fail.

## Limits

- TestSourceBuildsOnceAcrossARestart runs the real controller, PostgreSQL record and detached worker. Its
  Engineer is written to the store by the fixture, not commissioned through the owner, and its Ledger is a
  locked file. The combined journeys have to cover the controller's own persistence and dispatch.
- One retrieval per artifact holds within one `Service`. Two controllers sharing holdings could each fetch.
  The content stays correct.
- An artifact is one regular file. Package a directory as an archive.
- The deadline is enforced by the command service. The package only refuses to submit after it.
- Equal inputs do not make a build reproducible. The first good result is the artifact for its key.
- A program running as the same user can change files in any of these directories. Each use verifies content
  first, which detects damage and is no protection from such a program. No power loss was tested.
