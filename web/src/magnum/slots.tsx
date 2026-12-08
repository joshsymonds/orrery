import type { JSX } from "preact";

// directories are the Magnum shell's directories. Each has one mount point in shell.tsx, which draws its index
// component and the slots it draws.
export const directories = ["field", "arrange", "blueprint", "slate", "work", "conv", "hud"] as const;
export type Directory = (typeof directories)[number];

// slotNames are the named slots: each is a place where one directory places what another draws.
export const slotNames = ["cropInWork", "sheetsInSlate", "transcriptAndHelp", "askAndFoot"] as const;
export type SlotName = (typeof slotNames)[number];

// SlotDef is the directory that places a slot's content and the directory that draws it.
export interface SlotDef {
  placedBy: Directory;
  drawnBy: Directory;
}

// slotDefs places each slot. The field's crop is drawn in work's title block; the sheets are drawn in the slate; the
// transcript and help of a conversation are drawn in hud; and the Ask and the foot controls are placed by hud and drawn
// in the slate.
export const slotDefs: Record<SlotName, SlotDef> = {
  cropInWork: { placedBy: "field", drawnBy: "work" },
  sheetsInSlate: { placedBy: "blueprint", drawnBy: "slate" },
  transcriptAndHelp: { placedBy: "conv", drawnBy: "hud" },
  askAndFoot: { placedBy: "hud", drawnBy: "slate" },
};

// SlotFills is what each slot carries, by name: the element its placing directory gives it.
export type SlotFills = Partial<Record<SlotName, JSX.Element>>;

// slotOutlets draws each slot that directory draws, in an element named for the slot, with what fills gives it. A slot
// nothing fills is an empty element.
export function slotOutlets(directory: Directory, fills: SlotFills): JSX.Element[] {
  return slotNames
    .filter((name) => slotDefs[name].drawnBy === directory)
    .map((name) => (
      <div key={name} data-slot={name}>
        {fills[name] ?? null}
      </div>
    ));
}
