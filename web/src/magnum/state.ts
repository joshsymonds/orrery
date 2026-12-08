import type { MagnumRoute, Piece } from "./route";

// The shell's interaction state: what the field and its panes hold while the owner works. It is a value, not a store.
// Each transition returns the next state, and a web epic keeps the current one. The rules are in the round 11
// wireframe's INTERACTIONS.md, and app.js draws them.

// Colouring is the field's one colouring lens: machines or spend, or none. Machines and spend replace each other.
export type Colouring = "machines" | "spend" | null;

// Lens is what the field's lens buttons have on: a colouring, and detail, which goes with either.
export interface Lens {
  colouring: Colouring;
  detail: boolean;
}

// LensPress is one of the field's three lens buttons.
export type LensPress = "machines" | "spend" | "detail";

const lensOff: Lens = { colouring: null, detail: false };

// lensPressed is the lens after a press. Detail toggles. A colouring pressed on turns off, or, while the other is on,
// replaces it.
function lensPressed(lens: Lens, press: LensPress): Lens {
  if (press === "detail") {
    return { ...lens, detail: !lens.detail };
  }
  return { ...lens, colouring: lens.colouring === press ? null : press };
}

// Opening is a thing Esc closes. The stack lists what is open, in the order each was opened, so Esc closes the last.
// lens is open while either lens is on. pane is a piece or a conversation beside the field, and work is a piece with
// its conversation and no field: they are the layouts, which enter sets.
export type Opening =
  | "help"
  | "card"
  | "switcher"
  | "menu"
  | "find"
  | "picture"
  | "reorganize"
  | "lens"
  | "note"
  | "contract"
  | "talk"
  | "track"
  | "part"
  | "whole"
  | "pane"
  | "work";

// Layout is what the window shows: the bare field, one pane beside it, or a piece and its conversation with no field.
export type Layout = "field" | "pane" | "work";

// Thing is an opening that open and shut name directly. The lens is pressed, and a layout is entered.
export type Thing = Exclude<Opening, "lens" | "pane" | "work">;

// layoutOpenings are the openings a layout stands in. Entering a layout closes them, since they show what the layout
// left. The others, such as help and the lens, stand over any layout and stay open.
const layoutOpenings: readonly Opening[] = ["note", "contract", "talk", "track", "part", "whole", "pane", "work"];

// Size is the window's size in pixels.
export interface Size {
  width: number;
  height: number;
}

// Sides is what stands round the field's room, in pixels: the left pane and the right one, the tab a design's pane puts
// out into the field, the top band and the foot.
export interface Sides {
  left: number;
  right: number;
  tab: number;
  top: number;
  foot: number;
}

// Room is the rectangle the field's pieces may stand in.
export interface Room {
  x: number;
  y: number;
  width: number;
  height: number;
}

// fieldRoom is the room the field has between its sides. It begins past the tab, so no piece stands under it, and it is
// empty, not negative, when the sides take more than the window has.
export function fieldRoom(size: Size, sides: Sides): Room {
  return {
    x: sides.left + sides.tab,
    y: sides.top,
    width: Math.max(0, size.width - sides.left - sides.right - sides.tab),
    height: Math.max(0, size.height - sides.top - sides.foot),
  };
}

// About is the composer's tag: what he asked about, in the conversation he asked it in. pin is the pin of the design's
// blueprints that he picked, or null when he asked about the piece itself.
export interface About {
  conversation: string;
  piece: Piece;
  pin: number | null;
}

// Toast is the line at the foot of the piece's side. undo is whether its change can be undone, so Undo is offered.
export interface Toast {
  text: string;
  undo: boolean;
}

// Reversal is how a kept change is undone. A field reversal is the undo token a Field call returned, which Field.Undo
// reverses. A route reversal is the route the window stood at before a pane switch, which the window goes back to. A
// title reversal is a rename: a title is not reversed by Field.Undo, so the caller writes previous back with Rename
// when owned is true, the owner wrote that title, and hands the piece's title back with HandBackTitle when it is not.
export type Reversal =
  | { kind: "field"; token: string }
  | { kind: "route"; route: MagnumRoute }
  | { kind: "title"; piece: string; previous: string; owned: boolean };

// Change is one thing he did. An arrangement change (a move, a tie, a cluster change, a pane switch, a rename) is kept,
// so undo can reverse it. An engine action (a message to the planner, an answer, an accepted contract) is never kept:
// undo applies to arrangement only.
export type Change = { kind: "arrangement"; reversal: Reversal } | { kind: "engine"; action: string };

// LineagePiece is a piece of the field, as its lineage reads it: a conversation, a design with the conversation that
// steers it ('' for none), or a part with the design it belongs to ('' for none).
export interface LineagePiece {
  id: string;
  kind: "conversation" | "design" | "part";
  design: string;
  conversation: string;
}

// ShellState is everything the shell holds. selected is the piece or conversation whose lineage is lit, or null.
export interface ShellState {
  lens: Lens;
  selected: string | null;
  openings: Opening[];
  about: About | null;
  room: Room | null;
  toast: Toast | null;
  undo: Reversal[];
}

// startShell is the shell before he has done anything: nothing open, lit or kept.
export const startShell: ShellState = {
  lens: lensOff,
  selected: null,
  openings: [],
  about: null,
  room: null,
  toast: null,
  undo: [],
};

// pressLens presses one of the lens buttons. The lens is open while either lens is on, so it is an opening Esc closes
// the first time it opens and keeps its place while the lens changes.
export function pressLens(shell: ShellState, press: LensPress): ShellState {
  const lens = lensPressed(shell.lens, press);
  const on = lens.colouring !== null || lens.detail;
  return { ...shell, lens, openings: withOpening(shell.openings, "lens", on) };
}

