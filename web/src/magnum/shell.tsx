import type { JSX } from "preact";

import { arrange } from "./arrange";
import { blueprint } from "./blueprint";
import { conv } from "./conv";
import { field } from "./field";
import { hud } from "./hud";
import { slate } from "./slate";
import { type Directory, type SlotFills, slotOutlets } from "./slots";
import { work } from "./work";

// mount is one directory's mount point: the index it mounts, then each slot it draws, filled with what fills gives it.
function mount(directory: Directory, index: JSX.Element, fills: SlotFills): JSX.Element {
  return (
    <div data-mount={directory}>
      {index}
      {slotOutlets(directory, fills)}
    </div>
  );
}

// magnumShell draws the seven mount points of the Magnum shell. fills is what each slot carries, by slot name. The live
// app does not draw it yet.
export function magnumShell(fills: SlotFills = {}): JSX.Element {
  return (
    <div>
      {mount("field", field(), fills)}
      {mount("arrange", arrange(), fills)}
      {mount("blueprint", blueprint(), fills)}
      {mount("slate", slate(), fills)}
      {mount("work", work(), fills)}
      {mount("conv", conv(), fills)}
      {mount("hud", hud(), fills)}
    </div>
  );
}
