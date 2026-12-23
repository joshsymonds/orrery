import { groupActivity } from "./activity.gen.mjs";
import { isShell, toolName, toolSummary } from "./shell";
import { activityNote } from "./activity";
import { Component, createContext, createElement, Fragment, type ComponentChildren, type JSX } from "preact";
import { useCallback, useContext, useLayoutEffect, useMemo, useRef, useState } from "preact/hooks";

import type { ViewContext } from "./desktop/context";
import { agentFinishedTask, TaskLine } from "./backgroundrow";
import { CheckBlock, EventBlock, YouBlock } from "./blocks";
import { type EpicCalls, EpicWidget } from "./card";
import { ContractBlock } from "./contractblock";
import { type Conversation, shownConversation } from "./conversation";
import { DesignBlock, type RecordLink, type RecordLook, recordLook, refusedDesignOf, refusedLook } from "./designrecord";
import type { DesignRecord } from "./designrecords";
import { stepOfRecords } from "./designrows";
import { designToolLine, startedStepOf } from "./designtools";
import { elapsed } from "./dockwords";
import type { Match } from "./find";
import { historyLimit, noTrouble, type Trouble } from "./follow";
import { EventRing, epicEventOf, StepCard, stepEventOf } from "./eventring";
import type { Contract } from "./gen/orrery/v1/contracts_pb";
import type { EpicStep } from "./gen/orrery/v1/epics_pb";
import type { ConversationItem, EngineText } from "./gen/orrery/v1/orrery_pb";
import { EngineFold, NoticeLine, readerNowContext, type RunCall, sameCalls, ThinkingLine, ToolLine, ToolRun, useReveal } from "./lines";
import { type QuestionAnswer, QuestionThread } from "./questionthread";
import { imageContext } from "./markdown";
import { Reply } from "./reply";
import { Rule } from "./rules";
import type { Sending } from "./sending";
import { ReplyText } from "./text";

const tokensPerThousand = 1000;
const secondsToMillis = 1000;
const endTolerance = 4;
// A few lines of leeway on the way back. Scrolling up still releases immediately.
const nearBottomPixels = 96;
const historyScreens = 2;
// pageOverlapPixels is how much of the last screen a page keeps on screen, so the owner keeps his place across a page.
const pageOverlapPixels = 40;
// Narrow browsers scroll the document. Desktop panes always have their own scroll box.
export const pagingQuery = "(min-width: 760px)";

export interface ReaderHandle {
  page: (direction: "up" | "down" | "end") => boolean;
  followLatest: () => void;
}

export function JumpToLatest({ reader }: { reader: { current: ReaderHandle | null } }): JSX.Element {
  return (
    <button
      type="button"
      class="jump-latest"
      onMouseDown={(event) => event.preventDefault()}
      onClick={() => reader.current?.followLatest()}
    >
      <span aria-hidden="true">↓</span> Jump to latest
    </button>
  );
}

// ContractCalls are the calls a reader draws its contract lines through: the contracts the list holds, and onOpen,
// which a press on a line calls with the contract's id.
export interface ContractCalls {
  contracts: readonly Contract[];
  onOpen: (id: string) => void;
}

// DesignCalls are what a conversation's design items draw through, which App provides to the readers it draws: the record
// each design's read holds, by the design's id, and the answer a question takes, the same answer DesignPage sends.
// openDesign holds a design open from a record's link, and brings the anchor of a question on its page into view when it is
// not "" (round 8, section 4).
export interface DesignCalls {
  records: ReadonlyMap<string, DesignRecord>;
  answer: (design: string, question: bigint, answer: QuestionAnswer) => Promise<void>;
  openDesign?: (design: string, anchor: string) => void;
}

// designCallsContext holds the design calls of the App a reader is drawn in. A reader drawn outside App holds none, so each
// question it names draws as loading.
const designCallsContext = createContext<DesignCalls | null>(null);

// useDesignCalls is the design calls of the App the reader is drawn in, or null outside App: a step's end reads the record
// of the design whose step it was through them.
export function useDesignCalls(): DesignCalls | null {
  return useContext(designCallsContext);
}

// StepClock draws the running clock of the step a design's tool call started (round 8, section 4: "design_steelman
// discovery · 3:12"): the step its result names, found in its design's record, timed from its start to the reader's now.
// A step that has ended, one no record holds, or a reader with no now or no design calls draws nothing.
function StepClock({ result }: { result: ConversationItem }): JSX.Element | null {
  const calls = useContext(designCallsContext);
  const now = useContext(readerNowContext);
  const id = result.error ? "" : startedStepOf(result.text);
  const held = id === "" || calls === null ? null : stepOfRecords(calls.records, id);
  if (held === null || now === undefined || held.step.status !== "running") {
    return null;
  }
  return <span class="end step-clock">{elapsed(now - Number(held.step.created))}</span>;
}

// stepClockOf is a tool call's line's tail: the StepClock of a design's call with a result, and nothing for any other.
function stepClockOf(item: ConversationItem, result: ConversationItem | undefined): JSX.Element | undefined {
  if (result === undefined || item.kind !== "tool" || designToolLine(item.tool, "") === null) {
    return undefined;
  }
  return <StepClock result={result} />;
}

// runCallTail is a run's call's line's tail, as stepClockOf gives it.
function runCallTail(call: RunCall): JSX.Element | undefined {
  return stepClockOf(call.item, call.result);
}

// withDesignCalls draws children in the design calls given, which every reader among them reads. It is the one way App gives
// its readers the calls, so a reader drawn elsewhere holds none.
export function withDesignCalls(calls: DesignCalls, children: ComponentChildren): JSX.Element {
  return <designCallsContext.Provider value={calls}>{children}</designCallsContext.Provider>;
}

