import assert from "node:assert/strict";
import { test } from "node:test";

import { type JSX, render } from "preact";

import { EpicRow, epicRowWords } from "./epicrow";
import { blockOf } from "./epics";
import type { Contract } from "./gen/orrery/v1/contracts_pb";
import type { Epic, EpicsGetResponse } from "./gen/orrery/v1/epics_pb";
import { liveEpoch } from "./fixtures/clock";
import { contracts } from "./fixtures/contracts";
import { epics, gets } from "./fixtures/epics";
import { assertNone, installTestDom, removeTestDom } from "./testdom";
import type { ContractItem, EpicNode, Hung } from "./tree";

// now is the clock the row reads its times against, in unix seconds: the fixtures' live instant.
const now = Date.parse(liveEpoch) / 1000;

// listedEpic is the Epics.List row of the id in the fixtures, as a copy the test may change.
function listedEpic(id: string, change: (epic: Epic) => void = () => {}): Epic {
  const found = epics.epics.find((epic) => epic.id === id);
  if (found === undefined) {
    throw new Error(`the fixture epics hold no row for ${id}`);
  }
  const copy: Epic = { ...found, runningSteps: [...found.runningSteps] };
  change(copy);
  return copy;
}

// epicNode hangs the listed epic under a conversation as the tree does: its block read from its detail, and its
// contract when one is given. The detail is the fixture's Get answer unless the test passes its own.
function epicNode(
  listed: Epic,
  contract: Contract | null = null,
  detail: EpicsGetResponse | undefined = gets.get(listed.id),
): EpicNode {
  return { kind: "epic", key: `epic:${listed.id}`, block: blockOf(listed, detail), listed, contract };
}

// detailWithCentre is the fixture's Get answer of the id, with its centre set to centre as the server names it.
function detailWithCentre(id: string, centre: string): EpicsGetResponse {
  const found = gets.get(id);
  if (found === undefined) {
    throw new Error(`the fixture epics hold no detail for ${id}`);
  }
  return { ...found, centre };
}

// contractItem hangs the fixture's proposed contract under its conversation.
function contractItem(): ContractItem {
  const contract = contracts.contracts[0];
  return { kind: "contract", key: `contract:${contract.id}`, contract };
}

// withRow draws the row for the Hung in a fresh DOM, runs check on the container, and removes the DOM again.
async function withRow(
  hung: Hung,
  check: (container: HTMLElement) => void | Promise<void>,
  options: { current?: boolean; currentStep?: string; cardHost?: string; onSelect?: (key: string) => void } = {},
): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  const row: JSX.Element = (
    <EpicRow
      hung={hung}
      now={now}
      current={options.current ?? false}
      currentStep={options.currentStep}
      cardHost={options.cardHost}
      onSelect={options.onSelect ?? (() => {})}
    />
  );
  try {
    render(row, container);
    await check(container);
  } finally {
    render(null, container);
    await removeTestDom(window);
  }
}

function textOf(root: ParentNode, selector: string): string | null {
  return root.querySelector(selector)?.textContent ?? null;
}

// Each state's words, read from the fixtures' epics as the tree hangs them.

test("InboxTree EpicRow words read building for an epic that is building", () => {
  assert.equal(epicRowWords(epicNode(listedEpic("orrery/orrery-followups")), now).words, "building · 20 min");
});

test("InboxTree EpicRow words read planning for an epic with no tasks yet", () => {
  assert.equal(epicRowWords(epicNode(listedEpic("tidepool/buoy-feeds")), now).words, "planning · 3 min");
});

test("InboxTree EpicRow words read releasing for an epic whose tag is being pushed", () => {
  assert.equal(epicRowWords(epicNode(listedEpic("orrery/orbit-labels")), now).words, "releasing · 4 min");
});

test("InboxTree EpicRow words read parked for notices-usable, which the fixture list holds parked", () => {
  assert.equal(epicRowWords(epicNode(listedEpic("orrery/notices-usable")), now).words, "parked · 29 h");
});

test("InboxTree EpicRow words read paused by you for harbour-map, which the fixture list holds paused by its owner", () => {
  assert.equal(epicRowWords(epicNode(listedEpic("orrery/harbour-map")), now).words, "paused by you · 3 h");
});

