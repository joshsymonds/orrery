import { Fragment, type JSX } from "preact";

import { contractSlug, ratingTone } from "./contracts";
import { afterChipsOf, type AfterChip, lengthOf, type Stand, standOf } from "./designwords";
import { EpicMark } from "./epicmark";
import { EpicRow, nodeMarkDetail } from "./epicrow";
import type { Contract, ContractsGetResponse } from "./gen/orrery/v1/contracts_pb";
import type { Design, DesignContract, DesignDraft } from "./gen/orrery/v1/designs_pb";
import { Icon } from "./glyphs";
import { Meter } from "./meter";
import { noticeClock } from "./noticewords";
import type { EpicNode } from "./tree";

// DesignCardProps are the design whose contracts the section draws, and the press that opens one of its contracts, by the
// contract's id. contracts are the listed contracts, which give a contract its version and its level of care; gets are
// each contract's Contracts.Get, which say what it leaves the owner and its length; epicOf is the inbox tree's node of an
// epic, by its id, whose mark and row an accepted contract's row draws, read at now; onOpenEpic holds an epic by its id;
// and onSelect is the tree's own press, by a row's key, which the epic's row and its steps take. Absent, a contract draws
// no version or care, and no epic row. The design's drafts draw after its contracts, each as a row being drafted.
export interface DesignCardProps {
  design: Design;
  onOpenContract: (id: string) => void;
  contracts?: readonly Contract[];
  gets?: ReadonlyMap<string, ContractsGetResponse>;
  epicOf?: (id: string) => EpicNode | undefined;
  onOpenEpic?: (id: string) => void;
  onSelect?: (key: string) => void;
  now?: number;
}

// byPosition orders a design's contracts by their place in its start order.
function byPosition(left: DesignContract, right: DesignContract): number {
  if (left.position === right.position) {
    return 0;
  }
  return left.position < right.position ? -1 : 1;
}

// noGets is the empty map of Contracts.Get answers a card given none reads from.
const noGets: ReadonlyMap<string, ContractsGetResponse> = new Map();

// ---------- the order map ----------

// The order map's measures, in the SVG's own units: a node's height, the gaps between columns and rows, and the padding.
const nodeHeight = 44;
const columnGap = 56;
const rowGap = 12;
const pad = 8;

// nodeWidthOf is a node's width: wide enough for the longest name or state it draws, at the small type's width per
// character, and never under the wireframe's 164.
function nodeWidthOf(words: readonly string[]): number {
  const longest = Math.max(0, ...words.map((word) => word.length));
  return Math.max(164, Math.min(320, longest * 7 + 24));
}

// wavesOf is each contract's column in the map: 0 for one that starts first, and one past the latest of what it starts
// after. A line that would close a loop counts as none.
function wavesOf(contracts: readonly DesignContract[]): Map<string, number> {
  const waves = new Map<string, number>();
  const waveOf = (contract: DesignContract, seen: readonly string[]): number => {
    const known = waves.get(contract.id);
    if (known !== undefined) {
      return known;
    }
    if (seen.includes(contract.id)) {
      return 0;
    }
    const before = contract.after
      .map((id) => contracts.find((candidate) => candidate.id === id))
      .filter((candidate): candidate is DesignContract => candidate !== undefined);
    const wave = before.length === 0 ? 0 : 1 + Math.max(...before.map((candidate) => waveOf(candidate, [...seen, contract.id])));
    waves.set(contract.id, wave);
    return wave;
  };
  for (const contract of contracts) {
    waveOf(contract, []);
  }
  return waves;
}

