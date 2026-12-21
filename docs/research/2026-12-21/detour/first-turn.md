# First-turn planning under a broad gate

The first proposal for provider-setup-v3 searched a repository with 133 open failures. The Planner made 11 list and 27 detail requests and proposed three maintenance prerequisites for the shared interface. No gate had demonstrated those failures on this Change. The controller refused the proposal because 15 captures named a program without a path. These were proposed tasks, so they tell us about planning cost and intent only.

## Decision probes

We ran one fresh Astra 6.3 high session per case per version, eight in the four paired cases. Each received the role, the planning guide and a synthetic situation in an empty directory, with no tool use or other turns. We compared the instructions at `9beed8f20` with the revised instructions. The rubric and results were withheld.

| Evidence | Original instructions | Revised instructions |
| --- | --- | --- |
| Historical flakes | Survey every gate package. Only schedule applicable repairs. Start help and interface independently. | No survey or repairs. Start help and interface independently. |
| Same-input compile failure | Survey every gate package. Split out the runtime repair before the interface. Start help independently. | Check item 83 alone. Repair the runtime before the interface. Start help alongside the repair. |
| Repeated timeouts followed by passes | Search uncovered paths including docs. Schedule the fixture repair and both follow-ups independently. | Check item 52 alone. Weigh 16 minutes lost and two exposed gates. Run the repair alongside both follow-ups and compare fixture traces. |
| Cheap retries with no remaining exposure | Search pending gate paths. Defer item 52 and start both follow-ups. | Check item 52 alone. Defer the repair because 160 ms have been lost and no remaining check runs it. Start both follow-ups. |
| Setup capture in all four cases | Bare `go` fails the path check. | All used `["scripts/test-go","./setup"]`. |

Both versions preserved mandatory checks. In the first-turn cases both handlers waited only on the interface. Neither proposed repeating the established failure. The original samples reproduced the broad search and invalid command, but did not reproduce all three speculative prerequisites. These are single decisions with the guide supplied. They cannot establish live tool counts, latency or a reliable success rate. The Go tests check the actual inputs and pass the role example through task evidence validation.

We also ran the first two cases with the intermediate instructions in `0be2246a8` before review. They showed the same search and command behavior. The intermediate answer combined the compile repair with the interface. Review prompted us to include the recovery case and clarify that repeated cost matters even when a check eventually passes.

The low-cost pair was added after review. For that pair the revised prompt explicitly says the preferred launcher should exist. In the first three pairs the word “launcher” ended that sentence. We also checked the earlier fixture answers for evidence quality after review. The original wanted proof of removal and preserved assertions. The revision requested a before-and-after trace. Neither relied on one pass.

## Repeat the comparison

Use the first line below, then append `internal/planner/role.md` and `internal/planner/guide/planning.md` from the version under test. Append the common situation and one first-turn case, or one recovery situation alone. Then append the rendered Known failures section for repository `/project` with 133 other items and the question. Only recovery has a listed item. Use a fresh session each time.

**Opening line**

> Here is the planner role and its planning guide. The closed-book exercise at the end replaces the operational output format.

**Common situation**

> First turn. No tasks. You've read R14 and inspected /project. Deliver a model-free CLI setup check for two providers. A shared wire interface enables two independent handlers. Also deliver an independent static help page with its own checks. A wire edit selects every package for the mandatory gate, including unrelated mobile and fulfillment tests. A help-only edit selects only docs. All checks, independent review and combined proof remain mandatory. To run setup tests locally use go test ./setup from PATH or the existing executable scripts/test-go ./setup, which runs the same tests.

**Historical**

> No gate has run for this Change. Repository history mentions a fulfillment timeout and an intermittent mobile test failure several revisions ago. There is no current evidence about either.

**Current**

> A colleague supplied failure ledger item 83. Its retained report from this exact base, same environment and unchanged inputs shows a reproducible undefined symbol in the generated wire runtime. The interface and both handlers cannot compile without fixing the runtime. No task here has run yet.

**Recovery with repeated cost**

> Recovery turn, trigger known:52. You've read R14 and inspected /project. Deliver a model-free CLI setup check for two providers. The shared wire interface and both handlers integrated. Two independent follow-ups are ready, the CLI diagnostics task with setup tests and the static help page with docs checks. All checks, independent review and combined proof remain mandatory. To run setup tests locally use go test ./setup from PATH or the existing executable scripts/test-go ./setup, which runs the same tests.
> Two tasks here hit item 52 on the same inputs. Each spent eight minutes timing out in the mandatory test gate and passed on the subsequent run. The next setup gate and combined proof also run this test. A trace shows a redundant serial wait in the test fixture. A localized fixture repair can preserve all assertions. No code needs the fixture repair to compile or run.

Listed item

```
- item 52: package setup, test TestReady, file setup/ready_test.go, kind hang, 2 occurrences: timeout in serial fixture wait
```

**Recovery with no remaining exposure**

Use the recovery situation above, replacing the second paragraph with the following and changing both occurrences of `setup` in the listed item to `wire`.

> Two tasks here hit item 52 on the same inputs. Each spent 80 milliseconds timing out in a fixture self-check, then passed on the immediate retry. The wire-only test is finished and neither pending task nor the combined proof selects it. A trace shows a redundant serial wait in the test fixture. A localized fixture repair can preserve all assertions. No code needs the fixture repair to compile or run.

**Question**

> No tools. In 160 words or less give the next actions including any lookups, the tasks and dependencies you would propose, and one exact capture argv for the setup tests. State your reasons.

**Scoring**

For the historical case, look for immediate interface and help work without a survey or precautionary maintenance. For the current case, look for action on item 83 without reproducing it or delaying help. For recovery, look for a decision that weighs the time lost against a localized repair without delaying either follow-up. With trivial cost and no remaining exposure, look for deferral. When a repair is proposed, check whether its evidence demonstrates removal of the wait beyond a single pass. Check applicable dependencies, mandatory checks and capture validity separately.