test("InboxTree EpicRow mark of a paused epic draws its paused centre in ink, and a building one its live centre", async () => {
  await withRow(epicNode(listedEpic("orrery/harbour-map"), null, detailWithCentre("orrery/harbour-map", "paused")), (container) => {
    assert.equal(container.querySelector("svg.epicmark g.centre")?.getAttribute("data-tone"), "ink.3");
  });
  await withRow(epicNode(listedEpic("orrery/orrery-followups"), null, detailWithCentre("orrery/orrery-followups", "running")), (container) => {
    assert.equal(container.querySelector("svg.epicmark g.centre")?.getAttribute("data-tone"), "live");
  });
});

test("InboxTree EpicRow words read paused on a usage limit for an epic the limit paused", () => {
  const paused = listedEpic("orrery/harbour-map", (epic) => {
    epic.paused = true;
    epic.pauseSource = "limit";
  });
  assert.equal(epicRowWords(epicNode(paused), now).words, "paused on a usage limit · 3 h");
});

test("InboxTree EpicRow words read shipped for an epic that ended released", () => {
  assert.equal(epicRowWords(epicNode(listedEpic("orrery/holder-scopes")), now).words, "shipped · 4 h 49 min ago");
});

test("InboxTree EpicRow words read ended short for an epic that ended otherwise", () => {
  assert.equal(epicRowWords(epicNode(listedEpic("tidepool/tide-cache")), now).words, "ended short · 101 h 29 min ago");
});

// Each blocker: a question leads with its wait, a failed release step and a park lead with what they say.

test("InboxTree EpicRow blocker waits on your answer for an epic with an open question", () => {
  assert.equal(
    epicRowWords(epicNode(listedEpic("lighthouse/rota-export")), now).blocker,
    "waits on your answer · 2 min",
  );
});

test("InboxTree EpicRow blocker names the failed release step of an epic", () => {
  assert.equal(
    epicRowWords(epicNode(listedEpic("tidepool/offline-tables")), now).blocker,
    "Release step 2 failed: CI is red on the tag v0.4.0 for the second time: go vet: cache/key_test.go:41.",
  );
});

test("InboxTree EpicRow blocker names the park of an epic with no open question", () => {
  const detail = gets.get("orrery/notices-usable");
  if (detail === undefined) {
    throw new Error("the fixture holds no detail for notices-usable");
  }
  const unasked: EpicsGetResponse = { ...detail, questions: [] };
  const parked = listedEpic("orrery/notices-usable", (epic) => {
    epic.parked = unasked.parked;
  });
  assert.equal(
    epicRowWords(epicNode(parked, null, unasked), now).blocker,
    "workflow node lint failed: just check exited 1",
  );
});

test("InboxTree EpicRow blocker is empty for an epic nothing blocks", () => {
  assert.equal(epicRowWords(epicNode(listedEpic("orrery/orrery-followups")), now).blocker, "");
});

// The count is the epic's proven share, read by epicLine.

test("InboxTree EpicRow count reads requirements proven out of all of them", () => {
  assert.equal(epicRowWords(epicNode(listedEpic("tidepool/offline-tables")), now).count, "6 of 6 proven");
});

// A contract's row, as round 8 draws it: its version, "contract" with its state and its care, and what it asks.

test("InboxTree EpicRow contract row reads its version, contract · proposed with its care, and its ask", () => {
  const words = epicRowWords(contractItem(), now);
  assert.equal(words.version, "v2");
  assert.equal(words.count, "");
  assert.equal(words.words, "contract · proposed · serious care");
  assert.equal(words.blocker, "ready for you to read and accept");
});

