import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { test } from "node:test";
import { fileURLToPath } from "node:url";

// The repository root. This file is bundled to web/build/magnum/blueprint/, four directories below it, as it is here.
const repo = fileURLToPath(new URL("../../../../", import.meta.url));
const tokens = JSON.parse(readFileSync(join(repo, "web/visual/system/tokens.json"), "utf8"));
const css = new Map<string, string>(
  [...readFileSync(join(repo, "web/src/tokens.css"), "utf8").matchAll(/(--o-[a-z0-9-]+):\s*([^;]+);/g)].map(
    (m): [string, string] => [m[1], m[2].trim()],
  ),
);

// The blueprint's inks as the wireframe settled them at 445fbc838: blueprint.css:11-12. Each is its token's key, the name
// the sheet gives it and its value.
const INKS: [key: string, name: string, value: string][] = [
  ["ground", "paper", "#0b0d10"],
  ["rule", "rule", "rgba(255, 255, 255, 0.035)"],
  ["today", "today", "#8e8778"],
  ["goal", "goal", "#f6f1e3"],
  ["ghost", "ghost", "#8b8f99"],
  ["red", "red", "#ff5a5a"],
  ["pin", "pin", "#e2c98a"],
  ["dark", "dark", "#0b0d10"],
  ["edge", "edge", "#3a3d47"],
];
// The six pigments in start order, as blueprint.js:21 holds them: azurite, malachite, tyrian, madder, chartreuse, turquoise.
const PIGMENTS = ["#6b9fe6", "#4bb98b", "#a990e6", "#e282ad", "#bcc85c", "#4bbfcd"];

// What tokens.json holds for an ink: a #rrggbb, or the rgba its colour and alpha make.
const jsonValue = (key: string): string => {
  const v = tokens.blueprint[key];
  if (typeof v === "string") return v;
  const [r, g, b] = [1, 3, 5].map((i) => parseInt(v.colour.slice(i, i + 2), 16));
  return `rgba(${r}, ${g}, ${b}, ${v.alpha})`;
};

for (const [key, name, value] of INKS) {
  test(`MagnumSheetSizes: the blueprint ${name} is ${value} in tokens.json and in web/src/tokens.css`, () => {
    assert.equal(jsonValue(key), value, `tokens.json's blueprint.${key}`);
    assert.equal(css.get(`--o-blueprint-${key}`), value, `--o-blueprint-${key} in web/src/tokens.css`);
  });
}

test("MagnumSheetSizes: tokens.json holds the six blueprint pigments, azurite to turquoise, in that order", () => {
  assert.deepEqual(tokens.blueprint.pigment, PIGMENTS);
});

test("MagnumSheetSizes: web/src/tokens.css gives --o-blueprint-pigment-1 to -6 the six pigments in that order, and no seventh", () => {
  assert.deepEqual(
    PIGMENTS.map((_, i) => css.get(`--o-blueprint-pigment-${i + 1}`)),
    PIGMENTS,
  );
  assert.equal(css.has(`--o-blueprint-pigment-${PIGMENTS.length + 1}`), false, "a seventh pigment is defined");
});
