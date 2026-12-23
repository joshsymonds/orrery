// The stories of the running card: a sub-agent held open with its brief from the call that started it and its last report, a
// shell left running with its command as machine text, a blocking call, and a sub-agent that has reported nothing. The clock
// is set at the fixtures' instant.

import type { Stories } from "./catalog/story";
import { liveEpoch } from "./fixtures/clock";
import { RunningCard as Card, type RunningThing } from "./runningcard";

const now = Date.parse(liveEpoch) / 1000;

const agent: RunningThing = {
  key: "running:a1",
  type: "agent",
  who: "Explore",
  what: "Find every caller of keeperFor",
  brief: "Find every caller of `keeperFor` in `internal/` and say which of them pass a week and which a day.",
  started: now - 131,
  doing: "Read internal/rota/keeper.go",
};

const shell: RunningThing = {
  key: "running:s1",
  type: "shell",
  who: "shell",
  what: "just dev",
  brief: "just dev",
  mono: true,
  started: now - 2470,
  doing: "",
};

const bash: RunningThing = {
  key: "running:call:toolu-bash",
  type: "call",
  who: "Bash",
  what: "go test ./internal/rota -count=1",
  brief: "go test ./internal/rota -count=1",
  started: now - 125,
  doing: "",
  mono: true,
};

const quiet: RunningThing = {
  key: "running:a2",
  type: "agent",
  who: "Explore",
  what: "How is a table published, and what identifies one?",
  brief: "How is a table published, and what identifies one? Read `tables/publish.go` and the store it writes to.",
  started: now - 100,
  doing: "",
};

export const RunningCard: Stories = {
  agent: () => <Card thing={agent} now={now} />,
  shell: () => <Card thing={shell} now={now} />,
  "nothing-reported": () => <Card thing={quiet} now={now} />,
  call: () => <Card thing={bash} now={now} />,
};
