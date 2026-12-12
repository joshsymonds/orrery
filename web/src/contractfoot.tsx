// The foot of a contract's page (round 8, contract.js acceptBar): what is left to settle and Accept, or what was done,
// with every note and error inside the bar. Accept is one press, and the same is done by saying so in the conversation;
// the bar says which way it was done. Setting aside takes the owner's words, in a form in the bar at the desk and in a
// sheet on the phone.

import type { JSX } from "preact";

import { ByMark } from "./bymark";
import { type ByMark as Mark, leftSentence } from "./contracts";
import { Icon } from "./glyphs";
import { Sheet } from "./sheet";

// FootState is what the foot draws. drafting: no version is proposed yet. revising: the Director writes the next
// version. closed: things are left to settle, or an older version is drawn, when none are named. ready: nothing is left.
// ended: the contract's conversation has ended, and Accept is offered when it is ready.
// sending: Accept was pressed and has not answered. newer: Accept found a newer version than the one read. accepted
// and aside: what was done, by whom. error is a refusal or a note drawn in the bar of the state it is shown with.
export type FootState =
  | { kind: "drafting" }
  | { kind: "revising"; version: bigint }
  | { kind: "closed"; left: readonly string[] }
  | { kind: "ready"; version: bigint }
  | { kind: "ended"; version: bigint; ready: boolean }
  | { kind: "sending"; version: bigint }
  | { kind: "newer"; read: bigint; newest: bigint }
  | { kind: "accepted"; version: bigint; by: Mark | undefined; epic: boolean }
  | { kind: "aside"; at: string; by: Mark | undefined };

// AsideForm is the set-aside form while it is open: the contract's name, what setting it aside does, the words typed, and
// whether its call is being sent.
export interface AsideForm {
  name: string;
  sentence: string;
  words: string;
  sending: boolean;
}

export interface ContractFootProps {
  state: FootState;
  plan?: bigint;
  waitingForPlan?: boolean;
  // error is a refusal or note the last press drew, shown in the bar with a warn icon.
  error?: string;
  // aside is the set-aside form while it is open.
  aside?: AsideForm;
  // narrow draws the form as a sheet over the page, as the phone does.
  narrow?: boolean;
  // Each call is offered only when it is given: Talk, Set aside, Accept, Read the newer version, Open the epic, Reopen.
  onTalk?: () => void;
  onSetAside?: () => void;
  onAccept?: () => void;
  onReadNewer?: () => void;
  onOpenEpic?: () => void;
  onReopen?: () => void;
  // The set-aside form's calls: its words changed, Keep it proposed, and Set aside with the words.
  onAsideWords?: (words: string) => void;
  onAsideCancel?: () => void;
  onAsideSend?: () => void;
}

// olderNote is what the bar says while an older version is drawn, which cannot be accepted.
const olderNote = "This is not the newest version. Read the newest to accept it.";

// asideTouchNote is what the phone's bar says under the set-aside sheet.
const asideTouchNote = "Set aside: nothing is built from it, and it keeps its versions.";

// Note draws a note in the bar: plain, ok with a check, or an error with a warn icon.
function Note({ text, tone = "" }: { text: string; tone?: "" | "ok" | "error" }): JSX.Element {
  return (
    <p class={tone === "" ? "inote" : `inote ${tone}`} role={tone === "error" ? "alert" : undefined}>
      {tone === "ok" && <Icon name="check" />}
      {tone === "error" && <Icon name="warn" />}
      <span>{text}</span>
    </p>
  );
}

