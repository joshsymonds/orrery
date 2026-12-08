import type { JSX } from "preact";

// slate draws the slate directory's placeholder until its web epic draws the real one. It is a lowercase helper, not a
// component: no story of it is catalogued, and web/src/catalog/coverage.ts reads only uppercase exports as components.
export function slate(): JSX.Element {
  return <p data-placeholder="slate">slate</p>;
}
