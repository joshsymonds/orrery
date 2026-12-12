import assert from "node:assert/strict";
import { test } from "node:test";

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { render } from "preact";

import { type AdditionDecision, type ContractDesign, type DocMarks, ContractBody } from "./contract";
import type { ByMark, RowAbout } from "./contracts";
import { at } from "./fixtures/clock";
import { officeBody, officeId, officeRequirements, q3 } from "./fixtures/contractdesign";
import { tideAccepted, tideProposed, tideReady } from "./fixtures/contractrecords";
import type { ContractVersion, ContractsGetResponse } from "./gen/orrery/v1/contracts_pb";
import { type EpicContract, EpicContractSchema, type EpicRequirement, EpicRequirementSchema } from "./gen/orrery/v1/epics_pb";
import { clock } from "./reader";
import { assertNone, installTestDom, removeTestDom } from "./testdom";

type Props = Parameters<typeof ContractBody>[0];

// acceptedAt is the unix second the synthetic contract was accepted at.
const acceptedAt = 1_783_000_000n;

// sectionNames are the ten sections of a contract's document, in the order the document draws them.
const sectionNames = [
  "What you asked for",
  "What could go wrong, and how much we care",
  "Things you did not ask for",
  "What will be true when done",
  "What I’m assuming",
  "What we won’t do",
  "How, and why not the other ways",
  "What leaves this machine or can’t be undone",
  "Decisions I need from you",
  "Checks the machines run",
];

// fields is a synthetic accepted contract, with a value in every field the document shows.
const fields: MessageInitShape<typeof EpicContractSchema> = {
  title: "Show the accepted contract",
  approved: "approved by you",
  intent: "Show the accepted contract read-only.",
  failures: [
    { id: "F1", text: "The page drifts from the contract.", rating: "limited", response: "prevent: a test" },
    { id: "F2", text: "A field goes missing.", rating: "serious", response: "detect: the section test" },
  ],
  care: "serious",
  additions: [{ location: "web/src/contract.tsx", what: "a read-only body", why: "the summary opens it", cost: "one component" }],
  premises: [{ id: "P1", text: "The contract is final once accepted.", ifWrong: "the page shows a stale copy." }],
  exclusions: ["no Accept button", "no editing"],
  approach: "Render the stored contract as text.",
  alternatives: [{ alternative: "Render markdown", whyNot: "It would parse markup.", reconsider: "If the contract gains formatting." }],
  releaseSteps: [{ step: "Deploy the web bundle", target: "the web host", undo: "redeploy the last bundle" }],
  releaseThen: "the page is live.",
  checks: "go test ./...\njust check",
  base: "0123456789abcdef0123456789abcdef01234567",
  accepted: acceptedAt,
};

const requirements: EpicRequirement[] = [
  create(EpicRequirementSchema, { id: "R1", text: "The page opens with the title.", evidence: "go test ./web -run Title", kind: "check" }),
  create(EpicRequirementSchema, { id: "R2", text: "No field is editable.", evidence: "a reviewer reads the page", kind: "review" }),
];

// withDoc draws ContractBody with props on a fresh DOM, runs check on it, and removes the DOM however the check ends.
async function withDoc(props: Props, check: (container: HTMLElement) => void): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  try {
    render(<ContractBody {...props} />, container);
    check(container);
  } finally {
    render(null, container);
    await removeTestDom(window);
  }
}

// newestOf is the newest version of a contract record, which the document draws.
function newestOf(get: ContractsGetResponse): ContractVersion {
  const newest = get.versions[get.versions.length - 1];
  assert.ok(newest !== undefined, "the record holds a version");
  return newest;
}

// contractOf is the contract a version holds, which the record always fills.
function contractOf(version: ContractVersion): EpicContract {
  assert.ok(version.contract !== undefined, "the version holds a contract");
  return version.contract;
}

// propsOf is the props that draw a record's newest version, with extra props on top.
function propsOf(get: ContractsGetResponse, extra: Partial<Props> = {}): Props {
  const version = newestOf(get);
  return { contract: contractOf(version), requirements: version.requirements, decisions: version.decisions, ...extra };
}

// officeProps draws office-alerts v1, as round 8's world holds it, with extra props on top.
function officeProps(extra: Partial<Props> = {}): Props {
  return { contractId: officeId, contract: officeBody(), requirements: officeRequirements(), decisions: [], ...extra };
}

