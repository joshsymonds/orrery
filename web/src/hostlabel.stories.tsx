// The stories of HostLabel: a host inline on its own row, as a card's heading, and beside the words of a host the page judges
// offline, which says when it was last heard.

import { create } from "@bufbuild/protobuf";

import type { Stories } from "./catalog/story";
import { HostEntrySchema } from "./gen/orrery/v1/orrery_pb";
import * as hostlabel from "./hostlabel";

// now is the page's clock in unix seconds, and brine a host last heard three minutes before it, so it is offline.
const now = 1_790_000_000;
const brine = create(HostEntrySchema, { name: "brine", reachable: true, heard: BigInt(now - 180) });

export const HostLabel: Stories = {
  inline: () => <hostlabel.HostLabel name="halyard" />,
  heading: () => <hostlabel.HostLabel name="halyard" heading />,
  down: () => <hostlabel.HostLabel name="brine" entry={brine} now={now} />,
};
