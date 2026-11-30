// The stories of QuestionThread: a question open with its options and its box; the same question with its options given
// descriptions, its recommendation's reason and the rows it concerns; the same question after the owner asked about it in
// the conversation and the Director answered him in its thread; its box typed into, as the owner types in it; and the
// question settled, folded to one line, by him and by the Director. Every name and word is invented.

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import type { VNode } from "preact";
import { useEffect, useRef } from "preact/hooks";

import type { Stories } from "./catalog/story";
import { at } from "./fixtures/clock";
import {
  DesignLogLineSchema,
  DesignQuestionSchema,
  DesignRowRefSchema,
  RecordMakerSchema,
  type DesignLogLine,
  type DesignQuestion,
} from "./gen/orrery/v1/designs_pb";
import * as drawing from "./questionthread";

const noop = async () => {};

// question is the open question Q1 of the rota design, with its recommended option.
function question(init: MessageInitShape<typeof DesignQuestionSchema> = {}): DesignQuestion {
  return create(DesignQuestionSchema, {
    id: 1n,
    contract: "rota/rota-export",
    text: "Bump the embedded tz database?\n\nThe pinned database lacks the 2026 Lisbon rule.",
    options: ["Keep the pin", "Allow the bump"],
    recommendation: "Keep the pin",
    asked: at("@13:50"),
    ...init,
  });
}

// asked is the conversation's line that asked Q1, with its maker.
const asked: DesignLogLine = create(DesignLogLineSchema, {
  seq: 1n,
  time: at("@13:50"),
  maker: create(RecordMakerSchema, { kind: "conversation" }),
  session: "rota-session",
  what: "asked",
  ids: ["Q1"],
  words: "Bump the embedded tz database?",
});

// said is the owner's message in Q1's thread, said in the conversation.
const said: DesignLogLine = create(DesignLogLineSchema, {
  seq: 2n,
  time: at("@13:52"),
  maker: create(RecordMakerSchema, { kind: "owner" }),
  session: "rota-session",
  what: "said",
  ids: ["Q1"],
  words: "Which of the two keeps the Lisbon case for the rota?",
});

// replied is the Director's answer to it, in the same thread.
const replied: DesignLogLine = create(DesignLogLineSchema, {
  seq: 3n,
  time: at("@13:53"),
  maker: create(RecordMakerSchema, { kind: "conversation" }),
  session: "rota-session",
  what: "said",
  ids: ["Q1"],
  words: "Keeping the pin: the rota reads Lisbon from the pinned copy until March, and nothing schedules past it.",
});

// Typed is the open question with its box typed into: the owner's words are set in the box once it has drawn, as a
// keystroke sets them, and no answer is sent.
function Typed(): VNode {
  const root = useRef<HTMLDivElement | null>(null);
  useEffect(() => {
    const box = root.current?.querySelector<HTMLInputElement>('input[aria-label="answer"]');
    if (box) {
      box.value = "Allow the bump, and say so in the record.";
      box.dispatchEvent(new Event("input", { bubbles: true }));
    }
  }, []);
  return (
    <div ref={root}>
      <drawing.QuestionThread question={question()} lines={[asked]} place="design" onAnswer={noop} />
    </div>
  );
}

export const QuestionThread: Stories = {
  open: () => <drawing.QuestionThread question={question()} lines={[asked]} place="design" onAnswer={noop} />,
  choices: () => (
    <drawing.QuestionThread
      question={question({
        options: ["Keep the pin", "Allow the bump"],
        choices: [
          { label: "Keep the pin", description: "The rota reads Lisbon from the pinned copy until March." },
          { label: "Allow the bump", description: "Takes the 2026 Lisbon rule now, and the rota is re-run." },
        ],
        reason: "Nothing schedules past March, so the pinned copy is enough for now.",
        concerns: [create(DesignRowRefSchema, { contract: "rota/rota-export", row: "R1" })],
      })}
      lines={[asked]}
      place="design"
      onAnswer={noop}
    />
  ),
  "answered-you": () => (
    <drawing.QuestionThread question={question()} lines={[asked, said, replied]} place="design" onAnswer={noop} />
  ),
  typing: () => <Typed />,
  settled: () => (
    <drawing.QuestionThread
      question={question({
        answer: "Keep the pin",
        accepted: true,
        answered: at("@14:02"),
        maker: create(RecordMakerSchema, { kind: "owner_serve" }),
        place: "design",
      })}
      lines={[asked, said, replied]}
      place="design"
      onAnswer={noop}
    />
  ),
  "settled-by-the-director": () => (
    <drawing.QuestionThread
      question={question({
        answer: "Keep the pin",
        answered: at("@14:02"),
        maker: create(RecordMakerSchema, {
          kind: "conversation",
          reason: "The rota reads Lisbon from the pinned copy until March.",
          delegation: "Decide the small ones.",
        }),
      })}
      lines={[asked]}
      place="design"
      onAnswer={noop}
    />
  ),
};
