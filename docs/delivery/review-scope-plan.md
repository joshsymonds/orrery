# Independent Review of proposed commitments

Implementation plan against cc26965b1. Preserve the existing independent acceptance step. Protect
both the owner’s agreement and valid engineering choices when many reasonable recommendations
together would create a new requirement.

## Behavior to demonstrate first

1. Ask for unattended deployment. Synthesize a requirement to approve each destination and an
   example about surviving restart. Freeze the resulting draft. Run one fresh rigidity Reviewer
   and one fresh conformance Reviewer concurrently, even when synthesis omits the old Closure flag.
   Reject premature adoption of this draft. The Director handles any concerns in one recorded
   resolution under existing authority. No recursive Discovery or new approval per Finding.
2. Give Materiality a large mixed ledger with duplicates, dismissals, a necessary repair and
   speculative restrictions. Include an Assessment result. Before commissioning a single
   correction, challenge the combined canonical obligations once. A fresh adjudicator resolves
   disputed obligations only. Dispatch retained work once, preserving routes, and accept when
   nothing remains and no other checks are owed. Keep existing focused correction Closure.
3. Put identifiable advocacy in summaries, explanations, names, ratings, evidence and sibling
   answers. Verify its absence in prompts, tools and named reads. Establish independent baseline
   expectations before revealing the proposal. Check that every proposed obligation can be
   retrieved across page boundaries and that cumulative concerns can name multiple subjects.
4. Exercise empty results, invalid references, missing reports, interruption, restart after one
   seal, stale returns and replacement. A partial pair grants nothing. Recover the missing work
   on the frozen subject. Preserve historical and in-flight handoffs and mandatory checks.

## Contract and parallel work

Use the existing ReviewTask and independent read-only Reviewer sessions. The controller freezes
identity, restricts reads, validates structure and joins both sealed returns. Models decide
significance. No reviewer communication, shell, captures, other ledger access or nested work.

- Shared wire contract and integration are owned by the coordinating Engineer. Additive fields
  only. Stage and session hint `scope`, scopes `rigidity` and `conformance`. Use
  `delivery_act` with `expectations` (text) once, then `delivery_inspect` part `comparison`
  (paged JSON in diff, integer cursor), then `delivery_act` with `scopeReport` containing
  `concerns` (possibly empty). Each concern has subjects, basis and counterexample. Finish done
  or blocked. Expectations and the report live on ReviewTask. A successful return needs both.
- Design work owns deliberation and submission. Store both IDs in Deliberation.scopeReviewers.
  Compare owner words, decisions, project facts and applicable agreement against original and
  revised commitments. Exclude adoption explanations and optional test advice. Use
  DesignSubmission.scopeResolution for the Director’s disposition, retained on Deliberation.
  Keep unrelated direct drafts available. Honor existing pending, pause and supersession rules.
- Candidate work owns Materiality, Assessment, Review progression, recovery and dispatch.
  Verdict.expected is a short observable obligation for a canonical correct verdict. Require
  it for new work (ReviewTask.requireExpected). Keep the ordered canonical Finding IDs privately
  in both scope tasks’ claims. Only one-based decimal aliases appear in comparisons and returns.
  For disputed IDs only use a fresh `arbitration` step with verdict correct, dismiss or gap.
  Preserve original evidence. An unresolved question goes to the Director.
- Projection work owns prompts, read allowlists, paging and validation of expectations and reports.
  Draft subjects are Blueprint IDs or the reserved whole-draft subject @design. Candidate subjects
  are aliases. Persist subjects for reconciliation. Keep original IDs private from blind Reviewers.
- Tool work owns protocol hints and MCP schemas, role instructions and examples. Integration tests
  exercise both pipelines through real tool boundaries and scripted peers.

Each implementer starts with a focused failing test, records its observed failure, then implements
the smallest behavior, reruns and refactors. Integrate on this branch. Run focused tests on the
combined system, verify generation, run preflight against the base and apply repository checks
for the changed inputs. Scripted peers establish isolation and routing. Model quality needs a
separate comparison on real examples.
