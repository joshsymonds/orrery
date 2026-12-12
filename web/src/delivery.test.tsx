import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";

import { create } from "@bufbuild/protobuf";
import { Code, ConnectError, createRouterTransport } from "@connectrpc/connect";
import { render } from "preact";
import { act } from "preact/test-utils";

import { createClients } from "./client";
import { ContractRecord } from "./contractrecord";
import { ChangeAgreement, DesignDelivery } from "./delivery";
import { tideAccepted, tideReady } from "./fixtures/contractrecords";
import { ContractLeftSchema, Contracts } from "./gen/orrery/v1/contracts_pb";
import { Delivery, type DeliveryDecideRequest, type DeliveryGetRequest, DeliveryPlanSchema, DeliveryRecordSchema } from "./gen/orrery/v1/delivery_pb";
import { installTestDom, removeTestDom } from "./testdom";
import { turn } from "./testwait";

const contract = "tidepool/tide-alerts";
const change = "web/notify";
const design = "tidepool/alerts";

async function page(t: TestContext, state: string, from: "design" | "change" | "contract" = "contract") {
  const window = installTestDom();
  const root = document.createElement("div");
  // Checkbox activation dispatches its input and change events on a connected form.
  document.body.append(root);
  t.after(async () => {
    await act(() => render(null, root));
    root.remove();
    await removeTestDom(window);
  });
  const decisions: DeliveryDecideRequest[] = [];
  const gets: DeliveryGetRequest[] = [];
  const opened: string[] = [];
  const hasOpen = state === "open" || state === "blocked";
  const asking = ["awaiting_owner", "plan_only", "threat"].includes(state);
  const proposed = hasOpen || ["accepted", "proposed", "lost_read"].includes(state);
  const record = create(DeliveryRecordSchema, {
    contract, design, state: proposed ? "proposed" : asking ? "awaiting_owner" : state, version: 2n, title: "Alerts",
    ownerVersion: proposed ? 0n : 1n,
    acceptedPlan: proposed ? 0n : 1n,
    openItems: hasOpen ? [
      { kind: "question", ref: "Q3", text: "Which timezone?" },
      { kind: "item", ref: "S1", text: "The office may miss a message." },
      { kind: "discovery", ref: "discovery", text: "No counted discovery." },
    ] : [],
    plan: state === "missing" ? undefined : {
      version: 2n, revision: 3n, reason: "Share the schema first",
      changes: [
        { id: "core/schema", title: "Shared schema", owns: ["R1"], phase: "released" },
        { id: change, title: "Send alerts", contributes: ["R1"], owns: ["R2"], phase: proposed ? "" : "released",
          workflow: "office-dispatch", authorizedVersion: proposed ? 2n : 1n, authorizedPlan: proposed ? 3n : 1n,
          after: [{ change: "core/schema", reason: "Needs the message type" }] },
      ],
    },
    requirements: [
      { id: "R1", claim: "One schema", verdict: { verdict: "holds", reason: "Both sides agree", runs: ["run-1"] },
        evidence: [{ run: "run-1", change, revision: "abc123", task: "T2", version: 2n, plan: 3n, reason: "Parsed successfully", applicable: true },
          { run: "run-0", change, revision: "old", inapplicableReason: "Replaced revision" }] },
      { id: "R2", claim: "Alert the office", verdict: { verdict: "undetermined", reason: "Missing receipt" } },
    ],
    decisions: [{ action: "begin", actor: "owner", plan: 1n, version: 1n, reason: "Build it" },
      { action: "revise", actor: "orchestrator", session: "orchestrator-42", plan: 2n, version: 2n, changedRows: ["R1"], reason: "Align timing with the dispatch clock" },
      { action: "plan", actor: "director", plan: 3n, version: 2n, reason: "Separate schema rollout" },
      ...(state === "judged" ? [
        { action: "judge", actor: "judge", plan: 3n, version: 2n, snapshot: "first-proof", reason: "Missed receipt" },
        { action: "judge", actor: "judge", plan: 3n, version: 2n, snapshot: "next-proof", reason: "Receipt checked" },
      ] : []),
      ...(state === "plan_only" ? [
        { action: "ask", actor: "director", plan: 2n, version: 2n, reason: "Split the rollout?" },
        { action: "accept", actor: "owner", plan: 3n, version: 2n, reason: "Only the rollout" },
      ] : []),
      { action: "ask", actor: "director", session: "director-16", plan: 3n, version: 2n, reason: "Delay notifications?" }],
    pendingSeq: asking ? 9n : 0n,
    body: '{"intent":"Send at noon","requirements":[{"id":"R1","text":"Alert all offices"}]}',
    pendingBody: state === "plan_only" || state === "threat" ? "" : '{"intent":"Send tomorrow","requirements":[{"id":"R1","text":"Alert all offices"}]}',
    ownerBody: '{"intent":"Send today","requirements":[{"id":"R1","text":"Alert one office"}]}',
    pendingPlan: state === "threat" ? undefined : { revision: 4n, version: state === "plan_only" ? 2n : 3n, changes: [{
      id: "web/later", title: "Queue messages", workflow: "delay-dispatch", authorizedVersion: 3n, authorizedPlan: 4n,
    }] },
  });
  const clients = createClients(createRouterTransport(({ service }) => {
    service(Contracts, {
      get: () => {
        if (state === "lost_read" && decisions.length) throw new ConnectError("No connection", Code.Unavailable);
        if (hasOpen) {
          const left = [create(ContractLeftSchema, { kind: "question", ref: "Q3" })];
          if (state === "blocked") left.push(create(ContractLeftSchema, { kind: "not_shown", ref: "S1" }));
          return { ...tideReady, left };
        }
        return ["proposed", "missing", "lost_read"].includes(state) ? tideReady : tideAccepted;
      },
    });
    service(Delivery, {
      get: (request) => {
        gets.push(request);
        if (request.snapshot) {
          return { record: create(DeliveryRecordSchema, {
            contract, version: request.version, plan: record.plan, snapshot: request.snapshot,
            state: "needs_work", judgment: `Filed at ${request.snapshot}`,
            requirements: [{ id: "R1", verdict: { verdict: "fails", runs: [`citation-${request.snapshot}`] } }],
          }) };
        }
        if (request.plan === 1n) {
          const plan = create(DeliveryPlanSchema, { revision: 1n, changes: [{
            id: "retired", title: "Old sender", workflow: "legacy-dispatch", phase: "released", authorizedVersion: 1n, authorizedPlan: 1n,
          }] });
          return { record: { ...record, plan } };
        }
        return { record };
      },
      decide: (request) => {
        decisions.push(request);
        if (state === "awaiting_owner") throw new ConnectError("Question replaced", Code.Aborted);
        return { record: { ...record, state: "active" } };
      },
    });
  }), { storage: null });
  const open = (id: string) => { opened.push(id); };
  await act(() => render(from === "design" ? (
    <DesignDelivery contract={contract} client={clients.delivery} onContract={open} onChange={open} />
  ) : from === "change" ? (
    <ChangeAgreement change={change} client={clients.delivery} onContract={open} onDesign={open} />
  ) : (
    <ContractRecord id={contract} clients={clients} writer={() => ""} live hasEpic={false} onOpenEpic={open} onOpenDesign={open} />
  ), root));
  await act(turn);
  const click = async (label: string) => {
    const button = Array.from(root.querySelectorAll("button")).find((candidate) => candidate.textContent?.includes(label));
    assert.ok(button !== undefined, `missing ${label}`);
    assert.ok(!button.disabled);
    await act(() => button.click());
    await act(turn);
  };
  return { root, decisions, gets, opened, click };
}

