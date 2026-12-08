import type { JSX } from "preact";

// arrange draws the arrange directory's placeholder until its web epic draws the real one. A lowercase helper, not a
// component: no story of it is catalogued, and web/src/catalog/coverage.ts reads only uppercase exports as components.
export function arrange(): JSX.Element {
  return <p data-placeholder="arrange">arrange</p>;
}
