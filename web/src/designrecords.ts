import { toJsonString } from "@bufbuild/protobuf";

import type { Conversation } from "./conversation";
import type { createClients } from "./client";
import { type Design, DesignSchema, type DesignsGetResponse } from "./gen/orrery/v1/designs_pb";
import type { Row } from "./rows";

// A fulfilled agreement, or a historical design fully shipped or set aside, asks nothing of the owner.
const finishedStates: ReadonlySet<string> = new Set(["released", "set aside", "fulfilled"]);

// recordsHeld is the response of each design record that holds one, by the design's id: the records the tree draws a
// design's running steps and open questions from. A record that holds an error is left out.
export function recordsHeld(records: ReadonlyMap<string, DesignRecord>): Map<string, DesignsGetResponse> {
  const held = new Map<string, DesignsGetResponse>();
  for (const [id, record] of records) {
    if (record.get !== null) {
      held.set(id, record.get);
    }
  }
  return held;
}

// A listing is an immutable protobuf from one poll, shared by every pane.
// Serialize it once, and let it go when that answer is no longer referenced.
const listings = new WeakMap<Design, string>();
export function designListing(design: Design): string {
  let listing = listings.get(design);
  if (listing === undefined) {
    listing = toJsonString(DesignSchema, design);
    listings.set(design, listing);
  }
  return listing;
}

// designReadKey is the key a design's record is read again on: its listing as Designs.List gives it, and when the row of its
// conversation last changed. A new step, a step's end, a question asked or answered each reaches the design's conversation,
// so its row changes then; a change of a contract or an epic changes the listing.
export function designReadKey(design: Design, rows: readonly Row[]): string {
  const row = rows.find((candidate) => candidate.archiveId !== "" && candidate.archiveId === design.conversation);
  return `${designListing(design)}|${row?.changed ?? 0}`;
}

// designReadKeys gives, for each design that is not finished, its id and the key its record is read again on, in the
// designs' order: the designs the tree reads.
export function designReadKeys(designs: readonly Design[], rows: readonly Row[]): [string, string][] {
  return designs
    .filter((design) => !finishedStates.has(design.state))
    .map((design) => [design.id, designReadKey(design, rows)]);
}

// designUnavailable is the message a design's record keeps when its Designs.Get fails. It never carries server text.
const designUnavailable = "The server could not read this design.";

// DesignRecord is the newest answer to Designs.Get for one design: its response, or the fixed error its read failed with.
// get is null while the record holds an error.
export interface DesignRecord {
  get: DesignsGetResponse | null;
  error: string;
}

// readDesign asks Designs.Get for the design id and resolves its record: the response, or the fixed error when the call
// fails. It never rejects.
async function readDesign(clients: ReturnType<typeof createClients>, id: string): Promise<DesignRecord> {
  try {
    return { get: await clients.designs.get({ id }), error: "" };
  } catch {
    return { get: null, error: designUnavailable };
  }
}

// designCountsOf counts, for each design, the design items the conversations given hold that name it, and a conversation
// that is not drawn is given as null. App reads the record of each design a drawn conversation names, and reads it again
// when that count moves, which is when a new design item for it arrives.
export function designCountsOf(conversations: ReadonlyArray<Conversation | null>): Map<string, number> {
  const counts = new Map<string, number>();
  for (const conversation of conversations) {
    for (const item of conversation?.items ?? []) {
      const design = item.kind === "design" ? (item.design?.design ?? "") : "";
      if (design !== "") {
        counts.set(design, (counts.get(design) ?? 0) + 1);
      }
    }
  }
  return counts;
}

// designRefetch returns the refetch of a design by its id: it reads Designs.Get with clients.designs and hands the record it
// resolves to keep, whether that is the response or the error. A read that a later read of the same id has overtaken is
// dropped when it answers, so the newest read of each id is the one kept, whatever order the answers come in.
export function designRefetch(
  clients: ReturnType<typeof createClients>,
  keep: (id: string, record: DesignRecord) => void,
): (id: string) => Promise<void> {
  const started = new Map<string, number>();
  return async (id) => {
    const read = (started.get(id) ?? 0) + 1;
    started.set(id, read);
    const record = await readDesign(clients, id);
    if (started.get(id) === read) {
      keep(id, record);
    }
  };
}
