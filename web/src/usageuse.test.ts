import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { Code, ConnectError, createRouterTransport } from "@connectrpc/connect";

import { createClients } from "./client";
import { Accounts, AccountsSetDefaultResponseSchema } from "./gen/orrery/v1/accounts_pb";
import { setDefault } from "./usageuse";

// fakeAccounts returns the Accounts client of a service that records the account of each Accounts.SetDefault it receives, in
// calls. It answers each call with fail when fail is given, and with an empty answer when it is not.
function fakeAccounts(fail?: ConnectError): { accounts: ReturnType<typeof createClients>["accounts"]; calls: string[] } {
  const calls: string[] = [];
  const transport = createRouterTransport((router) => {
    router.service(Accounts, {
      setDefault(request) {
        calls.push(request.account);
        if (fail !== undefined) {
          throw fail;
        }
        return create(AccountsSetDefaultResponseSchema);
      },
    });
  });
  return { accounts: createClients(transport).accounts, calls };
}

test("UsageUse: setDefault sends one Accounts.SetDefault naming the account, and is done with its answer", async () => {
  const fake = fakeAccounts();
  const outcome = await setDefault(fake.accounts, "max-2");
  assert.deepEqual(fake.calls, ["max-2"]);
  assert.deepEqual(outcome, { kind: "done", answer: create(AccountsSetDefaultResponseSchema) });
});

test("UsageUse: setDefault naming the empty account sends it as the unset of the default", async () => {
  const fake = fakeAccounts();
  const outcome = await setDefault(fake.accounts, "");
  assert.deepEqual(fake.calls, [""]);
  assert.equal(outcome.kind, "done");
});

test("UsageUse: setDefault the server refuses gives its reason, as a refusal", async () => {
  const fake = fakeAccounts(new ConnectError("account: unknown id", Code.NotFound));
  const outcome = await setDefault(fake.accounts, "max-9");
  assert.deepEqual(fake.calls, ["max-9"]);
  assert.deepEqual(outcome, { kind: "refused", code: Code.NotFound, reason: "account: unknown id" });
});

test("UsageUse: setDefault with no answer is unknown, since it is not known whether it landed", async () => {
  const fake = fakeAccounts(new ConnectError("serve: no answer", Code.Unavailable));
  const outcome = await setDefault(fake.accounts, "max-2");
  assert.deepEqual(fake.calls, ["max-2"]);
  assert.deepEqual(outcome, { kind: "unknown" });
});
