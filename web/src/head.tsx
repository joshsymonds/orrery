import type { JSX } from "preact";
import { useState } from "preact/hooks";

import type { Badge } from "./asks";
import { CompactHead } from "./compacthead";
import type { Conversation } from "./conversation";
import type { Fold } from "./headfold";
import { HostLabel } from "./hostlabel";
import type { Row } from "./rows";
import { ContextMeter, contextFigure, PaneStrip, type StripHost } from "./strip";
import { lastPathElement } from "./titleparts";
import { TitleRow } from "./titlerow";
import type { WorkLinkItem } from "./work";
import { WorkLink } from "./worklink";

// HeadProps is what the conversation's Head draws: the row and its conversation, the strip's host and whether it shows,
// the asks, the folded line's badges, the fold, and what each control does.
export interface HeadProps {
  row: Row;
  conversation: Conversation | null;
  title: string;
  host: StripHost | null;
  showStrip: boolean;
  // onBack, when given, draws the title row's back button: the phone's way back to the inbox, or a pinned column's close.
  // At the desk the inbox is beside the conversation, so the cursor's column draws none.
  onBack?: () => void;
  // onProject opens the project's page from the project's name, the title row's first crumb. Absent, the name is a label.
  onProject?: () => void;
  note: string;
  askingWords: string;
  badges: readonly Badge[];
  fold: Fold;
  narrow: boolean;
  onFind: () => void;
  onHide: () => void;
  onShow: () => void;
  menu: HeadMenu;
  // workLinks is what the middle conversation works on, drawn in the title row after its title as links: the things, and
  // what a link opens. Absent, the head draws no links.
  workLinks?: HeadWorkLinks;
  // sheetKey is the key of the thing the phone's sheet holds under this head. Its work link is lit, and a band of its ground
  // runs under the head. Absent, nothing is lit and no band is drawn.
  sheetKey?: string;
  // usage is the conversation's usage readout, drawn in the title row after the context meter's place and before Find, open
  // or folded, whether or not the meters are shown. Absent, the title row draws none.
  usage?: JSX.Element;
}

// HeadWorkLinks is what the title row's work links draw: the things the conversation works on, and what a link opens.
export interface HeadWorkLinks {
  items: readonly WorkLinkItem[];
  onOpen: (item: WorkLinkItem) => void;
}

// HeadMenu is what the More menu's items do.
export interface HeadMenu {
  stripsShown: boolean;
  toggleStrips: () => void;
  markSeen: () => void;
  archive: (() => void) | null;
  keys: () => void;
}

// MenuItem is one item of the More menu: its label, the key listed beside it when it has one, and what it runs.
interface MenuItem {
  label: string;
  shortcut?: string;
  run: () => void;
}

// Head is a conversation's header: its title row, with the work links after the title when given, the context, the usage
// readout when given, the find control and the More menu, then the machine band when open, or the one folded line when
// folded. Nothing under the title row names what waits on the owner: that reaches him in the chat and on the inbox's row
// (round 8, D9). The Hide the header item is drawn only in the narrow layout. With a sheetKey, the work link of that thing
// is lit, and a band of its ground runs under the head.
export function Head({
  row,
  conversation,
  title,
  host,
  showStrip,
  onBack,
  onProject,
  note,
  askingWords,
  badges,
  fold,
  narrow,
  onFind,
  onHide,
  onShow,
  menu,
  workLinks,
  sheetKey,
  usage,
}: HeadProps): JSX.Element {
  const [menuOpen, setMenuOpen] = useState(false);
  // choose runs a More menu item and closes the menu.
  const choose = (run: () => void) => {
    setMenuOpen(false);
    run();
  };
  const items: MenuItem[] = [
    { label: "Find in this conversation", shortcut: "/", run: onFind },
    { label: menu.stripsShown ? "Hide the meters" : "Show the meters", shortcut: "m", run: menu.toggleStrips },
    { label: "Mark seen", shortcut: "x", run: menu.markSeen },
    ...(menu.archive === null ? [] : [{ label: "Archive", run: menu.archive }]),
    { label: "Keys", shortcut: "?", run: menu.keys },
    ...(narrow ? [{ label: "Hide the header", run: onHide }] : []),
  ];
  // The machine band is the strip's host, a row of its own under the title row, drawn with the open header only. The
  // context stays in the title row.
  // A row whose host does not answer draws its host down in its band, whether or not the strip is shown.
  const unreachable = row.unreachable === true;
  const band = unreachable
    ? fold === "open"
      ? <div class="pane-strip machine-band"><span class="pane-strip-host"><HostLabel name={row.host} down /></span></div>
      : null
    : showStrip && fold === "open" && host !== null
      ? <PaneStrip host={host} band />
      : null;
  const dirName = lastPathElement(row.project);
  // The context is the conversation's, so it sits in the title row before Find and More, open or folded. The phone
  // layout draws it bare.
  const context = conversation?.state?.context;
  const figure = showStrip && context !== undefined ? contextFigure(context) : null;
  // The work links follow the title at the desk. On the phone they stand on the crumbs' first line, after the project's
  // name, so the title keeps its own line and the commands keep their room (round 8, the phone's subject-epic).
  const links =
    workLinks === undefined ? null : (
      <WorkLink items={workLinks.items} narrow={narrow} lit={sheetKey} onOpen={workLinks.onOpen} />
    );
  return (
    <div class="convo-head" data-fold={fold}>
      <TitleRow
        crumbs={[
          ...(dirName === "" ? [] : [{ label: dirName, place: true, host: host?.host, onGo: onProject }]),
          ...(narrow && links !== null ? [{ label: links, work: true }] : []),
          { label: title },
        ]}
        onBack={onBack}
        note={note}
        state={unreachable ? "unreachable" : undefined}
        glyph={unreachable ? "unreachable" : undefined}
      >
        {!narrow && links}
        {context !== undefined && figure !== null && <ContextMeter context={context} figure={figure} />}
        {usage}
        <button type="button" class="icon find" aria-label="Find in this conversation" title="Find  /" onClick={() => onFind()}>
          <svg width="16" height="16" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M7 3a4 4 0 1 0 0 8 4 4 0 0 0 0-8zM10 10l3.5 3.5" /></svg>
        </button>
        <button
          type="button"
          class="icon more"
          aria-label="More"
          title="Archive, hide meters, keys"
          aria-expanded={menuOpen}
          onClick={() => setMenuOpen((open) => !open)}
        >
          <svg width="16" height="16" viewBox="0 0 16 16" fill="currentColor" aria-hidden="true"><path d="M3.5 6.9a1.1 1.1 0 1 0 0 2.2 1.1 1.1 0 0 0 0-2.2zM8 6.9a1.1 1.1 0 1 0 0 2.2 1.1 1.1 0 0 0 0-2.2zM12.5 6.9a1.1 1.1 0 1 0 0 2.2 1.1 1.1 0 0 0 0-2.2z" /></svg>
        </button>
        {menuOpen && (
          <div class="head-menu" role="menu">
            {items.map((item) => (
              <button key={item.label} type="button" role="menuitem" onClick={() => choose(item.run)}>
                {item.label}
                {item.shortcut !== undefined && <kbd>{item.shortcut}</kbd>}
              </button>
            ))}
          </div>
        )}
      </TitleRow>
      {band}
      {fold !== "open" && <CompactHead asking={askingWords} badges={badges} onOpen={onShow} />}
      {sheetKey !== undefined && <div class="head-band" aria-hidden="true" />}
    </div>
  );
}
