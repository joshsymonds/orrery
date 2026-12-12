import { create } from "@bufbuild/protobuf";
import { createClient, createRouterTransport } from "@connectrpc/connect";
import { useState } from "preact/hooks";

import type { Stories } from "./catalog/story";
import {
  ChangeAgreement as Agreement,
  DeliveryWork as Work,
  DesignDelivery as Progress,
  type ExceptionChoice,
  ReadError as Failure,
} from "./delivery";
import { Delivery, type DeliveryRecord, DeliveryRecordSchema } from "./gen/orrery/v1/delivery_pb";

const contract = "tidepool/office-alerts";
const change = "tidepool/dispatch";
const ignore = () => {};
const terms = (timing: string) => JSON.stringify({ requirements: [{ id: "R1", text: "Notify the office", timing }] });

// One agreement across two repositories. The published event is shared; only dispatch changed in the second Plan.
function example(state: "proposed" | "awaiting_owner" | "fulfilled"): DeliveryRecord {
  const proposed = state === "proposed";
  const asking = state === "awaiting_owner";
  const shipped = state === "fulfilled";
  return create(DeliveryRecordSchema, {
    contract, design: "tidepool/notifications", title: "Office alerts", state,
    version: 2n, ownerVersion: proposed ? 0n : 1n, acceptedPlan: proposed ? 0n : 1n,
    ownerBody: proposed ? "" : terms("Within one minute"), body: terms("Before the next tide report"),
    plan: {
      version: 2n, revision: 2n, reason: "Publish the event type before the dispatcher consumes it.",
      changes: [
        {
          id: "tables/event", title: "Publish table changes", repository: "tables", owns: ["R1"],
          phase: proposed ? "" : "released", releasedRevision: proposed ? "" : "e43cb4",
          authorizedVersion: proposed ? 0n : 1n, authorizedPlan: proposed ? 0n : 1n,
        },
        {
          id: change, title: "Dispatch office alerts", repository: "tidepool", contributes: ["R1"],
          after: [{ change: "tables/event", reason: "Imports the published event type" }],
          phase: proposed ? "" : shipped ? "released" : "building", releasedRevision: shipped ? "f301bd" : "",
        },
      ],
    },
    openItems: proposed ? [{ kind: "question", ref: "Q3", text: "Should weekends count?" }] : [],
    pendingSeq: asking ? 3n : 0n,
    pendingBody: asking ? terms("During office hours only") : "",
    judgment: shipped ? "The deployed services delivered a single alert for one changed table." : "",
    requirements: [{
      id: "R1", claim: "Notify the office", owner: "tables/event", contributors: [change],
      conclusion: "A changed table reaches the office before the next tide report.",
      verdict: shipped ? { verdict: "holds", runs: ["dispatch-42"], reason: "The office confirmed receipt." } : undefined,
      evidence: shipped ? [{
        run: "dispatch-42", change, task: "T2", requirement: "R1", version: 2n, plan: 2n,
        revision: "f301bd", verdict: "holds", applicable: true, phase: "green",
      }] : [],
    }],
    decisions: proposed ? [] : [
      { action: "begin", actor: "owner", version: 1n, plan: 1n, at: 1700000000n, reason: "Build office alerts." },
      {
        action: "revise", actor: "director", version: 2n, plan: 2n, at: 1700000300n, changedRows: ["R1"],
        reason: "Match the table update schedule.",
      },
      asking
        ? { action: "ask", actor: "orchestrator", version: 2n, plan: 2n, at: 1700000400n, reason: "Keep notifying after the office closes?" }
        : { action: "judge", actor: "judge", version: 2n, plan: 2n, at: 1700000400n, reason: "Receipt verified.", snapshot: "receipt-42" },
    ],
  });
}

function clientFor(record: DeliveryRecord) {
  return createClient(Delivery, createRouterTransport((router) => {
    router.service(Delivery, {
      get: (request) => {
        if (request.plan !== 1n) return { record };
        return { record: create(DeliveryRecordSchema, {
          contract, version: 1n, body: record.ownerBody,
          plan: { revision: 1n, version: 1n, changes: [{ id: "tables/event", title: "Publish table changes" }] },
        }) };
      },
    });
  }));
}

const pending = example("awaiting_owner");
const fulfilled = example("fulfilled");
const proposed = example("proposed");

function WorkExample({ record }: { record: DeliveryRecord }) {
  const [exceptions, setExceptions] = useState<ExceptionChoice>({ checked: [], reason: "" });
  return (
    <Work
      client={clientFor(record)} record={record} versions={[]} exceptions={exceptions}
      onExceptions={(checked, reason) => setExceptions({ checked, reason })}
      ready={record.openItems.every((item) => exceptions.checked.includes(item.ref)) && !!exceptions.reason.trim()}
      onChange={ignore} onDesign={ignore} disabled={false} decide={ignore} reload={ignore}
      start={record === proposed ? ignore : undefined}
      load={async () => ({ data: new TextEncoder().encode("Office receipt confirmed."), mediaType: "text/plain" })}
    />
  );
}

export const ChangeAgreement: Stories = {
  authorized: () => <Agreement client={clientFor(fulfilled)} change="tables/event" onContract={ignore} onDesign={ignore} />,
};

export const DesignDelivery: Stories = {
  "awaiting-owner": () => <Progress client={clientFor(pending)} contract={contract} onContract={ignore} onChange={ignore} />,
  fulfilled: () => <Progress client={clientFor(fulfilled)} contract={contract} onContract={ignore} onChange={ignore} />,
};

export const DeliveryWork: Stories = {
  proposed: () => <WorkExample record={proposed} />,
  "awaiting-owner": () => <WorkExample record={pending} />,
  fulfilled: () => <WorkExample record={fulfilled} />,
};

export const ReadError: Stories = {
  unavailable: () => <Failure error="The agreement could not be read." reload={ignore} />,
};
