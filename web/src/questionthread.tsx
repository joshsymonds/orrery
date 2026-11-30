import type { JSX } from "preact";
import { useState } from "preact/hooks";

import { contractSlug } from "./contracts";
import { IdChip } from "./contractline";
import { WhoTag } from "./designmarks";
import type { DesignLogLine, DesignQuestion, RecordMaker } from "./gen/orrery/v1/designs_pb";
import { Icon } from "./glyphs";
import { noticeClock } from "./noticewords";
import { whereOfLog, whoOf } from "./stagewho";

// QuestionPlace is where a question's block is drawn: in its design, or in the conversation that asked it.
export type QuestionPlace = "design" | "conversation";

// QuestionAnswer is what a question's box or Accept sends: the box's words, which are said in the question's thread and
// leave it open, or accept, which answers it with the recommendation.
export type QuestionAnswer = { accept: true } | { words: string };

export interface QuestionThreadProps {
  question: DesignQuestion;
  // lines are the design's log lines that name the question, oldest first.
  lines: DesignLogLine[];
  place: QuestionPlace;
  onAnswer: (answer: QuestionAnswer) => Promise<void>;
  // onOther shows the same thread in the other place it is drawn: the conversation's, from the design. Absent, the head
  // draws no link, since a link that goes nowhere would be a choice the page does not carry out.
  onOther?: () => void;
}

// answerFailedLine is a refused answer's words when its call fails without a message: the box keeps its words, so the
// answer can be sent again.
const answerFailedLine = "Not answered. Your answer is kept.";

// askedWhat is the what of the log line that asked the question. Its words are the question itself, which the block draws
// above its thread, so the line is not one of the thread's messages.
const askedWhat = "asked";

// optionKeys are the key caps of the options, in order.
const optionKeys = "abcdefghij";

// messagesOf are the lines of a question's thread: every line that names it, but the one that asked it.
function messagesOf(lines: DesignLogLine[]): DesignLogLine[] {
  return lines.filter((line) => line.what !== askedWhat);
}

// shortOf is a question's first line, which its settled line names it by.
function shortOf(text: string): string {
  return text.split("\n")[0] ?? text;
}

// Thread draws a question's messages, oldest first: each line's WhoTag, its time and where it was said, and what was said
// at body size, the owner's on his rail. A line with no words draws its what.
function Thread({ lines, id }: { lines: DesignLogLine[]; id: string }): JSX.Element {
  return (
    <div class="qt-thread" aria-label={`about ${id}`}>
      {lines.map((line) => {
        const kind = line.maker?.kind ?? "";
        const who = whoOf(kind);
        const where = whereOfLog(kind, line.session);
        return (
          <div key={String(line.seq)} class={`qt-msg ${who}`}>
            <WhoTag who={who} />
            <span class="at">{where === "" ? noticeClock(line.time) : `${noticeClock(line.time)} · ${where}`}</span>
            <span class="tx">{line.words === "" ? line.what : line.words}</span>
          </div>
        );
      })}
    </div>
  );
}

// stateChip is what an open thread's head says of its back and forth: that the Director answered him, in attention, when
// the Director said the last word; that the Director is reading his answer, live, when he did; and nothing with no message.
function stateChip(messages: DesignLogLine[]): JSX.Element | null {
  const last = messages.at(-1);
  if (last === undefined) {
    return null;
  }
  return whoOf(last.maker?.kind ?? "") === "director" ? (
    <span class="chip attention">the Director answered you</span>
  ) : (
    <span class="chip live">the Director is reading your answer</span>
  );
}

// placeWords says where a question was settled, by its place: in the design, on the contract, or else in the
// conversation, which is where an answer with no place is taken to have been given.
function placeWords(place: string): string {
  if (place === "design") {
    return "in the design";
  }
  if (place === "contract") {
    return "on the contract";
  }
  return "in the conversation";
}

