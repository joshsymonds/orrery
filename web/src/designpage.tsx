import { create } from "@bufbuild/protobuf";
import { type ComponentChildren, Fragment, type JSX } from "preact";
import { useRef, useState } from "preact/hooks";

import { contractSlug, type RowAbout } from "./contracts";
import { DesignCard, type DesignCardProps } from "./designcard";
import { DecidedForYou, DelegatedBanner } from "./designdelegated";
import { ByMark } from "./bymark";
import { IdChip } from "./contractline";
import { WhoTag } from "./designmarks";
import { DesignSteelman, type DisposeFinding } from "./designsteelman";
import { ago } from "./dockwords";
import {
  clockOf,
  contractsNoteOf,
  deliveryStage,
  type DesignFacts,
  firstLine,
  logLineWordsOf,
  logShownOf,
  type Need,
  needsOf,
  notFoundWord,
  notFoundsOf,
  nowSentenceOf,
  type Phrase,
  reachedOf,
  type Reached,
  researchNoteOf,
  researchStepsOf,
  type ScoutReport,
  scoutReportOf,
  stageNames,
  stageToneOf,
  stageWordsOf,
  startedAgain,
  stepEndOf,
  type StepEnd,
} from "./designwords";
import type { ContractsGetResponse } from "./gen/orrery/v1/contracts_pb";
import {
  type Design,
  type DesignApproach,
  type DesignChoice,
  type DesignLogLine,
  type DesignQuestion,
  type DesignStage,
  DesignStageSchema,
  type DesignStep,
  type DesignStepBecame,
  type DesignsGetResponse,
} from "./gen/orrery/v1/designs_pb";
import { Icon, type IconName, StateGlyph } from "./glyphs";
import { noticeClock } from "./noticewords";
import { type QuestionAnswer, QuestionThread } from "./questionthread";
import { whoOf } from "./stagewho";

// unavailableLine is what the page says when the design's record could not be read: the record is not lost, only the
// read failed, and Try again reads it again (round 8, design-unavailable).
const unavailableLine = "The server could not read this design’s record. Nothing was lost; it is the reading that failed.";

