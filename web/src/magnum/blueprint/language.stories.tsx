// The story of BlueprintLanguage: the whole blueprint language as the fixtures hold it, every section's entries with their swatches
// and the worked example, read through the fixture transport.

import { createClient } from "@connectrpc/connect";

import type { Stories } from "../../catalog/story";
import { createFixtureTransport } from "../../fixtures/transport";
import { Blueprints } from "../../gen/orrery/v1/blueprints_pb";
import { BlueprintLanguage as Language } from "./language";

const blueprints = createClient(Blueprints, createFixtureTransport().transport);

export const BlueprintLanguage: Stories = {
  // all-sections is the language whole: each section's entries with their names, texts and swatches, then the worked example.
  "all-sections": () => <Language blueprints={blueprints} />,
};
