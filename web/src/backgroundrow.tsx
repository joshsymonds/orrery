import type { JSX } from "preact";

import type { ConversationItem } from "./gen/orrery/v1/orrery_pb";
import { Icon } from "./glyphs";
import { partCurrent } from "./lines";
import { MarkedText } from "./text";

// TaskLineProps is what a TaskLine draws: its icon's type, agent or shell; its name, the sub-agent type or shell; its
// description; its latest activity; its end word once it has ended; whether it runs; onOpen, when a click opens
// something; and the find's query with current, the offset in the searched text where the current match starts, the
// name and the description being the searched text one to a line.
interface TaskLineProps {
  type: "agent" | "shell";
  name: string;
  description: string;
  activity?: string;
  end?: string;
  running?: boolean;
  onOpen?: () => void;
  query?: string;
  current?: number;
}

// The end words that mark a task's line: a failure, whose end is in the bad role, and a stop, which is quiet.
const markedEnds: ReadonlySet<string> = new Set(["failed", "stopped"]);

// TaskLine draws a task as a Line: its icon, its name, its description, its latest activity, its end word, and the
// running mark while it runs. A line whose task failed or was stopped carries that word as a class, so a failure's end is
// in the bad role (round 8, section 4). A line that opens something is a button. The name and the description are marked
// with the find's query.
export function TaskLine({
  type,
  name,
  description,
  activity = "",
  end = "",
  running = false,
  onOpen,
  query = "",
  current = -1,
}: TaskLineProps): JSX.Element {
  const className = ["line", "task", running && "running", markedEnds.has(end) && end].filter(Boolean).join(" ");
  const line = (
    <>
      <Icon name={type} />
      <span class="name">
        <MarkedText text={name} query={query} current={partCurrent(current, 0, name.length)} />
      </span>
      <span class="arg strong">
        <MarkedText text={description} query={query} current={partCurrent(current, name.length + 1, description.length)} />
      </span>
      {activity !== "" && <span class="more">{activity}</span>}
      {running && <span class="running-mark">running</span>}
      {end !== "" && <span class="end">{end}</span>}
    </>
  );
  if (onOpen === undefined) {
    return (
      <div class={className} data-shape="line">
        {line}
      </div>
    );
  }
  return (
    <button type="button" class={className} data-shape="line" onClick={onOpen}>
      {line}
    </button>
  );
}

// agentFinishedTask is the TaskLine an agent_finished item draws: the agent icon, the item's sub-agent type, its
// description, and its end word: finished when the agent is done, else the item's notice, failed or stopped.
export function agentFinishedTask(item: ConversationItem): TaskLineProps {
  return {
    type: "agent",
    name: item.tool,
    description: item.text,
    end: taskEndWord(item.notice),
  };
}

// taskEndWord is the word a task's line ends with once it has ended, round 6's: a done task reads finished, and any
// other end reads as its status or notice does.
function taskEndWord(status: string): string {
  return status === "done" ? "finished" : status;
}
