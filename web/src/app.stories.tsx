// The stories of App: the inbox and the archived view, and each kind of page App shows, each drawn by PageStory at an address
// over the fixture slices. Page holds the states of the live scenarios: the address that names a state draws it, and
// where none does, an after step clicks the way there.

import { Code } from "@connectrpc/connect";

import { PageStory } from "./catalog/pagestory";
import type { Stories } from "./catalog/story";
import { askSlices } from "./fixtures/ask";
import { convoLoading, convoSendingSlices, convoSentWords, convoSlices, convoWorkingSlices } from "./fixtures/convo";
import { dockSlices, gatesSession, warmupSession } from "./fixtures/dock";
import {
  type AskAnswer,
  emptySlices,
  noNoticeSlices,
  noticeStackSlices,
  type PickerRowInit,
  type Slices,
  shippedSlices,
} from "./fixtures/slices";
import { createFixtureTransport, type FixtureTransport } from "./fixtures/transport";
import type { Address } from "./router";

const headlessSession = "4be0c6d2-8f3a-4c71-9e25-ephemeris001";
// The headless session that runs two sub-agents and one shell.
const buoySession = "6c2f9e14-3a7b-4d58-9b0e-2f7a1c8d4e55";
const panesList = "orrery.v1.Panes/List";

const inbox: Address = { view: "inbox", entry: null };

// sessionAt is the address of a headless session.
function sessionAt(id: string): Address {
  return { view: "inbox", entry: { kind: "session", id } };
}

// paneAt is the address of a terminal pane on halyard.
function paneAt(pane: string): Address {
  return { view: "inbox", entry: { kind: "pane", host: "halyard", pane } };
}

// immediate is the process's own setImmediate, where there is one, taken when this module loads. A test's act holds the
// page's renders until its turn ends, and that turn is a setImmediate turn, so a round that waits for one sees them.
const immediate = (globalThis as { setImmediate?: (callback: () => void) => unknown }).setImmediate;

// macrotask resolves after one macrotask turn: a message posted on a MessageChannel is delivered after the promise jobs
// queued before it, so the effects a page runs after its draw have run too. It arms no timer.
function macrotask(): Promise<void> {
  return new Promise((resolve) => {
    const channel = new MessageChannel();
    channel.port1.onmessage = () => {
      channel.port1.close();
      resolve();
    };
    channel.port2.postMessage(null);
  });
}

// nextRound lets the page draw what it has queued, and run the effects that follow a draw, before the story looks
// again: one setImmediate turn where the process has one, else one macrotask turn, which a stream's first frame needs.
function nextRound(): Promise<void> {
  return immediate === undefined ? macrotask() : new Promise((resolve) => immediate(resolve));
}

// whenDrawn calls act with the first element of root that matches selector and, with text, includes it, and resolves
// with what act returns. Each round lets the page draw before it looks again. act runs in the round the element is found,
// before a later draw can replace the element. A page that never draws it fails the story.
async function whenDrawn<T>(
  root: HTMLElement,
  selector: string,
  text: string,
  act: (element: HTMLElement) => T,
): Promise<T> {
  for (let round = 0; round < 50; round++) {
    const element = Array.from(root.querySelectorAll<HTMLElement>(selector)).find((candidate) =>
      (candidate.textContent ?? "").includes(text),
    );
    if (element !== undefined) {
      return act(element);
    }
    await nextRound();
  }
  throw new Error(`the page never drew ${selector}`);
}

// drawnWhen resolves with the element whenDrawn finds.
const drawnWhen = (root: HTMLElement, selector: string, text = ""): Promise<HTMLElement> =>
  whenDrawn(root, selector, text, (element) => element);

// clickWhen clicks the element whenDrawn finds.
const clickWhen = (root: HTMLElement, selector: string, text = ""): Promise<void> =>
  whenDrawn(root, selector, text, (element) => element.click());

// press sends one key press to target as the browser does: a keydown that bubbles up to the document, with the
// modifiers given.
function press(target: EventTarget, key: string, modifiers: KeyboardEventInit = {}): void {
  target.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true, ...modifiers }));
}

