import assert from "node:assert/strict";
import { type TestContext, test } from "node:test";

import { createClient } from "@connectrpc/connect";
import type { JSX } from "preact";
import { render } from "preact";
import { useEffect, useState } from "preact/hooks";
import { act } from "preact/test-utils";

import { createFixtureTransport } from "../../fixtures/transport";
import type { BlueprintRecord, Sheet } from "../../gen/orrery/v1/blueprint_pb";
import { Blueprints } from "../../gen/orrery/v1/blueprints_pb";
import { installTestDom, removeTestDom } from "../../testdom";
import { turn, until } from "../../testwait";
import { escape, open, type ShellState, shut, startShell } from "../state";
import { type SheetHeadClient, SheetHead } from "./head";
import type { SheetView } from "./model";

// Each test's name carries the token MagnumSheetHead. The records are the fixtures', loaded through the fixture transport's
// Blueprints.Get. Blueprints.Picture is that transport's client too, wrapped so each picture asked for is recorded. The
// fixtures answer one picture only, so the pictures a check or a restyle keeps are refused, and the head says so.

// Shelled is the page's part the head needs: the shell's openings, with the Esc key handed to escape, and the revision the
// page keeps. It mirrors the stories' part, which a stories module cannot export.
function Shelled({
  record,
  sheet,
  view,
  revision: first,
  shell: start,
  blueprints,
}: {
  record: BlueprintRecord;
  sheet: Sheet;
  view: SheetView;
  revision: number;
  shell: ShellState;
  blueprints: SheetHeadClient;
}): JSX.Element {
  const [shell, setShell] = useState<ShellState>(start);
  const [revision, setRevision] = useState(first);
  const [fullSize, setFullSize] = useState(false);
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== "Escape") {
        return;
      }
      const closed = escape(shell);
      if (closed !== null) {
        setShell(closed.shell);
      }
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [shell]);
  return (
    <SheetHead
      record={record}
      sheet={sheet}
      view={view}
      revision={revision}
      onRevision={setRevision}
      fullSize={fullSize}
      onFullSize={setFullSize}
      pictureOpen={shell.openings.includes("picture")}
      onPicture={(on) => setShell(on ? open(shell, "picture") : shut(shell, "picture"))}
      whole={<div class="sheet-whole" data-whole>{sheet.name}</div>}
      blueprints={blueprints}
    />
  );
}

// Rig is the head drawn over the fixture transport: its container, the record and sheet it draws, the hashes
// Blueprints.Picture was asked for in order, and a wait for a condition on the page.
interface Rig {
  container: HTMLElement;
  record: BlueprintRecord;
  sheet: Sheet;
  asked: (string | undefined)[];
  settle: (check: () => boolean, what: string) => Promise<void>;
}

// withHead draws the head of sheet id in design's record over the fixture transport, runs check on it, and removes it.
async function withHead(
  t: TestContext,
  design: string,
  id: string,
  options: { proposal: boolean; revision: number; roomWidth?: number; shell?: ShellState },
  check: (rig: Rig) => Promise<void>,
): Promise<void> {
  const client = createClient(Blueprints, createFixtureTransport().transport);
  const { record } = await client.get({ design }, { signal: t.signal });
  if (record === undefined) {
    throw new Error(`${design} has no blueprint record in the fixtures`);
  }
  const sheet = sheetIn(record, id);
  const asked: (string | undefined)[] = [];
  const blueprints: SheetHeadClient = {
    picture: (request, callOptions) => {
      asked.push(request.hash);
      return client.picture(request, callOptions);
    },
  };
  const view: SheetView = {
    proposal: options.proposal,
    pickedPin: null,
    openedPart: null,
    roomWidth: options.roomWidth ?? 1000,
  };
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  try {
    await act(() => {
      render(
        <Shelled
          record={record}
          sheet={sheet}
          view={view}
          revision={options.revision}
          shell={options.shell ?? startShell}
          blueprints={blueprints}
        />,
        container,
      );
    });
    await check({
      container,
      record,
      sheet,
      asked,
      settle: (done, what) => until(t.signal, done, what, { step: () => act(turn) }),
    });
  } finally {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  }
}

// sheetIn is the sheet of a record that has the id, or throws for an id the record does not hold.
function sheetIn(record: BlueprintRecord, id: string): Sheet {
  const sheet = record.sheets.find((listed) => listed.id === id);
  if (sheet === undefined) {
    throw new Error(`${record.design} has no sheet ${id} in the fixtures`);
  }
  return sheet;
}

// buttonNamed is the button whose words are label, or undefined when the head draws none.
function buttonNamed(container: HTMLElement, label: string): HTMLButtonElement | undefined {
  return [...container.querySelectorAll("button")].find((button) => textOf(button).trim() === label);
}

// textOf is the words an element draws, or none.
function textOf(element: Element): string {
  return element.textContent ?? "";
}

