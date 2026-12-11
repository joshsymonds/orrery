import { type Client, ConnectError } from "@connectrpc/connect";
import { createContext, type JSX } from "preact";
import { useContext, useState } from "preact/hooks";

import type { BlueprintGoal, BlueprintGoal_Offer, BlueprintRecord, Sheet } from "../../gen/orrery/v1/blueprint_pb";
import { Blueprints, OfferChoice } from "../../gen/orrery/v1/blueprints_pb";

// OfferClient is the part of Blueprints a goal with nothing to show it calls: Offer, the owner's call on the goal.
export type OfferClient = Pick<Client<typeof Blueprints>, "offer">;

// OfferAnswer is what the owner's call gives the sheets to draw. record is the design's record as the call returned it; gained is
// the sheet that gained the offer's pin, or null when the goal was left out; and toast is what the shell says of the call.
export interface OfferAnswer {
  record: BlueprintRecord;
  gained: string | null;
  toast: string;
}

// OfferSink is where a goal's offers go: the design the goal belongs to, the client the call is made through, and what the design's
// sheets do with the answer.
export interface OfferSink {
  design: string;
  blueprints: OfferClient;
  answered: (answer: OfferAnswer) => void;
}

// offerContext hands a goal its sink. A goal is drawn as a sheet's drawing, which takes no callbacks, so the design's sheets provide
// it here. A goal drawn with no sink shows its offers as words, which press nothing.
export const offerContext = createContext<OfferSink | null>(null);

// offerCall makes the owner's call on a goal and gives what the sheets draw of its answer. Leaving the goal out gains no sheet,
// since no pin is added.
async function offerCall(sink: OfferSink, choice: OfferChoice, offer: BlueprintGoal_Offer | null): Promise<OfferAnswer> {
  const response = await sink.blueprints.offer({ design: sink.design, choice, offer: offer?.number ?? 0 });
  const record = response.record;
  if (record === undefined) {
    throw new Error(`Blueprints.Offer answered ${sink.design} with no record`);
  }
  if (offer === null) {
    return { record, gained: null, toast: "Goal dropped." };
  }
  const target = record.sheets.find((listed) => listed.id === offer.sheet);
  return { record, gained: offer.sheet, toast: `Added to “${target?.name ?? offer.sheet}”.` };
}

// BlockedGoalProps are the sheet whose goal has nothing to show it is done.
export interface BlockedGoalProps {
  sheet: Sheet;
}

// BlockedGoal draws a goal with nothing to show it is done (INTERACTIONS 14.6): a sheet with a dashed grey edge, NOTHING SHOWS THIS
// IS DONE, the goal in the owner's words, the conversation's question, each offer the conversation makes, and Leave this goal out.
// A press on an offer, or on Leave this goal out, calls Blueprints.Offer, and its answer goes to the design's sheets. A call that
// fails says why, and the goal stays as it was.
export function BlockedGoal({ sheet }: BlockedGoalProps): JSX.Element {
  const sink = useContext(offerContext);
  const [pending, setPending] = useState(false);
  const [refused, setRefused] = useState<string | null>(null);
  const goal: BlueprintGoal | undefined = sheet.goal;
  if (goal === undefined) {
    throw new Error(`BlockedGoal: sheet ${sheet.id} has no goal to show`);
  }
  const press = async (current: OfferSink, choice: OfferChoice, offer: BlueprintGoal_Offer | null): Promise<void> => {
    setPending(true);
    setRefused(null);
    try {
      const answer = await offerCall(current, choice, offer);
      setPending(false);
      current.answered(answer);
    } catch (error) {
      setPending(false);
      setRefused(ConnectError.from(error).rawMessage);
    }
  };
  return (
    <section class="bp-blocked" data-blocked data-sheet={sheet.id} style={`width:${sheet.width}px;height:${sheet.height}px`}>
      <div class="bp-blocked-words">
        <p class="bp-blocked-tag">NOTHING SHOWS THIS IS DONE</p>
        <p class="bp-blocked-goal">{goal.words}</p>
        <p class="bp-blocked-question">{goal.question}</p>
        {refused !== null && <p class="bp-blocked-refused">The answer could not be given: {refused}</p>}
      </div>
      <ul class="bp-blocked-offers">
        {goal.offers.map((offer) => (
          <li key={offer.number}>
            {sink === null ? (
              <span class="bp-blocked-words-only">{offer.words}</span>
            ) : (
              <button
                type="button"
                data-offer={offer.number}
                disabled={pending}
                onClick={() => press(sink, OfferChoice.ACCEPT, offer)}
              >
                {offer.words}
              </button>
            )}
            <em>{offer.where}</em>
          </li>
        ))}
        <li>
          {sink === null ? (
            <span class="bp-blocked-words-only">Leave this goal out</span>
          ) : (
            <button
              type="button"
              data-leave-out
              disabled={pending}
              onClick={() => press(sink, OfferChoice.LEAVE_GOAL_OUT, null)}
            >
              Leave this goal out
            </button>
          )}
          <em>the contract drops it</em>
        </li>
      </ul>
    </section>
  );
}

// blocked is the drawing of kind none, as kinds.ts gives it: the sheet's goal, drawn as BlockedGoal.
export function blocked(sheet: Sheet): JSX.Element {
  return <BlockedGoal sheet={sheet} />;
}
