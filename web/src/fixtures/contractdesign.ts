// The contract stage's world as round 8 draws it: the design tide-alerts in tidepool, its four contracts change-feed,
// office-alerts, pilot-push and alert-history, the design's stage (its steelman's two passes, the question Q3 that
// office-alerts carries, the owner's delegation), and the Contracts.Get of office-alerts in each state its page shows.
// Each contract numbers its own rows. Nothing here is real data.

import { create, type MessageInitShape } from "@bufbuild/protobuf";

import {
  type ContractLeft,
  ContractLeftSchema,
  type ContractLength,
  ContractLengthSchema,
  ContractRefusalSchema,
  ContractRequirementTaskSchema,
  type ContractRequirementWork,
  ContractRequirementWorkSchema,
  ContractRowWriteSchema,
  ContractSchema,
  ContractShownSchema,
  type ContractStateChange,
  ContractStateChangeSchema,
  type ContractsGetResponse,
  ContractsGetResponseSchema,
  ContractVersionSchema,
  ContractWorkingSchema,
} from "../gen/orrery/v1/contracts_pb";
import {
  type Design,
  type DesignContract,
  DesignContractSchema,
  DesignDelegationSchema,
  DesignQuestionSchema,
  DesignSchema,
  DesignStepSchema,
  type RecordMaker,
  RecordMakerSchema,
} from "../gen/orrery/v1/designs_pb";
import {
  EpicAdditionSchema,
  EpicBuildTaskSchema,
  EpicQuestionSchema,
  EpicSchema,
  type EpicsGetResponse,
  EpicsGetResponseSchema,
  EpicAlternativeSchema,
  type EpicContract,
  EpicContractSchema,
  EpicFailureSchema,
  EpicPremiseSchema,
  EpicReleaseStepSchema,
  type EpicRequirement,
  EpicRequirementSchema,
  EvidenceRunSchema,
} from "../gen/orrery/v1/epics_pb";
import { at } from "./clock";

// The design's id and its contracts' ids.
export const tideDesignId = "tidepool-4f1c2aa/tide-alerts";
export const feedId = "tidepool-4f1c2aa/change-feed";
export const officeId = "tidepool-4f1c2aa/office-alerts";
export const pilotsId = "tidepool-4f1c2aa/pilot-push";
export const historyId = "tidepool-4f1c2aa/alert-history";

// The conversation that works the design and writes its contracts, and the steelman's two passes.
export const tideWriter = "sess-tide-alerts";
export const discoveryStep = "step-discovery-1";
export const closureStep = "step-closure-1";

// The keys of the design's contracts, in start order.
export type TideKey = "feed" | "office" | "pilots" | "history";

// DesignContractInit is what a scenario sets on one contract of the design.
type DesignContractInit = Partial<Omit<DesignContract, "$typeName">>;

// tideBase holds each contract's id, title, position and what it starts after.
const tideBase: Record<TideKey, MessageInitShape<typeof DesignContractSchema>> = {
  feed: {
    id: feedId,
    title: "A published tide table that changes is recorded as a change, with what changed.",
    repository: "/home/owner/code/tidepool",
    state: "proposed",
    position: 1n,
    after: [],
  },
  office: {
    id: officeId,
    title: "The harbour office hears within a minute when a published tide table changes.",
    repository: "/home/owner/code/tidepool",
    state: "proposed",
    position: 2n,
    after: [feedId],
  },
  pilots: {
    id: pilotsId,
    title: "Pilots on shift get the change on their phones.",
    repository: "/home/owner/code/tidepool",
    state: "proposed",
    position: 3n,
    after: [feedId],
  },
  history: {
    id: historyId,
    title: "The office can look back at every alert that was sent.",
    repository: "/home/owner/code/tidepool",
    state: "proposed",
    position: 4n,
    after: [officeId, pilotsId],
  },
};

// tideDesign is the design with its four contracts, each as the scenario sets it over its proposed base.
export function tideDesign(over: Partial<Record<TideKey, DesignContractInit>> = {}): Design {
  const keys: TideKey[] = ["feed", "office", "pilots", "history"];
  return create(DesignSchema, {
    id: tideDesignId,
    title: "Why a pilot saw yesterday’s tide table",
    conversation: tideWriter,
    created: at("@13:02"),
    ofOne: false,
    state: "drafting: 0 of 4 accepted",
    contracts: keys.map((key) => Object.assign(create(DesignContractSchema, tideBase[key]), over[key])),
  });
}

// accepted is a contract accepted with its epic in the phase given.
export function acceptedIn(phase: string, epic: string): DesignContractInit {
  return { state: "accepted", epic, epicPhase: phase };
}

