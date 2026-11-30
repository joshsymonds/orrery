import type { JSX } from "preact";
import { useState } from "preact/hooks";

import { contractSlug, type RowAbout } from "./contracts";
import { ByMark } from "./bymark";
import { IdChip } from "./contractline";
import {
  affectsGroupsOf,
  blockedVerdict,
  clockOf,
  closureItemsOf,
  discoveryItemsOf,
  ledgerCountsOf,
  lineOfWhat,
  listWords,
  type PassStand,
  passStandOf,
  passStepsOf,
  plural,
  skipLineOf,
  steelmanNoteOf,
  stepEndOf,
  stepReadsWords,
  verdictWord,
  verdictWords,
} from "./designwords";
import type {
  DesignLedgerItem,
  DesignLogLine,
  DesignStage,
  DesignStep,
  DesignSteelmanReturn,
} from "./gen/orrery/v1/designs_pb";
import { Icon, type IconName, StateGlyph } from "./glyphs";
import { Menu } from "./menu";
import { noticeClock } from "./noticewords";
import { whoOf } from "./stagewho";

// Pass is one of the steelman's two passes.
type Pass = "discovery" | "closure";

// passNames are each pass's name as a pass line leads with it.
const passNames: Readonly<Record<Pass, string>> = { discovery: "Discovery", closure: "Closure" };

// passReads are what each pass reads, by its role (internal/stage/steelman.md): discovery the drafts, closure the
// revised drafts and the frozen ledger.
const passReads: Readonly<Record<Pass, string>> = {
  discovery: "the drafts",
  closure: "the drafts as revised, and the ledger",
};

// VerdictChip draws a pass's verdict in plain words, in its tone with its icon; the machine's word is its title.
function VerdictChip({ verdict }: { verdict: string }): JSX.Element {
  const look = verdictWords[verdict];
  return (
    <span class={look === undefined || look.tone === "" ? "chip" : `chip ${look.tone}`} title={`the steelman returned ${verdict}`}>
      {look !== undefined && <Icon name={look.icon} />}
      {verdictWord(verdict)}
    </span>
  );
}

// ---------- the budget ----------

// BudgetCell says one pass's cell: its look on the strip's terms, its icon, and its words.
interface BudgetCell {
  look: string;
  icon: IconName | null;
  words: string;
}

// endedAtWords is when a step ended, as a time with a space before it, or nothing when the record holds no end for it.
function endedAtWords(step: DesignStep): string {
  return step.ended > 0n ? ` ${noticeClock(step.ended)}` : "";
}

// budgetCellOf is one pass's cell (round 8, SteelmanBudget): left, and when the Director runs it; running with its
// clock; used with when it ended and how it came back (done when ready, spent otherwise); come back blocked or failed,
// in red with when it ended and the pass still left; or, for closure skipped, locked with the reason the skip was
// recorded with.
function budgetCellOf(stage: DesignStage, log: readonly DesignLogLine[], pass: Pass, now: number): BudgetCell {
  if (pass === "closure" && stage.closureSkipped) {
    const reason = skipLineOf(log)?.words ?? "";
    return { look: "done spent", icon: "lock", words: reason === "" ? "not used · skipped" : `not used: ${reason}` };
  }
  const stand = passStandOf(stage, pass);
  switch (stand.kind) {
    case "running":
      return { look: "now live", icon: null, words: `running · ${clockOf(stand.step, now)}` };
    case "used":
      return {
        look: stand.verdict === "READY" ? "done" : "done spent",
        icon: "check",
        words: `used${endedAtWords(stand.step)} · ${verdictWord(stand.verdict)}`,
      };
    case "blocked":
      return { look: "now bad", icon: null, words: `came back blocked${endedAtWords(stand.step)} · still 1 left` };
    case "failed":
      return { look: "now bad", icon: null, words: `the step failed${endedAtWords(stand.step)} · still 1 left` };
    case "none":
      break;
  }
  if (pass === "discovery") {
    return { look: "ahead", icon: null, words: "1 left · the Director runs it when the drafts are whole" };
  }
  return {
    look: "ahead",
    icon: null,
    words: passStandOf(stage, "discovery").kind === "used" ? "1 left · the Director runs it after revising" : "1 left · after discovery",
  };
}

