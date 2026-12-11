import assert from "node:assert/strict";
import { test } from "node:test";

import { type DescMessage, equals, type MessageShape } from "@bufbuild/protobuf";
import { Code, ConnectError, createClient } from "@connectrpc/connect";

import { BlueprintRecordSchema } from "../gen/orrery/v1/blueprint_pb";
import {
  Blueprints,
  BlueprintsCommentResponseSchema,
  BlueprintsGetResponseSchema,
  BlueprintsLanguageResponseSchema,
  BlueprintsOfferResponseSchema,
  BlueprintsPictureResponseSchema,
  BlueprintsResolveStrayResponseSchema,
  OfferChoice,
  StrayChoice,
} from "../gen/orrery/v1/blueprints_pb";
import { Designs, DesignsBeginResponseSchema } from "../gen/orrery/v1/designs_pb";
import {
  Field,
  FieldAddToClusterResponseSchema,
  FieldBringBackResponseSchema,
  FieldCreateDesignResponseSchema,
  FieldGetResponseSchema,
  FieldMoveClusterResponseSchema,
  FieldMoveResponseSchema,
  FieldNameClusterResponseSchema,
  FieldPutAwayResponseSchema,
  FieldRecolourClusterResponseSchema,
  FieldReorganizeAcceptResponseSchema,
  FieldReorganizeListResponseSchema,
  FieldReorganizeSkipResponseSchema,
  FieldTieResponseSchema,
  FieldUndoResponseSchema,
  FieldUntieResponseSchema,
  FieldWatchResponseSchema,
} from "../gen/orrery/v1/field_pb";
import { Projects, ProjectsListResponseSchema } from "../gen/orrery/v1/projects_pb";
import { Usage, UsageFieldTotalsResponseSchema } from "../gen/orrery/v1/usage_pb";
import addToClusterJson from "../../../testdata/magnum/json/field_add_to_cluster.json";
import bringBackJson from "../../../testdata/magnum/json/field_bring_back.json";
import createDesignJson from "../../../testdata/magnum/json/field_create_design.json";
import fieldEverydayJson from "../../../testdata/magnum/json/field_everyday.json";
import moveClusterJson from "../../../testdata/magnum/json/field_move_cluster.json";
import moveJson from "../../../testdata/magnum/json/field_move.json";
import nameClusterJson from "../../../testdata/magnum/json/field_name_cluster.json";
import putAwayJson from "../../../testdata/magnum/json/field_put_away.json";
import recolourClusterJson from "../../../testdata/magnum/json/field_recolour_cluster.json";
import reorganizeAcceptJson from "../../../testdata/magnum/json/field_reorganize_accept.json";
import reorganizeListJson from "../../../testdata/magnum/json/field_reorganize_list.json";
import reorganizeSkipJson from "../../../testdata/magnum/json/field_reorganize_skip.json";
import tieJson from "../../../testdata/magnum/json/field_tie.json";
import undoJson from "../../../testdata/magnum/json/field_undo.json";
import untieJson from "../../../testdata/magnum/json/field_untie.json";
import fieldWatchSinceJson from "../../../testdata/magnum/json/field_watch_since.json";
import blueprintsCommentJson from "../../../testdata/magnum/json/blueprints_comment.json";
import blueprintsGetJson from "../../../testdata/magnum/json/blueprints_get.json";
import blueprintsLanguageJson from "../../../testdata/magnum/json/blueprints_language.json";
import blueprintsOfferJson from "../../../testdata/magnum/json/blueprints_offer.json";
import blueprintsPictureJson from "../../../testdata/magnum/json/blueprints_picture.json";
import blueprintsResolveStrayJson from "../../../testdata/magnum/json/blueprints_resolve_stray.json";
import designsBeginJson from "../../../testdata/magnum/json/designs_begin.json";
import projectsListJson from "../../../testdata/magnum/json/projects_list.json";
import usageFieldTotalsJson from "../../../testdata/magnum/json/usage_field_totals.json";
import { turn } from "../testwait";
import { blueprintRecordOf, decodeFixture } from "./magnum";
import { shippedSlices } from "./slices";
import { createFixtureTransport } from "./transport";

