import type { JSX } from "preact";

// blueprint draws the blueprint directory's placeholder until its web epic draws the real one. A lowercase helper, not a
// component: no story of it is catalogued, and web/src/catalog/coverage.ts reads only uppercase exports as components.
export function blueprint(): JSX.Element {
  return <p data-placeholder="blueprint">blueprint</p>;
}
