// The stories of Reply: round 6's Reply states, Default, a finished answer, and Live, an answer still being written, which
// ends in its caret. Every state draws inside the reader's element, where the reader's CSS applies.

import { type Stories, inReader } from "./catalog/story";
import { Reply as ReplyShape } from "./reply";

const answer = [
  "The rota export now writes **one file per week**.",
  "",
  "- the uploader retries each batch once",
  "- the export keeps `shifts.csv` as its header",
  "",
  "No other file changed.",
].join("\n");

const streaming = "The rota export now writes **one file per week**.\n\n- the uploader retries each";

const diagram = [
  "## Experiment runner",
  "",
  "~~~mermaid",
  "flowchart TB",
  '  Models["Model adapters<br/>Scripted · Replay · Live"]',
  '  subgraph World["Disposable experiment environment"]',
  '    subgraph Controller["Controller"]',
  '      D["orreryd"] --> DB[("SQLite")]',
  "    end",
  '    D <--> Network["Controllable network"]',
  "  end",
  "  Runner --> World",
  "  Models <--> Network",
  "~~~",
  "",
  "~~~sh",
  "echo 'ready'",
  "~~~",
].join("\n");

export const Reply: Stories = inReader({
  default: () => <ReplyShape text={answer} />,
  diagram: () => <ReplyShape text={diagram} />,
  live: () => <ReplyShape text={streaming} live />,
});
