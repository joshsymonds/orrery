import { createPortal } from "preact/compat";
import { useLayoutEffect, useRef, useState } from "preact/hooks";
import type { HeadlessSession } from "./gen/vada/v1/vada_pb";
import { Icon } from "./glyphs";

interface GoalProps {
  session: HeadlessSession;
  send: (action: string) => Promise<unknown>;
}

export function Goal({ session, send }: GoalProps) {
  const [open, setOpen] = useState(false);
  const [pending, setPending] = useState(false);
  const [issue, setIssue] = useState("");
  const dialog = useRef<HTMLDialogElement>(null);
  const { goalSummary, goalHistory, goalActions } = session;
  const line = goalSummary.indexOf("\n");
  const title = line < 0 ? "Goal" : goalSummary.slice(0, line);
  const details = goalSummary.slice(line + 1);

  useLayoutEffect(() => {
    if (open) dialog.current?.showModal();
  }, [open]);

  async function choose(action: string) {
    setIssue("");
    setPending(true);
    try {
      await send(action);
      dialog.current?.close();
    } catch (error) {
      setIssue(String(error));
    } finally {
      setPending(false);
    }
  }

  return <>
    <button type="button" class="btn icon-only goal" title={title} aria-label={title}
      aria-haspopup="dialog" aria-expanded={open} onClick={() => setOpen(true)}>
      <Icon name="target" />
    </button>
    {open && createPortal(
      <dialog class="goal-details" aria-label={title} ref={dialog} onClose={() => setOpen(false)}
        onKeyDown={event => event.stopPropagation()}>
        <div class="goal-heading">
          <Icon name="target" /><b>{title}</b>
          <button type="button" class="btn quiet icon-only" aria-label="Close goal" onClick={() => dialog.current?.close()}>
            <Icon name="close" />
          </button>
        </div>
        <div class="goal-body">
          <p>{details}</p>
          {goalHistory.length > 0 && <details>
            <summary>Recent history</summary>
            {goalHistory.map((entry, index) => <div key={index}>{entry}</div>)}
          </details>}
        </div>
        {issue && <span role="alert">{issue}</span>}
        {goalActions.length > 0 && <div class="goal-actions">
          {goalActions.map(action => <button type="button" key={action} class="btn" disabled={pending}
            onClick={() => void choose(action)}>{action === "cancel" ? "Cancel goal" : action[0].toUpperCase() + action.slice(1)}</button>)}
        </div>}
      </dialog>, document.body)}
  </>;
}