test("Delivery: accept the displayed agreement and graph together, with both versions", async (t) => {
  const { root, click, decisions } = await page(t, "proposed");
  for (const text of ["Shared schema", "Needs the message type", "Send alerts", "Share the schema first", "Owns R2", "Contributes to R1"]) {
    assert.ok(root.textContent?.includes(text), text);
  }
  assert.match(root.textContent ?? "", /Workflow · office-dispatch/);
  assert.doesNotMatch(root.textContent ?? "", /Authorized by/);
  assert.match(root.textContent ?? "", /Acceptance covers the full agreement v2/);
  assert.match(root.textContent ?? "", /starts every Change in Plan 3/);
  await click("Accept v2 and start Plan 3");
  assert.deepEqual(decisions.map((d) => [d.action, d.contract, d.version, d.plan, d.pendingSeq]), [["begin", contract, 2n, 3n, 0n]]);
});

test("Delivery: an already accepted agreement starts its first Plan without accepting it again", async (t) => {
  const { click, decisions } = await page(t, "accepted");
  await click("Start Plan 3");
  assert.deepEqual(decisions.map((d) => [d.action, d.version, d.plan]), [["begin", 2n, 3n]]);
});

test("Delivery: the agreement alone cannot start work", async (t) => {
  const { root, decisions } = await page(t, "missing");
  assert.ok(root.querySelector<HTMLButtonElement>(".acceptbar button.primary")?.disabled);
  assert.match(root.textContent ?? "", /Waiting for a Plan/);
  assert.deepEqual(decisions, []);
});

