import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import type { JSX } from "preact";
import { useEffect, useRef, useState } from "preact/hooks";

import type { createClients } from "./client";
import {
  type AdditionDecision,
  type AdditionKeeping,
  ContractBody,
  type ContractDesign,
  type DecisionAnswering,
  type DocMarks,
  type Pending,
} from "./contract";
import { ContractFoot, type FootState } from "./contractfoot";
import { DecisionLine, VersionsTable } from "./contractline";
import {
  acceptable,
  acceptStep,
  afterChipsOf,
  asideSentence,
  changeMark,
  chipStateOf,
  concernedRows,
  contractSlug,
  leftOf,
  leftWords,
  newestVersion,
  passOf,
  recordWords,
  refusalsOf,
  reopenedOf,
  type RowAbout,
  writeMark,
} from "./contracts";
import { DeliveryWork, type ExceptionChoice, proposalChoices, ReadError, useDelivery } from "./delivery";
import type { LoadArtifact } from "./evidence";
import { type ContractWorkEpic, ContractWork } from "./contractwork";
import {
  type ContractDecision,
  ContractsAnswerRequestSchema,
  type ContractRowWrite,
  type ContractsGetResponse,
} from "./gen/orrery/v1/contracts_pb";
import type { Design } from "./gen/orrery/v1/designs_pb";
import type { EpicContract, EpicRequirement, EpicsGetResponse } from "./gen/orrery/v1/epics_pb";
import type { QuestionAnswer } from "./questionthread";
import { clock } from "./reader";

// ContractEpic is the epic made from an accepted contract, as the inbox's tree holds it: where it stands in its row's
// words, and its detail, which the work reads its requirements' states and runs and its tasks' cells from.
export interface ContractEpic {
  words: string;
  detail?: EpicsGetResponse;
}

// ContractRecordProps are what the contract panel gives the record of one contract: its id, the client that reads and
// settles it, the writer's name for a session, and what the page allows the record to do.
export interface ContractRecordProps {
  id: string;
  // clients reads and settles the contract. outbox is the outbox a decision's answer goes through: a record that only
  // reads a contract may be drawn without one, and a press to answer in a record drawn without one is refused.
  clients: Pick<ReturnType<typeof createClients>, "contracts"> &
    Partial<Pick<ReturnType<typeof createClients>, "outbox" | "delivery">>;
  deliveryStamp?: unknown;
  onOpenDesign?: (id: string) => void;
  loadArtifact?: LoadArtifact;
  writer: (session: string) => string;
  hasEpic: boolean;
  live: boolean;
  // narrow draws the set-aside form as a sheet, as the phone does.
  narrow?: boolean;
  // stamp changes when something the record reads may have changed elsewhere, such as a question it carries answered in
  // its design, and the record reads the contract again.
  stamp?: string;
  onAbout?: (about: RowAbout) => void;
  // aboutId is the name of the row the dock's About names, whose control the record draws lit.
  aboutId?: string;
  onChanged?: () => void;
  onTalk?: () => void;
  // onOpenEpic opens the contract's epic, which the record links once the contract is accepted and has one.
  onOpenEpic?: (id: string) => void;
  // onOpenWriter opens the conversation that wrote the contract.
  onOpenWriter?: () => void;
  // design is the design the contract belongs to, from its record: the questions of it that concern this contract draw
  // with its decisions, and its steps and delegations word the record.
  design?: ContractDesign;
  // listed is the design as the designs list holds it, which gives the contract's start order and its successors.
  listed?: Design;
  // epic is the contract's epic, once it has one.
  epic?: ContractEpic;
  // now is the time, in unix seconds, a held requirement's wait reads.
  now?: number;
  // onView is told each Get the record reads and draws, so a held card's head can say where the contract stands from the
  // same read (round 8, recordTitle).
  onView?: (get: ContractsGetResponse) => void;
}

// Body is what the record draws as the document: a stored version, or the working copy the Director is writing.
interface Body {
  contract: EpicContract;
  requirements: EpicRequirement[];
  decisions: ContractDecision[];
  version: bigint;
  working: boolean;
}

