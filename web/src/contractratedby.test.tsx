import assert from "node:assert/strict";
import { test } from "node:test";

import { create } from "@bufbuild/protobuf";
import { createClient, createRouterTransport } from "@connectrpc/connect";
import { render } from "preact";
import { act } from "preact/test-utils";

import { ContractBody } from "./contract";
import { ContractRecord } from "./contractrecord";
import { at } from "./fixtures/clock";
import { tideReady } from "./fixtures/contractrecords";
import {
  type ContractFailureRated,
  ContractFailureRatedSchema,
  Contracts,
  ContractsGetResponseSchema,
} from "./gen/orrery/v1/contracts_pb";
import { RecordMakerSchema } from "./gen/orrery/v1/designs_pb";
import { EpicContractSchema } from "./gen/orrery/v1/epics_pb";
import { clock } from "./reader";
import { installTestDom, removeTestDom } from "./testdom";
import { turn, until } from "./testwait";

// The invented contract has three failure rows: F1 and F2 are rated, F3 is not.
const contract = create(EpicContractSchema, {
  title: "Alert the harbour office",
  care: "serious",
  intent: "Tell the harbour office when a published tide table changes.",
  failures: [
    { id: "F1", text: "The office hears of a change late.", rating: "serious", response: "detect: the alert test" },
    { id: "F2", text: "An alert goes to the wrong office.", rating: "limited", response: "prevent: the address check" },
    { id: "F3", text: "A pilot sees the old table.", rating: "limited", response: "detect: the pilot test" },
  ],
});

// rating is a failure row's rating as the record holds it: the row it is on, when it was stored, the words it is made
// with, and who made it, which is unset for a whole version.
function rating(init: {
  row: string;
  time: string;
  words?: string;
  maker?: { kind: string; reason?: string; quote?: string; session?: string };
  seq?: bigint;
}): ContractFailureRated {
  return create(ContractFailureRatedSchema, {
    row: init.row,
    seq: init.seq ?? 1n,
    version: 1n,
    maker: init.maker === undefined ? undefined : create(RecordMakerSchema, init.maker),
    writer: "tide-session",
    words: init.words ?? "",
    time: at(init.time),
  });
}

// textOf is an element's text with its runs of space made one.
function textOf(element: Element | null | undefined): string | null {
  return element === null || element === undefined ? null : (element.textContent ?? "").replace(/\s+/g, " ").trim();
}

// withDoc draws the contract's document with the ratings given on a fresh DOM, runs check on it, and removes the DOM.
async function withDoc(rated: ContractFailureRated[], check: (container: HTMLElement) => void): Promise<void> {
  const window = installTestDom();
  const container = document.createElement("div");
  try {
    render(<ContractBody contract={contract} requirements={[]} rated={rated} />, container);
    check(container);
  } finally {
    render(null, container);
    await removeTestDom(window);
  }
}

// ratedLineOf is the line drawn under the failure row of the id given, or null when the row has none.
function ratedLineOf(container: HTMLElement, id: string): string | null {
  const row = container.querySelector(`[data-row="${id}"]`);
  const next = row?.nextElementSibling ?? null;
  return next !== null && next.classList.contains("tr-detail") ? textOf(next) : null;
}

test("RatedByWeb: a failure the owner rated through serve reads Rated by you, with the time and his words", () =>
  withDoc(
    [rating({ row: "F1", time: "@13:21", words: "Keep it at serious.", maker: { kind: "owner_serve" } })],
    (container) => {
      assert.equal(ratedLineOf(container, "F1"), `Rated by you · ${clock(at("@13:21"))} “Keep it at serious.”`);
    },
  ));

test("RatedByWeb: a failure the owner rated in the conversation reads Rated by you, with his words", () =>
  withDoc(
    [rating({ row: "F1", time: "@13:24", words: "Serious is right.", maker: { kind: "owner_conversation", quote: "Serious is right." } })],
    (container) => {
      assert.equal(ratedLineOf(container, "F1"), `Rated by you · ${clock(at("@13:24"))} “Serious is right.”`);
    },
  ));

