import type { JSX } from "preact";

import { Ask } from "./ask";
import { epicAsk, parkAsk } from "./askmodel";
import { AskFirst } from "./blocker";
import type { EpicsGetResponse } from "./gen/orrery/v1/epics_pb";
import { Icon, StateGlyph } from "./glyphs";
import { HostLabel } from "./hostlabel";
import { heardWords, type HostSight, hostOffline } from "./hostreach";
import { pipsOf, recordTasksOf } from "./record";
import { Pips } from "./pips";
import { askingOf, nowSentenceOf, stepLinesOf } from "./recordwords";
import { elapsed } from "./dockwords";

// NowSection is the record's Now: its one sentence, what asks placed first under it, and each running step as a row, its
// host inline after its label. An open question draws as its Ask, which answers on confirm, and an owner's park as its
// Ask, whose one answer is Retry, then Stop that asks first; a planner's park, and a park or question the epic's steerer holds, draw as one quiet line
// with no Ask, and every running step limited as Resume now.
// numberKeys is whether a digit key picks an option of the Ask; narrow (under 760px) draws it without key caps. A step
// whose host the page judges offline at now draws the dashed glyph and, in place of its state, the words that say when
// that host was last heard. now is the page's clock, a prop, and the judgement reads nothing else.
export function NowSection({
  detail,
  now,
  narrow,
  numberKeys,
  sight = new Map(),
  onAnswer,
  onRetry,
  onStop,
  onResume,
}: {
  detail: EpicsGetResponse;
  now: number;
  narrow: boolean;
  numberKeys: boolean;
  // sight is each listed host's entry; absent reads every host as live.
  sight?: HostSight;
  onAnswer: (questionId: string, choice: string, text: string) => Promise<string>;
  onRetry: () => void;
  onStop: () => void;
  onResume: () => void;
}): JSX.Element {
  const asking = askingOf(detail);
  const tasks = recordTasksOf(detail);
  const epic = detail.epic;
  const slug = epic?.slug ?? "";
  const hosts = new Map(detail.steps.map((step) => [step.id, step.host]));
  return (
    <section class="now" aria-label="Now">
      <div class="sec" data-hue="live">
        <Icon name="clock" />
        <span class="name">Now</span>
      </div>
      <p class="now-sentence">{nowSentenceOf(detail)}</p>
      {asking?.kind === "question" && epic !== undefined && (
        <Ask
          key={asking.question.id}
          model={epicAsk(epic, asking.question)}
          now={now}
          phase="open"
          picked={null}
          note=""
          keyCaps
          narrow={narrow}
          numberKeys={numberKeys}
          onConfirm={(choice, text) => onAnswer(asking.question.id, choice, text)}
        />
      )}
      {asking?.kind === "park" && epic !== undefined && (
        <>
          <Ask
            key="park"
            model={parkAsk(epic, asking.reason)}
            now={now}
            phase="open"
            picked={null}
            note=""
            keyCaps
            narrow={narrow}
            numberKeys={numberKeys}
            onConfirm={() => {
              onRetry();
              return Promise.resolve("");
            }}
          />
          <div class="doors">
            <AskFirst
              label="Stop…"
              question={`Stop ${slug}?`}
              confirm={`Stop ${slug}`}
              keep="Keep it running"
              onConfirm={onStop}
            />
          </div>
        </>
      )}
      {(asking?.kind === "planner" || asking?.kind === "steerer") && <p class="inote quiet">{asking.line}</p>}
      {asking?.kind === "limited" && (
        <button
          type="button"
          class="act"
          title="Try before the reset. A step still over the limit stays held."
          onClick={() => onResume()}
        >
          Resume now
        </button>
      )}
      <div class="tbl steps">
        {stepLinesOf(detail).map((line) => {
          const host = hosts.get(line.id) ?? "";
          const entry = sight.get(host);
          const down = hostOffline(entry, now);
          return (
            <div key={line.id} class={`tr t-${down ? "unreachable" : line.glyph}`}>
              {down ? (
                <StateGlyph state="unreachable" />
              ) : (
                <span class={`g g-${line.glyph}`} aria-label={line.glyph} />
              )}
              <span class="strong">
                {line.label}
                <HostLabel name={host} />
              </span>
              {line.task !== "" && <Pips cells={pipsOf(line.task, tasks)} />}
              <span class={down ? "doing wide unreach" : "doing wide"}>{down ? heardWords(entry, now) : line.doing}</span>
              <span class="end">{elapsed(now - line.since)}</span>
            </div>
          );
        })}
      </div>
    </section>
  );
}
