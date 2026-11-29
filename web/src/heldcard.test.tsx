import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { render } from "preact";

import { designMark } from "./convorow";
import { EpicMark } from "./epicmark";
import type { MarkDetail } from "./epicrow";
import { EpicRequirementSchema } from "./gen/orrery/v1/epics_pb";
import { Icon } from "./glyphs";
import type { HeldThing } from "./held";
import { HeldCard, HeldSheet } from "./heldcard";
import { assertNone, assertSame, installTestDom, removeTestDom } from "./testdom";
import { styleDeclaration } from "./teststyle";

// Each test renders HeldCard or HeldSheet on its own, into a container on a fresh DOM, and checks the DOM it draws. Colours
// are read only as the style sheet declares them, and no test reads the clock.

const design: HeldThing = { kind: "design", key: "design:invented-design", convo: "convo:invented-conversation" };
const contract: HeldThing = { kind: "contract", key: "contract:invented-contract", convo: "convo:invented-conversation" };
const epic: HeldThing = { kind: "epic", key: "epic:invented-epic", convo: "convo:invented-conversation" };

// epicMark is the detail the invented epic's mark reads: two of four requirements proven, one in flight, running.
const epicMark: MarkDetail = {
  centre: "running",
  requirements: [
    create(EpicRequirementSchema, { id: "R1", state: "proven" }),
    create(EpicRequirementSchema, { id: "R2", state: "proven" }),
    create(EpicRequirementSchema, { id: "R3", state: "in_flight" }),
    create(EpicRequirementSchema, { id: "R4", state: "not_reached" }),
  ],
};

const noop = () => undefined;

// withDom gives the check a container on a fresh DOM, and removes the container and the DOM however the check ends.
async function withDom(check: (container: HTMLElement) => void): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.appendChild(container);
  try {
    check(container);
  } finally {
    render(null, container);
    container.remove();
    await removeTestDom(window);
  }
}

// one returns the first element under root that matches selector, which must be there.
function one(root: ParentNode, selector: string): HTMLElement {
  const found = root.querySelector<HTMLElement>(selector);
  assert.ok(found !== null, `no element matches ${selector}`);
  return found;
}

// all returns the elements under root that match selector, in document order.
function all(root: ParentNode, selector: string): HTMLElement[] {
  return Array.from(root.querySelectorAll<HTMLElement>(selector));
}

// card draws a HeldCard of thing into the container, with a record in its body, the epic's mark and onFoldBack as its press.
function card(
  container: HTMLElement,
  thing: HeldThing,
  { mark = null, onFoldBack = noop }: { mark?: MarkDetail | null; onFoldBack?: () => void } = {},
): void {
  render(
    <HeldCard thing={thing} title={`Invented ${thing.kind}`} move="" mark={mark} onFoldBack={onFoldBack}>
      <p>the record</p>
    </HeldCard>,
    container,
  );
}

test("HeldCard FoldBack: the head's first line begins with Fold back, with its arrow, its words and its ] key", () =>
  withDom((container) => {
    card(container, epic, { mark: epicMark });
    const first = one(container, ".held-head > .held-line").firstElementChild;
    assert.ok(first !== null && first.matches("button.fold-back"), "the head's first element is the Fold back button");
    assert.equal(first.getAttribute("aria-label"), "Fold back");
    assert.ok(first.querySelector("svg") !== null, "Fold back holds an arrow");
    assert.equal(one(first, "span").textContent, "Fold back");
    assert.equal(one(first, "kbd").textContent, "]");
  }));

test("HeldCard FoldBack: a press on Fold back calls onFoldBack once", () =>
  withDom((container) => {
    let presses = 0;
    card(container, design, {
      onFoldBack: () => {
        presses += 1;
      },
    });
    one(container, "button.fold-back").click();
    assert.equal(presses, 1);
  }));

test("HeldCard FoldBack: the head holds no New window, no Close and no bare Back, and its only button is Fold back", () =>
  withDom((container) => {
    card(container, contract);
    const head = one(container, ".held-head");
    assert.doesNotMatch(head.textContent ?? "", /New window/);
    assert.deepEqual(
      all(head, "button").map((button) => button.getAttribute("aria-label")),
      ["Fold back"],
    );
    assert.deepEqual(
      all(head, "kbd").map((key) => key.parentElement?.className),
      ["fold-back"],
    );
  }));