// Budget draws the steelman's budget as two cells in words: one discovery, at most one closure. It has no control: the
// Director runs both passes (correction C4).
function Budget(props: { stage: DesignStage; log: readonly DesignLogLine[]; now: number }): JSX.Element {
  const cells: { pass: Pass; name: string }[] = [
    { pass: "discovery", name: "Discovery · 1" },
    { pass: "closure", name: "Closure · at most 1" },
  ];
  return (
    <div class="track two budget" role="group" aria-label="the steelman's budget: one discovery, at most one closure">
      {cells.map(({ pass, name }) => {
        const cell = budgetCellOf(props.stage, props.log, pass, props.now);
        return (
          <div key={pass} class={`stage ${cell.look}`} data-cell={pass}>
            <span class="nm">
              {cell.icon !== null && <Icon name={cell.icon} />}
              {name}
            </span>
            <span class="ds">{cell.words}</span>
          </div>
        );
      })}
    </div>
  );
}

// ---------- a pass ----------

// PassLine says one pass's result: running, with what it reads and its clock, live; or returned with its verdict as a
// chip, then, when the record holds what it read, when it ended and what it read, or was given when it came back
// blocked, in the third ink.
function PassLine({ pass, stand, now }: { pass: Pass; stand: PassStand; now: number }): JSX.Element | null {
  if (stand.kind === "running") {
    return (
      <p class="passline" data-pass={pass}>
        <b>{passNames[pass]}</b> <StateGlyph state="working" />
        <span class="is-live">{`is reading ${passReads[pass]} · ${clockOf(stand.step, now)}`}</span>
      </p>
    );
  }
  if (stand.kind === "used" || stand.kind === "blocked") {
    const verdict = stand.kind === "used" ? stand.verdict : blockedVerdict;
    const read = stepReadsWords(stand.step);
    const ended = stand.step.ended > 0n ? noticeClock(stand.step.ended) : "";
    return (
      <p class="passline" data-pass={pass}>
        <b>{passNames[pass]}</b> returned <VerdictChip verdict={verdict} />
        {read !== "" && (
          <>
            {" "}
            <span class="ink-3">{[ended, `${verdict === blockedVerdict ? "was given" : "read"} ${read}`].filter((part) => part !== "").join(" · ")}</span>
          </>
        )}
      </p>
    );
  }
  return null;
}

// QuoteBlock draws one of the steelman's own words, a block from someone else, quiet, under its label.
function QuoteBlock({ label, text }: { label: string; text: string }): JSX.Element | null {
  if (text === "") {
    return null;
  }
  return (
    <div class="brief plainb">
      <span class="lbl">{label}</span>
      <p>{text}</p>
    </div>
  );
}

// Coverage draws what a pass inspected and did not: its return's evidence and coverage, then, when the return names one,
// what it did not inspect.
function Coverage({ pass }: { pass: DesignSteelmanReturn }): JSX.Element | null {
  if (pass.evidenceAndCoverage === "" && pass.notInspected === "") {
    return null;
  }
  return (
    <div class="checks-list">
      {pass.evidenceAndCoverage !== "" && (
        <>
          <span class="k">Evidence and coverage</span>
          <span>{pass.evidenceAndCoverage}</span>
        </>
      )}
      {pass.notInspected !== "" && (
        <>
          <span class="k">Not inspected</span>
          <span>{pass.notInspected}</span>
        </>
      )}
    </div>
  );
}

// NotUsed draws a pass whose step examined nothing, in red: that it came back blocked, and what blocked it, which the
// steelman's return names as blocked on; or that its step failed, with when it ended and its reason, or with no return
// when the record gives none. Then that the pass is still left, and, once a later step of it runs, that the Director
// started it again. It draws the newest step's end, or the end of the step before the one running again.
function NotUsed({ stage, pass, stand }: { stage: DesignStage; pass: Pass; stand: PassStand }): JSX.Element | null {
  const before =
    stand.kind === "blocked" || stand.kind === "failed"
      ? stand.step
      : stand.kind === "running" && stand.again !== ""
        ? passStepsOf(stage, pass).at(-2)
        : undefined;
  if (before === undefined) {
    return null;
  }
  const blocked = before.verdict === blockedVerdict || stepEndOf(before) === "blocked";
  const blockedOn = blocked ? (before.steelman?.blockedOn ?? "") : "";
  const what = !blocked
    ? `The ${pass} step failed${endedAtWords(before)}: ${before.reason === "" ? "it ended with no return." : before.reason}`
    : blockedOn === ""
      ? `${passNames[pass]} came back blocked: it examined nothing.`
      : `Blocked on: ${blockedOn}`;
  const again = stand.kind === "running" ? " The Director has started it again." : "";
  return (
    <>
      <p class="inote error">
        <Icon name="warn" />
        <span>{what}</span>
      </p>
      <p class="inote">
        <span>{`Nothing was ${pass === "discovery" ? "examined" : "checked"}, so the pass is still left.${again}`}</span>
      </p>
    </>
  );
}

