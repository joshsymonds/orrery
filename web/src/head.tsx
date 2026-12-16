import type { JSX } from "preact";
import { DesktopContext } from "./desktop/context";
import { showBackground } from "./desktop/appearance";
import { useContext, useEffect, useLayoutEffect, useRef, useState } from "preact/hooks";

import type { Conversation } from "./conversation";
import type { HostEntry } from "./gen/orrery/v1/orrery_pb";
import { Icon } from "./glyphs";
import { engineLabel } from "./harness";
import type { Fold } from "./headfold";
import type { HeldMove } from "./held";
import type { Row } from "./rows";
import { ContextMeter, contextFigure, PaneStrip, type StripHost } from "./strip";
import { lastPathElement } from "./titleparts";
import { TitleRow } from "./titlerow";
import type { WorkLinkItem } from "./work";
import { WorkLink } from "./worklink";

// HeadProps is what the conversation's Head draws: the row and its conversation, the strip's host and whether it shows,
// the fold, and what each control does.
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
  fold: Fold;
  narrow: boolean;
  onFind: () => void;
  toolView?: { detailed: boolean; toggle: () => void };
  onHide: () => void;
  onShow: () => void;
  menu: HeadMenu;
  // workLinks is what the middle conversation works on, drawn in the title row after its title as links: the things, and
  // what a link opens. Absent, the head draws no links.
  workLinks?: HeadWorkLinks;
  // sheetKey is the key of the thing the phone's sheet holds under this head. Its work link is lit, and a band of its ground
  // runs under the head. Absent, nothing is lit and no band is drawn.
  sheetKey?: string;
  // sheetMove is the move the sheet under this head carries. While it opens, the band carries it too, and arrives over the
  // state's time (flows 10a); absent, the band carries none.
  sheetMove?: HeldMove;
  // usage is the conversation's usage readout, drawn in the title row after the context meter's place and before Find, open
  // or folded, whether or not the meters are shown. Absent, the title row draws none.
  usage?: JSX.Element;
  // entry is the band's host as the status lists it, and now the page's clock: the band's label says when that host was
  // last heard, offline once the page judges it so, and a band of an offline host draws no meters. Absent, the label names
  // the host alone.
  entry?: HostEntry;
  now?: number;
}

// HeadWorkLinks is what the title row's work links draw: the things the conversation works on, what a link opens, and what
// "+n" calls, which holds the list of all of them.
export interface HeadWorkLinks {
  items: readonly WorkLinkItem[];
  onOpen: (item: WorkLinkItem) => void;
  onAll: () => void;
}

// HeadMenu is what the More menu's items do. openWindow opens the conversation in a window of its own (round 8, D7: it moved
// into More from the title row).
export interface HeadMenu {
  stripsShown: boolean;
  toggleStrips: () => void;
  openWindow: () => void;
  markSeen: () => void;
  rename?: () => void;
  archive: (() => void) | null;
  pin?: () => void;
}

// MenuItem is one item of the More menu: its label and what it runs.
interface MenuItem {
  label: string;
  run: () => void;
}

// moreTip is what More's tip says it holds (round 8, D7: its tip names what it holds).
const moreTip = "Open in a new window, archive, hide the machine";