test("HeldCard FoldBack: the card draws the kind word and the mark of a design, a contract and an epic", () =>
  withDom((container) => {
    card(container, design);
    assert.equal(one(container, ".held-kind").textContent, "design");
    assert.equal(one(container, ".held-mark svg.design-mark path").getAttribute("d"), designMark);

    card(container, contract);
    assert.equal(one(container, ".held-kind").textContent, "contract");
    const docMark = document.createElement("div");
    render(<Icon name="doc" />, docMark);
    assert.equal(one(container, ".held-mark > .held-doc").innerHTML, docMark.innerHTML);
    render(null, docMark);

    card(container, epic, { mark: epicMark });
    assert.equal(one(container, ".held-kind").textContent, "epic");
    const rowMark = document.createElement("div");
    render(<EpicMark detail={epicMark} size={24} />, rowMark);
    assert.equal(one(container, ".held-mark").innerHTML, rowMark.innerHTML);
    render(null, rowMark);
  }));

test("HeldCard: a contract or an epic of a design names the design before its title, as a link that calls its onGo, and with no parent none is drawn", () =>
  withDom((container) => {
    let goes = 0;
    render(
      <HeldCard
        thing={epic}
        title="office-alerts"
        parent={{
          title: "Tide alerts",
          onGo: () => {
            goes += 1;
          },
        }}
        move=""
        mark={epicMark}
        onFoldBack={noop}
      >
        <p>the record</p>
      </HeldCard>,
      container,
    );
    const head = one(container, ".held-head");
    assert.deepEqual(
      all(head, ".held-kind, .held-parent, .held-slash, .held-title").map((part) => part.textContent),
      ["epic", "Tide alerts", "/", "office-alerts"],
      "the kind, then the design, a slash and the title, in that order (D15: up a level is the design's name in the crumbs)",
    );
    one(head, "button.held-parent").click();
    assert.equal(goes, 1);
    render(null, container);
    card(container, contract);
    assertNone(container.querySelector(".held-parent"), "with no parent no design is named");
  }));

test("HeldCard OpenColour: the spine and Fold back are on var(--o-ground-open), and Fold back's hover is on var(--o-ground-open-hover)", () =>
  withDom((container) => {
    card(container, epic, { mark: epicMark });
    one(container, ".held-card > .held-spine");
    one(container, ".held-head > .held-line > button.fold-back");
    assert.equal(styleDeclaration(".held-spine", "background"), "var(--o-ground-open)");
    assert.equal(styleDeclaration(".fold-back", "background"), "var(--o-ground-open)");
    assert.equal(styleDeclaration(".fold-back:hover", "background"), "var(--o-ground-open-hover)");
  }));

test("HeldLayout: the phone's sheet heads with its mark, the words working on and its title, keeps its X at the right, has no Fold back, and a press on the X calls onClose", () =>
  withDom((container) => {
    let closes = 0;
    render(
      <HeldSheet
        thing={epic}
        title="Invented epic"
        move=""
        mark={epicMark}
        onClose={() => {
          closes += 1;
        }}
      >
        <p>the record</p>
      </HeldSheet>,
      container,
    );
    const head = one(container, "section.held-sheet > .held-head > .held-line");
    assert.deepEqual(
      Array.from(head.children).map((part) => part.className),
      ["held-mark", "held-kind", "held-title", "held-close"],
    );
    assert.equal(one(head, ".held-mark svg.epicmark g.centre").getAttribute("data-tone"), "live");
    assert.equal(one(head, ".held-kind").textContent, "working on", "round 8's sheet says it hangs from what the conversation works on");
    assert.equal(one(head, ".held-title").textContent, "Invented epic");
    const close = one(head, "button.held-close");
    assert.equal(close.getAttribute("aria-label"), "Close");
    assertSame(head.lastElementChild, close, "the X is the head's last part");
    assertNone(container.querySelector(".fold-back"), "the sheet has no Fold back");
    close.click();
    assert.equal(closes, 1);
  }));

test("HeldHead: the head's second line draws each pill in order, toned by data-tone, and a head with no pills draws no second line", () =>
  withDom((container) => {
    render(
      <HeldCard
        thing={design}
        title="tide-alerts"
        pills={[
          { text: "1 of 4 released", tone: "ok" },
          { text: "2 building", tone: "live" },
        ]}
        move=""
        mark={null}
        onFoldBack={noop}
      >
        <p>the record</p>
      </HeldCard>,
      container,
    );
    const pills = all(container, ".held-head > .held-pills > .pill");
    assert.deepEqual(
      pills.map((pill) => [pill.textContent, pill.dataset.tone]),
      [
        ["1 of 4 released", "ok"],
        ["2 building", "live"],
      ],
    );
    card(container, design);
    assertNone(container.querySelector(".held-pills"), "with no pills the head is its first line alone");
  }));

