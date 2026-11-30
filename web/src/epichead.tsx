// EpicHeadCommands are an epic's commands as its head carries them at the desk (round 8, epicCmds): Pause, Resume and Stop…
// as the epic's controls allow, and the control that steers it from another conversation. Stop asks first, in place: its
// question and its two answers replace the commands until one is pressed. The epic page's own title row draws them, after
// the epic's host, and so does a held card's head, where the page under it draws no title row of its own.

import type { ComponentChildren, JSX } from "preact";
import { useState } from "preact/hooks";

import type { EpicsGetResponse } from "./gen/orrery/v1/epics_pb";
import { ownerParked } from "./recordwords";
import { controlsOf } from "./status";

// EpicHeadCommandsProps are the epic, the calls its commands make, and the steering control, drawn when given.
export interface EpicHeadCommandsProps {
  detail: EpicsGetResponse;
  commands: { pause: () => void; resume: () => void; stop: () => void };
  steer?: () => ComponentChildren;
}

// EpicHeadCommands draws Pause while the epic can pause and no owner's park holds it, Resume while it is paused, Stop… while
// it can stop, in the danger look, and the steering control. A press on Stop… asks "Stop ‹slug›?" in their place, with
// Stop ‹slug›, which stops it, and Keep it running, which asks no more.
export function EpicHeadCommands({ detail, commands, steer }: EpicHeadCommandsProps): JSX.Element {
  const [stopOpen, setStopOpen] = useState(false);
  const controls = controlsOf(detail);
  const slug = detail.epic?.slug ?? "";
  // stopAsking is whether Stop's confirm is open: it is only while the epic can be stopped.
  const stopAsking = stopOpen && controls.stop;
  // pausing is whether Pause is offered: an owner's park holds the epic until its owner answers, so nothing runs.
  const pausing = controls.pause && !ownerParked(detail);
  if (stopAsking) {
    return (
      <>
        <span class="sure">{`Stop ${slug}?`}</span>
        <button
          type="button"
          class="act primary"
          onClick={() => {
            setStopOpen(false);
            commands.stop();
          }}
        >
          {`Stop ${slug}`}
        </button>
        <button type="button" class="act" onClick={() => setStopOpen(false)}>
          Keep it running
        </button>
      </>
    );
  }
  return (
    <>
      {pausing && (
        <button type="button" class="act" onClick={() => commands.pause()}>
          Pause
        </button>
      )}
      {controls.resume && (
        <button type="button" class="act" onClick={() => commands.resume()}>
          Resume
        </button>
      )}
      {controls.stop && (
        <button type="button" class="act danger" onClick={() => setStopOpen(true)}>
          Stop…
        </button>
      )}
      {steer?.()}
    </>
  );
}
