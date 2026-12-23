// The stories of ConvoRow: a conversation's row, alone, with what runs for it under it, and holding one of those things
// open. The rows are the fixture conversations the tree draws on the serving host, drawn with the real InboxRow, and the
// running things are invented, with no-op actions.

import type { VNode } from "preact";

import type { Stories } from "./catalog/story";
import { ConvoRow as ConvoRowView, type RunItem, RunRow as RunRowView } from "./convorow";
import { liveEpoch } from "./fixtures/clock";
import { shippedSlices } from "./fixtures/slices";
import type { HeldThing } from "./held";
import { inboxColumn } from "./inboxframe";
import { InboxRow } from "./inboxrow";
import type { MenuEntry } from "./menu";
import { type Row, rowsFrom } from "./rows";
import { buildTree, type Convo } from "./tree";

// now is the instant the fixtures are set at, in unix seconds, as the page takes it.
const now = Date.parse(liveEpoch) / 1000;

// tree is the inbox tree of the fixtures, as the page places them on the serving host.
const tree = buildTree({
  rows: rowsFrom(shippedSlices.panes.panes, shippedSlices.sessions.sessions, shippedSlices.headless.sessions),
  host: shippedSlices.host.host,
  view: "inbox",
});

// convoOf is the conversation the tree draws for the row key, which the fixtures must hold.
function convoOf(rowKey: string): Convo {
  const convo = tree.flatMap((project) => project.convos).find((candidate) => candidate.row.key === rowKey);
  if (convo === undefined) {
    throw new Error(`the fixture tree draws no conversation for ${rowKey}`);
  }
  return convo;
}

const noop = () => {};

// row draws the conversation's row as one line of the inbox list, with its More holding the items the App gives a row.
function row(line: Row): VNode {
  const items: MenuEntry[] = [
    { label: "Open in a new window", icon: "open", onSelect: noop },
    ...(line.unseen ? [{ label: "Mark seen", icon: "check", kbd: "x", onSelect: noop } satisfies MenuEntry] : []),
    ...(line.archiveKind === "none" ? [] : ["sep" as const, { label: "Archive", icon: "archive", onSelect: noop } satisfies MenuEntry]),
  ];
  return (
    <InboxRow
      row={line}
      now={now}
      cursor={false}
      more={{ open: false, items, toggle: noop, close: noop }}
      onOpen={noop}
      onSeen={noop}
    />
  );
}

// explore and dev are a sub-agent and a shell left running, as the tree draws each.
const explore: RunItem = { key: "running:t1", who: "Explore", what: "Find every caller of keeperFor", quiet: false };
const dev: RunItem = { key: "running:t2", who: "shell", what: "just dev: the tide tables server on :8088", quiet: true };

// convo draws the conversation with key, and what runs for it under it, in the inbox column, with held as the thing the
// desk holds open, if any.
function convo(key: string, running: readonly RunItem[] = [], held: HeldThing | null = null): VNode {
  return inboxColumn(
    <ConvoRowView convo={convoOf(key)} renderRow={row} onSelect={noop} held={held} running={running} />,
  );
}

export const ConvoRow: Stories = {
  // from-shell is the headless conversation started from the shell.
  "from-shell": () => convo("session:6c2f9e14-3a7b-4d58-9b0e-2f7a1c8d4e55"),
  // plain is the lamp's conversation, with nothing running, so it draws its row alone.
  plain: () => convo("pane:halyard:%11"),
  // running is a conversation with a sub-agent and a shell running for it.
  running: () => convo("pane:halyard:%22", [explore, dev]),
  // held is that conversation holding its sub-agent open: its block is the tab, its row and the sub-agent's row run their
  // necks out to the inbox's edge, and the sub-agent's row is in the open colour.
  held: () => convo("pane:halyard:%22", [explore, dev], { key: explore.key, convo: "pane:halyard:%22" }),
};

// runRow draws one running thing's row in the inbox column. Its held state is drawn in its conversation's tab, where its
// neck has somewhere to run, by ConvoRow's held story.
function runRow(item: RunItem): VNode {
  return inboxColumn(<RunRowView item={item} held={false} move="" onSelect={noop} />);
}

export const RunRow: Stories = {
  // agent is a sub-agent running for its conversation: who it is and what it is for.
  agent: () => runRow(explore),
  // shell is a shell left running, quiet.
  shell: () => runRow(dev),
};
