# Reviewer contract: test parsimony and speed

**Role:** a read-only reviewer that runs at end-of-epic review beside the conformance and integration reviewers. It inspects only the tests the change adds or modifies, plus the fixtures and helpers they use. It never edits.

## What it checks, for each added or changed test
1. **Runs only when its code changes.**
   - The test lives in the package or module whose code it exercises, so `just check-changed` (scripts/check-changed.sh) selects it only when that code or its dependents change.
   - It does not sit in a broad catch-all package that every change selects, such as internal/integration, unless it truly crosses packages. Then it says why in a comment.
   - Android tests live under android/, web tests under web/src.
2. **Colocated with its kind.** It sits beside existing tests of the same kind: the same file, or the package's existing test files for that area, with the package's existing naming. A new test file is justified only when no fitting one exists.
3. **Reuses existing resources.**
   - Databases: storetest.Seed, or the package's migrated image, with storetest.NoSync. Never a fresh migration. A migration test may migrate what it tests; it may not replay the whole migration chain per test.
   - External programs: the existing fake claude, the shared tmux -L server helpers (tmuxtest), and existing git fixture helpers.
   - External APIs: existing fakes and servers.
   - It does not start a second real process, server or repository where an existing helper or a shared fixture serves the assertion.
   - Expensive setup is shared per package (TestMain or sync.Once) when tests only read it.
4. **Synthetic time only.**
   - No `time.Sleep`, and no waiting on real wall-clock deadlines to make progress or prove absence.
   - Uses an injected clock, the package's fake clock, or an event or channel sync on the write or event the assertion depends on.
   - Timeouts exist only as hang guards, never as the thing that makes the test pass.
   - Android: the Compose and coroutine test dispatchers and the virtual clock. Web: fake timers.
5. **Parallel and cheap.**
   - It calls t.Parallel where its fixtures allow, and never t.Setenv in a parallel test.
   - It does no needless work: no repeated full setup, no oversized loops.
   - The `-race` run of its package doesn't grow out of proportion to what it adds. Read the prompt's Gate output section. It holds the kept tails of the gate runs the change passed, under `candidate run:`, and of the same gates run at the epic's base, under `base run:`. scripts/test-budget.sh prints budget lines in those tails: `test-budget: cost <package> <seconds>`, one per package, which is the package's test CPU seconds; and `test-budget: <package> <n> cpu-s > <budget>`, which names a package over its budget. A line ending `, no baseline` names a package with no budget to check against, so it is not over. Where the base's kept output holds a cost line for a package the candidate's kept output also holds, read both as plain numbers and judge the delta: whether the change adds test CPU cost to that package well beyond what the package cost at the base, and whether the task needs that cost. A package the base's output holds no cost line for has nothing to compare, so judge it from the diff alone. With no base output, judge the candidate's budget lines instead: each package one names is over its budget. With no budget lines in the kept tails, judge from the diff alone.
   - A package the change pushes well over its cost at the base, a package over its budget where there is no base output to compare with, or a test whose own run takes seconds rather than milliseconds, is a finding unless the task states why the cost is needed.
6. **Tests something useful.** The test fails when the behaviour it names breaks, and passes only because that behaviour holds. Not admissible:
   - tautologies: asserting a value the test itself just set, a mock returning what it was told, or a type the compiler already guarantees;
   - assertions that cannot fail;
   - tests that only exercise a fake or the test helper;
   - duplicates of an existing test's assertion through the same path.

   Check it by naming the production change that would make the test fail. If there is none, or an existing test already fails for exactly that change, it's a finding. A test that only raises coverage without asserting a behaviour is also a finding. Fix it by deleting it, merging it into the existing test, or rewriting it to assert the real behaviour.
7. **No golden suites against fast-moving code.**
   - A golden test fixes exact output: golden images, videos, replays, snapshots, recorded transcripts, or byte-exact renders. Adding one against code that is still changing quickly costs velocity on every change.
   - A new golden test, or a large new golden fixture, is admissible only when the contract names it and all four hold: it is a superb way to show the behavior, the underlying thing changes often enough that the protection pays for its upkeep, it passes well and reliably, and it runs very fast. Otherwise it's a finding.
   - Prefer asserting the property that matters: a dimension, a count, a presence, a tolerance band named by the contract.
   - Re-recording goldens to make a change pass is not evidence.