// settledHow says how a settled question was settled: the Director's reason for one it settled; that you accepted the
// recommendation, and where; or your words, quoted, and where you gave them. A reply in the conversation with no place
// reads as your reply there; any other answer reads as your answer where its place says.
function settledHow(question: DesignQuestion, maker: RecordMaker | undefined): string {
  const kind = maker?.kind ?? "";
  if (kind === "conversation") {
    return maker?.reason ?? "";
  }
  const where = placeWords(question.place);
  if (question.accepted) {
    return `you accepted the recommendation, ${where}`;
  }
  const quote = maker?.quote ?? "";
  const words = kind === "owner_conversation" && quote !== "" ? quote : question.answer;
  if (kind === "owner_conversation" && question.place === "") {
    return `from your reply in the conversation: “${words}”`;
  }
  return `from your answer ${where}: “${words}”`;
}

// Settled draws a settled question as one line on the ok rail (DECISIONS.md F2): who settled it, its id, its question,
// the answer in bold and when, then under it how, then its thread folded behind "N messages about it". The Director's
// line is in the engine's colour.
function Settled(props: { question: DesignQuestion; messages: DesignLogLine[]; id: string; anchor?: string }): JSX.Element {
  const { question, messages, id, anchor } = props;
  const [open, setOpen] = useState(false);
  const director = question.maker?.kind === "conversation";
  return (
    <section
      class={director ? "ask folded settled qline qthread convo" : "ask folded settled qline qthread"}
      aria-label={`question ${id}`}
      id={anchor}
    >
      <span class="lbl">{director ? "The Director settled" : "You settled"}</span>
      <IdChip id={id} />
      <span class="qq">{shortOf(question.text)}</span>
      <b class="qa">{question.answer}</b>
      {question.answered !== 0n && <span class="ink-3">{`· ${noticeClock(question.answered)}`}</span>}
      <span class="why">{settledHow(question, question.maker)}</span>
      {messages.length > 0 && (
        <button type="button" class="fold-line" aria-expanded={open} onClick={() => setOpen((was) => !was)}>
          <Icon name={open ? "chevronDown" : "chevronRight"} />
          <span>{`${messages.length} ${messages.length === 1 ? "message" : "messages"} about it`}</span>
        </button>
      )}
      {open && <Thread lines={messages} id={id} />}
    </section>
  );
}

// optionRow is one option an open question draws: its label, and the description it was given, empty when it has none.
type OptionRow = { label: string; description: string };

// optionRowsOf are the options an open question draws: its choices with their descriptions when it has any, and its bare
// labels otherwise.
function optionRowsOf(question: DesignQuestion): OptionRow[] {
  if (question.choices.length > 0) {
    return question.choices.map((choice) => ({ label: choice.label, description: choice.description }));
  }
  return question.options.map((label) => ({ label, description: "" }));
}

