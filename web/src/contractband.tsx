// ContractBand: the band under a held contract's head (round 8, contract.js contractBand). Its pin names the design the
// contract belongs to, where the design's contracts stand and what waits on the owner, and opens the design; under it a
// strip holds one chip per contract of the design, in start order, with the one held marked, so the next is one press
// away. After acceptance a chip leads with its epic's rim.

import type { JSX } from "preact";
import { useEffect, useState } from "preact/hooks";

import type { createClients } from "./client";
import { ContractGlyph } from "./contractglyphs";
import { byPosition, type ChipState, chipStateOf, contractSlug, designWordsOf } from "./contracts";
import { EpicMark } from "./epicmark";
import type { MarkDetail } from "./epicrow";
import type { ContractsGetResponse } from "./gen/orrery/v1/contracts_pb";
import type { Design } from "./gen/orrery/v1/designs_pb";
import { Icon } from "./glyphs";

export interface ContractBandProps {
  design: Design;
  // current is the id of the contract held, whose chip is marked.
  current: string;
  // clients reads each proposed contract of the design, whose chip says whether it is ready, revised or refused.
  clients: Pick<ReturnType<typeof createClients>, "contracts">;
  // stamp changes when the design's contracts change, and the band reads its proposed contracts again.
  stamp?: string;
  // epicMarkOf is the detail an epic's rim reads, by the epic's id, or undefined when none is held.
  epicMarkOf?: (epic: string) => MarkDetail | undefined;
  onOpenDesign: () => void;
  onOpenContract: (id: string) => void;
}

// noMark is the rim of an epic whose detail is not held: no requirements, which the mark draws as its planned ring.
const noMark: MarkDetail = { requirements: [], centre: "" };

// ContractBand draws the band. Each proposed contract of the design is read once with Contracts.Get, and again when the
// stamp changes; until its read answers, or when it fails, its chip says proposed. A press on the pin calls
// onOpenDesign, and a press on another contract's chip calls onOpenContract with its id; the held contract's chip is
// marked current and opens nothing.
export function ContractBand(props: ContractBandProps): JSX.Element {
  const { design, current, clients, stamp, epicMarkOf, onOpenDesign, onOpenContract } = props;
  const [gets, setGets] = useState<ReadonlyMap<string, ContractsGetResponse>>(() => new Map());
  const proposed = design.contracts.filter((contract) => contract.state === "proposed").map((contract) => contract.id);
  const proposedKey = proposed.join(" ");

  useEffect(() => {
    let live = true;
    for (const id of proposedKey === "" ? [] : proposedKey.split(" ")) {
      void clients.contracts.get({ id }).then(
        (get) => {
          if (live) {
            setGets((previous) => new Map(previous).set(id, get));
          }
        },
        () => undefined,
      );
    }
    return () => {
      live = false;
    };
  }, [proposedKey, stamp, clients]);

  const ordered = [...design.contracts].sort(byPosition);
  const states = new Map<string, ChipState>(
    ordered.map((contract) => [contract.id, chipStateOf(contract, design, gets.get(contract.id))]),
  );
  const { words, blocker } = designWordsOf(design, states);

  return (
    <div class="contract-band">
      <button type="button" class="epic-pin" onClick={() => onOpenDesign()}>
        <ContractGlyph name="design" />
        <span class="slug">{contractSlug(design.id)}</span>
        {words !== "" && <span class="words">{words}</span>}
        {blocker !== "" && <span class="blocker">{blocker}</span>}
        <span class="end">
          <span>open the design</span>
          <Icon name="chevronRight" />
        </span>
      </button>
      <nav class="tstrip" aria-label="this design’s contracts">
        {ordered.map((contract) => {
          const state = states.get(contract.id) ?? { word: contract.state, tone: "" };
          const here = contract.id === current;
          const epic = contract.epic === "" ? undefined : (epicMarkOf?.(contract.epic) ?? noMark);
          return (
            <button
              key={contract.id}
              type="button"
              class={here ? "tchip cchip cur" : "tchip cchip"}
              aria-current={here ? "page" : undefined}
              data-contract={contract.id}
              onClick={() => {
                if (!here) {
                  onOpenContract(contract.id);
                }
              }}
            >
              {epic !== undefined && <EpicMark detail={epic} size={24} />}
              <span class="nm">{contractSlug(contract.id)}</span>
              <span class="st" data-tone={state.tone === "" ? undefined : state.tone}>
                {state.word}
              </span>
            </button>
          );
        })}
      </nav>
    </div>
  );
}