// ---------- the ledger ----------

// dispositionLooks are each disposition's chip and by-line: its word, the verb its by-line takes, its tone and icon. The
// two after closure are what closure leaves an open item as: revised with no pass reading the revision, or accepted as a risk.
const dispositionLooks: Readonly<Record<string, { word: string; verb: string; tone: string; icon: IconName }>> = {
  open: { word: "open", verb: "Open", tone: "attention", icon: "question" },
  adopted: { word: "adopted", verb: "Adopted", tone: "", icon: "check" },
  rejected: { word: "rejected", verb: "Rejected", tone: "", icon: "cross" },
  deferred: { word: "deferred", verb: "Deferred", tone: "", icon: "clock" },
  revised_after_closure: { word: "revised; no pass read it", verb: "Revised", tone: "", icon: "steel" },
  accepted_as_risk: { word: "accepted as a risk", verb: "Accepted", tone: "", icon: "warn" },
};

// afterClosure are the dispositions an item takes once closure has run.
const afterClosure: readonly string[] = ["revised_after_closure", "accepted_as_risk"];

// FindingDisposition is a disposition the owner gives a finding: adopted, rejected or deferred before the ledger freezes,
// and accepted as a risk or revised after closure once it has.
export type FindingDisposition = "adopted" | "rejected" | "deferred" | "accepted_as_risk" | "revised_after_closure";

// DisposeFinding gives the owner's disposition of a finding to the engine, with its reason, or with its boundary when it is
// deferred. It rejects with the refusal's message, and resolves once the page has read the design again.
export type DisposeFinding = (item: string, disposition: FindingDisposition, reason: string, boundary: string) => Promise<void>;

// FormChoice is a choice on a finding that opens a form for its words: the disposition it gives, whether its words are the
// boundary or the reason, the form's label over its box, and the words of its primary button, which name the finding.
type FormChoice = "reject" | "defer" | "accepted_as_risk" | "revised_after_closure";
const formChoices: Readonly<
  Record<FormChoice, { disposition: FindingDisposition; boundary: boolean; label: string; primary: (id: string) => string }>
> = {
  reject: { disposition: "rejected", boundary: false, label: "Why it is rejected", primary: (id) => `Reject ${id}` },
  defer: {
    disposition: "deferred",
    boundary: true,
    label: "Deferred until: the boundary that reopens it",
    primary: (id) => `Defer ${id}`,
  },
  accepted_as_risk: {
    disposition: "accepted_as_risk",
    boundary: false,
    label: "Why it is accepted as a risk",
    primary: (id) => `Accept ${id} as a risk`,
  },
  revised_after_closure: {
    disposition: "revised_after_closure",
    boundary: false,
    label: "What was revised, and why",
    primary: (id) => `Mark ${id} revised`,
  },
};

// afterClosureChoices are the two choices an open finding offers once the ledger has frozen, in the order they are offered.
const afterClosureChoices: readonly { choice: FormChoice; label: string; icon: IconName }[] = [
  { choice: "accepted_as_risk", label: "Accept as a risk, with a reason…", icon: "warn" },
  { choice: "revised_after_closure", label: "Revised after closure, with a reason…", icon: "edit" },
];

// Decide is the choice a finding's controls have open: none, the menu of its choices before the freeze, or one choice's form.
type Decide = "" | "menu" | FormChoice;

// decideFailedLine is a refused decision's words when its call fails without a message.
const decideFailedLine = "Not decided. Nothing changed.";

// verbOf is a disposition's verb in a by-line: its look's, or the word with its first letter upper case when it has none.
function verbOf(disposition: string): string {
  return dispositionLooks[disposition]?.verb ?? disposition.charAt(0).toUpperCase() + disposition.slice(1);
}

// atWords is when a disposition was given as a clock time, or nothing when the record holds no time for it.
function atWords(time: bigint): string {
  return time > 0n ? noticeClock(time) : "";
}

