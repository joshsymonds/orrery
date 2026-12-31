import { validCommand, type Command, type Sender } from "../web/src/desktop/contracts";

export function serviceOrigin(input: string): string {
  const url = new URL(input);
  if (url.pathname !== "/" || url.search || url.hash || url.username || url.password ||
      !(url.protocol === "https:" || (url.protocol === "http:" &&
        ["localhost", "127.0.0.1", "[::1]"].includes(url.hostname)))) {
    throw new Error("Expected a trusted service origin");
  }
  return url.origin;
}

// Validate the destination again in the host. Only hand ordinary web URLs
// to the system browser. In particular, never dispatch a local URI scheme.
export function browserURL(input: unknown): string | null {
  if (typeof input !== "string" || !URL.canParse(input)) return null;
  const url = new URL(input);
  if ((url.protocol !== "http:" && url.protocol !== "https:") || url.username || url.password) return null;
  return url.href;
}

export function allowedResource(service: string, input: string, type: string): boolean {
  if (!URL.canParse(input)) return false;
  const url = new URL(input);
  if (url.protocol === "blob:") return type === "image" && url.origin === service;
  if (url.origin !== service || url.username || url.password ||
      !["http:", "https:"].includes(url.protocol)) return false;
  if (type === "subFrame") return !url.search && ["/diagram.html", "/math.html"].includes(url.pathname);
  if (type === "mainFrame") return url.pathname === "/" && !url.search;
  return ["script", "stylesheet", "image", "font", "xhr", "fetch"].includes(type);
}

// One ledger per document. A request from an old frame cannot become valid
// when another document in the same WebContents completes authentication.
export class Authority {
  private seen = new Set<string>();

  admit(sender: Sender, value: unknown): value is Command {
    if (!validCommand(value, sender) || this.seen.has(value.request)) return false;
    this.seen.add(value.request);
    return true;
  }
}