// Reader draws one conversation: its items, the new rule before the first row newer than seenAt, a day rule before
// the first row when its local day is not the day of now (unix seconds; a reader given no now draws no leading day
// rule) and between two rows of different local days, the question's Ask after them, and the session's unfinished text
// and thinking. A result is never a row: it folds under the call it answers, and a result whose call is not held is
// hidden. Three or more tool calls in a row fold into one run line that opens to a line per call. A call still running,
// with nothing but calls and results after it and no question drawn, carries the running rail and mark, and so does a
// run that holds one. A call that creates an epic is never in a run: once its result is not an error, and the reader is
// given epic calls, the epic's card draws in its place.
// A prompt draws by its sender, with or without a step (DL-G3). An owner's prompt, and one with no sender, is YOU: a
// YouBlock with its time. An event prompt is an EventBlock from the engine; an event whose text is an epic's event
// block draws as the event's ring when the reader holds epic calls, and one whose text is a step's end draws as its
// step card, with the step's facts and time. A cron prompt is an EventBlock labelled CRON. A brief, and an engine prompt
// of round 0, is an EngineFold line. An engine prompt of round 1 or more is a CheckBlock of its round's checks, which
// are the step's when the reader has a step. A prompt of any other sender draws no row.
// A reply is a Reply, and unfinished text a live Reply with its caret; an unfinished thinking block is a ThinkingLine.
// An agent_finished item is a TaskLine. An asked design item draws each question it names as a QuestionThread in the
// conversation, read from its design's record through the design calls withDesignCalls gives, with the record's log lines
// the thread holds; a question whose record has not loaded draws a loading line, and one whose record failed draws the
// error. Any other design item draws one line, a DesignBlock: a rail and a mark by its kind, a label, what was done, more
// after a middot, and a link to its design, its question or its contract (round 8, section 4). A tool call a design refused
// because another conversation works it is followed by the line that says so. A kind the reader does not know draws no row.
// The reader is its own scroll container: a conversation that replaces a null one opens at its bottom, pinned there. A
// reader pinned to its bottom, within nearBottomPixels of it as the owner last scrolled, stays there: after a render
// that draws items or live text, and whenever its own box or a row's box changes size, as the composer area above or
// below it does. A reader the owner scrolled up keeps its place. When items are drawn above the first row shown before,
// the reader keeps the rows on screen where they were. Once it sits within historyScreens of its top while the
// conversation has older items, it calls onOlder, which loads the page before its oldest item. The page pages it a
// screen at a time through the handle register gets.
// With answered, its line draws after the item its answer named as newest, or after every item when that item is no
// longer drawn, and a run of tool calls ends where the line falls. Items that arrive later draw after the line.
// With find, every case-insensitive occurrence of its query is a mark in what the reader draws of a reply, a prompt, a
// call's input and result, a notice, a compaction's summary, an agent-finished line, a step's brief, an epic's event
// sentence, and live text. Background rows, contract lines, thinking, the Ask, sending rows, a move's line, the card of
// an epic that was created, and the interrupted line are not searched. The current match, find.current's index in
// find.matches, is the mark with class current: it is scrolled into view as it arrives, and the fold, call or run that
// holds it opens. A fold opens when the current match moves into it, and the owner can close it; it opens again only
// when the current match moves into it once more.
// A background task the conversation's state holds draws no row: while it runs it is a line above the composer, and once it
// ends it is the line the conversation holds where it ended (round 8, D1, section 4). A caller event the conversation holds
// pending is not drawn: it draws as its card once its prompt arrives. After the items and live text the sending entries
// draw, each in a row of its own: a YOU block marked sending until its delivered receipt arrives, then a YOU block as
// any row of the owner's. They are not items: they keep no key and no place in the scroll place, and a reader at its
// bottom keeps it as a new row arrives.
// A reader with nothing to draw says that nothing has been said yet, and then asks for something below, or says its
// hint in place of that, in place of its rows.
// trouble is what keeps the conversation from being current. Before a conversation is held, the reader says the stream's
// refusal or its failing reason in place of loading. While one is held, a failing stream is a line after the rows, and a
// page before the oldest item that failed is a line before them, with a Try again that calls onOlder.
export function Reader({
  desktop,
  conversation,
  seenAt,
  open,
  detailed = false,
  working,
  asking = false,
  ask = null,
  answered,
  step,
  onToggleOpen,
  onOlder,
  onNewest,
  register,
  sending = [],
  find,
  epicCalls,
  contractCalls,
  now,
  hint = "Say something below to begin.",
  trouble = noTrouble,
}: {
  desktop?: ViewContext;
  conversation: Conversation | null;
  trouble?: Trouble;
  seenAt: number;
  now?: number; // unix seconds: the day a leading day rule is judged against; no now draws no leading day rule
  open: boolean;
  detailed?: boolean;
  working?: boolean;
  asking?: boolean; // whether an open question is drawn after the items, which ends the calls still running
  ask?: ComponentChildren; // the question's Ask, drawn after the items
  answered?: { after: string | null; line: ComponentChildren }; // the answered line, and the key of the item it follows
  step?: EpicStep;
  onToggleOpen?: () => void;
  onOlder?: () => void;
  onNewest?: (atNewest: boolean) => void; // told each time the owner's scroll or a page changes whether the reader is pinned
  register?: (handle: ReaderHandle | null) => void; // gets the handle while mounted, and null once unmounted
  sending?: Sending[];
  find?: { query: string; matches: Match[]; current: number };
  epicCalls?: EpicCalls;
  contractCalls?: ContractCalls;
  hint?: string; // what an empty reader says in place of asking for something below
}): JSX.Element {
  const root = useRef<HTMLDivElement>(null);
  const drewConversation = useRef(false);
  const shownKeys = useRef<string[]>([]);
  // pinned is whether the owner last left the reader within nearBottomPixels of its bottom. Scrolling and sending set
  // it: a render or a size change moves the content under the reader without the owner, so it does not.
  const pinned = useRef(true);
  // The derivations of the items are made once per items array, so a redraw that holds the same array reuses them.
  const conversationItems = conversation?.items;
  const keys = useMemo(() => (conversationItems === undefined ? [] : itemKeys(conversationItems)), [conversationItems]);
  const results = useMemo(
    () => (conversationItems === undefined ? new Map<number, ConversationItem>() : resultsByCall(conversationItems)),
    [conversationItems],
  );
  const newIndex = useMemo(
    () =>
      conversationItems === undefined
        ? -1
        : conversationItems.findIndex((item) => item.kind !== "result" && item.kind !== "blocked" && Number(item.time) > seenAt),
    [conversationItems, seenAt],
  );
  // A contract line draws in place of its call row, so while the reader holds contract calls the call is never folded
  // into a run.
  const contracted = contractCalls !== undefined;
  // The answered line falls after the item its answer named, so a run of tool calls ends there. Without a line the index
  // is -1, which ends no run.
  const answeredAt = answered === undefined ? -1 : answeredIndexOf(answered.after, keys);
  const status = conversation?.state?.session?.state || conversation?.state?.pane?.state;
  const active = status ? status === "working" : working;
  const replying = conversation?.unfinished.some(block => block.kind === "text" || block.kind === "thinking");
  const waiting = asking || !!conversation?.state?.request || !!conversation?.state?.interrupting;
  const callsEnded = waiting || active === false || !!replying || !visibleTurn(conversation);
  const watching = active === true && !callsEnded;
  const groups = useMemo(
    () => groupRows(conversationItems ?? [], newIndex, results, contracted, answeredAt, watching),
    [conversationItems, newIndex, results, contracted, answeredAt, watching],
  );
  // The rows reach onToggleOpen through toggle, so the callback a row holds is the same function on every render, and a
  // caller's new callback does not make a row draw again. A row gets a toggle only when the caller passed one, since a
  // compaction row draws its rule as a button only then.
  const toggle = useRef(onToggleOpen);
  toggle.current = onToggleOpen;
  const toggleOpen = useCallback(() => toggle.current?.(), []);
  const rowToggle = onToggleOpen === undefined ? undefined : toggleOpen;
  // The rows reach the epic calls through rowCalls, which carries the epics of the caller's calls and passes each call
  // to the calls of the latest render. It is made again only when the epics change or the calls come or go, so a
  // caller's new calls object over the same epics does not make a card or ring row draw again, while a new epics load
  // does, and the card draws what it holds then.
  const latestCalls = useRef(epicCalls);
  latestCalls.current = epicCalls;
  const rowCalls = useMemo(
    () => (epicCalls === undefined ? undefined : callsAt(latestCalls, epicCalls)),
    [epicCalls?.epics],
  );
  // query is what the reader marks, and focus is the current match, when there is a query and a current one.
  const query = find?.query ?? "";
  const focus = find !== undefined && query !== "" && find.current >= 0 ? find.matches[find.current] : undefined;
  const focusItem = focus?.item ?? -1;
  const focusStart = focus?.start ?? -1;
  const currentAt = (index: number): number => (index === focusItem ? focusStart : -1);
  const usesWindow = () => !desktop && !window.matchMedia(pagingQuery).matches;
  const scrollBox = () => root.current && (usesWindow() ? document.documentElement : root.current);
  const visible = !desktop || desktop.window.selected === desktop.tab.id;
  // A scroll event from our own write can arrive after the next reply or reflow has
  // moved the end, before ResizeObserver runs. Remember where the browser actually
  // stopped so that the new gap alone cannot turn off following or save a false anchor.
  const lastEnd = useRef<{ box: HTMLElement; top: number; height: number; content: number } | null>(null);
  const lastScroll = useRef(0);
  const scrollToEnd = (box: HTMLElement) => {
    box.scrollTop = box.scrollHeight;
    lastScroll.current = box.scrollTop;
    lastEnd.current = { box, top: box.scrollTop, height: box.clientHeight, content: box.scrollHeight };
  };
  const stillFollowing = (box: HTMLElement) =>
    pinned.current && lastEnd.current?.box === box && (box.scrollTop === lastEnd.current.top ||
      (lastEnd.current.height > 0 && (box.clientHeight !== lastEnd.current.height || box.scrollHeight !== lastEnd.current.content)));
  // Keep the transcript for find and resume. Only mount a page of complete groups
  // at the live end, including in retained tabs. Freeze its start on backscroll
  // so arriving messages cannot move what the reader is looking at.
  const pendingAnchor = useRef(desktop?.pane.anchor);
  const [readingFrom, setReadingFrom] = useState<number | null>(null);
  const tail = Math.max(0, groups.length - historyLimit);
  // Find scrolls to a match and restores the old position on close. Its
  // temporary scroll must not change the saved anchor or release following.
  const searching = !!desktop && query !== "";
  const firstGroup = !desktop || searching || pendingAnchor.current ? 0 : Math.min(readingFrom ?? tail, tail);
  const previousGroup = useRef(firstGroup);
  const windowChanged = previousGroup.current !== firstGroup;
  // Reading layout while a tab is being revealed forces the browser to lay
  // out the whole transcript mid-render. Measure changes to the transcript
  // and optimistic sends, which add a row before the stream responds.
  const previousConversation = useRef<Conversation | null>(null);
  const previousSending = useRef(0);
  const wasVisible = useRef(false);
  const changed = windowChanged || previousConversation.current !== conversation || previousSending.current !== sending.length;
  const element = visible && wasVisible.current && changed ? scrollBox() : null;
  const followRender = pinned.current && element !== null &&
    (stillFollowing(element) || distanceFromBottom(element) <= endTolerance);
  const before = element === null ? null : { top: element.scrollTop, height: element.scrollHeight };
  const opening = conversation !== null && !drewConversation.current;
  const more = conversation?.more ?? false;
  const askOlder = (): void => {
    if (!visible || searching || (firstGroup === 0 && (!more || trouble.older))) return;
    const box = scrollBox();
    // Fill short screens on open. Once the reader leaves the end, keep history ahead of the next page press.
    if (box && (box.scrollHeight <= box.clientHeight + endTolerance ||
        (!pinned.current && box.scrollTop <= historyScreens * box.clientHeight))) {
      if (firstGroup > 0) setReadingFrom(Math.max(0, firstGroup - historyLimit));
      else onOlder?.();
    }
  };
  // Each render has a new set of transcript rows. Reuse it across scroll events and only measure
  // the rows needed to locate the first visible entry, even after many pages of backscroll.
  let entries: NodeListOf<HTMLElement> | undefined;
  const anchorRows = (reader: HTMLElement) => entries ??= reader.querySelectorAll<HTMLElement>(":scope > [data-entry]");
  const followScroll = (reader = scrollBox()): void => {
    if (searching || !visible || pendingAnchor.current || document.hidden || root.current?.closest("[hidden], [inert]")) return;
    if (reader !== null) {
      const wasPinned = pinned.current;
      const gap = distanceFromBottom(reader);
      const returning = !wasPinned && reader.scrollTop > lastScroll.current;
      lastScroll.current = reader.scrollTop;
      const atEnd = gap <= endTolerance || (returning && gap <= nearBottomPixels);
      if (!atEnd && stillFollowing(reader)) {
        scrollToEnd(reader);
        return;
      }
      pinned.current = atEnd;
      if (atEnd) scrollToEnd(reader);
      else lastEnd.current = null;
      if (desktop && pinned.current) {
        if (!wasPinned) desktop.onReading(null);
      } else if (desktop) {
        const top = reader.getBoundingClientRect().top;
        const rows = anchorRows(reader);
        let low = 0;
        let high = rows.length;
        while (low < high) {
          const mid = Math.floor((low + high) / 2);
          if (rows[mid].getBoundingClientRect().bottom <= top) low = mid + 1;
          else high = mid;
        }
        const row = rows[low];
        if (row?.dataset.entry) {
          desktop.onReading({ entry: row.dataset.entry, offset: row.getBoundingClientRect().top - top });
        }
      }
      if (pinned.current !== wasPinned) {
        if (desktop) setReadingFrom(atEnd ? null : firstGroup);
        onNewest?.(pinned.current);
      }
    }
    askOlder();
  };
  const followLatest = () => {
    const reader = scrollBox();
    if (!reader || !visible) return;
    // Sending or jumping supersedes an in-progress restore.
    pendingAnchor.current = null;
    setReadingFrom(null);
    pinned.current = true;
    scrollToEnd(reader);
    desktop?.onReading(null);
    onNewest?.(true);
  };
  const page: ReaderHandle["page"] = (direction) => {
    const reader = scrollBox();
    if (!reader || !visible || root.current?.closest("[hidden], [inert]")) return false;
    if (direction === "end") {
      if (pinned.current && !pendingAnchor.current && distanceFromBottom(reader) <= endTolerance) return false;
      followLatest();
      return true;
    }
    const screen = Math.max(1, reader.clientHeight - pageOverlapPixels);
    const furthest = Math.max(0, reader.scrollHeight - reader.clientHeight);
    const target = direction === "down" ? reader.scrollTop + screen : reader.scrollTop - screen;
    reader.scrollTop = Math.min(Math.max(target, 0), furthest);
    followScroll();
    return true;
  };
  useLayoutEffect(() => {
    const revealed = visible && !wasVisible.current;
    wasVisible.current = visible;
    previousSending.current = sending.length;
    previousConversation.current = conversation;
    const previous = shownKeys.current;
    const localPrepend = previousGroup.current > firstGroup;
    previousGroup.current = firstGroup;
    shownKeys.current = keys;
    drewConversation.current = conversation !== null;
    const reader = scrollBox();
    if (!reader || !visible || root.current?.closest("[hidden], [inert]")) return;
    const anchor = pendingAnchor.current;
    if (anchor && conversation) {
      const row = Array.from(anchorRows(reader)).find(node => node.dataset.entry === anchor.entry);
      if (row) {
        pinned.current = false;
        setReadingFrom(0);
        pendingAnchor.current = null;
        reader.scrollTop += row.getBoundingClientRect().top - reader.getBoundingClientRect().top - anchor.offset;
        lastScroll.current = reader.scrollTop;
        onNewest?.(false);
        return;
      }
      if (more) {
        if (!trouble.older) onOlder?.();
        return;
      }
      pendingAnchor.current = null;
    }
    // A conversation that opens starts pinned at its bottom, whatever the owner did to the one shown before it.
    if (opening) {
      pinned.current = true;
      onNewest?.(true);
    }
    // A render that draws items above the first row shown before keeps that row where it was: the reader moves by
    // how much its content grew above it.
    const prepended = localPrepend || (previous.length > 0 && keys !== previous && keys.indexOf(previous[0]) > 0);
    if (before !== null && prepended && !followRender && !searching) {
      reader.scrollTop = before.top + (reader.scrollHeight - before.height);
    } else if (opening || (followRender && !searching) || (revealed && pinned.current)) {
      scrollToEnd(reader);
    }
    if (changed || revealed) askOlder();
  });
  // A background window can miss resize delivery entirely. Restore only readers
  // that were following, leaving backscroll and saved positions alone.
  const resumeFollowing = () => {
    if (searching || !pinned.current || pendingAnchor.current || document.hidden || root.current?.closest("[hidden], [inert]")) return;
    const box = scrollBox();
    if (box) scrollToEnd(box);
  };
  useLayoutEffect(() => {
    if (!visible || !conversation) return;
    window.addEventListener("focus", resumeFollowing);
    window.addEventListener("pageshow", resumeFollowing);
    document.addEventListener("visibilitychange", resumeFollowing);
    return () => {
      window.removeEventListener("focus", resumeFollowing);
      window.removeEventListener("pageshow", resumeFollowing);
      document.removeEventListener("visibilitychange", resumeFollowing);
    };
  }, [visible, !!conversation, !!desktop, searching]);
  // A size change that no render reports moves the bottom too: the composer area above or below the reader changes the
  // reader's own box, and a row grows as its content does, when a fold opens in it. Observe a new set of rows
  // when the transcript changes. Clock ticks and unrelated workspace updates leave the observer intact.
  useLayoutEffect(() => {
    const reader = root.current;
    if (!reader || !visible) return;
    const sizes = new ResizeObserver(resumeFollowing);
    sizes.observe(reader);
    for (const row of reader.children) {
      sizes.observe(row);
    }
    return () => sizes.disconnect();
  }, [visible, firstGroup, conversation, open, detailed, watching, asking, answered?.after, sending.length, find?.query, trouble.older, trouble.failing]);
  // The page holds the handle while the reader is mounted. It is made again on each render, so page asks with the
  // older-items flag and callback that render drew, and null is passed before each new handle and once unmounted.
  useLayoutEffect(() => {
    register?.({ page, followLatest });
    return () => register?.(null);
  });
  useLayoutEffect(() => {
    if (!visible || desktop || !conversation) return;
    const followWindow = () => {
      if (usesWindow()) followScroll();
    };
    window.addEventListener("scroll", followWindow);
    return () => window.removeEventListener("scroll", followWindow);
  });
  const sendingRows = sending.map((entry) => (
    <div key={entry.promptId} class={entry.delivered ? "t owner-turn" : "t owner-turn sending-row"}>
      <span class="gut" />
      <div class="body">
        <YouBlock text={entry.text} sending={!entry.delivered} />
      </div>
    </div>
  ));
  if (conversation === null) {
    return (
      <div class="reader" ref={root}>
        <p class="reader-loading">{loadingText(trouble)}</p>
        {sendingRows}
      </div>
    );
  }
  const items = conversation.items;
  const liveBlocks = conversation.unfinished.filter((block) => block.kind === "text" || block.kind === "thinking");
  // An open question's Ask or live text drawn after the items ends the calls, so none of them is running.
  const running = runningCalls(items, results, callsEnded);
  const rows: JSX.Element[] = [];
  // A saved answer before this page belongs with its earlier question.
  let answeredDrawn = firstGroup > 0 && answeredAt < groups[firstGroup].indices[0] - 1;
  const today = now === undefined ? undefined : new Date(now * secondsToMillis).toDateString();
  // A forEach callback capturing rows shares its scope with long-lived reader
  // hooks. Mounted VNodes link back to the whole workspace, so a hidden tab
  // could keep earlier renders of every other tab alive across switches.
  for (let rank = firstGroup; rank < groups.length; rank++) {
    const group = groups[rank];
    const { indices, title, progress, live } = group;
    const [first] = indices;
    if (items[first].kind === "blocked" && !detailed) continue;
    if (answered !== undefined && !answeredDrawn && first > answeredAt) {
      rows.push(<Fragment key="answered">{answered.line}</Fragment>);
      answeredDrawn = true;
    }
    if (dayChanged(items, first, today, rank === firstGroup)) {
      rows.push(<DayRule key={`day/${keys[first]}`} time={items[first].time} />);
    }
    if (first === newIndex) {
      rows.push(<NewRule key="new-rule" />);
    }
    // Keep day and unread rules even if the agent sent only the label.
    // When searching the marker use the original Markdown and offsets.
    const prose = currentAt(first) < 0 ? progress : undefined;
    if (prose === "") continue;
    if (groupActivity(indices.length, !!title, !!live)) {
      const calls = indices.map((index) => ({
        key: keys[index],
        item: items[index],
        result: results.get(index),
        running: running.has(index),
        current: currentAt(index),
      }));
      rows.push(
        <MemoToolRun
          key={keys[first]}
          entry={desktop ? keys[first] : undefined}
          title={title}
          live={live}
          detailed={detailed}
          calls={calls}
          query={query}
          tailOf={runCallTail}
        />,
      );
      continue;
    }
    // Only a compaction row draws the open state, so a toggle of it leaves every other row as it was.
    // A skipped row keeps its original child props. Passing unused navigation callbacks
    // would pin a whole earlier App render and transcript for every ordinary message.
    rows.push(
      <MemoItemRow
        key={keys[first]}
        entry={desktop ? keys[first] : undefined}
        item={items[first]}
        prose={prose}
        result={results.get(first)}
        running={running.has(first)}
        open={open && items[first].kind === "compaction"}
        step={step}
        onToggleOpen={rowToggle}
        query={query}
        current={currentAt(first)}
        epicCalls={group.epic ? rowCalls : undefined}
        contractCalls={group.contract ? contractCalls : undefined}
      />,
    );
  }
  if (answered !== undefined && !answeredDrawn) {
    rows.push(<Fragment key="answered">{answered.line}</Fragment>);
  }
  const live = liveBlocks.map((block) => (
    <LiveRow
      key={`${block.messageId}/${block.index}`}
      block={block}
      query={query}
      current={currentAt(items.length + conversation.unfinished.indexOf(block))}
    />
  ));
  const nothingYet =
    items.length === 0 &&
    liveBlocks.length === 0 &&
    sending.length === 0 &&
    !asking &&
    answered === undefined;
  return (
    <div class="reader" ref={root} onScroll={(event) => followScroll(event.currentTarget)}>
      {trouble.older !== "" && more && (
        <p class="reader-loading reader-older-failed">
          {`could not load earlier messages: ${trouble.older} `}
          <button type="button" class="link" onClick={() => onOlder?.()}>
            Try again
          </button>
        </p>
      )}
      {nothingYet && (
        <div class="blank">
          <span class="t-body">Nothing has been said yet.</span>
          <span>{hint}</span>
        </div>
      )}
      <imageContext.Provider value={conversation?.state}>
        <readerNowContext.Provider value={now}>{rows}</readerNowContext.Provider>
      </imageContext.Provider>
      {ask}
      {live}
      {sendingRows}
      {trouble.failing !== "" && (
        <p class="reader-loading reader-failing">{`not updating: ${trouble.failing}. Trying again.`}</p>
      )}
    </div>
  );
}