// whyOf says why a finding was settled: a rejection's reason, a deferral's boundary, then the Director's reason, or his
// words when he settled it in the conversation. After closure the Director's reason is the after-closure row's instead.
function whyOf(item: DesignLedgerItem): string[] {
  const who = whoOf(item.maker?.kind ?? "");
  const own =
    item.disposition === "rejected" && item.reason !== ""
      ? `Rejected because: ${item.reason}`
      : item.disposition === "deferred" && item.boundary !== ""
        ? `Deferred until ${item.boundary}`
        : "";
  const quote = item.maker?.quote ?? "";
  const makerReason = afterClosure.includes(item.disposition) ? "" : (item.maker?.reason ?? "");
  const maker = who === "director" ? makerReason : quote === "" ? "" : `“${quote}”`;
  return [own, maker].filter((part) => part !== "");
}

// withConcern gives a closure concern the evidence, the smallest change and, when the item names none, the rows its
// closure pass returned for it: the ledger holds only the concern's text. An item no return names is drawn as it is.
function withConcern(item: DesignLedgerItem, closed: DesignSteelmanReturn | undefined): DesignLedgerItem {
  const concern = closed?.concerns.find((candidate) => candidate.id === item.id);
  if (concern === undefined) {
    return item;
  }
  return {
    ...item,
    evidence: concern.evidence,
    change: concern.change,
    affects: item.affects.length > 0 ? item.affects : concern.affects,
  };
}

// Affects draws what a finding concerns: each contract its rows are in, by its doc chip with the rows' id chips after it; or,
// when the item names no row, its contract, a contract by its short name or a row by its id chip.
function Affects({ item }: { item: DesignLedgerItem }): JSX.Element {
  if (item.affects.length > 0) {
    return (
      <>
        {affectsGroupsOf(item.affects).map((group) => (
          <span key={group.contract}>
            <span class="chip">
              <Icon name="doc" />
              {contractSlug(group.contract)}
            </span>{" "}
            {group.rows.map((row) => (
              <IdChip key={row} id={row} />
            ))}
          </span>
        ))}
      </>
    );
  }
  if (item.contract.includes("/")) {
    return (
      <span class="chip">
        <Icon name="doc" />
        {contractSlug(item.contract)}
      </span>
    );
  }
  return /^[A-Z]\d+$/.test(item.contract) ? <IdChip id={item.contract} /> : <span>{item.contract}</span>;
}

// FindingProps are a finding, whether the ledger is frozen, whether it is drawn open even once settled (a concern closure
// raised is), the composer's About it may become, and the owner's disposition of it.
interface FindingProps {
  item: DesignLedgerItem;
  frozen: boolean;
  unfolded?: boolean;
  onAbout?: (about: RowAbout) => void;
  aboutId?: string;
  onDispose?: DisposeFinding;
}