test("Delivery: count combined verdicts, retain proof provenance and inspect older graphs", async (t) => {
  const { root, click, opened, gets } = await page(t, "needs_work");
  for (const text of ["1 of 2 requirements proven", "Missing receipt", "run-1", "abc123", "Parsed successfully", "Both sides agree", "Replaced revision"]) {
    assert.ok(root.textContent?.includes(text), text);
  }
  const effective = root.querySelector('[aria-label="Delivery Plan"]');
  assert.ok(effective);
  assert.match(effective.textContent ?? "", /Workflow · office-dispatch/);
  assert.match(effective.textContent ?? "", /Authorized by v1 · Plan 1/);
  assert.doesNotMatch(effective.textContent ?? "", /Authorized by v2 · Plan 3/);
  await click("Send alerts");
  await click("Original design");
  assert.deepEqual(opened, [change, design]);
  const history = Array.from(root.querySelectorAll("summary")).find((row) => row.textContent?.includes("Plan history"));
  assert.ok(history !== undefined);
  await act(() => history.click());
  assert.match(history.parentElement?.textContent ?? "", /Session · orchestrator-42/);
  assert.match(history.parentElement?.textContent ?? "", /Session · director-16/);
  await click("Plan 1");
  assert.equal(gets.at(-1)?.plan, 1n);
  const previous = root.querySelector('[aria-label="Historical Plan"]');
  assert.ok(previous);
  assert.match(previous.textContent ?? "", /Old sender/);
  assert.match(previous.textContent ?? "", /Workflow · legacy-dispatch/);
  assert.match(previous.textContent ?? "", /Authorized by v1 · Plan 1/);
});

for (const action of ["accept", "reject"]) {
  test(`Delivery: ${action} names the exact question and surfaces stale decisions`, async (t) => {
    const { root, click, decisions } = await page(t, "awaiting_owner");
    for (const text of ["Delay notifications?", "Send tomorrow", "Send today", "Queue messages"]) {
      assert.ok(root.textContent?.includes(text), text);
    }
    await click(action === "accept" ? "Accept revision" : "Reject revision");
    assert.deepEqual(decisions.map((d) => [d.action, d.pendingSeq, d.plan, d.version]), [[action, 9n, 3n, 2n]]);
    assert.match(root.textContent ?? "", /Question replaced/);
  });
}

test("Delivery: resolve a Change by ID and open its real agreement or original design", async (t) => {
  const { click, opened, gets } = await page(t, "active", "change");
  assert.deepEqual(gets.map((g) => [g.change, g.contract]), [[change, ""]]);
  await click("Agreement");
  await click("Original design");
  assert.deepEqual(opened, [contract, design]);
});

test("Delivery: the original design names a pending decision and opens its agreement or a Change", async (t) => {
  const { root, click, opened } = await page(t, "awaiting_owner", "design");
  assert.match(root.textContent ?? "", /Delay notifications\?/);
  await click("Agreement");
  await click("Send alerts");
  assert.deepEqual(opened, [contract, change]);
});

test("Delivery: a failed refresh after a successful decision never claims the write failed", async (t) => {
  const { click, decisions, root } = await page(t, "lost_read");
  await click("Accept v2 and start Plan 3");
  assert.equal(decisions.length, 1);
  assert.match(root.textContent ?? "", /Decision recorded.*No connection/);
  assert.doesNotMatch(root.textContent ?? "", /Nothing changed/);
});

test("Delivery: before deciding, see each intervening decision and cumulative drift from the owner's agreement", async (t) => {
  const { root } = await page(t, "awaiting_owner");
  const review = root.querySelector('[aria-label="Your decision"]');
  assert.ok(review);
  const comparison = review.querySelector('[aria-label="Changes since your acceptance"]');
  assert.ok(comparison && !comparison.closest("details"));
  for (const text of [
    "orchestrator · revise · v2 · Plan 2", "Changed R1", "Align timing with the dispatch clock", "director · plan · v2 · Plan 3",
    "Separate schema rollout", "Owner baseline · Send today", "Current · Send at noon", "Proposed · Send tomorrow",
    "requirements R1 · text", "Owner baseline · Alert one office", "Proposed · Alert all offices",
  ]) assert.ok(comparison.textContent?.includes(text), text);
  assert.match(comparison.textContent ?? "", /Session · orchestrator-42/);
  assert.match(comparison.textContent ?? "", /Session · director-16/);
  assert.match(review.textContent ?? "", /Workflow · delay-dispatch/);
  assert.doesNotMatch(review.textContent ?? "", /Authorized by/);
  const accept = review.querySelector("button.primary");
  assert.ok(accept && (comparison.compareDocumentPosition(accept) & Node.DOCUMENT_POSITION_FOLLOWING) !== 0);
  assert.match(review.textContent ?? "", /Accept revision adopts the full proposed agreement and Plan 4/);
  assert.match(review.textContent ?? "", /Reject revision leaves v2 and Plan 3 in effect/);
});

