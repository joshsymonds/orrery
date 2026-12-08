import type { JSX } from "preact";

// hud draws the hud directory's placeholder until its web epic draws the real one. It is a lowercase helper, not a
// component: no story of it is catalogued, and web/src/catalog/coverage.ts reads only uppercase exports as components.
export function hud(): JSX.Element {
  return <p data-placeholder="hud">hud</p>;
}
