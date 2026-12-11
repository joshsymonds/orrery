// The Magnum fixtures: the answers the fixture transport gives to the calls Magnum's interfaces make. Each answer is one of
// the protojson fixtures committed in testdata/magnum/json, decoded with the generated schemas, so a fixture the schemas do
// not describe fails when this module loads, not on the call that reads it.
//
// The fixtures hold orrery's everyday field, the blueprint records of seven designs, and the offers the owner's call on a goal
// answers. Projects.List names every project directory, but Field.Get, Field.Watch and Usage.FieldTotals answer orrery alone.
// Blueprints.Get answers each of the seven designs from its record; Designs.Begin and the other Blueprints calls answer round 9
// (Blueprints.Offer answers host capacity and Common Frame's planet). A call that names any other project or design is not
// found. Every other request gets its fixture's answer, as the fixture transport's writes do. Nothing here reads a clock, and
// no answer changes between calls.

import { create, type DescMessage, fromJson, type JsonValue, type MessageShape } from "@bufbuild/protobuf";
import { Code, ConnectError, type ConnectRouter } from "@connectrpc/connect";

import {
  Blueprints,
  type BlueprintsOfferResponse,
  BlueprintsCommentResponseSchema,
  BlueprintsGetResponseSchema,
  BlueprintsLanguageResponseSchema,
  BlueprintsOfferResponseSchema,
  BlueprintsPictureResponseSchema,
  BlueprintsResolveStrayResponseSchema,
  OfferChoice,
} from "../gen/orrery/v1/blueprints_pb";
import type { BlueprintRecord } from "../gen/orrery/v1/blueprint_pb";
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
import blueprintRecordAccountsJson from "../../../testdata/magnum/json/blueprint_record_accounts_round9.json";
import blueprintRecordCfFlightJson from "../../../testdata/magnum/json/blueprint_record_cf_flight.json";
import blueprintRecordCfMoonsJson from "../../../testdata/magnum/json/blueprint_record_cf_moons.json";
import blueprintRecordCfPlanetJson from "../../../testdata/magnum/json/blueprint_record_cf_planet.json";
import blueprintRecordHostCapacityJson from "../../../testdata/magnum/json/blueprint_record_host_capacity.json";
import blueprintRecordHostsPushJson from "../../../testdata/magnum/json/blueprint_record_hosts_push.json";
import blueprintRecordScLinkJson from "../../../testdata/magnum/json/blueprint_record_sc_link.json";
import designsBeginJson from "../../../testdata/magnum/json/designs_begin.json";
import projectsListJson from "../../../testdata/magnum/json/projects_list.json";
import usageFieldTotalsJson from "../../../testdata/magnum/json/usage_field_totals.json";

// orrery is the one project directory the fixtures hold a field for.
const orrery = "orrery";

// roundNine is the design the Designs and Blueprints fixtures are of, hostCapacity the design Blueprints.Offer's fixture is of, and
// commonFramePlanet the design whose goal with nothing to show it Blueprints.Offer answers from its record.
const roundNine = "accounts-round9";
const hostCapacity = "host-capacity";
const commonFramePlanet = "cf-planet";

// decodeFixture decodes a committed fixture with its schema. An import types a JSON file's objects with the keys some of them
// lack as undefined, which JsonValue does not take, so the file is passed on as the JSON it is: fromJson checks it against
// the schema.
export function decodeFixture<Desc extends DescMessage>(schema: Desc, json: unknown): MessageShape<Desc> {
  return fromJson(schema, json as JsonValue);
}

