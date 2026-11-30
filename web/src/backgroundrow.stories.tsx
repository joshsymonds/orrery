// The stories of TaskLine: the line a task draws in the conversation where it ended, round 6's TaskLine: an agent that
// finished, an agent that failed, whose end is in the bad role, and a shell that was stopped.

import * as backgroundrow from "./backgroundrow";
import { type Stories, inReader } from "./catalog/story";

export const TaskLine: Stories = inReader({
  finished: () => (
    <backgroundrow.TaskLine type="agent" name="general-purpose" description="review export.go for overwrites" end="finished" />
  ),
  failed: () => (
    <backgroundrow.TaskLine
      type="agent"
      name="agent"
      description="check the csv writer"
      activity="timed out waiting for a reply"
      end="failed"
    />
  ),
  stopped: () => <backgroundrow.TaskLine type="shell" name="shell" description="pnpm dev --port 5173" end="stopped" />,
});
