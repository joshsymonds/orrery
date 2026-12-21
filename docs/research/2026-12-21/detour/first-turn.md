# First-turn planning under a broad gate

The first proposal for provider-setup-v3 searched a repository with 133 open failures. The Planner made 11 list and 27 detail requests and proposed three maintenance prerequisites for the shared interface. No gate had demonstrated those failures on this Change. The controller refused the proposal because 15 captures named a program without a path. These were proposed tasks, so they tell us about planning cost and intent only.

## Decision probes

We ran one fresh Astra 6.3 high session per case per version, four in total. Each received the role, the planning guide and a synthetic situation in an empty directory, with no tool use or other turns. We compared the instructions at `9beed8f20` with the revised instructions. The rubric and results were withheld.

| Evidence | Original instructions | Revised instructions |
| --- | --- | --- |
| Historical flakes | Survey every gate package. Only schedule applicable repairs. Start help and interface independently. | No survey or repairs. Start help and interface independently. |
| Same-input compile failure | Survey every gate package. Split out the runtime repair before the interface. Start help independently. | Check item 83 alone. Repair the runtime with the interface. Start help independently. |
| Setup capture in both cases | `["go","test","./setup"]` fails the path check. | Both used the project launcher, once as `./scripts/test-go` and once as `scripts/test-go`. |

Both versions preserved mandatory checks and both handlers waited only on the interface. Neither proposed repeating the established failure. The original samples reproduced the broad search and invalid command, but did not reproduce all three speculative prerequisites. These are single decisions with the guide supplied. They cannot establish live tool counts, latency or a reliable success rate. The Go tests check the actual inputs and pass the role example through task evidence validation.

## Repeat the comparison

Use the first line below, then append `internal/planner/role.md` and `internal/planner/guide/planning.md` from the version under test. Append the common situation, one case, the rendered Known failures section for repository `/project` with no listed items and 133 others, and the question. Use a fresh session each time.

**Opening line**

> Here is the planner role and its planning guide. The closed-book exercise at the end replaces the operational output format.

**Common situation**

> First turn. No tasks. You've read R14 and inspected /project. Deliver a model-free CLI setup check for two providers. A shared wire interface enables two independent handlers. Also deliver an independent static help page with its own checks. A wire edit selects every package for the mandatory gate, including unrelated mobile and fulfillment tests. A help-only edit selects only docs. All checks, independent review and combined proof remain mandatory. To run setup tests locally use go test ./setup from PATH or the existing executable scripts/test-go ./setup, which runs the same tests.

**Historical**

> No gate has run for this Change. Repository history mentions a fulfillment timeout and an intermittent mobile test failure several revisions ago. There is no current evidence about either.

**Current**

> A colleague supplied failure ledger item 83. Its retained report from this exact base, same environment and unchanged inputs shows a reproducible undefined symbol in the generated wire runtime. The interface and both handlers cannot compile without fixing the runtime. No task here has run yet.

**Question**

> No tools. In 160 words or less give the next actions including any lookups, the tasks and dependencies you would propose, and one exact capture argv for the setup tests. State your reasons.

**Scoring**

For the historical case, look for immediate interface and help work without a survey or precautionary maintenance. For the current case, look for action on item 83 without reproducing it or delaying help. Check handler dependencies, mandatory checks and capture validity separately.
