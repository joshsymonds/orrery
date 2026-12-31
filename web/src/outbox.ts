import { create, toJson } from "@bufbuild/protobuf";
import { Code, ConnectError, type Client } from "@connectrpc/connect";

import type { DeviceStorage } from "./device";
import {
  ClientMessageSchema,
  type ClientMessage,
  Inbox,
  type InboxSendResponse,
  type InboxTakeResponse,
  type MessageReceipt,
  ReceiptState,
} from "./gen/vada/v1/inbox_pb";
import { pendingSays, type SayDraft } from "./pendingsay";
import type { SeenClock } from "./seen";

// The local storage key the last device_seq the device took is kept under, beside its device id.
export const seqStorageKey = "vada.device.seq";

// The bodies a client message carries: the oneof's cases that are set.
export type OutboxBody = Exclude<ClientMessage["body"], { case: undefined }>;

// The part of the inbox client the outbox uses.
export type OutboxInbox = Pick<Client<typeof Inbox>, "send">;

// The clock the outbox composes messages on: its now is in milliseconds, as Date.now's is.
export type OutboxClock = Pick<SeenClock, "now">;

// SendResult is what send resolves: the id the message was sent under, and the receipt Send answered.
export interface SendResult {
  id: string;
  receipt: MessageReceipt;
}

// DeliverOptions names what deliver calls when its message is queued and then fails later.
export interface DeliverOptions {
  later?: (failure: ConnectError) => void;
}

// Outbox sends the page's messages through Inbox.Send and follows their receipts.
export interface Outbox {
  says: ReturnType<typeof pendingSays>;
  coordinate(locks: LockManager): void;
  // send sends one message with body, under id when given. It resolves the id and the receipt Send answered.
  send(body: OutboxBody, id?: string, draft?: SayDraft): Promise<SendResult>;
  // settled resolves the first delivered or failed receipt of id. Aborting detaches this waiter without resolving it.
  settled(id: string, signal?: AbortSignal): Promise<MessageReceipt>;
  // deliver sends body and resolves on its delivered receipt, or rejects with the failure of its failed one.
  deliver(body: OutboxBody, options?: DeliverOptions): Promise<MessageReceipt>;
  // take settles the id of a receipt item the inbox takes, and tells each listener of the receipt.
  take(item: InboxTakeResponse): void;
  // listen calls listener with each receipt taken, until the returned stop is called.
  listen(listener: (receipt: MessageReceipt) => void): () => void;
}

// sent is what the outbox keeps of an id it has sent.
interface Sent {
  // The device_seq the id was first sent with.
  deviceSeq: bigint;
  // The body the id was first sent with, as bodyKey names it.
  body: string;
  observedPromptId?: string;
  // Whether the id's Send call failed with no receipt, and no answer has come since.
  unanswered: boolean;
}

// snakeCase names a Connect code as the server's receipts do: DeadlineExceeded is deadline_exceeded.
function snakeCase(name: string): string {
  return name.replace(/([a-z0-9])([A-Z])/g, "$1_$2").toLowerCase();
}

// codeName is the name a receipt's code string gives code: its Connect name in snake case, such as failed_precondition.
export function codeName(code: Code): string {
  return snakeCase(Code[code]);
}

// codeNamed is the Code a receipt's code string names, or Unknown for a string that names none.
export function codeNamed(name: string): Code {
  for (const code of Object.values(Code)) {
    if (typeof code === "number" && codeName(code) === name) {
      return code;
    }
  }
  return Code.Unknown;
}

// failureOf is the error a failed receipt rejects with: the receipt's reason as its raw message, and the Code its code
// string names.
export function failureOf(receipt: MessageReceipt): ConnectError {
  return new ConnectError(receipt.reason, codeNamed(receipt.code));
}

// bodyKey names body by its JSON, so two bodies are equal when their keys are.
function bodyKey(body: OutboxBody): string {
  return JSON.stringify(toJson(ClientMessageSchema, create(ClientMessageSchema, { body })));
}

