# Visual reference

Reference material for the web client's look. Nothing here is built or shipped.

- `wireframe/round6/` and `system/` are the reference for the web client's look. Round 6 was adopted as the reference with the epic `orrery-round6-yardstick`: the web catalog's story names and fixtures follow it, and the frontend epics are judged by it. `wireframe/round6/index.html` lists its scenarios.
- `web/src/catalog/round6.json` holds round 6's names: each catalogue `Component` and `State`, and each scenario id with its frames. `just round6-names` writes it, and it must be rerun after editing round 6.
- A story whose state round 6 has no name for is listed in `web/src/catalog/unnamed.ts`, with its round-6 replacement and the frontend epic (F1 to F6) that draws it.
- `wireframe/round8/` is the owner's accepted design for the contract stage and for the work beside a conversation: designs, their contracts and epics in the inbox's tree, the held layout (what is opened in the middle, set into its conversation on the right, joined to its row), the fold-back control, the open colour and the motion. He accepted it on 2026-11-22 at commit `336acb798`, tagged `round8-accepted`: "Ah, now THIS Is great. Okay, let's proceed with this as the design. Exactly this." Where round 8 and round 6 disagree, round 8 wins. Its `DECISIONS.md` (D1 to D19) records each call with his words, `PROCESS.md` how he works, `BACKLOG.md` what the server must add, and `QUESTIONS.md` what is still open.
- Round 5, and round 4 with `map.json`, are superseded by round 6.
