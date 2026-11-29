import assert from "node:assert/strict";
import { test } from "node:test";

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { type JSX, render } from "preact";
import { act } from "preact/test-utils";

import type { EpicCalls } from "./card";
import type { Conversation } from "./conversation";
import { DesignBlock, type RecordLink, recordLook, refusedDesignOf, refusedLook } from "./designrecord";
import type { DesignRecord } from "./designrecords";
import { designToolLine, startedStepOf } from "./designtools";
import { epicsView } from "./epics";
import { EventRing, epicEventOf, StepCard, stepEventOf } from "./eventring";
import { DesignsGetResponseSchema } from "./gen/orrery/v1/designs_pb";
import { EpicSchema, EpicsGetResponseSchema } from "./gen/orrery/v1/epics_pb";
import { type ConversationItem, ConversationItemSchema } from "./gen/orrery/v1/orrery_pb";
import { type DesignCalls, Reader, withDesignCalls } from "./reader";
import { styleDeclaration } from "./teststyle";
import { assertNone, installTestDom, removeTestDom } from "./testdom";

// Each test's name carries the token Transcript: a design's records in a conversation as round 8's section 4 draws them,
// each a one-line DesignBlock; a write a design refused because another conversation works it; a design's and a
// contract's tool calls drawn compactly; an epic's event led by its rim; and a design step's end named by its subject.

const design = "orrery-0668c87/tide-alerts";

// item is a conversation item, as the server holds it.
function item(init: MessageInitShape<typeof ConversationItemSchema>): ConversationItem {
  return create(ConversationItemSchema, init);
}

// designItem is a design item of what, touching ids, stored with words: serve writes its text as its what, then its words.
function designItem(what: string, ids: string[], words = ""): ConversationItem {
  return item({ kind: "design", time: 100n, text: words === "" ? what : `${what}\n${words}`, design: { design, what, ids } });
}

// record is the design's record with what the init gives.
const record = create(DesignsGetResponseSchema, {
  approaches: [{ seq: 2n, name: "A sender on the change record" }],
  stage: {
    steps: [
      { step: "st1", kind: "closure", subject: "the revised drafts", status: "running", created: 1000n },
      { step: "st2", kind: "discovery", subject: design, status: "done", created: 900n },
    ],
    questions: [
      { id: 1n, text: "Who hears?", answer: "As guessed", answered: 5n, accepted: true, maker: { kind: "owner_serve" } },
      { id: 2n, text: "How soon?", answer: "Office and the pilots.", answered: 5n, maker: { kind: "owner_conversation", quote: "Office and the pilots." } },
      { id: 3n, text: "Late?", answer: "Send it late", answered: 5n, maker: { kind: "conversation", reason: "a late alert still stops a berth" } },
      { id: 4n, text: "Where?", answer: "" },
    ],
    ledger: [{ id: "D4", disposition: "adopted" }],
  },
});

test("Transcript: a record reads its kind's label, tone and mark, a sentence, more, and its link", () => {
  const look = (what: string, ids: string[], words = "") => {
    const read = recordLook(designItem(what, ids, words), record);
    return [read.tone, read.mark, read.label, read.text, read.more, read.ref];
  };
  assert.deepEqual(look("answered", ["Q1"], "As guessed"), ["you", "person", "Answered", "Q1 settled: As guessed.", "you accepted the recommendation", "Q1"]);
  assert.deepEqual(look("answered", ["Q2"], "Office and the pilots."), [
    "you",
    "person",
    "Answered",
    "Q2 settled: Office and the pilots.",
    "from your answer: “Office and the pilots.”",
    "Q2",
  ]);
  assert.deepEqual(look("answered", ["Q3"], "Send it late")[0], "engine", "the Director's settling is the engine's");
  assert.deepEqual(look("answered", ["Q4"], "The quay")[4], "", "a record read before the answer reached it says nothing of how");
  assert.deepEqual(look("approach chosen", ["2"], "Yes, the sender."), [
    "you",
    "person",
    "Recorded",
    "The approach is yours: A sender on the change record.",
    "“Yes, the sender.”",
    "tide-alerts",
  ]);
  assert.deepEqual(look("steelman started", ["st1"], "D1 to D4 adopted"), ["engine", "steel", "Steelman", "Closure started.", "D1 to D4 adopted", "tide-alerts"]);
  assert.deepEqual(look("disposed", ["D4"]), ["engine", "steel", "Steelman", "D4 adopted.", "", "tide-alerts"]);
  assert.deepEqual(look("delegated", ["G1"], "Decide it as I would."), [
    "engine",
    "agent",
    "Delegated",
    "You handed this design’s decisions to the Director.",
    "“Decide it as I would.”",
    "tide-alerts",
  ]);
  assert.deepEqual(look("proposed", ["tidepool/office-alerts"]).slice(0, 4), ["attention", "doc", "Design", "Proposed office-alerts."]);
  assert.deepEqual(look("accepted", ["tidepool/change-feed"], "Accept it.").slice(0, 6), [
    "ok",
    "check",
    "Design",
    "Accepted change-feed.",
    "“Accept it.”",
    "change-feed",
  ]);
  assert.deepEqual(look("set aside", ["tidepool/pilot-push"]).slice(0, 4), ["quiet", "archive", "Design", "Set pilot-push aside."]);
  assert.deepEqual(look("revised to version 2", ["tidepool/office-alerts"]).slice(0, 4), ["engine", "doc", "Recorded", "office-alerts is now v2."]);
  assert.deepEqual(look("kept", ["A1"], "Keep the retry.").slice(0, 5), ["you", "person", "Recorded", "Kept A1.", "“Keep the retry.”"]);
  assert.deepEqual(look("research started", ["st2"], "Who is on shift?").slice(3, 5), ["A scout is out.", "Who is on shift?"]);
  assert.deepEqual(look("something new", ["X1"], "words").slice(3, 5), ["something new · X1", "words"]);
  assert.deepEqual(recordLook(designItem("answered", ["Q1"], "As guessed"), record).link, { kind: "design", design, anchor: "Q1" });
  assert.deepEqual(recordLook(designItem("proposed", ["tidepool/office-alerts"]), record).link, {
    kind: "contract",
    id: "tidepool/office-alerts",
  });
});

