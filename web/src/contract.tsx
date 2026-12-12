import { Fragment, type ComponentChildren, type JSX, type Ref } from "preact";
import { useState } from "preact/hooks";

import { ByMark } from "./bymark";
import { type ByMark as Mark, type RowAbout, rowName } from "./contracts";
import { DecisionLine, IdChip, RatingChip } from "./contractline";
import type { ContractDecision, ContractFailureRated } from "./gen/orrery/v1/contracts_pb";
import type { DesignDelegation, DesignLogLine, DesignQuestion, DesignStep } from "./gen/orrery/v1/designs_pb";
import type { EpicContract, EpicRequirement } from "./gen/orrery/v1/epics_pb";
import { Icon, type IconName } from "./glyphs";
import { type QuestionAnswer, QuestionThread } from "./questionthread";
import { clock } from "./reader";

// Pending is what the Director is doing to a row while it writes the next version: revising it, writing it, or removing it.
export type Pending = "changing" | "adding" | "removing";

// DocMarks are the marks the drawn body wears: the rows that open decisions concern; whether the irreversible section is
// still unread, or was read; the rows the version changed and its number; the rows the Director is revising, writing or
// removing; and the checks' refusals, by the row or field each concerns.
export interface DocMarks {
  concerned: ReadonlySet<string>;
  unread: boolean;
  read: boolean;
  changedRows: ReadonlySet<string>;
  version: number;
  pending: ReadonlyMap<string, Pending>;
  refused: ReadonlyMap<string, string>;
}

// ContractDesign is the design a contract belongs to, as its record holds it: the questions of the design that concern
// the contract, the log its questions' threads hold, the design's steps and delegations, which the record words its
// versions and by-marks from, and the answer a question takes, the design page's own.
export interface ContractDesign {
  questions: DesignQuestion[];
  log: DesignLogLine[];
  steps: DesignStep[];
  delegations: DesignDelegation[];
  onAnswer: (question: bigint, answer: QuestionAnswer) => Promise<void>;
}

// AdditionDecision is what the record holds of one addition of the version drawn: kept, or struck with the rows the
// version removes with it, which the Director removes as the next version; each with who did it, when and in what words.
export type AdditionDecision = { kind: "kept"; by: Mark } | { kind: "struck"; by: Mark; removed: string[] };

// AdditionKeeping is how the page keeps and strikes the additions: whether a call is sending, the refusal an addition's
// row draws, and the calls for an addition's position, counted from 0. Absent, no addition offers Keep or Strike.
export interface AdditionKeeping {
  sending: boolean;
  refusal?: { index: number; text: string };
  onKeep: (index: number) => void;
  onStrike: (index: number) => void;
}

// DecisionAnswering is how the page answers the contract's open decisions: whether a call is sending, the refusal the last
// call drew and the decision it concerns, and the call that answers a decision with the owner's words, or with accept,
// which takes the recommendation. Absent, an open decision draws its question and options to read only.
export interface DecisionAnswering {
  sending: boolean;
  refusal?: { decision: string; text: string };
  onAnswer: (decision: string, answer: QuestionAnswer) => void;
}

