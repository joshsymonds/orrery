// An invented design at each moment of its life, as Designs.Get and Contracts.Get serve it: tide-alerts in tidepool, the
// round 8 wireframe's own synthetic world. A conversation about a stale tide table starts the design; its scouts read the
// repository; it asks four questions; it weighs three approaches; it splits into four contracts; the steelman's discovery
// returns six findings and closure comes back ready; the contracts are proposed and accepted, and their epics build. The
// stories and the tests of the design's page read it. Nothing here is real data.

import { create, type MessageInitShape } from "@bufbuild/protobuf";

import {
  type Contract,
  ContractLeftSchema,
  ContractLengthSchema,
  ContractSchema,
  ContractsGetResponseSchema,
  type ContractsGetResponse,
} from "../gen/orrery/v1/contracts_pb";
import {
  type Design,
  DesignApproachSchema,
  DesignChoiceSchema,
  DesignDecisionSchema,
  DesignDelegationSchema,
  DesignDispositionSchema,
  type DesignDraft,
  DesignDraftSchema,
  DesignLedgerItemSchema,
  DesignLogLineSchema,
  DesignQuestionSchema,
  DesignSchema,
  DesignStepSchema,
  type DesignStep,
  DesignSteelmanReturnSchema,
  DesignsGetResponseSchema,
  type DesignsGetResponse,
  RecordMakerSchema,
} from "../gen/orrery/v1/designs_pb";
import { at } from "./clock";

type ContractInit = MessageInitShape<typeof DesignSchema>["contracts"];
type LedgerInit = MessageInitShape<typeof DesignLedgerItemSchema>;
type QuestionInit = MessageInitShape<typeof DesignQuestionSchema>;
// ConcernInit is a concern a closure pass raised, with the evidence and the smallest change it gives for it.
type ConcernInit = { id: string; contract: string; text: string; evidence?: string; change?: string };

// The design's id, its conversation's session, and its contracts' ids.
export const designId = "tidepool/tide-alerts";
export const conversationId = "tide-session";
export const feed = "tidepool/change-feed";
export const office = "tidepool/office-alerts";
export const pilots = "tidepool/pilot-push";
export const history = "tidepool/alert-history";
export const portNames = "tidepool/port-names";
export const quietHours = "tidepool/quiet-hours";

// ContractState is how a fixture contract stands: its state, and its epic's phase once it has one.
export interface ContractState {
  state: "proposed" | "accepted" | "set_aside";
  phase?: string;
}

// titles and afters are each contract's title and what it starts after.
const titles: Readonly<Record<string, string>> = {
  [feed]: "A published tide table that changes is recorded as a change, with what changed.",
  [office]: "The harbour office hears within a minute when a published tide table changes.",
  [pilots]: "Pilots on shift get the change on their phones.",
  [history]: "The office can look back at every alert that was sent.",
};
const afters: Readonly<Record<string, string[]>> = { [feed]: [], [office]: [feed], [pilots]: [feed], [history]: [office, pilots] };

type DesignInit = MessageInitShape<typeof DesignSchema>;
type IdeaInit = Partial<Pick<DesignInit, "idea" | "ideaMessages" | "ideaWriter" | "ideaTime">>;

// ideaOf is the idea the Director wrote from the owner's messages, as a design holds it once it is written: what was asked,
// the owner's messages it came from (the newest is the later one), the session that wrote it and when. A design created
// before the idea was recorded holds none, as designOf gives it with no idea.
export const ideaOf: IdeaInit = {
  idea: "Alert the harbour office and the pilots on shift when the publisher changes a tide table (`tables/publish.go`), so no pilot is shown yesterday’s table.",
  ideaMessages: [at("@13:02"), at("@13:06")],
  ideaWriter: conversationId,
  ideaTime: at("@13:07"),
};