// requireButton is buttonNamed for a button the head must draw.
function requireButton(container: HTMLElement, label: string): HTMLButtonElement {
  const button = buttonNamed(container, label);
  if (button === undefined) {
    throw new Error(`no button "${label}" in the head`);
  }
  return button;
}

// requireElement is the first element matching selector, for an element the head must draw.
function requireElement(container: HTMLElement, selector: string): HTMLElement {
  const element = container.querySelector<HTMLElement>(selector);
  if (element === null) {
    throw new Error(`no element ${selector} in the head`);
  }
  return element;
}

// drawn reports whether the head draws an element that selector matches.
function drawn(container: HTMLElement, selector: string): boolean {
  return container.querySelector(selector) !== null;
}

// stepperButton is the stepper's button before or after the shown revision.
function stepperButton(container: HTMLElement, label: "The revision before" | "The revision after"): HTMLButtonElement {
  return requireElement(container, `button[aria-label="${label}"]`) as HTMLButtonElement;
}

// frames are the pictures the head draws, each with the hash it is fetched by.
function frames(container: HTMLElement): HTMLElement[] {
  return [...container.querySelectorAll<HTMLElement>("[data-hash]")];
}

// settled reports whether every picture the head draws has been answered or refused.
function settled(container: HTMLElement): boolean {
  return frames(container).every((frame) => frame.dataset.state !== "loading");
}

// press clicks an element inside act, so the renders it causes are applied before the next line.
async function press(element: HTMLElement): Promise<void> {
  await act(() => {
    element.click();
  });
}

// pressEscape sends the Escape key to the page, where the shell hears it.
async function pressEscape(): Promise<void> {
  await act(() => {
    document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape" }));
  });
}

test("MagnumSheetHead: names the kind and the name, and says side effect where the sheet is one", async (t) => {
  await withHead(t, "accounts-round9", "log", { proposal: false, revision: 1 }, async ({ container }) => {
    assert.equal(
      textOf(requireElement(container, ".sheet-title")),
      "COMMAND OUTPUT · What serve logs for a request · side effect",
    );
  });
  await withHead(t, "accounts-round9", "accounts", { proposal: false, revision: 1 }, async ({ container }) => {
    assert.equal(textOf(requireElement(container, ".sheet-title")), "WEB PAGE · Inbox bands and the accounts page");
  });
});

test("MagnumSheetHead: a proposal's revisions step through, and the end button is dim at the last", async (t) => {
  await withHead(t, "sc-link", "paths", { proposal: true, revision: 2 }, async ({ container }) => {
    assert.equal(textOf(requireElement(container, ".sheet-revisions")).includes("2 of 2"), true);
    assert.equal(stepperButton(container, "The revision after").disabled, true, "the end button is dim");
    assert.equal(stepperButton(container, "The revision before").disabled, false);
    await press(stepperButton(container, "The revision before"));
    assert.equal(textOf(requireElement(container, ".sheet-revisions")).includes("1 of 2"), true);
    assert.equal(stepperButton(container, "The revision before").disabled, true, "the first end is dim");
    assert.equal(stepperButton(container, "The revision after").disabled, false);
  });
  await withHead(t, "sc-link", "paths", { proposal: false, revision: 2 }, async ({ container }) => {
    assert.equal(drawn(container, ".sheet-revisions"), false, "a sheet that is not a proposal has no stepper");
  });
});

test("MagnumSheetHead: REVISED and the revision's sentence show on a proposal's revision after the first", async (t) => {
  await withHead(t, "sc-link", "paths", { proposal: true, revision: 2 }, async ({ container, sheet }) => {
    const revised = textOf(requireElement(container, ".sheet-revised"));
    assert.equal(revised, `REVISED ${sheet.revisions[1].sentence}`);
    await press(stepperButton(container, "The revision before"));
    assert.equal(drawn(container, ".sheet-revised"), false, "the first revision says nothing of REVISED");
  });
});

test("MagnumSheetHead: Full size and Fit show only where the room is under 80% of the sheet's width", async (t) => {
  await withHead(t, "accounts-round9", "head", { proposal: false, revision: 2, roomWidth: 1000 }, async ({ container }) => {
    assert.equal(buttonNamed(container, "Full size") === undefined, true, "a room at least 80% of the sheet's width has none");
  });
  await withHead(t, "accounts-round9", "head", { proposal: false, revision: 2, roomWidth: 640 }, async ({ container }) => {
    await press(requireButton(container, "Full size"));
    assert.equal(buttonNamed(container, "Full size") === undefined, true, "Full size is pressed");
    await press(requireButton(container, "Fit"));
    assert.equal(textOf(requireButton(container, "Full size")).trim(), "Full size", "Fit returns the sheet");
  });
});