interface ContractBodyProps {
  // contractId names the contract's rows across its design, as the dock's About does. Absent, no row offers Talk.
  contractId?: string;
  contract: EpicContract;
  requirements: EpicRequirement[];
  // decisions is the contract's decisions. Absent, the document is an Epics.Get contract's, and its Decisions section
  // reads None.
  decisions?: ContractDecision[];
  // additionDecisions is what the record holds of each addition, by position: its decision, or undefined while it is
  // open. Absent, every addition is open.
  additionDecisions?: readonly (AdditionDecision | undefined)[];
  // asked is when each addition was first asked about in the conversation: the time of the first version that held it.
  asked?: readonly string[];
  // keeping, when given, offers Keep and Strike on each addition that is not decided.
  keeping?: AdditionKeeping;
  // answering, when given, answers each open decision on the page: its options, its recommendation's accept and a words
  // box. Absent, an open decision draws its question and options to read only.
  answering?: DecisionAnswering;
  // design is the design the contract belongs to, whose questions about the contract are drawn as threads with its
  // decisions. Absent, the contract carries no question.
  design?: ContractDesign;
  // line is the decision line the record draws. Absent, the line is drawn from the contract alone: its title, its care,
  // and when it was accepted.
  line?: ComponentChildren;
  marks?: DocMarks;
  // attending is whether the body is the one the viewer is deciding: the newest version of a proposed contract. Absent,
  // it is. Only while it is attending do its open decisions count and draw attention, its additions offer their
  // controls, and its irreversible section ask to be read.
  attending?: boolean;
  // frozen is whether the contract is accepted or set aside, so an addition no one decided reads "not decided".
  frozen?: boolean;
  // drafting is whether no version of the contract is stored yet, so the body is the Director's first draft: a section
  // with nothing written in it yet is not drawn.
  drafting?: boolean;
  // aboutId is the name of the row the dock's About names. That row's control is drawn lit.
  aboutId?: string;
  // onAbout, when given, gives each row a control that talks about it.
  onAbout?: (about: RowAbout) => void;
  irreversibleRef?: Ref<HTMLElement>;
  // work is the work of an accepted contract, drawn under the decision line and before the sections (round 8,
  // contract-work). Absent, nothing is drawn there.
  work?: ComponentChildren;
  // rated is the failure rows the owner or the Director rated, oldest first, each with who rated it. Under a failure
  // with a rating, the newest of its ratings is drawn. Absent, no failure says who rated it.
  rated?: readonly ContractFailureRated[];
}

const noMarks: DocMarks = {
  concerned: new Set(),
  unread: false,
  read: false,
  changedRows: new Set(),
  version: 0,
  pending: new Map(),
  refused: new Map(),
};

// The sections' names, in the document's order.
const intentName = "What you asked for";
const failuresName = "What could go wrong, and how much we care";
const additionsName = "Things you did not ask for";
const requirementsName = "What will be true when done";
const premisesName = "What I’m assuming";
const exclusionsName = "What we won’t do";
const approachName = "How, and why not the other ways";
const releaseName = "What leaves this machine or can’t be undone";
const decisionsName = "Decisions I need from you";
const checksName = "Checks the machines run";

// looks is each section's icon and hue, as round 8 heads them (contract.js LOOK): a hue is a series' number or a role.
const looks: Readonly<Record<string, [IconName, string]>> = {
  [intentName]: ["person", "ref"],
  [failuresName]: ["warn", "3"],
  [additionsName]: ["plus", "2"],
  [requirementsName]: ["check", "4"],
  [premisesName]: ["question", "1"],
  [exclusionsName]: ["cross", "halt"],
  [approachName]: ["gear", "5"],
  [releaseName]: ["open", "engine"],
  [decisionsName]: ["question", "ref"],
  [checksName]: ["shell", "ok"],
};

// sectionOfField is the section a refused write's field belongs to, by the body field the checks name.
const sectionOfField: Readonly<Record<string, string>> = {
  intent: intentName,
  failures: failuresName,
  care: failuresName,
  additions: additionsName,
  requirements: requirementsName,
  premises: premisesName,
  exclusions: exclusionsName,
  approach: approachName,
  alternatives: approachName,
  release_steps: releaseName,
  release_then: releaseName,
  decisions: decisionsName,
  checks: checksName,
};

// qualityBar is the fixed line every contract's checks carry for the Quality Bar, in round 8's words.
const qualityBar =
  "Fixed for every Change: failing, low-quality or bad code is unacceptable; missing a platonic ideal is not a defect.";

// qualityBarPrefix opens the Quality Bar line a contract's checks carry verbatim, which the fixed line stands for.
const qualityBarPrefix = "Quality Bar:";

// checksLines are a contract's checks without the Quality Bar line, as the machines wrote them.
function checksLines(checks: string): string {
  return checks
    .split("\n")
    .filter((line) => !line.startsWith(qualityBarPrefix))
    .join("\n")
    .trim();
}

