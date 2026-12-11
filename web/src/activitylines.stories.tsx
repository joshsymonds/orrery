// The stories of ActivityLines: one running sub-agent, several things running with a design's scout first, four running
// folded to three lines and a count, the one line lit whose thing is held open as a card, a blocking Bash call drawn after
// a sub-agent, and nothing running, which draws no container.

import { ActivityLines as Lines } from "./activitylines";
import type { Stories } from "./catalog/story";
import type { ActivityLine } from "./work";

const noop = () => undefined;

// now is the clock the fixture's times are read from, in unix seconds.
const now = 1_700_000_000;

// line is an activity line with the fields its kind does not use at their empty values.
function line(init: Pick<ActivityLine, "key" | "type" | "who" | "what" | "doing" | "started">): ActivityLine {
  return { mono: init.type === "shell", design: "", toolUseId: "", ...init };
}

const scout = line({
  key: "step-publish",
  type: "step",
  who: "scout",
  what: "How is a table published, and what identifies one?",
  doing: "",
  started: now - 100,
});

const explore = line({
  key: "task-explore",
  type: "agent",
  who: "Explore",
  what: "Find every caller of keeperFor",
  doing: "Grep keeperFor\\(",
  started: now - 131,
});

const reviewer = line({
  key: "task-reviewer",
  type: "agent",
  who: "reviewer",
  what: "Review the query change",
  doing: "Read query.go",
  started: now - 48,
});

const dev = line({
  key: "task-dev",
  type: "shell",
  who: "shell",
  what: "pnpm dev --port 5173",
  doing: "ready on :5173",
  started: now - 2460,
});

const warm = line({
  key: "task-warm",
  type: "shell",
  who: "shell",
  what: "sleep 1800 && just warm",
  doing: "",
  started: now - 720,
});

// bash is the main conversation's blocking call: its tool is who, and its command is machine text.
const bash: ActivityLine = {
  key: "call:toolu-bash",
  type: "call",
  who: "Bash",
  what: "go test ./internal/rota -count=1",
  doing: "",
  started: now - 125,
  mono: true,
  design: "",
  toolUseId: "toolu-bash",
};

export const ActivityLines: Stories = {
  one: () => <Lines lines={[explore]} now={now} open={null} onOpen={noop} />,
  several: () => <Lines lines={[scout, explore, dev]} now={now} open={null} onOpen={noop} />,
  many: () => <Lines lines={[scout, explore, reviewer, dev, warm]} now={now} open={null} onOpen={noop} />,
  open: () => <Lines lines={[scout, explore, dev]} now={now} open="task-explore" onOpen={noop} />,
  call: () => <Lines lines={[explore, bash]} now={now} open={null} onOpen={noop} />,
  nothing: () => (
    <>
      <Lines lines={[]} now={now} open={null} onOpen={noop} />
      <p class="inote">
        <span>nothing is drawn: nothing is running</span>
      </p>
    </>
  ),
};