test("Transcript: a write refused because another conversation works the design is read from the tool's failed result", () => {
  const refusal = item({
    kind: "result",
    id: "t1",
    error: true,
    text: `permission_denied: caller: resolves to session s2, not the working conversation s1 of design ${design}`,
  });
  assert.equal(refusedDesignOf(refusal), design);
  assert.equal(refusedDesignOf({ ...refusal, error: false }), "", "a result that is no error refuses nothing");
  assert.equal(refusedDesignOf(item({ kind: "result", error: true, text: "not found" })), "");
  assert.equal(refusedLook(design).text, "This conversation cannot change tide-alerts: another conversation works it.");
});

test("Transcript: a stage call's result names the step it started, which its line's clock is read from", () => {
  assert.equal(startedStepOf('{"step":{"step":"st1","kind":"closure","subject":"x"},"pass":false}'), "st1");
  assert.equal(startedStepOf('{"step": {"step": "st-9"}}'), "st-9");
  assert.equal(startedStepOf('{"item":{"id":"D4"}}'), "", "a result that started no step names none");
});

test("Transcript: a design call's line ends with its step's running clock, at the reader's now, while the step runs", () =>
  withDom((container) => {
    const steelman = (id: string, step: string) => [
      item({ kind: "tool", tool: "mcp__orrery__design_steelman", id, input: `{"design":"${design}","delta":"the revised drafts"}` }),
      item({ kind: "result", id, text: `{"step":{"step":"${step}","kind":"closure"},"pass":false}` }),
    ];
    const items = [...steelman("a", "st1"), item({ kind: "reply", text: "Waiting on the pass." }), ...steelman("b", "st2")];
    const reader = (now: number) => (
      <Reader conversation={conversationOf(items)} seenAt={Infinity} now={now} open={false} />
    );
    draw(container, withDesignCalls(callsOf([]), reader(1192)));
    const clocks = () => [...container.querySelectorAll(".design-tool")].map((line) => line.querySelector(".step-clock")?.textContent ?? "");
    assert.deepEqual(clocks(), ["3:12", ""], "the running pass reads its clock, and the ended one none");
    draw(container, withDesignCalls(callsOf([]), reader(1250)));
    assert.deepEqual(clocks(), ["4:10", ""], "the clock moves with the reader's now");
    draw(container, reader(1250));
    assert.deepEqual(clocks(), ["", ""], "with no design record held, no clock is drawn");
  }));

