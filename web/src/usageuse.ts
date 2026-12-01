// Use: making an account the default account. It writes through the Accounts client, with one Accounts.SetDefault naming the
// account, and reports how the call ended. It draws nothing; the popover shows what it returns.

import type { createClients } from "./client";
import { runWrite, type WriteOutcome } from "./accountswrite";
import type { AccountsSetDefaultResponse } from "./gen/orrery/v1/accounts_pb";

// AccountsClient is the Accounts client Use writes through, as createClients makes it.
export type AccountsClient = ReturnType<typeof createClients>["accounts"];

// setDefault makes account the default account with one Accounts.SetDefault, and reports how the call ended: done with its
// answer, refused with the reason it gave, or unknown when no answer came.
export function setDefault(
  accounts: AccountsClient,
  account: string,
): Promise<WriteOutcome<AccountsSetDefaultResponse>> {
  return runWrite(() => accounts.setDefault({ account }));
}
