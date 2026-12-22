// Only the starter offers a default. A session names what ran, including harnesses a newer server may report.
export const harnesses = [
  { id: "claude", name: "Claude Code" },
  { id: "codex", name: "Codex" },
  { id: "antigravity", name: "Google Antigravity" },
  { id: "muse", name: "Meta Muse Code" },
];

type Engine = { harness?: string; model?: string };

export function engineLabel(record: Engine, live?: Engine): string {
  const harness = live?.harness || record.harness;
  const name = harnesses.find((item) => item.id === harness)?.name ?? harness;
  return [name, live?.model || record.model].filter(Boolean).join(" · ");
}