// noMarks are the marks of a body that wears none, which a test changes one mark of.
const noMarks: DocMarks = {
  concerned: new Set(),
  unread: false,
  read: false,
  changedRows: new Set(),
  version: 1,
  pending: new Map(),
  refused: new Map(),
};

// marksOf are the marks a record's newest version gives the document: its changed rows, its open decisions' rows as
// concerned, and whether its irreversible section is unread.
function marksOf(get: ContractsGetResponse, unread: boolean): DocMarks {
  const version = newestOf(get);
  return {
    ...noMarks,
    concerned: new Set(version.decisions.filter((decision) => decision.answer === "").map((decision) => decision.row)),
    unread,
    changedRows: new Set(version.changedRows),
    version: Number(version.version),
  };
}

// you is the by-mark of a change the owner made in the conversation at 15:09.
const you: ByMark = { who: "you", verb: "Kept", at: clock(at("@15:09")), where: "in the conversation", words: "Keep the retry.", via: "the conversation" };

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

// textsOf returns the text of each element under root that matches selector.
function textsOf(root: ParentNode, selector: string): (string | null)[] {
  return all(root, selector).map((element) => element.textContent);
}

// sectionOf is the section of the document with the given name.
function sectionOf(container: HTMLElement, name: string): HTMLElement {
  return one(container, `section[aria-label="${name}"]`);
}

// columnsOf are the column names of a section's table, the empty columns left out.
function columnsOf(section: HTMLElement): (string | null)[] {
  return textsOf(section, ".tr.head > span").filter((text) => text !== "");
}

// toneOf is the tone a chip carries: bad, live, or none for a quiet chip.
function toneOf(chip: HTMLElement): string {
  if (chip.classList.contains("bad")) {
    return "bad";
  }
  return chip.classList.contains("live") ? "live" : "";
}

// talkOf is the row control of the row with the given id.
function talkOf(container: HTMLElement, id: string): HTMLElement {
  return one(container, `.tr[data-row="${id}"] button[aria-label="Talk about this row"]`);
}

test("ContractDoc: the document draws its decision line, then the ten sections in order under their names", () =>
  withDoc(propsOf(tideProposed), (container) => {
    assert.equal(textsOf(container, "article.contract > section.dline h2")[0], "Alert the harbour office within a minute when a published tide table changes.");
    assert.deepEqual(
      all(container, "article.contract > section[aria-label]").map((section) => section.getAttribute("aria-label")),
      sectionNames,
    );
    assert.deepEqual(textsOf(container, "article.contract > section[aria-label] > .sec > .name"), sectionNames);
  }));

test("ContractDoc: each section head leads with its icon in its hue, as round 8 heads them", () =>
  withDoc(propsOf(tideProposed), (container) => {
    assert.deepEqual(
      all(container, "article.contract > section[aria-label] > .sec").map((head) => [
        head.getAttribute("data-hue"),
        head.firstElementChild?.matches("svg.icon") ?? false,
      ]),
      [
        ["ref", true],
        ["3", true],
        ["2", true],
        ["4", true],
        ["1", true],
        ["halt", true],
        ["5", true],
        ["engine", true],
        ["ref", true],
        ["ok", true],
      ],
    );
  }));

test("ContractDoc: each section's table draws its column names in order", () =>
  withDoc(propsOf(tideProposed), (container) => {
    assert.deepEqual(columnsOf(sectionOf(container, sectionNames[1])), ["if this happened", "how bad", "what we do"]);
    assert.deepEqual(columnsOf(sectionOf(container, sectionNames[2])), ["what", "why", "cost"]);
    assert.equal(all(sectionOf(container, sectionNames[2]), ".tr.head > span").length, 5, "the additions have five columns");
    assert.deepEqual(columnsOf(sectionOf(container, sectionNames[3])), ["must be true", "how we’ll know"]);
    assert.deepEqual(columnsOf(sectionOf(container, sectionNames[4])), ["assumption", "if wrong"]);
    assert.deepEqual(columnsOf(sectionOf(container, sectionNames[6])), ["alternative", "why not", "reconsider when"]);
    assert.deepEqual(columnsOf(sectionOf(container, sectionNames[7])), ["step", "target", "undo"]);
    assert.equal(sectionOf(container, sectionNames[8]).querySelectorAll(".tbl").length, 0, "decisions are threads, not a table");
  }));

