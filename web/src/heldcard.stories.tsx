// The stories of HeldCard and HeldSheet: an invented sub-agent held open in its conversation, as the desk's card draws it and
// as a narrow layout's sheet draws it.

import type { Stories } from "./catalog/story";
import { HeldCard as Card, type HeldPill, HeldSheet as Sheet } from "./heldcard";

const noop = () => undefined;

const title = "Explore · Find every caller of keeperFor";
const pill: HeldPill = { text: "running · 2:05", tone: "live" };

export const HeldCard: Stories = {
  open: () => (
    <Card title={title} pill={pill} move="open" onFoldBack={noop}>
      <p>what the sub-agent did</p>
    </Card>
  ),
};

export const HeldSheet: Stories = {
  open: () => (
    <Sheet title={title} pill={pill} move="open" onClose={noop}>
      <p>what the sub-agent did</p>
    </Sheet>
  ),
};
