// The stories of ByMark: who made a change of a contract, the owner in the app, in the conversation with his words, and the
// Director for him under his words of delegation.

import * as bymark from "./bymark";
import type { Stories } from "./catalog/story";

export const ByMark: Stories = {
  "in-the-app": () => (
    <bymark.ByMark mark={{ who: "you", verb: "Accepted", at: "15:04", where: "", words: "", via: "the app" }} />
  ),
  "in-the-conversation": () => (
    <bymark.ByMark
      mark={{ who: "you", verb: "Accepted", at: "15:12", where: "in the conversation", words: "Accept office-alerts and pilot-push.", via: "the conversation" }}
    />
  ),
  "for-you": () => (
    <bymark.ByMark
      mark={{
        who: "director",
        verb: "Accepted",
        at: "15:08",
        where: "",
        words: "for you, under your words of 13:58: “Accept the contracts and start the epics.”",
        via: "",
      }}
    />
  ),
};
