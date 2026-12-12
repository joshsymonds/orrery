import type { JSX } from "preact";

import type { ChipTone } from "./contracts";
import { IdChip } from "./contractline";
import { EpicMark } from "./epicmark";
import { blockerLine } from "./epicpage";
import { markDetailOf } from "./epicrow";
import type { ContractRequirementTask, ContractRequirementWork } from "./gen/orrery/v1/contracts_pb";
import type { EpicRequirement, EpicsGetResponse } from "./gen/orrery/v1/epics_pb";
import { Icon, type IconName } from "./glyphs";
import { Pips } from "./pips";
import { type RecordTask, recordTasksOf } from "./record";
import { greenProofOf, type Proof, redProofOf } from "./reqtable";
import { blockerOf } from "./status";

// ContractWorkEpic is the contract's epic as the work's door draws it: its name, where it stands in its row's words and
// tone, and what a press on the door does.
export interface ContractWorkEpic {
  name: string;
  words: string;
  tone: ChipTone;
  onOpen?: () => void;
}

// ContractWorkProps are the work of an accepted contract, each requirement in the order serve gives it; the epic whose
// door opens above them, or null when the contract has none; the epic's detail, which gives each requirement's state and
// runs and each task's cells and doing, when it is held; and now, in unix seconds, which a held requirement's wait reads.
export interface ContractWorkProps {
  work: ContractRequirementWork[];
  epic: ContractWorkEpic | null;
  detail?: EpicsGetResponse;
  now?: number;
}

// Reached is where the work on a requirement stands: the five states an epic's rim is toned by (DECISIONS C6), so a
// segment of the rim and a row of the work are the same fact.
export type Reached = "proven" | "flight" | "held" | "failed" | "";

// reachedLooks is each state's word, tone and icon, as round 8 draws them (contract.js RSTATE).
const reachedLooks: Readonly<Record<Reached, { word: string; tone: string; icon: IconName | "" }>> = {
  proven: { word: "proven", tone: "ok", icon: "check" },
  flight: { word: "being worked", tone: "live", icon: "" },
  held: { word: "held on you", tone: "attention", icon: "question" },
  failed: { word: "failed", tone: "bad", icon: "cross" },
  "": { word: "not reached", tone: "", icon: "" },
};

// reachedOf is where a requirement stands: from the epic's detail when it holds the requirement, and else from the state
// serve gives its work.
function reachedOf(work: ContractRequirementWork, requirement: EpicRequirement | undefined): Reached {
  switch (requirement?.state ?? work.state) {
    case "proven":
      return "proven";
    case "in_flight":
    case "being worked":
      return "flight";
    case "held":
      return "held";
    case "failed":
      return "failed";
    default:
      return "";
  }
}

// numberWords names the small counts the work's sentence says in words.
const numberWords = ["no", "one", "two", "three", "four", "five", "six", "seven", "eight", "nine"];

// counted is a count in words: "one", "two", or its figure past nine.
function counted(count: number): string {
  return numberWords[count] ?? String(count);
}

// workSentence says in one sentence how the requirements stand: how many are proven, being worked on, held on the owner,
// failed and not started, in that order, the states with none left out. "One requirement is proven, two are being
// worked on, and one has not started."
export function workSentence(states: readonly Reached[]): string {
  const parts: [number, string, string][] = [
    [states.filter((state) => state === "proven").length, "is proven", "are proven"],
    [states.filter((state) => state === "flight").length, "is being worked on", "are being worked on"],
    [states.filter((state) => state === "held").length, "waits on you", "wait on you"],
    [states.filter((state) => state === "failed").length, "failed", "failed"],
    [states.filter((state) => state === "").length, "has not started", "have not started"],
  ];
  const said = parts
    .filter(([count]) => count > 0)
    .map(([count, one, many], index) => {
      const subject = index === 0 ? `${counted(count)} ${count === 1 ? "requirement" : "requirements"}` : counted(count);
      return `${subject} ${count === 1 ? one : many}`;
    });
  if (said.length === 0) {
    return "No requirement yet.";
  }
  said[0] = said[0].charAt(0).toUpperCase() + said[0].slice(1);
  return `${said.length === 1 ? said[0] : `${said.slice(0, -1).join(", ")}, and ${said.at(-1)}`}.`;
}

// ProofCell draws one proof cell: its icon in its tone, then its words.
function ProofCell({ proof }: { proof: Proof }): JSX.Element {
  return (
    <span class={`cell ${proof.tone}`}>
      {proof.tone === "ok" && <Icon name="check" />}
      {proof.tone === "bad" && <Icon name="cross" />}
      {proof.word}
    </span>
  );
}

