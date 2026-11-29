import assert from "node:assert/strict";
import { test } from "node:test";

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { type JSX, render } from "preact";

import { HeadlessSessionSchema, PaneSchema } from "./gen/orrery/v1/orrery_pb";
import { Head, type HeadProps } from "./head";
import { InboxRow, type RowMore } from "./inboxrow";
import { type Move, moveNotice } from "./moves";
import { type Row, rowsFrom } from "./rows";
import { installTestDom, removeTestDom } from "./testdom";
import { listedTitle, TitleParts } from "./titleparts";
import { Toast } from "./toast";
import { search } from "./treefilter";
import { buildTree } from "./tree";

// Each test's name carries the words RowTitle: a conversation is named by its stored title wherever it is named, and
// never by its summary or its headline. The rows are invented, and each is made by rowsFrom from its protos.

const now = 1000;
const host = "halyard";
const directory = "/work/app";
const storedTitle = "Billing rounding plan";
const titleWord = "rounding";
const noop = () => {};

// Names is each place a row's conversation is named: the row's label, the inbox row's title, the page head's current
// crumb, the page's listed line, the More menu's sheet title, a toast that names the row by a move, and the names of the
// projects a search for the stored title keeps and a search for the other text keeps (the summary, or the headline).
interface Names {
  label: string;
  rowTitle: string;
  head: string;
  listed: string;
  more: string;
  toast: string;
  byTitle: string[];
  byOther: string[];
}

// The names of a row whose stored title is storedTitle, in the directory app, and whose other text is no name at all.
const titledNames: Names = {
  label: storedTitle,
  rowTitle: storedTitle,
  head: storedTitle,
  listed: storedTitle,
  more: storedTitle,
  toast: `Moved “${storedTitle}” to app.`,
  byTitle: ["app"],
  byOther: [],
};

// makePane is a pane at directory app with a conversation, done and seen, unless the init says otherwise.
function makePane(init: MessageInitShape<typeof PaneSchema>) {
  return create(PaneSchema, {
    id: "%3",
    host,
    session: "work",
    cwd: directory,
    claudeSession: "claude-1",
    orreryId: "sess-1",
    state: "done",
    changed: 42n,
    seen: 42n,
    ...init,
  });
}

// paneRow is the one row a pane makes, from rowsFrom.
function paneRow(init: MessageInitShape<typeof PaneSchema>): Row {
  const [row] = rowsFrom([makePane(init)], []);
  assert.ok(row, "the pane makes a row");
  return row;
}

// headlessRow is the one row a headless session makes, at directory app, done and seen, unless the init says otherwise.
function headlessRow(init: MessageInitShape<typeof HeadlessSessionSchema>): Row {
  const session = create(HeadlessSessionSchema, {
    id: "0123456789abcdef",
    dir: directory,
    host,
    state: "done",
    changed: 42n,
    seen: 42n,
    ...init,
  });
  const [row] = rowsFrom([], [], [session]);
  assert.ok(row, "the headless session makes a row");
  return row;
}

// sheetMore is the More of a row whose menu is open as a sheet, headed by the row's title.
const sheetMore: RowMore = {
  open: true,
  items: [{ label: "Archive", icon: "archive", onSelect: noop }],
  sheet: "app · done",
  toggle: noop,
  close: noop,
};

// headProps is the page head an open conversation draws for the row, its title being the row's label as the
// conversation page passes it.
function headProps(row: Row): HeadProps {
  return {
    row,
    conversation: null,
    title: row.label,
    host: null,
    showStrip: false,
    onBack: noop,
    note: "",
    lines: [],
    askingWords: "",
    badges: [],
    fold: "open",
    narrow: false,
    onOpenEpic: noop,
    onFind: noop,
    onHide: noop,
    onShow: noop,
    menu: { stripsShown: false, toggleStrips: noop, markSeen: noop, archive: null, keys: noop },
  };
}

// withDom runs the check in a fresh test DOM and removes the DOM after it.
async function withDom<T>(check: () => T): Promise<T> {
  const window = installTestDom();
  try {
    return check();
  } finally {
    await removeTestDom(window);
  }
}

// textOf renders the element into a container of the test DOM and returns the text of the element that selector
// matches, or of the whole container when there is no selector. The element is unmounted before it returns.
function textOf(element: JSX.Element, selector?: string): string {
  const container = document.createElement("div");
  render(element, container);
  try {
    const found = selector === undefined ? container : container.querySelector(selector);
    assert.ok(found, `${selector ?? "the element"} is drawn`);
    return found.textContent ?? "";
  } finally {
    render(null, container);
  }
}

// namesOf is each place the row's conversation is named, with other as the row's summary or headline, the text a
// name must not come from.
async function namesOf(row: Row, other: string): Promise<Names> {
  return withDom(() => {
    const rows = [row];
    const projects = buildTree({ rows, epics: [], details: new Map(), contracts: [], host, view: "inbox" });
    const place = { project: `${host}|${directory}`, name: "app" };
    const move: Move = {
      row,
      from: { ...place, line: "ended" },
      to: { ...place, line: "tree" },
    };
    return {
      label: row.label,
      rowTitle: textOf(
        <InboxRow row={row} now={now} cursor={false} more={{ ...sheetMore, open: false }} onOpen={noop} onSeen={noop} />,
        ".title",
      ),
      head: textOf(<Head {...headProps(row)} />, ".crumb.here"),
      listed: textOf(<TitleParts {...listedTitle(rows, row.kind, row.id, "")} />, ".title-line"),
      more: textOf(<InboxRow row={row} now={now} cursor={false} more={sheetMore} onOpen={noop} onSeen={noop} />, ".sheet-head b"),
      toast: textOf(<Toast text={moveNotice([move])} actions={[]} />, ".toast"),
      byTitle: search(projects, [titleWord]).map((project) => project.name),
      byOther: search(projects, [other]).map((project) => project.name),
    };
  });
}

test("RowTitle: a pane row is named by its stored title in its row, the page head, the More menu, a toast and the inbox filter, and a changed summary names it no differently", async () => {
  const before = await namesOf(paneRow({ label: storedTitle, summary: "Tide tables are cached per port" }), "Tide tables are cached per port");
  const after = await namesOf(paneRow({ label: storedTitle, summary: "Retry backoff for the uploader" }), "Retry backoff for the uploader");

  assert.deepEqual(before, after, "a changed summary changes no name");
  assert.deepEqual(before, titledNames);
});

test("RowTitle: a headless row is named by its stored title in its row, the page head, the More menu, a toast and the inbox filter, and a changed headline names it no differently", async () => {
  const before = await namesOf(
    headlessRow({ label: storedTitle, headline: "Tide tables, drafted" }),
    "Tide tables, drafted",
  );
  const after = await namesOf(
    headlessRow({ label: storedTitle, headline: "Tide tables, revised" }),
    "Tide tables, revised",
  );

  assert.deepEqual(before, after, "a changed headline changes no name");
  assert.deepEqual(before, titledNames);
});

test("RowTitle: a pane with no stored title draws its directory alone, and its summary names it nowhere", async () => {
  await withDom(() => {
    const row = paneRow({ label: "", summary: "Tide tables are cached per port" });
    assert.equal(row.label, "", "the row has no label");
    assert.equal(textOf(<TitleParts {...listedTitle([row], row.kind, row.id, "")} />), "app", "the page draws the directory alone");
    assert.equal(textOf(<InboxRow row={row} now={now} cursor={false} onOpen={noop} onSeen={noop} more={sheetMore} />, ".title"), "");
  });
});
