import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import test from "node:test";

test("web activity is compiled from the current Android presentation source", () => {
  const file = "../../android/app/src/main/kotlin/io/github/joshsymonds/orrery/ui/ActivityPresentation.kt";
  const hash = createHash("sha256").update(readFileSync(new URL(file, import.meta.url))).digest("hex");
  for (const suffix of ["mjs", "d.mts"]) {
    const source = readFileSync(new URL(`../src/activity.gen.${suffix}`, import.meta.url), "utf8");
    assert.ok(source.split("\n", 1)[0].includes(hash), "regenerate with scripts/in-devenv -c scripts/activity-js.sh");
  }
});
