// The stories of DesignBlock: a design's record in the transcript as one line (round 8, section 4), by its kinds. The owner
// answered a question, the owner handed decisions to the Director, a steelman pass started, a contract was proposed and
// accepted, and a write refused because another conversation works the design.

import { create, type MessageInitShape } from "@bufbuild/protobuf";

import type { Stories } from "./catalog/story";
import { DesignBlock as Block, recordLook, refusedLook } from "./designrecord";
import { DesignsGetResponseSchema } from "./gen/orrery/v1/designs_pb";
import { ConversationItemSchema } from "./gen/orrery/v1/orrery_pb";

const ignore = () => {};
const design = "orrery-0668c87/tide-alerts";

// record is the tide-alerts design's record: an approach, a closure pass, a question the owner settled by answering, and a
// finding adopted.
const record = create(DesignsGetResponseSchema, {
  approaches: [{ seq: 2n, name: "A sender on the change record" }],
  stage: {
    steps: [{ step: "st1", kind: "closure", subject: "the revised drafts", status: "running" }],
    questions: [
      {
        id: 2n,
        text: "Who hears a changed table?",
        answer: "The harbour office and the pilots.",
        answered: 5n,
        maker: { kind: "owner_conversation", quote: "The harbour office and the pilots." },
      },
    ],
    ledger: [{ id: "D4", disposition: "adopted" }],
  },
});

// item is the design item of what, touching ids, with words: serve writes its text as its what, then its words.
function item(what: string, ids: string[], words = ""): MessageInitShape<typeof ConversationItemSchema> {
  return { kind: "design", time: 100n, text: words === "" ? what : `${what}\n${words}`, design: { design, what, ids } };
}

// block draws the design item's line, read with the record.
function block(init: MessageInitShape<typeof ConversationItemSchema>) {
  return <Block look={recordLook(create(ConversationItemSchema, init), record)} onOpen={ignore} />;
}

export const DesignBlock: Stories = {
  answered: () => block(item("answered", ["Q2"], "The harbour office and the pilots.")),
  delegated: () => block(item("delegated", ["G1"], "Decide the rest as I would.")),
  steelman: () => block(item("steelman started", ["st1"], "D1 to D4 adopted")),
  proposed: () => block(item("proposed", ["tidepool/office-alerts"])),
  accepted: () => block(item("accepted", ["tidepool/change-feed"], "Accept it.")),
  refused: () => <Block look={refusedLook(design)} onOpen={ignore} />,
};
