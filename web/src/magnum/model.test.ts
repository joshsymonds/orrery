import assert from "node:assert/strict";
import { test } from "node:test";

import { create, equals } from "@bufbuild/protobuf";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";

import { BlueprintRecordSchema } from "../gen/orrery/v1/blueprint_pb";
import { BlueprintsGetResponseSchema } from "../gen/orrery/v1/blueprints_pb";
import { FieldGetResponseSchema, FieldPieceState, type FieldWatchResponse, FieldWatchResponseSchema } from "../gen/orrery/v1/field_pb";
import blueprintsGetJson from "../../../testdata/magnum/json/blueprints_get.json";
import fieldEverydayJson from "../../../testdata/magnum/json/field_everyday.json";
import { decodeFixture } from "../fixtures/magnum";
import { createFixtureTransport } from "../fixtures/transport";
import { until } from "../testwait";
import { type Change, type Schedule, openModel } from "./model";

// rewriting is the fixture transport with each Field.Watch call's frames passed through rewrite, numbered from 0 in the order
// the calls come. The Magnum serve answers the watch, so each call sends the fixture's events after the sequence it asks from.
function rewriting(inner: Transport, rewrite: (call: number, frames: AsyncIterable<FieldWatchResponse>) => AsyncIterable<FieldWatchResponse>): Transport {
  let calls = 0;
  return {
    unary: inner.unary,
    async stream(method, signal, timeoutMs, header, input, contextValues) {
      const call = calls;
      calls++;
      const response = await inner.stream(method, signal, timeoutMs, header, input, contextValues);
      return { ...response, message: rewrite(call, response.message as AsyncIterable<FieldWatchResponse>) as typeof response.message };
    },
  };
}

// delivered passes each frame on and records its sequence number in seqs. After breakAfter frames it fails the stream instead,
// as a connection that drops does, before it sends the next frame.
async function* delivered(
  frames: AsyncIterable<FieldWatchResponse>,
  seqs: bigint[],
  breakAfter?: number,
): AsyncGenerator<FieldWatchResponse> {
  for await (const frame of frames) {
    if (breakAfter !== undefined && seqs.length === breakAfter) {
      throw new ConnectError("the watch dropped", Code.Unavailable);
    }
    seqs.push(frame.event?.seq ?? 0n);
    yield frame;
  }
}

// pieceChanged is a watch frame that sets piece to state, with the sequence number seq.
function pieceChanged(seq: bigint, piece: string, state: string): FieldWatchResponse {
  return create(FieldWatchResponseSchema, {
    event: { seq, time: 1796161200n, payload: { case: "pieceChanged", value: { piece, state } } },
  });
}

// stateOf is the state the model holds for a piece of the field.
function stateOf(model: { field(): { pieces: { id: string; state: FieldPieceState }[] } }, id: string): FieldPieceState | undefined {
  return model.field().pieces.find((piece) => piece.id === id)?.state;
}

test("MagnumShell model builds the everyday field from Field.Get", async (t) => {
  const model = await openModel(createFixtureTransport().transport, "orrery");
  t.after(() => model.stop());
  assert.ok(
    equals(FieldGetResponseSchema, model.field(), decodeFixture(FieldGetResponseSchema, fieldEverydayJson)),
    "the field is the everyday field the fixtures hold",
  );
});

test("MagnumShell model applies Field.Watch events in sequence, and a repeat or a late event is not applied twice", async (t) => {
  // After the second event the stream sends a repeat of it that says idle, and after the third a late first event.
  // Neither is applied: the model holds a later sequence number, so both are ignored.
  const transport = rewriting(createFixtureTransport().transport, async function* (_call, frames) {
    for await (const frame of frames) {
      yield frame;
      if (frame.event?.seq === 2n) {
        yield pieceChanged(2n, "fleet-skew-engine", "idle");
      }
      if (frame.event?.seq === 3n) {
        yield pieceChanged(1n, "fleet-skew-engine", "landed");
      }
    }
  });
  const heard: Change[] = [];
  const model = await openModel(transport, "orrery", { onChange: (change) => heard.push(change) });
  t.after(() => model.stop());
  await until(t.signal, () => model.seq() === 4n, "the model holds sequence 4");
  const seqs = heard.flatMap((change) => (change.kind === "event" ? [change.event.seq] : []));
  assert.deepEqual(seqs, [1n, 2n, 3n, 4n], "each fixture event is applied once, in sequence");
  assert.equal(stateOf(model, "fleet-skew-engine"), FieldPieceState.BUILDING, "the repeat and the late event are not applied");
});

test("MagnumShell model resumes the watch from its last sequence after a break", async (t) => {
  // The first watch drops after sending events 1 and 2. The model waits on the schedule the test holds, then resumes.
  const first: bigint[] = [];
  const second: bigint[] = [];
  const transport = rewriting(createFixtureTransport().transport, (call, frames) =>
    delivered(frames, call === 0 ? first : second, call === 0 ? 2 : undefined),
  );
  const waits: { run: () => void; ms: number }[] = [];
  const schedule: Schedule = (run, ms) => {
    const wait = { run, ms };
    waits.push(wait);
    return () => {};
  };
  const heard: Change[] = [];
  const model = await openModel(transport, "orrery", { onChange: (change) => heard.push(change), schedule });
  t.after(() => model.stop());
  await until(t.signal, () => waits.length === 1, "the model waits to resume the broken watch");
  assert.ok(heard.some((change) => change.kind === "break" && change.reason === "the watch dropped"), "the break is heard");
  waits[0]?.run();
  await until(t.signal, () => model.seq() === 4n, "the model holds sequence 4 after resuming");
  assert.deepEqual(first, [1n, 2n], "the first watch sent events 1 and 2 before it dropped");
  assert.deepEqual(second, [3n, 4n], "the resumed watch sends only the events after sequence 2");
  const seqs = heard.flatMap((change) => (change.kind === "event" ? [change.event.seq] : []));
  assert.deepEqual(seqs, [1n, 2n, 3n, 4n], "no event is applied twice across the break");
});

test("MagnumShell model loads an open design's blueprint record with Blueprints.Get", async (t) => {
  const model = await openModel(createFixtureTransport().transport, "orrery");
  t.after(() => model.stop());
  await until(t.signal, () => model.blueprint("accounts-round9")?.status !== "loading", "the round 9 record is read");
  const load = model.blueprint("accounts-round9");
  assert.ok(load?.status === "loaded", "round 9 is open, so its record is loaded");
  const expected = decodeFixture(BlueprintsGetResponseSchema, blueprintsGetJson);
  assert.ok(
    load.record !== undefined && expected.record !== undefined && equals(BlueprintRecordSchema, load.record, expected.record),
    "the record is the one the fixture holds",
  );
  await until(t.signal, () => model.blueprint("fleet-skew")?.status !== "loading", "the fleet-skew record is read");
  assert.equal(model.blueprint("fleet-skew")?.status, "failed", "a design the fixtures hold no record of is refused");
  assert.equal(model.blueprint("usage-dashboard"), undefined, "a design that is not open reads no record");
});