// Tiny Markdown: a text's `code` spans, drawn as code, so a path or a command a scout cites is machine text (F3).
function Inline({ text }: { text: string }): JSX.Element {
  const parts = text.split(/`([^`]+)`/);
  return <>{parts.map((part, index) => (index % 2 === 1 ? <code key={index}>{part}</code> : part))}</>;
}

// SectionHead draws a section's head as round 6's SectionHead (round 8, the design page): its icon and its name in its
// hue, the count in words beside it, and what is at its far right. Attention turns the hue to attention.
function SectionHead(props: {
  name: string;
  icon: IconName;
  hue: string;
  note?: string;
  attention?: boolean;
  rest?: ComponentChildren;
}): JSX.Element {
  const { name, icon, hue, note = "", attention = false, rest } = props;
  return (
    <div class={attention ? "sec attention" : "sec"} data-hue={hue}>
      <Icon name={icon} />
      <span class="name">{name}</span>
      {note !== "" && <span class="n">{note}</span>}
      {rest !== undefined && <span class="rest">{rest}</span>}
    </div>
  );
}

// ---------- the strip ----------

// StageStripProps are the stage the design is at, the current stage's tone, and the words under each stage.
interface StageStripProps {
  reached: Reached;
  tone: "attention" | "live";
  words: Partial<Record<(typeof stageNames)[number], string>>;
}

// StageStrip draws the design's six stages in a nav labelled where the design is (round 8, the stage strip). A stage
// before the reached one is done and carries a check; the reached one is the current step, in attention while the
// design waits on the owner and live otherwise; each stage after it says not reached, unless it has words of its own
// (Questions while research runs with questions out). Under every stage are its words, wrapping. Once the design is done
// every stage is done and none is current. The strip opens nothing, so its stages are not links. On the phone a line
// under it says the current stage and its words.
function StageStrip({ reached, tone, words }: StageStripProps): JSX.Element {
  const current = reached === "done" ? stageNames.length : stageNames.indexOf(reached);
  const currentWords = reached === "done" ? "" : (words[reached] ?? "");
  return (
    <div class="design-strip">
      <nav class="design-track" aria-label="where this design is">
        {stageNames.map((name, index) => {
          const state = index < current ? "done" : index === current ? "now" : "ahead";
          return (
            <div
              key={name}
              class={state === "now" ? `stage now ${tone}` : `stage ${state}`}
              data-stage={name}
              aria-current={state === "now" ? "step" : undefined}
            >
              <span class="nm">
                {state === "done" && <Icon name="check" />}
                {name}
              </span>
              <span class="ds">{words[name] ?? (state === "ahead" ? "not reached" : "")}</span>
            </div>
          );
        })}
      </nav>
      {reached !== "done" && currentWords !== "" && (
        <p class="inote design-stage-line">
          <span>
            <b>{reached}</b>
            {` · ${currentWords}`}
          </span>
        </p>
      )}
    </div>
  );
}

// ---------- now ----------

// needIcons are the icon each kind of need leads with.
const needIcons: Readonly<Record<Need["icon"], IconName>> = {
  question: "question",
  doc: "doc",
  warn: "warn",
  plus: "plus",
  steel: "steel",
};

// NeedsList draws what in the design waits on the owner (round 8, NeedsList), one line each: its icon, the ids it
// concerns, the contract it names in bold and its words, then where pressing it goes, which carries it out: to the
// section or row of the page, or to the contract.
function NeedsList(props: { needs: Need[]; onGo: (need: Need) => void }): JSX.Element | null {
  if (props.needs.length === 0) {
    return null;
  }
  return (
    <div class="needs" aria-label="what waits on you here">
      {props.needs.map((need, index) => (
        <button key={index} type="button" class="need" onClick={() => props.onGo(need)}>
          <Icon name={needIcons[need.icon]} />
          <span class="t">
            {need.ids.map((id) => (
              <Fragment key={id}>
                <IdChip id={id} />{" "}
              </Fragment>
            ))}
            {need.bold !== "" && <b>{need.bold}</b>}
            {need.text}
          </span>
          <span class="end">
            {need.act}
            <Icon name="chevronRight" />
          </span>
        </button>
      ))}
    </div>
  );
}

// ---------- research ----------

// researchGlyphs are the state glyph each research step's stand draws.
const researchGlyphs: Readonly<Record<StepEnd, string>> = {
  running: "working",
  returned: "done",
  blocked: "held",
  failed: "failed",
};

// blockedWords say what a blocked scout did, when its return does not say: a required action was not performed
// (internal/stage/scout.md).
const blockedWords = "a required action was not performed";

// notFoundRest is an answer past its NOT FOUND, with the punctuation after the word dropped.
function notFoundRest(answer: string): string {
  return answer.slice(notFoundWord.length).replace(/^[\s.:—-]+/, "");
}

// reproductionOf is a reproduce step's report read as testrunner renders it: its first line, "exit N: summary", and the
// output after it.
function reproductionOf(report: string): { exit: string; output: string } {
  const newline = report.indexOf("\n");
  return newline < 0 ? { exit: report, output: "" } : { exit: report.slice(0, newline), output: report.slice(newline + 1) };
}

// endClockOf is when a research or reproduce step ended, as the page draws a time; a step the record holds no end for
// shows when it started.
function endClockOf(step: DesignStep): string {
  return noticeClock(step.ended > 0n ? step.ended : step.created);
}

// ResearchLine is a research step's second line: what it is doing while it runs, that it is blocked and why (attention),
// that it failed or ended with no return and why (bad), NOT FOUND (attention) and what was not found, or its answer in a
// line.
function ResearchLine({ step, report }: { step: DesignStep; report: ScoutReport | null }): JSX.Element {
  const end = stepEndOf(step);
  if (end === "running") {
    return <span class="is-live mach">{step.kind === "reproduce" ? "running" : "reading"}</span>;
  }
  if (end === "blocked") {
    return <span class="is-attention">{`Blocked: ${report === null || report.answer === "" ? blockedWords : report.answer}`}</span>;
  }
  if (end === "failed") {
    return <span class="is-bad">{`The step failed: ${step.reason === "" ? "no report" : step.reason}`}</span>;
  }
  if (step.kind === "reproduce") {
    return <span>{reproductionOf(step.report).exit}</span>;
  }
  if (report === null) {
    return <span>{firstLine(step.report)}</span>;
  }
  if (report.answer.startsWith(notFoundWord)) {
    return (
      <span>
        <span class="is-attention">NOT FOUND.</span> <Inline text={notFoundRest(report.answer)} />
      </span>
    );
  }
  return (
    <span>
      <Inline text={report.answer} />
    </span>
  );
}

// Evidence draws one evidence line of a scout's report: a NOT FOUND with what was not found and, when it says, what was
// checked; a file and line in the link colour, then what it shows; or the line as it is. Code in backticks is code.
function Evidence({ line }: { line: string }): JSX.Element {
  if (line.includes(notFoundWord)) {
    const rest = line.slice(line.indexOf(notFoundWord) + notFoundWord.length).replace(/^[\s.:—-]+/, "");
    const checked = /\(?\s*checked:?\s*(.+?)\)?\s*$/i.exec(rest);
    const what = checked === null ? rest : rest.slice(0, checked.index).trim();
    return (
      <span class="ev">
        <span>
          <span class="chip attention">NOT FOUND</span> <Inline text={what} />
        </span>
        {checked !== null && (
          <span class="ck">
            checked: <code>{checked[1].replace(/^`|`$/g, "")}</code>
          </span>
        )}
      </span>
    );
  }
  const cited = /^`?([\w./-]+:\d+(?:-\d+)?)`?\s*(?:[—–:-]\s*)?(.*)$/.exec(line);
  if (cited !== null) {
    return (
      <span class="ev">
        <code class="at">{cited[1]}</code>
        <span class="src">
          <Inline text={cited[2]} />
        </span>
      </span>
    );
  }
  return (
    <span class="ev">
      <span class="src">
        <Inline text={line} />
      </span>
    </span>
  );
}

// Field is one key and its value in a report's list, the key in the label face.
function Field(props: { label: string; tone?: string; children: ComponentChildren }): JSX.Element {
  return (
    <>
      <span class="k">{props.label}</span>
      <span class={props.tone ?? ""}>{props.children}</span>
    </>
  );
}

// TextField is a Field whose value is text, with its code drawn as code, and nothing when the text is empty.
function TextField(props: { label: string; text: string; tone?: string }): JSX.Element | null {
  return props.text === "" ? null : (
    <Field label={props.label} tone={props.tone}>
      <Inline text={props.text} />
    </Field>
  );
}

// BecameField draws the contract rows a research or reproduce step became, under its report (round 8, the became rows):
// each row's contract by its name, the row's id chip and its text, each a link that opens the row on its contract. A step
// that became no row draws nothing.
function BecameField(props: { became: readonly DesignStepBecame[]; onOpenContract: (id: string) => void }): JSX.Element | null {
  const { became, onOpenContract } = props;
  if (became.length === 0) {
    return null;
  }
  return (
    <Field label="Became">
      <span class="became">
        {became.map((row, index) => (
          <Fragment key={index}>
            <button type="button" class="link became-row" onClick={() => onOpenContract(row.contract)}>
              <span class="strong">{contractSlug(row.contract)}</span> <IdChip id={row.row} />{" "}
              <span>{row.text}</span>
            </button>{" "}
          </Fragment>
        ))}
      </span>
    </Field>
  );
}

// ResearchReport draws a step's report when its row is opened (round 8, ResearchReport): the answer, NOT FOUND in
// attention; each evidence line; what was not inspected; the reproduction and the root cause on a bug's path; that it was
// blocked (attention) or failed (bad); and the contract rows it became. A reproduce step's report is its command, its exit
// and its output; a report that is not the scout's return is its text.
function ResearchReport(props: {
  step: DesignStep;
  report: ScoutReport | null;
  onOpenContract: (id: string) => void;
}): JSX.Element {
  const { step, report, onOpenContract } = props;
  const end = stepEndOf(step);
  const failed = end === "failed" && <TextField label="Failed" text="The step ended with no report." tone="is-bad" />;
  const became = <BecameField became={step.became} onOpenContract={onOpenContract} />;
  if (step.kind === "reproduce") {
    const run = reproductionOf(step.report);
    return (
      <div class="checks-list report">
        <Field label="Reproduction">
          <code>{step.subject}</code>
          {run.exit !== "" && <span class="ink-3">{` ${run.exit}`}</span>}
        </Field>
        {run.output !== "" && (
          <Field label="Output">
            <pre class="design-report-text">{run.output}</pre>
          </Field>
        )}
        {end === "running" && <TextField label="Output" text="Not back yet." />}
        {failed}
        {became}
      </div>
    );
  }
  if (report === null) {
    return (
      <div class="checks-list report">
        {step.report !== "" && (
          <Field label="Report">
            <pre class="design-report-text">{step.report}</pre>
          </Field>
        )}
        {end === "running" && <TextField label="Answer" text="Not back yet." />}
        {failed}
        {became}
      </div>
    );
  }
  const notFound = report.answer.startsWith(notFoundWord);
  return (
    <div class="checks-list report">
      {notFound ? (
        <Field label="Answer" tone="is-attention">
          <b>NOT FOUND.</b> <Inline text={notFoundRest(report.answer)} />
        </Field>
      ) : (
        <TextField label="Answer" text={report.answer} />
      )}
      {report.evidence.length > 0 && (
        <Field label="Evidence">
          <span class="evs">
            {report.evidence.map((line, index) => (
              <Evidence key={index} line={line} />
            ))}
          </span>
        </Field>
      )}
      <TextField label="Not inspected" text={report.notInspected} />
      {report.reproduction !== "" && (
        <Field label="Reproduction">
          <code>{report.reproduction}</code>
        </Field>
      )}
      <TextField label="Root cause" text={report.rootCause} />
      {end === "blocked" && <TextField label="Blocked" text="A required action was not performed." tone="is-attention" />}
      {became}
    </div>
  );
}

// Research draws the design's research as a table (round 8, the research list): one row per research or reproduce step,
// oldest first, each a button with its state glyph, the question in bold and its second line, its end chips (what it did
// not find, that it started again), its running clock or the time it ended, and a chevron. One row opens at a time,
// lit, to its report under it; a press on the open row shuts it.
function Research(props: { stage: DesignStage; now: number; onOpenContract: (id: string) => void }): JSX.Element | null {
  const { stage, now, onOpenContract } = props;
  const steps = researchStepsOf(stage);
  const [open, setOpen] = useState<string | null>(null);
  if (steps.length === 0) {
    return null;
  }
  return (
    <section class="design-research" aria-label="Research" id="research">
      <SectionHead name="Research" icon="search" hue="1" note={researchNoteOf(stage)} />
      <div class="tbl design-research-table">
        {steps.map((step) => {
          const end = stepEndOf(step);
          const report = scoutReportOf(step.report);
          const found = notFoundsOf(end === "returned" ? report : null);
          const lit = open === step.step;
          return (
            <Fragment key={step.step}>
              <button
                type="button"
                class={lit ? "tr cur" : "tr"}
                data-step={step.step}
                aria-expanded={lit}
                onClick={() => setOpen(lit ? null : step.step)}
              >
                <StateGlyph state={researchGlyphs[end]} />
                <span class="rq">
                  <span class="strong">{step.kind === "reproduce" ? <code>{step.subject}</code> : step.subject}</span>
                  <span class="ans">
                    <ResearchLine step={step} report={report} />
                  </span>
                </span>
                <span class="end">
                  {found.answer ? (
                    <span class="chip attention">not found</span>
                  ) : (
                    found.evidence > 0 && <span class="chip attention">{`${found.evidence} not found`}</span>
                  )}
                  {startedAgain(step, steps) && <span class="chip live">started again</span>}
                  {end === "running" && step.doing !== "" && <span class="ink-3">{step.doing}</span>}
                  <span class="id" title={end === "running" ? undefined : `started ${noticeClock(step.created)}`}>
                    {end === "running" ? clockOf(step, now) : endClockOf(step)}
                  </span>
                  <Icon name={lit ? "chevronDown" : "chevronRight"} />
                </span>
              </button>
              {lit && (
                <div class="tr-detail">
                  <ResearchReport step={step} report={report} onOpenContract={onOpenContract} />
                </div>
              )}
            </Fragment>
          );
        })}
      </div>
    </section>
  );
}

// ---------- approaches ----------

// FactRow is one fact of an approach: its name in the label face, then its value, and nothing when it is empty.
function FactRow({ label, value }: { label: string; value: string }): JSX.Element | null {
  if (value === "") {
    return null;
  }
  return (
    <>
      <span class="ak">{label}</span>
      <span class="av">
        <Inline text={value} />
      </span>
    </>
  );
}

// ApproachCard draws one approach as a raised card (round 8, ApproachCompare): its name in bold, marked recommended and
// chosen, then its facts with their names in the label face, and the research it rests on as chips naming each step's
// subject. The recommended card has the primary hairline; the chosen one the focus hairline; once one is chosen, the
// others lie on the well's ground in a quieter ink.
function ApproachCard(props: { approach: DesignApproach; chosen: boolean; lost: boolean; steps: DesignStep[] }): JSX.Element {
  const { approach, chosen, lost, steps } = props;
  const classes = ["appr-card", approach.recommended && "rec", chosen && "chosen", lost && "lost"].filter(Boolean).join(" ");
  return (
    <div class={classes} data-approach={String(approach.seq)}>
      <span class="ah">
        <span class="nm">{approach.name}</span>
        {approach.recommended && <span class="chip">recommended</span>}
        {chosen && (
          <span class="chip ok">
            <Icon name="check" />
            chosen
          </span>
        )}
      </span>
      <FactRow label="Shape" value={approach.shape} />
      <FactRow label="Costs" value={approach.cost} />
      <FactRow label="Why this one" value={approach.wins} />
      <FactRow label="Where it loses" value={approach.loses} />
      <FactRow label="Reconsider when" value={approach.reconsider} />
      {approach.research.length > 0 && (
        <>
          <span class="ak">From research</span>
          <span class="av">
            {approach.research.map((id) => (
              <span key={id} class="chip">
                <Icon name="search" />
                {steps.find((step) => step.step === id)?.subject ?? id}
              </span>
            ))}
          </span>
        </>
      )}
    </div>
  );
}

// ChoiceMark says who chose an approach and why: the owner with his words, or the Director with its reason.
function ChoiceMark({ choice }: { choice: DesignChoice }): JSX.Element {
  const who = whoOf(choice.maker?.kind ?? "owner_serve");
  const reason = who === "director" ? (choice.maker?.reason ?? "") : choice.words;
  return (
    <p class="inote design-choice">
      <ByMark
        mark={{
          who: who === "director" ? "director" : "you",
          verb: "Chosen",
          at: choice.time === 0n ? "" : noticeClock(choice.time),
          where: "",
          words: reason,
          via: "",
        }}
      />
    </p>
  );
}

// Approaches draws the approaches the Director compared as cards in columns, then, before a choice, that they were put
// to the owner in the conversation and when, and that the Director goes on with the recommended one; after it, who chose
// it, when, and their words once. Its head counts them until one is chosen. It draws nothing when no approach is held.
function Approaches(props: { approaches: DesignApproach[]; choice: DesignChoice | undefined; steps: DesignStep[] }): JSX.Element | null {
  const { approaches, choice, steps } = props;
  if (approaches.length === 0) {
    return null;
  }
  const asked = approaches.reduce((latest, approach) => (approach.time > latest ? approach.time : latest), 0n);
  return (
    <section class="design-approaches" aria-label="Approach" id="approach">
      <SectionHead name="Approach" icon="gear" hue="5" note={choice === undefined ? `${approaches.length} compared` : ""} />
      <div class="appr">
        {approaches.map((approach) => (
          <ApproachCard
            key={String(approach.seq)}
            approach={approach}
            chosen={choice?.approach === approach.seq}
            lost={choice !== undefined && choice.approach !== approach.seq}
            steps={steps}
          />
        ))}
      </div>
      {choice === undefined ? (
        <p class="inote">
          <span>
            {`Put to you in the conversation${asked === 0n ? "" : ` ${noticeClock(asked)}`}. The Director goes on with the recommended one unless you say otherwise.`}
          </span>
        </p>
      ) : (
        <ChoiceMark choice={choice} />
      )}
    </section>
  );
}

// ---------- questions ----------

// linesOf returns the log lines that name question id, in the log's order.
function linesOf(log: DesignLogLine[], id: bigint): DesignLogLine[] {
  return log.filter((line) => line.ids.includes(`Q${id}`));
}

// Questions draws each of the design's questions as its own thread (DECISIONS.md F2), the open ones first and then the
// settled ones, each in the order asked, under a head that counts the settled ones and is in attention while one is open.
// It draws nothing for a design with no question.
function Questions(props: {
  questions: DesignQuestion[];
  log: DesignLogLine[];
  onAnswer: (question: bigint, answer: QuestionAnswer) => Promise<void>;
  inConversation?: (question: bigint) => (() => void) | undefined;
}): JSX.Element | null {
  const { questions, log, onAnswer, inConversation } = props;
  if (questions.length === 0) {
    return null;
  }
  const open = questions.filter((question) => question.answered === 0n);
  const settled = questions.filter((question) => question.answered !== 0n);
  return (
    <section class="design-questions" aria-label="Questions" id="questions">
      <SectionHead
        name="Questions"
        icon="question"
        hue="3"
        note={`${settled.length} of ${questions.length} settled`}
        attention={open.length > 0}
      />
      {[...open, ...settled].map((question) => (
        <QuestionThread
          key={String(question.id)}
          question={question}
          lines={linesOf(log, question.id)}
          place="design"
          onAnswer={(answer) => onAnswer(question.id, answer)}
          onOther={inConversation?.(question.id)}
        />
      ))}
    </section>
  );
}

// ---------- the log ----------

// Sentence draws a log line's phrases: words, ids in bold, commands in code.
function Sentence({ phrases }: { phrases: Phrase[] }): JSX.Element {
  return (
    <>
      {phrases.map((phrase, index) =>
        "bold" in phrase ? <b key={index}>{phrase.bold}</b> : "code" in phrase ? <code key={index}>{phrase.code}</code> : phrase.text,
      )}
    </>
  );
}

// Log draws the design's log newest first (DECISIONS.md F4): each line's time in small mono, who did it as a WhoTag, a
// sentence with its ids in bold, and under it its reason: his words quoted on his rail, or the Director's reason plain.
// Once the design is done only the newest lines are drawn, the rest folded behind "N earlier", which opens them.
function Log(props: { lines: DesignLogLine[]; record: DesignsGetResponse; done: boolean }): JSX.Element | null {
  const { lines, record, done } = props;
  const [unfolded, setUnfolded] = useState(false);
  if (lines.length === 0) {
    return null;
  }
  const newest = [...lines].reverse();
  const shown = unfolded ? newest.length : logShownOf(newest.length, done);
  return (
    <section class="design-log" aria-label="Log" id="log">
      <SectionHead name="Log" icon="retry" hue="1" />
      <div class="dlog" role="list">
        {newest.slice(0, shown).map((line) => {
          const words = logLineWordsOf(line, record);
          return (
            <div key={String(line.seq)} class="lg" role="listitem">
              <span class="at">{noticeClock(line.time)}</span>
              <WhoTag who={words.who} />
              <span class="what">
                <Sentence phrases={words.sentence} />
              </span>
              {words.reason !== "" && (
                <span class={words.who === "you" ? "lwhy said" : "lwhy"}>
                  {words.who === "you" ? `“${words.reason}”` : words.reason}
                </span>
              )}
            </div>
          );
        })}
      </div>
      {shown < newest.length && (
        <button type="button" class="fold-line" onClick={() => setUnfolded(true)}>
          <Icon name="chevronRight" />
          <span>{`${newest.length - shown} earlier`}</span>
        </button>
      )}
    </section>
  );
}

// ---------- the page ----------

// DesignConversation is the conversation that works a design, as the page's door names it: its line, when it ended (null
// while it runs), and the press that opens it. Absent, the door is not drawn.
export interface DesignConversation {
  label: string;
  endedAt: number | null;
  onOpen: () => void;
}

// DesignPageProps are the design as the list holds it, the response that holds its record, the error of the last request
// when there is one, the press that opens a contract by its id, and the answer a question takes.
export interface DesignPageProps {
  design: Design;
  get: DesignsGetResponse | null;
  error: string;
  onOpenContract: (id: string) => void;
  onAnswer: (question: bigint, answer: QuestionAnswer) => Promise<void>;
  // now is the time, in unix seconds, running clocks and ages are read at.
  now?: number;
  // onRetry reads the record again, which the unavailable page's Try again does. Absent, no Try again is drawn.
  onRetry?: () => void;
  // contractGets are each contract's Contracts.Get answer, by its id, which say what each leaves the owner.
  contractGets?: ReadonlyMap<string, ContractsGetResponse>;
  delivery?: ComponentChildren;
  // conversation is the conversation that works the design, which the lede's door opens.
  conversation?: DesignConversation;
  // onContinue continues the design in a new conversation once its conversation has ended, as Designs.Continue does. It
  // rejects with the refusal's message. Absent, the page offers no way on.
  onContinue?: () => Promise<void>;
  // onAbout makes a finding the composer's About, named with the design's short name ("tide-alerts S4") as a contract's
  // row is named with its contract; absent, no finding offers to talk about it.
  onAbout?: (about: RowAbout) => void;
  // aboutId is the name the composer's About holds now; the finding it names is lit.
  aboutId?: string;
  // onDispose gives the owner's disposition of a finding of the design, as Designs.Dispose does; it rejects with the
  // refusal's message. Absent, the findings offer no decision.
  onDispose?: DisposeFinding;
  // inConversation is, for a question, the press that shows its thread where the conversation asked it, or undefined when
  // the conversation draws no thread for it; absent, no thread links there.
  inConversation?: (question: bigint) => (() => void) | undefined;
  // card is what the contracts' rows draw beside the design itself: the listed contracts, the tree's epics, the press that
  // opens an epic, and the tree's own press, which opens a step under an epic. Absent, the contracts draw with no version,
  // care or epic row.
  card?: Pick<DesignCardProps, "contracts" | "epicOf" | "onOpenEpic" | "onSelect">;
}

// shortName is a design's id past its last slash, as round 8 names a design in a line (D22).
function shortName(id: string): string {
  return id.slice(id.lastIndexOf("/") + 1);
}

// ideaTimeOf is when a design's idea was written, for its why line: the newest of the owner's messages it came from, or
// the time it was written when it names no message.
function ideaTimeOf(design: Design): bigint {
  if (design.ideaMessages.length === 0) {
    return design.ideaTime;
  }
  return design.ideaMessages.reduce((newest, time) => (time > newest ? time : newest));
}

// IdeaBlock draws a design's idea in the lede (round 8, the idea block): its label, what was asked as the summary
// paragraph, drawn as Markdown text, and a why line that says the Director wrote it from this conversation, and when.
function IdeaBlock({ design }: { design: Design }): JSX.Element {
  return (
    <div class="idea">
      <span class="lbl">What you asked for</span>
      <p class="summary">
        <Inline text={design.idea} />
      </p>
      <span class="why">{`written by the Director from this conversation, ${noticeClock(ideaTimeOf(design))}`}</span>
    </div>
  );
}

// noGets is the empty map of Contracts.Get answers a page given none reads from.
const noGets: ReadonlyMap<string, ContractsGetResponse> = new Map();

// contractsNoteWords is the contracts section's note: the contracts counted by their state, then the drafts as being drafted
// (round 8's contractsNote), each part left out when there are none of it.
function contractsNoteWords(design: Design, gets: ReadonlyMap<string, ContractsGetResponse>): string {
  const parts = [
    design.contracts.length === 0 ? "" : contractsNoteOf(design.contracts, gets),
    design.drafts.length === 0 ? "" : `${design.drafts.length} being drafted`,
  ];
  return parts.filter((part) => part !== "").join(" · ");
}

// continueFailed is a refused continue's words when its call fails without a message.
const continueFailed = "The design was not continued. Nothing changed.";

// Continuation is the way on of a design whose conversation has ended: whether its call is out, the refusal it came back
// with, and the press that continues the design in a new conversation.
interface Continuation {
  sending: boolean;
  failure: string;
  run: () => void;
}

// ContinueButton is the press that continues the design: primary in the Now section's hint row, and a plain button the
// width of the phone's foot bar.
function ContinueButton({ way, primary }: { way: Continuation; primary: boolean }): JSX.Element {
  return (
    <button type="button" class={primary ? "btn primary" : "btn grow"} disabled={way.sending} onClick={way.run}>
      <Icon name="plus" />
      <span>Continue in a new conversation</span>
    </button>
  );
}

// EndedHint is the Now section's row when the design's conversation has ended (round 8, design-convo-ended): what can still
// be done in the app, and the way on, which continues the design in a new conversation; then a refusal, when it came back
// with one.
function EndedHint({ way }: { way: Continuation }): JSX.Element {
  return (
    <>
      <div class="hintrow">
        <p class="inote">
          <span>
            You can still accept a contract or set it aside. Nothing can be answered or revised until a conversation works the
            design again.
          </span>
        </p>
        <ContinueButton way={way} primary={true} />
      </div>
      {way.failure !== "" && (
        <p class="inote error" role="alert">
          <Icon name="warn" />
          <span>{way.failure}</span>
        </p>
      )}
    </>
  );
}

// DesignPage draws a design's page in round 8's order, newest part first: what was asked for, with the delegation's banner
// and the door to the conversation that works it; the stage strip; Now, with its sentence and what waits on the owner;
// what the Director decided for him; the contracts; the steelman; the approach; the questions; the research; the log. A
// part the record does not hold is not drawn. While the record loads the page says so alone; when it could not be read it
// says so with Try again; a record with no stage draws a line in the strip's place and the parts that need none.
export function DesignPage(props: DesignPageProps): JSX.Element {
  const { design, get, error, onOpenContract, onAnswer, now = 0, onRetry, contractGets = noGets, conversation } = props;
  const root = useRef<HTMLDivElement | null>(null);
  const [sending, setSending] = useState(false);
  const [failure, setFailure] = useState("");
  // way is the page's one continuation: the hint row and the phone's foot bar share its call.
  const way: Continuation = {
    sending,
    failure,
    run: () => {
      const onContinue = props.onContinue;
      if (onContinue === undefined || sending) {
        return;
      }
      setSending(true);
      setFailure("");
      void onContinue()
        .catch((reason: unknown) => setFailure(reason instanceof Error && reason.message !== "" ? reason.message : continueFailed))
        .finally(() => setSending(false));
    },
  };
  if (error !== "") {
    return (
      <div class="design-page" ref={root}>
        <div class="blank">
          <p class="inote error" role="alert">
            <Icon name="warn" />
            <span>{unavailableLine}</span>
          </p>
          {onRetry !== undefined && (
            <button type="button" class="btn" onClick={onRetry}>
              <Icon name="retry" />
              <span>Try again</span>
            </button>
          )}
        </div>
      </div>
    );
  }
  if (get === null) {
    return (
      <div class="design-page" ref={root}>
        <div class="blank">
          <p class="inote">
            <span>{`Loading ${shortName(design.id)}…`}</span>
          </p>
        </div>
      </div>
    );
  }
  const stage = get.stage ?? create(DesignStageSchema);
  const facts: DesignFacts = { design, record: get, stage, gets: contractGets, now };
  const reached = reachedOf(stage, get.approaches, design.contracts);
  const done = reached === "done";
  const endedAt = conversation === undefined ? null : conversation.endedAt;
  const wayOn = endedAt !== null && props.onContinue !== undefined;
  // findingsOf names the design a finding belongs to in the composer's About, as a contract names its row there: "tide-alerts
  // S4" (RowAbout's id is the row named with what holds it).
  const findingsOf = shortName(design.id);
  const needs = get.stage === undefined ? [] : needsOf(facts);
  // goTo scrolls the section or row of this page whose id is anchor into view.
  const goTo = (anchor: string) => {
    const target = [...(root.current?.querySelectorAll<HTMLElement>("[id]") ?? [])].find((element) => element.id === anchor);
    target?.scrollIntoView({ block: "start" });
  };
  // go carries out a need: a contract opens; an anchor's section or row of the page scrolls into view.
  const go = (need: Need) => {
    if ("contract" in need.go) {
      onOpenContract(need.go.contract);
      return;
    }
    goTo(need.go.anchor);
  };
  return (
    <div class="design-page" ref={root}>
      <section class="lede" aria-label="what you asked for">
        <DelegatedBanner record={get} onDecided={() => goTo("decided")} />
        {design.idea !== "" && <IdeaBlock design={design} />}
        {conversation !== undefined && (
          <div class="doors">
            <button type="button" class="door" onClick={conversation.onOpen}>
              <Icon name="chat" />
              <b>Worked in</b>
              <span>
                {endedAt === null
                  ? conversation.label
                  : `${conversation.label} · ended${endedAt > 0 ? ` ${ago(endedAt, now)}` : ""}`}
              </span>
              <Icon name="chevronRight" />
            </button>
          </div>
        )}
      </section>
      {get.stage === undefined ? (
        <p class="inote">the stage record is unavailable</p>
      ) : (
        <StageStrip reached={reached} tone={stageToneOf(facts)} words={stageWordsOf(facts, reached)} />
      )}
      {get.stage !== undefined && (
        <section class="design-now" aria-label="Now" id="now">
          <SectionHead name="Now" icon="clock" hue="live" />
          <p class="now-sentence">{nowSentenceOf(facts, reached, endedAt)}</p>
          <NeedsList needs={needs} onGo={go} />
          {wayOn && <EndedHint way={way} />}
        </section>
      )}
      <DecidedForYou record={get} onOpenContract={onOpenContract} onGo={goTo} />
      {(design.contracts.length > 0 || design.drafts.length > 0) && (
        <section class="design-contracts" aria-label="Contracts" id="contracts">
          <SectionHead
            name={design.contracts.some((contract) => contract.epic !== "") ? "Contracts and their Changes" : "Contracts"}
            icon="doc"
            hue="4"
            note={deliveryStage(design.state)?.text ?? contractsNoteWords(design, contractGets)}
          />
          {props.delivery}
          <DesignCard design={design} onOpenContract={onOpenContract} gets={contractGets} now={now} {...props.card} />
          {!deliveryStage(design.state) && (
            <p class="inote">
              <span>The Director set this division and this order. To change either, say so in the conversation.</span>
            </p>
          )}
        </section>
      )}
      {get.stage !== undefined && (
        <DesignSteelman
          stage={stage}
          log={get.log}
          now={now}
          onAbout={
            props.onAbout === undefined
              ? undefined
              : (about) => props.onAbout?.({ id: `${findingsOf} ${about.id}`, text: about.text })
          }
          aboutId={props.aboutId?.startsWith(`${findingsOf} `) === true ? props.aboutId.slice(findingsOf.length + 1) : undefined}
          onDispose={props.onDispose}
        />
      )}
      <Approaches approaches={get.approaches} choice={get.choice} steps={stage.steps} />
      {get.stage !== undefined && (
        <Questions
          questions={stage.questions}
          log={get.log}
          onAnswer={onAnswer}
          inConversation={props.inConversation}
        />
      )}
      {get.stage !== undefined && <Research stage={stage} now={now} onOpenContract={onOpenContract} />}
      <Log lines={get.log} record={get} done={done} />
      {wayOn && (
        <div class="cmdbar design-cmdbar">
          <ContinueButton way={way} primary={false} />
        </div>
      )}
    </div>
  );
}
