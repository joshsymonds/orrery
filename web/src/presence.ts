import { create } from "@bufbuild/protobuf";

import { type PresenceReportRequest, PresenceReportRequestSchema } from "./gen/orrery/v1/orrery_pb";
import type { SeenClock, SeenWindow } from "./seen";

const WINDOW_MS = 30_000;
const INPUT_EVENTS = ["keydown", "pointerdown", "pointermove", "wheel"];

// The viewing oneof of a Presence.Report request: the key of what the page shows, or no key.
export type Viewing = PresenceReportRequest["viewing"];

// The entry the cursor rests on, as the viewing key reads it: a row's kind and id, a step's, or an epic's.
export interface ViewedEntry {
  kind: "pane" | "session" | "epic" | "step";
  id: string;
}

// viewingOf maps the cursor's entry to the viewing key of its report. A pane row keys its pane, a session row or a
// step keys its session (a step's id is its session's), and an epic entry keys its epic. No entry keys nothing.
export function viewingOf(entry: ViewedEntry | null | undefined): Viewing {
  if (!entry) {
    return { case: undefined };
  }
  switch (entry.kind) {
    case "pane":
      return { case: "viewingPane", value: entry.id };
    case "session":
    case "step":
      return { case: "viewingSession", value: entry.id };
    case "epic":
      return { case: "viewingEpic", value: entry.id };
  }
}

// Reports send a Presence.Report request carrying the page's input age, the milliseconds since its newest input; the
// key of the view it shows; and foreground, whether the page is there. The page is there while it is visible, its
// document is focused, and its newest input was within WINDOW_MS. While it is there a report goes at least every
// WINDOW_MS. A report goes at once with foreground false when it stops being there: on hiding, on window blur, and
// WINDOW_MS after the newest input with no newer one. Input that returns it to there reports at once.
//
// Input sends by the input-age rule: the first input after WINDOW_MS without a send goes at once, and input within the
// window is sent once at the window's end, with the age of the newest input. Input while hidden is ignored, input while
// visible but unfocused counts as input with foreground false, and hiding drops a pending input send. Scroll is not
// input: the reader sets scrollTop itself.
//
// A request carries the key from viewing only while the page is visible and focused at the moment it is sent, and
// carries no key otherwise. The returned viewChanged is called when the view the page shows changes. While the page is
// visible and focused, and after some input, it sends at once with the newest input's age when the key differs from
// the last one sent. Without any input there is no newest input to age, so it sends nothing.
export function watchPresence(
  win: SeenWindow,
  send: (request: PresenceReportRequest) => void,
  clock: SeenClock,
  viewing: () => Viewing,
): { stop(): void; viewChanged(): void } {
  const doc = win.document;
  let newest: number | undefined;
  let lastSent: number | undefined;
  let lastForeground = false;
  let lastViewing: Viewing = { case: undefined };
  let blurred = false;
  let timer: { at: number; handle: unknown } | undefined;
  let stopped = false;

  function cancel() {
    if (timer !== undefined) {
      clock.clearTimeout(timer.handle);
      timer = undefined;
    }
  }

  // focused reports whether the page is visible and its document focused, the state the viewing key needs.
  function focused(): boolean {
    return doc.visibilityState === "visible" && doc.hasFocus() && !blurred;
  }

  // there reports whether the page is there at now: focused, and with input within WINDOW_MS.
  function there(now: number): boolean {
    return focused() && newest !== undefined && now - newest < WINDOW_MS;
  }

  // due reports whether a send is owed at now: none has gone, or the last one is a window old.
  function due(now: number): boolean {
    return lastSent === undefined || now - lastSent >= WINDOW_MS;
  }

  // pending reports whether input has come since the last send, so the window's end owes a send for it.
  function pending(): boolean {
    return newest !== undefined && lastSent !== undefined && newest > lastSent;
  }

  function keyNow(): Viewing {
    return focused() ? viewing() : { case: undefined };
  }

  function sendAt(now: number, foreground: boolean, key: Viewing) {
    if (newest === undefined) return;
    lastSent = now;
    lastForeground = foreground;
    lastViewing = key;
    send(create(PresenceReportRequestSchema, { inputAgeMs: BigInt(now - newest), viewing: key, foreground }));
  }

  // nextDeadline is the time the next send falls due, or undefined when none does: the expiry of the newest input while
  // the page is there, and the window's end while a send is owed by it.
  function nextDeadline(): number | undefined {
    const expiry = lastForeground && newest !== undefined ? newest + WINDOW_MS : undefined;
    const windowEnd = lastSent !== undefined && (lastForeground || pending()) ? lastSent + WINDOW_MS : undefined;
    if (expiry === undefined) return windowEnd;
    if (windowEnd === undefined) return expiry;
    return Math.min(expiry, windowEnd);
  }

  // schedule keeps one timer, set no later than the next deadline. An early firing finds nothing owed and re-arms.
  function schedule() {
    const at = nextDeadline();
    if (at === undefined) {
      cancel();
      return;
    }
    if (timer !== undefined && timer.at <= at) return;
    cancel();
    timer = { at, handle: clock.setTimeout(fire, at - clock.now()) };
  }

  // fire sends what is owed at now: a there report when a window is due, or a not-there report when the page has
  // stopped being there, or the window's end of input that came while unfocused.
  function fire() {
    timer = undefined;
    const now = clock.now();
    if (there(now)) {
      if (due(now)) sendAt(now, true, keyNow());
    } else if (lastForeground || (pending() && due(now))) {
      sendAt(now, false, keyNow());
    }
    schedule();
  }

  function onInput() {
    if (doc.visibilityState !== "visible") return;
    const now = clock.now();
    newest = now;
    if (focused()) {
      // Input that returns the page to there reports at once; otherwise the window's rule applies.
      if (!lastForeground || due(now)) sendAt(now, true, keyNow());
    } else if (lastForeground || due(now)) {
      sendAt(now, false, keyNow());
    }
    schedule();
  }

  // Hiding reports not-there when the page was there, and sends any pending input's age with it, so no pending send
  // survives the hiding. Nothing is timed while hidden.
  function onVisibility() {
    if (doc.visibilityState === "visible") return;
    if (lastForeground || pending()) sendAt(clock.now(), false, { case: undefined });
    cancel();
  }

  function onBlur() {
    blurred = true;
    if (lastForeground) sendAt(clock.now(), false, keyNow());
    schedule();
  }

  function onFocus() {
    blurred = false;
  }

  function viewChanged() {
    if (stopped || newest === undefined || !focused()) return;
    const key = viewing();
    if (key.case === lastViewing.case && key.value === lastViewing.value) return;
    const now = clock.now();
    sendAt(now, there(now), key);
    schedule();
  }

  for (const type of INPUT_EVENTS) doc.addEventListener(type, onInput);
  doc.addEventListener("visibilitychange", onVisibility);
  win.addEventListener("blur", onBlur);
  win.addEventListener("focus", onFocus);

  return {
    stop() {
      stopped = true;
      cancel();
      for (const type of INPUT_EVENTS) doc.removeEventListener(type, onInput);
      doc.removeEventListener("visibilitychange", onVisibility);
      win.removeEventListener("blur", onBlur);
      win.removeEventListener("focus", onFocus);
    },
    viewChanged,
  };
}