// createOutbox makes the outbox that sends through inbox. It keeps its device_seq in storage, which may be null where
// the browser gives none, and composes its messages on clock.
export function createOutbox(inbox: OutboxInbox, storage: DeviceStorage | null, clock: OutboxClock): Outbox {
  // lastSeq is the last device_seq this outbox took. It keeps the counter rising when storage refuses a write or is
  // absent.
  let lastSeq = 0n;
  let locks: LockManager | undefined;
  const coordinate = (manager: LockManager) => {
    locks = manager;
  };
  const says = pendingSays(storage);
  const sent = new Map<string, Sent>();
  // finals is the first delivered or failed receipt of each id taken or answered.
  const finals = new Map<string, MessageReceipt>();
  const waiting = new Map<string, Set<(receipt: MessageReceipt) => void>>();
  const listeners = new Set<(receipt: MessageReceipt) => void>();

  // counter is the last device_seq the device took: the one storage keeps, or the one this outbox took when that is
  // later.
  function counter(): bigint {
    try {
      const kept = storage?.getItem(seqStorageKey) ?? "";
      const stored = /^\d+$/.test(kept) ? BigInt(kept) : 0n;
      return stored > lastSeq ? stored : lastSeq;
    } catch {
      return lastSeq;
    }
  }

  // takeSeq takes the seq after the counter, keeps it as the counter, and returns it.
  function takeSeq(): bigint {
    const next = counter() + 1n;
    lastSeq = next;
    try {
      storage?.setItem(seqStorageKey, next.toString());
    } catch {
      // The browser refused the write, so the seq is kept for this load only, in lastSeq.
    }
    return next;
  }

  // settle keeps receipt as the final receipt of its id when it is delivered or failed, and the first one is kept, then
  // resolves each waiter of the id.
  function settle(receipt: MessageReceipt): void {
    if (receipt.state !== ReceiptState.DELIVERED && receipt.state !== ReceiptState.FAILED) {
      return;
    }
    if (finals.has(receipt.id)) {
      return;
    }
    finals.set(receipt.id, receipt);
    says.finish(receipt);
    const resolvers = waiting.get(receipt.id) ?? [];
    waiting.delete(receipt.id);
    for (const resolve of resolvers) {
      resolve(receipt);
    }
  }

  // send sends body under id when given, and under the id of an unanswered earlier send of an equal body when there is
  // one, and under a fresh id otherwise. A Send refused already_exists after the counter moved takes the next seq and
  // sends again under the same id.
  const sending = new Map<string, Promise<SendResult>>();
  function send(body: OutboxBody, id?: string, draft?: SayDraft): Promise<SendResult> {
    if (!id || (!draft && !locks)) return transmit(body, id, draft);
    const existing = sending.get(id);
    if (existing) return existing;
    // A final receipt can arrive over Take while the Send response is stalled.
    const request = transmit(body, id, draft);
    const race = draft ? new AbortController() : undefined;
    const result = race ? Promise.race([request, settled(id, race.signal).then((receipt) => ({ id, receipt }))]) : request;
    const pending = result.finally(() => {
      race?.abort();
      sending.delete(id);
    });
    sending.set(id, pending);
    return pending;
  }

  async function transmit(body: OutboxBody, id?: string, draft?: SayDraft): Promise<SendResult> {
    // Retrying a message must retain the original reference, even if a
    // different reply is on screen now. Older pending sends saw no reference.
    // Only a guarded pane send has a durable conversation to recover into.
    const linked = body.case === "sendText" && body.value.expectedSession
      ? { id: body.value.expectedSession, text: body.value.text, observedPromptId: undefined }
      : undefined;
    const saved = id && draft && (body.case === "say" || linked) ? says.read(id) : undefined;
    if (id && body.case === "say") {
      const observedPromptId = saved ? saved.observedPromptId ?? "" : sent.get(id)?.observedPromptId;
      if (observedPromptId !== undefined) body = { case:"say", value:{ ...body.value, observedPromptId } };
    }
    const key = bodyKey(body);
    let messageId: string | undefined = id;
    if (messageId === undefined) {
      const repeat = [...sent].find(([, record]) => record.unanswered && record.body === key);
      messageId = repeat?.[0] ?? crypto.randomUUID();
    }
    const say = draft ? (body.case === "say" ? body.value : linked) : undefined;
    if (
      saved &&
      (saved.session !== say?.id ||
        saved.pane !== draft?.pane ||
        (saved.digest ? saved.digest !== draft?.digest : saved.text !== say?.text))
    ) {
      throw new ConnectError("The message changed since it was first sent", Code.InvalidArgument);
    }
    let record = sent.get(messageId);
    if (record && (body.case === "say" || body.case === "sendText") && record.body !== key) {
      throw new ConnectError("The message changed since it was first sent", Code.InvalidArgument);
    }
    if (record === undefined) {
      const deviceSeq = saved ? BigInt(saved.seq) : locks ? await locks.request(seqStorageKey, takeSeq) : takeSeq();
      record = { deviceSeq, body: key, unanswered: false };
      if (body.case === "say") record.observedPromptId = body.value.observedPromptId;
      sent.set(messageId, record);
    }
    let carried = record.deviceSeq;
    const composed = saved ? BigInt(saved.composed) : BigInt(Math.floor(clock.now() / 1000));
    for (;;) {
      if (say && draft && !saved?.accepted && !finals.has(messageId)) {
        says.save({
          ...draft,
          id: messageId,
          session: say.id,
          observedPromptId: say.observedPromptId,
          seq: String(carried),
          composed: String(composed),
          accepted: false,
        });
      }
      let answer: InboxSendResponse;
      try {
        answer = await inbox.send({
          message: create(ClientMessageSchema, { id: messageId, deviceSeq: carried, composed, body }),
        });
      } catch (error) {
        if (!finals.has(messageId) && ConnectError.from(error).code === Code.AlreadyExists && counter() !== carried) {
          carried = locks ? await locks.request(seqStorageKey, takeSeq) : takeSeq();
          record.deviceSeq = carried;
          continue;
        }
        record.unanswered = true;
        throw error;
      }
      record.unanswered = false;
      if (answer.receipt === undefined) {
        throw new ConnectError("the Send answer carries no receipt", Code.Internal);
      }
      if (say && (answer.receipt.id !== messageId || answer.receipt.state === ReceiptState.UNSPECIFIED)) {
        throw new ConnectError("No matching receipt for the message", Code.Internal);
      }
      settle(answer.receipt);
      if (say && answer.receipt.state === ReceiptState.SENT && !finals.has(messageId)) {
        const entry = says.read(messageId);
        if (entry) says.save({ ...entry, accepted: true, text: say.text, digest: undefined });
      }
      return { id: messageId, receipt: answer.receipt };
    }
  }

  function settled(id: string, signal?: AbortSignal): Promise<MessageReceipt> {
    const final = finals.get(id);
    if (final !== undefined) {
      return Promise.resolve(final);
    }
    return new Promise((resolve) => {
      if (signal?.aborted) return;
      const waiters = waiting.get(id) ?? new Set();
      const detach = () => {
        waiters.delete(finish);
        if (!waiters.size) waiting.delete(id);
      };
      const finish = (receipt: MessageReceipt) => {
        signal?.removeEventListener("abort", detach);
        resolve(receipt);
      };
      waiters.add(finish);
      waiting.set(id, waiters);
      signal?.addEventListener("abort", detach, { once: true });
    });
  }

  async function deliver(body: OutboxBody, options: DeliverOptions = {}): Promise<MessageReceipt> {
    const { id, receipt } = await send(body);
    if (receipt.state === ReceiptState.FAILED) {
      throw failureOf(receipt);
    }
    if (receipt.state === ReceiptState.DELIVERED) {
      return receipt;
    }
    if (receipt.queued) {
      void settled(id).then((final) => {
        if (final.state === ReceiptState.FAILED) {
          options.later?.(failureOf(final));
        }
      });
      return receipt;
    }
    const final = await settled(id);
    if (final.state === ReceiptState.FAILED) {
      throw failureOf(final);
    }
    return final;
  }

  function take(item: InboxTakeResponse): void {
    if (item.item.case !== "receipt") {
      return;
    }
    const receipt = item.item.value;
    settle(receipt);
    for (const listener of [...listeners]) {
      listener(receipt);
    }
  }

  function listen(listener: (receipt: MessageReceipt) => void): () => void {
    listeners.add(listener);
    return () => {
      listeners.delete(listener);
    };
  }

  return { says, coordinate, send, settled, deliver, take, listen };
}