// typeInto types text into the field that selector names, as a key press does: the field takes the text and an input
// event reports it to the page. The page draws the change before the story goes on, and the field is returned.
async function typeInto(root: HTMLElement, selector: string, text: string): Promise<HTMLElement> {
  const field = await whenDrawn(root, selector, "", (element) => {
    const input = element as HTMLInputElement | HTMLTextAreaElement;
    input.value = text;
    input.dispatchEvent(new Event("input", { bubbles: true }));
    return element;
  });
  await nextRound();
  return field;
}

// The inbox's search button and its field, which the search states open and type into.
const searchButton = 'button[aria-label="Search conversations"]';
const searchField = 'input[aria-label="Search conversations"]';

// searchFor opens the inbox's search and types words into its field.
async function searchFor(root: HTMLElement, words: string): Promise<void> {
  await clickWhen(root, searchButton);
  await typeInto(root, searchField, words);
}

async function menuOpenedOn(root: HTMLElement, key: string): Promise<void> {
  await clickWhen(root, `[data-key="${key}"] button.more`);
}


// shownDockBox is the textarea of the dock that is shown: one per column, and the cursor's column is section.read.
const shownDockBox = "section.read .send > div:not([hidden]) textarea";

// warmupReply is a line of the warm-up's transcript, which is drawn once the conversation's first frame is. A dock the
// frame has not yet drawn is redrawn by it, and what was typed into the dock is lost.
const warmupReply = "The cache is warm for all 14 ports";

// typeInShownDock types text into the shown dock once the conversation's first frame is drawn, and focuses it.
async function typeInShownDock(root: HTMLElement, text: string): Promise<void> {
  await drawnWhen(root, "section.read", warmupReply);
  const box = await typeInto(root, shownDockBox, text);
  box.focus();
}

// pressInShownDock focuses the shown dock's textarea, once the conversation's first frame is drawn, and presses key in it.
async function pressInShownDock(root: HTMLElement, key: string): Promise<void> {
  await drawnWhen(root, "section.read", warmupReply);
  const box = await drawnWhen(root, shownDockBox);
  box.focus();
  press(box, key);
}

// sendInShownDock types text into the shown dock and presses Enter once the typing has drawn.
async function sendInShownDock(root: HTMLElement, text: string): Promise<void> {
  await typeInShownDock(root, text);
  await pressInShownDock(root, "Enter");
}

// fixtureStory draws App at address over one scenario's slices, and runs after, when given, once it has drawn.
const fixtureStory =
  (address: Address, slices: Slices, after?: (root: HTMLElement) => Promise<void>) => () => (
    <PageStory address={address} fixture={createFixtureTransport(slices)} after={after} />
  );

const warmupAt: Address = { view: "inbox", entry: { kind: "session", id: warmupSession } };
const gatesAt: Address = { view: "inbox", entry: { kind: "session", id: gatesSession } };
const pane17At: Address = { view: "inbox", entry: { kind: "pane", host: "halyard", pane: "%17" } };

// newField is New session's one field.
const newField = 'input[aria-label="New session"]';

async function openNew(root: HTMLElement): Promise<void> {
  await clickWhen(root, 'button[aria-label="Find or start a session"]');
  await drawnWhen(root, newField);
}

// askNew opens New session, types the words into its field and presses Enter in it, which sends them to Picker.Ask.
async function askNew(root: HTMLElement, words: string): Promise<void> {
  await openNew(root);
  press(await typeInto(root, newField, words), "Enter");
}

// fixtureWith is a fixture transport that answers Picker.Ask with the answer each words names, and serves everything
// else as the shipped slices do.
function fixtureWith(asks: [string, AskAnswer][]): FixtureTransport {
  return createFixtureTransport({ ...shippedSlices, asks: new Map(asks) });
}