test("RatedByWeb: a rating the conversation made for the owner reads Rated by the Director, with its reason and not its words", () =>
  withDoc(
    [
      rating({
        row: "F2",
        time: "@13:30",
        words: "Limited will do.",
        maker: { kind: "conversation", reason: "the office has no other channel to hear it on", session: "tide-session" },
      }),
    ],
    (container) => {
      assert.equal(
        ratedLineOf(container, "F2"),
        `Rated by the Director · ${clock(at("@13:30"))} “the office has no other channel to hear it on”`,
      );
    },
  ));

test("RatedByWeb: a rating a whole version set, with no maker, reads Rated by the Director, with its words", () =>
  withDoc([rating({ row: "F1", time: "@13:05", words: "Serious, as the draft said." })], (container) => {
    assert.equal(ratedLineOf(container, "F1"), `Rated by the Director · ${clock(at("@13:05"))} “Serious, as the draft said.”`);
  }));

test("RatedByWeb: a rating with no words draws its line with no quoted words", () =>
  withDoc([rating({ row: "F1", time: "@13:21", maker: { kind: "owner_serve" } })], (container) => {
    assert.equal(ratedLineOf(container, "F1"), `Rated by you · ${clock(at("@13:21"))}`);
  }));

test("RatedByWeb: a failure with no rating draws no line under it", () =>
  withDoc([rating({ row: "F1", time: "@13:21", words: "Keep it.", maker: { kind: "owner_serve" } })], (container) => {
    assert.equal(ratedLineOf(container, "F3"), null, "the unrated failure F3 draws a line");
    assert.equal(
      [...container.querySelectorAll(".tr-detail")].filter((detail) => textOf(detail)?.startsWith("Rated by")).length,
      1,
      "only the rated failure draws a rated line",
    );
  }));

test("RatedByWeb: a failure rated more than once draws one line, with its newest rating", () =>
  withDoc(
    [
      rating({ row: "F2", time: "@13:01", words: "Limited.", maker: { kind: "owner_serve" }, seq: 1n }),
      rating({ row: "F2", time: "@13:30", words: "Limited will do.", maker: { kind: "owner_conversation", quote: "Limited will do." }, seq: 2n }),
    ],
    (container) => {
      assert.equal(ratedLineOf(container, "F2"), `Rated by you · ${clock(at("@13:30"))} “Limited will do.”`);
      assert.equal(
        [...container.querySelectorAll(".tr-detail")].filter((detail) => textOf(detail)?.startsWith("Rated by")).length,
        1,
        "a failure rated twice draws two lines",
      );
    },
  ));

test("RatedByWeb: the contract page draws the rating its record holds under the failure row it rates", async (t) => {
  const window = installTestDom();
  const container = document.createElement("div");
  document.body.append(container);
  const contracts = createClient(
    Contracts,
    createRouterTransport(({ service }) => {
      service(Contracts, {
        get: async () =>
          create(ContractsGetResponseSchema, {
            ...tideReady,
            rated: [rating({ row: "F1", time: "@14:50", words: "Keep it at severe.", maker: { kind: "owner_serve" } })],
          }),
      });
    }),
  );
  try {
    await act(() => {
      render(
        <ContractRecord
          id="tidepool/tide-alerts"
          clients={{ contracts }}
          writer={(session) => `writer ${session}`}
          hasEpic={false}
          live
        />,
        container,
      );
    });
    await until(t.signal, () => container.querySelector(".dline") !== null, "the contract to be drawn", { step: () => act(turn) });
    assert.equal(ratedLineOf(container, "F1"), `Rated by you · ${clock(at("@14:50"))} “Keep it at severe.”`);
    assert.equal(ratedLineOf(container, "F2"), null, "the unrated failure F2 draws a line");
  } finally {
    await act(() => {
      render(null, container);
    });
    container.remove();
    await removeTestDom(window);
  }
});
