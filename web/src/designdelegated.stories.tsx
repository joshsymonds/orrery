// The stories of the delegated work: the banner at the top of tide-alerts, with the Director's decisions under his words and
// with none yet; the banner at the top of office-alerts, a contract the Director accepted for him; and Decided for you,
// every decision by kind. Every word is invented (fixtures/design.ts).

import type { Stories } from "./catalog/story";
import * as drawing from "./designdelegated";
import { allSettled, delegation, designOf, ledgerOf, office, proposedAll, questionsOf, recordOf } from "./fixtures/design";
import { create } from "@bufbuild/protobuf";
import { DesignDelegationSchema } from "./gen/orrery/v1/designs_pb";

const noop = () => undefined;

// record is tide-alerts with its questions and ledger, and the delegation given.
function record(withDecisions: boolean) {
  const design = designOf(proposedAll);
  return recordOf(design, {
    stage: { questions: questionsOf({ Q1: {}, Q2: {}, Q3: { answer: "The next two days only", by: "director", reason: "The office plans two days out." }, Q4: {} }), ledger: ledgerOf(allSettled) },
    delegations: [withDecisions ? delegation : create(DesignDelegationSchema, { ...delegation, decisions: [] })],
  });
}

export const DelegatedBanner: Stories = {
  decided: () => <drawing.DelegatedBanner record={record(true)} onDecided={noop} />,
  "nothing-yet": () => <drawing.DelegatedBanner record={record(false)} />,
  contract: () => <drawing.DelegatedBanner record={record(true)} contract={office} onDecided={noop} />,
};

export const DecidedForYou: Stories = {
  "by-kind": () => <drawing.DecidedForYou record={record(true)} onOpenContract={noop} onGo={noop} />,
};
