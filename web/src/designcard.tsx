import type { JSX } from "preact";

import { contractSlug, ratingTone } from "./contracts";
import { EpicMark } from "./epicmark";
import { epicRowWords, nodeMarkDetail } from "./epicrow";
import type { Contract } from "./gen/orrery/v1/contracts_pb";
import type { Design, DesignContract } from "./gen/orrery/v1/designs_pb";
import { Icon } from "./glyphs";
import type { EpicNode } from "./tree";

// DesignCardProps are the design a held card draws, and the press that holds one of its contracts, by the contract's id.
// contracts are the listed contracts, which give a contract its version and its level of care; epicOf is the inbox tree's
// node of an epic, by its id, whose mark and words a contract's epic line draws, read at now; and onOpenEpic holds an epic,
// by its id. Absent, a contract draws no version or care, and no epic line.
export interface DesignCardProps {
  design: Design;
  onOpenContract: (id: string) => void;
  contracts?: readonly Contract[];
  epicOf?: (id: string) => EpicNode | undefined;
  onOpenEpic?: (id: string) => void;
  now?: number;
}

// byPosition orders a design's contracts by their place in its start order.
function byPosition(left: DesignContract, right: DesignContract): number {
  if (left.position === right.position) {
    return 0;
  }
  return left.position < right.position ? -1 : 1;
}

// stateWords is where a design's contract stands, as its line says it: its epic's phase once it has an epic, and else its
// own state, set_aside reading "set aside".
function stateWords(contract: DesignContract): string {
  if (contract.epicPhase !== "") {
    return contract.epicPhase;
  }
  return contract.state === "set_aside" ? "set aside" : contract.state;
}

// DesignCard draws a design held at the desk as round 8 draws its contracts: its state phrase as the record gives it, then
// its contracts in position order. Each is a block: a head that opens the contract, with its doc mark, its name, its
// version and its level of care; its title; the contracts it starts after, or that it starts first; where it stands; and,
// once it has an epic the tree holds, the epic's line, with its mark, its name and its words, which opens the epic.
export function DesignCard({ design, onOpenContract, contracts, epicOf, onOpenEpic, now = 0 }: DesignCardProps): JSX.Element {
  const ordered = [...design.contracts].sort(byPosition);
  return (
    <div class="design-card">
      <p class="design-card-state">{design.state}</p>
      <ol class="design-card-contracts" aria-label="contracts">
        {ordered.map((contract) => {
          const listed = contracts?.find((candidate) => candidate.id === contract.id);
          const epic = contract.epic === "" ? undefined : epicOf?.(contract.epic);
          const words = epic === undefined ? undefined : epicRowWords(epic, now);
          return (
            <li key={contract.id} class="design-contract" data-contract={contract.id}>
              <button type="button" class="design-card-contract" onClick={() => onOpenContract(contract.id)}>
                <Icon name="doc" />
                <span class="design-card-slug">{contractSlug(contract.id)}</span>
                {listed !== undefined && <span class="design-card-version">{`v${listed.version}`}</span>}
                {listed !== undefined && listed.care !== "" && (
                  <span class={`design-card-care tone-${ratingTone(listed.care) || "quiet"}`}>{listed.care}</span>
                )}
              </button>
              <p class="design-card-title">{contract.title}</p>
              <p class="design-card-meta">
                {contract.after.length === 0 ? (
                  <span class="design-card-after">starts first</span>
                ) : (
                  <span class="design-card-after">
                    after
                    {contract.after.map((id) => (
                      <span key={id} class="design-card-chip">
                        {contractSlug(id)}
                      </span>
                    ))}
                  </span>
                )}
                <span class="design-card-contract-state">{stateWords(contract)}</span>
              </p>
              {epic !== undefined && words !== undefined && (
                <button type="button" class="design-card-epic" onClick={() => onOpenEpic?.(epic.listed.id)}>
                  <EpicMark detail={nodeMarkDetail(epic)} size={24} />
                  <span class="design-card-epic-name">{epic.listed.slug}</span>
                  <span class="design-card-epic-words">
                    {[words.words, words.count].filter((part) => part !== "").join(" · ")}
                  </span>
                </button>
              )}
            </li>
          );
        })}
      </ol>
    </div>
  );
}