test("MagnumSheetHead: How it was checked fetches the first and final pictures through Blueprints.Picture, with the judge's notes and what was changed", async (t) => {
  await withHead(t, "cf-planet", "world", { proposal: true, revision: 2 }, async ({ container, sheet, asked, settle }) => {
    const last = sheet.revisions[1];
    assert.equal(drawn(container, ".sheet-check"), false, "the check is closed until it is asked for");
    await press(requireButton(container, "How it was checked"));
    await settle(() => frames(container).length === 2 && settled(container), "both pictures of the check to be answered");
    assert.deepEqual(asked, [last.firstPictureHash, last.finalPictureHash], "both pictures, by their hashes");
    assert.deepEqual(
      frames(container).map((frame) => frame.dataset.hash),
      [last.firstPictureHash, last.finalPictureHash],
    );
    const check = textOf(requireElement(container, ".sheet-check"));
    for (const note of last.judgeNotes) {
      assert.equal(check.includes(note.text), true, `the judge's note "${note.text}" is shown`);
    }
    assert.equal(check.includes(last.whatChanged), true, "what was changed is shown");
    assert.equal(check.includes(last.selfCheck), true, "the drafter's own check is shown");
  });
});

test("MagnumSheetHead: How it was checked is not drawn on a sheet whose last revision carries no check", async (t) => {
  await withHead(t, "accounts-round9", "accounts", { proposal: false, revision: 1 }, async ({ container }) => {
    assert.equal(buttonNamed(container, "How it was checked") === undefined, true, "no check is offered");
  });
});

test("MagnumSheetHead: Picture shows the whole sheet over the window, and a click outside puts it away", async (t) => {
  await withHead(t, "accounts-round9", "head", { proposal: false, revision: 2 }, async ({ container }) => {
    assert.equal(drawn(container, "[data-picture]"), false, "Picture starts closed");
    await press(requireButton(container, "Picture"));
    const dialog = requireElement(container, "[data-picture]");
    assert.equal(dialog.querySelector("[data-whole]") !== null, true, "the whole sheet is in it");
    await press(requireElement(container, "[data-whole]"));
    assert.equal(drawn(container, "[data-picture]"), true, "a click on the sheet keeps Picture open");
    await press(dialog);
    assert.equal(drawn(container, "[data-picture]"), false, "a click outside puts Picture away");
  });
});

test("MagnumSheetHead: Picture of a text sheet shows the whole of it too", async (t) => {
  await withHead(t, "accounts-round9", "store", { proposal: false, revision: 1 }, async ({ container }) => {
    await press(requireButton(container, "Picture"));
    assert.equal(textOf(requireElement(container, "[data-picture] [data-whole]")), "What Orrery stores about accounts");
  });
});

test("MagnumSheetHead: Close puts Picture away", async (t) => {
  await withHead(t, "accounts-round9", "head", { proposal: false, revision: 2 }, async ({ container }) => {
    await press(requireButton(container, "Picture"));
    await press(requireButton(container, "Close"));
    assert.equal(drawn(container, "[data-picture]"), false);
  });
});

test("MagnumSheetHead: Esc puts Picture away through the shell's stack", async (t) => {
  await withHead(t, "accounts-round9", "head", { proposal: false, revision: 2 }, async ({ container }) => {
    await press(requireButton(container, "Picture"));
    assert.equal(drawn(container, "[data-picture]"), true, "Picture is open before Esc");
    await pressEscape();
    assert.equal(drawn(container, "[data-picture]"), false, "Esc, through escape, puts Picture away");
  });
});

test("MagnumSheetHead: a measure's how line says what it measures", async (t) => {
  await withHead(t, "cf-flight", "ms", { proposal: false, revision: 1 }, async ({ container, sheet }) => {
    assert.equal(textOf(requireElement(container, ".sheet-how")), sheet.how);
  });
});

test("MagnumSheetHead: a restyled sheet says so, and Show and Hide draw its two pictures", async (t) => {
  await withHead(t, "accounts-round9", "accounts", { proposal: false, revision: 1 }, async ({ container, asked, settle }) => {
    const line = textOf(requireElement(container, ".sheet-restyled"));
    assert.equal(line.includes("Restyled by Inbox band and The head; looks aren't judged."), true);
    await press(requireButton(container, "Show the two pictures"));
    await settle(() => frames(container).length === 2 && settled(container), "both pictures of the restyling to be answered");
    assert.equal(asked.length, 2, "Show asks for the two pictures of the restyling");
    await press(requireButton(container, "Hide the two pictures"));
    assert.equal(frames(container).length, 0, "Hide draws neither picture");
  });
});

test("MagnumSheetHead: draws no legend and no caption about how the sheet is drawn", async (t) => {
  await withHead(t, "accounts-round9", "accounts", { proposal: false, revision: 1 }, async ({ container }) => {
    const head = requireElement(container, ".sheet-head");
    assert.equal(/legend/i.test(textOf(head)), false, "no legend is written");
    assert.equal(drawn(head, "figcaption, [data-legend]"), false, "no caption or legend is drawn");
  });
});
