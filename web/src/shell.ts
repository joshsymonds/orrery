import { commandPreview } from "./activity.gen.mjs";

export { isShell, transcriptToolName as toolName } from "./activity.gen.mjs";

export function toolSummary(tool: string, input: string, source: "full" | "preview" = "full"): string {
  return commandPreview(tool, input, source === "preview");
}
