// The stories of AccountsTable: the table over the fixture's invented accounts. The table's writes go to the fixture's clients,
// and its re-read answers the registry the story is given, so a story draws what it was given and changes nothing.

import { AccountsTable as AccountsTableView } from "./accountstable";
import type { Stories } from "./catalog/story";
import { accounts, registry } from "./fixtures/accounts";
import { createFixtureTransport } from "./fixtures/transport";
import type { RouteRegistry } from "./gen/orrery/v1/accounts_pb";

const clients = createFixtureTransport().clients;

// holdsAccounts is the change a story makes to the accounts the page holds: none, since a story draws what it is given.
const holdsAccounts = () => undefined;

// rereadsTo is the re-read a story's table is given: it answers the registry the story draws.
const rereadsTo = (draws: RouteRegistry) => () => Promise.resolve(draws);

export const AccountsTable: Stories = {
  default: () => (
    <AccountsTableView
      accounts={accounts}
      clients={clients}
      changeAccounts={holdsAccounts}
      reread={rereadsTo(registry)}
    />
  ),
};
