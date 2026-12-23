// The stories of Notice: a stack row asking you, a failure, and a row of the centre. Each head is written out here as
// noticeHead writes it for that notice.

import type { Stories } from "./catalog/story";
import { Notice as Row } from "./notices";

const noop = () => {};

export const Notice: Stories = {
  "asks-you": () => (
    <Row
      head={{ lead: { kind: "glyph", state: "waiting" }, dir: "tidepool", what: "waiting on you", tone: "attention" }}
      when="2m"
      body="Which fix should I make?"
      act="Open the conversation"
      onAct={noop}
      onRead={noop}
    />
  ),
  failed: () => (
    <Row
      head={{ lead: { kind: "glyph", state: "failed" }, dir: "halyard", what: "failed", tone: "bad" }}
      when="3h"
      body="the release build exited 1"
      act="Open"
      onAct={noop}
      onRead={noop}
    />
  ),
  "in-the-centre": () => (
    <Row
      head={{ lead: { kind: "glyph", state: "waiting" }, dir: "tidepool", what: "waiting on you", tone: "attention" }}
      when="14:31"
      body="Which fix should I make?"
      flat
      unread
      onClick={noop}
    />
  ),
};
