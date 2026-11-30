// Delegated work (round 8, correction C2): the owner hands a design's decisions to the Director in a message, and every
// decision made under it is the Director's, with its reason, wherever it appears. The banner heads the design, and a
// contract decided under it, with his words and what was done; "Decided for you" lists every decision by kind, each
// with what it chose and why, and the way to the row it touched.

import type { JSX } from "preact";

import { contractSlug } from "./contracts";
import { ByMark } from "./bymark";
import { IdChip } from "./contractline";
import { decidedKinds, delegatedDidOf, firstLine, listWords } from "./designwords";
import type { DesignDecision, DesignsGetResponse } from "./gen/orrery/v1/designs_pb";
import { Icon } from "./glyphs";
import { noticeClock } from "./noticewords";

// DelegatedBannerProps are the design's record, whose delegations the banner quotes; the contract it heads, when it heads
// a contract rather than the design; and the press that shows what the Director decided, absent when nothing does.
export interface DelegatedBannerProps {
  record: DesignsGetResponse;
  contract?: string;
  onDecided?: () => void;
}

// contractDecisionsOf are the decisions made under the delegations that touch one contract: the questions it carries
// that the Director settled, and its acceptance.
function contractDecisionsOf(record: DesignsGetResponse, contract: string): DesignDecision[] {
  const carried = new Set(
    (record.stage?.questions ?? []).filter((question) => question.contract === contract).map((question) => `Q${question.id}`),
  );
  return record.delegations
    .flatMap((delegation) => delegation.decisions)
    .filter((decision) => (decision.kind === "accept" && decision.ref === contract) || (decision.kind === "answer" && carried.has(decision.ref)));
}

// contractDidOf says what the Director did to a contract under the delegation: the questions it settled for it, by id,
// and its acceptance, with when.
function contractDidOf(decisions: readonly DesignDecision[]): string {
  const settled = decisions.filter((decision) => decision.kind === "answer").map((decision) => decision.ref);
  const accepted = decisions.find((decision) => decision.kind === "accept");
  const parts = [
    settled.length === 0 ? "" : `settled ${listWords(settled)}`,
    accepted === undefined ? "" : `accepted this contract${accepted.time === 0n ? "" : ` at ${noticeClock(accepted.time)}`}`,
  ].filter((part) => part !== "");
  return `Under it the Director ${listWords(parts)}.`;
}

// DelegatedBanner draws, as the first thing of a design's page or of a contract decided under it, that the owner handed
// the decisions to the Director (round 8, delegated-told): on the engine's rail and fill, "Decided for you by the
// Director", each delegation of his with when and his words quoted, then what the Director did under them, and the way to
// what it decided with its reasons. It draws nothing for a design with no delegation, and on a contract nothing when no
// decision under them touched it.
export function DelegatedBanner({ record, contract, onDecided }: DelegatedBannerProps): JSX.Element | null {
  if (record.delegations.length === 0) {
    return null;
  }
  const touched = contract === undefined ? [] : contractDecisionsOf(record, contract);
  if (contract !== undefined && touched.length === 0) {
    return null;
  }
  const decided = record.delegations.some((delegation) => delegation.decisions.length > 0);
  return (
    <div class="brief goalb delegated" aria-label="decided for you by the Director">
      <span class="lbl">
        <Icon name="agent" />
        Decided for you by the Director
      </span>
      {record.delegations.map((delegation) => (
        <span key={String(delegation.seq)} class="delegated-by">
          <ByMark
            mark={{
              who: "you",
              verb: "Delegated",
              at: delegation.time === 0n ? "" : noticeClock(delegation.time),
              where: "",
              words: delegation.message,
              via: "",
            }}
          />
        </span>
      ))}
      <span class="delegated-did">{contract === undefined ? delegatedDidOf(record) : contractDidOf(touched)}</span>
      {decided && onDecided !== undefined && (
        <button type="button" class="link delegated-go" onClick={onDecided}>
          What it decided, with its reasons ›
        </button>
      )}
    </div>
  );
}

// DecidedRow is one decision as its kind's table draws it: the id it touched, what that is (and the contract it is of), what
// the Director chose, why, and where a press goes: a row of the page by its anchor, or a contract; none when the record
// does not say where the row is.
interface DecidedRow {
  id: string;
  what: string;
  of: string;
  choice: string;
  why: string;
  go: { anchor: string } | { contract: string } | null;
}

// dispositionChoice is a disposition as the column of what it chose says it.
function dispositionChoice(disposition: string): string {
  return disposition === "" ? "" : disposition.charAt(0).toUpperCase() + disposition.slice(1);
}

