// The stories of DesignPage: the invented design tide-alerts at each moment round 8 draws: research running, its questions
// out, the approaches compared, the steelman running and returned, closure ready with every contract proposed, the epics
// building, the decisions delegated, its conversation ended, and the record loading, unreadable or without a stage.
// Every name, word and time here is invented (fixtures/design.ts).

import type { Stories } from "./catalog/story";
import * as drawing from "./designpage";
import { at, liveEpoch } from "./fixtures/clock";
import {
  acceptedAll,
  allSettled,
  approaches,
  chosen,
  closureStep,
  delegation,
  designOf,
  directorOnly,
  discoveryStep,
  listedContracts,
  ledgerOf,
  logLines,
  proposedAll,
  proposedGets,
  questionsOf,
  recordOf,
  researchSteps,
} from "./fixtures/design";

const noop = async () => {};
const noopOpen = () => undefined;
const now = Date.parse(liveEpoch) / 1000;

// conversation is the door to the conversation that works the design, running or ended two days ago.
function conversation(ended: boolean): drawing.DesignConversation {
  return {
    label: "tidepool · Why a pilot saw yesterday’s tide table",
    endedAt: ended ? Number(at("@-2d 15:10")) : null,
    onOpen: noopOpen,
  };
}

// allAsked are the four questions, open; settled has three settled and Q3 open; all are every one settled.
const allAsked = questionsOf({ Q1: {}, Q2: {}, Q3: {}, Q4: {} });
const settled = questionsOf({
  Q1: { answer: "As guessed", at: "@13:19" },
  Q2: { answer: "The office and the pilots on shift", by: "conversation", words: "Office and the pilots on shift.", at: "@13:20" },
  Q3: {},
  Q4: { answer: "Let the research decide", by: "conversation", words: "However many.", at: "@13:21" },
});
const all = questionsOf({
  Q1: { answer: "As guessed", at: "@13:19" },
  Q2: { answer: "The office and the pilots on shift", at: "@13:20" },
  Q3: { answer: "The next two days only", by: "conversation", words: "Two days then.", at: "@15:06" },
  Q4: { answer: "Let the research decide", at: "@13:21" },
});
const research = Object.values(researchSteps).filter((step) => step.step !== "step-volume");
const back = research.filter((step) => step.status !== "running");
const fullLog = [logLines.started, logLines.asked, logLines.answered1, logLines.q3Asked, logLines.q3Answered, logLines.approach, logLines.discovery, logLines.disposed, logLines.closure, logLines.proposed];