// OrderMap draws the order the contracts can start in (round 8, StartOrder; correction C5): every contract a node in its
// state's colour, left to right by when it can start, each a link to its contract, and a line from each contract to each
// one that starts after it, green once met and dashed in attention when broken. It is read, never edited: the Director
// sets the order. It is drawn at the desk only, and for two contracts or more.
function OrderMap(props: {
  contracts: readonly DesignContract[];
  stands: ReadonlyMap<string, Stand>;
  chips: ReadonlyMap<string, AfterChip[]>;
  onOpen: (id: string) => void;
}): JSX.Element | null {
  const { contracts, stands, chips, onOpen } = props;
  if (contracts.length < 2) {
    return null;
  }
  const waves = wavesOf(contracts);
  const columns: DesignContract[][] = [];
  for (const contract of contracts) {
    const wave = waves.get(contract.id) ?? 0;
    columns[wave] = [...(columns[wave] ?? []), contract];
  }
  const width = nodeWidthOf(contracts.flatMap((contract) => [contractSlug(contract.id), stands.get(contract.id)?.words ?? ""]));
  const rows = Math.max(...columns.map((column) => column.length));
  const height = rows * nodeHeight + (rows - 1) * rowGap + pad * 2;
  const mapWidth = columns.length * width + (columns.length - 1) * columnGap + pad * 2;
  const at = new Map<string, { x: number; y: number }>();
  columns.forEach((column, x) => {
    const top = pad + ((rows - column.length) * (nodeHeight + rowGap)) / 2;
    column.forEach((contract, y) => at.set(contract.id, { x: pad + x * (width + columnGap), y: top + y * (nodeHeight + rowGap) }));
  });
  return (
    <div class="omap-wrap">
      <svg
        class="omap"
        width={mapWidth}
        height={height}
        viewBox={`0 0 ${mapWidth} ${height}`}
        role="img"
        aria-label="the order the contracts start in"
      >
        {contracts.flatMap((contract) =>
          (chips.get(contract.id) ?? []).map((chip) => {
            const from = at.get(chip.id);
            const to = at.get(contract.id);
            if (from === undefined || to === undefined) {
              return null;
            }
            const x1 = from.x + width;
            const y1 = from.y + nodeHeight / 2;
            const x2 = to.x - 6;
            const y2 = to.y + nodeHeight / 2;
            const mid = (x1 + x2) / 2;
            const kind = chip.met ? "edge met" : chip.broken ? "edge broken" : "edge";
            return (
              <g key={`${chip.id}>${contract.id}`} class={kind} data-from={chip.id} data-to={contract.id}>
                <path class="line" d={`M${x1} ${y1}C${mid} ${y1} ${mid} ${y2} ${x2} ${y2}`} />
                <path class="tip" d={`M${x2 - 5} ${y2 - 4}L${x2 + 1} ${y2}L${x2 - 5} ${y2 + 4}`} />
              </g>
            );
          }),
        )}
        {contracts.map((contract) => {
          const place = at.get(contract.id);
          const stand = stands.get(contract.id);
          if (place === undefined || stand === undefined) {
            return null;
          }
          return (
            <g
              key={contract.id}
              class={`node ${stand.node}`}
              role="link"
              tabIndex={0}
              aria-label={`${contractSlug(contract.id)}, ${stand.words}`}
              data-contract={contract.id}
              onClick={() => onOpen(contract.id)}
              onKeyDown={(event) => {
                if (event.key === "Enter") {
                  onOpen(contract.id);
                }
              }}
            >
              <rect x={place.x} y={place.y} width={width} height={nodeHeight} rx={8} />
              <text class="nn" x={place.x + 10} y={place.y + 18}>
                {contractSlug(contract.id)}
              </text>
              <text class="ns" x={place.x + 10} y={place.y + 34}>
                {stand.words}
              </text>
            </g>
          );
        })}
      </svg>
    </div>
  );
}

// ---------- the rows ----------

// AfterChips draws what a contract starts after: "starts first", or "after" and a chip per contract, met (it released)
// with a check in ok, broken (it will not release) in attention. A chip with a reason has it as its tip.
function AfterChips({ chips }: { chips: AfterChip[] }): JSX.Element {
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
          title={chip.reason === "" ? undefined : chip.reason}
        >
          <Icon name={chip.met ? "check" : "after"} />
          {chip.name}
        </span>
      ))}
    </span>
  );
}

// ContractMark draws what leads a contract's row: its document mark in its state's colour before acceptance, and its
// epic's requirement rim after, when the tree holds the epic.
function ContractMark({ stand, epic }: { stand: Stand; epic: EpicNode | undefined }): JSX.Element {
  if (epic !== undefined) {
    return <EpicMark detail={nodeMarkDetail(epic)} size={24} />;
  }
  return (
    <span class={`cmark2 ${stand.node}`}>
      <Icon name="doc" />
    </span>
  );
}

// DraftRow draws a draft, a contract the design's stage is writing and has not yet proposed (round 8's drafting row): its
// document mark in the node's dashed colour, its short id and title, its level of care, and its foot, when it was first
// written and that it is not proposed yet. It has no start-order position. Its starts cell holds chips, what it starts
// after, as a contract's row draws them, and is empty for a draft ordered after nothing, whose order is not said yet. It
// opens its contract as a row does.
function DraftRow({ draft, chips, onOpen }: { draft: DesignDraft; chips: AfterChip[]; onOpen: (id: string) => void }): JSX.Element {
  return (
    <button type="button" class="tr design-contract" data-contract={draft.id} onClick={() => onOpen(draft.id)}>
      <span class="cmark2 draft">
        <Icon name="doc" />
      </span>
      <span class="rq">
        <span class="strong">{contractSlug(draft.id)}</span>
        <span class="ans">{draft.title}</span>
        <span class="l3 ink-3">{`being drafted since ${noticeClock(draft.created)} · not proposed yet`}</span>
      </span>
      <span class="cares">
        {draft.care === "" ? (
          <span class="ink-4">not yet rated</span>
        ) : (
          <span class={`chip care ${ratingTone(draft.care)}`}>{draft.care}</span>
        )}
      </span>
      <span class="wide">{chips.length > 0 && <AfterChips chips={chips} />}</span>
      <span class="end full">
        <span class="pill" data-tone="live">
          being drafted
        </span>
        <Icon name="chevronRight" />
      </span>
    </button>
  );
}