// Finding draws one of the steelman's findings (round 8, Finding) on the well's ground: its id, its impact, a lock while
// the ledger is frozen, and its disposition as a toned chip. Once settled, who settled it and when, the Director's in the
// engine's colour; why; the revision note; and the dispositions it had before, oldest first. While it waits on a question
// it says so. Then what it affects, its evidence, its smallest change, closure's word and note, and, once closure has run,
// the after-closure row. An open finding is on the attention rail and offers to talk about it in the composer; one the
// Director decided is on the engine's rail. A settled finding folds to its head and who settled it, and its head opens and
// shuts the rest. With onDispose, the finding's controls sit beside its talk: before the freeze, decide it here (or
// differently, once settled) for a menu of adopt, reject with a reason, or defer with a boundary; after it, an open
// finding offers accept as a risk or revise after closure, each with its reason. A refused decision keeps its form open
// and shows the refusal under the finding.
function Finding({ item, frozen, unfolded = false, onAbout, aboutId, onDispose }: FindingProps): JSX.Element {
  const settled = item.disposition !== "open";
  const [open, setOpen] = useState(!settled || unfolded);
  const [decide, setDecide] = useState<Decide>("");
  const [draft, setDraft] = useState("");
  const [sending, setSending] = useState(false);
  const [refusal, setRefusal] = useState("");
  const look = dispositionLooks[item.disposition] ?? {
    word: item.disposition,
    verb: verbOf(item.disposition),
    tone: "",
    icon: "check" as IconName,
  };
  const who = whoOf(item.maker?.kind ?? "");
  const byWho = who === "director" ? "director" : "you";
  const earlier = item.dispositions.slice(0, -1);
  // offered is whether the finding's decide controls are drawn: before the freeze on any open finding or any settled one the
  // owner may change, after it on an open one only. current is the choice whose menu or form is open, if the freeze has not
  // overtaken it: before the freeze a form for an after-closure choice has no place, and after it neither the menu nor a
  // form for the choices before it.
  const offered = open && onDispose !== undefined && (!frozen || !settled);
  const afterChoice = afterClosureChoices.some((after) => after.choice === decide);
  const current: Decide = afterChoice === frozen ? decide : "";
  const formOf = current === "" || current === "menu" ? null : formChoices[current];
  const choose = (next: Decide) => {
    setDecide(next);
    setDraft("");
    setRefusal("");
  };
  // decideWith gives the finding a disposition with its words, which are its reason or its boundary. A call that lands
  // closes the form, and the page reads the design again; a refused call keeps the form and its words, and shows the refusal.
  async function decideWith(disposition: FindingDisposition, reason: string, boundary: string): Promise<void> {
    if (onDispose === undefined || sending) {
      return;
    }
    setSending(true);
    setRefusal("");
    try {
      await onDispose(item.id, disposition, reason, boundary);
      setDecide("");
      setDraft("");
    } catch (error) {
      setRefusal(error instanceof Error && error.message !== "" ? error.message : decideFailedLine);
    }
    setSending(false);
  }
  const talkOffered = !settled && !frozen && onAbout !== undefined;
  const classes = ["finding", item.disposition, settled && who === "director" && "convo", !open && "folded"].filter(Boolean).join(" ");
  const head = (
    <>
      <IdChip id={item.id} />
      <span class="imp">{item.impact}</span>
      <span class="end">
        {frozen && <Icon name="lock" label="frozen" />}
        <span class={look.tone === "" ? "chip" : `chip ${look.tone}`}>
          <Icon name={look.icon} />
          {look.word}
        </span>
      </span>
    </>
  );
  return (
    <div class={classes} id={item.id} data-item={item.id}>
      {settled ? (
        <button type="button" class="fh" aria-expanded={open} onClick={() => setOpen((was) => !was)}>
          {head}
        </button>
      ) : (
        <div class="fh">{head}</div>
      )}
      {settled && (
        <div class="fwho">
          <ByMark
            mark={{ who: byWho, verb: look.verb, at: atWords(item.disposed), where: "", words: "", via: "" }}
          />
          {whyOf(item).map((why, index) => (
            <span key={index} class="why">
              {why}
            </span>
          ))}
          {item.revised !== "" && (
            <span class="why">
              <Icon name="edit" />
              {item.revised}
            </span>
          )}
          {earlier.map((disposition, index) => (
            <ByMark
              key={index}
              mark={{
                who: whoOf(disposition.maker?.kind ?? "") === "director" ? "director" : "you",
                verb: verbOf(disposition.disposition),
                at: atWords(disposition.time),
                where: "",
                words: "",
                via: "",
              }}
            />
          ))}
        </div>
      )}
      {!settled && item.question > 0n && (
        <div class="fwho">
          <span class="why">
            <Icon name="question" />
            {"Waits on "}
            <IdChip id={`Q${item.question}`} />
            {", which has its own box under Questions and in the conversation. The Director recommends an answer."}
          </span>
        </div>
      )}
      {open && (
        <div class="checks-list fb">
          {(item.affects.length > 0 || item.contract !== "") && (
            <>
              <span class="k">Affects</span>
              <span>
                <Affects item={item} />
              </span>
            </>
          )}
          {item.evidence !== "" && (
            <>
              <span class="k">Evidence</span>
              <span class="mono">{item.evidence}</span>
            </>
          )}
          {item.change !== "" && (
            <>
              <span class="k">Smallest change</span>
              <span>{item.change}</span>
            </>
          )}
          {item.closureWord !== "" && (
            <>
              <span class="k">Closure</span>
              <span>
                {item.closureWord === "satisfied" ? (
                  <span class="chip ok">
                    <Icon name="check" />
                    satisfied
                  </span>
                ) : (
                  <span class="chip">
                    <Icon name="question" />
                    still open
                  </span>
                )}
                {item.closureNote !== "" && ` ${item.closureNote}`}
              </span>
            </>
          )}
          {afterClosure.includes(item.disposition) && (
            <>
              <span class="k">After closure</span>
              <span>
                <span class={look.tone === "" ? "chip" : `chip ${look.tone}`}>
                  <Icon name={look.icon} />
                  {look.word}
                </span>{" "}
                <span class={who === "director" ? "by convo" : "by you"}>
                  <Icon name={who === "director" ? "agent" : "person"} />
                  <span>{who === "director" ? "by the Director" : "by you"}</span>
                </span>
                {item.reason !== "" && (
                  <>
                    {" "}
                    <span class="why">{item.reason}</span>
                  </>
                )}
              </span>
            </>
          )}
        </div>
      )}
      {open && (talkOffered || offered) && (
        <div class="ff quiet">
          {talkOffered && (
            <span class={aboutId === item.id ? "say on" : "say"}>
              <button type="button" class="ctl" onClick={() => onAbout?.({ id: item.id, text: item.impact })}>
                <Icon name="chat" />
                <span>Talk about this finding</span>
              </button>
            </span>
          )}
          {offered && !frozen && (
            <button
              type="button"
              class="ctl"
              aria-expanded={current === "menu"}
              title="Adopt, reject with a reason, or defer with a boundary. The Director is told."
              onClick={() => choose(current === "menu" ? "" : "menu")}
            >
              <Icon name="edit" />
              <span>{settled ? "Decide it differently" : "Decide it here"}</span>
            </button>
          )}
          {offered &&
            frozen &&
            afterClosureChoices.map((after) => (
              <button key={after.choice} type="button" class="ctl" onClick={() => choose(after.choice)}>
                <Icon name={after.icon} />
                <span>{after.label}</span>
              </button>
            ))}
        </div>
      )}
      {offered && current === "menu" && (
        <Menu
          items={[
            { label: "Adopt", icon: "check", onSelect: () => void decideWith("adopted", "", "") },
            { label: "Reject, with a reason…", icon: "cross", onSelect: () => choose("reject") },
            { label: "Defer, with a boundary…", icon: "clock", onSelect: () => choose("defer") },
          ]}
        />
      )}
      {offered && formOf !== null && (
        <div class="ff">
          <div class="form-row grow">
            <span class="t-label">{formOf.label}</span>
            <div class="field area focused">
              <textarea aria-label={formOf.label} value={draft} onInput={(event) => setDraft(event.currentTarget.value)} />
            </div>
          </div>
          <button
            type="button"
            class="btn primary"
            disabled={sending || draft.trim() === ""}
            onClick={() => {
              const words = draft.trim();
              void decideWith(formOf.disposition, formOf.boundary ? "" : words, formOf.boundary ? words : "");
            }}
          >
            {formOf.primary(item.id)}
          </button>
          <button type="button" class="btn quiet" onClick={() => choose("")}>
            Cancel
          </button>
        </div>
      )}
      {refusal !== "" && (
        <p class="inote error" role="alert">
          <Icon name="warn" />
          <span>{refusal}</span>
        </p>
      )}
    </div>
  );
}

