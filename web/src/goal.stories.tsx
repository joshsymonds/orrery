import { create } from "@bufbuild/protobuf";
import type { Stories } from "./catalog/story";
import { HeadlessSessionSchema } from "./gen/vada/v1/vada_pb";
import { Goal as GoalButton } from "./goal";

export const Goal: Stories = {
  active: () => <div class="convo-head">
    <header class="title-row">
      <GoalButton session={create(HeadlessSessionSchema, {
        goalSummary: "Goal · active\nCheck the parser against incomplete records.\n\n2 continuations · 34m left",
        goalHistory: ["Started the parser checks", "Found an incomplete record"],
        goalActions: ["pause", "cancel"],
      })} send={async () => undefined} />
    </header>
  </div>,
};
