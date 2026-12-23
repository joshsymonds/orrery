import type { JSX } from "preact";
import { useState } from "preact/hooks";

import { type AskModel, type AskOption, staleWords } from "./askmodel";
import { Ctl } from "./ctl";
import { Icon } from "./glyphs";
import { ageText } from "./inboxrow";
import { Menu, type MenuEntry } from "./menu";
import { Sheet } from "./sheet";
import { ReplyText } from "./text";

// AskPhase is where a session's or pane's answer stands: open, sent and waiting for the stream, or refused.
export type AskPhase = "open" | "sending" | "error";

export interface AskProps {
  model: AskModel;
  now: number;
  phase: AskPhase;
  picked: number | null;
  note: string;
  narrow: boolean;
  onAnswer?: (n: number) => void;
  onNotNow?: () => void;
  onBringBack?: () => void;
  onDecline?: () => void;
  onArchive?: () => void;
}

const notNowTip =
  "Take it off your list. Nothing is sent: it stays waiting here, and anything new it asks comes back.";

// Ask draws one open question as its owner sees it: its head with the controls that answer, put off or decline it, its
// question and options, and the notes. It holds no answer of its own: its phase, picked option and note come in from the
// App, and a tap calls onAnswer.
export function Ask(props: AskProps): JSX.Element {
  const { model, now, narrow, note, onAnswer, onNotNow, onBringBack, onDecline, onArchive } = props;
  const [more, setMore] = useState(false);

  const sending = props.phase === "sending";
  const putOff = model.putOff;

  // pick sends an option. A press while an answer is in flight sends nothing.
  function pick(option: AskOption): void {
    if (sending || onAnswer === undefined) {
      return;
    }
    onAnswer(option.n);
  }

  const declineItems: MenuEntry[] = [
    {
      label: "Decline and end the turn",
      icon: "stop",
      sub: "denies the request",
      danger: true,
      onSelect: () => {
        setMore(false);
        onDecline?.();
      },
    },
  ];

  // A put-off question is quiet: it keeps its asked age, and draws no stale foot.
  const stale = putOff ? null : staleWords(model.asked, now);
  const age = ageText(model.asked, now);
  return (
    <section class={putOff ? "ask later" : "ask"} aria-label="a question for you">
      <div class="head">
        <span class="lbl">{putOff ? "Put off" : "Asks you"}</span>
        <span class="cut">{model.who}</span>
        {age !== "" && <span class="age">· {age} ago</span>}
        <span class="end">
          {model.kind === "permission" && <span class="chip attention">permission</span>}
          {!sending &&
            (putOff
              ? onBringBack !== undefined && <Ctl label="Bring it back" icon="retry" tip="Back on your list" onClick={onBringBack} />
              : onNotNow !== undefined && <Ctl label="Not now" icon="clock" tip={notNowTip} onClick={onNotNow} />)}
          {!sending && onDecline !== undefined && (
            <Ctl label="More for this question" only icon="more" expanded={more} onClick={() => setMore(!more)} />
          )}
          {more && !narrow && !sending && <Menu items={declineItems} />}
        </span>
      </div>
      <p class="q">
        <ReplyText text={model.question} />
      </p>
      {model.command !== null && (
        <figure class="cmd">
          <figcaption class="t-label">{model.command.tool}</figcaption>
          <pre>
            <code>{model.command.text}</code>
          </pre>
        </figure>
      )}
      {model.options.length === 0 && (
        <p class="inote">This question cannot be answered from here. Reply in words below.</p>
      )}
      {model.options.length > 0 && (
        <div class="opts">
          {model.options.map((option, index) => {
            const held = props.picked === option.n;
            const inner = (
              <>
                <span class="nm">{option.name}</span>
                {option.does !== "" && <span class="ds">{option.does}</span>}
              </>
            );
            if (!option.answerable || onAnswer === undefined) {
              return (
                <div key={index} class={held ? "opt picked" : "opt"}>
                  {inner}
                </div>
              );
            }
            return (
              <button
                key={index}
                type="button"
                class={held ? "opt picked" : "opt"}
                aria-pressed={held}
                onClick={() => pick(option)}
              >
                {inner}
              </button>
            );
          })}
        </div>
      )}
      {sending && (
        <div class="foot">
          <span class="inote">sending…</span>
        </div>
      )}
      {note !== "" && (
        <p class="inote error" role="alert">
          <Icon name="warn" />
          <span>{note}</span>
        </p>
      )}
      {stale !== null && (
        <div class="foot">
          <span class="inote">Asked {stale} ago and still waiting.</span>
          {model.archive !== null && onArchive !== undefined && (
            <button type="button" class="btn quiet" onClick={() => onArchive()}>
              <Icon name="archive" />
              <span>Archive this session</span>
            </button>
          )}
        </div>
      )}
      {more && narrow && !sending && onDecline !== undefined && (
        <Sheet title="More for this question" onClose={() => setMore(false)}>
          <Menu items={declineItems} />
        </Sheet>
      )}
    </section>
  );
}

export interface AskLineProps {
  name: string;
  question: string;
}

// AskLine draws an Ask once it is answered, as one line: what was answered.
export function AskLine({ name, question }: AskLineProps): JSX.Element {
  return (
    <div class="ask folded">
      <span class="lbl">You answered</span>
      <span>{name}</span>
      <span class="ink-3">· {question}</span>
    </div>
  );
}
