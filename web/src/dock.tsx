import { Code, ConnectError } from "@connectrpc/connect";

import { type SendOutcome, isReceiptFailure } from "./actions";
import type { JSX, Ref } from "preact";
import { useLayoutEffect, useRef, useState } from "preact/hooks";

import { icon as fieldIcon } from "./field/field";
import type { FieldReading } from "./fieldreading";
import type { ViewContext } from "./desktop/context";
import { selected } from "./desktop/restore";
import { Ctl } from "./ctl";
import {
  type DockFacts,
  type TrayRowFacts,
  dockLines,
  elapsed,
  placeholder,
  stateLine,
  trayLabel,
  trayWhy,
  waitsLine,
} from "./dockwords";
import { useFlash } from "./flash";
import { type MessageReceipt, ReceiptState } from "./gen/vada/v1/inbox_pb";
import type {
  ConversationItem,
  HostEntry,
  PendingEvent,
  QueuedMessage,
  WaitingMessage,
} from "./gen/vada/v1/vada_pb";
import { heardAgo, hostOffline } from "./hostreach";
import type { Outbox } from "./outbox";
import { draftDigest, type SayDraft } from "./pendingsay";
import { outcomeOf } from "./refusal";
import { sendNow } from "./sendnow";
import { type SentText, promptHeld, sameText, withoutTexts } from "./sending";
import { ReplyText } from "./text";

// deskQuery holds at a desk width. Narrower than it, the dock says its short queue prompt.
const deskQuery = "(min-width: 760px)";

// noEvents is what a dock holds when it is given no pending events. One array serves every render, so the waits line
// stays cleared after a send until the page passes a new list.
const noEvents: PendingEvent[] = [];

// A message this dock sent while its conversation was working. It stays in the tray until the conversation's items hold
// its prompt, it leaves the session queue after it was in it (wasQueued), the turn ends or its send fails.
interface LocalQueued extends SentText {
  wasQueued: boolean;
}

// settleLocal drops each local entry whose prompt items hold, and each one that has left the session queue after it was
// in it, and marks the ones the queue carries as queued. It returns entries itself when nothing changes.
function settleLocal(entries: LocalQueued[], items: ConversationItem[], queue: QueuedMessage[]): LocalQueued[] {
  let changed = false;
  const kept: LocalQueued[] = [];
  for (const entry of entries) {
    const inQueue = queue.some((message) => message.promptId === entry.promptId);
    if (promptHeld(entry.promptId, items) || (entry.wasQueued && !inQueue)) {
      changed = true;
    } else if (inQueue && !entry.wasQueued) {
      changed = true;
      kept.push({ ...entry, wasQueued: true });
    } else {
      kept.push(entry);
    }
  }
  return changed ? kept : entries;
}

// WithdrawOutcome is what a withdraw of a session's queued message came to, when it did not take the text back: took when
// Claude had already taken the message in, failed when the call was refused.
type WithdrawOutcome = "took" | "failed";

// pendingKey names a set of pending events by each one's id and wait, so the same events carried by a later state read
// as unchanged.
function pendingKey(pending: readonly PendingEvent[]): string {
  return pending.map((event) => `${event.id}:${event.waits}`).join("|");
}

// lineIcons are the drawings of the icons the dock's lines lead with: the bell of the waits line and the warning of an
// error note.
const lineIcons = {
  bell: "M4 11V7.5a4 4 0 0 1 8 0V11l1 1.5H3zM6.5 13.5a1.5 1.5 0 0 0 3 0",
  warn: "M8 2.5l6 10.5H2zM8 6.5v3M8 11.2v.3",
} as const;

// LineIcon draws one of the dock's line icons, stroked in the line's colour and hidden from assistive technology, since
// the line's words say the same.
function LineIcon({ name }: { name: keyof typeof lineIcons }): JSX.Element {
  return (
    <svg class="icon" data-icon={name} viewBox="0 0 16 16" aria-hidden="true">
      <path d={lineIcons[name]} />
    </svg>
  );
}

// DockHandle is what the page calls on a dock when its row's Escape takes queued messages back. append puts their texts
// in the box after its text, joined by blank lines, and notes that they are back in the box. forget drops the local
// entry each text matches, since the session queue no longer carries those messages.
export interface DockHandle {
  append: (texts: string[]) => void;
  forget: (texts: string[]) => void;
}