// designOf is the design as Designs.List and Designs.Get hold it, with the contracts given in start order, each in the
// state given, and the drafts given apart from them. With none it has no contract yet. With an idea given (ideaOf) it holds
// that idea; with none it holds none.
export function designOf(
  states: Readonly<Record<string, ContractState>> = {},
  drafts: readonly DesignDraft[] = [],
  idea: IdeaInit = {},
): Design {
  const contracts: ContractInit = Object.entries(states).map(([id, stand], index) => ({
    id,
    title: titles[id] ?? id,
    repository: "tidepool",
    state: stand.state,
    position: BigInt(index + 1),
    after: (afters[id] ?? []).filter((before) => before in states),
    epic: stand.state === "accepted" && stand.phase !== undefined ? id : "",
    epicPhase: stand.state === "accepted" ? (stand.phase ?? "") : "",
  }));
  return create(DesignSchema, {
    id: designId,
    title: "Why a pilot saw yesterday’s tide table",
    conversation: conversationId,
    created: at("@13:02"),
    state: "drafting: 0 of 4 accepted",
    contracts,
    drafts: [...drafts],
    ...idea,
  });
}

// draftsOf are two contracts the design's stage is writing and has not yet proposed, as Designs.Get holds them, oldest
// first: port-names, written at 13:33 with a level of care, and quiet-hours, written at 13:40 with none yet.
export function draftsOf(): DesignDraft[] {
  return [
    create(DesignDraftSchema, {
      id: portNames,
      title: "Each port is named on an alert the way the harbour office spells it.",
      repository: "tidepool",
      care: "limited",
      body: "",
      words: "Name the ports the way the office spells them.",
      writer: conversationId,
      created: at("@13:33"),
      updated: at("@13:38"),
    }),
    create(DesignDraftSchema, {
      id: quietHours,
      title: "Alerts held overnight are sent when the office opens, not at once.",
      repository: "tidepool",
      care: "",
      body: "",
      words: "",
      writer: conversationId,
      created: at("@13:40"),
      updated: at("@13:40"),
    }),
  ];
}

// proposedAll is each contract proposed, and acceptedAll each accepted, with the epic phases given in contract order.
export const proposedAll: Readonly<Record<string, ContractState>> = {
  [feed]: { state: "proposed" },
  [office]: { state: "proposed" },
  [pilots]: { state: "proposed" },
  [history]: { state: "proposed" },
};

export function acceptedAll(phases: readonly [string, string, string, string]): Record<string, ContractState> {
  return {
    [feed]: { state: "accepted", phase: phases[0] },
    [office]: { state: "accepted", phase: phases[1] },
    [pilots]: { state: "accepted", phase: phases[2] },
    [history]: { state: "accepted", phase: phases[3] },
  };
}

// maker is who made a record.
const owner = create(RecordMakerSchema, { kind: "owner_serve" });
const ownerSaid = (quote: string) => create(RecordMakerSchema, { kind: "owner_conversation", quote });
const director = (reason: string, delegation = "") => create(RecordMakerSchema, { kind: "conversation", reason, delegation });

// ---------- research ----------

// scout is a returned scout's report, as internal/stage/scout.json gives it.
function scoutReport(init: { status?: string; answer: string; evidence: string[]; notInspected: string; reproduction?: string }): string {
  return JSON.stringify({
    status: init.status ?? "done",
    answer: init.answer,
    evidence: init.evidence,
    not_inspected: init.notInspected,
    ...(init.reproduction === undefined ? {} : { bug_reproduction: init.reproduction }),
  });
}