test("ContractDoc: each failure's how-bad chip carries the tone of its rating", () =>
  withDoc(propsOf(tideProposed), (container) => {
    const rows = all(sectionOf(container, sectionNames[1]), ".tr[data-row]");
    assert.deepEqual(
      rows.map((row) => [row.getAttribute("data-row"), one(row, ".chip").textContent, toneOf(one(row, ".chip"))]),
      [
        ["F1", "limited", ""],
        ["F2", "serious", "live"],
        ["F3", "severe", "bad"],
      ],
    );
  }));

test("ContractDoc: each row's id chip carries its kind in data-k, an addition's A<n> by its place", () =>
  withDoc(propsOf(tideProposed), (container) => {
    assert.deepEqual(
      all(container, ".tr[data-row] > span:first-child .idc").map((chip) => [chip.textContent, chip.getAttribute("data-k")]),
      [
        ["F1", "F"],
        ["F2", "F"],
        ["F3", "F"],
        ["A1", "A"],
        ["R1", "R"],
        ["R2", "R"],
        ["R3", "R"],
        ["R4", "R"],
        ["R5", "R"],
        ["P1", "P"],
        ["P2", "P"],
      ],
    );
  }));

test("ContractDoc: the care note says the level of care in its tone and the failures that set it", () =>
  withDoc(officeProps(), (container) => {
    const note = one(sectionOf(container, sectionNames[1]), ".care-note");
    assert.equal(note.textContent, "Level of care: severe, set by F2");
    assert.ok(one(note, "b").classList.contains("is-bad"));
    assert.equal(one(note, ".idc").textContent, "F2");
  }));

test("ContractDoc: an Epics.Get contract draws its own line: care and the rows that set it, no decision, when it was accepted", () =>
  withDoc({ contract: create(EpicContractSchema, fields), requirements }, (container) => {
    assert.deepEqual(
      all(container, "article.contract > section[aria-label]").map((section) => section.getAttribute("aria-label")),
      sectionNames,
    );
    assert.deepEqual(textsOf(sectionOf(container, sectionNames[8]), ".inote"), ["None."]);
    assert.equal(one(container, ".dline .care").textContent, "Level of care serious set by F2");
    assert.deepEqual(textsOf(container, ".dline .facts > span:not(.care)"), [
      "Decisions needed: none",
      `accepted ${clock(acceptedAt)}`,
      "⎇",
    ]);
    assert.equal(one(container, ".dline .facts .commit-mark").getAttribute("aria-label"), fields.base);
    assert.equal(container.querySelectorAll("button").length, 0);
    assert.equal(container.querySelectorAll(".dline .approved").length, 0, "the approved sentence is not drawn: the by-mark says it");
  }));

test("ContractDoc: a line the record gives is drawn in place of the contract's own", () =>
  withDoc(propsOf(tideProposed, { line: <section class="dline given">the record’s line</section> }), (container) => {
    assert.equal(container.querySelectorAll(".dline").length, 1);
    assert.equal(one(container, ".dline").textContent, "the record’s line");
  }));

test("ContractDoc: with no open decision the section says None. Settled: over each settled decision's line", () =>
  withDoc(propsOf(tideReady), (container) => {
    const section = sectionOf(container, sectionNames[8]);
    const note = one(section, ".inote.ok");
    assert.equal(note.textContent, "None. Settled:");
    assert.ok(note.querySelector("svg.icon") !== null, "the note leads with its check");
    const settled = one(section, '.ask.folded[aria-label="decision D1"]');
    assert.equal(one(settled, "b").textContent, "The next two days only");
    assert.equal(section.querySelectorAll(".ask.qthread").length, 0, "no open thread");
  }));