// assertFixture asserts that answer is the message the fixture decodes to with the schema, and names the call in its failure.
function assertFixture<Desc extends DescMessage>(schema: Desc, fixture: unknown, answer: MessageShape<Desc>, what: string): void {
  assert.ok(equals(schema, answer, decodeFixture(schema, fixture)), `${what} answers its fixture`);
}

// refusal resolves to the ConnectError a call rejects with, and fails the test when the call is answered.
async function refusal(call: Promise<unknown>): Promise<ConnectError> {
  try {
    await call;
  } catch (error) {
    return ConnectError.from(error);
  }
  assert.fail("the call was answered, not refused");
}

// The hash blueprints_get.json's head sheet gives its last revision, and so the picture blueprints_picture.json holds.
const pictureHash = "66c8a9e3c47ed492b43fc0c0ff397473102ee4390d1eb18adf9df3752a7ce15e";

test("MagnumFixtures: Projects.List answers the project directories projects_list.json gives, with no unserved entry", async () => {
  const fixture = createFixtureTransport();
  const listed = await createClient(Projects, fixture.transport).list({});
  assertFixture(ProjectsListResponseSchema, projectsListJson, listed, "Projects.List");
  assert.deepEqual([...fixture.unserved], [], "the list is not recorded as unserved");
});

test("MagnumFixtures: Field.Get answers orrery's everyday field, and another directory is not found", async () => {
  const fixture = createFixtureTransport();
  const field = createClient(Field, fixture.transport);
  assertFixture(FieldGetResponseSchema, fieldEverydayJson, await field.get({ project: "orrery" }), "Field.Get of orrery");
  const missing = await refusal(field.get({ project: "commonframe" }));
  assert.equal(missing.code, Code.NotFound, "a directory with no field in the fixtures is not found");
  assert.deepEqual([...fixture.unserved], [], "neither call is recorded as unserved");
});

test("MagnumFixtures: Field.Watch sends orrery's events in sequence, then holds the stream open until its call aborts", async () => {
  const fixture = createFixtureTransport();
  const stream = new AbortController();
  const events = createClient(Field, fixture.transport)
    .watch({ project: "orrery", afterSeq: 0n }, { signal: stream.signal })
    [Symbol.asyncIterator]();
  const sequence: bigint[] = [];
  for (let index = 0; index < fieldWatchSinceJson.length; index++) {
    const next = await events.next();
    assert.ok(!next.done, `event ${index + 1} is sent`);
    assertFixture(FieldWatchResponseSchema, fieldWatchSinceJson[index], next.value, `Field.Watch event ${index + 1}`);
    sequence.push(next.value.event?.seq ?? 0n);
  }
  assert.deepEqual(sequence, [1n, 2n, 3n, 4n], "the events are sent in sequence");
  const held = events.next();
  assert.equal(await Promise.race([held.then(() => "sent"), turn().then(() => "held")]), "held", "the stream sends no event past the last");
  stream.abort();
  assert.equal(await held.then(() => "ended", () => "aborted"), "aborted", "the abort ends the wait");
  assert.deepEqual([...fixture.unserved], [], "the watch is not recorded as unserved");
});

test("MagnumFixtures: Field.Watch from a sequence number sends only the events after it", async () => {
  const fixture = createFixtureTransport();
  const stream = new AbortController();
  const events = createClient(Field, fixture.transport)
    .watch({ project: "orrery", afterSeq: 2n }, { signal: stream.signal })
    [Symbol.asyncIterator]();
  const first = await events.next();
  assert.ok(!first.done, "the event after seq 2 is sent");
  assertFixture(FieldWatchResponseSchema, fieldWatchSinceJson[2], first.value, "Field.Watch event 3");
  const second = await events.next();
  assert.ok(!second.done, "the event after seq 3 is sent");
  assertFixture(FieldWatchResponseSchema, fieldWatchSinceJson[3], second.value, "Field.Watch event 4");
  stream.abort();
  assert.deepEqual([...fixture.unserved], [], "the watch is not recorded as unserved");
});

