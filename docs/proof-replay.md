# Reproducing the reduced proof workload

From a checkout with the local Git history and the development environment, run

```sh
orrery command run --limit 1200 -- scripts/in-devenv -c \
  "go test -tags sqlite_preupdate_hook,libsqlite3,proofreplay -count=1 -v -run '^(TestProofReplayOracle|TestProofReplayReductions)$' ./internal/integration"
```

The opt-in tests use temporary Git repositories and private bare origins. No historical service, Android device, real deployment or recursive project gate is involved. Run IDs below identify historical observations only. All files, failure causes for unavailable runs and Change names in the replay are synthetic. The tests measure real local check processes. They do not claim a saving for the combined release.

## What the fixtures represent

Under `internal/integration/testdata/proof-cutover`, `manifest.json` supplies the mutations. The separate `oracle.json` fixes expected members before execution. A bare member requires a pass, `!` requires an observed failure, and `?` requires an unresolved witness even if the command succeeds.

| Agreement provenance | Reduced workload |
| --- | --- |
| Broad Warden pair and S5 16976/16989 | Full and changed gates overlap on core, lint and a host scan. |
| S7 17009/17030 | Agent joins the diff from the common base. |
| S11 17134 and 17158, then 17186/17197 | Two failures before success. Synthetic agent and lease failures leave other tests green. |
| S12 17211/17220 | Sync extends the cumulative package scope. |
| Host seam and unique lint | A source reader outside the import graph detects a bypass. A separate changed package compiles but fails lint. |
| Partial and retry | The same core passes beside a broken agent, then the agent changes and passes. |
| Coordinated Changes | Two distinct delivery members share one synthetic candidate and identical required work. |

The run numbers come from the Warden Cutover agreement. No historical timings, package overlap percentages or undocumented historical diagnoses are replay inputs.

The T11 source observation in `proof_witness_test.go` records check 2e00645c3e1795320310bda3815253d0. Both 84f526701f9f and f15f5b5df lacked the expected daemon recovery test file. The latter had TestFleetR6_ControllerRecovery in the enginehost combination tests. The same Go selector runs against absent and moved controls. Only an executed passing test earns credit.

The Android base, three absent overlays, later blob identity and six names come from `testdata/proof-reuse/android.json`. A real Go source check fails on each missing file and passes on the later synthetic Kotlin declarations. This demonstrates source presence only. It gives no Android runtime credit.

## Historical merge derivation

Inspect the actual repairs with

```sh
git show --remerge-diff c023e562a -- internal/enginehost/reconcile.go
git show --remerge-diff b6107ba48 -- cmd/orrery/fleet.go
git show b6107ba48:.golangci.yml
```

* c023e562a9ad3e5d8eeecff1f3d81624cc4ece15 repairs the automatic merge in clearDetached. The reduction keeps the four-argument method and the old three-argument call. Go must diagnose too few arguments to m.clearHolder. Adding clearTimeout as the fourth argument repairs it.
* b6107ba48102fabcb6d7cc68d2084939e9437198 extracts validateFleet. The reduction retains the verify and validate branches, inspection, inventory and validation errors, loops, reporting branches and final write check. It replaces fleet dependencies with local values. Before extraction fleetCommand scores 16 against the historical gocyclo threshold of 15. The repair passes the argument tail to validateFleet and inspects that slice directly. Both functions then pass the same linter.

## Matched execution and accounting

The runner checks the three Git blob IDs in `testdata/proofcoverage/inventory.json` at bb66c901195661392f72f4c38a9ca35e6c798d2e. It extracts the diff, path predicate, package selection and scan loop from that exact changed script. The reduced full recipe runs lint and race tests with atomic coverage. The changed recipe runs lint, race tests and separate selected scans. Independent probes continue after a failure to retain mixed results. This is the Go portion of the old workload, excluding unrelated gate tasks and deployment.

For a comparison, call prepareReplay on each copy of the same input. Check that base, candidate and ordered delivery agree. Retain one canonical case for the oracle. Use a fresh ReplaySide per side for cold caches. For warm caches run Warm on the same passing seed before each measured sequence. This primes the Go and lint caches outside the journal. Keep the mutation order identical. The reductions test exercises both preparations in one smoke run.

Use Launch on each side and pass the corresponding journal slice to Observe independently of the reported observation. Keep controlled model and capacity responses labelled separately. These controls invoke neither and supply no queue measurements. The oracle test uses explicitly synthetic process costs. A process ID identifies one Bash measurement root including its descendants. Repeated identical consumer links cost once. Contradictory attribution fails. RunLinks records the attempts witnessing each member. DuplicateStarts counts repeated member executions, while Launches counts physical command trees including selection overhead.

Bash reports elapsed time externally. Linux process accounting supplies user and system CPU and peak RSS. Wall is cumulative across serial commands. Failure time overlaps the runner or overhead category. Missing metrics block savings comparisons. The oracle compares frozen receipts and coverage before accepting reduced duplication. Report time increases too. There is no elapsed-time assertion or extrapolation to historical runs.