test("ContractDoc: each field's text lands in its section, the release's then line led by Then", () =>
  withDoc(propsOf(tideProposed), (container) => {
    assert.equal(textsOf(container, ".intent")[0], contractOf(newestOf(tideProposed)).intent);
    assert.deepEqual(textsOf(sectionOf(container, sectionNames[2]), ".tr[data-row] .wide"), [
      "Retry a failed send three times. at alerts/send.go",
      "The office’s endpoint dropped 2 of the last 100 test sends.",
      "One file. No new service.",
    ]);
    assert.deepEqual(textsOf(sectionOf(container, sectionNames[3]), ".tr[data-row] .strong"), [
      "A changed table alerts the office within a minute.",
      "An unchanged table sends nothing.",
      "One table makes one alert.",
      "The alert names the table’s own port.",
      "A failed send is retried three times.",
    ]);
    assert.deepEqual(textsOf(sectionOf(container, sectionNames[4]), ".tr[data-row] .strong"), [
      "A published table has one hash, seen in tables/publish.go.",
      "The office’s endpoint answers within five seconds.",
    ]);
    assert.deepEqual(textsOf(sectionOf(container, sectionNames[5]), ".exclusions li"), [
      "No SMS or email. The office asked for its endpoint only.",
      "No change to how tables are published. It is out of scope.",
    ]);
    assert.deepEqual(textsOf(sectionOf(container, sectionNames[6]), ".approach"), [
      "A watcher compares each published table’s hash on write and sends one alert per changed table to the office’s endpoint.",
    ]);
    assert.deepEqual(textsOf(sectionOf(container, sectionNames[6]), ".tr .strong"), ["Poll each table once a minute.", "Alert from the publisher itself."]);
    assert.deepEqual(textsOf(sectionOf(container, sectionNames[7]), ".tr .strong"), [
      "Merge the epic’s candidate into main, so the watcher ships.",
      "Turn alerts on for the harbour office, so they start receiving them.",
    ]);
    assert.deepEqual(textsOf(sectionOf(container, sectionNames[7]), ".inote.then"), [
      "Then: one real change to a table alerts the office once, within a minute.",
    ]);
  }));

test("ContractDoc: the checks are a keyed list, the machines' lines and the fixed Quality bar line in place of the verbatim one", () =>
  withDoc(officeProps(), (container) => {
    const list = one(sectionOf(container, sectionNames[9]), ".checks-list");
    assert.deepEqual(textsOf(list, ".k"), ["Checks", "Quality bar"]);
    assert.equal(one(list, ".checks").textContent, "go test ./alerts/...; then the full gate, just check.");
    assert.equal(
      list.lastElementChild?.textContent,
      "Fixed for every Change: failing, low-quality or bad code is unacceptable; missing a platonic ideal is not a defect.",
    );
    assert.equal(list.textContent?.includes("Quality Bar:"), false, "the verbatim line is not drawn twice");
  }));

test("ContractDoc: a requirement's evidence is code with its conclusion under it, a review's is words, and none says so", () => {
  const reqs = [
    ...officeRequirements().slice(0, 1),
    create(EpicRequirementSchema, { id: "R2", text: "Reads well.", evidence: "a reviewer reads it", kind: "review" }),
    create(EpicRequirementSchema, { id: "R3", text: "Has no test.", evidence: "", kind: "check" }),
  ];
  return withDoc(officeProps({ requirements: reqs }), (container) => {
    const r1 = one(container, '.tr[data-row="R1"]');
    assert.equal(one(r1, "code").textContent, "go test ./alerts -run AlertWithinMinute");
    assert.equal(one(r1, ".proves").textContent, "The send follows the change record, not a timer.");
    const r2 = one(container, '.tr[data-row="R2"]');
    assertNone(r2.querySelector("code"));
    assert.ok(r2.textContent?.includes("a reviewer reads it"));
    assert.equal(one(container, '.tr[data-row="R3"] .is-bad').textContent, "no evidence named");
  });
});

test("ContractDoc: a release step that cannot be undone says so in a bad chip, and the head counts the steps and it", () =>
  withDoc(officeProps(), (container) => {
    const section = sectionOf(container, sectionNames[7]);
    assert.equal(one(section, ".sec .n").textContent, "2 steps · 1 cannot be undone");
    const rows = all(section, ".tr[data-row]");
    assert.deepEqual(rows.map((row) => row.classList.contains("undo-none")), [false, true]);
    const chip = one(rows[1], ".chip.bad");
    assert.equal(chip.textContent, "none: cannot be undone");
    assert.ok(chip.querySelector("svg.icon") !== null, "the chip leads with a warn mark");
  }));

test("ContractDoc: a contract with no additions says every row traces to something the owner said", () =>
  withDoc(propsOf(tideProposed, { contract: create(EpicContractSchema, { ...fields, additions: [] }) }), (container) => {
    assert.deepEqual(textsOf(sectionOf(container, sectionNames[2]), ".inote"), [
      "Nothing was added. Every row traces to something you said.",
    ]);
    assert.equal(sectionOf(container, sectionNames[2]).querySelectorAll(".tr").length, 0);
  }));

