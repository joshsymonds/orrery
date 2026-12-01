// The stories of the collapsed inbox's usage tile: the default account drawn as two rings, 7d outside and 5h inside, one
// story for each level the rings take. The accounts, default and readings are invented, and every story draws against the
// one fixed clock below.

import { create } from "@bufbuild/protobuf";

import type { Stories } from "./catalog/story";
import { AccountSchema, type Account } from "./gen/orrery/v1/accounts_pb";
import { UsageReadingSchema } from "./gen/orrery/v1/usage_pb";
import type { UsageData } from "./usagedata";
import { type BandRow, bandRows, defaultRow } from "./usagemodel";
import { UsageRailTile as Tile } from "./usagerail";

const noop = () => undefined;

// now is the story clock, in unix seconds. Every observed time and reset below is set from it.
const now = 1_800_000_000;
const hour = 3600;
const day = 86400;

// account makes an invented account.
function account(id: string): Account {
  return create(AccountSchema, { id, name: id, provider: "claude" });
}

// reading makes one invented limit reading of an account's claim, observed a minute before now.
function reading(id: string, claim: string, utilization: number, status: string, reset: number) {
  return create(UsageReadingSchema, {
    account: id,
    claim,
    utilization,
    reset: BigInt(reset),
    status,
    observed: BigInt(now - 60),
    dropped: false,
  });
}

// defaultOf is the default account's row among the data's rows. The invented data of every story names one.
function defaultOf(data: UsageData): BandRow {
  const row = defaultRow(bandRows(data, now));
  if (row === null) {
    throw new Error("usagerail stories: the data names no default account");
  }
  return row;
}

// max1 is the default account: its 5h is at 24 percent and its 7d at 54, both in the ok level.
const max1 = defaultOf({
  accounts: [account("max-1"), account("max-2")],
  defaultAccount: "max-1",
  registry: undefined,
  readings: [
    reading("max-1", "5h", 0.24, "allowed", now + 2 * hour),
    reading("max-1", "7d", 0.54, "allowed", now + 3 * day),
  ],
  spend: null,
  answered: true,
  failed: false,
});

// max2 is the default account: its 5h is at 66 percent, warn, and its 7d at 83, crit.
const max2 = defaultOf({
  accounts: [account("max-2")],
  defaultAccount: "max-2",
  registry: undefined,
  readings: [
    reading("max-2", "5h", 0.66, "allowed", now + hour),
    reading("max-2", "7d", 0.83, "allowed", now + 2 * day),
  ],
  spend: null,
  answered: true,
  failed: false,
});

// max3 is the default account and rejected: both its drawn windows are crit, and its lift is the latest reset of its rejections.
const max3 = defaultOf({
  accounts: [account("max-3")],
  defaultAccount: "max-3",
  registry: undefined,
  readings: [
    reading("max-3", "5h", 1, "rejected", now + hour),
    reading("max-3", "7d", 0.96, "allowed", now + day),
  ],
  spend: null,
  answered: true,
  failed: false,
});

// bare is the default account, with no reading yet: its rings are their tracks alone.
const bare = defaultOf({
  accounts: [account("pro-1")],
  defaultAccount: "pro-1",
  registry: undefined,
  readings: [],
  spend: null,
  answered: true,
  failed: false,
});

export const UsageRailTile: Stories = {
  ok: () => <Tile row={max1} onOpen={noop} />,
  "warn-and-crit": () => <Tile row={max2} onOpen={noop} />,
  limited: () => <Tile row={max3} onOpen={noop} />,
  "no-reading": () => <Tile row={bare} onOpen={noop} />,
};