// The answers, each decoded from its fixture.
const projects = decodeFixture(ProjectsListResponseSchema, projectsListJson);
const everyday = decodeFixture(FieldGetResponseSchema, fieldEverydayJson);
const sinceEvents = fieldWatchSinceJson.map((event) => decodeFixture(FieldWatchResponseSchema, event));
const move = decodeFixture(FieldMoveResponseSchema, moveJson);
const moveCluster = decodeFixture(FieldMoveClusterResponseSchema, moveClusterJson);
const tie = decodeFixture(FieldTieResponseSchema, tieJson);
const untie = decodeFixture(FieldUntieResponseSchema, untieJson);
const nameCluster = decodeFixture(FieldNameClusterResponseSchema, nameClusterJson);
const recolourCluster = decodeFixture(FieldRecolourClusterResponseSchema, recolourClusterJson);
const addToCluster = decodeFixture(FieldAddToClusterResponseSchema, addToClusterJson);
const createDesign = decodeFixture(FieldCreateDesignResponseSchema, createDesignJson);
const putAway = decodeFixture(FieldPutAwayResponseSchema, putAwayJson);
const bringBack = decodeFixture(FieldBringBackResponseSchema, bringBackJson);
const reorganizeList = decodeFixture(FieldReorganizeListResponseSchema, reorganizeListJson);
const reorganizeAccept = decodeFixture(FieldReorganizeAcceptResponseSchema, reorganizeAcceptJson);
const reorganizeSkip = decodeFixture(FieldReorganizeSkipResponseSchema, reorganizeSkipJson);
const undo = decodeFixture(FieldUndoResponseSchema, undoJson);
const blueprintsGet = decodeFixture(BlueprintsGetResponseSchema, blueprintsGetJson);
const blueprintsLanguage = decodeFixture(BlueprintsLanguageResponseSchema, blueprintsLanguageJson);
const blueprintsPicture = decodeFixture(BlueprintsPictureResponseSchema, blueprintsPictureJson);
const blueprintsComment = decodeFixture(BlueprintsCommentResponseSchema, blueprintsCommentJson);
const blueprintsResolveStray = decodeFixture(BlueprintsResolveStrayResponseSchema, blueprintsResolveStrayJson);
const blueprintsOffer = decodeFixture(BlueprintsOfferResponseSchema, blueprintsOfferJson);
const designsBegin = decodeFixture(DesignsBeginResponseSchema, designsBeginJson);
const usageFieldTotals = decodeFixture(UsageFieldTotalsResponseSchema, usageFieldTotalsJson);

// blueprintRecordFixtures holds the blueprint record of each of the seven designs, as its fixture gives it.
const blueprintRecordFixtures: Record<string, unknown> = {
  "accounts-round9": blueprintRecordAccountsJson,
  "hosts-push": blueprintRecordHostsPushJson,
  "host-capacity": blueprintRecordHostCapacityJson,
  "cf-planet": blueprintRecordCfPlanetJson,
  "cf-flight": blueprintRecordCfFlightJson,
  "cf-moons": blueprintRecordCfMoonsJson,
  "sc-link": blueprintRecordScLinkJson,
};

// blueprintAnswers is Blueprints.Get's answer for each design those fixtures hold a record of, decoded from its record.
const blueprintAnswers = new Map(
  Object.entries(blueprintRecordFixtures).map(([design, record]) => [
    design,
    decodeFixture(BlueprintsGetResponseSchema, { record }),
  ]),
);

// blueprintRecordOf is the blueprint record of a design the fixtures hold one of, as Blueprints.Get answers it. It throws for any
// other design, so a test that names one the fixtures do not hold fails where it is written.
export function blueprintRecordOf(design: string): BlueprintRecord {
  const record = blueprintAnswers.get(design)?.record;
  if (!record) {
    throw new Error(`design ${design} has no blueprint record in the fixtures`);
  }
  return record;
}

// planetBeforeOffer is Common Frame's planet as it stands while its goal has nothing to show it: its record with the pin the goal's
// offer adds not yet on its sheet. The fixture's record holds that pin, since an accepted offer leaves it, so it is taken away here.
export function planetBeforeOffer(): BlueprintRecord {
  const held = blueprintRecordOf(commonFramePlanet);
  return { ...held, pins: held.pins.filter((pin) => !pin.offered) };
}

// planetAnswer is Blueprints.Offer's answer for Common Frame's planet: its record as it stands after the owner's call on the goal.
// The goal's sheet is taken away. An accepted offer keeps the pin it adds, which the fixture's record holds; leaving the goal out takes
// that pin away too, since no offer was taken.
function planetAnswer(choice: OfferChoice): BlueprintsOfferResponse {
  const held = blueprintRecordOf(commonFramePlanet);
  const pins = choice === OfferChoice.ACCEPT ? held.pins : held.pins.filter((pin) => !pin.offered);
  return create(BlueprintsOfferResponseSchema, {
    record: { ...held, pins, sheets: held.sheets.filter((sheet) => sheet.goal === undefined) },
  });
}