// ContractBody draws a contract as the contract document: its decision line, then its work when given, then its ten
// sections in order, each under its icon and name with its count, its column names, rating chips, id chips by kind,
// attention, being-written and refused rails, and changed chips on the rows a version changed. Every text is a child of
// its element, so no markup in a field becomes an element.
export function ContractBody(props: ContractBodyProps): JSX.Element {
  const {
    contractId,
    contract,
    requirements,
    decisions = [],
    additionDecisions = [],
    asked = [],
    keeping,
    answering,
    onAbout,
    aboutId,
    irreversibleRef,
    design,
    frozen = false,
    drafting = false,
    rated = [],
  } = props;
  const attending = props.attending ?? true;
  const marks = props.marks ?? noMarks;
  const pending = decisions.filter((decision) => decision.answer === "");
  const settled = decisions.filter((decision) => decision.answer !== "");
  // carried are the questions the design gives this contract, open and settled.
  const carried = design === undefined ? [] : design.questions;
  const openCarried = carried.filter((question) => question.answered === 0n);
  const settledCarried = carried.filter((question) => question.answered !== 0n);
  // open counts every decision still open, the contract's own and its carried questions; they count only while attending.
  const open = attending ? pending.length + openCarried.length : 0;
  const unread = attending && marks.unread;
  const undecided = contract.additions.filter((_, index) => additionDecisions[index] === undefined).length;

  const careBy = contract.failures.filter((failure) => failure.rating === contract.care).map((failure) => failure.id);
  const line = props.line ?? (
    <DecisionLine
      title={contract.title}
      care={contract.care}
      careBy={careBy}
      open={open}
      record={contract.accepted === 0n ? "" : `accepted ${clock(contract.accepted)}`}
      commit={contract.base}
    />
  );

  // flags draws what a row carries beside its words: that the Director is writing it now, and the version that changed it.
  // A row that carries neither draws nothing.
  const flags = (id: string): JSX.Element | null => {
    const doing = marks.pending.get(id);
    const changed = marks.changedRows.has(id);
    if (doing === undefined && !changed) {
      return null;
    }
    return (
      <span class="flags">
        <PendingChip pending={doing} />
        {changed && <span class="chip new">{`changed in v${marks.version}`}</span>}
      </span>
    );
  };
  const talk = (id: string, text: string): JSX.Element | null =>
    onAbout === undefined || contractId === undefined ? null : (
      <Talk about={{ id: rowName(contractId, id), text }} lit={aboutId === rowName(contractId, id)} onAbout={onAbout} />
    );
  const attends = (id: string): boolean => attending && marks.concerned.has(id);
  const rowState = (id: string) => ({
    attention: attends(id),
    pending: marks.pending.has(id),
    refused: marks.refused.has(id),
  });
  // ratedBy draws who rated a failure row, under it, as the row's detail: the newest rating the record holds for the row.
  // A row with no rating draws nothing.
  const ratedBy = (id: string): JSX.Element | null => {
    const newest = rated.filter((rating) => rating.row === id).at(-1);
    return newest === undefined ? null : (
      <div class="tr-detail">
        <p class="inote">
          <span>{ratedWords(newest)}</span>
        </p>
      </div>
    );
  };
  // refusal draws the checks' refusal of a row under it, as the row's detail.
  const refusal = (key: string): JSX.Element | null => {
    const why = marks.refused.get(key);
    return why === undefined ? null : (
      <div class="tr-detail">
        <Refused why={why} />
      </div>
    );
  };
  const sectionRefusals = (name: string): JSX.Element[] =>
    [...marks.refused]
      .filter(([field]) => sectionOfField[field] === name)
      .map(([field, why]) => <Refused key={field} why={why} />);

  const irreversible = contract.releaseSteps.filter((step) => step.undo === "none").length;
  const stepsCount =
    contract.releaseSteps.length === 0
      ? undefined
      : `${contract.releaseSteps.length === 1 ? "1 step" : `${contract.releaseSteps.length} steps`}${irreversible > 0 ? ` · ${irreversible} cannot be undone` : ""}`;
  const careTone = contract.care === "severe" ? "is-bad" : contract.care === "serious" ? "is-live" : "ink-1";

  return (
    <article class="contract">
      {line}
      {props.work}

      <Section name={intentName} unwritten={drafting && contract.intent === ""}>
        <p class="intent">{contract.intent}</p>
        {sectionRefusals(intentName)}
      </Section>

      <Section name={failuresName} n={count(contract.failures.length)} unwritten={drafting && contract.failures.length === 0}>
        <Table head={["", "if this happened", "how bad", "what we do"]} kind="failures">
          {contract.failures.map((failure) => (
            <Fragment key={failure.id}>
              <Row id={failure.id} {...rowState(failure.id)}>
                <span>
                  <IdChip id={failure.id} />
                </span>
                <span class="strong wide">
                  {failure.text}{flags(failure.id)}
                </span>
                <span>
                  <RatingChip rating={failure.rating} />
                </span>
                <span class="wide">
                  {failure.verb !== "" && (
                    <>
                      <b>{`${failure.verb}:`}</b>{" "}
                    </>
                  )}
                  {failure.response}{talk(failure.id, failure.text)}
                </span>
              </Row>
              {ratedBy(failure.id)}
              {refusal(failure.id)}
            </Fragment>
          ))}
        </Table>
        <p class="inote care-note">
          <span>
            Level of care: <b class={careTone}>{contract.care}</b>
            {careBy.length > 0 && (
              <>
                , set by{" "}
                {careBy.map((id) => (
                  <IdChip key={id} id={id} />
                ))}
              </>
            )}
          </span>
        </p>
        {sectionRefusals(failuresName)}
      </Section>

      <Section
        unwritten={drafting && contract.additions.length === 0}
        name={additionsName}
        n={count(contract.additions.length)}
        attention={attending && !frozen && undecided > 0}
      >
        {contract.additions.length === 0 ? (
          <p class="inote">
            <span>Nothing was added. Every row traces to something you said.</span>
          </p>
        ) : (
          <Table head={["", "what", "why", "cost", ""]} kind="additions">
            {contract.additions.map((addition, index) => {
              const id = `A${index + 1}`;
              const decision = additionDecisions[index];
              const refusalText = keeping?.refusal?.index === index ? keeping.refusal.text : undefined;
              const deciding = keeping !== undefined && decision === undefined;
              return (
                <Fragment key={id}>
                  <Row
                    id={id}
                    attention={attending && !frozen && decision === undefined}
                    struck={decision?.kind === "struck"}
                    pending={marks.pending.has(id)}
                    refused={marks.refused.has(id)}
                  >
                    <span>
                      <IdChip id={id} />
                    </span>
                    <span class="strong wide">
                      {addition.what}
                      {addition.location !== "" && <span class="ink-3">{` at ${addition.location}`}</span>}{flags(id)}
                    </span>
                    <span class="wide">{addition.why}</span>
                    <span class="wide ink-3">{addition.cost}</span>
                    <span class="end">
                      {decision?.kind === "kept" && (
                        <span class="chip decided kept">
                          <Icon name="check" />
                          kept
                        </span>
                      )}
                      {decision?.kind === "struck" && (
                        <span class="chip decided struck">
                          <Icon name="cross" />
                          struck
                        </span>
                      )}
                      {deciding && (
                        <span class="keepdrop">
                          <button type="button" class="btn" disabled={keeping.sending} onClick={() => keeping.onKeep(index)}>
                            Keep
                          </button>
                          <button
                            type="button"
                            class="btn quiet"
                            disabled={keeping.sending}
                            onClick={() => keeping.onStrike(index)}
                          >
                            Strike
                          </button>
                        </span>
                      )}
                      {decision === undefined && frozen && <span class="chip">not decided</span>}
                      {talk(id, addition.what)}
                    </span>
                  </Row>
                  {(decision !== undefined || deciding || refusalText !== undefined) && (
                    <div class="tr-detail">
                      {decision !== undefined && (
                        <p class="inote decided-by">
                          <span>
                            <ByMark mark={decision.by} />
                          </span>
                        </p>
                      )}
                      {deciding && (
                        <p class="inote asked">
                          <span>{`Asked in the conversation${asked[index] === undefined || asked[index] === "" ? "" : ` ${asked[index]}`}. Say “keep it” or “strike it” there, or press here.`}</span>
                        </p>
                      )}
                      {decision?.kind === "struck" && (
                        <p class="inote removes">
                          <span>{removedWords(decision.removed)}</span>
                        </p>
                      )}
                      {refusalText !== undefined && (
                        <p class="inote error refusal" role="alert">
                          <Icon name="warn" />
                          <span>{refusalText}</span>
                        </p>
                      )}
                    </div>
                  )}
                  {refusal(id)}
                </Fragment>
              );
            })}
          </Table>
        )}
        {sectionRefusals(additionsName)}
      </Section>

      <Section name={requirementsName} n={count(requirements.length)} unwritten={drafting && requirements.length === 0}>
        <Table head={["", "must be true", "how we’ll know"]} kind="requirements">
          {requirements.map((requirement) => (
            <Fragment key={requirement.id}>
              <Row id={requirement.id} {...rowState(requirement.id)}>
                <span>
                  <IdChip id={requirement.id} />
                </span>
                <span class="strong wide">
                  {requirement.text}{flags(requirement.id)}
                </span>
                <span class="wide">
                  <Evidence requirement={requirement} />
                  {talk(requirement.id, requirement.text)}
                </span>
              </Row>
              {refusal(requirement.id)}
            </Fragment>
          ))}
        </Table>
        {sectionRefusals(requirementsName)}
      </Section>

      <Section name={premisesName} n={count(contract.premises.length)} unwritten={drafting && contract.premises.length === 0}>
        <Table head={["", "assumption", "if wrong"]} kind="premises">
          {contract.premises.map((premise) => (
            <Fragment key={premise.id}>
              <Row id={premise.id} {...rowState(premise.id)}>
                <span>
                  <IdChip id={premise.id} />
                </span>
                <span class="strong wide">
                  {premise.text}{flags(premise.id)}
                </span>
                <span class="wide">
                  {premise.ifWrong}
                  {premise.survives === true && <span class="chip ok">what you asked for survives</span>}
                  {premise.survives === false && (
                    <span class="chip bad">
                      <Icon name="warn" />
                      cannot survive
                    </span>
                  )}
                  {talk(premise.id, premise.text)}
                </span>
              </Row>
              {refusal(premise.id)}
            </Fragment>
          ))}
        </Table>
        {sectionRefusals(premisesName)}
      </Section>

      <Section name={exclusionsName} unwritten={drafting && contract.exclusions.length === 0}>
        <ul class="exclusions">
          {contract.exclusions.map((exclusion, index) => (
            <li key={index} class="row">
              {exclusion}
            </li>
          ))}
        </ul>
        {sectionRefusals(exclusionsName)}
      </Section>

      <Section name={approachName} unwritten={drafting && contract.approach === "" && contract.alternatives.length === 0}>
        <p class="approach">{contract.approach}</p>
        {contract.alternatives.length > 0 && (
          <Table head={["alternative", "why not", "reconsider when"]} kind="alternatives">
            {contract.alternatives.map((alternative, index) => (
              <Row key={index}>
                <span class="strong wide">{alternative.alternative}</span>
                <span class="wide">{alternative.whyNot}</span>
                <span class="wide ink-3">{alternative.reconsider}</span>
              </Row>
            ))}
          </Table>
        )}
        {sectionRefusals(approachName)}
      </Section>

      <Section
        unwritten={drafting && contract.releaseSteps.length === 0}
        name={releaseName}
        n={stepsCount}
        attention={unread}
        rest={
          unread ? (
            <span class="unread">read this before Accept</span>
          ) : attending && !frozen && irreversible > 0 && marks.read ? (
            <span class="ink-3 read">you read this</span>
          ) : undefined
        }
        sectionRef={irreversibleRef}
      >
        <Table head={["", "step", "target", "undo"]} kind="leaves">
          {contract.releaseSteps.map((step, index) => {
            const id = `S${index + 1}`;
            return (
              <Fragment key={id}>
                <Row id={id} undoNone={step.undo === "none"} {...rowState(id)}>
                  <span class="id">{index + 1}</span>
                  <span class="strong wide">
                    {step.step}{flags(id)}
                  </span>
                  <span class="wide">{step.target}</span>
                  <span>
                    {step.undo === "none" ? (
                      <span class="chip bad">
                        <Icon name="warn" />
                        none: cannot be undone
                      </span>
                    ) : (
                      step.undo
                    )}
                  </span>
                </Row>
                {refusal(id)}
              </Fragment>
            );
          })}
        </Table>
        {contract.releaseThen !== "" && (
          <p class="inote then">
            <span>{`Then: ${contract.releaseThen}`}</span>
          </p>
        )}
        {sectionRefusals(releaseName)}
      </Section>

      <Section
        name={decisionsName}
        attention={open > 0}
        n={open > 0 ? String(open) : undefined}
        unwritten={drafting && decisions.length === 0 && carried.length === 0}
      >
        {attending &&
          pending.map((decision) => (
            <DecisionThread key={decision.id} decision={decision} attention answering={answering} />
          ))}
        {attending &&
          design !== undefined &&
          openCarried.map((question) => (
            <QuestionThread
              key={String(question.id)}
              question={question}
              lines={design.log.filter((logged) => logged.ids.includes(`Q${question.id}`))}
              place="design"
              onAnswer={(answer) => design.onAnswer(question.id, answer)}
            />
          ))}
        {open === 0 ? (
          <p class="inote ok">
            <Icon name="check" />
            <span>{settled.length + settledCarried.length > 0 ? "None. Settled:" : "None."}</span>
          </p>
        ) : (
          settled.length + settledCarried.length > 0 && (
            <p class="inote">
              <span>Settled:</span>
            </p>
          )
        )}
        {settled.map((decision) => (
          <DecisionThread key={decision.id} decision={decision} attention={false} />
        ))}
        {design !== undefined &&
          settledCarried.map((question) => (
            <QuestionThread
              key={String(question.id)}
              question={question}
              lines={design.log.filter((logged) => logged.ids.includes(`Q${question.id}`))}
              place="design"
              onAnswer={(answer) => design.onAnswer(question.id, answer)}
            />
          ))}
        {sectionRefusals(decisionsName)}
      </Section>

      <Section name={checksName} unwritten={drafting && contract.checks === ""}>
        <div class="checks-list">
          {checksLines(contract.checks) !== "" && (
            <>
              <span class="k">Checks</span>
              <span class="checks">{checksLines(contract.checks)}</span>
            </>
          )}
          <span class="k">Quality bar</span>
          <span>{qualityBar}</span>
        </div>
        {sectionRefusals(checksName)}
      </Section>
    </article>
  );
}

