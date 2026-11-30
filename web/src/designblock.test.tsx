import assert from "node:assert/strict";
import { test } from "node:test";

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { type VNode, render } from "preact";

import { ConvoRow, type RunItem } from "./convorow";
import { type Contract, ContractSchema } from "./gen/orrery/v1/contracts_pb";
import { type Design, DesignSchema, type DesignsGetResponse, DesignsGetResponseSchema } from "./gen/orrery/v1/designs_pb";
import { type Epic, EpicSchema, type EpicsGetResponse, EpicsGetResponseSchema } from "./gen/orrery/v1/epics_pb";
import type { Row } from "./rows";
import { styleDeclaration } from "./teststyle";
import { assertNone, assertSame, installTestDom, removeTestDom } from "./testdom";
import { buildTree, type Convo, type TreeInput } from "./tree";

// Each test's name carries the words InboxTree DesignBlock: a design in its conversation's block as round 8's section 4
// draws it: what it asks under its summary, its running steps as rows before its children, what its start order holds an
// epic for, what a contract leaves, a design that owns nothing saying where it stands, and its conversation turning to
// waiting while its questions are open. The tests read the DOM and style.css's declarations, never pixels.

const now = 100_000;
const conversation = "sess-tide";

// makeRow is the conversation's pane at /srv/app, at rest.
function makeRow(init: Partial<Row> = {}): Row {
  return {
    key: "tide",
    label: "Why a pilot saw yesterday's tide table",
    putOff: false,
    id: "%3",
    archiveId: conversation,
    kind: "pane",
    project: "/srv/app",
    host: "",
    state: "done",
    summary: "",
    question: "",
    questionHash: "",
    changed: 50,
    seen: 50,
    unseen: false,
    archived: false,
    archiveKind: "session",
    tool: "",
    ...init,
  };
}

// makeEpic is a live epic of the conversation.
function makeEpic(slug: string, init: MessageInitShape<typeof EpicSchema> = {}): Epic {
  return create(EpicSchema, { id: `work/${slug}`, repository: "work", slug, live: true, path: "/srv/app", steering: conversation, ...init });
}

// makeContract is a proposed contract of the conversation.
function makeContract(slug: string, init: MessageInitShape<typeof ContractSchema> = {}): Contract {
  return create(ContractSchema, {
    id: `work/${slug}`,
    repository: "/srv/app",
    title: slug,
    care: "severe",
    state: "proposed",
    conversation,
    version: 1n,
    ...init,
  });
}

// makeDesign is the conversation's design tide-alerts, created at now less 30 seconds.
function makeDesign(init: MessageInitShape<typeof DesignSchema> = {}): Design {
  return create(DesignSchema, {
    id: "orrery-0668c87/tide-alerts",
    title: "The harbour office and the pilots on shift are told when a tide table changes",
    conversation,
    created: BigInt(now - 30),
    ...init,
  });
}

// makeRecord is a design's record whose stage holds what the init gives.
function makeRecord(stage: MessageInitShape<typeof DesignsGetResponseSchema>["stage"]): DesignsGetResponse {
  return create(DesignsGetResponseSchema, { stage });
}

// detailOf is an epic's detail with two requirements, one proven, so its rim has a green segment.
function detailOf(): EpicsGetResponse {
  return create(EpicsGetResponseSchema, {
    requirements: [
      { id: "R1", state: "proven" },
      { id: "R2", state: "in_flight" },
    ],
  });
}

// convoOf builds the tree of the conversation's row with the input given, and is the conversation it draws.
function convoOf(init: Partial<TreeInput>, row: Row = makeRow()): Convo {
  const projects = buildTree({ rows: [row], epics: [], details: new Map(), contracts: [], host: "", view: "inbox", ...init });
  const convo = projects.flatMap((project) => project.convos).find((candidate) => candidate.key === row.key);
  assert.ok(convo !== undefined, "the tree draws the conversation");
  return convo;
}

// drawn are the rows the caller drew, by what renderRow was given.
type Drawn = { rows: Row[] };

