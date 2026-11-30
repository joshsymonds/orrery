// The stories of the decision line and its parts: the line of a proposed and of an accepted contract, the versions table,
// what a contract starts after, a row's id chip, and a rating's chip.

import type { Stories } from "./catalog/story";
import * as line from "./contractline";
import { lengthStatOf } from "./contracts";
import { officeLength } from "./fixtures/contractdesign";

const ignore = () => {};

// versions are office-alerts' two versions, newest first: v2, which no pass read, and v1, read by closure.
const versions: line.VersionRow[] = [
  { version: 2n, at: "15:07", changedRows: ["R1"], words: "Q3 settled by you: the next two days only. R1 now says so.", pass: "", newest: true, drawn: true },
  { version: 1n, at: "15:03", changedRows: [], words: "First proposed, after the steelman’s closure.", pass: "closure", newest: false, drawn: false },
];

export const DecisionLine: Stories = {
  // proposed is office-alerts v1, with Q3 open, 31 lines long, written in the conversation and starting after change-feed.
  proposed: () => (
    <line.DecisionLine
      title="The harbour office hears within a minute when a published tide table changes."
      care="severe"
      careBy={["F2"]}
      open={1}
      length={lengthStatOf(officeLength())}
      record="v1 · proposed 15:03, after the steelman’s closure"
      writer={{ name: "tidepool · Why a pilot saw yesterday’s tide table", onOpen: ignore }}
      versions={{ count: 1, open: false, onToggle: ignore, table: null }}
      after={[{ id: "tidepool-4f1c2aa/change-feed", name: "change-feed", reason: "", met: false, broken: false }]}
    />
  ),
  // long is a contract past its strong warning, its meter at crit.
  long: () => (
    <line.DecisionLine
      title="The harbour office hears within a minute when a published tide table changes."
      care="severe"
      careBy={["F2"]}
      open={0}
      length={lengthStatOf(officeLength(84n))}
      record="v1 · proposed 15:03 · no steelman pass read v1"
    />
  ),
  // accepted is office-alerts accepted in the conversation with his words, its versions open and its epic building.
  accepted: () => (
    <line.DecisionLine
      title="The harbour office hears within a minute when a published tide table changes."
      care="severe"
      careBy={["F2"]}
      open={0}
      length={lengthStatOf(officeLength())}
      record="v2 · accepted 15:12"
      by={{ who: "you", verb: "Accepted", at: "15:12", where: "in the conversation", words: "Accept office-alerts and pilot-push.", via: "the conversation" }}
      writer={{ name: "tidepool · Why a pilot saw yesterday’s tide table", onOpen: ignore }}
      versions={{ count: 2, open: true, onToggle: ignore, table: <line.VersionsTable rows={versions} onPick={ignore} /> }}
      after={[{ id: "tidepool-4f1c2aa/change-feed", name: "change-feed", reason: "", met: true, broken: false }]}
      epic={{ words: "building · 1 of 4 proven", onOpen: ignore }}
    />
  ),
};

export const VersionsTable: Stories = {
  two: () => <line.VersionsTable rows={versions} onPick={ignore} />,
};

export const AfterChips: Stories = {
  first: () => <line.AfterChips chips={[]} />,
  // met-and-broken is alert-history waiting on office-alerts, released, and pilot-push, set aside.
  "met-and-broken": () => (
    <line.AfterChips
      chips={[
        { id: "tidepool-4f1c2aa/office-alerts", name: "office-alerts", reason: "", met: true, broken: false },
        { id: "tidepool-4f1c2aa/pilot-push", name: "pilot-push", reason: "", met: false, broken: true },
      ]}
    />
  ),
};

export const IdChip: Stories = {
  kinds: () => (
    <span>
      <line.IdChip id="F2" /> <line.IdChip id="A1" /> <line.IdChip id="R4" /> <line.IdChip id="P1" /> <line.IdChip id="D1" />
    </span>
  ),
};

export const RatingChip: Stories = {
  ratings: () => (
    <span>
      <line.RatingChip rating="limited" /> <line.RatingChip rating="serious" /> <line.RatingChip rating="severe" />
    </span>
  ),
};