// notProposed is what the record says when the server holds no proposed version of the contract yet.
const notProposed = "Not proposed yet. The Director is still drafting it; it can be read here once it is proposed.";

// newerOf is the newer version Accept found, as the foot names it: the version read and the newest.
interface Newer {
  read: bigint;
  newest: bigint;
}

// bodiesOf is the bodies a Get can draw: each stored version that holds its contract, oldest first, and the working copy
// when it holds its contract.
function bodiesOf(get: ContractsGetResponse): { versions: Body[]; working: Body | undefined } {
  const versions = get.versions.flatMap((version): Body[] =>
    version.contract === undefined
      ? []
      : [
          {
            contract: version.contract,
            requirements: version.requirements,
            decisions: version.decisions,
            version: version.version,
            working: false,
          },
        ],
  );
  const copy = get.working;
  const working =
    copy?.contract === undefined
      ? undefined
      : {
          contract: copy.contract,
          requirements: copy.requirements,
          decisions: copy.decisions,
          version: copy.version,
          working: true,
        };
  return { versions, working };
}

// concerning is the design with only the questions that concern the contract id: the ones that name it, and the open
// ones of the whole design, which name no contract and which the server leaves on every contract until they are answered.
// A question of the whole design once answered is the design's, and is not drawn on each contract.
function concerning(design: ContractDesign, id: string): ContractDesign {
  return {
    ...design,
    questions: design.questions.filter(
      (question) => question.contract === id || (question.contract === "" && question.answered === 0n),
    ),
  };
}

// rowIds are the ids of a body's failures, requirements, premises and decisions.
function rowIds(body: Body): string[] {
  return [
    ...body.contract.failures.map((failure) => failure.id),
    ...body.requirements.map((requirement) => requirement.id),
    ...body.contract.premises.map((premise) => premise.id),
    ...body.decisions.map((decision) => decision.id),
  ];
}

// withRemoved is the working copy with the rows of the newest version it drops put back, so the document shows them
// being removed.
function withRemoved(working: Body, newest: Body, removed: ReadonlySet<string>): Body {
  const failures = [
    ...working.contract.failures,
    ...newest.contract.failures.filter((failure) => removed.has(failure.id)),
  ];
  const premises = [
    ...working.contract.premises,
    ...newest.contract.premises.filter((premise) => removed.has(premise.id)),
  ];
  return {
    ...working,
    contract: { ...working.contract, failures, premises },
    requirements: [...working.requirements, ...newest.requirements.filter((requirement) => removed.has(requirement.id))],
    decisions: [...working.decisions, ...newest.decisions.filter((decision) => removed.has(decision.id))],
  };
}

// pendingOf is what the Director is doing to each row while it writes the working copy over the newest version: the rows
// the copy changed are being revised, the rows only the copy has are being written, and the rows only the newest has
// are being removed.
function pendingOf(working: Body, newest: Body | undefined, changed: readonly string[]): Map<string, Pending> {
  const pending = new Map<string, Pending>();
  const before = new Set(newest === undefined ? [] : rowIds(newest));
  const after = new Set(rowIds(working));
  for (const id of after) {
    if (!before.has(id) && newest !== undefined) {
      pending.set(id, "adding");
    } else if (changed.includes(id)) {
      pending.set(id, "changing");
    }
  }
  for (const id of before) {
    if (!after.has(id)) {
      pending.set(id, "removing");
    }
  }
  return pending;
}

// decisionsOfAdditions is what the record holds of each addition of a version, which has count additions. It reads the
// row writes made at the version's number: an addition's newest write on its row A<n>, kept or struck, with who made it,
// and for a struck addition the removals that name it. An addition with no such write is open, and undefined.
function decisionsOfAdditions(
  rows: readonly ContractRowWrite[],
  version: bigint,
  count: number,
  design: ContractDesign | undefined,
): (AdditionDecision | undefined)[] {
  const written = rows.filter((write) => write.version === version);
  const delegations = design?.delegations ?? [];
  return Array.from({ length: count }, (_, index): AdditionDecision | undefined => {
    const row = `A${index + 1}`;
    const newest = written.filter((write) => write.row === row).at(-1);
    if (newest?.action === "keep") {
      return { kind: "kept", by: writeMark(newest, "Kept", delegations) };
    }
    if (newest?.action === "strike") {
      const removed = written
        .filter((write) => write.action === "remove" && write.depends === row)
        .map((write) => write.row);
      return { kind: "struck", by: writeMark(newest, "Struck", delegations), removed };
    }
    return undefined;
  });
}

