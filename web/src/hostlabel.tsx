// HostLabel: the host a pane, a session, an epic or a step runs on, drawn with the host's icon. Inline it sits on its own
// row; on a card's heading it is drawn once, for the rows under it. Given the host's entry and the page's clock, it says
// when the host was last heard, marked offline once the page judges it so, and how much of its inbox the host waits on.

import type { JSX } from "preact";

import type { HostEntry } from "./gen/orrery/v1/orrery_pb";
import { Icon } from "./glyphs";
import { heardWords, hostOffline, inboxWords } from "./hostreach";

// HostLabel draws a host by its name. An empty name draws nothing. With the host's entry and the page's clock in unix
// seconds, it draws after the label what heardWords says, in a heard span that takes the class offline while the host is
// judged offline, and what inboxWords says, in an inbox-backlog span; a span whose words are '' is not drawn. Without both
// the entry and the clock it draws the name alone.
export function HostLabel({
  name,
  heading = false,
  entry,
  now,
}: {
  name: string;
  heading?: boolean;
  entry?: HostEntry;
  now?: number;
}): JSX.Element | null {
  if (name === "") {
    return null;
  }
  const words =
    entry === undefined || now === undefined
      ? null
      : { heard: heardWords(entry, now), inbox: inboxWords(entry, now), offline: hostOffline(entry, now) };
  return (
    <>
      <span class={heading ? "host-label heading" : "host-label"}>
        <Icon name="host" />
        <span class="name">{name}</span>
      </span>
      {words !== null && words.heard !== "" && <span class={words.offline ? "heard offline" : "heard"}>{words.heard}</span>}
      {words !== null && words.inbox !== "" && <span class="inbox-backlog">{words.inbox}</span>}
    </>
  );
}
