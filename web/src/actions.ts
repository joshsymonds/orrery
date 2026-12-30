import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";

import { conversationAsk, type AskTarget } from "./askmodel";
import type { createClients } from "./client";
import type { Conversation } from "./conversation";
import { ReceiptState } from "./gen/vada/v1/inbox_pb";
import {
  AnswerRequestSchema,
  type PickerRow,
  SayRequestSchema,
  SendKeysRequestSchema,
  SendTextRequestSchema,
  type StartProposal,
} from "./gen/vada/v1/vada_pb";
import { type OutboxBody, codeNamed } from "./outbox";
import type { SayDraft } from "./pendingsay";
import type { Row } from "./rows";

export type Clients = ReturnType<typeof createClients>;

// The state a pane row shows while its Claude Code waits on a question, as rows.ts names it.
const stateWaiting = "waiting";

// The digits that answer a question: 1 to 9, one key each.
const lastKeyedOption = 9;

function paneTarget(row: Row) {
  const {expectedSession} = row;
  if (expectedSession !== undefined && (!expectedSession || expectedSession !== row.archiveId)) {
    throw new Error("Conversation unavailable. Refresh before trying again.");
  }
  return {pane:row.id, host:row.host, expectedSession};
}

// markSeen records that the user has seen the row: Panes.MarkSeen for a pane, Control.Seen for a session.
export async function markSeen(clients: Clients, row: Row): Promise<void> {
  if (row.kind === "pane") {
    await clients.panes.markSeen(paneTarget(row));
  } else {
    await clients.control.seen({ id: row.id });
  }
}

// answer sends the choice (a digit from 1 to 9) to the row's open question through the outbox and resolves true once its
// receipt is delivered, or queued for a host that is not connected. It rejects with the receipt's failure when the receipt
// fails. A pane answers by its question hash, so the keys land only while the pane still shows that question. A session
// answers the open request by its id, with the option at the choice's position. later is called if a queued answer's
// receipt fails afterwards. It resolves false, sending nothing, when the choice is not a digit from 1 to 9, when a pane's
// question offers no option of that number, or when the row has no answerable question.
export async function answer(
  clients: Clients,
  row: Row,
  conversation: Conversation | null,
  choice: number,
  later?: (failure: ConnectError) => void,
): Promise<boolean> {
  if (!Number.isInteger(choice) || choice < 1 || choice > lastKeyedOption) {
    return false;
  }
  if (row.kind === "pane") {
    // A pane's digit lands only on one of its question's own answerable options: a digit past the last sends nothing.
    const ask = conversationAsk(row, conversation);
    const offered = ask?.options.some((option) => option.n === choice && option.answerable) ?? false;
    if (row.state !== stateWaiting || row.questionHash === "" || !offered) {
      return false;
    }
    await clients.outbox.deliver(
      {
        case: "sendKeys",
        value: create(SendKeysRequestSchema, {
          ...paneTarget(row),
          keys: [String(choice)],
          expectQuestion: row.questionHash,
        }),
      },
      { later },
    );
    return true;
  }
  const request = conversation?.state?.request;
  const option: string | undefined = request?.options[choice - 1];
  if (request === undefined || option === undefined) {
    return false;
  }
  await clients.outbox.deliver(
    {
      case: "answer",
      value: create(AnswerRequestSchema, { id: row.id, requestId: request.id, answer: option }),
    },
    { later },
  );
  return true;
}

// setArchived archives a row, or unarchives it, through Control.Archive or Control.Unarchive with the row's archive kind and
// id. It is not called for a row whose archive kind is none.
export async function setArchived(clients: Clients, row: Row, archived: boolean): Promise<void> {
  const request = { kind: row.archiveKind, id: row.archiveId };
  await (archived ? clients.control.archive(request) : clients.control.unarchive(request));
}

// reasonOf runs call and resolves "" when the server took it, or the server's reason when it refused the call or the call
// failed.
async function reasonOf(call: () => Promise<unknown>): Promise<string> {
  try {
    await call();
    return "";
  } catch (error) {
    return ConnectError.from(error).rawMessage;
  }
}