// QuestionThread draws one design question as its own small conversation (DECISIONS.md F2), the same block in the design
// and in the conversation that asked it. While it is open its head says it asks you, its id, who asked and when, and the
// contract it concerns, then how its back and forth stands, a chip for each row it concerns, and, where it is carried out,
// the way to the other place. Then the question; each option as a row with its key cap, its name and the recommended one
// marked, its description under it, and under the recommended one its reason as "Why:"; the thread; and its foot: a
// one-line box, an icon-only Send that is the primary control only with a draft, and "Accept: ‹recommendation›", which is
// primary while the box is empty. A press on an option's row puts that option in the box. Once it is settled it draws
// one line.
export function QuestionThread({ question, lines, place, onAnswer, onOther }: QuestionThreadProps): JSX.Element {
  const [words, setWords] = useState("");
  const [sending, setSending] = useState(false);
  const [failure, setFailure] = useState("");

  const id = `Q${question.id}`;
  const anchor = place === "design" ? id : undefined;
  const messages = messagesOf(lines);
  const draft = words.trim();

  // answer sends one answer and holds the box and both buttons until the call settles. A refused call shows its
  // message, and the box keeps its words. Words that were said land in the thread, so the box empties once they have
  // been said, unless the owner has typed on since.
  async function answer(call: QuestionAnswer): Promise<void> {
    if (sending) {
      return;
    }
    setSending(true);
    setFailure("");
    try {
      await onAnswer(call);
      if ("words" in call) {
        setWords((current) => (current.trim() === call.words ? "" : current));
      }
    } catch (error) {
      setFailure(error instanceof Error && error.message !== "" ? error.message : answerFailedLine);
    }
    setSending(false);
  }

  if (question.answered !== 0n) {
    return <Settled question={question} messages={messages} id={id} anchor={anchor} />;
  }

  const asker = [
    "the Director",
    question.asked === 0n ? "" : noticeClock(question.asked),
    question.contract === "" ? "" : contractSlug(question.contract),
  ]
    .filter((part) => part !== "")
    .join(" · ");
  const recommended = question.recommendation;
  const rows = optionRowsOf(question);
  return (
    <section class="ask qthread" aria-label={`question ${id}`} id={anchor}>
      <div class="head">
        <span class="lbl">Asks you</span>
        <IdChip id={id} />
        <span class="cut">{asker}</span>
        <span class="end">
          {stateChip(messages)}
          {question.concerns.map((row, index) => (
            <span key={index} class="chip">{`concerns ${row.row}`}</span>
          ))}
          {onOther !== undefined && (
            <button type="button" class="link qt-other" onClick={onOther}>
              {place === "design" ? "also in the conversation" : "also in the design"}
            </button>
          )}
        </span>
      </div>
      <p class="q">{question.text}</p>
      {rows.length > 0 && (
        <div class="opts qopts">
          {rows.map((row, index) => {
            const isRecommended = row.label === recommended;
            return (
              <button
                key={index}
                type="button"
                class="opt"
                title={`Puts this in the box to send to ${id}`}
                onClick={() => setWords(row.label)}
              >
                <span class="opt-head">
                  <kbd class="attn">{optionKeys.charAt(index)}</kbd>
                  <span class="nm">{row.label}</span>
                  {isRecommended && <span class="chip">recommended</span>}
                </span>
                {row.description !== "" && <span class="ds">{row.description}</span>}
                {isRecommended && question.reason !== "" && <span class="ds">{`Why: ${question.reason}`}</span>}
              </button>
            );
          })}
        </div>
      )}
      {messages.length > 0 && <Thread lines={messages} id={id} />}
      <div class="qt-foot">
        <div class="field qt-box">
          {/* The box asks back: what is sent here is said in the question's thread, and the question stays open until
              an answer settles it. Accept is the one control that answers. The box's accessible name stays "answer" for
              the controls that find it by that name; its description says what the box is for. */}
          <input
            aria-label="answer"
            aria-description={`Answer ${id}, or ask about it`}
            placeholder={`Answer ${id}, or ask about it`}
            value={words}
            onInput={(event) => setWords(event.currentTarget.value)}
            onKeyDown={(event) => {
              if (event.key === "Enter" && draft !== "") {
                event.preventDefault();
                void answer({ words: draft });
              }
            }}
          />
        </div>
        <button
          type="button"
          class={draft === "" ? "btn icon-only send" : "btn icon-only send primary"}
          aria-label="Send"
          title={`Say this to ${id}. It stays open until you answer it.`}
          disabled={sending || draft === ""}
          onClick={() => void answer({ words: draft })}
        >
          <Icon name="send" />
        </button>
        {recommended !== "" && (
          <button
            type="button"
            class={draft === "" ? "btn primary accept" : "btn accept"}
            disabled={sending}
            title={`Answers ${id} with the recommendation.`}
            onClick={() => void answer({ accept: true })}
          >
            <Icon name="check" />
            <span>{`Accept: ${recommended}`}</span>
          </button>
        )}
        {sending && <span class="inote">sending…</span>}
      </div>
      {failure !== "" && (
        <p class="inote error" role="alert">
          <Icon name="warn" />
          <span>{failure}</span>
        </p>
      )}
    </section>
  );
}