// loadingText is what a reader that holds no conversation yet says: why its stream was refused, why its last attempt
// failed while it is tried again, or that it is loading.
function loadingText(trouble: Trouble): string {
  if (trouble.refused !== "") {
    return `could not load the conversation: ${trouble.refused}`;
  }
  if (trouble.failing !== "") {
    return `could not load the conversation: ${trouble.failing}. Trying again.`;
  }
  return "loading the conversation…";
}

// ReaderHead names the conversation the reader draws and what it is doing: its label as the heading, which is text or a
// title a caller draws, its where line when there is one, and the children after it, the pill the app passes in.
export function ReaderHead({
  label,
  where,
  children,
}: {
  label: ComponentChildren;
  where: string;
  children?: ComponentChildren;
}): JSX.Element {
  return (
    <header class="head">
      <h1>{label}</h1>
      {where !== "" && <span class="where">{where}</span>}
      {children}
    </header>
  );
}

// NewRule draws the since-you-looked mark before the first item newer than the owner last looked.
function NewRule() {
  return (
    <RuleRow>
      <Rule kind="new" label="New since you looked" />
    </RuleRow>
  );
}

// DayRule draws the local day a transcript opens or changes to, before the first item of that day.
function DayRule({ time }: { time: bigint }) {
  return (
    <RuleRow>
      <Rule kind="day" label={dayLabel(time)} />
    </RuleRow>
  );
}