// decidedRowOf reads one decision against the record: a question it settled, by its text and contract; a finding it
// decided, by its impact; an added row it kept or struck; a contract it accepted; an approach it chose; closure it skipped.
function decidedRowOf(decision: DesignDecision, record: DesignsGetResponse): DecidedRow {
  const why = decision.reason;
  switch (decision.kind) {
    case "answer": {
      const question = record.stage?.questions.find((candidate) => `Q${candidate.id}` === decision.ref);
      return {
        id: decision.ref,
        what: question === undefined ? decision.ref : firstLine(question.text),
        of: question === undefined || question.contract === "" ? "" : contractSlug(question.contract),
        choice: decision.text,
        why,
        go: { anchor: decision.ref },
      };
    }
    case "disposition": {
      const item = record.stage?.ledger.find((candidate) => candidate.id === decision.ref);
      return {
        id: decision.ref,
        what: item?.impact ?? decision.ref,
        of: "",
        choice: dispositionChoice(decision.text),
        why,
        go: { anchor: decision.ref },
      };
    }
    case "keep":
    case "strike":
      return {
        id: decision.ref,
        what: "an added row",
        of: decision.contract === "" ? "" : contractSlug(decision.contract),
        choice: decision.kind === "keep" ? "Kept" : "Struck",
        why,
        go: null,
      };
    case "accept":
      return {
        id: "",
        what: contractSlug(decision.ref),
        of: "",
        choice: decision.time === 0n ? "Accepted" : `Accepted ${noticeClock(decision.time)}`,
        why,
        go: { contract: decision.ref },
      };
    case "choice": {
      const approach = record.approaches.find((candidate) => String(candidate.seq) === decision.ref);
      return { id: "", what: approach?.name ?? decision.ref, of: "", choice: "Chosen", why, go: { anchor: "approach" } };
    }
    case "closure_skip":
      return {
        id: "",
        what: "the steelman’s closure",
        of: "",
        choice: "Skipped",
        why: why === "" ? decision.text : why,
        go: { anchor: "steelman" },
      };
    default:
      return { id: decision.ref, what: decision.text, of: "", choice: decision.kind, why, go: null };
  }
}

// DecidedForYouProps are the design's record, the press that opens a contract, and the one that goes to a row of the page.
export interface DecidedForYouProps {
  record: DesignsGetResponse;
  onOpenContract: (id: string) => void;
  onGo: (anchor: string) => void;
}

// DecidedForYou draws every decision the Director made for the owner under his delegations (round 8, delegated-read-after):
// a section headed in the engine's hue that counts them, then one table per kind (questions it settled, findings it
// decided, added rows it kept or struck, contracts it accepted, and an approach it chose or closure it skipped), each row
// its id chip, what it touched, what it chose in the engine's colour and why, and the way to the row it touched. It draws
// nothing when no decision was made for him.
export function DecidedForYou({ record, onOpenContract, onGo }: DecidedForYouProps): JSX.Element | null {
  const decisions = record.delegations.flatMap((delegation) => delegation.decisions);
  if (decisions.length === 0) {
    return null;
  }
  const press = (row: DecidedRow) => {
    if (row.go === null) {
      return;
    }
    if ("contract" in row.go) {
      onOpenContract(row.go.contract);
    } else {
      onGo(row.go.anchor);
    }
  };
  return (
    <section class="design-decided" aria-label="Decided for you" id="decided">
      <div class="sec" data-hue="engine">
        <Icon name="agent" />
        <span class="name">Decided for you</span>
        <span class="n">{String(decisions.length)}</span>
      </div>
      {decidedKinds.map((kind) => {
        const rows = decisions.filter((decision) => kind.kinds.includes(decision.kind)).map((decision) => decidedRowOf(decision, record));
        if (rows.length === 0) {
          return null;
        }
        return (
          <div key={kind.name} class="decided-kind" aria-label={kind.name}>
            <div class="sec sub" data-hue="engine">
              <Icon name="agent" />
              <span class="name">{kind.name}</span>
              <span class="n">{String(rows.length)}</span>
            </div>
            <div class="tbl decided">
              <div class="tr head">
                <span />
                <span>what</span>
                <span>what it chose, and why</span>
                <span />
              </div>
              {rows.map((row, index) => {
                const cells = (
                  <>
                    <span>{row.id === "" ? "" : <IdChip id={row.id} />}</span>
                    <span class="wide">
                      <span class="strong">{row.what}</span>
                      {row.of !== "" && <span class="ink-3">{` · ${row.of}`}</span>}
                    </span>
                    <span class="wide">
                      <b class="is-engine">{row.choice}</b>
                      {row.why !== "" && <span class="why">{` ${row.why}`}</span>}
                    </span>
                    <span class="end">{row.go !== null && <Icon name="chevronRight" />}</span>
                  </>
                );
                return row.go === null ? (
                  <div key={index} class="tr decidedrow">
                    {cells}
                  </div>
                ) : (
                  <button key={index} type="button" class="tr decidedrow" onClick={() => press(row)}>
                    {cells}
                  </button>
                );
              })}
            </div>
          </div>
        );
      })}
    </section>
  );
}