// ratedWords is the line that says who rated a failure row and when, with the words it was rated in (round 8, the rated
// line): "Rated by you · ‹time› “‹words›”" for the owner, through serve or in the conversation; "Rated by the Director ·
// ‹time› “‹reason›”" for a decision the conversation made for him; and "Rated by the Director · ‹time› “‹words›”" for a
// whole version or the conversation's own write. The quoted words are left out when there are none.
function ratedWords(rating: ContractFailureRated): string {
  const kind = rating.maker?.kind ?? "";
  const who = kind === "owner_serve" || kind === "owner_conversation" ? "you" : "the Director";
  const words = kind === "conversation" ? (rating.maker?.reason ?? "") : rating.words;
  const quoted = words === "" ? "" : ` “${words}”`;
  return `Rated by ${who} · ${clock(rating.time)}${quoted}`;
}

// count is a section head's count: the number of its rows, or none when it has none.
function count(rows: number): string | undefined {
  return rows > 0 ? String(rows) : undefined;
}

// Evidence draws how a requirement will be known: a check's evidence in code, or a review's in words, the test files its
// evidence item names and the command it runs, each in code, then the conclusion it is judged against under it. A
// requirement that names neither an item nor evidence says so in the bad role.
function Evidence({ requirement }: { requirement: EpicRequirement }): JSX.Element {
  const item = requirement.tests.length > 0 || requirement.capture.length > 0;
  if (requirement.evidence === "" && !item) {
    return <span class="is-bad">no evidence named</span>;
  }
  return (
    <>
      {requirement.evidence !== "" &&
        (requirement.kind === "review" ? <span>{requirement.evidence}</span> : <code>{requirement.evidence}</code>)}
      {requirement.tests.map((test, index) => (
        <code key={index}>{test}</code>
      ))}
      {requirement.capture.length > 0 && <code>{requirement.capture.join(" ")}</code>}
      {requirement.conclusion !== "" && <span class="proves">{requirement.conclusion}</span>}
    </>
  );
}