// frozenWhy says when the ledger froze and why: when closure started, or when closure was skipped and by whom.
function frozenWhy(stage: DesignStage, log: readonly DesignLogLine[]): string {
  if (!stage.frozen) {
    return "";
  }
  const skip = skipLineOf(log);
  if (stage.closureSkipped && skip !== undefined) {
    const by = whoOf(skip.maker?.kind ?? "") === "you" ? "you" : "the Director";
    return `frozen ${noticeClock(skip.time)}, when ${by} skipped closure`;
  }
  const closure = passStepsOf(stage, "closure")[0];
  const started = closure === undefined ? undefined : lineOfWhat(log, "steelman started", closure.step);
  return started === undefined ? "frozen when closure started" : `frozen ${noticeClock(started.time)}, when closure started`;
}

// Ledger draws the steelman's findings under their own head (round 8, Ledger): a lock and "Ledger, frozen" once frozen,
// the count of findings and of each disposition, those that wait on the owner in attention, those he decided, and at its
// far right when it froze and why; then each finding.
function Ledger(props: {
  stage: DesignStage;
  items: DesignLedgerItem[];
  log: readonly DesignLogLine[];
  onAbout?: (about: RowAbout) => void;
  aboutId?: string;
  onDispose?: DisposeFinding;
}): JSX.Element | null {
  const { stage, items, log } = props;
  if (items.length === 0) {
    return null;
  }
  const counts = ledgerCountsOf(items);
  const waiting = stage.frozen ? 0 : counts.open;
  const parts = [
    plural(counts.findings, "finding"),
    counts.adopted === 0 ? "" : `${counts.adopted} adopted`,
    counts.rejected === 0 ? "" : `${counts.rejected} rejected`,
    counts.deferred === 0 ? "" : `${counts.deferred} deferred`,
    stage.frozen && counts.open > 0 ? `${counts.open} open` : "",
  ].filter((part) => part !== "");
  const why = frozenWhy(stage, log);
  return (
    <div class="ledger" id="ledger">
      <div class={waiting > 0 ? "sec sub attention" : "sec sub"}>
        <Icon name={stage.frozen ? "lock" : "doc"} />
        <span class="name">{stage.frozen ? "Ledger, frozen" : "Ledger"}</span>
        <span class="n">
          {parts.join(" · ")}
          {waiting > 0 && (
            <>
              {" · "}
              <b class="is-attention">{`${waiting} wait on you`}</b>
            </>
          )}
          {counts.byYou > 0 && ` · ${counts.byYou} decided by you`}
        </span>
        {why !== "" && <span class="rest">{why}</span>}
      </div>
      {items.map((item) => (
        <Finding
          key={item.id}
          item={item}
          frozen={stage.frozen}
          onAbout={props.onAbout}
          aboutId={props.aboutId}
          onDispose={props.onDispose}
        />
      ))}
    </div>
  );
}

