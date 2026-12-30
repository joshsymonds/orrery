export interface SeenClock {
  now(): number;
  setTimeout(fn: () => void, ms: number): unknown;
  clearTimeout(handle: unknown): void;
}

export interface SeenWindow {
  document: {
    visibilityState: string;
    hasFocus(): boolean;
    addEventListener(type: string, fn: () => void): void;
    removeEventListener(type: string, fn: () => void): void;
  };
  addEventListener(type: string, fn: () => void): void;
  removeEventListener(type: string, fn: () => void): void;
}

const DWELL_MS = 1000;
const INPUT_WINDOW_MS = 30_000;
const INPUT_EVENTS = ["keydown", "pointerdown", "pointermove", "wheel"];

export const realClock: SeenClock = {
  now: () => Date.now(),
  setTimeout: (fn, ms) => setTimeout(fn, ms),
  clearTimeout: (handle) => clearTimeout(handle as ReturnType<typeof setTimeout>),
};

// The presence rule: the page is visible, the document has focus, and input arrived within INPUT_WINDOW_MS.
function presenceRule(visible: boolean, focused: boolean, lastInput: number | undefined, now: number): boolean {
  return visible && focused && lastInput !== undefined && now - lastInput <= INPUT_WINDOW_MS;
}

// Reports presence under the rule above. present() is the rule as it stands now. onPresent runs when an input, focus
// or visibility event finds the page present when it was not present just before, so it does not repeat while
// presence lasts. Focus and visibility are kept as the last event left them, so a change begins presence only when
// the page was not present before it.
export function watchPresence(
  win: SeenWindow,
  onPresent: () => void,
  clock: SeenClock = realClock,
): {
  present(): boolean;
  inputTime(): number | undefined;
  stop(): void;
} {
  const doc = win.document;
  let lastInput: number | undefined;
  let shownVisible = doc.visibilityState === "visible";
  let shownFocused = doc.hasFocus();

  function present(): boolean {
    return presenceRule(doc.visibilityState === "visible", doc.hasFocus(), lastInput, clock.now());
  }

  function began(wasPresent: boolean) {
    if (!wasPresent && present()) onPresent();
  }

  function onInput() {
    const wasPresent = presenceRule(shownVisible, shownFocused, lastInput, clock.now());
    lastInput = clock.now();
    shownVisible = doc.visibilityState === "visible";
    shownFocused = doc.hasFocus();
    began(wasPresent);
  }

  function onFocus() {
    const wasPresent = presenceRule(shownVisible, shownFocused, lastInput, clock.now());
    shownFocused = true;
    began(wasPresent);
  }

  function onBlur() {
    shownFocused = false;
  }

  function onVisibility() {
    const wasPresent = presenceRule(shownVisible, shownFocused, lastInput, clock.now());
    shownVisible = doc.visibilityState === "visible";
    began(wasPresent);
  }

  for (const type of INPUT_EVENTS) doc.addEventListener(type, onInput);
  doc.addEventListener("visibilitychange", onVisibility);
  win.addEventListener("focus", onFocus);
  win.addEventListener("blur", onBlur);

  return {
    present,
    inputTime: () => lastInput,
    stop() {
      for (const type of INPUT_EVENTS) doc.removeEventListener(type, onInput);
      doc.removeEventListener("visibilitychange", onVisibility);
      win.removeEventListener("focus", onFocus);
      win.removeEventListener("blur", onBlur);
    },
  };
}

// Decides when resting on a row counts as having seen it (decision ED8). The row is written
// once, after DWELL_MS of presence: the page visible, the document focused, and input within
// INPUT_WINDOW_MS. A window focus or a visibility change restarts the check, and input restarts it only when it
// begins presence.
export function watchSeen(
  win: SeenWindow,
  write: (key: string) => void,
  clock: SeenClock = realClock,
  lastInput?: number,
): {
  rest(key: string, unseen: boolean): void;
  stop(): void;
} {
  const doc = win.document;
  let key: string | undefined;
  let unseen = false;
  let written = false;
  let timer: { handle: unknown } | undefined;
  let stopped = false;

  function cancel() {
    if (timer !== undefined) {
      clock.clearTimeout(timer.handle);
      timer = undefined;
    }
  }

  function present(): boolean {
    return presenceRule(doc.visibilityState === "visible", doc.hasFocus(), lastInput, clock.now());
  }

  function fire() {
    timer = undefined;
    if (key === undefined || !present()) return;
    written = true;
    write(key);
  }

  function arm() {
    cancel();
    if (stopped || key === undefined || !unseen || written) return;
    timer = { handle: clock.setTimeout(fire, DWELL_MS) };
  }

  // Input restarts the check only when it begins presence or none is pending, so steady input such as pointer
  // movement never postpones a dwell already counting.
  function onInput() {
    const wasPresent = present();
    lastInput = clock.now();
    if (!wasPresent || timer === undefined) arm();
  }

  // A focus or a visibility change can begin presence, so it restarts the check.
  function onRearm() {
    arm();
  }

  for (const type of INPUT_EVENTS) doc.addEventListener(type, onInput);
  doc.addEventListener("visibilitychange", onRearm);
  win.addEventListener("focus", onRearm);

  return {
    rest(next: string, nextUnseen: boolean) {
      if (stopped || (next === key && nextUnseen === unseen)) return;
      if (next !== key) {
        key = next;
        written = false;
      }
      unseen = nextUnseen;
      arm();
    },
    stop() {
      stopped = true;
      cancel();
      for (const type of INPUT_EVENTS) doc.removeEventListener(type, onInput);
      doc.removeEventListener("visibilitychange", onRearm);
      win.removeEventListener("focus", onRearm);
    },
  };
}
