// The stories of ContractFoot: the foot of a contract's page in each state round 8 draws it (contract.js acceptBar).

import type { Stories } from "./catalog/story";
import type { ByMark } from "./contracts";
import { ContractFoot as Foot } from "./contractfoot";

const ignore = () => {};

// left is what office-alerts v1 leaves: Q3, its added row, and the steps that cannot be undone.
const left = ["1 decision (Q3)", "1 added row (A1)", "read “can’t be undone”"];

// you is the owner's acceptance in the conversation, with his words; director is the Director's, for him.
const you: ByMark = { who: "you", verb: "Accepted", at: "15:12", where: "in the conversation", words: "Accept office-alerts and pilot-push.", via: "the conversation" };
const director: ByMark = {
  who: "director",
  verb: "Accepted",
  at: "15:08",
  where: "",
  words: "for you, under your words of 13:58: “Accept the contracts and start the epics.”",
  via: "",
};
const aside: ByMark = { who: "you", verb: "Set aside", at: "15:10", where: "", words: "Not now. The office can ask us.", via: "the app" };

// asideForm is the set-aside form of alert-history with his words typed.
const asideForm = {
  name: "alert-history",
  sentence:
    "Nothing is built from it. It keeps its versions and your words, and Reopen proposes it again. The other three contracts do not start after it.",
  words: "Not now. The office can ask us.",
  sending: false,
};

// calls are the presses every story's foot offers.
const calls = { onTalk: ignore, onSetAside: ignore, onAccept: ignore, onReadNewer: ignore, onOpenEpic: ignore, onReopen: ignore };

export const ContractFoot: Stories = {
  drafting: () => <Foot state={{ kind: "drafting" }} {...calls} />,
  revising: () => <Foot state={{ kind: "revising", version: 1n }} {...calls} />,
  closed: () => <Foot state={{ kind: "closed", left }} {...calls} />,
  ready: () => <Foot state={{ kind: "ready", version: 1n }} {...calls} />,
  ended: () => <Foot state={{ kind: "ended", version: 1n, ready: true }} {...calls} />,
  sending: () => <Foot state={{ kind: "sending", version: 1n }} {...calls} />,
  refused: () => (
    <Foot state={{ kind: "ready", version: 1n }} error="Not accepted: the server did not answer. Nothing changed." {...calls} />
  ),
  newer: () => <Foot state={{ kind: "newer", read: 1n, newest: 2n }} {...calls} />,
  accepted: () => <Foot state={{ kind: "accepted", version: 2n, by: you, epic: true }} {...calls} />,
  "accepted-for-you": () => <Foot state={{ kind: "accepted", version: 1n, by: director, epic: true }} {...calls} />,
  aside: () => <Foot state={{ kind: "aside", at: "15:10", by: aside }} {...calls} />,
  "aside-form": () => <Foot state={{ kind: "closed", left: ["1 added row (A1)"] }} aside={asideForm} {...calls} />,
  "aside-sheet": () => <Foot state={{ kind: "closed", left: ["1 added row (A1)"] }} aside={asideForm} narrow {...calls} />,
};