// draw renders the conversation's ConvoRow, runs check on the container, and removes the DOM again.
async function draw(
  convo: Convo,
  check: (container: HTMLElement, drawn: Drawn) => void,
  options: { onSelect?: (key: string) => void; running?: RunItem[] } = {},
): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  const drawn: Drawn = { rows: [] };
  const renderRow = (row: Row): VNode => {
    drawn.rows.push(row);
    return <p class="caller" data-key={row.key} data-state={row.state} />;
  };
  try {
    render(
      <ConvoRow
        convo={convo}
        now={now}
        cursorKey=""
        endedOpen={false}
        onEnded={() => {}}
        renderRow={renderRow}
        onSelect={options.onSelect ?? (() => {})}
        running={options.running}
      />,
      container,
    );
    check(container, drawn);
  } finally {
    render(null, container);
    await removeTestDom(window);
  }
}

// proposedDesign is tide-alerts with its four contracts proposed, each a contract hung in the tree.
function proposedInput(record?: DesignsGetResponse): Partial<TreeInput> {
  const slugs = ["change-feed", "office-alerts", "pilot-push", "alert-history"];
  return {
    contracts: slugs.map((slug, index) => makeContract(slug, { openDecisions: index === 1 ? 1n : 0n })),
    designs: [
      makeDesign({ contracts: slugs.map((slug, index) => ({ id: `work/${slug}`, position: BigInt(index + 1), state: "proposed" })) }),
    ],
    records: record === undefined ? undefined : new Map([["orrery-0668c87/tide-alerts", record]]),
  };
}

test("InboxTree DesignBlock says what the design asks under its summary, in attention and led by the question mark", () =>
  draw(convoOf(proposedInput()), (container) => {
    const asks = container.querySelector(".design-well > .design-asks");
    assert.equal(asks?.textContent, "each contract has something for you");
    assert.ok(asks?.querySelector(".icon"), "the question mark leads it");
    assertSame(container.querySelector(".design-summary + .design-asks"), asks, "it is directly under the summary");
    assertNone(container.querySelector(".design-state"), "a design that owns things draws no state line (D22)");
    assert.equal(styleDeclaration(".inbox .design-asks", "color"), "var(--o-role-attention)");
  }));

test("InboxTree DesignBlock adds its open questions to what it asks, and a contract's blocker names its questions with its decisions", () => {
  const record = makeRecord({
    questions: [
      { id: 1n, text: "Every change, or the next two days?", contract: "work/office-alerts" },
      { id: 2n, text: "Who hears?" },
    ],
  });
  return draw(convoOf(proposedInput(record)), (container) => {
    assert.equal(container.querySelector(".design-asks")?.textContent, "2 questions open · each contract has something for you");
    const office = container.querySelector('[data-key="contract:work/office-alerts"] .l3');
    assert.equal(office?.textContent, "1 decision · 1 question");
    const feed = container.querySelector('[data-key="contract:work/change-feed"] .l3');
    assert.equal(feed?.textContent, "ready for you to read and accept");
  });
});

test("InboxTree DesignBlock draws its running steps as rows before its children, each opening its key", () => {
  const record = makeRecord({
    steps: [
      { step: "s1", kind: "research", subject: "How is a table published?", status: "running", created: 10n },
      { step: "s2", kind: "discovery", subject: "the four drafts", status: "running", created: 20n },
      { step: "s3", kind: "research", subject: "Who is on shift?", status: "returned", created: 5n },
    ],
  });
  const pressed: string[] = [];
  return draw(
    convoOf(proposedInput(record)),
    (container) => {
      const well = container.querySelector(".design-well");
      const rows = [...(well?.querySelectorAll(":scope > .row") ?? [])];
      assert.deepEqual(
        rows.slice(0, 3).map((row) => row.getAttribute("data-key")),
        ["running:s1", "running:s2", "contract:work/change-feed"],
        "the steps come first, then the children",
      );
      const scout = well?.querySelector('[data-key="running:s1"]');
      assert.ok(scout?.classList.contains("run"));
      assert.equal(scout?.querySelector(".label")?.textContent, "scout");
      assert.equal(scout?.querySelector(".doing")?.textContent, "How is a table published?");
      assert.ok(scout?.querySelector('.glyph[data-state="working"]'), "a running step draws the working glyph");
      assert.equal(well?.querySelector('[data-key="running:s2"] .doing')?.textContent, "discovery · the four drafts");
      (scout as HTMLElement).click();
      assert.deepEqual(pressed, ["running:s1"]);
    },
    { onSelect: (key) => pressed.push(key) },
  );
});

