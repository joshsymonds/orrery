import type { ComponentChildren } from "preact";

// SidePanel draws one opened thing as a card beside the conversation. Its top edge takes the tone of the thing it opened
// from, and its controls are Open in a new window and Close. The Usage panel opens in it. A running thing opens as a held
// card (round 8, D11), not here.
export function SidePanel({
  label,
  tone,
  href,
  onClose,
  children,
}: {
  label: string;
  tone: string;
  href: string;
  onClose: () => void;
  children?: ComponentChildren;
}) {
  return (
    <aside class="page side rpanel" aria-label={label}>
      <div class={`rcard ${tone}`}>
        <div class="panel-ctl">
          <a href={href} target="_blank" rel="noopener" aria-label="Open in a new window" title="Open in a new window">
            ↗
          </a>
          <button type="button" aria-label="Close the panel" title="Close  ]" onClick={onClose}>
            ×
          </button>
        </div>
        {children}
      </div>
    </aside>
  );
}
