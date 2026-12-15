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

export function toolSummary(tool: string, input: string): string {
  if (tool !== "commandExecution") return input;
  const prefix = launcher.exec(input);
  if (!prefix) return input;
  const script = input.slice(prefix[0].length);
  if (/^'[^']*(?:(?:'\\''|'"'"')[^']*)*'$/.test(script)) {
    return script.slice(1, -1).replace(/'\\''|'"'"'/g, "'") || input;
  }
  if (/^"[^"\\$`]+"$/.test(script)) return script.slice(1, -1);
  return /^[\w./:-]+$/.test(script) ? script : input;
}