// Head is a conversation's header (round 8, D7 and D9): its title row, with the work links after the title when given, the
// context, the usage readout when given, and Find and More, each a raised button that says what it is in a word; then the
// machine's band while the head is open. Nothing under the title row names what waits on the owner: that reaches him in the
// chat and on the inbox's row (D9). On the phone the folded head is the title row alone, with no line of asks or badges;
// the host is named after the project only while the machine's band is not drawn, since the band names the machine; Find
// is in More, and Back and More are raised. The phone's More holds Hide the header while the head is open and Show the
// header while it is folded. With a sheetKey, the work link of that thing is lit, and a band of its ground runs under the
// head.
export function Head({
  row,
  conversation,
  title,
  host,
  showStrip,
  onBack,
  onProject,
  note,
  fold,
  narrow,
  onFind,
  toolView,
  onHide,
  onShow,
  menu,
  workLinks,
  sheetKey,
  sheetMove,
  usage,
  entry,
  now,
}: HeadProps): JSX.Element {
  const [menuOpen, setMenuOpen] = useState(false);
  const desktop = useContext(DesktopContext);
  const header = useRef<HTMLElement>(null);
  const paired = desktop?.tab.panes.length === 2;
  // Measure only the status rows. Resizing or new readings can wrap one
  // side without changing the other. Keep the transcripts level.
  useLayoutEffect(() => {
    const row = header.current;
    const pair = row?.closest<HTMLElement>(".dt-view");
    if (!paired || !row || !pair || typeof ResizeObserver === "undefined") return;
    const align = () => {
      const heights = Array.from(pair.querySelectorAll(".dt-head > .title-row"), el => el.getBoundingClientRect().height);
      pair.style.setProperty("--head-height", Math.max(0,...heights) + 1 + "px");
    };
    const observer = new ResizeObserver(align);
    observer.observe(row);
    return () => { observer.disconnect(); pair.style.removeProperty("--head-height"); };
  }, [paired]);
  const actions = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!desktop || !menuOpen) return;
    const outside = (e: Event) => {
      if (!actions.current?.contains(e.target as Node)) setMenuOpen(false);
    };
    const escape = (e: KeyboardEvent) => {
      if (e.key === "Escape") { e.preventDefault(); setMenuOpen(false); }
    };
    document.addEventListener("pointerdown", outside);
    document.addEventListener("keydown", escape);
    return () => {
      document.removeEventListener("pointerdown", outside);
      document.removeEventListener("keydown", escape);
    };
  }, [menuOpen, !!desktop]);
  // choose runs a More menu item and closes the menu.
  const choose = (run: () => void) => {
    setMenuOpen(false);
    run();
  };
  const items: MenuItem[] = [
    ...(desktop ? [{label:"Background", run:() => showBackground(desktop.pane.id)}] : []),
    ...(desktop?.toggleSidebar ? [{label:(desktop.sidebar ? "Hide" : "Show") + " Inbox sidebar", run:desktop.toggleSidebar}] : []),
    ...(desktop?.closePane ? [{label:"Close pane", run:desktop.closePane}] : []),
    { label: "Open in a new window", run: menu.openWindow },
    { label: "Find in this conversation", run: onFind },
    { label: menu.stripsShown ? "Hide the machine" : "Show the machine", run: menu.toggleStrips },
    { label: "Mark seen", run: menu.markSeen },
    ...(menu.rename ? [{ label: "Rename conversation", run: menu.rename }] : []),
    ...(menu.archive === null ? [] : [{ label: "Archive", run: menu.archive }]),
    ...(menu.pin ? [{ label: "Pin beside conversation", run: menu.pin }] : []),
    ...(toolView ? [{ label: toolView.detailed ? "Compact tool activity" : "Detailed tool activity", run: toolView.toggle }] : []),
    ...(narrow && !desktop ? [fold === "open" ? { label: "Hide the header", run: onHide } : { label: "Show the header", run: onShow }] : []),
  ];
  // The machine band is the strip's host and its meters, a row of its own under the title row led by the word machine,
  // drawn with the open header only. The context stays in the title row. An offline row draws its host in its band with
  // the host's words, when it has its entry, whether or not the strip is shown, and its title row says offline.
  const unreachable = row.unreachable === true;
  const expanded = !!desktop || fold === "open";
  const band = unreachable
    ? expanded
      ? <PaneStrip host={{ host: row.host }} band entry={entry} now={now} />
      : null
    : showStrip && expanded && (host !== null || (desktop && !!row.host))
      ? <PaneStrip host={host ?? {host:row.host}} band entry={entry} now={now} />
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
      <WorkLink items={workLinks.items} narrow={narrow} lit={sheetKey} onOpen={workLinks.onOpen} onAll={workLinks.onAll} />
    );
  const more = <>
    <button
      type="button"
      class="btn more"
      aria-label="More"
      title={moreTip}
      aria-expanded={menuOpen}
      onClick={() => setMenuOpen((open) => !open)}
    >
      <Icon name="more" />
      {!desktop && <span>More</span>}
    </button>
    {menuOpen && (
      <div class="head-menu" role="menu">
        {items.map((item) => (
          <button key={item.label} type="button" role="menuitem" onClick={() => choose(item.run)}>
            {item.label}
          </button>
        ))}
      </div>
    )}
  </>;
  if (desktop) {
    const directory = row.project;
    return <div class="convo-head dt-head">
      <header ref={header} class="title-row">
        <b class="dt-name">{title || desktop.tab.label || "Conversation"}</b>
        {directory && <button class="dt-directory" title={directory} onClick={onProject} disabled={!onProject}>{directory}</button>}
        {band}
        {unreachable && <span class="dt-offline">Offline</span>}
        {links}
        {context && figure && <ContextMeter context={context} figure={figure} />}
        {usage}
        <div class="acts" ref={actions}>{more}</div>
      </header>
      {note && <p class="page-note" role="alert">{note}</p>}
    </div>;
  }
  return (
    <div class="convo-head" data-fold={fold}>
      <TitleRow
        crumbs={[
          ...(dirName === "" ? [] : [{ label: dirName, place: true, host: band === null ? host?.host : undefined, onGo: onProject }]),
          ...(narrow && links !== null ? [{ label: links, work: true }] : []),
          { label: title },
        ]}
        onBack={onBack}
        engine={fold === "open" ? engineLabel(row, conversation?.state?.session) : undefined}
        note={note}
        state={unreachable ? "offline" : undefined}
        glyph={unreachable ? "unreachable" : undefined}
      >
        {!narrow && links}
        {context !== undefined && figure !== null && <ContextMeter context={context} figure={figure} />}
        {usage}
        <button type="button" class="btn find" aria-label="Find in this conversation" title="Find in this conversation" onClick={() => onFind()}>
          <Icon name="search" />
          <span>Find</span>
        </button>
        {more}
      </TitleRow>
      {band}
      {sheetKey !== undefined && (
        <div class="head-band" data-move={sheetMove === "open" ? "open" : undefined} aria-hidden="true" />
      )}
    </div>
  );
}
