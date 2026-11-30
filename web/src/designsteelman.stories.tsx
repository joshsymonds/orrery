// The stories of DesignSteelman: a design's steelman while discovery runs; discovery back with its findings, four settled by
// the Director and two waiting on the owner; every finding settled and closure back ready, the ledger frozen; closure
// still open on one finding; a change that raised a concern; closure skipped; and discovery come back blocked and failed.
// Every name and word is invented (fixtures/design.ts).

import { create, type MessageInitShape } from "@bufbuild/protobuf";

import type { Stories } from "./catalog/story";
import { DesignSteelman as Steelman } from "./designsteelman";
import { liveEpoch } from "./fixtures/clock";
import { allSettled, closureStep, directorOnly, discoveryStep, ledgerOf, logLines } from "./fixtures/design";
import { DesignStageSchema, RecordMakerSchema, type DesignStage } from "./gen/orrery/v1/designs_pb";

const now = Date.parse(liveEpoch) / 1000;
const noop = () => undefined;
const log = [logLines.discovery, logLines.disposed, logLines.closure];

// stage is the design's stage with the parts given.
function stage(init: MessageInitShape<typeof DesignStageSchema>): DesignStage {
  return create(DesignStageSchema, init);
}

// concern is a concern closure raised about a revision, adopted by the Director.
const concern = {
  id: "C1",
  contract: "R2",
  origin: "closure",
  impact: "Sending a missed change late makes one alert per missed table when the watcher starts.",
  disposition: "adopted",
  maker: create(RecordMakerSchema, { kind: "conversation", reason: "It needs only the text changed." }),
};

// concernReturned is closure's return of that concern: its evidence and the smallest change it gives, which the ledger does not hold.
const concernReturned = {
  id: "C1",
  contract: "R2",
  text: concern.impact,
  evidence: "push/send.go:31 sends each missed change as the watcher starts",
  change: "Send a missed change late and marked late, once, when the watcher starts.",
};

export const DesignSteelman: Stories = {
  running: () => <Steelman stage={stage({ steps: [discoveryStep(null)] })} log={log} now={now} />,
  returned: () => (
    <Steelman
      stage={stage({ steps: [discoveryStep("NEEDS_DECISION")], ledger: ledgerOf(directorOnly), discoveryCounted: true })}
      log={log}
      now={now}
      onAbout={noop}
    />
  ),
  closed: () => (
    <Steelman
      stage={stage({
        steps: [discoveryStep("NEEDS_DECISION"), closureStep("READY", [{ id: "S1", word: "satisfied", note: "R2 compares the hash." }])],
        ledger: ledgerOf(Object.fromEntries(Object.entries(allSettled).map(([id, settle]) => [id, { ...settle, closure: "satisfied" }]))),
        frozen: true,
        discoveryCounted: true,
        closureCounted: true,
      })}
      log={log}
      now={now}
    />
  ),
  "still-open": () => (
    <Steelman
      stage={stage({
        steps: [discoveryStep("NEEDS_DECISION"), closureStep("STILL_OPEN", [{ id: "S3", word: "not_satisfied", note: "R3 still runs ./pilotpush." }])],
        ledger: ledgerOf({ ...allSettled, S3: { ...allSettled.S3, closure: "not_satisfied", note: "R3 still runs ./pilotpush." } }),
        frozen: true,
        discoveryCounted: true,
        closureCounted: true,
      })}
      log={log}
      now={now}
    />
  ),
  concern: () => (
    <Steelman
      stage={stage({
        steps: [discoveryStep("NEEDS_DECISION"), closureStep("CHANGE_INDUCED_CONCERN", [], [concernReturned])],
        ledger: ledgerOf(allSettled, [concern]),
        frozen: true,
        discoveryCounted: true,
        closureCounted: true,
      })}
      log={log}
      now={now}
    />
  ),
  skipped: () => (
    <Steelman
      stage={stage({ steps: [discoveryStep("REVISE")], ledger: ledgerOf(directorOnly), frozen: true, closureSkipped: true, discoveryCounted: true })}
      log={[logLines.discovery, logLines.skipped]}
      now={now}
    />
  ),
  blocked: () => <Steelman stage={stage({ steps: [discoveryStep("BLOCKED")] })} log={log} now={now} />,
  failed: () => <Steelman stage={stage({ steps: [discoveryStep("")] })} log={log} now={now} />,
};
