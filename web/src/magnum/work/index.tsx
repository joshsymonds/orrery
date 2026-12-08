import type { JSX } from "preact";

// work draws the work directory's placeholder until its web epic draws the real one. It is a lowercase helper, not a
// component: no story of it is catalogued, and web/src/catalog/coverage.ts reads only uppercase exports as components.
export function work(): JSX.Element {
  return <p data-placeholder="work">work</p>;
}
