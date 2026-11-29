// The stories of the running card (round 8, D11, section 4): a sub-agent held open with its brief from the call that started
// it and its last report, a shell left running with its command as machine text, a design's scout that has reported nothing,
// and the pill under the card's head. The clock is set at the fixtures' instant.

import type { Stories } from "./catalog/story";
import { liveEpoch } from "./fixtures/clock";
import { RunningCard as Card, RunningState as State, type RunningThing } from "./runningcard";

const now = Date.parse(liveEpoch) / 1000;

const agent: RunningThing = {
  key: "running:a1",
  type: "agent",
  who: "Explore",
  what: "Find every caller of keeperFor",
  brief: "Find every caller of `keeperFor` in `internal/` and say which of them pass a week and which a day.",
  started: now - 131,
  doing: "Read internal/rota/keeper.go",
  starter: "this conversation's turn",
};

const shell: RunningThing = {
  key: "running:s1",
  type: "shell",
  who: "shell",
  what: "just dev",
  brief: "just dev",
  started: now - 2470,
  doing: "",
  starter: "this conversation's turn",
};

const scout: RunningThing = {
  key: "running:st1",
  type: "step",
  who: "scout",
  what: "How is a table published, and what identifies one?",
  brief: "How is a table published, and what identifies one? Read `tables/publish.go` and the store it writes to.",
  started: now - 100,
  doing: "",
  starter: "the design tide-alerts",
};

export const RunningCard: Stories = {
  agent: () => <Card thing={agent} now={now} />,
  shell: () => <Card thing={shell} now={now} />,
  step: () => <Card thing={scout} now={now} />,
};

export const RunningState: Stories = {
  default: () => <State thing={agent} now={now} />,
};
