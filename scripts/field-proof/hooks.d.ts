// Read one JSON line from stdin, write one JSON line to stdout.
// Every stage must succeed before the next. Use stderr for diagnostics.
export type Stage =
  | { stage: "open"; base: string; login: string; host: string; dir: string; bindings: Record<"list" | "lists", string> }
  | { stage: "reply"; session: string; text: string; moved: boolean }
  | { stage: "start"; host: string; dir: string; prompt: string; harness: "claude"; model?: string }
  | { stage: "queue"; session: string; text: string }
  | { stage: "interrupt"; session: string }
  | { stage: "close" };

export interface Receipt {
  open: {};
  reply: { watch: string; session: string; promptId: string };
  start: { accepted: string; replayed: string };
  queue: { session: string; promptId: string };
  interrupt: { session: string; texts: string[] };
  close: {};
}