test("ContractDoc: markup in a field renders as text, never as elements", () => {
  const markup = '<img src="x" onerror="alert(1)"><b>bold</b>';
  return withDoc({ contract: create(EpicContractSchema, { ...fields, intent: markup }), requirements }, (container) => {
    assert.equal(textsOf(container, "article.contract .intent")[0], markup);
    assert.equal(container.querySelectorAll(".intent *").length, 0);
    assert.equal(container.querySelectorAll("img").length, 0);
  });
});

test("ContractDoc: nothing on the page is editable: no input, textarea or form", () =>
  withDoc(propsOf(tideProposed), (container) => {
    assert.equal(container.querySelectorAll("input, textarea, form").length, 0);
  }));

test("ContractMine: each open decision is a thread, its concerned row and the decisions section are marked attention", () =>
  withDoc(propsOf(tideProposed, { marks: marksOf(tideProposed, false) }), (container) => {
    const thread = one(container, '.ask.qthread[aria-label="decision D1"]');
    assert.equal(one(thread, ".q").textContent, "Alert on every change, or only on changes to the next two days’ tables?");
    assert.deepEqual(
      all(thread, ".opt").map((option) => [one(option, ".nm").textContent, option.querySelector(".chip")?.textContent ?? ""]),
      [
        ["The next two days only", "recommended"],
        ["Every change", ""],
      ],
    );
    assert.equal(thread.querySelectorAll("button, textarea").length, 0, "a contract's own decision is answered in the conversation");
    assert.ok(one(container, '.tr[data-row="R1"]').classList.contains("attention"));
    assert.equal(one(container, '.tr[data-row="R2"]').classList.contains("attention"), false);
    const section = sectionOf(container, sectionNames[8]);
    assert.ok(one(section, ".sec").classList.contains("attention"));
    assert.equal(textsOf(section, ".sec .n")[0], "1");
  }));

test("ContractMine: a design question the contract carries is a thread among its decisions, and counts as one", () => {
  const answered: bigint[] = [];
  const design: ContractDesign = {
    questions: [q3()],
    log: [],
    steps: [],
    delegations: [],
    onAnswer: (question) => {
      answered.push(question);
      return Promise.resolve();
    },
  };
  return withDoc(officeProps({ design }), (container) => {
    const section = sectionOf(container, sectionNames[8]);
    assert.ok(one(section, ".sec").classList.contains("attention"));
    assert.equal(one(section, ".sec .n").textContent, "1");
    const thread = one(section, '.ask.qthread[aria-label="question Q3"]');
    // Round 8's thread box is one line (DECISIONS.md F2's QuestionThread), an input named answer.
    assert.ok(thread.querySelector('input[aria-label="answer"]') !== null, "the design's question has its own box");
    assert.equal(section.querySelectorAll(".inote.ok").length, 0, "none is not said while a question is open");
  });
});

test("ContractMine: a carried question once answered is settled under None. Settled:", () => {
  const design: ContractDesign = { questions: [q3(true)], log: [], steps: [], delegations: [], onAnswer: () => Promise.resolve() };
  return withDoc(officeProps({ design }), (container) => {
    const section = sectionOf(container, sectionNames[8]);
    assert.equal(one(section, ".inote.ok").textContent, "None. Settled:");
    assert.ok(section.querySelector('.ask.settled[aria-label="question Q3"]') !== null);
    assert.equal(section.querySelectorAll(".sec .n").length, 0);
  });
});

test("ContractMine: an unread irreversible section is marked read this before Accept, and the ref is that section", () => {
  let drawn: HTMLElement | null = null;
  return withDoc(
    propsOf(tideProposed, { marks: marksOf(tideProposed, true), irreversibleRef: (element) => (drawn = element) }),
    (container) => {
      const section = sectionOf(container, sectionNames[7]);
      assert.ok(one(section, ".sec").classList.contains("attention"));
      assert.equal(textsOf(section, ".sec .unread")[0], "read this before Accept");
      assert.equal(drawn, section, "the ref names the irreversible section");
    },
  );
});

test("ContractMine: a read irreversible section says the owner read it, with no attention", () =>
  withDoc(officeProps({ marks: { ...noMarks, read: true } }), (container) => {
    const section = sectionOf(container, sectionNames[7]);
    assert.equal(one(section, ".sec").classList.contains("attention"), false);
    assert.equal(section.querySelectorAll(".unread").length, 0);
    assert.equal(one(section, ".sec .rest").textContent, "you read this");
  }));