// pictureHash is the hash round 9's record gives its head sheet's picture at the last revision, the picture
// blueprints_picture.json holds.
const pictureHash = blueprintsGet.record?.sheets.find((sheet) => sheet.id === "head")?.revisions.at(-1)?.artifactHash;

// notFound is the error a call that names what the fixtures do not hold fails with.
function notFound(message: string): ConnectError {
  return new ConnectError(message, Code.NotFound);
}

// ofOrrery answers for a call that names a project: orrery's fixtures answer it, and any other directory is not found.
function ofOrrery(project: string): void {
  if (project !== orrery) {
    throw notFound(`project ${project} has no field in the fixtures`);
  }
}

// forDesign answers a call that names a design with its fixture when the design is the one the fixture is of, and is not
// found otherwise.
function forDesign<Answer>(design: string, held: string, answer: Answer): Answer {
  if (design !== held) {
    throw notFound(`design ${design} has no blueprint record in the fixtures`);
  }
  return answer;
}

// untilAborted resolves once signal aborts, or at once when it has already aborted.
function untilAborted(signal: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    if (signal.aborted) {
      resolve();
    } else {
      signal.addEventListener("abort", () => resolve(), { once: true });
    }
  });
}

export interface MagnumServe {
  // register serves Projects, Field, Blueprints, Designs.Begin and Usage.FieldTotals on router. It is registered after the
  // Usage fake: the router keeps the last handler it is given for a path, so Usage.FieldTotals replaces the unimplemented
  // handler the Usage fake registers for it, and the Usage fake's other methods are left as they are.
  register(router: ConnectRouter): void;
}

// magnumServe returns the Magnum fake, which answers from the fixtures and holds no state of its own.
export function magnumServe(): MagnumServe {
  return {
    register(router) {
      router.service(Projects, {
        list: () => projects,
      });
      router.service(Field, {
        get: ({ project }) => {
          ofOrrery(project);
          return everyday;
        },
        // Watch sends the fixture's events after the sequence number the reader has seen up to, in sequence, then stays open
        // until its call aborts.
        watch: async function* ({ project, afterSeq }, context) {
          ofOrrery(project);
          for (const frame of sinceEvents) {
            if ((frame.event?.seq ?? 0n) > afterSeq) {
              yield frame;
            }
          }
          await untilAborted(context.signal);
        },
        move: () => move,
        moveCluster: () => moveCluster,
        tie: () => tie,
        untie: () => untie,
        nameCluster: () => nameCluster,
        recolourCluster: () => recolourCluster,
        addToCluster: () => addToCluster,
        createDesign: ({ project }) => {
          ofOrrery(project);
          return createDesign;
        },
        putAway: () => putAway,
        bringBack: () => bringBack,
        reorganizeList: ({ project }) => {
          ofOrrery(project);
          return reorganizeList;
        },
        reorganizeAccept: ({ project }) => {
          ofOrrery(project);
          return reorganizeAccept;
        },
        reorganizeSkip: ({ project }) => {
          ofOrrery(project);
          return reorganizeSkip;
        },
        undo: () => undo,
      });
      router.service(Blueprints, {
        get: ({ design }) => {
          const answer = blueprintAnswers.get(design);
          if (!answer) {
            throw notFound(`design ${design} has no blueprint record in the fixtures`);
          }
          return answer;
        },
        language: () => blueprintsLanguage,
        picture: ({ design, hash }) => {
          const answer = forDesign(design, roundNine, blueprintsPicture);
          if (hash !== pictureHash) {
            throw notFound(`picture ${hash} is not in the fixtures`);
          }
          return answer;
        },
        comment: ({ design }) => forDesign(design, roundNine, blueprintsComment),
        resolveStray: ({ design }) => forDesign(design, roundNine, blueprintsResolveStray),
        offer: ({ design, choice }) =>
          design === commonFramePlanet ? planetAnswer(choice) : forDesign(design, hostCapacity, blueprintsOffer),
      });
      router.service(Designs, {
        begin: ({ id }) => forDesign(id, roundNine, designsBegin),
      });
      router.rpc(Usage.method.fieldTotals, ({ project }) => {
        ofOrrery(project);
        return usageFieldTotals;
      });
    },
  };
}