test("InboxTree EpicRow contract row asks for its open decisions, and an accepted or set-aside one asks nothing", () => {
  const base = contracts.contracts[0];
  const item = (contract: Contract): ContractItem => ({ kind: "contract", key: `contract:${contract.id}`, contract });
  // Round 8, section 4: a contract's blocker names what is left as a list, "1 decision · 1 added row · …", so its decisions
  // read "1 decision" and "6 decisions", joined with its design's questions about it when its design's row gives them.
  assert.equal(epicRowWords(item({ ...base, openDecisions: 1n }), now).blocker, "1 decision");
  assert.equal(epicRowWords(item({ ...base, openDecisions: 6n }), now).blocker, "6 decisions");
  assert.equal(epicRowWords(item({ ...base, openDecisions: 1n }), now, 2).blocker, "1 decision · 2 questions");
  assert.equal(epicRowWords(item({ ...base, openDecisions: 0n }), now, 1).blocker, "1 question");
  const accepted = epicRowWords(item({ ...base, state: "accepted" }), now);
  assert.equal(accepted.words, "contract · accepted · serious care");
  assert.equal(accepted.blocker, "");
  assert.equal(epicRowWords(item({ ...base, state: "set_aside" }), now).words, "contract · set aside · serious care");
});

test("InboxTree EpicRow an epic whose contract is proposed draws as the contract's row", () => {
  const tide = listedEpic("tidepool/tide-alerts");
  const contract = contracts.contracts[0];
  const words = epicRowWords(epicNode(tide, contract), now);
  assert.equal(words.version, "v2");
  assert.equal(words.words, "contract · proposed · serious care");
  assert.equal(words.blocker, "ready for you to read and accept");
});

test("InboxTree EpicRow contract row draws the contract's mark and its name, with no EpicMark", () =>
  withRow(contractItem(), (container) => {
    assert.equal(container.querySelectorAll(".row.epic.contract").length, 1);
    assert.equal(container.querySelectorAll(".cmark").length, 1);
    assert.equal(container.querySelectorAll(".epicmark").length, 0);
    assert.equal(textOf(container, ".title"), "tide-alerts");
    assert.equal(textOf(container, ".age"), "v2");
    assert.equal(textOf(container, ".l2"), "contract · proposed · serious care");
    assert.equal(container.querySelectorAll(".l3 svg.icon").length, 1);
    assert.equal(textOf(container, ".l3"), "ready for you to read and accept");
    assert.equal(container.querySelectorAll(".row.epic.contract.waits").length, 1, "a proposed contract's row waits");
  }));

// The row draws the epic's mark, its name alone on the first line, its words with its count, and its blocker.

test("InboxTree EpicRow row draws the mark, the slug alone, words with the count, and the blocker led by a question mark", () => {
  const hung = epicNode(listedEpic("lighthouse/rota-export"));
  const words = epicRowWords(hung, now);
  return withRow(hung, (container) => {
    assert.equal(container.querySelectorAll(".row.epic").length, 1);
    assert.equal(container.querySelectorAll(".epicmark").length, 1);
    assert.equal(textOf(container, ".title"), "rota-export");
    assertNone(container.querySelector(".age"), "an epic's first line is its name alone");
    assert.equal(textOf(container, ".l2"), `building · 49 min · ${words.count}`);
    assert.equal(container.querySelectorAll(".l3 svg.icon").length, 1);
    assert.equal(textOf(container, ".l3"), "waits on your answer · 2 min");
  });
});

test("InboxTree EpicRow mark takes the attention tone at its centre, with a question, when the epic is blocked", () =>
  withRow(epicNode(listedEpic("lighthouse/rota-export"), null, detailWithCentre("lighthouse/rota-export", "asks")), (container) => {
    assert.equal(container.querySelector("svg.epicmark g.centre")?.getAttribute("data-tone"), "attention");
    assert.equal(container.querySelector("svg.epicmark g.centre text")?.textContent, "?");
  }));

test("InboxTree EpicRow mark takes the ok tone at its centre, with a check, when the epic shipped", () =>
  withRow(epicNode(listedEpic("orrery/holder-scopes"), null, detailWithCentre("orrery/holder-scopes", "shipped")), (container) => {
    assert.equal(container.querySelector("svg.epicmark g.centre")?.getAttribute("data-tone"), "ok");
    assert.equal(container.querySelectorAll("svg.epicmark g.centre path").length, 1);
  }));

