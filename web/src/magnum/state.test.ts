import assert from "node:assert/strict";
import { test } from "node:test";

import { type MagnumRoute, orreryProject } from "./route";
import {
  type About,
  askAbout,
  commit,
  dropAbout,
  enter,
  escape,
  fieldRoom,
  lit,
  type LineagePiece,
  open,
  type Opening,
  pressLens,
  type Reversal,
  type Room,
  select,
  type ShellState,
  setConversation,
  setRoom,
  shut,
  startShell,
  undo,
} from "./state";

// The field's pieces as the wireframe draws them: the conversation d8cfd49a and the designs it steers with their parts,
// the conversation af02aac3 and its design, and a design no conversation steers. Each is read from the everyday field,
// testdata/magnum/json/field_everyday.json, where a part's design and a design's conversation are the links.
const wireframe: LineagePiece[] = [
  { id: "d8cfd49a", kind: "conversation", design: "", conversation: "" },
  { id: "af02aac3", kind: "conversation", design: "", conversation: "" },
  { id: "hosts-push", kind: "design", design: "", conversation: "d8cfd49a" },
  { id: "host-protocol", kind: "part", design: "hosts-push", conversation: "" },
  { id: "host-pane-work", kind: "part", design: "hosts-push", conversation: "" },
  { id: "host-engine-work", kind: "part", design: "hosts-push", conversation: "" },
  { id: "hosts-offline-web", kind: "part", design: "hosts-push", conversation: "" },
  { id: "hosts-offline-android", kind: "part", design: "hosts-push", conversation: "" },
  { id: "host-restart-interrupts", kind: "part", design: "hosts-push", conversation: "" },
  { id: "gates-and-updates", kind: "design", design: "", conversation: "d8cfd49a" },
  { id: "gate-task-base", kind: "part", design: "gates-and-updates", conversation: "" },
  { id: "host-update-settle", kind: "part", design: "gates-and-updates", conversation: "" },
  { id: "fleet-skew", kind: "design", design: "", conversation: "d8cfd49a" },
  { id: "fleet-skew-engine", kind: "part", design: "fleet-skew", conversation: "" },
  { id: "fleet-events", kind: "design", design: "", conversation: "af02aac3" },
  { id: "usage-dashboard", kind: "design", design: "", conversation: "" },
];

// steering is the conversation d8cfd49a with the three designs it steers and the parts under them.
const steering = new Set([
  "d8cfd49a",
  "hosts-push",
  "host-protocol",
  "host-pane-work",
  "host-engine-work",
  "hosts-offline-web",
  "hosts-offline-android",
  "host-restart-interrupts",
  "gates-and-updates",
  "gate-task-base",
  "host-update-settle",
  "fleet-skew",
  "fleet-skew-engine",
]);

// closedInOrder escapes until nothing is open, and returns what each escape closed, in the order it closed.
function closedInOrder(shell: ShellState): Opening[] {
  const closed: Opening[] = [];
  for (let next = escape(shell); next !== null; next = escape(next.shell)) {
    closed.push(next.closed);
  }
  return closed;
}

// undone takes back the last kept change. The test expects one, so an empty stack is a failure.
function undone(shell: ShellState): { shell: ShellState; reversal: Reversal } {
  const next = undo(shell);
  if (next === null) {
    throw new Error("the undo stack is empty");
  }
  return next;
}

// The route the window stood at before a pane switch: the bare field.
const fieldRoute: MagnumRoute = { project: orreryProject, layout: { kind: "field" } };

test("MagnumShell state: the lens is pressed on and off, the colourings replace each other, Esc puts it away", () => {
  let shell = pressLens(startShell, "machines");
  assert.deepEqual(shell.lens, { colouring: "machines", detail: false });
  assert.deepEqual(shell.openings, ["lens"]);

  shell = pressLens(shell, "spend");
  assert.deepEqual(shell.lens, { colouring: "spend", detail: false }, "spend replaces machines");
  assert.deepEqual(shell.openings, ["lens"], "the lens stays one opening while its colouring changes");

  shell = pressLens(shell, "detail");
  assert.deepEqual(shell.lens, { colouring: "spend", detail: true });
  shell = pressLens(shell, "spend");
  assert.deepEqual(shell.lens, { colouring: null, detail: true }, "spend pressed off leaves detail on");
  assert.deepEqual(shell.openings, ["lens"], "the lens is open while detail is on");

  const closed = escape(shell);
  assert.equal(closed?.closed, "lens");
  assert.deepEqual(closed?.shell.lens, { colouring: null, detail: false }, "Esc puts detail away too");
  assert.deepEqual(closed?.shell.openings, []);

  shell = pressLens(pressLens(startShell, "detail"), "detail");
  assert.deepEqual(shell.lens, { colouring: null, detail: false }, "detail pressed twice is off");
  assert.deepEqual(shell.openings, [], "with no lens on, nothing is open");
});