// The design's steps: its two steelman passes.
export const tideSteps = [
  create(DesignStepSchema, { step: discoveryStep, kind: "discovery", subject: "the four drafts", status: "done", created: at("@14:16") }),
  create(DesignStepSchema, { step: closureStep, kind: "closure", subject: "the revised drafts and the ledger", status: "done", created: at("@14:58") }),
];

// q3 is the question office-alerts carries: open, or answered by the owner in the design with his words.
export function q3(answered = false) {
  return create(DesignQuestionSchema, {
    id: 3n,
    contract: officeId,
    text: "Alert on every change, or only on changes to the next two days’ tables?",
    options: ["The next two days only", "Every change"],
    recommendation: "The next two days only",
    asked: at("@13:04"),
    ...(answered
      ? {
          answer: "Two days then.",
          accepted: false,
          maker: create(RecordMakerSchema, { kind: "owner_serve" }),
          answered: at("@15:06"),
        }
      : {}),
  });
}

// delegation is the owner's delegation of the design's decisions, at 13:58.
export const delegation = create(DesignDelegationSchema, {
  seq: 1n,
  kinds: ["question", "finding", "addition", "accept"],
  message:
    "I’m going to bed. Decide the steelman’s findings the way I would. Accept the contracts and start the epics. Hold anything you are not sure of for the morning.",
  session: tideWriter,
  time: at("@13:58"),
});

// officeRequirements are office-alerts' four requirements; v2's R1 says the next two days.
export function officeRequirements(second = false): EpicRequirement[] {
  return [
    create(EpicRequirementSchema, {
      id: "R1",
      text: second
        ? "A changed table for the next two days alerts the office within a minute."
        : "A changed table alerts the office within a minute.",
      evidence: "go test ./alerts -run AlertWithinMinute",
      conclusion: "The send follows the change record, not a timer.",
      kind: "check",
    }),
    create(EpicRequirementSchema, {
      id: "R2",
      text: "One table makes one alert.",
      evidence: "go test ./alerts -run OneAlertPerTable",
      conclusion: "A repeat of the same change sends nothing.",
      kind: "check",
    }),
    create(EpicRequirementSchema, {
      id: "R3",
      text: "The alert names the table’s own port.",
      evidence: "go test ./alerts -run PortFromTable",
      conclusion: "The port in the alert is the one in the table.",
      kind: "check",
    }),
    create(EpicRequirementSchema, {
      id: "R4",
      text: "A failed send is retried three times.",
      evidence: "go test ./alerts -run RetryThrice",
      conclusion: "One dropped send does not lose the alert.",
      kind: "check",
    }),
  ];
}

// qualityBar is the Quality Bar line every contract's checks carry, cut to its first sentence here.
export const qualityBarLine = "Quality Bar: Failing, low-quality, or bad code is unacceptable.";

// officeBody is office-alerts' body: three ways it could go wrong at severe care, one added row, two release steps the
// second of which cannot be undone, and its checks.
export function officeBody(over: Partial<Omit<EpicContract, "$typeName">> = {}): EpicContract {
  const body = create(EpicContractSchema, {
    title: "The harbour office hears within a minute when a published tide table changes.",
    intent: "The harbour office is told when a tide table changes after it was published, so nobody there plans a berth from a stale table.",
    failures: [
      create(EpicFailureSchema, { id: "F1", text: "The office received the same alert many times.", rating: "serious", response: "reduce: one alert per table; repeats are dropped." }),
      create(EpicFailureSchema, { id: "F2", text: "An alert named the wrong port, and a pilot was sent to it.", rating: "severe", response: "prevent: the port is read from the table, never from the request." }),
      create(EpicFailureSchema, { id: "F3", text: "An alert went out for a table the office had already withdrawn.", rating: "limited", response: "accept: the office ignores it; a withdrawn table is rare." }),
    ],
    care: "severe",
    additions: [
      create(EpicAdditionSchema, {
        location: "R4",
        what: "Retry a failed send three times.",
        why: "The office’s endpoint dropped 2 of the last 100 test sends.",
        cost: "One file. No new service.",
      }),
    ],
    premises: [
      create(EpicPremiseSchema, { id: "P1", text: "The office’s endpoint answers within five seconds. Measured over 100 test sends.", ifWrong: "Sends queue, and R1’s minute is at risk." }),
    ],
    exclusions: ["No SMS or email. The office asked for its endpoint only.", "No change to the office’s own service."],
    approach: "A sender reads each change record once and posts one alert per changed table to the office’s endpoint.",
    alternatives: [
      create(EpicAlternativeSchema, { alternative: "Poll each table once a minute.", whyNot: "Alerts up to a minute late, and a query per port per minute.", reconsider: "The publisher cannot record a change." }),
      create(EpicAlternativeSchema, { alternative: "Alert from the publisher itself.", whyNot: "Ties publishing a table to the office’s endpoint being up.", reconsider: "Never." }),
    ],
    releaseSteps: [
      create(EpicReleaseStepSchema, { step: "Merge the epic’s candidate into main, so the sender ships.", target: "origin/main", undo: "revert the merge" }),
      create(EpicReleaseStepSchema, { step: "Turn alerts on for the harbour office, so they start receiving them.", target: "the office’s endpoint", undo: "none" }),
    ],
    releaseThen: "One real change to a table alerts the office once, within a minute.",
    checks: `go test ./alerts/...; then the full gate, just check.\n${qualityBarLine}`,
  });
  return Object.assign(body, over);
}