test("ContractMine: each row's control calls onAbout with the row named with its contract, and its text", () => {
  const calls: RowAbout[] = [];
  return withDoc(officeProps({ onAbout: (about) => calls.push(about) }), (container) => {
    talkOf(container, "F1").click();
    talkOf(container, "A1").click();
    talkOf(container, "R1").click();
    talkOf(container, "P1").click();
    assert.deepEqual(calls, [
      { id: "office-alerts F1", text: "The office received the same alert many times." },
      { id: "office-alerts A1", text: "Retry a failed send three times." },
      { id: "office-alerts R1", text: "A changed table alerts the office within a minute." },
      { id: "office-alerts P1", text: "The office’s endpoint answers within five seconds. Measured over 100 test sends." },
    ]);
  });
});

test("ContractMine: the row control of the About is lit, and no other", () =>
  withDoc(officeProps({ onAbout: () => undefined, aboutId: "office-alerts R2" }), (container) => {
    assert.deepEqual(
      all(container, ".say.on").map((say) => say.closest(".tr")?.getAttribute("data-row")),
      ["R2"],
    );
  }));

test("ContractMine: Keep and Strike call keeping with the addition's position, once each", () => {
  const calls: string[] = [];
  const keeping = {
    sending: false,
    onKeep: (index: number) => calls.push(`keep ${index}`),
    onStrike: (index: number) => calls.push(`strike ${index}`),
  };
  return withDoc(propsOf(tideProposed, { keeping }), (container) => {
    const [keep, strike] = all(container, ".keepdrop button");
    assert.equal(keep?.textContent, "Keep");
    assert.equal(strike?.textContent, "Strike");
    keep?.click();
    strike?.click();
    assert.deepEqual(calls, ["keep 0", "strike 0"]);
  });
});

test("ContractMine: an addition no one decided is on the attention rail and says where to decide it", () =>
  withDoc(officeProps({ asked: [clock(at("@15:03"))], keeping: { sending: false, onKeep: () => undefined, onStrike: () => undefined } }), (container) => {
    const section = sectionOf(container, sectionNames[2]);
    assert.ok(one(section, ".sec").classList.contains("attention"));
    assert.ok(one(section, '.tr[data-row="A1"]').classList.contains("attention"));
    assert.equal(
      one(section, ".inote.asked").textContent,
      `Asked in the conversation ${clock(at("@15:03"))}. Say “keep it” or “strike it” there, or press here.`,
    );
  }));

test("ContractMine: a kept addition replaces its buttons with a kept chip and says who kept it, when and in what words", () => {
  const kept: AdditionDecision[] = [{ kind: "kept", by: you }];
  const keeping = { sending: false, onKeep: () => undefined, onStrike: () => undefined };
  return withDoc(officeProps({ additionDecisions: kept, keeping }), (container) => {
    const section = sectionOf(container, sectionNames[2]);
    assert.equal(section.querySelectorAll(".keepdrop").length, 0);
    const chip = one(section, ".chip.decided.kept");
    assert.equal(chip.textContent, "kept");
    assert.ok(chip.querySelector("svg.icon") !== null);
    assert.equal(one(section, ".decided-by .by").textContent, `Kept by you · ${clock(at("@15:09"))} · in the conversation`);
    assert.equal(one(section, ".decided-by .why").textContent, "“Keep the retry.”");
    assert.equal(one(section, ".sec").classList.contains("attention"), false);
  });
});

test("ContractMine: a struck addition reads struck in both cells, with a struck chip, who struck it and what goes with it", () => {
  const struck: AdditionDecision[] = [{ kind: "struck", by: { ...you, verb: "Struck", words: "Strike the retry." }, removed: ["R4"] }];
  return withDoc(officeProps({ additionDecisions: struck }), (container) => {
    const row = one(container, '.tr[data-row="A1"]');
    assert.ok(row.classList.contains("struck"));
    assert.equal(one(row, ".chip.decided.struck").textContent, "struck");
    assert.equal(
      one(sectionOf(container, sectionNames[2]), ".inote.removes").textContent,
      "R4 goes with it. The Director is removing it as the next version.",
    );
  });
});

test("ContractMine: an addition no one can keep or strike here says nothing of pressing, though it stays on the rail", () =>
  withDoc(officeProps(), (container) => {
    const section = sectionOf(container, sectionNames[2]);
    assert.ok(one(section, '.tr[data-row="A1"]').classList.contains("attention"));
    assert.equal(section.querySelectorAll(".inote.asked").length, 0);
  }));