// ContractFoot draws the bar: its note on the left, then its controls at its end in the order Talk, Set aside…, Accept.
// Accept reads "Accept vN" while it can be pressed, and "Accept" while it cannot. An error replaces the note with itself.
export function ContractFoot(props: ContractFootProps): JSX.Element {
  const { state, error, aside, narrow = false, onTalk, onSetAside, onAccept, onReadNewer, onOpenEpic, onReopen } = props;
  if (aside !== undefined && !narrow) {
    return <AsideBar {...props} aside={aside} />;
  }
  const talk = onTalk !== undefined && (
    <button type="button" class="btn" onClick={() => onTalk()}>
      <Icon name="chat" />
      Talk about it
    </button>
  );
  const setAside = onSetAside !== undefined && (
    <button type="button" class="btn quiet" onClick={() => onSetAside()}>
      Set aside…
    </button>
  );
  const acceptLabel = (version: bigint) =>
    props.plan === undefined ? `Accept v${version}` : `Accept v${version} and start Plan ${props.plan}`;
  const accept = (version: bigint | undefined) =>
    onAccept !== undefined && (
      <button
        type="button"
        class="btn primary"
        disabled={version === undefined || props.waitingForPlan}
        onClick={() => {
          if (version !== undefined && !props.waitingForPlan) {
            onAccept();
          }
        }}
      >
        {version === undefined || props.waitingForPlan ? "Accept" : acceptLabel(version)}
      </button>
    );
  // The bar's error shows in the sheet instead while the phone's set-aside sheet is open over it.
  const barError = aside === undefined ? error : undefined;
  // Waiting for a Plan supersedes the ready note only. The ended-conversation note still
  // explains why the owner cannot edit the agreement here.
  const waiting = props.waitingForPlan && state.kind === "ready";
  const bar = (note: JSX.Element | null, end: JSX.Element) => (
    <div class="cmdbar acceptbar">
      {barError ? <Note text={barError} tone="error" /> : waiting ? <Note text="Waiting for a Plan before acceptance." /> : note}
      <span class="end">{end}</span>
    </div>
  );
  const sheet =
    aside !== undefined && narrow ? <AsideSheet {...props} aside={aside} /> : null;

  switch (state.kind) {
    case "drafting":
      return bar(
        <Note text="Still being drafted. It can be accepted once it is proposed." />,
        <>
          {talk}
          {accept(undefined)}
        </>,
      );
    case "revising":
      return bar(
        <Note text={`The Director is revising v${state.version}. Accept opens again when v${state.version + 1n} is proposed.`} />,
        <>
          {talk}
          {setAside}
          {accept(undefined)}
        </>,
      );
    case "closed":
      return (
        <>
          {bar(
            aside !== undefined ? (
              <Note text={asideTouchNote} />
            ) : (
              <Note text={state.left.length === 0 ? olderNote : leftSentence(state.left)} />
            ),
            <>
              {talk}
              {setAside}
              {accept(undefined)}
            </>,
          )}
          {sheet}
        </>
      );
    case "ready":
      return (
        <>
          {bar(
            aside !== undefined ? (
              <Note text={asideTouchNote} />
            ) : (
              <Note text="Nothing is left to settle. Accept here, or say so in the conversation." tone="ok" />
            ),
            <>
              {talk}
              {setAside}
              {accept(state.version)}
            </>,
          )}
          {sheet}
        </>
      );
    case "ended":
      return (
        <>
          {bar(
            <Note text="Its conversation has ended: you can accept it or set it aside, but nothing can change it until a conversation takes the design up." />,
            <>
              {setAside}
              {accept(state.ready ? state.version : undefined)}
            </>,
          )}
          {sheet}
        </>
      );
    case "sending":
      return bar(
        <p class="inote">
          <span>accepting…</span>
        </p>,
        <>
          {talk}
          {onAccept !== undefined && (
            <button type="button" class="btn primary" disabled>
              {acceptLabel(state.version)}
            </button>
          )}
        </>,
      );
    case "newer":
      return bar(
        <Note
          text={`v${state.newest} arrived while you were reading v${state.read}. Nothing was accepted. Read what changed, then accept.`}
          tone="error"
        />,
        <>
          {talk}
          {onReadNewer !== undefined && (
            <button type="button" class="btn primary" onClick={() => onReadNewer()}>
              {`Read v${state.newest}`}
            </button>
          )}
        </>,
      );
    case "accepted": {
      const via = state.by?.via ?? "";
      return (
        <>
          {bar(
            <>
              <p class="inote ok">
                <Icon name="check" />
                <span>{`${props.plan ? "Agreement" : "Accepted, and frozen at"} v${state.version}${via === "" ? "" : `, in ${via}`}.`}</span>
              </p>
              {state.by !== undefined && (
                <span class="bar-by">
                  <ByMark mark={{ ...state.by, where: "" }} />
                </span>
              )}
            </>,
            <>
              {state.epic && onOpenEpic !== undefined && (
                <button type="button" class="btn" onClick={() => onOpenEpic()}>
                  <Icon name="pools" />
                  Open its Change
                </button>
              )}
              {!state.epic && setAside}
            </>,
          )}
          {sheet}
        </>
      );
    }
    case "aside": {
      // The bar names where it was set aside only when it was the conversation: in the app is what the bar is.
      const via = state.by?.via === "the conversation" ? state.by.via : "";
      return bar(
        <>
          <Note text={`Set aside ${state.at}${via === "" ? "" : `, in ${via}`}. Nothing was built.`} />
          {state.by !== undefined && (
            <span class="bar-by">
              <ByMark mark={{ ...state.by, at: "", where: "" }} />
            </span>
          )}
        </>,
        <>
          {onReopen !== undefined && (
            <button type="button" class="btn" onClick={() => onReopen()}>
              <Icon name="retry" />
              Reopen
            </button>
          )}
        </>,
      );
    }
  }
}