// RuleRow is the row a rule draws in. A rule spans the column, so the row has no gutter time.
function RuleRow({ children }: { children: ComponentChildren }) {
  return (
    <div class="t">
      <span class="gut" />
      <div class="body">{children}</div>
    </div>
  );
}

// ItemRowProps are an item's row's props. query is the find's query, and current is the offset in the item's searched
// text where the current match starts, or -1 when the current match is not in this item.
interface ItemRowProps {
  entry?: string;
  prose?: string;
  item: ConversationItem;
  result: ConversationItem | undefined;
  running: boolean;
  open: boolean;
  step?: EpicStep;
  onToggleOpen?: () => void;
  query: string;
  current: number;
  epicCalls?: EpicCalls;
  contractCalls?: ContractCalls;
}

function ItemRow({
  entry,
  prose,
  item,
  result,
  running,
  open,
  step,
  onToggleOpen,
  query,
  current,
  epicCalls,
  contractCalls,
}: ItemRowProps) {
  // An item whose body draws nothing draws no row at all: no gutter time, and no owner's-turn gap.
  const body = itemBody({
    item: prose === undefined ? item : { ...item, text: prose },
    result,
    running,
    open,
    step,
    onToggleOpen,
    query,
    current,
    epicCalls,
    contractCalls,
  });
  if (body === null) {
    return null;
  }
  // Its row carries the owner-turn class, which sets the gap above it, unless the row is an epic's event ring.
  const ringed = item.kind === "prompt" && epicCalls !== undefined && epicEventOf(item.text) !== null;
  return (
    <div data-entry={entry} class={ownersTurn(item) && !ringed ? "t owner-turn" : "t"}>
      <span class="gut">{item.kind === "interrupted" ? "" : clock(item.time)}</span>
      <div class="body">{body}</div>
    </div>
  );
}