for (const state of ["open", "blocked"]) {
  test(`Delivery: explicitly accepting stage exceptions on Begin respects other blockers (${state})`, async (t) => {
    const { root, click, decisions } = await page(t, state);
    const choices = [...root.querySelectorAll<HTMLInputElement>(".delivery input[type=checkbox]")];
    const accept = () => root.querySelector<HTMLButtonElement>(".acceptbar button.primary");
    assert.deepEqual(choices.map((item) => item.value), ["Q3", "S1", "discovery"]);
    assert.ok(choices.every((item) => !item.checked));
    assert.match(root.textContent ?? "", /Which timezone/);
    for (const item of choices) {
      assert.ok(accept()?.disabled);
      await act(() => item.click());
      assert.ok(item.checked, `${item.value} is selected`);
    }
    assert.ok(accept()?.disabled, "explicit consent needs the owner's reason");
    const why = root.querySelector<HTMLTextAreaElement>(".delivery textarea");
    assert.ok(why);
    why.value = "I will confirm timing with the office.";
    await act(() => { why.dispatchEvent(new Event("input", { bubbles: true })); });
    if (state === "blocked") {
      assert.ok(accept()?.disabled, "the unshown release step S1 remains a blocker despite finding S1");
      assert.deepEqual(decisions, []);
      return;
    }
    assert.equal(accept()?.disabled, false, "the reason and every explicit selection enable Begin");
    assert.ok(choices.every((item) => item.checked), "the form retained each exception when the reason changed");
    await click("Accept v2 and start Plan 3");
    assert.deepEqual(decisions.map((d) => [d.action, d.accepting, d.quote, d.reason]), [
      ["begin", ["Q3", "S1", "discovery"], why.value, why.value],
    ]);
  });
}

test("Delivery: a Plan-only question does not imply acceptance of intervening autonomous agreement edits", async (t) => {
  const { root, click, decisions } = await page(t, "plan_only");
  const review = root.querySelector('[aria-label="Your decision"]');
  assert.ok(review);
  assert.match(review.textContent ?? "", /Accept Plan 4 changes execution only/);
  assert.match(review.textContent ?? "", /Your agreement baseline remains v1/);
  assert.match(review.textContent ?? "", /orchestrator · revise · v2/);
  assert.match(review.textContent ?? "", /Owner baseline · Alert one office/);
  await click("Accept Plan 4");
  assert.deepEqual(decisions.map((d) => [d.action, d.pendingSeq]), [["accept", 9n]]);
});

test("Delivery: answering a threat without a proposed revision leaves both baselines intact", async (t) => {
  const { root, click, decisions } = await page(t, "threat");
  const review = root.querySelector('[aria-label="Your decision"]');
  assert.ok(review);
  assert.match(review.textContent ?? "", /Neither answer changes the agreement or Plan/);
  assert.doesNotMatch(review.textContent ?? "", /undefined|Accept revision/);
  await click("Reject risk");
  assert.deepEqual(decisions.map((d) => [d.action, d.pendingSeq]), [["reject", 9n]]);
});


test("Delivery: each judgment retrieves its own immutable proof even on the same Plan", async (t) => {
  const { root, gets, click } = await page(t, "judged");
  const history = Array.from(root.querySelectorAll("summary")).find((row) => row.textContent?.includes("Plan history"));
  assert.ok(history);
  await act(() => history.click());
  for (const snapshot of ["first-proof", "next-proof"]) {
    await click(`Judgment · ${snapshot}`);
    const read = gets.at(-1);
    assert.deepEqual([read?.contract, read?.version, read?.plan, read?.snapshot], [contract, 2n, 3n, snapshot]);
    const filed = root.querySelector('[aria-label="Filed judgment"]');
    assert.ok(filed?.textContent?.includes(`Filed at ${snapshot}`));
    assert.ok(filed?.textContent?.includes(`Judged on citation-${snapshot}`));
    assert.ok(!filed?.querySelector("button.primary"));
  }
  assert.doesNotMatch(root.textContent ?? "", /citation-first-proof/);
});