test("MagnumShell state: the lit lineage is the selected conversation's, its designs and their parts", () => {
  assert.deepEqual(lit(startShell, wireframe), new Set(), "nothing is lit before a piece is selected");
  assert.deepEqual(lit(select(startShell, "d8cfd49a"), wireframe), steering, "a conversation lights its lineage");
  assert.deepEqual(lit(select(startShell, "fleet-skew-engine"), wireframe), steering, "a part lights its lineage");
  assert.deepEqual(lit(select(startShell, "gates-and-updates"), wireframe), steering, "a design lights its lineage");
  assert.deepEqual(
    lit(select(startShell, "af02aac3"), wireframe),
    new Set(["af02aac3", "fleet-events"]),
    "another conversation lights only its own design",
  );
  assert.deepEqual(
    lit(select(startShell, "usage-dashboard"), wireframe),
    new Set(["usage-dashboard"]),
    "a design no conversation steers lights itself",
  );
  assert.deepEqual(lit(select(startShell, "not-a-piece"), wireframe), new Set(), "an unknown id lights nothing");
  const deselected = select(select(startShell, "d8cfd49a"), null);
  assert.deepEqual(lit(deselected, wireframe), new Set(), "deselecting lights nothing");
});

test("MagnumShell state: Esc closing in order puts away the last thing opened first", () => {
  let shell = enter(startShell, "pane");
  shell = open(shell, "part");
  shell = open(shell, "track");
  shell = pressLens(shell, "machines");
  shell = open(shell, "help");
  assert.deepEqual(shell.openings, ["pane", "part", "track", "lens", "help"]);

  const first = escape(shell);
  assert.equal(first?.closed, "help", "help is closed first");
  const second = escape(first?.shell ?? shell);
  assert.equal(second?.closed, "lens", "then the lens");
  assert.deepEqual(second?.shell.lens, { colouring: null, detail: false }, "the lens is put away with it");

  assert.deepEqual(closedInOrder(shell), ["help", "lens", "track", "part", "pane"]);
  assert.equal(escape(startShell), null, "with nothing open, Esc closes nothing");
});

test("MagnumShell state: entering a layout closes what the layout it leaves held, and keeps the rest", () => {
  let shell = open(enter(startShell, "pane"), "part");
  shell = pressLens(shell, "detail");
  assert.deepEqual(shell.openings, ["pane", "part", "lens"]);

  shell = enter(shell, "work");
  assert.deepEqual(shell.openings, ["lens", "work"], "the work pair closes the pane and its part");

  shell = enter(shell, "field");
  assert.deepEqual(shell.openings, ["lens"], "the field closes the work and keeps the lens");

  shell = shut(open(shell, "help"), "help");
  assert.deepEqual(shell.openings, ["lens"], "a thing shut by its cross leaves the rest open");
});

test("MagnumShell state: the About tag names what he asked about, and goes when another conversation shows", () => {
  const asked: About = { conversation: "d8cfd49a", piece: { kind: "design", id: "hosts-push" }, pin: null };
  let shell = askAbout(startShell, asked);
  assert.deepEqual(shell.about, asked);

  shell = setConversation(shell, "d8cfd49a");
  assert.deepEqual(shell.about, asked, "the conversation it was asked in keeps the tag");

  const pinned: About = { conversation: "d8cfd49a", piece: { kind: "design", id: "hosts-push" }, pin: 3 };
  shell = askAbout(shell, pinned);
  assert.deepEqual(shell.about, pinned, "a pin he picks replaces the tag");

  assert.equal(setConversation(shell, "af02aac3").about, null, "another conversation drops the tag");
  assert.equal(setConversation(shell, null).about, null, "no conversation drops the tag");
  assert.equal(dropAbout(shell).about, null, "the tag's cross takes it off");
});

test("MagnumShell state: the room is the window less the panes and the tab, and begins past the tab", () => {
  const room: Room = { x: 764, y: 128, width: 676, height: 764 };
  assert.deepEqual(
    fieldRoom({ width: 1440, height: 900 }, { left: 600, right: 0, tab: 164, top: 128, foot: 8 }),
    room,
    "the room starts at the tab's far edge and stops at the foot",
  );
  assert.deepEqual(
    fieldRoom({ width: 1440, height: 900 }, { left: 0, right: 480, tab: 0, top: 128, foot: 8 }),
    { x: 0, y: 128, width: 960, height: 764 },
    "with the right pane open the room stops short of it",
  );
  assert.equal(
    fieldRoom({ width: 500, height: 900 }, { left: 600, right: 0, tab: 164, top: 128, foot: 8 }).width,
    0,
    "a room the sides take up is empty, not negative",
  );

  const held = setRoom(startShell, room);
  assert.deepEqual(held.room, room);
  assert.equal(setRoom(held, null).room, null, "with no field the room is held as nothing");
});

