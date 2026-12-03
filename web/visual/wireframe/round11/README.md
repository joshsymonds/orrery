# Round 11: the alchemical field (upcoming design work)

This is a design in progress and is not built yet. It replaces the inbox, the contract page and the epic page with one
field per project directory.
- **Conversations** are seals with a code.
- **Designs** are plates with a drawn sigil.
- **Epics** are cells that grow out of their designs, in start order.

Clusters, the conversation pane and the panes that open beside the field are all drawn. These wireframes are meant to
become the judges' reference once the design is turned into contracts and epics.

| Folder | What it is |
|---|---|
| `alchemy/` | The desk prototype. Open `alchemy/index.html` from a server rooted at the repository. |
| `alchemy-mobile/` | The phone prototype, which draws the same shared data (`real.js`, `sigils.js`, `world.js`, `talk.js`). |
| `brief/` | The direction in the owner's words (`first-principles.md`), the recommendations on contracts and verification, and the findings they rest on. The raw research reports are kept outside the repository. |

Each prototype has three notes:
- `INTERACTIONS.md`: every screen, control, gesture and state;
- `CONCEPT.md` (desk) or `MOBILE.md` (phone): the rules and the decisions;
- `JOURNEYS.md`: the owner's real tasks, step by step.

Data marked † is invented for the drawing.