// askedOf is when each addition of a body was first asked about in the conversation: the time of the first version that
// held an addition of the same words, or of the body's own version when none did.
function askedOf(body: Body, versions: readonly Body[], times: ReadonlyMap<bigint, bigint>): string[] {
  return body.contract.additions.map((addition) => {
    const first = versions.find((version) => version.contract.additions.some((held) => held.what === addition.what));
    return clock(times.get(first?.version ?? body.version) ?? 0n);
  });
}

// refusedOf is the checks' refusals of the drawn body, by the row or field each concerns: the newest refusal of each.
function refusedOf(get: ContractsGetResponse): Map<string, string> {
  return new Map(refusalsOf(get).map((refusal) => [refusal.field, refusal.text]));
}

// shownAll is whether every release step of a version was shown to the owner, by the Get's shown rows.
function shownAll(get: ContractsGetResponse, version: bigint, steps: number): boolean {
  if (steps === 0) {
    return false;
  }
  const shown = new Set(get.shown.filter((mark) => mark.version === version).map((mark) => mark.row));
  return Array.from({ length: steps }, (_, index) => `S${index + 1}`).every((row) => shown.has(row));
}

// refusalText is what the bar says when a call is refused: what was not done, the server's reason, and that nothing
// changed.
function refusalText(what: string, error: unknown): string {
  const reason = ConnectError.from(error).rawMessage.replace(/\.$/, "");
  return `${what}: ${reason}. Nothing changed.`;
}