test("MagnumFixtures: each arrangement change answers the fixture for it, with its undo token", async () => {
  const fixture = createFixtureTransport();
  const field = createClient(Field, fixture.transport);
  const cell = { column: 1, row: 0 };
  assertFixture(FieldMoveResponseSchema, moveJson, await field.move({ piece: "d8cfd49a", place: cell }), "Field.Move");
  assertFixture(FieldMoveClusterResponseSchema, moveClusterJson, await field.moveCluster({ cluster: "k1", by: cell }), "Field.MoveCluster");
  assertFixture(FieldTieResponseSchema, tieJson, await field.tie({ design: "accounts-round9", conversation: "d8cfd49a" }), "Field.Tie");
  assertFixture(FieldUntieResponseSchema, untieJson, await field.untie({ design: "accounts-round9" }), "Field.Untie");
  assertFixture(FieldNameClusterResponseSchema, nameClusterJson, await field.nameCluster({ cluster: "k1", name: "Hosts" }), "Field.NameCluster");
  assertFixture(
    FieldRecolourClusterResponseSchema,
    recolourClusterJson,
    await field.recolourCluster({ cluster: "k1", colour: 2 }),
    "Field.RecolourCluster",
  );
  assertFixture(
    FieldAddToClusterResponseSchema,
    addToClusterJson,
    await field.addToCluster({ cluster: "k1", piece: "d8cfd49a" }),
    "Field.AddToCluster",
  );
  assertFixture(
    FieldCreateDesignResponseSchema,
    createDesignJson,
    await field.createDesign({ project: "orrery", title: "Hosts", description: "How hosts report", place: cell }),
    "Field.CreateDesign",
  );
  assertFixture(FieldPutAwayResponseSchema, putAwayJson, await field.putAway({ design: "accounts-round9" }), "Field.PutAway");
  assertFixture(FieldBringBackResponseSchema, bringBackJson, await field.bringBack({ design: "accounts-round9" }), "Field.BringBack");
  assertFixture(
    FieldReorganizeListResponseSchema,
    reorganizeListJson,
    await field.reorganizeList({ project: "orrery" }),
    "Field.ReorganizeList",
  );
  assertFixture(
    FieldReorganizeAcceptResponseSchema,
    reorganizeAcceptJson,
    await field.reorganizeAccept({ project: "orrery", proposal: "fleet" }),
    "Field.ReorganizeAccept",
  );
  assertFixture(
    FieldReorganizeSkipResponseSchema,
    reorganizeSkipJson,
    await field.reorganizeSkip({ project: "orrery", proposal: "polish" }),
    "Field.ReorganizeSkip",
  );
  assertFixture(FieldUndoResponseSchema, undoJson, await field.undo({ token: "move-1" }), "Field.Undo");
  assert.deepEqual([...fixture.unserved], [], "no arrangement change is recorded as unserved");
});