test("InboxTree DesignBlock an epic its start order holds reads what it waits for, with a grey rim; one that ended with gaps says so", () => {
  const design = makeDesign({
    contracts: [
      { id: "work/change-feed", position: 1n, state: "accepted", epic: "work/change-feed", epicPhase: "released" },
      { id: "work/pilot-push", position: 2n, state: "accepted", epic: "work/pilot-push", epicPhase: "ended_with_gaps" },
      {
        id: "work/office-alerts",
        position: 3n,
        state: "accepted",
        epic: "work/office-alerts",
        epicPhase: "held",
        after: ["work/change-feed"],
      },
      {
        id: "work/alert-history",
        position: 4n,
        state: "accepted",
        epic: "work/alert-history",
        epicPhase: "held",
        after: ["work/office-alerts", "work/pilot-push"],
      },
    ],
  });
  const epics = [
    makeEpic("change-feed", { live: false, outcome: "released" }),
    makeEpic("pilot-push", { outcome: "ended_with_gaps" }),
    makeEpic("office-alerts"),
    makeEpic("alert-history"),
  ];
  const details = new Map([["work/office-alerts", detailOf()]]);
  return draw(convoOf({ designs: [design], epics, details }), (container) => {
    const office = container.querySelector('[data-key="epic:work/office-alerts"]');
    assert.ok(office?.classList.contains("ordered"));
    assert.equal(office?.querySelector(".l2")?.textContent, "waits its turn");
    const segments = [...(office?.querySelectorAll(".epicmark .rim") ?? [])];
    assert.equal(segments.length, 2);
    assert.ok(
      segments.every((segment) => segment.getAttribute("data-state") === "not_reached"),
      "the rim of an epic the order holds is grey",
    );
    const history = container.querySelector('[data-key="epic:work/alert-history"] .l2');
    assert.equal(history?.textContent, "cannot start: pilot-push ended with gaps");
    assert.match(container.querySelector('[data-key="epic:work/pilot-push"] .l2')?.textContent ?? "", /^ended with gaps/);
    const keys = [...container.querySelectorAll(".design-well > .row.epic")].map((row) => row.getAttribute("data-key"));
    assert.equal(keys.at(-1), "epic:work/change-feed", "the released epic is quiet at the foot");
    assert.ok(container.querySelector('[data-key="epic:work/change-feed"]')?.classList.contains("ended"));
  });
});

test("InboxTree DesignBlock a design that owns nothing says where it stands, its questions for the owner in attention", () => {
  const record = makeRecord({
    steps: [{ step: "s1", kind: "research", subject: "q", status: "running", created: 10n }],
    questions: [{ id: 1n }, { id: 2n }, { id: 3n }, { id: 4n }],
  });
  const input = { designs: [makeDesign()], records: new Map([["orrery-0668c87/tide-alerts", record]]) };
  return draw(convoOf(input), (container, drawn) => {
    const state = container.querySelector(".design-well > .design-state");
    assert.equal(state?.textContent, "researching · 4 questions for you");
    assert.equal(state?.querySelector(".asks")?.textContent, "4 questions for you");
    assertNone(container.querySelector(".design-asks"), "the state line says the questions, once");
    assert.equal(drawn.rows[0]?.state, "waiting", "its conversation's row turns to waiting while its questions are open");
    assert.equal(container.querySelector(".caller")?.getAttribute("data-state"), "waiting");
  });
});

test("InboxTree DesignBlock a design that owns nothing and runs nothing says when it started, and its row stays as it was", () =>
  draw(convoOf({ designs: [makeDesign()] }), (container, drawn) => {
    assert.equal(container.querySelector(".design-state")?.textContent, "started just now");
    assert.equal(drawn.rows[0]?.state, "done");
  }));

test("InboxTree ConvoRow draws what runs for the conversation as rows first in its block", () => {
  const running: RunItem[] = [
    { key: "running:t1", who: "Explore", what: "Find every caller of keeperFor", quiet: false },
    { key: "running:t2", who: "shell", what: "just dev", quiet: true },
  ];
  return draw(
    convoOf({ designs: [makeDesign()] }),
    (container) => {
      const first = container.querySelector(".steers > .row");
      assert.equal(first?.getAttribute("data-key"), "running:t1");
      assert.equal(first?.querySelector(".label")?.textContent, "Explore");
      assert.ok(container.querySelector('[data-key="running:t2"] .glyph[data-state="idle"]'), "a shell is quiet");
    },
    { running },
  );
});