// The research steps: four scouts back, one not found, one blocked on a reproduction that writes, and one still reading.
export const researchSteps = {
  hash: create(DesignStepSchema, {
    step: "step-hash",
    kind: "research",
    subject: "How is a table published, and what identifies one?",
    status: "done",
    created: at("@13:03"),
    report: scoutReport({
      answer: "`tables/publish.go` writes the table, then one content hash per table.",
      evidence: ["tables/publish.go:41 hash := sha256.Sum256(body)", "tables/publish.go:58 store.Put(port, day, body, hash)"],
      notInspected: "`tools/legacy`, the importer that predates `publish.go`.",
    }),
  }),
  office: create(DesignStepSchema, {
    step: "step-office",
    kind: "research",
    subject: "Where does the harbour office receive data today?",
    status: "done",
    created: at("@13:03"),
    report: scoutReport({
      answer: "One HTTPS endpoint, named in `config/office.toml`. Nothing retries a send to it.",
      evidence: [
        "config/office.toml:12 endpoint = the office's URL",
        "NOT FOUND: a retry or a timeout for that endpoint (checked: `rg -n 'office' ./internal ./cmd`)",
      ],
      notInspected: "The office’s own service: it is not in this repository.",
    }),
  }),
  shift: create(DesignStepSchema, {
    step: "step-shift",
    kind: "research",
    subject: "Which pilots are on shift, and where is that stored?",
    status: "done",
    created: at("@13:04"),
    report: scoutReport({
      answer: "NOT FOUND. No rota is stored in this repository.",
      evidence: ["NOT FOUND: a rota, or anything that says who is on shift (checked: `rg -n 'rota|shift' .`)"],
      notInspected: "The rota service the harbour app calls. It is another repository.",
    }),
  }),
  stale: create(DesignStepSchema, {
    step: "step-stale",
    kind: "research",
    subject: "Reproduce the report: a pilot saw yesterday’s table at 06:10.",
    status: "blocked",
    created: at("@13:05"),
    report: scoutReport({
      status: "blocked",
      answer: "the reproduction writes fixtures, so it was not run",
      evidence: [],
      notInspected: "Everything the reproduction would have shown.",
      reproduction: "go test ./tables -run StaleAfterPublish",
    }),
  }),
  push: create(DesignStepSchema, {
    step: "step-push",
    kind: "research",
    subject: "How do pilots’ phones get pushes today?",
    status: "running",
    created: at("@13:10"),
  }),
  replay: create(DesignStepSchema, {
    step: "step-replay",
    kind: "reproduce",
    subject: "go test ./tables -run StaleAfterPublish",
    status: "done",
    created: at("@13:12"),
    report: "exit 1: FAIL TestStaleAfterPublish\n--- FAIL: TestStaleAfterPublish (0.02s)\n    publish_test.go:88: served the 05:40 table after the 05:52 publish",
  }),
  failed: create(DesignStepSchema, {
    step: "step-volume",
    kind: "research",
    subject: "How many tables change on a normal day?",
    status: "",
    created: at("@13:11"),
  }),
};

// endedSteps are research and reproduce steps as the server holds them once they end: a scout that returned, a
// reproduction that ran, a scout that failed with its reason, and a scout that ended with no return and no reason. Each
// carries when it ended.
export const endedSteps = {
  returned: create(DesignStepSchema, {
    step: "step-ended-hash",
    kind: "research",
    subject: "How is a table published, and what identifies one?",
    status: "done",
    created: at("@13:03"),
    ended: at("@13:06"),
    report: researchSteps.hash.report,
  }),
  replayed: create(DesignStepSchema, {
    step: "step-ended-replay",
    kind: "reproduce",
    subject: "go test ./tables -run StaleAfterPublish",
    status: "done",
    created: at("@13:12"),
    ended: at("@13:13"),
    report: researchSteps.replay.report,
  }),
  failed: create(DesignStepSchema, {
    step: "step-ended-volume",
    kind: "research",
    subject: "How many tables change on a normal day?",
    status: "failed",
    created: at("@13:11"),
    ended: at("@13:12"),
    reason: "the API refused the request",
  }),
  noReturn: create(DesignStepSchema, {
    step: "step-ended-office",
    kind: "research",
    subject: "Where does the harbour office receive data today?",
    status: "",
    created: at("@13:08"),
    ended: at("@13:14"),
  }),
};