const firstWords = "First proposed, after the steelman’s closure: three ways it could go wrong, one row you did not ask for, four requirements.";
const secondWords = "Q3 settled by you: the next two days only. R1 now says so.";

// officeVersion is one stored version of office-alerts: v1 proposed at 15:03 after closure read it, or v2 at 15:07, which
// no pass read.
export function officeVersion(version: 1 | 2) {
  const second = version === 2;
  return create(ContractVersionSchema, {
    version: BigInt(version),
    contract: officeBody(),
    requirements: officeRequirements(second),
    decisions: [],
    words: second ? secondWords : firstWords,
    writer: tideWriter,
    time: at(second ? "@15:07" : "@15:03"),
    changedRows: second ? ["R1"] : [],
    changedSections: second ? ["requirements"] : [],
    readBy: second ? [] : [discoveryStep, closureStep],
  });
}

// proposedBy is the state change that proposed a version.
function proposedBy(version: bigint, time: string): ContractStateChange {
  return create(ContractStateChangeSchema, {
    state: "proposed",
    version,
    by: "session",
    session: tideWriter,
    time: at(time),
    maker: create(RecordMakerSchema, { kind: "conversation", session: tideWriter }),
  });
}

// The owner's ways of making a change: in the app, in the conversation with his words, and the Director under his
// delegation.
export const inTheApp = (): RecordMaker => create(RecordMakerSchema, { kind: "owner_serve" });
export const inTheConversation = (quote: string): RecordMaker => create(RecordMakerSchema, { kind: "owner_conversation", quote, session: tideWriter });
export const forYou = (): RecordMaker =>
  create(RecordMakerSchema, {
    kind: "conversation",
    reason: "Closure was ready; its one decision and its added row are settled.",
    delegation: "Accept the contracts and start the epics.",
    session: tideWriter,
  });

// leftItem is one thing left, as Contracts.Get names it.
export function leftItem(kind: string, ref: string): ContractLeft {
  return create(ContractLeftSchema, { kind, ref, text: kind });
}

// officeLeft is what office-alerts v1 leaves: Q3, the added row A1, and its two release steps unshown at severe care.
export const officeLeft = (): ContractLeft[] => [leftItem("question", "Q3"), leftItem("addition", "A1"), leftItem("not_shown", "S1"), leftItem("not_shown", "S2")];

// officeLength is office-alerts' length: 31 lines, warned from 41 and strongly from 61.
export const officeLength = (lines = 31n): ContractLength => create(ContractLengthSchema, { lines, warn: 41n, strong: 61n });

// OfficeGet is what a scenario sets on office-alerts' Get over its proposed v1.
export interface OfficeGet {
  state?: string;
  versions?: (1 | 2)[];
  states?: ContractStateChange[];
  left?: ContractLeft[];
  rows?: MessageInitShape<typeof ContractRowWriteSchema>[];
  shown?: { version: bigint; row: string; time: string }[];
  working?: MessageInitShape<typeof ContractWorkingSchema>;
  refusals?: MessageInitShape<typeof ContractRefusalSchema>[];
  work?: ContractRequirementWork[];
  length?: ContractLength | null;
}

// officeGet is the Contracts.Get of office-alerts: proposed at v1 with Q3, A1 and the unshown steps left, unless the
// scenario says otherwise.
export function officeGet(over: OfficeGet = {}): ContractsGetResponse {
  const versions = (over.versions ?? [1]).map(officeVersion);
  const newest = versions.at(-1);
  const state = over.state ?? "proposed";
  return create(ContractsGetResponseSchema, {
    contract: create(ContractSchema, {
      id: officeId,
      repository: "/home/owner/code/tidepool",
      title: "The harbour office hears within a minute when a published tide table changes.",
      care: "severe",
      state,
      version: newest?.version ?? 0n,
      openDecisions: 0n,
      conversation: tideWriter,
      created: at("@15:03"),
      changed: newest?.time ?? at("@15:03"),
    }),
    versions,
    states: over.states ?? versions.map((version) => proposedBy(version.version, version.version === 2n ? "@15:07" : "@15:03")),
    left: over.left ?? (state === "proposed" ? officeLeft() : []),
    rows: (over.rows ?? []).map((row) => create(ContractRowWriteSchema, row)),
    shown: (over.shown ?? []).map((mark) => create(ContractShownSchema, { version: mark.version, row: mark.row, time: at(mark.time) })),
    working: over.working === undefined ? undefined : create(ContractWorkingSchema, over.working),
    refusals: (over.refusals ?? []).map((refusal) => create(ContractRefusalSchema, refusal)),
    work: over.work ?? [],
    length: over.length === null ? undefined : (over.length ?? officeLength()),
  });
}