// MemoItemRow draws an ItemRow again only when sameItemRow finds its props changed.
const MemoItemRow = memo(ItemRow, sameItemRow);

// sameItemRow is whether new props draw the row the old ones drew: the same item, result, running and open state and
// toggle, a step that reads the same, the same find query and current match, and the same epic calls when the row reads
// them. An item or result is compared by its object, which the held items keep from one delta to the next.
function sameItemRow(previous: ItemRowProps, next: ItemRowProps): boolean {
  return (
    previous.entry === next.entry &&
    previous.prose === next.prose &&
    previous.item === next.item &&
    previous.result === next.result &&
    previous.running === next.running &&
    previous.open === next.open &&
    previous.onToggleOpen === next.onToggleOpen &&
    previous.query === next.query &&
    previous.current === next.current &&
    sameStep(previous.step, next.step) &&
    previous.epicCalls === next.epicCalls &&
    previous.contractCalls === next.contractCalls
  );
}

// readsEpicCalls is whether a row of item draws from the epic calls: an event prompt whose text is an epic's event block,
// which draws as the event's ring, or a step's end, which draws as a card that opens the step; or a call that creates an
// epic, which draws its epic's card. Every other row reads nothing of them, so the calls it is given do not change it.
function readsEpicCalls(item: ConversationItem): boolean {
  if (item.kind === "prompt") {
    return epicEventOf(item.text) !== null || (item.sender === "event" && stepEventOf(item.text) !== null);
  }
  return (item.kind === "tool" || item.kind === "question") && item.epic !== "";
}

// readsContractCalls is whether a row of item draws from the contract calls: a tool call that writes a contract, which
// draws its contract line in place of its call row when the result is not an error, and a design's record, whose link may
// open a contract the list holds.
function readsContractCalls(item: ConversationItem): boolean {
  return (item.kind === "tool" && item.contract !== "") || item.kind === "design";
}

// drawsContractLine is whether a tool call draws its contract's line in place of its call row: it writes a contract and
// its result is not an error. The reader draws the line only while it holds contract calls.
function drawsContractLine(item: ConversationItem, result: ConversationItem | undefined): boolean {
  return item.contract !== "" && result !== undefined && !result.error;
}