// ---------- the end ----------

// endLineOf is the steelman's last line, and whether it is the ok one: finished, with both passes used and closure
// ready; both used with what closure left; closure skipped and why; or, with every finding decided and closure still to
// run, that the Director is revising first.
function endLineOf(stage: DesignStage, log: readonly DesignLogLine[]): { text: string; ok: boolean } | null {
  const discovery = passStandOf(stage, "discovery");
  const closure = passStandOf(stage, "closure");
  if (stage.closureSkipped) {
    const skip = skipLineOf(log);
    const by = whoOf(skip?.maker?.kind ?? "") === "you" ? "you" : "the Director";
    const reason = skip?.words ?? "";
    return { text: `Closure was skipped by ${by}${reason === "" ? "" : `: “${reason}”`}. No pass read the revisions.`, ok: false };
  }
  if (discovery.kind === "used" && closure.kind === "used") {
    if (closure.verdict === "READY") {
      return { text: "The steelman is finished. Both passes are used.", ok: true };
    }
    if (closure.verdict === "STILL_OPEN") {
      const open = stage.ledger.filter((item) => item.closureWord === "not_satisfied").map((item) => item.id);
      return { text: `Both passes are used. Closure left ${open.length === 0 ? "a finding" : listWords(open)} still open.`, ok: false };
    }
    if (closure.verdict === "CHANGE_INDUCED_CONCERN") {
      const concerns = closureItemsOf(stage).length;
      return { text: `Both passes are used. Closure raised ${plural(Math.max(concerns, 1), "concern")} about a revision.`, ok: false };
    }
    return { text: "Both passes are used.", ok: false };
  }
  const items = discoveryItemsOf(stage);
  if (discovery.kind === "used" && closure.kind === "none" && items.length > 0 && items.every((item) => item.disposition !== "open")) {
    return {
      text: "Every finding has its disposition. The Director is revising the drafts; closure runs by itself when they are revised.",
      ok: false,
    };
  }
  return null;
}

// ---------- the section ----------

// DesignSteelmanProps are the design's stage, its log (for when the ledger froze, when each finding was decided and what
// closure was told changed), now for the running clocks, and the composer's About a finding may become.
// onDispose gives the owner's disposition of a finding (Designs.Dispose), which its controls call with the words it
// takes; absent, the findings offer no decision.
export interface DesignSteelmanProps {
  stage: DesignStage;
  log: readonly DesignLogLine[];
  now: number;
  onAbout?: (about: RowAbout) => void;
  aboutId?: string;
  onDispose?: DisposeFinding;
}