// ---------- questions ----------

// The design's questions, open as asked.
const questions: Readonly<Record<string, QuestionInit>> = {
  Q1: {
    id: 1n,
    text: "What would you mind going wrong, and how badly?",
    options: ["As guessed"],
    recommendation: "As guessed",
    asked: at("@13:04"),
  },
  Q2: {
    id: 2n,
    text: "Who should hear about a change?",
    options: ["The harbour office only", "The office and the pilots on shift", "Everyone with the harbour app"],
    recommendation: "The office and the pilots on shift",
    asked: at("@13:04"),
  },
  Q3: {
    id: 3n,
    contract: office,
    text: "Alert on every change, or only on changes to the next two days’ tables?",
    options: ["The next two days only", "Every change"],
    recommendation: "The next two days only",
    asked: at("@13:04"),
  },
  Q4: {
    id: 4n,
    text: "How many contracts?",
    options: ["Let the research decide", "One contract"],
    recommendation: "Let the research decide",
    asked: at("@13:04"),
  },
};

// questionsOf are the questions given, each settled when its answer is given: by the owner in Orrery, accepted when the
// answer is the recommendation, or in the conversation in his words, or by the Director with its reason.
export function questionsOf(
  answers: Readonly<Record<string, { answer?: string; by?: "orrery" | "conversation" | "director"; words?: string; reason?: string; at?: string }>>,
): QuestionInit[] {
  return Object.entries(answers).map(([id, given]) => {
    const asked = questions[id];
    if (given.answer === undefined) {
      return asked;
    }
    const maker =
      given.by === "director" ? director(given.reason ?? "") : given.by === "conversation" ? ownerSaid(given.words ?? given.answer) : owner;
    return {
      ...asked,
      answer: given.answer,
      accepted: given.answer === asked.recommendation && given.by !== "director",
      answered: at(given.at ?? "@13:20"),
      maker,
    };
  });
}

// ---------- the steelman ----------

// The steelman's words, as each pass's return gives them: its report says them in the report's fields and its kept record
// in the typed fields, so the two hold the same words.
const discoveryCase =
  "Every alert starts from one record of one change, so the office and the pilots can never be told different things about the same table.";
const discoveryAlternative =
  "Polling each table once a minute needs no change record at all. It wins if the publisher’s write cannot be followed.";
const discoveryCoverage = "Read tables/, config/office.toml and push/send.go, and the four drafts.";
const blockedOn = "pilot-push has no rows under “What leaves this machine or can’t be undone”.";
const closureCoverage = "Read the four drafts as revised, and the ledger as frozen.";

// discoveryReturn is discovery's return with the verdict given, as the typed record holds it. A blocked pass examined
// nothing, and names what blocked it (internal/stage/steelman.md).
function discoveryReturn(verdict: string): MessageInitShape<typeof DesignSteelmanReturnSchema> {
  const blocked = verdict === "BLOCKED";
  return {
    status: blocked ? "blocked" : "done",
    pass: "discovery",
    verdict,
    strongestCase: discoveryCase,
    strongestAlternative: discoveryAlternative,
    evidenceAndCoverage: blocked ? "" : discoveryCoverage,
    blockedOn: blocked ? blockedOn : "",
  };
}

// discoveryReport is discovery's return as internal/stage/steelman.json names its fields: the report the step keeps.
function discoveryReport(verdict: string): string {
  const blocked = verdict === "BLOCKED";
  return JSON.stringify({
    status: blocked ? "blocked" : "done",
    pass: "discovery",
    verdict,
    strongest_case: discoveryCase,
    strongest_alternative: discoveryAlternative,
    findings: [],
    evidence_and_coverage: blocked ? "" : discoveryCoverage,
    blocked_on: blocked ? blockedOn : "",
  });
}

