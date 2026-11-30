// The contract's decision line (round 8, contract.js dline) and its versions table (versionList). The line says, under the
// title, the level of care and the rows that set it, how many decisions are open and the contract's length; then the
// record: the version and when, and who accepted or set it aside, with their words; then the conversation that wrote it,
// its versions, what it starts after and its epic. The versions table opens under it.

import type { ComponentChildren, JSX } from "preact";

import { ByMark } from "./bymark";
import { CommitMark } from "./commitmark";
import { type AfterChip, type ByMark as Mark, type Pass, passWords, ratingTone } from "./contracts";
import { Icon } from "./glyphs";
import { Meter, type MeterStat } from "./meter";

// DecisionLineProps are what the decision line draws. A part that is absent is not drawn.
export interface DecisionLineProps {
  title: string;
  care: string;
  // careBy are the failures rated at the level of care, which set it.
  careBy: readonly string[];
  // open is the decisions still open: the contract's own and the design questions it carries.
  open: number;
  length?: { stat: MeterStat; title: string };
  record: string;
  commit?: string;
  by?: Mark;
  // writer is the conversation that wrote the contract, which onOpen opens.
  writer?: { name: string; onOpen?: () => void };
  // versions toggles the versions table under the line, which table is.
  versions?: { count: number; open: boolean; onToggle: () => void; table: ComponentChildren };
  // after is what the contract starts after in its design; absent, it is in no design and has no start order.
  after?: readonly AfterChip[];
  // epic is where the contract's epic stands, which onOpen opens.
  epic?: { words: string; onOpen?: () => void };
}

// RatingChip draws a rating as a chip in its tone.
export function RatingChip({ rating }: { rating: string }): JSX.Element {
  const tone = ratingTone(rating);
  return <span class={tone === "" ? "chip" : `chip ${tone}`}>{rating}</span>;
}

// IdChip draws a row's id, with its kind, the first letter of the id, as data-k.
export function IdChip({ id }: { id: string }): JSX.Element {
  return (
    <span class="idc" data-k={id.charAt(0)}>
      {id}
    </span>
  );
}

// DecisionLine draws the line under a contract's title, and the versions table after it while it is open, across the
// document's width rather than the line's reading measure.
export function DecisionLine(props: DecisionLineProps): JSX.Element {
  const { title, care, careBy, open, length, record, commit = "", by, writer, versions, after, epic } = props;
  const rec = writer !== undefined || versions !== undefined || after !== undefined || epic !== undefined;
  return (
    <>
      <section class="dline">
        <h2>{title}</h2>
        <div class="facts">
          <span class="care">
            Level of care {care === "" ? <span class="ink-4">not yet rated</span> : <RatingChip rating={care} />}
            {careBy.length > 0 && (
              <>
                {" "}
                <span class="ink-3">set by</span>{" "}
                {careBy.map((id) => (
                  <IdChip key={id} id={id} />
                ))}
              </>
            )}
          </span>
          <span>
            Decisions needed: <b class={open > 0 ? "is-attention" : "ink-1"}>{open > 0 ? open : "none"}</b>
          </span>
          {length !== undefined && <Meter stat={length.stat} series={5} title={length.title} />}
        </div>
        {(record !== "" || by !== undefined) && (
          <div class="facts">
            {record !== "" && <span class="ink-3 record">{record}</span>}
            {commit !== "" && <CommitMark hash={commit} />}
            {by !== undefined && <ByMark mark={by} />}
          </div>
        )}
        {rec && (
          <div class="facts rec">
            {writer !== undefined && (
              <span class="by-line">
                <Icon name="chat" />
                <span>
                  written by the Director in{" "}
                  {writer.onOpen === undefined ? (
                    <span class="ink-1">{writer.name}</span>
                  ) : (
                    <button type="button" class="link" onClick={() => writer.onOpen?.()}>
                      {writer.name}
                    </button>
                  )}
                </span>
              </span>
            )}
            {versions !== undefined && (
              <button type="button" class="link versions-toggle" aria-expanded={versions.open} onClick={() => versions.onToggle()}>
                <Icon name={versions.open ? "chevronDown" : "chevronRight"} />
                {versions.count === 1 ? "1 version" : `${versions.count} versions`}
              </button>
            )}
            {after !== undefined && <AfterChips chips={after} />}
            {epic !== undefined &&
              (epic.onOpen === undefined ? (
                <span class="epic-link">
                  <Icon name="pools" />
                  {`its epic · ${epic.words}`}
                </span>
              ) : (
                <button type="button" class="link epic-link" onClick={() => epic.onOpen?.()}>
                  <Icon name="pools" />
                  {`its epic · ${epic.words}`}
                </button>
              ))}
          </div>
        )}
      </section>
      {versions?.open === true && versions.table}
    </>
  );
}

// AfterChips draws what a contract starts after: "starts first", or "after" and a chip for each contract it starts after,
// met in the ok tone with a check, broken in attention. A chip with a reason has it as its tip.
export function AfterChips({ chips }: { chips: readonly AfterChip[] }): JSX.Element {
  if (chips.length === 0) {
    return (
      <span class="afters">
        <span class="ink-3">starts first</span>
      </span>
    );
  }
  return (
    <span class="afters">
      <span class="ink-3">after</span>
      {chips.map((chip) => (
        <span
          key={chip.id}
          class={chip.met ? "chip after ok" : chip.broken ? "chip after attention" : "chip after"}
          data-after={chip.id}
          title={chip.reason === "" ? undefined : chip.reason}
        >
          {chip.met ? <Icon name="check" /> : <Icon name="after" />}
          {chip.name}
        </span>
      ))}
    </span>
  );
}

// VersionRow is one version as its table draws it: its number, when it was stored, what changed, its words, the steelman
// pass that read it, and whether it is the newest and whether it is the one drawn.
export interface VersionRow {
  version: bigint;
  at: string;
  changedRows: readonly string[];
  words: string;
  pass: Pass;
  newest: boolean;
  drawn: boolean;
}

// VersionsTable draws a contract's versions, newest first: each its number, when, who wrote it (the Director, who writes
// every version), what changed with the ids of the rows it changed, and which steelman pass read it, or that none did. A
// row is a button: pressed, the record draws that version.
export function VersionsTable({ rows, onPick }: { rows: readonly VersionRow[]; onPick: (version: bigint) => void }): JSX.Element {
  return (
    <div class="tbl versions">
      <div class="tr head">
        <span />
        <span>when</span>
        <span>by</span>
        <span>what changed</span>
        <span>steelman</span>
      </div>
      {rows.map((row) => (
        <button
          key={String(row.version)}
          type="button"
          class={row.drawn ? "tr cur" : "tr"}
          aria-current={row.drawn ? "true" : undefined}
          onClick={() => onPick(row.version)}
        >
          <span>
            <span class={row.newest ? "chip new" : "chip"}>{`v${row.version}`}</span>
          </span>
          <span class="id">{row.at}</span>
          <span class="wide">the Director</span>
          <span class="wide">
            {row.changedRows.map((id) => (
              <>
                <IdChip key={id} id={id} />{" "}
              </>
            ))}
            {row.words}
          </span>
          <span class="end full">
            <span class={row.pass === "" ? "chip pass none" : "chip pass"}>
              {row.pass === "" ? <Icon name="warn" /> : <Icon name="steel" />}
              {passWords(row.pass)}
            </span>
          </span>
        </button>
      ))}
    </div>
  );
}