test("HeldHead: a contract's doc mark is tinted by tone, and an accepted contract with an epic leads with the epic's rim", () =>
  withDom((container) => {
    render(
      <HeldCard thing={contract} title="office-alerts" tone="attention" move="" mark={null} onFoldBack={noop}>
        <p>the record</p>
      </HeldCard>,
      container,
    );
    assert.equal(one(container, ".held-mark > .held-doc").dataset.tone, "attention");
    render(
      <HeldCard thing={contract} title="office-alerts" tone="ok" move="" mark={epicMark} onFoldBack={noop}>
        <p>the record</p>
      </HeldCard>,
      container,
    );
    assertNone(container.querySelector(".held-doc"), "the rim takes the doc's place once the contract has an epic");
    assert.equal(one(container, ".held-mark svg.epicmark g.centre").getAttribute("data-tone"), "live");
  }));

test("HeldHead: the card's commands end its first line, after the title, and its note draws under the head as an alert", () =>
  withDom((container) => {
    let pauses = 0;
    render(
      <HeldCard
        thing={epic}
        title="office-alerts"
        commands={
          <button type="button" class="act" onClick={() => (pauses += 1)}>
            Pause
          </button>
        }
        note="Pause did not land: the server did not answer."
        move=""
        mark={epicMark}
        onFoldBack={noop}
      >
        <p>the record</p>
      </HeldCard>,
      container,
    );
    const line = one(container, ".held-head > .held-line");
    assert.ok(line.lastElementChild?.matches(".held-cmds"), "the commands are the first line's last part");
    assert.ok(one(line, ".held-title").compareDocumentPosition(one(line, ".held-cmds")) & Node.DOCUMENT_POSITION_FOLLOWING);
    one(line, ".held-cmds button").click();
    assert.equal(pauses, 1);
    const note = one(container, ".held-card > p.held-note");
    assert.equal(note.getAttribute("role"), "alert");
    assert.equal(note.textContent, "Pause did not land: the server did not answer.");
    assertSame(note.previousElementSibling, one(container, ".held-head"), "the note follows the head");
  }));

test("HeldHead: the band draws between the head and the body, in the card and in the sheet", () =>
  withDom((container) => {
    render(
      <HeldCard thing={contract} title="office-alerts" band={<nav class="band">chips</nav>} move="" mark={null} onFoldBack={noop}>
        <p>the record</p>
      </HeldCard>,
      container,
    );
    const band = one(container, ".held-card > nav.band");
    assertSame(band.previousElementSibling, one(container, ".held-card > .held-head"));
    assertSame(band.nextElementSibling, one(container, ".held-card > .held-body"));
    render(
      <HeldSheet thing={contract} title="office-alerts" band={<nav class="band">chips</nav>} move="" mark={null} onClose={noop}>
        <p>the record</p>
      </HeldSheet>,
      container,
    );
    const sheetBand = one(container, ".held-sheet > nav.band");
    assertSame(sheetBand.previousElementSibling, one(container, ".held-sheet > .held-head"));
    assertSame(sheetBand.nextElementSibling, one(container, ".held-sheet > .held-body"));
  }));

test("HeldLayout: the sheet leads with the design's face when given one, names the design as a link before the title, draws its pills, and leaves the commands to the page's foot", () =>
  withDom((container) => {
    let goes = 0;
    render(
      <HeldSheet
        thing={contract}
        title="office-alerts"
        parent={{ title: "tide-alerts", onGo: () => (goes += 1) }}
        face={["ok", "live", "live", "quiet"]}
        pills={[{ text: "accepted · v2 · its epic is building", tone: "ok" }]}
        commands={<button type="button">Pause</button>}
        move=""
        mark={null}
        onClose={noop}
      >
        <p>the record</p>
      </HeldSheet>,
      container,
    );
    const line = one(container, ".held-sheet > .held-head > .held-line");
    assert.deepEqual(
      all(line, ".held-mark .dotgrid > i").map((dot) => dot.dataset.tone),
      ["ok", "live", "live", "quiet"],
      "the face is the design's dots, one per contract",
    );
    assert.deepEqual(
      all(line, ".held-kind, .held-parent, .held-slash, .held-title").map((part) => part.textContent),
      ["working on", "tide-alerts", "/", "office-alerts"],
    );
    one(line, "button.held-parent").click();
    assert.equal(goes, 1);
    assert.equal(one(container, ".held-sheet .held-pills > .pill").textContent, "accepted · v2 · its epic is building");
    assertNone(container.querySelector(".held-cmds"), "on the phone the commands stay in the page's foot bar");
  }));