// PendingChip says what the Director is doing to a row while it writes the next version, and draws nothing when it is
// doing nothing to it.
function PendingChip({ pending }: { pending: Pending | undefined }): JSX.Element | null {
  if (pending === undefined) {
    return null;
  }
  const words: Record<Pending, string> = { changing: "being revised", adding: "being written", removing: "being removed" };
  return <span class={`chip live pending-${pending}`}>{words[pending]}</span>;
}

// Refused draws the checks' refusal of a row or a field, in a sentence in the bad role.
function Refused({ why }: { why: string }): JSX.Element {
  return (
    <p class="inote error refused">
      <Icon name="warn" />
      <span>{`Refused by the checks: ${why}`}</span>
    </p>
  );
}

// DecisionThread draws one of the contract's own decisions as a question's block, as its design's questions are drawn.
// Open, it is the question with its options, the recommended one marked. Answering is on the page when answering is
// given: each option is a press that answers with it, Accept: ‹recommendation› takes the recommendation, and a words box
// with a send gives an answer of the owner's own. A refused answer is drawn in the thread. Settled, it is one line: its
// id, the question and the answer.
function DecisionThread({
  decision,
  attention,
  answering,
}: {
  decision: ContractDecision;
  attention: boolean;
  answering?: DecisionAnswering;
}): JSX.Element {
  const [words, setWords] = useState("");
  if (decision.answer !== "") {
    return (
      <section class="ask folded settled" aria-label={`decision ${decision.id}`}>
        <span class="lbl">Settled</span>
        <IdChip id={decision.id} />
        <span class="qq">{decision.question}</span>
        <b>{decision.answer}</b>
      </section>
    );
  }
  const sending = answering?.sending ?? false;
  const draft = words.trim();
  const recommended = decision.recommendation;
  const refusal = answering?.refusal?.decision === decision.id ? answering.refusal.text : "";
  const answer = (call: QuestionAnswer): void => answering?.onAnswer(decision.id, call);
  return (
    <section class={attention ? "ask qthread" : "ask qthread quiet"} aria-label={`decision ${decision.id}`}>
      <div class="head">
        <span class="lbl">Asks you</span>
        <IdChip id={decision.id} />
        <span class="cut">the Director</span>
      </div>
      <p class="q">{decision.question}</p>
      {decision.reason !== "" && <p class="qmore">{decision.reason}</p>}
      {decision.row !== "" && (
        <div class="ctx-chips">
          <span class="chip">
            concerns <IdChip id={decision.row} />
          </span>
        </div>
      )}
      {decision.options.length > 0 && (
        <div class="opts">
          {decision.options.map((option, index) => {
            const body = (
              <>
                <span class="nm">{option}</span>
                {option === recommended && <span class="chip">recommended</span>}
              </>
            );
            return answering === undefined ? (
              <div key={index} class="opt">
                {body}
              </div>
            ) : (
              <button
                key={index}
                type="button"
                class="opt"
                disabled={sending}
                title={`Answers ${decision.id} with this`}
                onClick={() => answer({ words: option })}
              >
                {body}
              </button>
            );
          })}
        </div>
      )}
      {decision.recommendation !== "" && !decision.options.includes(decision.recommendation) && (
        <p class="inote">
          <span>{`Recommended: ${decision.recommendation}`}</span>
        </p>
      )}
      {answering !== undefined && (
        <div class="qt-foot">
          <div class="field qt-box">
            <input
              aria-label={`answer ${decision.id}`}
              placeholder={`Answer ${decision.id}`}
              value={words}
              onInput={(event) => setWords(event.currentTarget.value)}
              onKeyDown={(event) => {
                if (event.key === "Enter" && draft !== "" && !sending) {
                  event.preventDefault();
                  answer({ words: draft });
                }
              }}
            />
          </div>
          <button
            type="button"
            class={draft === "" ? "btn icon-only send" : "btn icon-only send primary"}
            aria-label="Send"
            title={`Send as your answer to ${decision.id}`}
            disabled={sending || draft === ""}
            onClick={() => answer({ words: draft })}
          >
            <Icon name="send" />
          </button>
          {recommended !== "" && (
            <button
              type="button"
              class={draft === "" ? "btn primary accept" : "btn accept"}
              disabled={sending}
              title="Takes the recommendation as your answer."
              onClick={() => answer({ accept: true })}
            >
              <Icon name="check" />
              <span>{`Accept: ${recommended}`}</span>
            </button>
          )}
          {sending && <span class="inote">sending…</span>}
        </div>
      )}
      {refusal !== "" && (
        <p class="inote error" role="alert">
          <Icon name="warn" />
          <span>{refusal}</span>
        </p>
      )}
    </section>
  );
}