// The New session words of round 6's New stories, and the rows Picker.Ask answers them with: the go-to row for pane %12,
// the tidepool resume, the start in ~/code/tidepool that starts with the words, and the start in its worktree.
const rosterWords = "roster page tidepool";
const rosterRows: PickerRowInit[] = [
  {
    token: "tok-jump",
    kind: "jump",
    dir: "/home/owner/code/tidepool",
    pane: "%12",
    label: "Why the roster page is slow past forty shifts",
    note: "A session that is waiting on you, 4 minutes old.",
  },
  {
    token: "tok-resume",
    kind: "resume",
    dir: "/home/owner/code/tidepool",
    label: "Tide table cache warm-up",
    note: "Stopped 2 days ago. Resuming picks it up where it was.",
  },
  {
    token: "tok-fresh",
    kind: "fresh",
    dir: "/home/owner/code/tidepool",
    note: "Start a new session in this directory.",
    prompt: true,
  },
  {
    token: "tok-worktree",
    kind: "pane",
    dir: "/home/owner/code/tidepool.worktrees/offline",
    note: "Start a new session in this worktree.",
  },
];

export const App: Stories = {
  inbox: () => <PageStory address={inbox} />,
  archived: () => <PageStory address={{ view: "archived", entry: null }} />,
  session: () => <PageStory address={{ view: "inbox", entry: { kind: "session", id: headlessSession } }} />,
  pane: () => <PageStory address={{ view: "inbox", entry: { kind: "pane", host: "halyard", pane: "%13" } }} />,
};

// convoWorkingAt is the reader of pane %11, the page the session finder opens over.
const convoWorkingAt: Address = { view: "inbox", entry: { kind: "pane", host: "halyard", pane: "%11" } };

// beaconAt is the reader of pane %12, tidepool's conversation with its question; staleAt is the reader of pane %21, commonframe's
// question asked five days before the fixtures' instant.
const beaconAt: Address = paneAt("%12");
const staleAt: Address = paneAt("%21");

// lighthouseAt is the page of lighthouse's project. Its key is its directory with no host, since the fixtures serve from
// halyard, the host that is left out of a key.
const lighthouseAt: Address = { view: "inbox", entry: { kind: "project", key: "|/home/owner/code/lighthouse" } };

// collapse waits for the page's expanded inbox and its collapse control, presses b on the document, and waits for the
// collapsed inbox's rail. Hovering a project shows its flyout.
async function collapse(root: HTMLElement, hover = false): Promise<void> {
  await clickWhen(root, '.inbox-foot button[aria-label="Collapse the inbox"]');
  await drawnWhen(root, '.panes[data-inbox="collapsed"] > .rail.start');
  if (hover) {
    root.querySelector(".rail-tiles > .vtile.cur")?.dispatchEvent(new Event("pointerover", { bubbles: true }));
    await nextRound();
  }
}