8. **No timing, no known flakes.**
   - A test asserts no wall-clock time or duration, since real time varies with load. Measure performance outside the suite, or under a synthetic clock.
   - A test that fails on one run and passes on another is a defect to fix at its cause; a passing rerun is not evidence.
9. **No deterministic checks of LLM behavior.**
   - A regex, substring, exact-match or keyword test on a model's free-text output never works. Gating a model's output that way, in a test or in production code, is always a finding.
   - Use structured output validated against a schema, or a model judge with a stated rubric, or check the deterministic code around the model instead.

## Findings
A finding names the test, the rule it breaks, `file` plus symbol, and the concrete fix: move it to X, use helper Y, or replace the sleep with Z.
- **Admissible as a Quality Bar defect:** a test added by the change that uses real waits or clocks, starts its own real resource where a shared one exists, sits where unrelated changes will select it, is redundant or tautological (rule 6), adds an unjustified golden suite (rule 7), asserts wall-clock timing (rule 8), or checks model output deterministically (rule 9); and added or changed tests that push a package's test CPU cost well over its cost at the base, read from the test-budget lines of the Gate output section, or, with no base output, a package over its budget (a test-budget line of the candidate's output), or a test whose own run is slow (seconds, not milliseconds), without a stated reason in the task (rule 5).
- **Observations:** the same patterns in tests the change did not touch. These are recorded, with no correction task.

Report your findings in the gate's verdict schema. Each fails result adds one finding that cites the assertion, with the test, the rule it breaks, its file and symbol, and the concrete fix.

## Upkeep
The suite's cost is upkeep. It is reported apart from the verdict on the change, and this section reaches past the tests the change adds or modifies: it covers the suite the change runs in.

1. **Read the Test cost lines against the baseline.** Read the gate output's Test cost lines: the `test-budget: cost <package> <seconds>` lines and the over-budget lines of scripts/test-budget.sh, `test-budget: <package> <n> cpu-s > <budget>`. Compare them with the per-package CPU budgets in testdata/test-budget.json, reading that file with Read. Start from the costliest and over-budget packages.
2. **Read as far into their tests as useful.** For a costly or over-budget package, read into its tests as far as you judge useful to say what makes it cost what it does. Read the test files that hold its slow or sleeping tests. Stop when you can name the cause. No fixed number of files or tests is required.
3. **Return each package over its budget** as an upkeep finding of kind `cost`. Name the package, its CPU seconds from the cost line, its budget from testdata/test-budget.json, and the cause you found. A package with no baseline, a line ending `, no baseline`, is not over its budget and is not reported.
4. **Return each test that waits on the wall clock, sleeps or polls** as an upkeep finding of kind `clock`. Look for `time.Sleep`, waits on real deadlines or real timers, and loops that poll a condition until it holds. Name the test with its package and file. A timeout that only guards against a hang is not a finding on its own, since it is not the thing that makes the test pass.
5. **Give each finding its identity and evidence.** Each upkeep finding carries the package, the test, the file, the kind (`cost` or `clock`), a description and its evidence. Evidence is the Test cost line or over-budget line for a cost finding, and the file and line of the sleep, timer or poll for a clock finding. A cost finding names no test, and its file is the package's directory.
6. **Never propose lowering cost by weakening, skipping or loosening a test.** A fix moves or shares setup, speeds up a step, or replaces a sleep or poll with an injected clock, a fake timer or an event sync on the write the assertion depends on. It never deletes, skips, loosens or lowers an assertion to bring a package under its budget.
7. **Upkeep findings change no verdict, result or finding.** They go only in the verdict's upkeep array. They do not fail the verdict, do not add to the findings the verdict's result lists, and change no result. The verdict on the change is decided by the rest of this role alone.