// closureReturn is closure's return with the verdict, the ledger words and the concerns given, as the typed record holds it.
function closureReturn(
  verdict: string,
  ledger: { id: string; word: string; note: string }[],
  concerns: ConcernInit[],
): MessageInitShape<typeof DesignSteelmanReturnSchema> {
  return {
    status: verdict === "BLOCKED" ? "blocked" : "done",
    pass: "closure",
    verdict,
    evidenceAndCoverage: closureCoverage,
    ledger: ledger.map(({ id, word, note }) => ({ id, word, note })),
    concerns: concerns.map(({ id, contract, text, evidence = "", change = "" }) => ({ id, contract, text, evidence, change })),
  };
}

// closureReport is closure's return as internal/stage/steelman.json names its fields: the report the step keeps.
function closureReport(verdict: string, ledger: { id: string; word: string; note: string }[], concerns: ConcernInit[]): string {
  return JSON.stringify({
    status: verdict === "BLOCKED" ? "blocked" : "done",
    pass: "closure",
    verdict,
    ledger,
    concerns,
    evidence_and_coverage: closureCoverage,
  });
}

// discoveryStep and closureStep are the steelman's steps: running, or returned with a verdict (counted unless blocked). A
// returned step keeps its report and its typed return.
export function discoveryStep(verdict: string | null, step = "step-discovery") {
  const returned = verdict === null || verdict === "" ? undefined : create(DesignSteelmanReturnSchema, discoveryReturn(verdict));
  return create(DesignStepSchema, {
    step,
    kind: "discovery",
    subject: designId,
    status: verdict === null ? "running" : verdict === "BLOCKED" ? "blocked" : verdict === "" ? "" : "done",
    report: verdict === null || verdict === "" ? "" : discoveryReport(verdict),
    steelman: returned,
    verdict: verdict ?? "",
    counted: verdict !== null && verdict !== "" && verdict !== "BLOCKED",
    created: at("@14:08"),
  });
}

export function closureStep(
  verdict: string | null,
  ledger: { id: string; word: string; note: string }[] = [],
  concerns: ConcernInit[] = [],
) {
  const returned = verdict === null ? undefined : create(DesignSteelmanReturnSchema, closureReturn(verdict, ledger, concerns));
  return create(DesignStepSchema, {
    step: "step-closure",
    kind: "closure",
    subject: designId,
    status: verdict === null ? "running" : verdict === "BLOCKED" ? "blocked" : "done",
    report: verdict === null ? "" : closureReport(verdict, ledger, concerns),
    steelman: returned,
    verdict: verdict ?? "",
    counted: verdict !== null && verdict !== "BLOCKED",
    created: at("@14:50"),
  });
}

// endedPass is a steelman pass's step as the server holds it once it ends at the time given: with the status given (its
// own when none is), and, when it ended with no return, its reason. A pass that failed has the status failed.
export function endedPass(step: DesignStep, ended: string, reason = "", status = step.status): DesignStep {
  return create(DesignStepSchema, { ...step, status, ended: at(ended), reason });
}

// findings are discovery's six findings, open; ledgerOf settles them as given.
const findings: readonly LedgerInit[] = [
  {
    id: "S1",
    contract: "R2",
    origin: "discovery",
    impact: "A table republished with the same content gets a new publish time, and the draft compares publish times.",
    evidence: "tables/publish.go:58 writes published_at on every call",
    change: "change-feed R2 compares the content hash, not the publish time.",
  },
  {
    id: "S2",
    contract: "R2",
    origin: "discovery",
    impact: "“One alert per table” holds inside each contract but not across them.",
    evidence: "office-alerts F1 and R2; pilot-push R1",
    change: "office-alerts F1 and R2 say one alert per table and channel.",
  },
  {
    id: "S3",
    contract: "R3",
    origin: "discovery",
    impact: "A wrong port is rated severe in both sending contracts, but only pilot-push tests where the port comes from.",
    evidence: "office-alerts R3 names TestPortFromTable in ./pilotpush",
    change: "office-alerts R3’s test runs on the office’s path.",
  },
  {
    id: "S4",
    contract: "R3",
    origin: "discovery",
    impact: "A change missed while the watcher was down is recorded on start, and nothing says whether it is then sent.",
    evidence: "change-feed R3; office-alerts R1",
    change: "Decision: send it late and marked late, or report it and send nothing.",
  },
  {
    id: "S5",
    contract: "R1",
    origin: "discovery",
    impact: "pilot-push sends to every device a pilot has, so a pilot with a phone and a tablet gets the change twice.",
    evidence: "pilot-push R1; push/send.go:12",
    change: "Decision: send to the device the pilot used last.",
  },
  {
    id: "S6",
    contract: "R1",
    origin: "discovery",
    impact: "The history grows without end: nothing drops an old row.",
    evidence: "alert-history R1",
    change: "An added row that drops history older than a year.",
  },
];