// callsAt makes epic calls over the epics of made that pass each call to the calls latest holds when the call is made,
// or to made once latest holds none. A row holding them reaches the caller's latest calls without drawing again.
function callsAt(latest: { current: EpicCalls | undefined }, made: EpicCalls): EpicCalls {
  const current = (): EpicCalls => latest.current ?? made;
  return {
    get: (id) => current().get(id),
    answer: (id, question, choice, text) => current().answer(id, question, choice, text),
    openEpic: (id) => current().openEpic(id),
    openStep: (epic, step) => current().openStep(epic, step),
    stepResult: (id) => current().stepResult(id),
    sessionTitle: (session) => current().sessionTitle?.(session),
    get now() {
      return current().now;
    },
    epics: made.epics,
  };
}

// sameStep is whether two steps read the same to a row: both absent, or both present with checks that match in order by
// name, round and ok. A row reads nothing else of a step, so a step rebuilt with the same checks is the same step.
function sameStep(previous: EpicStep | undefined, next: EpicStep | undefined): boolean {
  if (previous === undefined || next === undefined) {
    return previous === next;
  }
  return (
    previous.checks.length === next.checks.length &&
    previous.checks.every((check, index) => {
      const other = next.checks[index];
      return other !== undefined && check.name === other.name && check.round === other.round && check.ok === other.ok;
    })
  );
}

// memo draws a component again only when same finds its props changed, as preact/compat's memo does. It is written here
// because importing preact/compat installs its option hooks on every vnode of the app.
function memo<P extends object>(
  component: (props: P) => JSX.Element | null,
  same: (previous: P, next: P) => boolean,
) {
  return class Memoed extends Component<P> {
    shouldComponentUpdate(next: Readonly<P>): boolean {
      return !same(this.props, next);
    }

    render(): JSX.Element {
      return createElement(component, this.props);
    }
  };
}

// itemBody is the body an item draws, or null when it draws nothing: ItemRow draws no row for null.
function itemBody({
  item,
  result,
  running,
  open,
  step,
  onToggleOpen,
  query,
  current,
  epicCalls,
  contractCalls,
}: {
  item: ConversationItem;
  result: ConversationItem | undefined;
  running: boolean;
  open: boolean;
  step?: EpicStep;
  onToggleOpen?: () => void;
  query: string;
  current: number;
  epicCalls?: EpicCalls;
  contractCalls?: ContractCalls;
}): JSX.Element | null {
  switch (item.kind) {
    case "prompt": {
      if (item.sender === "event") {
        const stepEnd = stepEventOf(item.text);
        if (stepEnd !== null) {
            return (
            <StepCard
              event={stepEnd}
              facts={item.stepFacts}
              time={item.time}
              calls={epicCalls}
              query={query}
              current={current}
            />
          );
        }
      }
      if (item.sender === "cron") {
        return <EventBlock text={item.text} time={item.time} cron query={query} current={current} />;
      }
      if (epicCalls !== undefined) {
        const event = epicEventOf(item.text);
        if (event !== null) {
          return <EventRing event={event} calls={epicCalls} query={query} current={current} />;
        }
      }
      if (item.sender === "event") {
        return <EventBlock text={item.text} time={item.time} query={query} current={current} />;
      }
      if (foldsAsEngine(item)) {
        return <EngineFold item={item} query={query} current={current} />;
      }
      if (item.sender === "engine") {
        // A send-back of round 1 or more draws its round's checks: the step's, when the reader has a step, else none.
        return (
          <CheckBlock
            text={item.text}
            round={item.round}
            checks={step?.checks ?? []}
            time={item.time}
            query={query}
            current={current}
          />
        );
      }
      if (ownersTurn(item)) {
        return (
          <YouBlock
            text={item.text}
            time={item.time}
            phone={item.client === "orrery-android"}
            query={query}
            current={current}
          />
        );
      }
      return null;
    }
    case "tool":
    case "question": {
      // An epic call whose result is not an error draws its epic's card in place of its row, when the reader holds
      // epic calls.
      if (item.epic !== "" && epicCalls !== undefined && result !== undefined && !result.error) {
        return <EpicWidget epic={item.epic} calls={epicCalls} />;
      }
      // A tool call that writes a contract draws the contract's line in place of its row, when the reader holds
      // contract calls.
      if (contractCalls !== undefined && drawsContractLine(item, result)) {
        return (
          <ContractBlock
            id={item.contract}
            contract={contractCalls.contracts.find((contract) => contract.id === item.contract)}
            onOpen={contractCalls.onOpen}
          />
        );
      }
      // A write to a design that another conversation works is refused: its line is followed by the line that says so
      // (round 8, section 4).
      const refused = refusedDesignOf(result);
      const line = (
        <ToolLine item={item} result={result} running={running} query={query} current={current} tail={stepClockOf(item, result)} />
      );
      return refused === "" ? (
        line
      ) : (
        <>
          {line}
          <RecordLine look={refusedLook(refused)} contractCalls={contractCalls} />
        </>
      );
    }
    case "notice":
      return <NoticeLine item={item} query={query} current={current} />;
    case "compaction":
      return <Compaction item={item} open={open} onToggleOpen={onToggleOpen} query={query} current={current} />;
    case "interrupted":
      return <Rule kind="interrupted" label="Interrupted by you" detail={clock(item.time)} />;
    case "blocked":
      return <BlockedLine item={item} />;
    case "reply":
      return <Reply text={item.text} query={query} current={current} />;
    case "agent_finished":
      return <TaskLine {...agentFinishedTask(item)} query={query} current={current} />;
    case "design": {
      if (item.design?.what === "asked") {
        const questions = questionIdsOf(item.design.ids);
        return questions.length === 0 ? null : <AskedQuestions design={item.design.design} questions={questions} />;
      }
      return item.design === undefined ? null : <DesignRecordLine item={item} contractCalls={contractCalls} />;
    }
    default:
      return null;
  }
}

// AskedQuestions draws each question an asked design item names as its own thread, with the box and Accept the design page
// draws, read from the design's record and given the log lines that name it. Where the design calls open a design, each
// thread's head links "also in the design", which holds the design open at the question's own thread (round 8, the
// question threads). In each question's place it draws the loading line while the record has not loaded, the record's error
// when its read failed, and the line that says so when the record holds no stage or no such question. None of these is a
// stand-in for the question.
function AskedQuestions({ design, questions }: { design: string; questions: bigint[] }): JSX.Element {
  const calls = useContext(designCallsContext);
  const record = calls?.records.get(design);
  const openDesign = calls?.openDesign;
  return (
    <>
      {questions.map((id) => {
        const key = String(id);
        if (calls === null || record === undefined) {
          return <p key={key} class="inote">the design is loading</p>;
        }
        if (record.error !== "") {
          return <p key={key} class="inote error" role="alert">{record.error}</p>;
        }
        if (record.get === null) {
          return <p key={key} class="inote">the design is loading</p>;
        }
        const stage = record.get.stage;
        if (stage === undefined) {
          return <p key={key} class="inote">the stage record is unavailable</p>;
        }
        const question = stage.questions.find((candidate) => candidate.id === id);
        if (question === undefined) {
          return <p key={key} class="inote">{`Q${id} is not in the design's record`}</p>;
        }
        return (
          <QuestionThread
            key={key}
            question={question}
            lines={record.get.log.filter((line) => line.ids.includes(`Q${id}`))}
            place="conversation"
            onAnswer={(answer) => calls.answer(design, id, answer)}
            onOther={openDesign === undefined ? undefined : () => openDesign(design, `Q${id}`)}
          />
        );
      })}
    </>
  );
}