// Section draws one of the document's sections: its icon and name in its hue, its count, what it says at its end, and
// its body. A section with something left to settle takes the attention hue. A section of a first draft with nothing
// written in it yet is unwritten, and draws nothing.
function Section(props: {
  name: string;
  n?: string;
  attention?: boolean;
  rest?: ComponentChildren;
  sectionRef?: Ref<HTMLElement>;
  unwritten?: boolean;
  children: ComponentChildren;
}): JSX.Element | null {
  const { name, n, attention = false, rest, sectionRef, unwritten = false, children } = props;
  if (unwritten) {
    return null;
  }
  const [icon, hue] = looks[name];
  return (
    <section aria-label={name} ref={sectionRef}>
      <div class={attention ? "sec attention" : "sec"} data-hue={hue}>
        <Icon name={icon} />
        <span class="name">{name}</span>
        {n !== undefined && <span class="n">{n}</span>}
        {rest !== undefined && <span class="rest">{rest}</span>}
      </div>
      {children}
    </section>
  );
}

// Table draws a table: its column names in a head row, then its rows. kind names the table, which sets its columns.
function Table(props: { head: string[]; kind: string; children: ComponentChildren }): JSX.Element {
  return (
    <div class={`tbl ${props.kind}`}>
      <div class="tr head">
        {props.head.map((name, index) => (
          <span key={index}>{name}</span>
        ))}
      </div>
      {props.children}
    </div>
  );
}

