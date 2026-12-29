import accents from "./accents.json";
import marks from "./marks.json";

// Keep the shared palette in persisted index order. Only new tabs and the
// picker use the alternating warm and cool sequence.
const palette = Object.entries(accents).map(([name, accent]) => ({
  name, accent, mark: marks[name as keyof typeof accents],
}));
export const swatches = [0, 2, 4, 1, 3, 6, 5, 7, 8, 9].map(index => palette[index]).filter(Boolean);
export const assignmentOrder = swatches.map(({ accent }) => accent);
const byColor = new Map(palette.map(({ accent, mark }) => [accent, mark]));

export function drawing(accent: string | null) {
  return accent ? byColor.get(accent.toLowerCase()) : undefined;
}

export function Ribbon({ mark }: { mark: typeof palette[number]["mark"] }) {
  return <svg viewBox="0 0 24 24" width="20" height="20" aria-hidden="true" class="tab-ribbon"
    fill="none" stroke="currentColor" stroke-width="2.65" stroke-linejoin="round">
    <path d={mark.path} />
  </svg>;
}
