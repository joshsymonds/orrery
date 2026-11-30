// The Contracts.Get answers of a held design's contracts. The design's page reads, from each, what the contract still leaves
// the owner (its decisions, the design questions it carries, its added rows, an unread step that cannot be undone, a
// revision under way, a refused write) and its length, which neither Designs.Get nor the contracts' list carries.

import { useEffect, useState } from "preact/hooks";

import type { createClients } from "./client";
import type { ContractsGetResponse } from "./gen/orrery/v1/contracts_pb";

// noGets is the map a design with no contract read holds.
const noGets: ReadonlyMap<string, ContractsGetResponse> = new Map();

// readContractGets reads Contracts.Get for each id, together, and resolves the answers by id. A read that fails leaves its
// id out, so the page draws that contract as it does before its answer arrives. It never rejects.
export async function readContractGets(
  clients: ReturnType<typeof createClients>,
  ids: readonly string[],
): Promise<Map<string, ContractsGetResponse>> {
  const answers = await Promise.all(
    ids.map(async (id) => {
      try {
        return [id, await clients.contracts.get({ id })] as const;
      } catch {
        return null;
      }
    }),
  );
  return new Map(answers.filter((answer): answer is readonly [string, ContractsGetResponse] => answer !== null));
}

// useContractGets holds the Contracts.Get answers of the contracts ids names, read again whenever key changes (the
// design's listed entry and each contract's last change), so a decision settled or a contract accepted is read anew. The
// answers of an earlier read stay drawn until the next read answers; a read a later one has overtaken is dropped.
export function useContractGets(
  clients: ReturnType<typeof createClients>,
  ids: readonly string[],
  key: string,
): ReadonlyMap<string, ContractsGetResponse> {
  const [gets, setGets] = useState<ReadonlyMap<string, ContractsGetResponse>>(noGets);
  const joined = ids.join("\n");
  useEffect(() => {
    if (joined === "") {
      setGets(noGets);
      return;
    }
    let current = true;
    void readContractGets(clients, joined.split("\n")).then((answers) => {
      if (current) {
        setGets(answers);
      }
    });
    return () => {
      current = false;
    };
  }, [clients, joined, key]);
  return gets;
}