export const DesignPage: Stories = {
  // research is research running by itself with its questions out: Research stays current.
  research: () => {
    const design = designOf();
    return (
      <drawing.DesignPage
        design={design}
        get={recordOf(design, { stage: { steps: research, questions: allAsked }, log: [logLines.started, logLines.asked] })}
        error=""
        now={now}
        conversation={conversation(false)}
        onOpenContract={noopOpen}
        onAnswer={noop}
      />
    );
  },
  // questions is the research back and three questions settled, Q3 answered back in its thread.
  questions: () => {
    const design = designOf();
    return (
      <drawing.DesignPage
        design={design}
        get={recordOf(design, {
          stage: { steps: back, questions: settled },
          log: [logLines.started, logLines.asked, logLines.answered1, logLines.q3Asked, logLines.q3Answered],
        })}
        error=""
        now={now}
        conversation={conversation(false)}
        onOpenContract={noopOpen}
        onAnswer={noop}
      />
    );
  },
  // approaches is three approaches compared, the first recommended, none chosen yet.
  approaches: () => {
    const design = designOf();
    return (
      <drawing.DesignPage
        design={design}
        get={recordOf(design, { stage: { steps: back, questions: settled }, approaches, log: [logLines.started, logLines.asked] })}
        error=""
        now={now}
        onOpenContract={noopOpen}
        onAnswer={noop}
      />
    );
  },
  // steelman-running is discovery reading the drafts, with the approach chosen.
  "steelman-running": () => {
    const design = designOf();
    return (
      <drawing.DesignPage
        design={design}
        get={recordOf(design, {
          stage: { steps: [...back, discoveryStep(null)], questions: all },
          approaches,
          choice: chosen,
          log: [logLines.started, logLines.approach, logLines.discovery],
        })}
        error=""
        now={now}
        onOpenContract={noopOpen}
        onAnswer={noop}
      />
    );
  },
  // steelman-returned is discovery back with six findings: four the Director settled, two waiting on the owner.
  "steelman-returned": () => {
    const design = designOf();
    return (
      <drawing.DesignPage
        design={design}
        get={recordOf(design, {
          stage: { steps: [...back, discoveryStep("NEEDS_DECISION")], questions: all, ledger: ledgerOf(directorOnly), discoveryCounted: true },
          approaches,
          choice: chosen,
          log: [logLines.started, logLines.approach, logLines.discovery, logLines.disposed],
        })}
        error=""
        now={now}
        onOpenContract={noopOpen}
        onAnswer={noop}
        onAbout={noopOpen}
      />
    );
  },
  // proposed is closure back ready and every contract proposed, each with what it leaves the owner.
  proposed: () => {
    const design = designOf(proposedAll);
    return (
      <drawing.DesignPage
        design={design}
        get={recordOf(design, {
          stage: {
            steps: [...back, discoveryStep("NEEDS_DECISION"), closureStep("READY", [{ id: "S1", word: "satisfied", note: "R2 compares the hash." }])],
            questions: all,
            ledger: ledgerOf(allSettled),
            frozen: true,
            discoveryCounted: true,
            closureCounted: true,
          },
          approaches,
          choice: chosen,
          log: fullLog,
        })}
        error=""
        now={now}
        contractGets={proposedGets()}
        card={{ contracts: listedContracts() }}
        conversation={conversation(false)}
        onOpenContract={noopOpen}
        onAnswer={noop}
      />
    );
  },
  // epics is every contract accepted, one released, two building and one waiting its turn: the log folds.
  epics: () => {
    const design = designOf(acceptedAll(["released", "built", "accepted", "held"]));
    return (
      <drawing.DesignPage
        design={design}
        get={recordOf(design, {
          stage: { steps: [...back, discoveryStep("READY")], questions: all, discoveryCounted: true, closureSkipped: true, frozen: true },
          approaches,
          choice: chosen,
          log: [...fullLog, logLines.accepted],
        })}
        error=""
        now={now}
        onOpenContract={noopOpen}
        onAnswer={noop}
      />
    );
  },
  // delegated is the decisions handed to the Director: its banner heads the page, and Decided for you lists them.
  delegated: () => {
    const design = designOf(proposedAll);
    return (
      <drawing.DesignPage
        design={design}
        get={recordOf(design, {
          stage: { steps: back, questions: all, ledger: ledgerOf(allSettled), discoveryCounted: true },
          delegations: [delegation],
          log: [logLines.delegated],
        })}
        error=""
        now={now}
        contractGets={proposedGets()}
        card={{ contracts: listedContracts() }}
        onOpenContract={noopOpen}
        onAnswer={noop}
      />
    );
  },
  // ended is the conversation that worked the design ended two days ago, with the design still open.
  ended: () => {
    const design = designOf(proposedAll);
    return (
      <drawing.DesignPage
        design={design}
        get={recordOf(design, { stage: { steps: back, questions: all }, log: [logLines.proposed] })}
        error=""
        now={now}
        contractGets={proposedGets()}
        card={{ contracts: listedContracts() }}
        conversation={conversation(true)}
        onContinue={noop}
        onOpenContract={noopOpen}
        onAnswer={noop}
      />
    );
  },
  // no-stage is a record served with no stage: a line in the strip's place, and the log.
  "no-stage": () => {
    const design = designOf();
    return (
      <drawing.DesignPage
        design={design}
        get={recordOf(design, { stage: undefined, log: [logLines.started] })}
        error=""
        onOpenContract={noopOpen}
        onAnswer={noop}
      />
    );
  },
  // loading is the record not read yet: the loading line alone.
  loading: () => <drawing.DesignPage design={designOf()} get={null} error="" onOpenContract={noopOpen} onAnswer={noop} />,
  // unavailable is a read that failed: the sentence, and Try again.
  unavailable: () => (
    <drawing.DesignPage
      design={designOf()}
      get={null}
      error="The server could not read this design."
      onRetry={noopOpen}
      onOpenContract={noopOpen}
      onAnswer={noop}
    />
  ),
};
