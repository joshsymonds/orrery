# Round 11: Magnum (upcoming design work)

This is a design for Orrery's next interface. It is not built yet. It replaces the inbox, the contract page and the epic
page with one field per project directory, and it makes the contract into a set of blueprints that the epics fill in.
These wireframes are meant to become the judges' reference once the design is turned into contracts and epics.

- **The field.** Conversations are seals with a code, designs are plates with a drawn sigil, and epics grow from their
  design in start order. Clusters and design areas give everything a place you remember.
- **Blueprints.** A contract is a set of artifacts: pages, screens, command output, call sequences, measures and
  scenarios. Each is drawn from the start state to the goal, and each epic adds its share.
- **The overview.** A design opens as its epic graph over one track per blueprint, from the start to the goal.
- **Work mode.** A piece and its own conversation open side by side, with no field between them.

| Folder | What it is |
|---|---|
| `alchemy/` | The desk prototype. Open `alchemy/index.html` from a server rooted at the repository. |
| `alchemy-mobile/` | The phone prototype, which draws the same shared data. It is several review rounds behind the desk: it has blueprints and the timeline, but not the overview's graph and tracks, the canvas pane, the design areas or the single progress colour. |
| `brief/` | The direction in the owner's words (`first-principles.md`), the recommendations on contracts and verification, and the findings they rest on. The raw research reports are kept outside the repository. |

Each prototype has these notes:
- `INTERACTIONS.md`: every screen, control, gesture and state;
- `CONCEPT.md` (desk) or `MOBILE.md` (phone): the rules and the decisions;
- `JOURNEYS.md`: the owner's real tasks, step by step.

The desk also has `BLUEPRINT-RULES.md`, the rules a model follows when it draws a blueprint.

Data marked † is invented for the drawing.
