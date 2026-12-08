import type { JSX } from "preact";

// field draws the field directory's placeholder until its web epic draws the real one. It is a lowercase helper, not a
// component: no story of it is catalogued, and web/src/catalog/coverage.ts reads only uppercase exports as components.
export function field(): JSX.Element {
  return <p data-placeholder="field">field</p>;
}
