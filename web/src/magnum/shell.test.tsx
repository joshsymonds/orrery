import assert from "node:assert/strict";
import { test } from "node:test";

import { render } from "preact";

import { type Address, formatAddress, parseAddress } from "../router";
import { installTestDom, removeTestDom } from "../testdom";
import {
  blankPlace,
  formatRoute,
  type MagnumRoute,
  type Opened,
  orreryProject,
  parseRoute,
  type Piece,
  type Place,
} from "./route";
import { magnumShell } from "./shell";
import { directories, type SlotFills, slotDefs, slotNames } from "./slots";

// withShell draws the shell with fills in a fresh DOM and runs check on its container. The DOM is removed when check
// returns or throws.
async function withShell(fills: SlotFills, check: (container: HTMLElement) => void): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  try {
    render(magnumShell(fills), container);
    check(container);
  } finally {
    render(null, container);
    await removeTestDom(window);
  }
}

// opened is a piece's pane: its whole-window flag, and the place in its blueprints, with the keys it leaves out blank.
function opened(piece: Piece, whole = false, place: Partial<Place> = {}): Opened {
  return { piece, whole, place: { ...blankPlace(), ...place } };
}

// The wireframe's data: orrery's design round 9 and its part fleet-skew-engine, the design hosts-push, the conversation
// d2d313db that steers round 9, and the commonframe and savecraft designs the wireframe draws on their own fields.
const round9: Piece = { kind: "design", id: "round9" };
const fleetSkew: Piece = { kind: "part", id: "fleet-skew-engine" };
const hostsPush: Piece = { kind: "design", id: "hosts-push" };
const steering = "d2d313db";

const values: MagnumRoute[] = [
  { project: orreryProject, layout: { kind: "field" } },
  { project: "commonframe", layout: { kind: "field" } },
  { project: orreryProject, layout: { kind: "pane", opened: opened(round9) } },
  { project: orreryProject, layout: { kind: "pane", opened: opened(fleetSkew) } },
  { project: orreryProject, layout: { kind: "conv", conv: steering } },
  { project: orreryProject, layout: { kind: "work", opened: opened(round9), conv: steering } },
  { project: orreryProject, layout: { kind: "work", opened: opened(fleetSkew), conv: steering } },
  { project: orreryProject, layout: { kind: "pane", opened: opened(hostsPush, true) } },
  { project: orreryProject, layout: { kind: "work", opened: opened(hostsPush, true), conv: "9690a70c" } },
  {
    project: orreryProject,
    layout: {
      kind: "pane",
      opened: opened(round9, false, {
        sheet: "round9-web-head",
        at: "p:fleet-skew-engine",
        unfold: ["g:fleet-skew-engine", "g:next"],
        rev: 2,
        note: { pin: 3, text: "a note, with | and +" },
      }),
    },
  },
  {
    project: "savecraft",
    layout: {
      kind: "work",
      opened: opened({ kind: "design", id: "sc-link" }, false, { note: { pin: 1, text: null } }),
      conv: "scsec",
    },
  },
];

// drawn are addresses the round 11 wireframe draws, each of which the route writes back as it was drawn.
const drawn = [
  "#field",
  "#p:commonframe/design:cf-planet",
  "#design:round9+conv:d2d313db",
  "#epic:fleet-skew-engine+conv:d2d313db",
  "#design:hosts-push+bp:full=1",
  "#p:savecraft/design:sc-link+conv:scsec",
  "#conv:9690a70c",
  "#design:round9+bp:sheet=round9-web-head,rev=2",
];

// unreadable are hashes that name no route: a missing or repeated part, an unknown key, a value that does not read, a
// place with no piece, and a text with no note.
const unreadable = [
  "",
  "#",
  "#design:",
  "#conv:",
  "#p:commonframe",
  "#field+conv:d2d313db",
  "#conv:d2d313db+bp:full=1",
  "#design:round9+design:hosts-push",
  "#design:round9+conv:a+conv:b",
  "#design:round9+bp:",
  "#design:round9+bp:full=2",
  "#design:round9+bp:text=hi",
  "#design:round9+bp:note=0",
  "#design:round9+bp:unknown=1",
  "#design:round9+bp:sheet=a,sheet=b",
];

test("MagnumShell: each route value round-trips through its URL", () => {
  for (const value of values) {
    assert.deepEqual(parseRoute(formatRoute(value)), value, formatRoute(value));
  }
});