test("MagnumFixtures: the Blueprints calls answer round 9's record, its head picture and language, and host capacity's offer", async () => {
  const fixture = createFixtureTransport();
  const blueprints = createClient(Blueprints, fixture.transport);
  assertFixture(BlueprintsGetResponseSchema, blueprintsGetJson, await blueprints.get({ design: "accounts-round9" }), "Blueprints.Get");
  assertFixture(
    BlueprintsPictureResponseSchema,
    blueprintsPictureJson,
    await blueprints.picture({ design: "accounts-round9", hash: pictureHash }),
    "Blueprints.Picture",
  );
  assertFixture(
    BlueprintsCommentResponseSchema,
    blueprintsCommentJson,
    await blueprints.comment({ design: "accounts-round9", pin: 1, words: "Keep the meter" }),
    "Blueprints.Comment",
  );
  assertFixture(
    BlueprintsResolveStrayResponseSchema,
    blueprintsResolveStrayJson,
    await blueprints.resolveStray({
      design: "accounts-round9",
      epic: "accounts-pins",
      what: "A meter moved",
      choice: StrayChoice.HAND_TO_PLANNER,
    }),
    "Blueprints.ResolveStray",
  );
  assertFixture(
    BlueprintsOfferResponseSchema,
    blueprintsOfferJson,
    await blueprints.offer({ design: "host-capacity", choice: OfferChoice.ACCEPT, offer: 1 }),
    "Blueprints.Offer",
  );
  assertFixture(BlueprintsLanguageResponseSchema, blueprintsLanguageJson, await blueprints.language({}), "Blueprints.Language");
  assert.deepEqual([...fixture.unserved], [], "no Blueprints call is recorded as unserved");
});

test("MagnumFixtures: Blueprints.Get answers each of the seven designs", async () => {
  const fixture = createFixtureTransport();
  const blueprints = createClient(Blueprints, fixture.transport);
  const designs = ["accounts-round9", "hosts-push", "host-capacity", "cf-planet", "cf-flight", "cf-moons", "sc-link"];
  for (const design of designs) {
    const answer = await blueprints.get({ design });
    assert.ok(answer.record !== undefined, `Blueprints.Get of ${design} answers a record`);
    assert.equal(answer.record.design, design, `the record Get answers for ${design} is ${design}'s`);
    assert.ok(
      equals(BlueprintRecordSchema, answer.record, blueprintRecordOf(design)),
      `the record Get answers for ${design} is the one its fixture gives`,
    );
  }
  assert.deepEqual([...fixture.unserved], [], "no Get of a design the fixtures hold is recorded as unserved");
});

test("MagnumFixtures: a Blueprints call for a design, or a picture, the fixtures do not hold is not found", async () => {
  const fixture = createFixtureTransport();
  const blueprints = createClient(Blueprints, fixture.transport);
  assert.equal((await refusal(blueprints.get({ design: "tide" }))).code, Code.NotFound, "Get of tide is not found");
  assert.equal(
    (await refusal(blueprints.offer({ design: "accounts-round9", choice: OfferChoice.ACCEPT, offer: 1 }))).code,
    Code.NotFound,
    "Offer on round 9 is not found",
  );
  assert.equal(
    (await refusal(blueprints.picture({ design: "accounts-round9", hash: "0".repeat(64) }))).code,
    Code.NotFound,
    "a picture the record does not hash is not found",
  );
  assert.deepEqual([...fixture.unserved], [], "none of the refusals is recorded as unserved");
});

test("MagnumFixtures: Designs.Begin answers round 9's epics in start order, and another design is not found", async () => {
  const fixture = createFixtureTransport();
  const designs = createClient(Designs, fixture.transport);
  assertFixture(DesignsBeginResponseSchema, designsBeginJson, await designs.begin({ id: "accounts-round9" }), "Designs.Begin");
  assert.equal((await refusal(designs.begin({ id: "tide" }))).code, Code.NotFound, "a design the fixtures do not hold is not found");
  assert.deepEqual([...fixture.unserved], [], "neither call is recorded as unserved");
});

test("MagnumFixtures: Usage.FieldTotals answers orrery's field totals, and the usage calls still answer the shipped slices", async () => {
  const fixture = createFixtureTransport();
  const usage = createClient(Usage, fixture.transport);
  assertFixture(UsageFieldTotalsResponseSchema, usageFieldTotalsJson, await usage.fieldTotals({ project: "orrery" }), "Usage.FieldTotals");
  assert.equal((await refusal(usage.fieldTotals({ project: "commonframe" }))).code, Code.NotFound, "another directory is not found");
  assert.deepEqual((await usage.readings({})).readings, shippedSlices.readings, "Usage.Readings answers as before");
  assert.deepEqual([...fixture.unserved], [], "no Usage call is recorded as unserved");
});