// ContractRecord is a contract drawn as round 8's contract page, read from Contracts.Get: its decision line, its work once
// accepted, its document, and the foot that accepts it, sets it aside or reopens it. It draws the working copy while the
// Director writes one, with the rows it revises, writes and removes marked, and the newest version otherwise; the viewer
// can pick an older version, which is read-only. What is left to settle is the server's, and Accept is offered only when
// nothing is left. Accept, Set aside and Reopen each send one call, and a refusal's reason is shown in the bar in place of
// nothing looking done. Keep and Strike each send one call for an addition, and the record reads again once it answers.
// An open decision is answered on the page the same way: one Answer call for its option, its recommendation or the
// owner's words, and the record reads again. The irreversible section is marked shown with Contracts.Shown once it is on screen, so the read survives a reload.
export function ContractRecord(props: ContractRecordProps): JSX.Element {
  const {
    id,
    clients,
    writer,
    hasEpic,
    live,
    narrow = false,
    stamp,
    onAbout,
    aboutId,
    onChanged,
    onTalk,
    onOpenEpic,
    onOpenWriter,
    design,
    listed,
    epic,
    now = 0,
    onView,
  } = props;
  const delivery = useDelivery(clients.delivery, id, "", props.deliveryStamp ?? stamp);
  const [loaded, setLoaded] = useState<{ id: string; get: ContractsGetResponse } | undefined>(undefined);
  const [loadError, setLoadError] = useState<{ notFound: boolean; text: string } | undefined>(undefined);
  const [picked, setPicked] = useState<bigint | null>(null);
  const [sending, setSending] = useState(false);
  // accepting is whether the call being sent is an Accept, which the foot says while it waits.
  const [accepting, setAccepting] = useState(false);
  const [exceptionChoice, setExceptionChoice] = useState<ExceptionChoice & { key: string }>();
  const [error, setError] = useState("");
  const [newer, setNewer] = useState<Newer | undefined>(undefined);
  const [additionRefusal, setAdditionRefusal] = useState<{ index: number; text: string } | undefined>(undefined);
  const [decisionRefusal, setDecisionRefusal] = useState<{ decision: string; text: string } | undefined>(undefined);
  const [versionsOpen, setVersionsOpen] = useState(false);
  const [asideOpen, setAsideOpen] = useState(false);
  const [words, setWords] = useState("");
  const irreversibleRef = useRef<HTMLElement>(null);
  // A Get is drawn only for the contract the record is given, never one loaded for another id.
  const get = loaded !== undefined && loaded.id === id ? loaded.get : undefined;
  // Each Get the record draws is told to onView, once per read.
  useEffect(() => {
    if (get !== undefined) {
      onView?.(get);
    }
  }, [get]);

  useEffect(() => {
    setLoaded(undefined);
    setLoadError(undefined);
    setPicked(null);
    setError("");
    setNewer(undefined);
    setAdditionRefusal(undefined);
    setDecisionRefusal(undefined);
    setVersionsOpen(false);
    setAsideOpen(false);
    setWords("");
  }, [id, clients]);

  useEffect(() => {
    let current = true;
    const load = async (): Promise<void> => {
      try {
        const next = await clients.contracts.get({ id });
        if (current) {
          setLoaded({ id, get: next });
          setLoadError(undefined);
        }
      } catch (failure) {
        if (current) {
          const connect = ConnectError.from(failure);
          setLoadError({ notFound: connect.code === Code.NotFound, text: connect.rawMessage });
        }
      }
    };
    void load();
    return () => {
      current = false;
    };
  }, [id, clients, stamp]);

  // reload draws the contract again, at its newest, once a write has changed it.
  const reload = async (): Promise<void> => {
    setLoaded({ id, get: await clients.contracts.get({ id }) });
  };

  const contract = get?.contract;
  const proposed = contract === undefined || contract.state === "proposed";
  const bodies = get === undefined ? { versions: [], working: undefined } : bodiesOf(get);
  const newestBody = bodies.versions.at(-1);
  const pickedBody = picked === null ? undefined : bodies.versions.find((body) => body.version === picked);
  const working = proposed ? bodies.working : undefined;
  // The drawn body: an older version the viewer picked, the working copy while there is one, else the newest version.
  const shown = pickedBody ?? working ?? newestBody;
  const isNewest = pickedBody === undefined || pickedBody.version === newestBody?.version;
  const left = leftOf(get?.left ?? []);
  // attending is whether the drawn body is the one the viewer decides: the proposed contract's newest or working copy.
  const attending = proposed && isNewest && shown !== undefined;
  // watching is whether the record watches for the irreversible section to come on screen: the newest version is drawn,
  // and the server still lists one of its release steps as not shown.
  const watching = attending && working === undefined && left.unshown.length > 0 && newestBody !== undefined;
  const shownKey = watching && newestBody !== undefined ? `${id}@${newestBody.version}` : "";
  const marking = useRef("");
  useEffect(() => {
    const Observer = globalThis.IntersectionObserver as typeof IntersectionObserver | undefined;
    const section = irreversibleRef.current;
    if (shownKey === "" || Observer === undefined || section === null || newestBody === undefined) {
      return undefined;
    }
    const version = newestBody.version;
    const rows = left.unshown;
    const observer = new Observer((entries) => {
      if (!entries.some((entry) => entry.isIntersecting) || marking.current === shownKey) {
        return;
      }
      observer.disconnect();
      marking.current = shownKey;
      void (async () => {
        try {
          await clients.contracts.shown({ id, version, rows });
          await reload();
        } catch (failure) {
          setError(refusalText("Not marked as read", failure));
        }
      })();
    });
    observer.observe(section);
    return () => observer.disconnect();
  }, [shownKey]);

  if (get === undefined || shown === undefined) {
    return (
      <div class="contract-record">
        {get === undefined && loadError === undefined ? (
          <p class="inote">
            <span>Reading the contract…</span>
          </p>
        ) : loadError?.notFound === true || get !== undefined ? (
          <>
            <p class="inote">
              <span>{notProposed}</span>
            </p>
            <ContractFoot state={{ kind: "drafting" }} onTalk={onTalk} onAccept={() => undefined} />
          </>
        ) : (
          <p class="inote error" role="alert">
            <span>contract unavailable</span> <span>{loadError?.text}</span>
          </p>
        )}
      </div>
    );
  }

  const newest = newestVersion(get);
  const graph = delivery.record;
  const plan = graph?.version === newest?.version && graph?.plan?.version === newest?.version ? graph?.plan : undefined;
  const openItems = graph?.openItems ?? [];
  const choiceKey = JSON.stringify([id, String(graph?.version), String(plan?.revision), openItems]);
  const exceptions: ExceptionChoice = exceptionChoice?.key === choiceKey ? exceptionChoice : { checked: [], reason: "" };
  const exceptionsReady = openItems.length === 0 || (
    exceptions.reason.trim() !== "" && openItems.every((item) => exceptions.checked.includes(item.ref))
  );
  // Only a question explicitly listed by the stage can leave Contracts.Get's blockers this way.
  // A finding named S1 cannot stand in for reading irreversible step S1.
  const forAcceptance = (read: ContractsGetResponse): ContractsGetResponse => ({
    ...read,
    left: read.left.filter((item) => !(item.kind === "question" && exceptions.checked.includes(item.ref))),
  });
  const ready = exceptionsReady && acceptable(forAcceptance(get), shown.version, sending);
  const steps = design?.steps ?? [];
  const delegations = design?.delegations ?? [];
  const member = listed?.contracts.find((candidate) => candidate.id === id);
  const name = contractSlug(id);

  // send runs one call the viewer made: nothing shows done until it answers, and a refusal's reason shows in the bar.
  const send = async (what: string, call: () => Promise<void>): Promise<void> => {
    setSending(true);
    setError("");
    try {
      await call();
    } catch (failure) {
      setError(refusalText(what, failure));
    } finally {
      setSending(false);
    }
  };

  // decide sends one Keep or Strike for the addition at index, named by its position as A<n>, then reads the record
  // again. A refusal is drawn in that addition's row, and nothing shows done until the call answers.
  const decide = async (index: number, call: (addition: string) => Promise<unknown>): Promise<void> => {
    setSending(true);
    setError("");
    setAdditionRefusal(undefined);
    try {
      await call(`A${index + 1}`);
      await reload();
    } catch (failure) {
      setAdditionRefusal({ index, text: ConnectError.from(failure).rawMessage });
    } finally {
      setSending(false);
    }
  };

  // answer sends one answer to a decision of the contract: the owner's words, or accept, which takes the recommendation.
  // The record reads again once the call answers, so the decision draws settled. A refusal is drawn in that decision's
  // thread, and nothing shows done until the call answers.
  const answer = async (decision: string, call: QuestionAnswer): Promise<void> => {
    setSending(true);
    setError("");
    setDecisionRefusal(undefined);
    try {
      const { outbox } = clients;
      if (outbox === undefined) {
        throw new Error("the record was drawn without the outbox its answers go through");
      }
      await outbox.deliver({
        case: "contractAnswer",
        value:
          "accept" in call
            ? create(ContractsAnswerRequestSchema, { id, decision, accept: true })
            : create(ContractsAnswerRequestSchema, { id, decision, answer: call.words }),
      });
      await reload();
    } catch (failure) {
      setDecisionRefusal({ decision, text: refusalText("Not answered", failure) });
    } finally {
      setSending(false);
    }
  };

  // The server compares the exact agreement, graph and pending decision the owner saw.
  const deliver = async (action: "begin" | "accept" | "reject", words: string) => {
    if (!clients.delivery || !graph || !plan) throw new Error("Read the current Plan before deciding");
    const label = action === "begin"
      ? (proposed ? "Accept and start" : "Start")
      : proposalChoices(graph)[action];
    try {
      await clients.delivery.decide({
        action, contract: id, version: graph.version, plan: plan.revision, pendingSeq: graph.pendingSeq,
        reason: words.trim() || `${label} · agreement v${graph.version}, Plan ${plan.revision}`,
        quote: words.trim(),
        accepting: action === "begin" ? openItems.filter((item) => exceptions.checked.includes(item.ref)).map((item) => item.ref) : [],
      });
    } catch (failure) {
      const error = ConnectError.from(failure);
      if (error.code === Code.Unavailable || error.code === Code.DeadlineExceeded || error.code === Code.Unknown) {
        setError(`Could not confirm the decision: ${error.rawMessage}. Read the agreement before retrying.`);
        return;
      }
      throw failure;
    } finally {
      delivery.reload();
    }
    onChanged?.();
    try {
      await reload();
    } catch (failure) {
      setError(`Decision recorded. Could not refresh the agreement: ${ConnectError.from(failure).rawMessage}.`);
    }
  };

  // Re-read the contract at the press, preserving the older text if a newer version arrived.
  const accept = (): Promise<void> =>
    send("Not accepted", async () => {
      setAccepting(true);
      const read = shown.version;
      const reread = await clients.contracts.get({ id });
      const step = acceptStep(read, reread);
      if (step.kind === "redraw") {
        setLoaded({ id, get: step.get });
        setPicked(read);
        const arrived = newestVersion(step.get)?.version ?? read;
        setNewer(arrived === read ? undefined : { read, newest: arrived });
        return;
      }
      if (!exceptionsReady || !acceptable(forAcceptance(reread), read, false)) {
        setLoaded({ id, get: reread });
        delivery.reload();
        return;
      }
      await deliver("begin", exceptions.reason);
    }).finally(() => setAccepting(false));

  const setAside = (): Promise<void> =>
    send("Not set aside", async () => {
      await clients.contracts.setAside({ id, words: words.trim() });
      setAsideOpen(false);
      setWords("");
      onChanged?.();
      await reload();
    });

  const reopen = (): Promise<void> =>
    send("Not reopened", async () => {
      await clients.contracts.reopen({ id, words: "" });
      onChanged?.();
      await reload();
    });

  // The drawn body's marks: the rows open decisions concern, the irreversible section's read, the rows its version changed,
  // what the Director is doing to each row while it writes, and the checks' refusals.
  const changedRows = shown.working
    ? []
    : (get.versions.find((version) => version.version === shown.version)?.changedRows ?? []);
  const struckRemoving = new Set(
    decisionsOfAdditions(get.rows, newest?.version ?? 0n, newestBody?.contract.additions.length ?? 0, design).flatMap(
      (decision) => (decision?.kind === "struck" ? decision.removed : []),
    ),
  );
  let drawn = shown;
  let pending = new Map<string, Pending>();
  if (shown.working) {
    pending = pendingOf(shown, newestBody, get.working?.changedRows ?? []);
    const removed = new Set([...pending].filter(([, what]) => what === "removing").map(([row]) => row));
    drawn = newestBody === undefined ? shown : withRemoved(shown, newestBody, removed);
  } else if (attending) {
    for (const row of struckRemoving) {
      pending.set(row, "removing");
    }
  }
  const marks: DocMarks = {
    concerned: concernedRows(drawn.decisions),
    unread: attending && left.unshown.length > 0,
    read: shownAll(get, shown.version, drawn.contract.releaseSteps.length),
    changedRows: new Set(changedRows),
    version: Number(shown.version),
    pending,
    refused: attending ? refusedOf(get) : new Map(),
  };

  const contractDesign = design === undefined ? undefined : concerning(design, id);
  // The additions' decisions are the newest version's: the owner's latest keeps and strikes, which a working copy carries
  // on, and an older version's are its own.
  const additionDecisions = decisionsOfAdditions(
    get.rows,
    pickedBody?.version ?? newest?.version ?? 0n,
    drawn.contract.additions.length,
    design,
  );
  const times = new Map(get.versions.map((version) => [version.version, version.time]));
  // While the newest version holds a struck addition, Accept waits for the next version, which the Director writes
  // without it.
  const waitsForNext = attending && !shown.working && additionDecisions.some((decision) => decision?.kind === "struck");
  const keeping: AdditionKeeping | undefined =
    live && attending && !shown.working
      ? {
          sending,
          refusal: additionRefusal,
          onKeep: (index) => void decide(index, (addition) => clients.contracts.keep({ id, addition })),
          onStrike: (index) => void decide(index, (addition) => clients.contracts.strike({ id, addition })),
        }
      : undefined;
  const answering: DecisionAnswering | undefined =
    live && attending
      ? {
          sending,
          refusal: decisionRefusal,
          onAnswer: (decision, call) => void answer(decision, call),
        }
      : undefined;
  const talking = live && attending ? onAbout : undefined;

  // open is the decisions still open: the drawn body's own and the questions it carries, and never fewer than the server
  // leaves, which counts a carried question before the design's record is read.
  const openCarried = contractDesign?.questions.filter((question) => question.answered === 0n).length ?? 0;
  const openDrawn = drawn.decisions.filter((decision) => decision.answer === "").length + openCarried;
  const open = attending ? Math.max(openDrawn, left.decisions.length) : graph?.state === "awaiting_owner" ? 1 : 0;
  const careBy = drawn.contract.failures
    .filter((failure) => failure.rating === drawn.contract.care)
    .map((failure) => failure.id);

  // The epic's words in the decision line: where it stands, by its design's listing or its row, with how many of its
  // requirements are proven.
  const accepted = contract?.state === "accepted";
  const epicState = member === undefined || listed === undefined ? undefined : chipStateOf(member, listed, get);
  const requirementStates = epic?.detail?.requirements ?? [];
  const provenCount =
    requirementStates.length > 0
      ? ` · ${requirementStates.filter((requirement) => requirement.state === "proven").length} of ${requirementStates.length} proven`
      : "";
  const epicWords = epicState === undefined ? (epic?.words ?? "") : `${epicState.word}${epicState.word.startsWith("waits") ? "" : provenCount}`;
  const openEpic = hasEpic && onOpenEpic !== undefined ? () => onOpenEpic(id) : undefined;
  const workEpic: ContractWorkEpic | null = hasEpic
    ? {
        name,
        words: epic !== undefined && epic.words !== "" ? epic.words : (epicState?.word ?? ""),
        tone: epicState?.tone ?? "",
        onOpen: openEpic,
      }
    : null;

  const byMark = accepted
    ? changeMark(get, "accepted", "Accepted", delegations)
    : contract?.state === "set_aside"
      ? changeMark(get, "set_aside", "Set aside", delegations)
      : undefined;
  const reopened = reopenedOf(get);

  const line = (
    <DecisionLine
      title={drawn.contract.title}
      care={drawn.contract.care}
      careBy={careBy}
      open={open}
      record={recordWords(get, steps)}
      commit={drawn.contract.base}
      by={byMark}
      writer={
        bodies.versions.length === 0 && get.working === undefined
          ? undefined
          : { name: writer(get.versions[0]?.writer ?? get.working?.writer ?? ""), onOpen: onOpenWriter }
      }
      versions={
        get.versions.length === 0
          ? undefined
          : {
              count: get.versions.length,
              open: versionsOpen,
              onToggle: () => setVersionsOpen(!versionsOpen),
              table: (
                <VersionsTable
                  rows={get.versions
                    .slice()
                    .reverse()
                    .map((version) => ({
                      version: version.version,
                      at: clock(version.time),
                      changedRows: version.changedRows,
                      words: version.words,
                      pass: passOf(version.readBy, steps),
                      newest: version.version === newest?.version,
                      drawn: !shown.working && version.version === shown.version,
                    }))}
                  onPick={(version) => {
                    setPicked(version === newest?.version ? null : version);
                    setNewer(undefined);
                  }}
                />
              ),
            }
      }
      after={member === undefined || listed === undefined ? undefined : afterChipsOf(member, listed)}
      epic={accepted && hasEpic ? { words: epicWords, onOpen: openEpic } : undefined}
    />
  );

  // The foot's state: what was done to the contract, else where the version drawn stands. Accept is ready only when
  // acceptable says so: the newest version is drawn and the server leaves nothing to settle.
  const lastAside = get.states.filter((change) => change.state === "set_aside").at(-1);
  const lastAccept = get.states.filter((change) => change.state === "accepted").at(-1);
  let foot: FootState;
  if (contract?.state === "accepted") {
    foot = { kind: "accepted", version: lastAccept?.version ?? newest?.version ?? 0n, by: byMark, epic: hasEpic };
  } else if (contract?.state === "set_aside") {
    foot = { kind: "aside", at: clock(lastAside?.time ?? 0n), by: byMark };
  } else if (newer !== undefined) {
    foot = { kind: "newer", read: newer.read, newest: newer.newest };
  } else if (newest === undefined) {
    foot = { kind: "drafting" };
  } else if (accepting) {
    foot = { kind: "sending", version: newest.version };
  } else if (left.revising || shown.working || waitsForNext) {
    foot = { kind: "revising", version: newest.version };
  } else if (!live) {
    foot = { kind: "ended", version: newest.version, ready };
  } else if (ready) {
    foot = { kind: "ready", version: newest.version };
  } else {
    const remaining = leftWords(left);
    if (!exceptionsReady) remaining.push("resolve or explicitly accept each open item and give your reason");
    foot = { kind: "closed", left: isNewest ? remaining : [] };
  }
  const canSetAside = isNewest && (proposed || (accepted && !hasEpic && !plan)) && newest !== undefined;

  return (
    <div class="contract-record">
      {reopened !== undefined && (
        <p class="inote reopened">
          <span>
            {`Reopened ${clock(reopened.reopen.time)}. It was set aside at ${clock(reopened.aside.time)}${reopened.aside.words === "" ? "." : `: “${reopened.aside.words}”`}`}
          </span>
        </p>
      )}
      {!isNewest && pickedBody !== undefined && newest !== undefined && (
        <p class="inote banner">
          <span>{`v${pickedBody.version} of ${newest.version} · not the newest`}</span>{" "}
          <button
            type="button"
            class="link"
            onClick={() => {
              setPicked(null);
              setNewer(undefined);
            }}
          >
            Read the newest
          </button>
        </p>
      )}
      <ContractBody
        contractId={id}
        contract={drawn.contract}
        requirements={drawn.requirements}
        decisions={drawn.decisions}
        additionDecisions={additionDecisions}
        asked={askedOf(drawn, bodies.versions, times)}
        keeping={keeping}
        answering={answering}
        design={contractDesign}
        line={line}
        marks={marks}
        attending={attending}
        frozen={!proposed}
        drafting={newest === undefined}
        rated={get.rated}
        aboutId={aboutId}
        onAbout={talking}
        irreversibleRef={irreversibleRef}
        work={
          delivery.error ? (
            <ReadError error={delivery.error} reload={delivery.reload} />
          ) : plan && graph && clients.delivery && isNewest && !shown.working && (accepted || proposed) ? (
            <DeliveryWork
              key={String(graph.pendingSeq)}
              client={clients.delivery}
              record={graph}
              versions={get.versions}
              exceptions={exceptions}
              ready={exceptionsReady}
              onExceptions={(checked, reason) => setExceptionChoice({ key: choiceKey, checked, reason })}
              disabled={sending}
              error={error}
              start={accepted && graph.state === "proposed" ? () => void send("Not started", () => deliver("begin", exceptions.reason)) : undefined}
              load={props.loadArtifact}
              onChange={onOpenEpic}
              onDesign={props.onOpenDesign}
              decide={(action, words) => void send("Decision not recorded", () => deliver(action, words))}
              reload={() => {
                delivery.reload();
                void send("Could not refresh", reload);
              }}
            />
          ) : proposed && isNewest && clients.delivery && !shown.working && !plan ? (
            <p class="inote">Waiting for a Plan for this agreement. <button type="button" class="link" onClick={delivery.reload}>Read again</button></p>
          ) : accepted && get.work.length > 0 ? (
            <ContractWork work={get.work} epic={workEpic} detail={epic?.detail} now={now} />
          ) : undefined
        }
      />
      <ContractFoot
        state={foot}
        plan={plan?.revision}
        waitingForPlan={proposed && (!plan || graph?.state !== "proposed")}
        error={error}
        narrow={narrow}
        aside={asideOpen ? { name, sentence: asideSentence(id, listed), words, sending } : undefined}
        onTalk={onTalk}
        onSetAside={canSetAside && !sending ? () => setAsideOpen(true) : undefined}
        onAccept={proposed ? () => void accept() : undefined}
        onReadNewer={() => {
          setPicked(null);
          setNewer(undefined);
        }}
        onOpenEpic={openEpic}
        onReopen={isNewest && contract?.state === "set_aside" && !sending ? () => void reopen() : undefined}
        onAsideWords={setWords}
        onAsideCancel={() => {
          setAsideOpen(false);
          setWords("");
          setError("");
        }}
        onAsideSend={() => void setAside()}
      />
    </div>
  );
}