// withOpening opens an opening, which keeps its place when it is already open, or shuts it.
function withOpening(openings: Opening[], opening: Opening, open: boolean): Opening[] {
  if (!open) {
    return openings.filter((o) => o !== opening);
  }
  return openings.includes(opening) ? openings : [...openings, opening];
}

// open opens a thing, which Esc will close before the things opened before it.
export function open(shell: ShellState, thing: Thing): ShellState {
  return { ...shell, openings: withOpening(shell.openings, thing, true) };
}

// shut closes a thing he closed by its own cross, or that closed some other way. A thing not open is left as it is.
export function shut(shell: ShellState, thing: Thing): ShellState {
  return { ...shell, openings: withOpening(shell.openings, thing, false) };
}

// enter shows a layout. The openings that stood in the layout it leaves are closed, and the layout is open beside
// whatever stands over it. Entering the field closes the pane or the work and nothing else.
export function enter(shell: ShellState, layout: Layout): ShellState {
  const kept = shell.openings.filter((o) => !layoutOpenings.includes(o));
  return { ...shell, openings: layout === "field" ? kept : [...kept, layout] };
}

// escape closes what was opened last and returns the state with it closed, or null when nothing is open. Closing the
// lens puts both lenses away.
export function escape(shell: ShellState): { shell: ShellState; closed: Opening } | null {
  const closed = shell.openings.at(-1);
  if (closed === undefined) {
    return null;
  }
  return {
    shell: {
      ...shell,
      lens: closed === "lens" ? lensOff : shell.lens,
      openings: shell.openings.slice(0, -1),
    },
    closed,
  };
}

// select makes a piece or a conversation the one whose lineage is lit, or none.
export function select(shell: ShellState, id: string | null): ShellState {
  return { ...shell, selected: id };
}

// lit is the set of pieces lit from the selected one, read from the field's pieces. Nothing is lit with no selection.
export function lit(shell: ShellState, pieces: readonly LineagePiece[]): Set<string> {
  return shell.selected === null ? new Set<string>() : lineageOf(pieces, shell.selected);
}

// lineageOf is what a piece lights. A conversation lights itself, every design it steers, and their parts. A design or
// a part lights the same, through the design's conversation. A design with no conversation lights itself and its parts.
// An id the field does not hold lights nothing.
function lineageOf(pieces: readonly LineagePiece[], id: string): Set<string> {
  const byId = new Map<string, LineagePiece>(pieces.map((piece): [string, LineagePiece] => [piece.id, piece]));
  const piece = byId.get(id);
  if (piece === undefined) {
    return new Set<string>();
  }
  if (piece.kind === "conversation") {
    return conversationLineage(pieces, piece.id);
  }
  const design = piece.kind === "design" ? piece : byId.get(piece.design);
  if (design === undefined || design.kind !== "design") {
    return new Set<string>([piece.id]);
  }
  if (byId.get(design.conversation)?.kind === "conversation") {
    return conversationLineage(pieces, design.conversation);
  }
  return new Set<string>([design.id, ...partsOf(pieces, design.id)]);
}

// partsOf is the ids of the parts that belong to a design.
function partsOf(pieces: readonly LineagePiece[], design: string): string[] {
  return pieces.filter((part) => part.kind === "part" && part.design === design).map((part) => part.id);
}

// conversationLineage is a conversation, every design it steers, and their parts.
function conversationLineage(pieces: readonly LineagePiece[], conversation: string): Set<string> {
  const lineage = new Set<string>([conversation]);
  for (const design of pieces) {
    if (design.kind === "design" && design.conversation === conversation) {
      lineage.add(design.id);
      for (const part of partsOf(pieces, design.id)) {
        lineage.add(part);
      }
    }
  }
  return lineage;
}

// askAbout sets the composer's About tag, which replaces any tag he had.
export function askAbout(shell: ShellState, about: About): ShellState {
  return { ...shell, about };
}

// dropAbout takes the About tag off with its cross.
export function dropAbout(shell: ShellState): ShellState {
  return { ...shell, about: null };
}

// setConversation says which conversation the window shows, or none. The About tag was for one conversation, so it goes
// when the window shows another, or none.
export function setConversation(shell: ShellState, conversation: string | null): ShellState {
  if (shell.about === null || shell.about.conversation === conversation) {
    return shell;
  }
  return { ...shell, about: null };
}

// setRoom holds the room the field last laid out in, or null when there is no field.
export function setRoom(shell: ShellState, room: Room | null): ShellState {
  return { ...shell, room };
}

// commit records one thing he did and says it in the toast. An arrangement change is kept for undo and its toast offers
// Undo. An engine action is refused by the undo stack with a reason, and its toast offers no Undo. Refused is that
// reason, or null when the change was kept.
export function commit(
  shell: ShellState,
  text: string,
  change: Change,
): { shell: ShellState; refused: string | null } {
  if (change.kind === "engine") {
    const reason = `${change.action} is an engine action. Undo applies to arrangement only, so it is not undone:`;
    return {
      shell: { ...shell, toast: { text, undo: false } },
      refused: `${reason} ask the planner to change it.`,
    };
  }
  return {
    shell: { ...shell, toast: { text, undo: true }, undo: [...shell.undo, change.reversal] },
    refused: null,
  };
}

// undo takes back the last kept change, and returns its reversal for the caller to carry out, or null when nothing is
// kept. The toast goes with it.
export function undo(shell: ShellState): { shell: ShellState; reversal: Reversal } | null {
  const reversal = shell.undo.at(-1);
  if (reversal === undefined) {
    return null;
  }
  return { shell: { ...shell, undo: shell.undo.slice(0, -1), toast: null }, reversal };
}