// questionIdsOf returns the number each Q<n> id names, in order. An id of any other form names no question.
function questionIdsOf(ids: string[]): bigint[] {
  const questions: bigint[] = [];
  for (const id of ids) {
    const digits = /^Q(\d+)$/.exec(id)?.[1];
    if (digits !== undefined) {
      questions.push(BigInt(digits));
    }
  }
  return questions;
}

// DesignRecordLine draws a design item that is not a question's asking as its DesignBlock (round 8, section 4), read with its
// design's record when the design calls hold it.
function DesignRecordLine({ item, contractCalls }: { item: ConversationItem; contractCalls?: ContractCalls }): JSX.Element {
  const calls = useContext(designCallsContext);
  const record = calls?.records.get(item.design?.design ?? "")?.get ?? undefined;
  return <RecordLine look={recordLook(item, record)} contractCalls={contractCalls} />;
}

// RecordLine draws a record's line, its link opening what it names: a design, through the design calls, with the anchor of
// a question on its page; and a contract the list holds through the contract calls, or else its design. With neither call
// held the link opens nothing.
function RecordLine({ look, contractCalls }: { look: RecordLook; contractCalls?: ContractCalls }): JSX.Element {
  const calls = useContext(designCallsContext);
  const openDesign = calls?.openDesign;
  const open = (link: RecordLink) => {
    if (link.kind === "contract") {
      if (contractCalls !== undefined && contractCalls.contracts.some((contract) => contract.id === link.id)) {
        contractCalls.onOpen(link.id);
      }
      return;
    }
    openDesign?.(link.design, link.anchor);
  };
  const opens = openDesign !== undefined || (look.link.kind === "contract" && contractCalls !== undefined);
  return <DesignBlock look={look} onOpen={opens ? open : undefined} />;
}

// Detailed view retains the long-call telemetry, including total wait, blocked
// time, then the longest call's tool, its label in full (machine text for a Bash call) and the call's time. Both times are
// the item's seconds, so the line reads the same at any clock.
export function BlockedLine({ item }: { item: ConversationItem }): JSX.Element {
  return (
    <div class="line blocked" data-shape="line">
      <b>Tool time</b>
      <span class="turn">{elapsed(Number(item.blockedSeconds))}</span>
      <span class="name">{toolName(item.tool)}</span>
      {isShell(item.tool) ? <code class="arg">{toolSummary(item.tool, item.input, "preview")}</code> : <span class="arg">{item.input}</span>}
      <span class="end">{elapsed(Number(item.seconds))}</span>
    </div>
  );
}

// ownersTurn is whether an item is the owner's turn, YOU: a prompt the owner sent, or one stored with no sender. Its row
// carries the owner-turn class, and its body draws as a YouBlock.
function ownersTurn(item: ConversationItem): boolean {
  return item.kind === "prompt" && (item.sender === "owner" || item.sender === "");
}

// foldsAsEngine is whether a prompt draws as an EngineFold line, with or without a step: a brief, or an engine prompt of
// round 0.
function foldsAsEngine(item: ConversationItem): boolean {
  return item.kind === "prompt" && (item.sender === "brief" || (item.sender === "engine" && item.round === 0));
}

// MemoToolRun draws a ToolRun again only when its find query or its calls change: sameCalls compares them by content.
const MemoToolRun = memo(
  ToolRun,
  (previous, next) => previous.query === next.query && previous.title === next.title &&
    previous.live === next.live && previous.detailed === next.detailed && sameCalls(previous.calls, next.calls),
);

// LiveRow draws one unfinished block: a text block as a live Reply, which ends in its caret while it streams and marks
// the find's matches as a reply does, and a thinking block as a ThinkingLine. current is the offset where the current
// match starts in the block's text, or -1 when the current match is not in it.
function LiveRow({ block, query, current }: { block: EngineText; query: string; current: number }) {
  return (
    <div class="t live-row">
      <span class="gut live">live</span>
      <div class="body">
        {block.kind === "thinking" ? (
          <ThinkingLine text={block.text} />
        ) : (
          <Reply text={block.text} live query={query} current={current} />
        )}
      </div>
    </div>
  );
}

// Compaction draws a compaction as a Rule, labelled Compacted with its trigger and tokens as detail, and under it the
// summary once the rule is open. The summary is marked with the find's query. When the current match moves into the
// summary, the rule is opened through onToggleOpen unless it is open, as a fold opens (useReveal), so the owner can close
// it again and it opens once more only when the current match moves into it again.
function Compaction({
  item,
  open,
  onToggleOpen,
  query,
  current,
}: {
  item: ConversationItem;
  open: boolean;
  onToggleOpen?: () => void;
  query: string;
  current: number;
}) {
  useReveal(current >= 0, (shown) => {
    if (shown && !open) {
      onToggleOpen?.();
    }
  });
  const parts: string[] = [];
  if (item.trigger !== "") {
    parts.push(item.trigger);
  }
  if (item.tokens > 0n) {
    parts.push(`${Math.round(Number(item.tokens) / tokensPerThousand)}k tokens`);
  }
  return (
    <div class={open ? "compaction open" : "compaction"}>
      <Rule kind="compaction" label="Compacted" detail={parts.join(" · ")} onToggle={onToggleOpen} open={open} />
      {open && (
        <div class="summary">
          <ReplyText text={item.text} query={query} current={current} />
        </div>
      )}
    </div>
  );
}

// distanceFromBottom is how far the element's scroll sits above its bottom.
function distanceFromBottom(element: HTMLElement): number {
  return element.scrollHeight - element.scrollTop - element.clientHeight;
}

// resultsByCall pairs each result with the call it answers, as the phone's ConversationModel does: a result answers the
// latest call before it with the same id, and a later result for that call replaces an earlier one. A result with no
// such call is in no entry, so it is never drawn. The map is keyed by the call's index in items.
function resultsByCall(items: ConversationItem[]): Map<number, ConversationItem> {
  const callIndexById = new Map<string, number>();
  const results = new Map<number, ConversationItem>();
  items.forEach((item, index) => {
    if (item.kind === "tool" || item.kind === "question") {
      callIndexById.set(item.id, index);
    } else if (item.kind === "result") {
      const call = callIndexById.get(item.id);
      if (call !== undefined) {
        results.set(call, item);
      }
    }
  });
  return results;
}