// AsideFields draws the set-aside form's body: what setting the contract aside does, then "Why, in your words" over the
// box its words are typed in.
function AsideFields({ aside, onAsideWords }: { aside: AsideForm; onAsideWords?: (words: string) => void }): JSX.Element {
  return (
    <>
      <span class="sentence">{aside.sentence}</span>
      <label class="form-row">
        <span class="t-label">Why, in your words</span>
        <textarea
          class="field area"
          aria-label="Why, in your words"
          value={aside.words}
          disabled={aside.sending}
          onInput={(event) => onAsideWords?.(event.currentTarget.value)}
        />
      </label>
    </>
  );
}

// AsideButtons draws the form's two buttons: Keep it proposed, quiet, and Set aside in the danger role, which waits for
// words.
function AsideButtons(props: { aside: AsideForm; onAsideCancel?: () => void; onAsideSend?: () => void }): JSX.Element {
  const { aside, onAsideCancel, onAsideSend } = props;
  return (
    <>
      <button type="button" class="btn quiet" disabled={aside.sending} onClick={() => onAsideCancel?.()}>
        Keep it proposed
      </button>
      <button
        type="button"
        class="btn danger"
        disabled={aside.sending || aside.words.trim() === ""}
        onClick={() => onAsideSend?.()}
      >
        Set aside
      </button>
    </>
  );
}

// AsideBar draws the set-aside form in the bar, at the desk: "Set ‹name› aside?", what follows, the box, and the buttons
// at the bar's end. A refusal shows under the box.
function AsideBar(props: ContractFootProps & { aside: AsideForm }): JSX.Element {
  const { aside, error } = props;
  return (
    <div class="cmdbar acceptbar asking">
      <div class="askq">
        <b>{`Set ${aside.name} aside?`}</b>
        <AsideFields aside={aside} onAsideWords={props.onAsideWords} />
        {error !== undefined && error !== "" && <Note text={error} tone="error" />}
      </div>
      <span class="end">
        <AsideButtons aside={aside} onAsideCancel={props.onAsideCancel} onAsideSend={props.onAsideSend} />
      </span>
    </div>
  );
}

// AsideSheet draws the set-aside form as a sheet on the phone, with the same words and buttons. Closing the sheet keeps
// the contract proposed.
function AsideSheet(props: ContractFootProps & { aside: AsideForm }): JSX.Element {
  const { aside, error } = props;
  return (
    <Sheet title={`Set ${aside.name} aside?`} onClose={() => props.onAsideCancel?.()}>
      <div class="sheet-body askq">
        <AsideFields aside={aside} onAsideWords={props.onAsideWords} />
        {error !== undefined && error !== "" && <Note text={error} tone="error" />}
      </div>
      <div class="foot">
        <AsideButtons aside={aside} onAsideCancel={props.onAsideCancel} onAsideSend={props.onAsideSend} />
      </div>
    </Sheet>
  );
}