// Row draws a table row. A row an open decision concerns, or an addition no one decided, is on the attention rail; a row
// the Director is writing is on a dashed live rail; a row the checks refused is on the bad rail. A struck addition reads
// struck through, and a release step that cannot be undone is marked.
function Row(props: {
  id?: string;
  attention?: boolean;
  pending?: boolean;
  refused?: boolean;
  struck?: boolean;
  undoNone?: boolean;
  children: ComponentChildren;
}): JSX.Element {
  const classes = ["tr"];
  if (props.refused === true) {
    classes.push("refused");
  } else if (props.pending === true) {
    classes.push("pending");
  } else if (props.attention === true) {
    classes.push("attention");
  }
  if (props.struck === true) {
    classes.push("struck");
  }
  if (props.undoNone === true) {
    classes.push("undo-none");
  }
  return (
    <div class={classes.join(" ")} data-row={props.id}>
      {props.children}
    </div>
  );
}

// removedWords says what a struck addition takes with it: the rows the Director removes as the next version, or that the
// next version comes without it when no row goes with it.
function removedWords(removed: readonly string[]): string {
  if (removed.length === 0) {
    return "No row goes with it. The next version is coming without it.";
  }
  if (removed.length === 1) {
    return `${removed[0]} goes with it. The Director is removing it as the next version.`;
  }
  return `${removed.join(", ")} go with it. The Director is removing them as the next version.`;
}

// Talk is a row's control: the chat icon alone, named Talk about this row, which talks about that row. It is lit while
// the dock's About names its row.
function Talk(props: { about: RowAbout; lit: boolean; onAbout: (about: RowAbout) => void }): JSX.Element {
  const { about, lit, onAbout } = props;
  return (
    <span class={lit ? "say on" : "say"}>
      <button
        type="button"
        class="ctl only"
        aria-label="Talk about this row"
        title="Talk about this row"
        onClick={() => onAbout(about)}
      >
        <Icon name="chat" />
      </button>
    </span>
  );
}