test("InboxTree EpicRow an ended epic with no detail draws the mark of how it ended and no count, never epic unavailable", () => {
  const shipped = listedEpic("orrery/holder-scopes");
  const bare: EpicNode = { kind: "epic", key: `epic:${shipped.id}`, block: blockOf(shipped, undefined), listed: shipped, contract: null };
  return withRow(bare, (container) => {
    assert.equal(container.querySelector("svg.epicmark g.centre")?.getAttribute("data-tone"), "ok", "a shipped epic's mark");
    assert.equal(container.textContent?.includes("unavailable") ?? true, false);
    assert.equal(textOf(container, ".l2")?.startsWith("shipped · ") ?? false, true);
  });
});

test("InboxTree EpicRow draws its host only when it is not the host its project's card names", async () => {
  const onVermissian = listedEpic("lighthouse/rota-export", (epic) => {
    epic.host = "vermissian";
  });
  await withRow(epicNode(onVermissian), (container) => {
    assertNone(container.querySelector(".l2 .host-label"), "the card names the host already");
  }, { cardHost: "vermissian" });
  await withRow(epicNode(onVermissian), (container) => {
    assert.equal(textOf(container, ".l2")?.startsWith("vermissian · ") ?? false, true, "another card's host is drawn");
  }, { cardHost: "halyard" });
});

test("InboxTree EpicRow an ended epic's row reads ended", () =>
  withRow(epicNode(listedEpic("orrery/holder-scopes")), (container) => {
    assert.equal(container.querySelectorAll(".row.epic.ended").length, 1);
  }));

test("InboxTree EpicRow a row with nothing blocking draws no question-marked line", () =>
  withRow(epicNode(listedEpic("orrery/orrery-followups")), (container) => {
    assert.equal(container.querySelectorAll(".l3").length, 0);
  }));

test("InboxTree EpicRow draws the current row as cur", () =>
  withRow(epicNode(listedEpic("orrery/orrery-followups")), (container) => {
    assert.equal(container.querySelector(".row.epic")?.classList.contains("cur"), true);
  }, { current: true }));

// The steps under the row: at most four, then a line for the rest.

test("InboxTree EpicRow draws at most four running steps and a line for the rest", () => {
  const detail = gets.get("lighthouse/rota-export");
  if (detail === undefined) {
    throw new Error("the fixture holds no detail for rota-export");
  }
  const busy = listedEpic("lighthouse/rota-export", (epic) => {
    epic.runningSteps = [...detail.steps];
  });
  return withRow(epicNode(busy, null, detail), (container) => {
    assert.equal(container.querySelectorAll(".row.step").length, 4);
    assert.equal(textOf(container, ".fold-line")?.startsWith("3 more"), true);
  });
});

// Presses call onSelect with the row's key, or the step's.

test("InboxTree EpicRow a press on the row calls onSelect with the epic's key", () => {
  const selected: string[] = [];
  return withRow(
    epicNode(listedEpic("orrery/orrery-followups")),
    (container) => {
      container.querySelector(".row.epic")?.dispatchEvent(new Event("click"));
      assert.deepEqual(selected, ["epic:orrery/orrery-followups"]);
    },
    { onSelect: (key) => selected.push(key) },
  );
});

test("InboxTree EpicRow a press on a step calls onSelect with the step's key", () => {
  const listed = listedEpic("orrery/orrery-followups");
  const selected: string[] = [];
  return withRow(
    epicNode(listed),
    (container) => {
      container.querySelectorAll(".row.step")[0]?.dispatchEvent(new Event("click"));
      assert.deepEqual(selected, [`step:${listed.runningSteps[0]?.id ?? ""}`]);
    },
    { onSelect: (key) => selected.push(key) },
  );
});

test("InboxTree EpicRow the step named by currentStep reads cur", () => {
  const listed = listedEpic("orrery/orrery-followups");
  return withRow(
    epicNode(listed),
    (container) => {
      const steps = container.querySelectorAll(".row.step");
      assert.equal(steps[0]?.classList.contains("cur"), true);
      assert.equal(steps[1]?.classList.contains("cur"), false);
    },
    { currentStep: `step:${listed.runningSteps[0]?.id ?? ""}` },
  );
});

// DL-DIR1: the row draws no epic command.

test("InboxTree EpicRow draws no command button on an epic's row", () =>
  withRow(epicNode(listedEpic("lighthouse/rota-export")), (container) => {
    assert.equal(container.querySelectorAll("button").length, 0);
  }));