test("Transcript: a design's and a contract's tool calls read compactly, by their short names and the words a reader needs", () => {
  const line = (tool: string, input: string) => designToolLine(`mcp__orrery__${tool}`, input);
  assert.deepEqual(line("design_steelman", `{"design":"${design}"}`), { name: "design_steelman", words: "discovery" });
  assert.deepEqual(line("design_steelman", `{"design":"${design}","delta":"D1 to D4 adopted"}`), {
    name: "design_steelman",
    words: "closure · D1 to D4 adopted",
  });
  assert.deepEqual(line("design_steelman", `{"design":"${design}","skipClosure":true,"reason":"nothing left open","maker":"conversation"}`), {
    name: "design_steelman",
    words: "closure skipped · nothing left open",
  });
  assert.deepEqual(line("design_research", `{"design":"${design}","repository":"/home/owner/tidepool","question":"How is a table published?"}`), {
    name: "design_research",
    words: "How is a table published?",
  });
  assert.deepEqual(line("design_answer", `{"design":"${design}","question":3,"maker":"owner_conversation","quote":"Two days then."}`), {
    name: "design_answer",
    words: "Q3 · Two days then.",
  });
  assert.deepEqual(line("design_dispose", `{"design":"${design}","item":"D4","disposition":"adopted"}`)?.words, "D4 · adopted");
  assert.deepEqual(line("design_stage", `{"design":"${design}"}`)?.words, "tide-alerts", "the design is named when it is the one value");
  assert.deepEqual(line("contract_accept", `{"id":"tidepool/office-alerts","words":"Accept office-alerts and pi`), {
    name: "contract_accept",
    words: "office-alerts · Accept office-alerts and pi…",
  });
  assert.deepEqual(line("design_reproduce", "go test ./tables -run Stale")?.words, "go test ./tables -run Stale");
  assert.equal(designToolLine("Read", "tables/publish.go"), null, "any other tool is drawn as it is");
  assert.equal(designToolLine("mcp__orrery__step_start", "{}"), null);
});

// withDom gives the check a container on the document, and removes it and the DOM however the check ends.
async function withDom(check: (container: HTMLElement) => void | Promise<void>): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  try {
    await check(container);
  } finally {
    render(null, container);
    container.remove();
    await removeTestDom(window);
  }
}

// draw renders the element into the container, and flushes its effects.
function draw(container: HTMLElement, element: JSX.Element): void {
  act(() => {
    render(element, container);
  });
}

// conversationOf is a conversation holding the items given.
function conversationOf(items: ConversationItem[]): Conversation {
  return { transcript: "t", seq: 1n, items, oldest: 0n, more: false, state: undefined, unfinished: [], queued: [], unsent: [] };
}

// callsOf is the design calls over the record, recording each design a link opens with its anchor.
function callsOf(opened: string[]): DesignCalls {
  const records = new Map<string, DesignRecord>([[design, { get: record, error: "" }]]);
  return { records, answer: async () => {}, openDesign: (id, anchor) => opened.push(`${id}#${anchor}`) };
}

test("Transcript: a design item draws as a one-line DesignBlock, whose link opens the design at the question", () =>
  withDom((container) => {
    const opened: string[] = [];
    const items = [designItem("answered", ["Q1"], "As guessed"), designItem("delegated", ["G1"], "Decide it as I would.")];
    draw(container, withDesignCalls(callsOf(opened), <Reader conversation={conversationOf(items)} seenAt={Infinity} open={false} />));
    const blocks = [...container.querySelectorAll<HTMLElement>(".design-record")];
    assert.equal(blocks.length, 2);
    const [answered, delegated] = blocks;
    assert.ok(answered.classList.contains("oneline") && answered.classList.contains("you"));
    assert.equal(answered.querySelector(".label")?.textContent, "Answered");
    assert.equal(answered.querySelector(".body")?.textContent, "Q1 settled: As guessed. · you accepted the recommendation");
    assert.equal(delegated.getAttribute("data-mark"), "agent");
    act(() => {
      answered.querySelector<HTMLElement>(".design-ref")?.click();
    });
    assert.deepEqual(opened, [`${design}#Q1`]);
    assert.equal(styleDeclaration(".reader .design-record .design-ref", "color"), "var(--o-role-ref)");
    assertNone(container.querySelector(".design-line"), "no round 6 design line is drawn");
  }));

test("Transcript: a question the conversation asks links also in the design, which opens the design at its thread", () =>
  withDom((container) => {
    const opened: string[] = [];
    const asked = designItem("asked", ["Q4"], "Where?");
    draw(container, withDesignCalls(callsOf(opened), <Reader conversation={conversationOf([asked])} seenAt={Infinity} open={false} />));
    const link = container.querySelector<HTMLElement>('section[aria-label="question Q4"] button.qt-other');
    assert.equal(link?.textContent, "also in the design");
    act(() => {
      link?.click();
    });
    assert.deepEqual(opened, [`${design}#Q4`]);
    const unopened: DesignCalls = { ...callsOf([]), openDesign: undefined };
    draw(container, withDesignCalls(unopened, <Reader conversation={conversationOf([asked])} seenAt={Infinity} open={false} />));
    assertNone(container.querySelector(".qt-other"), "with nothing to open the design, the thread links nowhere");
  }));