// DesignSteelman draws a design's Steelman section (round 8, The steelman). Nothing on it starts a pass: the Director runs
// discovery and closure. Its head counts the passes used and says what waits on the owner, in attention while a finding
// does. Under it the budget's two cells; discovery's pass line, its strongest case and alternative, the ledger and its
// evidence and coverage; then closure, with what it was told changed, the concerns the changes raised under their own
// head, what it asks for, and its evidence and coverage; then the steelman's last line. Each pass is drawn from its kept
// typed return. A pass that came back blocked or failed says so, and that the pass is still left. A stage with no
// steelman step and no ledger item draws nothing.
export function DesignSteelman({ stage, log, now, onAbout, aboutId, onDispose }: DesignSteelmanProps): JSX.Element | null {
  const discoverySteps = passStepsOf(stage, "discovery");
  const closureSteps = passStepsOf(stage, "closure");
  if (discoverySteps.length === 0 && closureSteps.length === 0 && stage.ledger.length === 0 && !stage.closureSkipped) {
    return null;
  }
  const head = steelmanNoteOf(stage);
  const discovery = passStandOf(stage, "discovery");
  const closure = passStandOf(stage, "closure");
  const found = discovery.kind === "used" ? discovery.step.steelman : undefined;
  const closed = closure.kind === "used" ? closure.step.steelman : undefined;
  const findings = discoveryItemsOf(stage);
  const concerns = closureItemsOf(stage);
  const delta = closureSteps.length === 0 ? undefined : lineOfWhat(log, "steelman started", closureSteps[0].step)?.words;
  const end = endLineOf(stage, log);
  return (
    <section class="design-steelman" aria-label="Steelman" id="steelman">
      <div class={head.attention ? "sec attention" : "sec"} data-hue="2">
        <Icon name="steel" />
        <span class="name">Steelman</span>
        {head.note !== "" && <span class="n">{head.note}</span>}
      </div>
      <Budget stage={stage} log={log} now={now} />
      {discovery.kind === "none" && (
        <p class="inote">
          <span>The Director runs discovery when the drafts are whole.</span>
        </p>
      )}
      <NotUsed stage={stage} pass="discovery" stand={discovery} />
      <PassLine pass="discovery" stand={discovery} now={now} />
      {found !== undefined && (
        <>
          <QuoteBlock label="Strongest case for this design" text={found.strongestCase} />
          <QuoteBlock label="Strongest alternative, and when it wins" text={found.strongestAlternative} />
        </>
      )}
      {discovery.kind === "used" && discovery.verdict === "READY" && findings.length === 0 && (
        <p class="inote ok">
          <Icon name="check" />
          <span>No findings. Nothing to change, and closure has nothing to check.</span>
        </p>
      )}
      <Ledger stage={stage} items={findings} log={log} onAbout={onAbout} aboutId={aboutId} onDispose={onDispose} />
      {found !== undefined && <Coverage pass={found} />}
      {closure.kind !== "none" && (
        <div class="ss-closure" aria-label="Closure">
          <div class="sec sub">
            <Icon name="steel" />
            <span class="name">Closure</span>
          </div>
          <NotUsed stage={stage} pass="closure" stand={closure} />
          <PassLine pass="closure" stand={closure} now={now} />
          {delta !== undefined && delta !== "" && (
            <div class="checks-list">
              <span class="k">What it was told changed</span>
              <span>{delta}</span>
            </div>
          )}
          {concerns.length > 0 && (
            <div class="ss-concerns" aria-label="Concerns the changes raised">
              <div class="sec sub">
                <Icon name="warn" />
                <span class="name">Concerns the changes raised</span>
                <span class="n">{String(concerns.length)}</span>
              </div>
              {concerns.map((item) => (
                <Finding
                  key={item.id}
                  item={withConcern(item, closed)}
                  frozen={true}
                  unfolded={true}
                  onDispose={onDispose}
                />
              ))}
            </div>
          )}
          {closed !== undefined && closed.asksFor !== "" && (
            <div class="checks-list">
              <span class="k">What it asks for</span>
              <span>{closed.asksFor}</span>
            </div>
          )}
          {closure.kind === "used" && closure.verdict === "READY" && (
            <p class="inote ok">
              <Icon name="check" />
              <span>Every adopted finding is satisfied, nothing is left open, and the changes raised no concern.</span>
            </p>
          )}
          {closed !== undefined && <Coverage pass={closed} />}
        </div>
      )}
      {end !== null && (
        <p class={end.ok ? "inote ok" : "inote"}>
          {end.ok && <Icon name="check" />}
          <span>{end.text}</span>
        </p>
      )}
    </section>
  );
}