// notNow takes the target's open question off the owner's list through Control.NotNow. A pane names its question by its
// id, host, question hash and changed time; a headless session by its id and request id.
export function notNow(clients: Clients, target: AskTarget): Promise<string> {
  return reasonOf(() =>
    clients.control.notNow(
      target.kind === "pane"
        ? {
            kind: "pane",
            id: target.id,
            host: target.host,
            questionHash: target.questionHash,
            changed: BigInt(target.changed),
          }
        : { kind: "headless", id: target.id, requestId: target.requestId },
    ),
  );
}

// bringBack puts the target's question back on the owner's list through Control.BringBack, named as notNow names it.
export function bringBack(clients: Clients, target: AskTarget): Promise<string> {
  return reasonOf(() =>
    clients.control.bringBack(
      target.kind === "pane"
        ? {
            kind: "pane",
            id: target.id,
            host: target.host,
            questionHash: target.questionHash,
            changed: BigInt(target.changed),
          }
        : { kind: "headless", id: target.id, requestId: target.requestId },
    ),
  );
}

// decline denies the target's open question and ends its turn through Control.Decline, named as notNow names it but
// without the changed time.
export function decline(clients: Clients, target: AskTarget): Promise<string> {
  return reasonOf(() =>
    clients.control.decline(
      target.kind === "pane"
        ? { kind: "pane", id: target.id, host: target.host, questionHash: target.questionHash }
        : { kind: "headless", id: target.id, requestId: target.requestId },
    ),
  );
}

// SendOutcome is what a send resolves with: queued when the host was not connected, so the text waits in its inbox to
// land, and id, the message id the send went under.
export interface SendOutcome {
  queued: boolean;
  id: string;
}

// receiptFailures holds each failure a send rejects with because its receipt is failed, so isReceiptFailure can tell
// it from the failure of a send that got no answer.
const receiptFailures = new WeakSet<ConnectError>();

// isReceiptFailure is whether error is the failure a send rejects with because the receipt Send answers is failed,
// rather than one from a send that got no answer, which may have landed.
export function isReceiptFailure(error: unknown): boolean {
  return error instanceof ConnectError && receiptFailures.has(error);
}

// A follow-up refers to the last exchange the composer displayed. A newer
// prompt still awaiting its reply cannot change the meaning of "that one".
export function observedPrompt(row: Row, shown?: Conversation | null): string {
  if (row.serviceRole !== "shipper" || shown?.state?.session?.id !== row.id) return "";
  let answered = false;
  let prompt = "";
  for (let i = shown.items.length - 1; i >= 0; i--) {
    const item = shown.items[i];
    if (item.kind === "reply") {
      if (answered) break;
      if (item.promptId) return item.promptId;
      answered = true;
    }
    // Older servers omit reply IDs. Only a single prompt is unambiguous.
    if (answered && item.kind === "prompt") {
      if (prompt || !item.promptId) return "";
      prompt = item.promptId;
    }
  }
  return prompt;
}

// send sends text to the row's Claude Code through the outbox, under the prompt id as the message's id: a send_text to a
// pane, and a say to a session that carries the prompt id too. It resolves queued from the receipt Send answers, and the
// id the message went under. It rejects with the refusal Send answers, or with the failure a receipt Send answers as
// failed names, which isReceiptFailure tells apart.
export async function send(
  clients: Clients,
  row: Row,
  text: string,
  promptId: string,
  draft?: SayDraft,
  observedPromptId = "",
): Promise<SendOutcome> {
  const body: OutboxBody =
    row.kind === "pane"
      ? { case: "sendText", value: create(SendTextRequestSchema, { ...paneTarget(row), text }) }
      : { case: "say", value: create(SayRequestSchema, {
          id: row.id, text, promptId, observedPromptId: row.serviceRole === "shipper" ? observedPromptId : "",
        }) };
  const { id, receipt } = await clients.outbox.send(body, promptId, draft);
  if (receipt.state === ReceiptState.FAILED) {
    const failure = new ConnectError(receipt.reason, codeNamed(receipt.code));
    receiptFailures.add(failure);
    throw failure;
  }
  return { queued: receipt.queued, id };
}