test("ContractMine: on a frozen contract an addition no one decided reads not decided, with no rail and no note", () =>
  withDoc(officeProps({ frozen: true, attending: false }), (container) => {
    const section = sectionOf(container, sectionNames[2]);
    assert.equal(one(section, '.tr[data-row="A1"] .end .chip').textContent, "not decided");
    assert.equal(section.querySelectorAll(".attention, .inote.asked").length, 0);
  }));

test("ContractMine: with no onAbout no row has a control, and the additions have no Keep or Strike", () =>
  withDoc(propsOf(tideProposed), (container) => {
    assert.equal(container.querySelectorAll("button").length, 0);
  }));

test("ContractVersions: the changed rows carry a changed in v2 chip, and no section head does", () =>
  withDoc(propsOf(tideProposed, { marks: marksOf(tideProposed, false) }), (container) => {
    assert.deepEqual(
      all(container, ".tr[data-row]")
        .filter((row) => row.querySelector(".chip.new") !== null)
        .map((row) => row.getAttribute("data-row")),
      ["F2", "R3"],
    );
    assert.equal(container.querySelectorAll(".sec .chip").length, 0);
    assert.deepEqual(textsOf(container, ".chip.new"), ["changed in v2", "changed in v2"]);
  }));

test("ContractVersions: with no marks nothing is marked changed", () =>
  withDoc(propsOf(tideProposed), (container) => {
    assert.equal(container.querySelectorAll(".chip.new").length, 0);
  }));

test("ContractRevise: rows the Director revises, writes or removes are on a dashed rail with a live chip saying which", () => {
  const marks: DocMarks = {
    ...noMarks,
    pending: new Map([
      ["R1", "changing"],
      ["R4", "removing"],
      ["P1", "adding"],
    ]),
  };
  return withDoc(officeProps({ marks }), (container) => {
    assert.deepEqual(
      all(container, ".tr.pending").map((row) => [row.getAttribute("data-row"), one(row, ".chip.live").textContent]),
      [
        ["R1", "being revised"],
        ["R4", "being removed"],
        ["P1", "being written"],
      ],
    );
  });
});

test("ContractRefused: a row the checks refused is on the bad rail with the reason under it, and a field's in its section", () => {
  const marks: DocMarks = {
    ...noMarks,
    refused: new Map([
      ["R4", "it names no evidence. Every requirement names the test that proves it."],
      ["intent", "it is empty."],
    ]),
  };
  return withDoc(officeProps({ marks }), (container) => {
    const row = one(container, '.tr[data-row="R4"]');
    assert.ok(row.classList.contains("refused"));
    assert.equal(
      one(sectionOf(container, sectionNames[3]), ".inote.refused").textContent,
      "Refused by the checks: it names no evidence. Every requirement names the test that proves it.",
    );
    assert.equal(one(sectionOf(container, sectionNames[0]), ".inote.refused").textContent, "Refused by the checks: it is empty.");
  });
});

test("ContractDraft: a first draft draws only the sections written so far", () =>
  withDoc(
    officeProps({
      drafting: true,
      contract: officeBody({ premises: [], exclusions: [], approach: "", alternatives: [], releaseSteps: [], releaseThen: "", checks: "", additions: [] }),
    }),
    (container) => {
      assert.deepEqual(
        all(container, "article.contract > section[aria-label]").map((section) => section.getAttribute("aria-label")),
        [sectionNames[0], sectionNames[1], sectionNames[3]],
      );
    },
  ));

test("ContractMine: a body that is not attending draws no attention and says Decisions needed none, with a decision open", () =>
  withDoc(propsOf(tideProposed, { attending: false, marks: marksOf(tideProposed, true) }), (container) => {
    assert.equal(container.querySelectorAll(".attention").length, 0);
    assert.equal(container.querySelectorAll(".unread").length, 0);
    assert.equal(textsOf(container, ".dline .facts > span")[1], "Decisions needed: none");
    assert.equal(sectionOf(container, sectionNames[8]).querySelectorAll(".sec .n").length, 0);
  }));

test("ContractDoc: an accepted record's body draws its document whole", () =>
  withDoc(propsOf(tideAccepted, { attending: false, frozen: true }), (container) => {
    assert.equal(all(container, "article.contract > section[aria-label]").length, 10);
  }));