export const Page: Stories = {
  "inbox-home": () => <PageStory address={inbox} />,
  "inbox-waiting": () => (
    <PageStory address={inbox} after={(root) => clickWhen(root, ".inbox-attn .fchip.attention")} />
  ),
  "inbox-new": () => <PageStory address={inbox} after={(root) => clickWhen(root, ".inbox-attn .fchip.new")} />,
  "inbox-search": () => <PageStory address={inbox} after={(root) => searchFor(root, "tide")} />,
  "inbox-search-none": () => <PageStory address={inbox} after={(root) => searchFor(root, "harbour-pilot")} />,
  "inbox-row-menu": () => <PageStory address={inbox} after={(root) => menuOpenedOn(root, "pane:halyard:%12")} />,
  "inbox-folded": () => (
    <PageStory
      address={inbox}
      after={async (root) => {
        await clickWhen(root, 'button.fold[aria-label="Fold orrery"]');
        await nextRound();
        (await drawnWhen(root, 'section.dir[aria-label="orrery"]')).scrollIntoView({ block: "nearest" });
      }}
    />
  ),
  "inbox-archived": () => <PageStory address={{ view: "archived", entry: null }} />,
  "inbox-loading": () => (
    <PageStory address={inbox} fixture={createFixtureTransport({ ...shippedSlices, hold: new Set([panesList]) })} />
  ),
  "inbox-empty": () => <PageStory address={inbox} fixture={createFixtureTransport(emptySlices)} />,
  "inbox-error": () => (
    <PageStory address={inbox} fixture={createFixtureTransport({ ...shippedSlices, fail: new Set([panesList]) })} />
  ),
  // dock-running and dock-background hold the session's first sub-agent, and its first shell, open as a card (round 8, D11,
  // section 4), from their lines above the composer.
  "dock-running": () => (
    <PageStory address={sessionAt(buoySession)} after={(root) => clickWhen(root, '.activity-line[data-type="agent"]')} />
  ),
  "dock-background": () => (
    <PageStory address={sessionAt(buoySession)} after={(root) => clickWhen(root, '.activity-line[data-type="shell"]')} />
  ),
  "convo-working": () => <PageStory address={convoWorkingAt} fixture={createFixtureTransport(convoWorkingSlices)} />,
  "convo-blocks": () => (
    <PageStory
      address={paneAt("%25")}
      fixture={createFixtureTransport(convoSendingSlices)}
      after={async (root) => {
        // The transcript is drawn, then the reply box takes the words round 6 ends with and sends them. Control.Say is held,
        // so the message stays sending.
        await drawnWhen(root, "section.read", "bump the embedded tz database");
        press(await typeInto(root, shownDockBox, convoSentWords), "Enter");
        await drawnWhen(root, ".block.pending", convoSentWords);
      }}
    />
  ),
  "convo-lines": () => (
    <PageStory
      address={paneAt("%26")}
      fixture={createFixtureTransport(convoSlices)}
      after={async (root) => {
        // Four items open: the thought, the tool run, its failed call and the compaction. The failed call is one of the run's
        // calls, so the run opens first.
        await clickWhen(root, "button.line.thinking");
        await clickWhen(root, "button.fold.calls");
        await clickWhen(root, "button.call", "go test ./internal/roster -run Slow");
        await clickWhen(root, "button.rule.compaction");
      }}
    />
  ),
  "convo-markdown": () => <PageStory address={paneAt("%13")} />,
  "convo-find": () => (
    <PageStory
      address={paneAt("%11")}
      after={async (root) => {
        // The find bar opens once the transcript is drawn, and its query is typed after that.
        await drawnWhen(root, "section.read", "Cap the total retry window");
        await clickWhen(root, 'button[aria-label="Find in this conversation"]');
        await typeInto(root, 'input[placeholder="Find in this conversation"]', "jitter");
      }}
    />
  ),
  "convo-shell": () => <PageStory address={paneAt("%23")} />,
  "convo-loading": () => <PageStory address={paneAt("%28")} fixture={createFixtureTransport(convoLoading)} />,
  "convo-empty": () => <PageStory address={paneAt("%27")} fixture={createFixtureTransport(convoSlices)} />,
  "inbox-rail": () => <PageStory address={convoWorkingAt} after={(root) => collapse(root)} />,
  "inbox-flyout": () => <PageStory address={convoWorkingAt} after={(root) => collapse(root, true)} />,
  "inbox-narrow": () => <PageStory address={convoWorkingAt} />,
  project: () => <PageStory address={lighthouseAt} />,
  "ask-session": () => (
    <PageStory
      address={inbox}
      after={(root) => clickWhen(root, '.list .b-row[data-key="pane:halyard:%12"]')}
    />
  ),
  "ask-answered": fixtureStory(beaconAt, askSlices["ask-answered"], (root) =>
    clickWhen(root, ".ask .opt", "One query per week"),
  ),
  "ask-permission": fixtureStory(beaconAt, askSlices["ask-permission"]),
  "ask-many": fixtureStory(beaconAt, askSlices["ask-many"]),
  "ask-sending": fixtureStory(beaconAt, askSlices["ask-sending"], (root) =>
    clickWhen(root, ".ask .opt", "One query per week"),
  ),
  "ask-error": fixtureStory(beaconAt, askSlices["ask-error"], (root) =>
    clickWhen(root, ".ask .opt", "One query per week"),
  ),
  "ask-stale": fixtureStory(staleAt, askSlices["ask-stale"]),
  "ask-decline": fixtureStory(beaconAt, shippedSlices, (root) =>
    clickWhen(root, 'button[aria-label="More for this question"]'),
  ),
  "ask-unanswerable": fixtureStory(beaconAt, askSlices["ask-unanswerable"]),
  "new-empty": () => <PageStory address={convoWorkingAt} after={openNew} />,
  "new-working": () => (
    <PageStory
      address={convoWorkingAt}
      fixture={fixtureWith([[rosterWords, { held: true }]])}
      after={async (root) => {
        await askNew(root, rosterWords);
        await drawnWhen(root, ".count", "asking");
      }}
    />
  ),
  "new-results": () => (
    <PageStory
      address={convoWorkingAt}
      fixture={fixtureWith([[rosterWords, { rows: rosterRows }]])}
      after={async (root) => {
        await askNew(root, rosterWords);
        await drawnWhen(root, ".pick-row");
      }}
    />
  ),
  "new-form": () => (
    <PageStory
      address={convoWorkingAt}
      fixture={fixtureWith([[rosterWords, { rows: rosterRows }]])}
      after={async (root) => {
        await askNew(root, rosterWords);
        await clickWhen(root, ".pick-row", "in this directory");
        await drawnWhen(root, '[role="dialog"][aria-label="Start a session"] input[aria-label="Folder"]');
      }}
    />
  ),
  "new-none": () => (
    <PageStory
      address={convoWorkingAt}
      fixture={fixtureWith([["harbour pilot", { rows: [] }]])}
      after={async (root) => {
        await askNew(root, "harbour pilot");
        await drawnWhen(root, ".inote", "Nothing found");
      }}
    />
  ),
  "new-error": () => (
    <PageStory
      address={convoWorkingAt}
      fixture={fixtureWith([[rosterWords, { failure: Code.DeadlineExceeded }]])}
      after={async (root) => {
        await askNew(root, rosterWords);
        await drawnWhen(root, ".inote.error");
      }}
    />
  ),
  "dock-idle": fixtureStory(warmupAt, dockSlices["dock-idle"]),
  "dock-queued": fixtureStory(warmupAt, dockSlices["dock-queued"]),
  "dock-draft": fixtureStory(warmupAt, dockSlices["dock-draft"], (root) =>
    typeInShownDock(root, "And skip ports that are already warm."),
  ),
  "dock-interrupting": fixtureStory(warmupAt, dockSlices["dock-interrupting"], (root) =>
    pressInShownDock(root, "Escape"),
  ),
  "dock-interrupted": fixtureStory(warmupAt, dockSlices["dock-interrupted"]),
  "dock-interrupt-queue": fixtureStory(warmupAt, dockSlices["dock-interrupt-queue"]),
  "dock-cut-off": fixtureStory({ view: "inbox", entry: { kind: "session", id: headlessSession } }, dockSlices["dock-cut-off"]),
  "dock-pane-queue": fixtureStory(pane17At, dockSlices["dock-pane-queue"]),
  "dock-waiting": fixtureStory(warmupAt, dockSlices["dock-waiting"]),
  "dock-failed": fixtureStory(warmupAt, dockSlices["dock-failed"]),
  "dock-stopped": fixtureStory(warmupAt, dockSlices["dock-stopped"]),
  "dock-send-error": fixtureStory(warmupAt, dockSlices["dock-send-error"], (root) =>
    sendInShownDock(root, "Run it for January too."),
  ),
  "dock-send-unknown": fixtureStory(warmupAt, dockSlices["dock-send-unknown"], (root) =>
    sendInShownDock(root, "Run it for January too."),
  ),
  "dock-cancelled": fixtureStory(pane17At, dockSlices["dock-cancelled"]),
  "ask-later": fixtureStory(gatesAt, askSlices["ask-later"]),
  "convo-notices": () => <PageStory address={convoWorkingAt} fixture={createFixtureTransport(noticeStackSlices)} />,
  "notices-centre": () => (
    <PageStory address={convoWorkingAt} after={(root) => clickWhen(root, '.inbox-head .end button[aria-label="Notices"]')} />
  ),
  "notices-none": () => (
    <PageStory
      address={convoWorkingAt}
      fixture={createFixtureTransport(noNoticeSlices)}
      after={(root) => clickWhen(root, '.inbox-head .end button[aria-label="Notices"]')}
    />
  ),
  "notices-page": () => (
    <PageStory address={inbox} after={(root) => clickWhen(root, '.inbox-head .end button[aria-label="Notices"]')} />
  ),

};