// A resumed conversation can still have the previous turn's tools at its
// tail before the new prompt arrives. Do not restart their clocks.
function visibleTurn(conversation: Conversation | null): boolean {
  const since = conversation?.state?.turnSince ?? 0n;
  return !since || (conversation?.items.at(-1)?.time ?? 0n) >= since;
}

interface Group {
  epic?: boolean;
  contract?: boolean;
  indices: number[];
  title?: string;
  progress?: string;
  live?: boolean;
}

// Keep the original indices for search, results, receipts and scroll anchors.
// A label belongs only to the run directly after it. Small unlabeled runs
// stay inline in history. A live run is a group from its first call.
function groupRows(
  items: ConversationItem[],
  newIndex: number,
  results: Map<number, ConversationItem>,
  contracted: boolean,
  answeredAt: number,
  watching: boolean,
): Group[] {
  const rows: Group[] = [];
  let run: number[] = [];
  const endRun = (live = false) => {
    if (!run.length) return;
    const previous = rows.at(-1);
    const before = run[0] - 1;
    const note = activityNote(items[before]);
    if (note && previous && previous.indices[0] === before && before !== answeredAt) {
      previous.progress = note.text;
      rows.push({ indices: run, title: note.title, live });
    } else if (groupActivity(run.length, false, live)) {
      rows.push({ indices: run, live });
    } else {
      run.forEach(index => rows.push({ indices: [index] }));
    }
    run = [];
  };
  const foldable = (item: ConversationItem, index: number) =>
    item.kind === "tool" &&
    item.epic === "" &&
    !(contracted && drawsContractLine(item, results.get(index))) &&
    refusedDesignOf(results.get(index)) === "";
  items.forEach((item, index) => {
    // The answered line falls after the item at answeredAt, so the run that holds it ends there, before any result.
    if (index === answeredAt + 1) {
      endRun();
    }
    if (item.kind === "result") {
      return;
    }
    const folds = foldable(item, index);
    if (index === newIndex || !folds) {
      endRun();
    }
    if (folds) {
      run.push(index);
    } else {
      rows.push({ indices: [index], epic: readsEpicCalls(item), contract: readsContractCalls(item) });
    }
  });
  endRun(watching);
  return rows;
}

// runningCalls returns the indices of the tool calls that are running: each has no result and is followed by nothing
// but tool calls and results. When something follows the items, a question or live text, no call is running.
function runningCalls(
  items: ConversationItem[],
  results: Map<number, ConversationItem>,
  somethingFollows: boolean,
): Set<number> {
  const running = new Set<number>();
  if (somethingFollows) {
    return running;
  }
  for (let index = items.length - 1; index >= 0; index -= 1) {
    const { kind } = items[index];
    if (kind !== "tool" && kind !== "result") {
      break;
    }
    if (kind === "tool" && !results.has(index)) {
      running.add(index);
    }
  }
  return running;
}

// answeredIndexOf is the index of the item an answered line follows, from the key of the item newest when its answer was
// pressed: -1 when that was none, so the line draws first, and the item count when that item is no longer drawn, so the
// line draws after every item.
function answeredIndexOf(after: string | null, keys: string[]): number {
  if (after === null) {
    return -1;
  }
  const index = keys.indexOf(after);
  return index === -1 ? keys.length : index;
}

// newestItemKey is the key of the newest item a conversation draws, which an answer records when it is pressed, or null
// when it draws none.
export function newestItemKey(conversation: Conversation | null): string | null {
  const keys = itemKeys(shownConversation(conversation)?.items ?? []);
  return keys.at(-1) ?? null;
}

// Only the occurrence suffix depends on neighboring rows. An append should not serialize
// every previous tool input and result again. Streamed items are replaced, never edited.
const keyBases = new WeakMap<ConversationItem, string>();
function itemKeyBase(item: ConversationItem): string {
  const cached = keyBases.get(item);
  if (cached !== undefined) return cached;
  // Results never own a DOM row. Only the answer boundary can point to
  // one. Identify it by call and time without retaining its entire output
  // again as JSON in every open tab.
  const base = item.kind === "result" ? JSON.stringify([item.kind, String(item.time), item.id]) : JSON.stringify([
    item.kind,
    String(item.time),
    item.text,
    item.tool,
    item.input,
    item.id,
    item.error,
    item.notice,
    item.trigger,
    String(item.tokens),
  ]);
  keyBases.set(item, base);
  return base;
}

// itemKeys keys each item by its content, so a row keeps its key while the window drops items from the top or prepends
// older ones. An item whose content repeats a newer one takes an occurrence suffix counted from the newest: the
// occurrence of an item then depends only on the items after it, so a page prepended above leaves every held key as
// it was. A repeat appended after an item renumbers the item's earlier twins, which remount.
function itemKeys(items: ConversationItem[]): string[] {
  const seen = new Map<string, number>();
  const keys: string[] = new Array<string>(items.length);
  for (let index = items.length - 1; index >= 0; index -= 1) {
    const item = items[index];
    const base = itemKeyBase(item);
    const occurrence = seen.get(base) ?? 0;
    seen.set(base, occurrence + 1);
    keys[index] = occurrence === 0 ? base : `${base}#${occurrence}`;
  }
  return keys;
}

// dayLabelFormat is the formatter of a day rule's label, as the rule's words are in English: Monday 16 November.
const dayLabelFormat = new Intl.DateTimeFormat("en-GB", { weekday: "long", day: "numeric", month: "long" });

// dayLabel is the label of the day rule for the local day a time falls on.
function dayLabel(time: bigint): string {
  return dayLabelFormat.format(new Date(Number(time) * secondsToMillis));
}

// dayOfTime is the local day a time falls on, as toDateString names it, or "" for a time of 0, which is no time: clock
// draws none for it either.
function dayOfTime(time: bigint): string {
  return time === 0n ? "" : new Date(Number(time) * secondsToMillis).toDateString();
}

// dayChanged is whether the row at first opens a local day, and so draws a day rule before it: the first row drawn when
// its day is not today (today is the day of the reader's now, or undefined when it has none, and then no first row
// opens a day), and any other row whose day is not the day of the item before it. A row whose item or whose predecessor
// has no time opens no day.
function dayChanged(items: ConversationItem[], first: number, today: string | undefined, firstRow: boolean): boolean {
  const day = dayOfTime(items[first].time);
  if (day === "") {
    return false;
  }
  if (firstRow) {
    return today !== undefined && day !== today;
  }
  const before = dayOfTime(items[first - 1].time);
  return before !== "" && before !== day;
}

// clockFormat is the formatter of every gutter time: 24-hour hours and minutes in the local zone. One formatter serves
// all rows, since a formatter built per call costs far more than the format it makes.
const clockFormat = new Intl.DateTimeFormat([], { hour: "2-digit", minute: "2-digit", hourCycle: "h23" });

export function clock(time: bigint): string {
  if (time === 0n) {
    return "";
  }
  return clockFormat.format(new Date(Number(time) * secondsToMillis));
}