// Settle is how a finding is settled: its disposition, who settled it, why, when (as the time notation, when the fixture
// gives one) and closure's word on it.
export interface Settle {
  disposition: "adopted" | "rejected" | "deferred";
  by: "you" | "director";
  reason?: string;
  boundary?: string;
  quote?: string;
  at?: string;
  closure?: "satisfied" | "not_satisfied";
  note?: string;
}

// directorOnly is what the Director settled by itself when discovery returned: three adopted, one deferred; S4 and S5
// wait on the owner. S1 is disposed at 14:20, when the log says so.
export const directorOnly: Readonly<Record<string, Settle>> = {
  S1: { disposition: "adopted", by: "director", reason: "The evidence is a line of code and the change is one row.", at: "@14:20" },
  S2: { disposition: "adopted", by: "director", reason: "It is what you asked for, said plainly." },
  S3: { disposition: "adopted", by: "director", reason: "A wrong port is the severe row." },
  S6: { disposition: "deferred", by: "director", boundary: "the history holds a year of rows", reason: "It adds a row nobody asked for." },
};

// allSettled is every finding settled: S4 adopted and S5 rejected by the owner, the rest by the Director.
export const allSettled: Readonly<Record<string, Settle>> = {
  ...directorOnly,
  S4: { disposition: "adopted", by: "you", quote: "Send it late." },
  S5: { disposition: "rejected", by: "you", reason: "They asked for both devices.", quote: "Both, they asked for that." },
};

// ledgerOf is discovery's findings with the settlements given, and closure's concerns after them. A settlement given a time
// is disposed then, and its one disposition is its history; one given none is disposed with no time.
export function ledgerOf(settled: Readonly<Record<string, Settle>>, concerns: LedgerInit[] = []): LedgerInit[] {
  return [
    ...findings.map((finding): LedgerInit => {
      const settle = settled[finding.id ?? ""];
      if (settle === undefined) {
        return { ...finding, disposition: "open" };
      }
      const maker = settle.by === "director" ? director(settle.reason ?? "") : ownerSaid(settle.quote ?? "");
      const reason = settle.disposition === "deferred" ? "" : (settle.reason ?? "");
      const boundary = settle.boundary ?? "";
      const disposedAt = settle.at === undefined ? 0n : at(settle.at);
      return {
        ...finding,
        disposition: settle.disposition,
        reason,
        boundary,
        maker,
        closureWord: settle.closure ?? "",
        closureNote: settle.note ?? "",
        disposed: disposedAt,
        dispositions: [create(DesignDispositionSchema, { disposition: settle.disposition, reason, boundary, maker, time: disposedAt })],
      };
    }),
    ...concerns,
  ];
}

// ---------- the log ----------

// line is a log line: its seq, time, maker kind and session, what it records, its ids and its words.
function line(seq: number, time: string, kind: string, what: string, ids: string[], words = "", session = conversationId) {
  return create(DesignLogLineSchema, {
    seq: BigInt(seq),
    time: at(time),
    maker: create(RecordMakerSchema, { kind }),
    session: kind === "owner" ? "" : session,
    what,
    ids,
    words,
  });
}