// greenOfWork is a requirement's green cell from its work alone, when the epic's detail is not held: passes once a green
// run proves it, and not yet otherwise.
function greenOfWork(work: ContractRequirementWork): Proof {
  return work.proof?.passed === true ? { tone: "ok", glyph: "✓", word: "passes" } : { tone: "none", glyph: "", word: "not yet" };
}

// TaskLine draws one task working a requirement: its cells as pips and its doing, from the epic's detail, then its title.
// With no detail, it draws its title and its place.
function TaskLine({ task, record }: { task: ContractRequirementTask; record: RecordTask | undefined }): JSX.Element {
  return (
    <span class="wtask" data-task={task.id}>
      {record !== undefined && <Pips cells={record.cells} />}
      <span>{task.title}</span>
      <span class="ink-3">{record === undefined ? task.place : record.words}</span>
    </span>
  );
}

// ContractWork draws an accepted contract's work by requirement (round 8, contract-work): the head, "The work" with how
// many requirements are proven; the epic's door, its rim drawn large, its name and where it stands, a sentence of how its
// requirements stand, and "open the epic"; then a row a requirement in the order serve gives, with its id, its text and
// what it waits on when it is held on the owner, its state with its icon and tone, each task working it with its pips and
// what it is doing, and its red and green proof. A press on the door or a row opens the epic.
export function ContractWork({ work, epic, detail, now = 0 }: ContractWorkProps): JSX.Element {
  const requirementOf = (id: string) => detail?.requirements.find((requirement) => requirement.id === id);
  const tasks = detail === undefined ? [] : recordTasksOf(detail);
  const states = work.map((requirement) => reachedOf(requirement, requirementOf(requirement.id)));
  const proven = states.filter((state) => state === "proven").length;
  const held = detail === undefined ? undefined : blockerLine(blockerOf(detail), now);
  const open = epic?.onOpen;
  return (
    <section class="contract-work" aria-label="the work">
      <div class="sec" data-hue="live">
        <Icon name="pools" />
        <span class="name">The work</span>
        <span class="n">{`${proven} of ${work.length} requirements proven`}</span>
      </div>
      {epic !== null && (
        <button type="button" class="workhead" disabled={open === undefined} onClick={() => open?.()}>
          <EpicMark detail={markDetailOf(detail)} size={24} />
          <span class="wt">
            <b>{epic.name}</b>
            <span class="pill" data-tone={epic.tone === "" ? undefined : epic.tone}>
              {epic.words}
            </span>
          </span>
          <span class="ws">{workSentence(states)}</span>
          {open !== undefined && (
            <span class="end">
              open the Change
              <Icon name="chevronRight" />
            </span>
          )}
        </button>
      )}
      <div class="tbl work">
        <div class="tr head">
          <span />
          <span>must be true</span>
          <span>the work</span>
          <span>tasks</span>
          <span>red</span>
          <span>green</span>
        </div>
        {work.map((requirement, index) => {
          const state = states[index];
          const look = reachedLooks[state];
          const runs = requirementOf(requirement.id);
          const note = state === "held" ? held : undefined;
          return (
            <div
              key={requirement.id}
              class={state === "held" ? "tr workrow attention" : "tr workrow"}
              data-requirement={requirement.id}
              data-state={state === "" ? "not_reached" : state}
            >
              <span>
                <IdChip id={requirement.id} />
              </span>
              <span class="strong wide">
                {requirement.text}
                {note !== undefined && note !== "" && <span class="proves is-attention">{note}</span>}
              </span>
              <span>
                <span class={look.tone === "" ? "chip" : `chip ${look.tone}`}>
                  {look.icon !== "" && <Icon name={look.icon} />}
                  {look.word}
                </span>
              </span>
              <span class="wide tasks">
                {requirement.tasks.length === 0 ? (
                  <span class="ink-4">no task yet</span>
                ) : (
                  requirement.tasks.map((task) => (
                    <TaskLine key={task.id} task={task} record={tasks.find((candidate) => candidate.task === task.id)} />
                  ))
                )}
              </span>
              <ProofCell proof={runs === undefined ? { tone: "none", glyph: "", word: "no test yet" } : redProofOf(runs)} />
              <ProofCell proof={runs === undefined ? greenOfWork(requirement) : greenProofOf(runs)} />
            </div>
          );
        })}
      </div>
    </section>
  );
}
