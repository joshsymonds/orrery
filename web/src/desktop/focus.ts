import { ownsRow } from "./restore";
import type { BoxOpen } from "../keymap";
import type { Row } from "../rows";
import type { ViewContext } from "./context";

export interface ComposerOwner {
  window: string;
  tab: string;
  pane: string;
  selection: number;
}
export interface Composer {
  owner: ComposerOwner;
  input: HTMLTextAreaElement;
  writable: boolean;
  interrupt(): Promise<void>;
}
export type RegisterComposer = (composer: Composer) => () => void;

// A retained App can still receive streams and document events after deselection.
export function selectedOwner(view: ViewContext): ComposerOwner | null {
  const { owner, bridge, window, tab, pane } = view;
  return owner && owner.window === bridge.scope.window && owner.window === window.id &&
    owner.tab === window.selected && owner.tab === tab.id &&
    owner.pane === tab.selectedPane && owner.pane === pane.id ? owner : null;
}

export function readyReader(view: ViewContext, row: Row | null): boolean {
  const { target, availability } = view.pane;
  if (availability !== "ready") return false;
  if (target.kind === "session") return row?.kind === "session" && row.id === target.session;
  if (target.kind === "pane") return row?.kind === "pane" && row.host === target.host && row.id === target.pane && ownsRow(view, row);
  return true;
}

export function visible(element: Element): boolean {
  if (element.hasAttribute("popover") && !element.matches(":popover-open")) return false;
  return element.isConnected && !element.closest('[hidden], [inert], [aria-hidden="true"]');
}

export function writable(input: Element): boolean {
  return visible(input) && input.matches("textarea:not(:disabled):not([readonly])");
}

export function overlayOpen(except?: string): boolean {
  return Array.from(document.querySelectorAll('[role="dialog"]:not(.pfly), [role="menu"], dialog[open]'))
    .some(element => (!except || !element.matches(except)) && visible(element));
}

export function plainEscape(event: KeyboardEvent): boolean {
  return event.key === "Escape" && !event.defaultPrevented && !event.repeat && !event.isComposing &&
    event.keyCode !== 229 && !event.ctrlKey && !event.metaKey && !event.altKey && !event.shiftKey;
}

// Keep an intent until the selected reader supplies a writable ref. Once
// consumed or cancelled, replacing the ref during refresh cannot rearm it.
export class ReaderFocus {
  private focused = new WeakMap<HTMLTextAreaElement, string>();
  private selection = "";
  private pending = false;
  private opening: BoxOpen | null = null;

  cancel = () => {
    this.pending = false;
  };

  update(owner: ComposerOwner | "browser" | null, reader: string | null, opening: BoxOpen | null,
    input: HTMLTextAreaElement | undefined, blocked: boolean) {
    const identity = owner && owner !== "browser"
      ? [owner.window, owner.tab, owner.pane, owner.selection] : owner;
    const selection = owner && reader !== null ? JSON.stringify([identity, reader]) : "";
    const explicit = opening && opening !== this.opening;
    this.opening = opening;
    if (selection !== this.selection || explicit) {
      this.selection = selection;
      this.pending = selection !== "";
    }
    if (this.pending && (blocked || overlayOpen())) this.cancel();
    if (!this.pending || !input || !writable(input)) return;
    this.cancel();
    input.focus({ preventScroll: true });
    // A retained composer already has its own caret, selection direction and
    // scroll offset. Only position a newly opened conversation at the end.
    if ((!explicit || owner !== "browser") && reader !== null && this.focused.get(input) === reader) return;
    if (reader !== null) this.focused.set(input, reader);
    input.setSelectionRange(input.value.length, input.value.length);
    input.scrollTop = input.scrollHeight;
  }
}