// logLines are the design's log up to each moment, oldest first.
export const logLines = {
  started: line(1, "@13:03", "conversation", "research started", ["step-hash"], "How is a table published, and what identifies one?"),
  asked: line(2, "@13:04", "conversation", "asked", ["Q1"], "What would you mind going wrong, and how badly?"),
  answered1: line(3, "@13:19", "owner", "answered", ["Q1"], "As guessed"),
  q3Asked: line(4, "@13:21", "owner", "said", ["Q3"], "What does the office do with a change to next month’s table today?", conversationId),
  q3Answered: line(5, "@13:22", "conversation", "said", ["Q3"], "Nothing: today no change reaches the office at all."),
  approach: line(6, "@13:31", "owner", "approach chosen", ["1"], "Yes, the sender."),
  discovery: line(7, "@14:08", "conversation", "steelman started", ["step-discovery"]),
  disposed: line(8, "@14:20", "conversation", "disposed", ["S1"], "The evidence is a line of code and the change is one row."),
  closure: line(9, "@14:50", "conversation", "steelman started", ["step-closure"], "S1 to S4 adopted: change-feed R2 compares the content hash."),
  skipped: line(10, "@14:31", "conversation", "closure skipped", [], "nothing was left open"),
  proposed: line(11, "@15:03", "conversation", "proposed", [office]),
  accepted: line(12, "@15:04", "owner", "accepted", [feed], "Accept change-feed."),
  delegated: line(13, "@13:58", "owner", "delegated", ["G1"], "I’m going to bed. Decide the findings the way I would."),
};

// lifeLines are the log lines of a design's start and its returns, oldest first: the conversation started the design and
// wrote its idea, a scout returned and another ended with its reason, a reproduction returned, the first two contracts were
// ordered (the first with no contract before it), the first contract was ordered again, and the discovery and closure
// passes returned. Their steps are the
// endedSteps, discoveryStep and closureStep of this file.
export const lifeLines = {
  created: line(1, "@13:02", "conversation", "created", []),
  scoutReturned: line(2, "@13:06", "conversation", "research returned", ["step-ended-hash"]),
  idea: line(3, "@13:07", "conversation", "idea written", []),
  scoutEnded: line(4, "@13:12", "conversation", "research ended", ["step-ended-volume"], "the API refused the request"),
  reproduceReturned: line(5, "@13:13", "conversation", "reproduce returned", ["step-ended-replay"]),
  first: line(6, "@13:20", "conversation", "ordered", [feed]),
  second: line(7, "@13:21", "conversation", "ordered", [office, feed]),
  discoveryReturned: line(8, "@14:16", "conversation", "discovery returned", ["step-discovery"]),
  reordered: line(9, "@14:30", "conversation", "ordered", [feed]),
  closureReturned: line(10, "@14:52", "conversation", "closure returned", ["step-closure"]),
};

// unorderedLine is the log line of the edge that office-alerts starts after change-feed, removed after the lifeLines.
export const unorderedLine = line(11, "@14:35", "conversation", "unordered", [office, feed]);

// ---------- approaches ----------

// approaches are the three the Director weighed, the first recommended.
export const approaches = [
  create(DesignApproachSchema, {
    seq: 1n,
    name: "A sender on the change record",
    shape: "The publisher’s write records a change; a sender reads each change once and alerts.",
    cost: "Two small packages. No new service.",
    wins: "An alert follows its change by seconds, and a change missed while down can be replayed.",
    research: ["step-hash", "step-office"],
    recommended: true,
    time: at("@13:28"),
  }),
  create(DesignApproachSchema, {
    seq: 2n,
    name: "Poll each table once a minute",
    shape: "A timer compares every port’s table with the last one seen.",
    cost: "A query per port per minute, forever.",
    loses: "Alerts are up to a minute late before anything else goes wrong.",
    reconsider: "The publisher cannot record a change.",
    research: ["step-hash"],
    time: at("@13:28"),
  }),
  create(DesignApproachSchema, {
    seq: 3n,
    name: "Alert from the publisher itself",
    shape: "Publishing a table posts to the office in the same call.",
    cost: "No new package.",
    loses: "Publishing a table then fails whenever the office’s endpoint is down.",
    reconsider: "Never.",
    research: ["step-office"],
    time: at("@13:28"),
  }),
];

