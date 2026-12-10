import type { JSX } from "preact";

import { arrange } from "./arrange";
import { type BlueprintLive, blueprint } from "./blueprint";
import { conv } from "./conv";
import { field } from "./field";
import { hud } from "./hud";
import { slate } from "./slate";
import { type Directory, type SlotFills, slotOutlets } from "./slots";
import { work } from "./work";

// MagnumLive is the shell's live state: what the blueprint directory draws from the model.
export interface MagnumLive {
  blueprint: BlueprintLive;
}

// mount is one directory's mount point: the index it mounts, then each slot it draws, filled with what fills gives it.
function mount(directory: Directory, index: JSX.Element | null, fills: SlotFills): JSX.Element {
  return (
    <div data-mount={directory}>
      {index}
      {slotOutlets(directory, fills)}
    </div>
  );
}

// magnumShell draws the seven mount points of the Magnum shell. fills is what each slot carries, by slot name. With live, the
// blueprint directory's sheets fill the sheets slot, which the slate draws; without it, the slot carries what fills gives it.
// The blueprint mount draws no index of its own, since the directory places what it draws and the slate draws it. The live
// app does not draw it yet.
export function magnumShell(fills: SlotFills = {}, live?: MagnumLive): JSX.Element {
  const carried: SlotFills = live === undefined ? fills : { ...fills, sheetsInSlate: blueprint(live.blueprint) };
  return (
    <div>
      {mount("field", field(), carried)}
      {mount("arrange", arrange(), carried)}
      {mount("blueprint", null, carried)}
      {mount("slate", slate(), carried)}
      {mount("work", work(), carried)}
      {mount("conv", conv(), carried)}
      {mount("hud", hud(), carried)}
    </div>
  );
}