// accepting is the state change of the owner's acceptance of version at time, made by maker with words.
export function accepting(version: bigint, time: string, maker: RecordMaker, words = ""): ContractStateChange {
  return create(ContractStateChangeSchema, {
    state: "accepted",
    version,
    by: maker.kind === "conversation" ? "session" : "owner",
    session: maker.kind === "conversation" ? tideWriter : "",
    words,
    time: at(time),
    maker,
  });
}

// settingAside is the state change of the owner's set-aside of version at time, with his words.
export function settingAside(version: bigint, time: string, words: string): ContractStateChange {
  return create(ContractStateChangeSchema, { state: "set_aside", version, by: "owner", words, time: at(time), maker: inTheApp() });
}

// reopening is the state change of the owner's reopen of version at time.
export function reopening(version: bigint, time: string): ContractStateChange {
  return create(ContractStateChangeSchema, { state: "proposed", version, by: "owner", time: at(time), maker: inTheApp() });
}

// officeWork is the work on office-alerts by requirement, sixteen minutes into its epic: R1 proven, R2 and R3 being
// worked, R4 not started.
export function officeWork(): ContractRequirementWork[] {
  const task = (id: string, title: string, status: string, place: string) =>
    create(ContractRequirementTaskSchema, { id, title, status, place });
  return [
    create(ContractRequirementWorkSchema, {
      id: "R1",
      text: "A changed table for the next two days alerts the office within a minute.",
      state: "proven",
      tasks: [task("T1", "sender", "done", "integrated")],
      proof: create(EvidenceRunSchema, { id: "run-r1-green", phase: "green", passed: true, state: "ended" }),
    }),
    create(ContractRequirementWorkSchema, { id: "R2", text: "One table makes one alert.", state: "being worked", tasks: [task("T2", "dedupe", "open", "implement")] }),
    create(ContractRequirementWorkSchema, { id: "R3", text: "The alert names the table’s own port.", state: "being worked", tasks: [task("T3", "port-from-table", "open", "red")] }),
    create(ContractRequirementWorkSchema, { id: "R4", text: "A failed send is retried three times.", state: "not started", tasks: [task("T4", "retry", "open", "planned")] }),
  ];
}

// run is one evidence run of a requirement: its phase, whether it has ended, and whether it passed.
function run(id: string, phase: string, ended: boolean, passed: boolean) {
  return create(EvidenceRunSchema, { id, phase, state: ended ? "ended" : "running", passed, created: at("@16:00") });
}

// officeEpic is the detail of office-alerts' epic, sixteen minutes in: R1 proven by its red and green runs, R2 green running
// and R3 red running, both in flight, and R4 not reached; four build tasks, sender integrated, dedupe implementing,
// port-from-table at red and retry planned. held puts R2 on the owner, with a question the epic asks.
export function officeEpic(held = false): EpicsGetResponse {
  const requirement = (id: string, state: string, runs: ReturnType<typeof run>[]) => {
    const base = officeRequirements(true).find((candidate) => candidate.id === id);
    return create(EpicRequirementSchema, { id, text: base?.text ?? "", evidence: base?.evidence ?? "", kind: "check", state, runs });
  };
  const task = (id: string, title: string, place: string, tone: string, requirements: string[]) =>
    create(EpicBuildTaskSchema, { id, title, status: place === "integrated" ? "done" : "open", place, tone, requirements });
  return create(EpicsGetResponseSchema, {
    epic: create(EpicSchema, { id: officeId, slug: "office-alerts", outcome: "built", live: true }),
    requirements: [
      requirement("R1", "proven", [run("r1-red", "red", true, true), run("r1-green", "green", true, true)]),
      requirement("R2", held ? "held" : "in_flight", [run("r2-red", "red", true, true), run("r2-green", "green", false, false)]),
      requirement("R3", "in_flight", [run("r3-red", "red", false, false)]),
      requirement("R4", "not_reached", []),
    ],
    buildTasks: [
      task("T1", "sender", "integrated", "ok", ["R1"]),
      task("T2", "dedupe", "implement", held ? "mine" : "run", ["R2"]),
      task("T3", "port-from-table", "red", "run", ["R3"]),
      task("T4", "retry", "planned", "plan", ["R4"]),
    ],
    questions: held
      ? [create(EpicQuestionSchema, { id: "q1", text: "Drop repeats per table, or per table and channel?", asked: at("@16:05") })]
      : [],
    centre: held ? "asks" : "running",
  });
}