// pullQueued takes back a pane's queued messages and resolves their text. A session stream carries no queue, so a
// session resolves "" and sends nothing.
export async function pullQueued(clients: Clients, row: Row): Promise<string> {
  if (row.kind === "session") {
    return "";
  }
  const reply = await clients.panes.pullQueued(paneTarget(row));
  return reply.text;
}

// withdraw takes back a pane's queued input and resolves its text as one message, or none when the pull is empty or
// the pane has nothing queued: PullQueued's FailedPrecondition, which is most Escapes on a working pane. A session
// resolves none and makes no call: its queued messages are taken back by interrupt, when Escape interrupts it.
export async function withdraw(clients: Clients, row: Row): Promise<string[]> {
  if (row.kind === "session") {
    return [];
  }
  let text: string;
  try {
    text = await pullQueued(clients, row);
  } catch (error) {
    if (ConnectError.from(error).code === Code.FailedPrecondition) {
      return [];
    }
    throw error;
  }
  return text === "" ? [] : [text];
}

// withdrawQueued takes back one of a session's queued messages by its prompt id, through Control.Withdraw, and resolves
// the text it took back, or none when Claude already took the message in.
export async function withdrawQueued(clients: Clients, row: Row, promptId: string): Promise<string[]> {
  const reply = await clients.control.withdraw({ id: row.id, promptId });
  return reply.texts;
}

// interrupt interrupts the row's running turn. For a session it is Control.Interrupt, and it resolves the texts of the
// queued messages Claude cancelled at the interrupt, in send order. For a pane it sends the Escape key through the outbox
// and resolves none once the receipt is delivered or queued; later is called if a queued key's receipt fails afterwards.
export async function interrupt(
  clients: Clients,
  row: Row,
  later?: (failure: ConnectError) => void,
): Promise<string[]> {
  if (row.kind === "pane") {
    await clients.outbox.deliver(
      {
        case: "sendKeys",
        value: create(SendKeysRequestSchema, { ...paneTarget(row), keys: ["Escape"] }),
      },
      { later },
    );
    return [];
  }
  const reply = await clients.control.interrupt({ id: row.id });
  return reply.texts;
}

// ask sends the words to Picker.Ask, exactly as typed, and resolves the rows that match them. The call waits 90 seconds
// at most, then fails with DeadlineExceeded.
export async function ask(clients: Clients, words: string): Promise<PickerRow[]> {
  const reply = await clients.picker.ask({ text: words }, { timeoutMs: 90_000 });
  return reply.rows;
}

// run sends a row's token to Picker.Run and resolves the pane the run answered.
export async function run(clients: Clients, token: string): Promise<string> {
  const reply = await clients.picker.run({ token });
  return reply.pane;
}

// newPromptId returns a fresh random id for a Say, as the phone's UUID.randomUUID() does.
export function newPromptId(): string {
  return crypto.randomUUID();
}

// newStartId returns a fresh start id: 32 lowercase hex digits, the UUID with its hyphens removed.
export function newStartId(): string {
  return crypto.randomUUID().replace(/-/g, "");
}

// propose sends the prompt to Picker.Propose and resolves the host and folder proposals the server ranks for it, best
// first.
export async function propose(clients: Clients, text: string): Promise<StartProposal[]> {
  const reply = await clients.picker.propose({ text });
  return reply.proposals;
}

// An empty host requests the fleet default. Empty overrides leave the harness and model to the server.
export async function start(
  clients: Clients, dir: string, message: string, id: string, host: string,
  overrides: { harness?: string; model?: string; expectedRepositoryId?: string; exactModel?: boolean } = {},
): Promise<string> {
  const reply = await clients.control.start({ dir, prompt: message, id, host, ...overrides });
  return reply.id;
}