// chosen is the owner's choice of the first approach, in his words.
export const chosen = create(DesignChoiceSchema, { approach: 1n, words: "Yes, the sender.", maker: ownerSaid("Yes, the sender."), time: at("@13:31") });

// ---------- the delegation ----------

// delegation is the owner's delegation, with the decisions the Director made under it.
export const delegation = create(DesignDelegationSchema, {
  seq: 1n,
  kinds: ["disposition", "answer", "accept"],
  message: "I’m going to bed. Decide the findings the way I would: nobody is ever sent to a wrong port.",
  time: at("@13:58"),
  decisions: [
    create(DesignDecisionSchema, { kind: "answer", ref: "Q3", text: "The next two days only", reason: "The office plans two days out.", time: at("@14:22") }),
    create(DesignDecisionSchema, { kind: "disposition", ref: "S4", text: "adopted", reason: "Follows from Q5.", time: at("@14:22") }),
    create(DesignDecisionSchema, { kind: "keep", ref: "A1", text: "Keep the retry.", reason: "A dropped send would lose an alert.", time: at("@14:58") }),
    create(DesignDecisionSchema, { kind: "accept", ref: office, text: "", reason: "Closure was ready and nothing was left.", time: at("@15:08") }),
  ],
});

// ---------- the record ----------

// recordOf is Designs.Get's answer for the design with the contracts given and the parts of its record given.
export function recordOf(
  design: Design,
  init: Omit<MessageInitShape<typeof DesignsGetResponseSchema>, "design" | "$typeName"> = {},
): DesignsGetResponse {
  return create(DesignsGetResponseSchema, { stage: {}, ...init, design });
}

// ---------- the contracts ----------

// contractGet is Contracts.Get's answer for a contract: what it leaves the owner, by kind and ref, and its length.
export function contractGet(id: string, left: [string, string][] = [], lines = 22): ContractsGetResponse {
  return create(ContractsGetResponseSchema, {
    contract: { id, state: "proposed", version: 1n },
    left: left.map(([kind, ref]) => create(ContractLeftSchema, { kind, ref, text: kind })),
    length: create(ContractLengthSchema, { lines: BigInt(lines), warn: 41n, strong: 61n }),
  });
}

// proposedGets are the four proposed contracts' answers: change-feed has nothing left; office-alerts carries Q3, an added
// row and an unread step that cannot be undone, and runs long; pilot-push has its unread step; alert-history an added row.
export function proposedGets(): Map<string, ContractsGetResponse> {
  return new Map([
    [feed, contractGet(feed)],
    [office, contractGet(office, [["question", "Q3"], ["addition", "A1"], ["not_shown", "S2"]], 52)],
    [pilots, contractGet(pilots, [["not_shown", "S2"]], 19)],
    [history, contractGet(history, [["addition", "A1"]], 12)],
  ]);
}

// listedContracts are the four contracts as Contracts.List holds them: each at version 1 (pilot-push at 2), with its level
// of care.
export function listedContracts(): Contract[] {
  return [
    create(ContractSchema, { id: feed, version: 1n, care: "serious", state: "proposed" }),
    create(ContractSchema, { id: office, version: 1n, care: "severe", state: "proposed" }),
    create(ContractSchema, { id: pilots, version: 2n, care: "severe", state: "proposed" }),
    create(ContractSchema, { id: history, version: 1n, care: "limited", state: "proposed" }),
  ];
}
