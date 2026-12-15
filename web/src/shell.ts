// Both drivers report shell calls. Keep the wire names and invocation intact for
// search, permission prompts and expansion. Only the compact labels change.
export function isShell(tool: string): boolean {
  return tool === "Bash" || tool === "commandExecution";
}

export function toolName(tool: string): string {
  return isShell(tool) ? "Shell" : tool;
}

// Codex quotes the script as a single shell word. Only peel a recognizable
// launcher and a single literal argument. Never evaluate the command, or
// drop trailing arguments, redirections or a second command.
const launcher = /^(?:\/[^\s'"]+\/)?(?:ba|da|z|k)?sh\s+-(?:l?c|cl)\s+/;

// A Codex argument can alternate between single- and double-quoted fragments.
// Decode one layer of literal quoting, leaving the inner script untouched.
// Activity and dock previews may stop in the middle of a quoted fragment.
export function toolSummary(tool: string, input: string, source: "full" | "preview" = "full"): string {
  if (tool !== "commandExecution") return input;
  const prefix = launcher.exec(input);
  if (!prefix) return input;
  const script = input.slice(prefix[0].length);
  let quote = "";
  let command = "";
  for (let i = 0; i < script.length; i++) {
    const ch = script[i];
    if (ch === quote) {
      quote = "";
    } else if (!quote && (ch === "'" || ch === '"')) {
      quote = ch;
    } else if (quote === "'") {
      command += ch;
    } else if (ch === "\\") {
      const next = script[++i];
      if (next === undefined) return source === "preview" && command ? command + "…" : input;
      if (next === "\n") continue;
      // Inside double quotes a backslash before an ordinary letter stays literal.
      if (quote && !['"', "\\", "$", "`"].includes(next)) command += "\\";
      command += next;
    } else if (quote ? ch === "$" || ch === "`" : !/[\w./:-]/.test(ch)) {
      return input;
    } else {
      command += ch;
    }
  }
  if (!command) return input;
  if (quote) return source === "preview" ? command + "…" : input;
  return command;
}