test("MagnumShell: the addresses the round 11 wireframe draws are written back as drawn", () => {
  for (const hash of drawn) {
    const route = parseRoute(hash);
    assert.ok(route !== null, `${hash} reads as no route`);
    assert.equal(formatRoute(route), hash);
  }
});

test("MagnumShell: a hash that names no route it can read parses to no route", () => {
  for (const hash of unreadable) {
    assert.equal(parseRoute(hash), null, hash);
  }
});

test("MagnumShell: each of the seven mount points draws its placeholder", async () => {
  await withShell({}, (container) => {
    assert.equal(container.querySelectorAll("[data-mount]").length, directories.length);
    for (const directory of directories) {
      const mount = container.querySelector(`[data-mount="${directory}"]`);
      assert.ok(mount !== null, `the shell has no mount point for ${directory}`);
      const placeholders = [...mount.querySelectorAll("[data-placeholder]")];
      assert.deepEqual(
        placeholders.map((placeholder) => placeholder.getAttribute("data-placeholder")),
        [directory],
        `the ${directory} mount point draws the wrong placeholders`,
      );
      assert.equal(placeholders[0]?.textContent, directory);
    }
  });
});

test("MagnumShell: each slot carries what its placing directory places to the one directory that draws it", async () => {
  const fills: SlotFills = {};
  for (const name of slotNames) {
    fills[name] = <span data-fill={name}>{name}</span>;
  }
  await withShell(fills, (container) => {
    for (const name of slotNames) {
      const { placedBy, drawnBy } = slotDefs[name];
      assert.equal(container.querySelectorAll(`[data-fill="${name}"]`).length, 1, `${name} is not drawn exactly once`);
      const outlet = container.querySelector(`[data-mount="${drawnBy}"] [data-slot="${name}"]`);
      assert.ok(outlet !== null, `${name} is not drawn by ${drawnBy}`);
      assert.ok(outlet.querySelector(`[data-fill="${name}"]`) !== null, `${name} is not what ${drawnBy} draws`);
      assert.ok(
        container.querySelector(`[data-mount="${placedBy}"] [data-fill="${name}"]`) === null,
        `${name} is drawn by ${placedBy}, which places it`,
      );
    }
  });
});

// liveRoutes is the route list router.ts reads, one address for each shape it has. Each hash parses to its address, and
// the address writes back to the hash.
const liveRoutes: [string, Address][] = [
  ["#/inbox", { view: "inbox", entry: null }],
  ["#/archived", { view: "archived", entry: null }],
  ["#/inbox/session/S-1", { view: "inbox", entry: { kind: "session", id: "S-1" } }],
  ["#/inbox/pane/laptop/pane-2", { view: "inbox", entry: { kind: "pane", host: "laptop", pane: "pane-2" } }],
  ["#/archived/step/step-9", { view: "archived", entry: { kind: "step", id: "step-9" } }],
  ["#/inbox/epic/E-1", { view: "inbox", entry: { kind: "epic", id: "E-1", page: { kind: "epic" } } }],
  ["#/inbox/epic/E-1/contract", { view: "inbox", entry: { kind: "epic", id: "E-1", page: { kind: "contract" } } }],
  [
    "#/inbox/epic/E-1/phase/T-1/implementing",
    { view: "inbox", entry: { kind: "epic", id: "E-1", page: { kind: "phase", task: "T-1", phase: "implementing" } } },
  ],
  [
    "#/inbox/epic/E-1/session/T-1/checking/step-2",
    {
      view: "inbox",
      entry: {
        kind: "epic",
        id: "E-1",
        page: { kind: "session", task: "T-1", phase: "checking", step: "step-2" },
      },
    },
  ],
  ["#/inbox/project/orrery", { view: "inbox", entry: { kind: "project", key: "orrery" } }],
  [
    "#/inbox/contract/tidepool%2Ftide-alerts",
    { view: "inbox", entry: { kind: "contract", id: "tidepool/tide-alerts" } },
  ],
  ["#/accounts", { view: "inbox", entry: { kind: "accounts" } }],
  ["#/hosts", { view: "inbox", entry: { kind: "hosts" } }],
];

test("MagnumShell: the live app's routes are the route list router.ts reads, and they are unchanged", () => {
  for (const [hash, address] of liveRoutes) {
    assert.deepEqual(parseAddress(hash), address, hash);
    assert.equal(formatAddress(address), hash);
  }
});