// DesignCard draws a design's contracts (round 8, "Contracts and their epics"): the order map at the desk, then a table
// whose heads are contract, care and starts, a row per contract in start order. Each row opens its contract: its mark, its
// name and version, its title, and what blocks it in attention; its level of care, with the length meter when it is long;
// what it starts after; and its state as a toned pill. A set-aside contract's row is in a quieter ink. After acceptance
// each row heads its epic, whose row hangs under it in a well with its running steps. The design's drafts follow the
// contracts, each a row being drafted.
export function DesignCard(props: DesignCardProps): JSX.Element {
  const { design, onOpenContract, contracts, gets = noGets, epicOf, onOpenEpic, onSelect, now = 0 } = props;
  const ordered = [...design.contracts].sort(byPosition);
  const stands = new Map(ordered.map((contract) => [contract.id, standOf(contract, ordered, gets)]));
  const chips = new Map(ordered.map((contract) => [contract.id, afterChipsOf(contract, ordered, gets)]));
  return (
    <div class="design-card">
      <OrderMap contracts={ordered} stands={stands} chips={chips} onOpen={onOpenContract} />
      <div class="tbl design-contract-table" aria-label="contracts">
        <div class="tr head">
          <span />
          <span>contract</span>
          <span>care</span>
          <span>starts</span>
          <span />
        </div>
        {ordered.map((contract) => {
          const stand = stands.get(contract.id) ?? standOf(contract, ordered, gets);
          const listed = contracts?.find((candidate) => candidate.id === contract.id);
          const epic = contract.epic === "" ? undefined : epicOf?.(contract.epic);
          const length = lengthOf(gets.get(contract.id));
          const care = listed?.care ?? "";
          const classes = ["tr", "design-contract", epic !== undefined && "heads", stand.key === "aside" && "asided"]
            .filter(Boolean)
            .join(" ");
          return (
            <Fragment key={contract.id}>
              <button type="button" class={classes} data-contract={contract.id} onClick={() => onOpenContract(contract.id)}>
                <ContractMark stand={stand} epic={epic} />
                <span class="rq">
                  <span class="strong">
                    {contractSlug(contract.id)}
                    {listed !== undefined && <span class="id">{` v${listed.version}`}</span>}
                  </span>
                  <span class="ans">{contract.title}</span>
                  {stand.blocker !== "" && (
                    <span class="l3 is-attention">
                      <Icon name="question" />
                      {stand.blocker}
                    </span>
                  )}
                </span>
                <span class="cares">
                  {care === "" ? (
                    <span class="ink-4">not yet rated</span>
                  ) : (
                    // The level of care's chip: severe red, serious yellow (the live role), limited plain.
                    <span class={`chip care ${ratingTone(care)}`}>{care}</span>
                  )}
                  {length !== null && length.level !== "ok" && (
                    <span class="lenmeter" title={length.title}>
                      <Meter stat={{ label: "length", value: length.words, level: length.level }} series={5} />
                    </span>
                  )}
                </span>
                <span class="wide">
                  <AfterChips chips={chips.get(contract.id) ?? []} />
                </span>
                <span class="end full">
                  <span class="pill" data-tone={stand.tone}>
                    {stand.words}
                  </span>
                  <Icon name="chevronRight" />
                </span>
              </button>
              {epic !== undefined && (
                <div class="tr-detail under">
                  <div class="owned kidwell" aria-label={`the epic of ${contractSlug(contract.id)}`}>
                    <EpicRow
                      hung={epic}
                      now={now}
                      current={false}
                      onSelect={(key) => (onSelect !== undefined ? onSelect(key) : onOpenEpic?.(epic.listed.id))}
                    />
                  </div>
                </div>
              )}
            </Fragment>
          );
        })}
        {design.drafts.map((draft) => (
          <DraftRow key={draft.id} draft={draft} chips={afterChipsOf(draft, ordered, gets)} onOpen={onOpenContract} />
        ))}
      </div>
    </div>
  );
}