test("Transcript: a refused write draws its call's line and, after it, the refused line, outside any run", () =>
  withDom((container) => {
    const opened: string[] = [];
    const call = (id: string, tool = "Read") => item({ kind: "tool", tool, id, input: `${id}.go` });
    const result = (id: string, text = "ok", error = false) => item({ kind: "result", id, text, error });
    const refusalText = `permission_denied: caller: resolves to session s2, not the working conversation s1 of design ${design}`;
    const items = [
      call("a"),
      result("a"),
      item({ kind: "tool", tool: "mcp__orrery__contract_row", id: "r", input: '{"contract":"tidepool/office-alerts","row":"R5"}' }),
      result("r", refusalText, true),
      call("b"),
      result("b"),
      call("c"),
      result("c"),
    ];
    draw(container, withDesignCalls(callsOf(opened), <Reader conversation={conversationOf(items)} seenAt={Infinity} open={false} />));
    const refused = container.querySelector<HTMLElement>(".design-record.bad");
    assert.ok(refused !== null, "the refused line is drawn");
    assert.equal(refused.querySelector(".body")?.textContent, "This conversation cannot change tide-alerts: another conversation works it.");
    const callLine = refused.previousElementSibling;
    assert.equal(callLine?.querySelector("b")?.textContent, "contract_row", "the refused call's line comes first, by its short name");
    assert.equal(callLine?.querySelector(".in")?.textContent, "office-alerts · R5");
    act(() => {
      refused.querySelector<HTMLElement>(".design-ref")?.click();
    });
    assert.deepEqual(opened, [`${design}#`]);
  }));

test("Transcript: an epic's event is led by the epic's rim, from the detail the poll holds", () =>
  withDom((container) => {
    const epic = create(EpicSchema, { id: "tidepool/change-feed", slug: "change-feed", live: true });
    const detail = create(EpicsGetResponseSchema, { epic, requirements: [{ id: "R1", state: "proven" }, { id: "R2", state: "in_flight" }] });
    const calls: EpicCalls = {
      get: async () => detail,
      answer: async () => "",
      openEpic: () => {},
      openStep: () => {},
      stepResult: async () => "",
      now: 0,
      epics: epicsView([epic], new Map([[epic.id, detail]])),
    };
    const text = `<orrery-event kind="release" id="epic:tidepool/change-feed:released">\nReleased v0.47.0. office-alerts has started.\n</orrery-event>`;
    const event = epicEventOf(text);
    assert.ok(event !== null);
    draw(container, <EventRing event={event} calls={calls} />);
    const head = container.querySelector('[data-shape="block"] > .head');
    assert.equal(head?.firstElementChild?.classList.contains("epicmark"), true, "the epic's rim leads the event's head");
    assert.deepEqual(
      [...(head?.querySelectorAll(".epicmark .rim") ?? [])].map((segment) => segment.getAttribute("data-state")),
      ["proven", "in_flight"],
    );
    assertNone(head?.querySelector(":scope > svg.icon"), "the rim stands in the release icon's place");
    draw(container, <EventRing event={event} calls={{ ...calls, epics: epicsView([], new Map()) }} />);
    const unknown = container.querySelector('[data-shape="block"] > .head');
    assertNone(unknown?.querySelector(".epicmark"), "an epic the poll does not hold has no rim");
    assert.equal(unknown?.firstElementChild?.classList.contains("icon"), true, "its event is led by its kind's icon");
  }));

test("Transcript: a design step's end is named by its kind and what it looked into, from its design's record", () =>
  withDom((container) => {
    const text =
      '<orrery-event kind="step_end" id="step:st1" end="returned" status="done">\nThe drafts hold.\n</orrery-event>';
    const event = stepEventOf(text);
    assert.ok(event !== null);
    draw(container, withDesignCalls(callsOf([]), <StepCard event={event} />));
    assert.equal(container.querySelector(".head .who")?.textContent, "closure · the revised drafts");
    draw(container, <StepCard event={event} />);
    assert.equal(container.querySelector(".head .who")?.textContent, "st1", "with no record held the step goes by its id");
  }));

test("Transcript: DesignBlock draws its link as words when nothing opens it", () =>
  withDom((container) => {
    const opened: RecordLink[] = [];
    draw(container, <DesignBlock look={refusedLook(design)} />);
    assertNone(container.querySelector("button.design-ref"), "a link nothing opens is no button");
    assert.equal(container.querySelector(".design-ref")?.textContent, "tide-alerts");
    draw(container, <DesignBlock look={refusedLook(design)} onOpen={(link) => opened.push(link)} />);
    act(() => {
      container.querySelector<HTMLElement>("button.design-ref")?.click();
    });
    assert.deepEqual(opened, [{ kind: "design", design, anchor: "" }]);
  }));
