// The stories of the reader's head: ReaderHead draws the head over a conversation, titled, or with where, and the blocked line
// a turn that blocked the conversation leaves in the transcript, with a Bash call's label as machine text.

import { create } from "@bufbuild/protobuf";

import { type Stories, inReader } from "./catalog/story";
import { type ConversationItem, ConversationItemSchema } from "./gen/orrery/v1/orrery_pb";
import * as reader from "./reader";
import { TitleParts } from "./titleparts";

// blockedItem is a blocked item of a turn: its longest call's tool, label and seconds, and the turn's blocked seconds.
function blockedItem(tool: string, input: string, seconds: bigint, blockedSeconds: bigint): ConversationItem {
  return create(ConversationItemSchema, { kind: "blocked", time: 1_700_000_000n, tool, input, seconds, blockedSeconds });
}

export const ReaderHead: Stories = {
  titled: () => (
    <reader.ReaderHead
      label={<TitleParts dir="/home/owner/code/lighthouse" line="Retry backoff and jitter for the telemetry uploader" />}
      where=""
    />
  ),
  where: () => <reader.ReaderHead label="rota-export" where="lighthouse › T2 · implementing" />,
};

export const BlockedLine: Stories = inReader({
  bash: () => <reader.BlockedLine item={blockedItem("Bash", "go test ./internal/rota -count=1", 125n, 130n)} />,
  read: () => <reader.BlockedLine item={blockedItem("Read", "internal/rota/keeper.go", 4n, 130n)} />,
});

export const JumpToLatest: Stories = {
  reading: () => <reader.JumpToLatest reader={{ current: null }} />,
};