test("MagnumShell state: the toast says the last change and offers Undo only for a change that was kept", () => {
  const moved = commit(startShell, "Moved into Round 9.", {
    kind: "arrangement",
    reversal: { kind: "field", token: "t-move" },
  });
  assert.equal(moved.refused, null);
  assert.deepEqual(moved.shell.toast, { text: "Moved into Round 9.", undo: true });

  const sent = commit(moved.shell, "Sent to the planner, about pin 1.", {
    kind: "engine",
    action: "Sending to the planner",
  });
  assert.deepEqual(sent.shell.toast, { text: "Sent to the planner, about pin 1.", undo: false });

  assert.equal(undo(sent.shell)?.shell.toast, null, "undoing clears the toast");
});

test("MagnumShell state: the undo stack accepts arrangement changes and pops their tokens, last in first out", () => {
  let shell = commit(startShell, "Moved.", { kind: "arrangement", reversal: { kind: "field", token: "t-1" } }).shell;
  shell = commit(shell, "Tied.", { kind: "arrangement", reversal: { kind: "field", token: "t-2" } }).shell;
  shell = commit(shell, "Pane switched.", {
    kind: "arrangement",
    reversal: { kind: "route", route: fieldRoute },
  }).shell;

  const switched = undone(shell);
  assert.deepEqual(switched.reversal, { kind: "route", route: fieldRoute }, "a pane switch goes back to its route");

  const tied = undone(switched.shell);
  assert.deepEqual(tied.reversal, { kind: "field", token: "t-2" }, "the tie's token is popped");

  const moved = undone(tied.shell);
  assert.deepEqual(moved.reversal, { kind: "field", token: "t-1" }, "the move's token is popped last");
  assert.equal(undo(moved.shell), null, "an empty stack has nothing to undo");
});

test("MagnumShell state: the undo stack refuses an engine action with a reason and keeps nothing for it", () => {
  const kept = commit(startShell, "Moved.", { kind: "arrangement", reversal: { kind: "field", token: "t-1" } });
  assert.equal(kept.refused, null);

  const refused = commit(kept.shell, "Answered.", { kind: "engine", action: "Answering a question" });
  assert.match(refused.refused ?? "", /^Answering a question is an engine action\. Undo applies to arrangement only/);

  const reversed = undone(refused.shell);
  assert.deepEqual(reversed.reversal, { kind: "field", token: "t-1" }, "the refused answer is not on the stack");

  const alone = commit(startShell, "Answered.", { kind: "engine", action: "Answering a question" });
  assert.equal(undo(alone.shell), null, "with only an engine action done, undo has nothing to take back");
});

test("MagnumShell state: a rename is kept for undo, and undoing it gives back its previous title or a hand-back", () => {
  const previous = "Hosts push their state to Orrery";

  const renamed = commit(startShell, "Renamed.", {
    kind: "arrangement",
    reversal: { kind: "title", piece: "hosts-push", previous, owned: true },
  });
  assert.equal(renamed.refused, null, "a rename is kept, so nothing is refused");
  assert.deepEqual(renamed.shell.toast, { text: "Renamed.", undo: true }, "its toast offers Undo");

  const written = undone(renamed.shell);
  assert.deepEqual(
    written.reversal,
    { kind: "title", piece: "hosts-push", previous, owned: true },
    "undo gives the previous title, which Rename writes back",
  );
  assert.equal(undo(written.shell), null, "the rename is popped once undone");

  const handed = commit(startShell, "Renamed.", {
    kind: "arrangement",
    reversal: { kind: "title", piece: "hosts-push", previous, owned: false },
  });
  assert.deepEqual(
    undone(handed.shell).reversal,
    { kind: "title", piece: "hosts-push", previous, owned: false },
    "a title the model wrote is handed back, not written back",
  );

  const stacked = commit(
    commit(startShell, "Moved.", { kind: "arrangement", reversal: { kind: "field", token: "t-1" } }).shell,
    "Renamed.",
    { kind: "arrangement", reversal: { kind: "title", piece: "hosts-push", previous, owned: true } },
  ).shell;
  const last = undone(stacked);
  assert.equal(last.reversal.kind, "title", "the rename, done last, is undone first");
  assert.deepEqual(undone(last.shell).reversal, { kind: "field", token: "t-1" }, "then the move's token is popped");
});