// Dock is the box under the reader and its state line. The line and the box's placeholder read the row's facts, and the
// box carries the line's tone as data-state. Enter and the send button send the text once; Shift+Enter or Alt+Enter puts
// a line break at the cursor instead. A refused send shows its line under the box and keeps the draft; a Say refused by
// a headless session on an offline host names the host and when it was last heard. A send whose outcome is unknown
// keeps the draft and shows its note, and a send the host has queued shows its queued note.
// A sent message's receipt
// is followed through settled: its delivered receipt calls onDelivered, and a failed one calls onUnsent and puts the
// draft back in the box with the refused line, leaving no id for the next send of that text to reuse.
//
// The tray draws under the state line, under one head that counts its rows, oldest first: the conversation's waiting
// messages, then the session's queued messages, then the messages this dock sent while the conversation was working,
// except those the session queue carries under their prompt id, then the session's discarded messages. A row's words
// say what Claude does with it. A session's queued message carries a take back, which puts its text in the box, and a
// note when Claude had already taken it in or the take back was refused. A discarded message is marked not delivered
// and carries a put back. The head says what the rows will do, and carries Take all back for a pane and Send now for a
// working session that has an interrupt: Send now interrupts the turn and says each cancelled text again, and the texts
// it could not say go back into the box. The waits line counts the pending events that wait on the owner.
export function Dock(props: {
  desktop?: ViewContext | FieldReading;
  facts: DockFacts; // the row's facts, which the state line and the placeholder read
  reading?: boolean;
  intent?: string;
  now: number; // unix seconds, for the state line's ages and clocks
  session?: { id: string; says: Outbox["says"] };
  visiblePrompt?: () => string;
  send: (text: string, promptId: string, draft?: SayDraft, observed?: string) => Promise<SendOutcome>;
  host?: string; // the row's host, named by a queued send's note and a refused Say's line
  hostEntry?: HostEntry; // the row's host as the page holds it, judged offline at now or not
  pull: (() => Promise<string>) | null; // null: no pull for this row (sessions)
  newPromptId: () => string;
  inputRef?: Ref<HTMLTextAreaElement>; // the page focuses the selected conversation
  register?: (handle: DockHandle | null) => void; // gets the handle while mounted, and null once unmounted
  queued?: WaitingMessage[]; // the row's waiting and canceled messages, oldest first; none drawn when absent
  sessionQueue?: QueuedMessage[]; // the session's queued messages, oldest first; none drawn when absent
  withdraw?: (promptId: string) => Promise<string[]>; // takes a session's queued message back, resolving its texts; no take back control when absent
  items?: ConversationItem[]; // the conversation's items, whose prompts end the queued messages sent here
  onSending?: (entry: SentText, restored?: boolean) => void; // called as a send starts, before it is awaited
  onUnsent?: (promptId: string) => void; // called when a send rejects, or its receipt fails later
  settled?: Outbox["settled"]; // resolves the delivered or failed receipt of a message id
  onDelivered?: (promptId: string) => void; // called when a sent message's delivered receipt arrives
  onInterrupt?: () => void; // the state line's Interrupt: the row's Escape path; no Interrupt control when absent
  interrupt?: () => Promise<string[]>; // Send now's interrupt, resolving the texts it cancelled; no Send now when absent
  resume?: () => Promise<void>; // the state line's Resume on a cut-off session; no Resume control when absent
  pending?: PendingEvent[]; // the session's pending events, for the waits line
}): JSX.Element {
  const {
    facts,
    now,
    send,
    host,
    hostEntry,
    pull,
    newPromptId,
    inputRef,
    register,
    queued = [],
    sessionQueue = [],
    withdraw,
    items = [],
    onSending,
    onUnsent,
    settled,
    onDelivered,
    onInterrupt,
    interrupt,
    resume,
    pending = noEvents,
  } = props;
  const { state } = facts;
  const line = stateLine(facts, now);
  // While reading history the dock remains in view. Keep the operation's
  // intent and clock there, leaving the interrupt control in its usual place.
  if (line.tone === "working") {
    if (props.intent && (props.reading || facts.tool)) {
      line.tool = "";
      line.what = props.reading ? props.intent : "";
    }
    if (props.reading && facts.tool?.start) line.clock = elapsed(now - facts.tool.start);
  }
  const narrow = !window.matchMedia(deskQuery).matches;
  const { desktop, session } = props;
  const field = desktop && "active" in desktop ? desktop : undefined;
  // Native input already updates the textarea. Keep its current value for
  // sends and parent redraws without rebuilding the dock on each keystroke.
  const draft = useRef(desktop?.pane.draft ?? "");
  const [edit, redraw] = useState(0);
  // Pin the reply once, even when no reply was visible. A retained or
  // restored draft must never pick up a newer answer on edit or Send.
  const observed = useRef(desktop?.pane.draftPromptId);
  const revision = useRef(0);
  const composing = useRef(false);
  const saveSelection = (box: HTMLTextAreaElement) => {
    if (!field) return;
    const saved = field.saved;
    field.select(box);
    if (saved !== field.saved) redraw(n => n + 1);
  };
  const record = (value: string, returned?: string, box?: HTMLTextAreaElement) => {
    if (draft.current === value) return;
    revision.current++;
    forgetRetry();
    if (!value) observed.current = undefined;
    else if (!draft.current) observed.current = returned ?? props.visiblePrompt?.();
    else if (returned !== undefined && returned !== observed.current) observed.current = "";
    draft.current = value;
    if (field) {
      const saved = field.saved;
      field.onDraft(value, observed.current, box);
      if (saved !== field.saved) redraw(n => n + 1);
    } else desktop?.onDraft(value, observed.current);
  };
  const setText = (next: string | ((current: string) => string), returned?: string) => {
    if (!mounted.current) return;
    const value = typeof next === "string" ? next : next(draft.current);
    if (draft.current === value && !caret.current) return;
    record(value, returned);
    redraw((n) => n + 1);
  };
  const scrollFrame = useRef<number>();
  const followCaret = (box: HTMLTextAreaElement, composing: boolean) => {
    if (scrollFrame.current !== undefined) window.cancelAnimationFrame(scrollFrame.current);
    scrollFrame.current = undefined;
    if (composing || box.selectionStart !== box.value.length) return;
    scrollFrame.current = window.requestAnimationFrame(() => {
      scrollFrame.current = undefined;
      if (box.isConnected && box.selectionStart === box.value.length) box.scrollTop = box.scrollHeight;
    });
  };
  const [error, setError] = useState("");
  const [note, setNote] = useState("");
  const [local, setLocal] = useState<LocalQueued[]>([]);
  // The outcome of each session message a take back did not take back, by prompt id.
  const [outcomes, setOutcomes] = useState<Map<string, WithdrawOutcome>>(() => new Map());
  // The prompt ids of the discarded messages put back in the box, whose rows are hidden for the dock's life.
  const [putBackIds, setPutBackIds] = useState<string[]>([]);
  // The pending events, by id and wait, that the last successful send left the waits line hidden for. It is drawn again
  // once the pending events differ from them, and not when a later state carries the same ones again.
  const [waitsCleared, setWaitsCleared] = useState<string | null>(null);
  // Whether a Send now is in flight: its control is spent until it settles, so a second press interrupts nothing.
  const [sendingNow, setSendingNow] = useState(false);
  const sendNowInFlight = useRef(false);
  const [focused, setFocused] = useState(false);
  const inFlight = useRef(false);
  const retryable = useRef<SentText | null>(null);
  const accepted = useRef(new Map<string, { text: string; reference?: string }>());
  const waitsById = useRef(new Map<string, AbortController>());
  function stopWatching(id: string) {
    waitsById.current.get(id)?.abort();
    waitsById.current.delete(id);
  }
  function watch(id: string, receive: (receipt: MessageReceipt) => void) {
    if (!settled) return;
    if (!desktop || field) {
      void settled(id).then(receive);
      return;
    }
    if (!mounted.current) return;
    stopWatching(id);
    const owner = new AbortController();
    waitsById.current.set(id, owner);
    void settled(id, owner.signal).then(receipt => {
      if (owner.signal.aborted) return;
      waitsById.current.delete(id);
      receive(receipt);
    });
  }
  function forgetRetry() {
    if (!retryable.current) return;
    stopWatching(retryable.current.promptId);
    session?.says.forget(retryable.current.promptId);
    retryable.current = null;
  }
  // mounted is whether the dock is still drawn: a receipt that fails after the dock is gone has no box to put its text
  // in.
  const mounted = useRef(true);
  useLayoutEffect(
    () => () => {
      mounted.current = false;
      for (const owner of waitsById.current.values()) owner.abort();
      waitsById.current.clear();
      if (scrollFrame.current !== undefined) window.cancelAnimationFrame(scrollFrame.current);
    },
    [],
  );
  const [flashing, flash] = useFlash();
  // caret is the cursor a line break left for the render to park: setting the value moves the cursor to the end.
  const caret = useRef<{ box: HTMLTextAreaElement; at: number } | null>(null);

  // append puts texts in the box after its text, joined by blank lines.
  const append = (texts: string[], reference?: string) => {
    const returned = texts.join("\n\n");
    setText((current) => (current === "" ? returned : `${current}\n\n${returned}`), reference);
  };

  // The page holds the handle while this dock is mounted, and drops it when the dock unmounts. Its append also notes
  // that the texts are back in the box.
  useLayoutEffect(() => {
    register?.({
      append: (texts) => {
        append(texts);
        setNote(dockLines.backInBox(texts.length));
      },
      forget: (texts) => {
        setLocal((current) => withoutTexts(current, texts));
      },
    });
    return () => register?.(null);
  }, [register]);

  useLayoutEffect(() => {
    const pendingCaret = caret.current;
    if (pendingCaret !== null) {
      caret.current = null;
      const { box, at } = pendingCaret;
      box.setSelectionRange(at, at);
      saveSelection(box);
      // A programmatic newline bypasses native caret scrolling.
      if (at === box.value.length) box.scrollTop = box.scrollHeight;
    }
  }, [edit]);

  // A turn that ends takes the messages sent during it off the queue.
  useLayoutEffect(() => {
    if (state !== "working") {
      setLocal((current) => (current.length === 0 ? current : []));
    }
  }, [state]);

  // A message whose prompt the conversation holds, or that left the session queue, is no longer queued.
  useLayoutEffect(() => {
    setLocal((current) => settleLocal(current, items, sessionQueue));
  }, [items, sessionQueue]);

  // unsentLine shows what a failed send came to: a refusal in the error line, and any other failure as the unknown note,
  // since the send may have landed.
  function unsentLine(failure: unknown): void {
    if (outcomeOf(failure).outcome === "refused") {
      setError(dockLines.sendRefused);
    } else {
      setNote(dockLines.sendUnknown);
    }
  }

  // sendFailedLine shows what a failed send of the draft came to. A Say to a headless session whose host the page
  // judges offline at now is refused by the server before anything is sent, and answers unavailable, so that refusal
  // names the host and when it was last heard. Any other failure shows unsentLine's line.
  function sendFailedLine(failure: unknown): void {
    const refused = outcomeOf(failure).outcome === "refused" || ConnectError.from(failure).code === Code.Unavailable;
    const offline = host !== undefined && hostEntry !== undefined && hostOffline(hostEntry, now);
    if (facts.kind === "session" && offline && refused) {
      const heard = Number(hostEntry.heard);
      setError(
        heard > 0 ? dockLines.sendRefusedOffline(host, heardAgo(heard, now)) : dockLines.sendRefusedNeverHeard(host),
      );
      return;
    }
    unsentLine(failure);
  }

  // An unanswered Send can still land. Only its own receipt, prompt or
  // queue entry confirms it. An edit detaches the draft from that id.
  function confirm(id: string, delivered: boolean) {
    if (!mounted.current || retryable.current?.promptId !== id) return;
    forgetRetry();
    if (!delivered) desktop?.onDelivery({ phase: "failed", promptId: id });
    setError("");
    setNote("");
    if (delivered) setText("");
    else setError(dockLines.sendRefused);
  }

  function watchRetry(id: string) {
    if (!session) return;
    watch(id, (receipt) => confirm(id, receipt.state === ReceiptState.DELIVERED));
  }

  function held(id: string) {
    return promptHeld(id, items) || sessionQueue.some((m) => m.promptId === id);
  }

  useLayoutEffect(() => {
    if (!session) return;
    const id = retryable.current?.promptId;
    if (id && held(id)) confirm(id, true);
    for (const id of accepted.current.keys()) {
      if (held(id)) {
        stopWatching(id);
        accepted.current.delete(id);
        session.says.forget(id);
      }
    }
  }, [items, sessionQueue]);

  // Restore the draft for an explicit retry. A SENT answer already cleared
  // the box, so resume following that receipt without resending anything.
  const restoring = useRef<Promise<void>>();
  useLayoutEffect(() => {
    if (!session) return;
    const restore = async () => {
      const says = session.says.list(session.id, desktop?.pane.id ?? "");
      const pending = desktop && "draftPendingId" in desktop.pane && desktop.pane.draftPendingId;
      if (pending && draft.current && !says.some(say => say.id === pending)) {
        retryable.current = {text:draft.current,promptId:pending};
        if (held(pending)) confirm(pending,true);
        else {
          setNote(dockLines.sendUnknown);
          watchRetry(pending);
        }
      }
      for (const say of says) {
        const reference = props.visiblePrompt ? say.observedPromptId ?? "" : undefined;
        if (say.accepted) {
          // The native draft can outlive its Send answer. Only the linked
          // draft was accepted, even if a later edit has the same words.
          const sameDraft = desktop && !field && draft.current === say.text &&
            (observed.current ?? "") === (reference ?? "");
          const confirmed = say.final === "delivered" || held(say.id);
          if (sameDraft && pending === say.id) {
            if (say.final === "failed" && !confirmed) desktop.onDelivery({ phase: "failed", promptId: say.id });
            else setText("");
          }
          if (confirmed) {
            session.says.forget(say.id);
          } else if (say.final === "failed") {
            if (!sameDraft) append([say.text], reference);
            setError(dockLines.sendRefused);
            session.says.forget(say.id);
          } else {
            onSending?.({ text: say.text, promptId: say.id }, true);
            follow(say.id, say.text, reference);
          }
          continue;
        }
        // Other windows may have another unresolved send to this session.
        // Leave its entry alone when the box already holds a recovered draft.
        if (retryable.current) continue;
        if (field && field.pending !== say.id) continue;
        if (pending && pending !== say.id) continue;
        const version = revision.current;
        const saved = draft.current;
        const text = say.digest ? saved : say.text;
        // Legacy linked panes stored "" for the absence of a prompt.
        if (say.digest && ((observed.current !== undefined && observed.current !== (reference ?? "")) ||
            (await draftDigest(text)) !== say.digest)) {
          session.says.forget(say.id);
          continue;
        }
        if (!mounted.current || version !== revision.current) return;
        // Leave the underlying pane draft intact until the owner edits or sends it.
        draft.current = text;
        observed.current = reference;
        redraw((n) => n + 1);
        retryable.current = { text, promptId: say.id };
        if (say.final || held(say.id)) {
          confirm(say.id, say.final !== "failed");
        } else {
          setNote(dockLines.sendUnknown);
          watchRetry(say.id);
        }
      }
    };
    restoring.current = restore();
  }, []);

  async function submit(): Promise<void> {
    if (!mounted.current || (desktop && !("active" in desktop ? desktop.active : selected(desktop)))) return;
    const sent = draft.current;
    if (inFlight.current || sent.trim() === "") {
      return;
    }
    const reference = observed.current;
    const version = revision.current;
    const unchanged = () => revision.current === version;
    flash();
    inFlight.current = true;
    let retry: SayDraft | undefined;
    if (session && desktop) {
      const [digest] = await Promise.all([draftDigest(sent), "flushDraft" in desktop ? desktop.flushDraft?.() : undefined, restoring.current]);
      if (!mounted.current || !unchanged()) {
        inFlight.current = false;
        return;
      }
      retry = { pane: desktop.pane.id, text: "", digest, tabLocal:field?.tabLocal };
    } else if (session) {
      retry = { pane: "", text: sent };
    }
    if (retryable.current?.text !== sent) forgetRetry();
    // Only a pending draft can retry in Field. Retyping an accepted
    // message is a new send even if the earlier receipt is outstanding.
    const checking = field ? undefined : [...accepted.current].find(
      ([, say]) => say.text === sent && say.reference === reference,
    )?.[0];
    const promptId = retryable.current?.promptId ?? checking ?? newPromptId();
    if (!checking) retryable.current = { text: sent, promptId };
    setError("");
    setNote("");
    desktop?.onDelivery({ phase: "sending", promptId });
    if (!checking) onSending?.({ text: sent, promptId });
    if (!checking && state === "working") {
      setLocal((current) => [...current, { promptId, text: sent, wasQueued: false }]);
    }
    try {
      const outcome = await send(sent, promptId, retry, reference);
      desktop?.onDelivery({ phase: "accepted", promptId, receipt: outcome }, sent, reference);
      retryable.current = null;
      setWaitsCleared(pendingKey(pending));
      // Text typed while the send was in flight stays in the box.
      if (unchanged()) setText("");
      if (outcome.queued && host !== undefined) {
        setNote(dockLines.sendQueued(host));
      }
      if (!checking) follow(promptId, sent, reference);
    } catch (failure) {
      // A failed receipt leaves no id to reuse, so the next send of the text mints a new one. A send that got no answer
      // keeps its id, so its repeat carries the same message.
      if (checking) {
        if (!isReceiptFailure(failure)) sendFailedLine(failure);
        return;
      }
      if (isReceiptFailure(failure)) forgetRetry();
      else if (retryable.current) watchRetry(promptId);
      desktop?.onDelivery({ phase: retryable.current ? "unknown" : "failed", promptId });
      sendFailedLine(failure);
      onUnsent?.(promptId);
      setLocal((current) => current.filter((entry) => entry.promptId !== promptId));
    } finally {
      inFlight.current = false;
    }
  }

  // follow settles a sent message when its receipt lands. A delivered receipt calls onDelivered. A failed one takes the
  // message away, puts its draft back in the box after any text typed since, and shows the refused line. A failed one
  // after the dock is gone leaves the message as it is, since no box is left to take its text. Nothing is followed
  // without settled.
  function follow(promptId: string, original: string, reference?: string): void {
    if (settled === undefined) {
      return;
    }
    if (session) accepted.current.set(promptId, { text: original, reference });
    watch(promptId, (receipt) => {
      accepted.current.delete(promptId);
      if (receipt.state === ReceiptState.DELIVERED) {
        session?.says.forget(promptId);
        onDelivered?.(promptId);
        return;
      }
      if (!mounted.current) {
        return;
      }
      session?.says.forget(promptId);
      onUnsent?.(promptId);
      setLocal((current) => current.filter((entry) => entry.promptId !== promptId));
      if (!session || draft.current !== original || observed.current !== reference) append([original], reference);
      setNote("");
      setError(dockLines.sendRefused);
    });
  }

  // pullBack puts the pulled text in the box, and shows failure as the error line when the pull is refused.
  async function pullBack(failure: string): Promise<void> {
    if (pull === null) {
      return;
    }
    flash();
    try {
      const pulled = await pull();
      // Text typed while the pull was in flight follows the pulled text.
      setText((current) => (current === "" ? pulled : `${pulled}\n${current}`));
      setError("");
    } catch {
      setError(failure);
    }
  }

  // sendNowRow interrupts the working turn and says each text it cancelled again. The texts that were not said go back
  // into the box after the draft, with their note.
  async function sendNowRow(interruptTurn: () => Promise<string[]>): Promise<void> {
    if (sendNowInFlight.current) {
      return;
    }
    sendNowInFlight.current = true;
    setSendingNow(true);
    setError("");
    setNote("");
    try {
      // A session's Say is never queued, so the outcome each re-say resolves is not read.
      const say = async (text: string, promptId: string): Promise<void> => {
        await send(text, promptId);
      };
      const { held } = await sendNow(interruptTurn, say, newPromptId);
      if (held.length > 0) {
        append(held);
        setNote(dockLines.sendNowHeld(held.length));
      }
    } catch (failure) {
      unsentLine(failure);
    } finally {
      sendNowInFlight.current = false;
      setSendingNow(false);
    }
  }

  // withdrawRow takes a session's queued message back through take. Its texts go to the box; none means Claude already
  // took the message in, and a refused call is shown as its own note on the row. The row stays until the stream drops it.
  async function withdrawRow(take: (promptId: string) => Promise<string[]>, promptId: string): Promise<void> {
    try {
      const texts = await take(promptId);
      if (texts.length > 0) {
        append(texts);
      }
      setOutcome(promptId, texts.length === 0 ? "took" : null);
    } catch {
      setOutcome(promptId, "failed");
    }
  }

  // setOutcome records the outcome of a withdraw of one message, or clears it when null.
  function setOutcome(promptId: string, outcome: WithdrawOutcome | null): void {
    setOutcomes((current) => {
      const next = new Map(current);
      if (outcome === null) {
        next.delete(promptId);
      } else {
        next.set(promptId, outcome);
      }
      return next;
    });
  }

  // resumeRow runs the state line's Resume. A refusal shows its message under the box; any other failure shows the
  // unknown line, since the session may have resumed.
  async function resumeRow(run: () => Promise<void>): Promise<void> {
    try {
      await run();
      setError("");
    } catch (failure) {
      const outcome = outcomeOf(failure);
      setError(outcome.outcome === "refused" ? dockLines.resumeRefused(outcome.message) : dockLines.resumeUnknown);
    }
  }

  // putBackRow puts a discarded message's text in the box and hides its row.
  function putBackRow(messageText: string, promptId: string): void {
    append([messageText]);
    setPutBackIds((current) => [...current, promptId]);
  }

  // lineBreakAt replaces the box's selection with a line break and leaves the cursor just after it.
  function lineBreakAt(box: HTMLTextAreaElement): void {
    const { value, selectionStart, selectionEnd } = box;
    caret.current = { box, at: selectionStart + 1 };
    setText(`${value.slice(0, selectionStart)}\n${value.slice(selectionEnd)}`);
  }

  function onKeyDown(event: JSX.TargetedKeyboardEvent<HTMLTextAreaElement>): void {
    if (composing.current || event.isComposing || event.keyCode === 229) return;
    if (event.key === "Enter" && !event.ctrlKey && !event.metaKey) {
      event.preventDefault();
      if (event.shiftKey || event.altKey) {
        lineBreakAt(event.currentTarget);
      } else {
        void submit();
      }
    }
  }

  // The local messages show only while the conversation is working. A message the conversation's session queue carries
  // under its prompt id is drawn from that queue, in whatever state it is, and not from here.
  const sentHere = state === "working" ? local : [];
  const paneRows = queued.map((message, index) => ({
    key: `queued-${index}`,
    text: message.text,
    canceled: message.canceled,
  }));
  const localRows = sentHere
    .filter((entry) => !sessionQueue.some((message) => message.promptId === entry.promptId))
    .filter((entry) => !queued.some((message) => !message.canceled && sameText(message.text, entry.text)))
    .map((entry) => ({ key: `local-${entry.promptId}`, text: entry.text }));
  // A session's canceled message draws nothing: only the queued ones and the discarded ones are drawn.
  const sessionRows = sessionQueue.filter((message) => message.state === "queued");
  const undelivered = sessionQueue.filter(
    (message) => message.state === "discarded" && !putBackIds.includes(message.promptId),
  );
  // The facts of each drawn row, in the order drawn, for the tray's head.
  const drawn: TrayRowFacts[] = [
    ...paneRows.map((row) => ({ waits: "", cancelled: row.canceled })),
    ...sessionRows.map((message) => ({ waits: message.waits, cancelled: false })),
    ...localRows.map(() => ({ waits: "", cancelled: false })),
    ...undelivered.map(() => ({ waits: "", cancelled: true })),
  ];
  const trayKind = facts.kind === "session" ? "session" : "pane";
  // The waits line is drawn until a send resolves, and again once the pending events change.
  const waits = waitsCleared === pendingKey(pending) ? "" : waitsLine(pending, facts.putOff);
  // trayRow draws one row: its label when it is cancelled, its text, its control and its note, when it has them.
  const trayRow = (key: string, rowText: string, cancelled: boolean, control: JSX.Element | null, rowNote: string) => (
    <div key={key} class={cancelled ? "tray-row you cancelled" : "tray-row you"}>
      {cancelled && <span class="lbl">{dockLines.notDelivered}</span>}
      <span class="text wrap">
        <ReplyText text={rowText} />
      </span>
      {control !== null && <span class="end">{control}</span>}
      {rowNote !== "" && <span class="note">{rowNote}</span>}
    </div>
  );

  return (
    <div class="dock">
      <div class={`dock-box${flashing ? " flash" : ""}${focused ? " focused" : ""}`} data-state={line.tone}>
        <div class="statebar">
          <span class="word">{line.word}</span>
          {(line.tool !== "" || line.what !== "") && (
            <span class="what">
              {line.tool !== "" && <span class="name">{line.tool}</span>}
              {line.tool !== "" && line.what !== "" && " "}
              {line.what}
            </span>
          )}
          {line.clock !== "" && <span class="clock">{line.clock}</span>}
          <span class="end">
            {line.control === "interrupt" && onInterrupt !== undefined && (
              <Ctl label="Interrupt" icon="stop" tone="bad" kbd={field ? undefined : "esc"} onClick={onInterrupt} />
            )}
            {line.control === "interrupting" && <Ctl label="Interrupting…" disabled />}
            {line.control === "resume" && resume !== undefined && (
              <Ctl label="Resume" icon="play" tone="go" onClick={() => void resumeRow(resume)} />
            )}
          </span>
        </div>
        {waits !== "" && (
          <div class="dock-waits">
            <LineIcon name="bell" />
            <span>{waits}</span>
          </div>
        )}
        {drawn.length > 0 && (
          <div class="tray">
            <div class="tray-head">
              <span class="lbl">{trayLabel(drawn.length)}</span>
              <span class="why">{trayWhy(trayKind, drawn)}</span>
              <span class="end">
                {pull !== null && drawn.some((row) => !row.cancelled) && (
                  <Ctl label="Take all back" icon="edit" onClick={() => void pullBack(dockLines.takeAllBackFailed)} />
                )}
                {interrupt !== undefined && state === "working" && (
                  <Ctl label="Send now" icon="send" disabled={sendingNow} onClick={() => void sendNowRow(interrupt)} />
                )}
              </span>
            </div>
            {paneRows.map((row) => trayRow(row.key, row.text, row.canceled, null, ""))}
            {sessionRows.map((message) => {
              const outcome = outcomes.get(message.promptId);
              const rowNote =
                outcome === "took" ? dockLines.alreadyTook : outcome === "failed" ? dockLines.takeBackFailed : "";
              const control =
                withdraw !== undefined && outcome !== "took" ? (
                  <Ctl
                    only
                    label="Take this back into the box"
                    icon="edit"
                    onClick={() => void withdrawRow(withdraw, message.promptId)}
                  />
                ) : null;
              return trayRow(`session-${message.promptId}`, message.text, false, control, rowNote);
            })}
            {localRows.map((row) => trayRow(row.key, row.text, false, null, ""))}
            {undelivered.map((message) =>
              trayRow(
                `undelivered-${message.promptId}`,
                message.text,
                true,
                <Ctl
                  only
                  label="Put back in the box"
                  icon="edit"
                  onClick={() => putBackRow(message.text, message.promptId)}
                />,
                "",
              ),
            )}
          </div>
        )}
        <div class="dock-input">
          <textarea
            ref={inputRef}
            aria-label={field ? "Message" : undefined}
            onSelect={field && (event => saveSelection(event.currentTarget))}
            placeholder={field ? field.director ? "Message the Director…" : "Write a reply…" : placeholder(facts, narrow)}
            rows={1}
            value={draft.current}
            onInput={({ currentTarget: box, isComposing }) => {
              record(box.value, undefined, box);
              followCaret(box, isComposing);
            }}
            onCompositionStart={() => { composing.current = true; }}
            onCompositionEnd={() => { composing.current = false; }}
            onKeyUp={field && (event => saveSelection(event.currentTarget))}
            onPointerUp={field && (event => saveSelection(event.currentTarget))}
            onKeyDown={onKeyDown}
            onFocus={() => setFocused(true)}
            onBlur={event => {
              saveSelection(event.currentTarget);
              setFocused(false);
            }}
          />
          {field && <small>{fieldIcon("chat",16)}{field.saved ? "Saved in Chats" : "Draft not saved"}</small>}
          <button type="button" class="go" aria-label="send" onClick={() => void submit()}>
            {field ? <>Send {fieldIcon("arrow")}</> : "↑"}
          </button>
        </div>
      </div>
      {error !== "" && (
        <p class="inote error" role="alert">
          <LineIcon name="warn" />
          <span>{error}</span>
        </p>
      )}
      {note !== "" && (
        <p class="inote" role="status">
          {note}
        </p>
      )}
    </div>
  );
}
