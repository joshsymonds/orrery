import { createContext } from "preact";
import { useContext, useId, useLayoutEffect, useMemo, useRef, useState } from "preact/hooks";
import ribbon from "../brand/ribbon.json";
import { overlayOpen, plainEscape } from "../desktop/focus";
import { useCamera } from "./camera";
import { desktopMarkers, type DesktopLayout, eligible, markers } from "./grid";
import { usePlacementSnapshot } from "./places";
import type { FieldChat, FieldProps, Square } from "./types";

const paths = {
  pin: "M9 4h10l-1 2-2 1v5l3 3v1H5l-1-1 3-3V7L6 6V4zM12 16v6",
  arrow: "M4 12h16m-6-6 6 6-6 6",
  chat: "M5 4h14a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H9l-5 4v-4a2 2 0 0 1-1-2V6a2 2 0 0 1 2-2ZM7 9h10m-10 4h6",
  right: "m10 5 7 7-7 7",
  down: "m6 9 6 6 6-6",
  check: "M3 12l6 6L21 6",
  focus: "M3 9V3h6m6 0h6v6m0 6v6h-6m-6 0H3v-6M8 12a4 4 0 1 0 8 0 4 4 0 0 0-8 0Z",
};

export function icon(name: keyof typeof paths, size = 18) {
  return <svg aria-hidden="true" width={size} height={size} viewBox="0 0 24 24" stroke="currentColor"
    stroke-width="2" fill="none" stroke-linecap="round" stroke-linejoin="round"><path d={paths[name]} /></svg>;
}

export function logo() {
  return <svg class="fp-logo" aria-hidden="true" viewBox="0 0 400 400">
    <rect width="400" height="400" rx="92" fill="var(--v-logo)" />
    <svg x="38" y="110" width="324" height="193" viewBox="22 120 316 188" overflow="hidden" fill="none" stroke-width="13.45">
      {ribbon.map(({ stroke, d }) => <path key={stroke} stroke={stroke} d={d} />)}
    </svg>
  </svg>;
}

const badges = [
  "M3 18 12 3l9 15-9-4ZM12 14v7",
  "M20.5 14A9 9 0 0 1 10 3.5 9 9 0 1 0 20.5 14ZM17 3v6m-3-3h6",
  "M3 7 12 2l9 5v10l-9 5-9-5ZM3 7l9 5 9-5M12 12v10M7.5 4.5l9 5",
  "M2 6h15l-3-3m3 3-3 3M22 18H7l3 3m-3-3 3-3M5 11v2m7-2v2m7-2v2",
];
export const colors = ["var(--v-one)", "var(--v-two)", "var(--v-three)", "var(--v-four)"];

export function seal(size: number, badge?: number) {
  return <svg width={size} height={size} viewBox="0 0 44 44" aria-hidden="true">
    <rect x="1" y="2" width="42" height="40" rx="9" fill="var(--v-raised)" stroke="currentColor" stroke-width="2" />
    <g transform="translate(6 6) scale(1.333)" fill="none" stroke="currentColor" stroke-width="2"
      stroke-linecap="round" stroke-linejoin="round">
      <path d="M5 4h14a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2h-8l-5 3v-3H5a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2ZM7 11h.1m3.2-2v4m3.3-6v8m3.3-5v2" />
    </g>
    {badge !== undefined && <g transform="translate(26 26) scale(.8)" stroke-linejoin="round" stroke-linecap="round">
      <circle cx="12" cy="12" r="12" fill="currentColor" stroke="var(--v-raised)" stroke-width="1.5" />
      <path stroke="var(--v-raised)" stroke-width="2.5" fill="none" d={badges[badge % badges.length]} />
    </g>}
  </svg>;
}

function grid(id: string, origin: Square) {
  return <svg class="fp-grid" width="100%" height="100%" aria-hidden="true">
    <defs>
      <pattern id={id} patternUnits="userSpaceOnUse" width="120" height="120"
        patternTransform={`translate(${origin.x} ${origin.y})`}>
        <path d="M15 0v120M0 15h120M45 0v120M0 45h120M75 0v120M0 75h120M105 0v120M0 105h120" />
        <path class="fp-cross" d="M40 45h10M45 40v10" />
      </pattern>
    </defs>
    <rect width="100%" height="100%" fill={`url(#${id})`} />
  </svg>;
}

function chatsPanel(props: FieldProps, places: ReadonlyMap<string, Square>, close: () => void) {
  const drafts = props.drafts ?? [];
  const active = props.chats.filter(c => !c.archived);
  const contacts = active.filter(c => c.director);
  const recent = active.filter(c => !c.director);
  function row(chat: FieldChat, i: number) {
    const status = chat.unavailable || (!chat.sessionId &&
      (chat.director ? "No Director session bound" : "Live-only pane · No durable session"));
    const hint = status || [
      chat.unread && "Unread", chat.activity, chat.draft && "Draft",
      chat.director ? chat.preview : chat.sessionId && places.has(chat.sessionId) ? "On the Field" : "Off the Field",
    ].filter(Boolean).join(" · ");
    return <button type="button" class="fp-row" key={JSON.stringify([chat.id, chat.sessionId])}
      disabled={!eligible(chat)} onClick={() => { close(); props.onOpen(chat); }}>
      {chat.director ? <span style={{ color: colors[i % colors.length] }}>{seal(32, i)}</span> : icon("chat")}
      <span class="fp-caption">{chat.title}<small title={hint}>{hint}</small></span>
      {eligible(chat) && icon("right")}
    </button>;
  }
  return <>
    {drafts.length > 0 && <div class="fp-label">Unsent</div>}
    {drafts.map(d => <button type="button" key={d.id} class="fp-row" disabled={!props.onDraft}
      onClick={() => { close(); props.onDraft?.(d.id); }}>
      {icon("chat")}<span class="fp-caption">{d.title}<small>{d.square ? "On a square" : "Off the Field"}</small></span>
      {icon("right")}
    </button>)}
    {recent.length > 0 && <div class="fp-label">Recent</div>}
    {recent.map(row)}
    {contacts.length > 0 && <div class="fp-label">Directors</div>}
    {contacts.map(row)}
    {!drafts.length && !active.length && <p>No chats here yet. Choose New conversation to start.</p>}
  </>;
}

function status(chat: FieldChat) {
  return [chat.unread && "Unread", chat.director && "Director", chat.activity, chat.draft && "Draft"]
    .filter(Boolean).join(" · ") || (chat.sessionId ? "Conversation" : "Live");
}

function entryKey(chat: FieldChat & { row?: { liveIdentity?: string } }) {
  return JSON.stringify([chat.id, chat.sessionId, !chat.sessionId && chat.row?.liveIdentity]);
}

function Find({ chats, locate }: { chats: readonly FieldChat[]; locate: (chat: FieldChat) => void }) {
  const [query, setQuery] = useState("");
  const needle = query.trim().toLowerCase();
  const matches = chats.filter(chat => !chat.archived &&
    [chat.title, chat.preview, chat.sessionId, chat.id].some(value => value?.toLowerCase().includes(needle)));
  return <>
    <input type="search" aria-label="Find conversation" placeholder="Find conversation" value={query}
      onInput={e => setQuery(e.currentTarget.value)}
      onKeyDown={e => {
        if (e.key !== "Enter" || e.isComposing || e.keyCode === 229 || e.repeat || e.defaultPrevented ||
            e.ctrlKey || e.altKey || e.metaKey || e.shiftKey) return;
        if (matches.length && !matches[0].unavailable) {
          e.preventDefault();
          locate(matches[0]);
        }
      }} />
    <section>
      {matches.map(chat => <button type="button" key={entryKey(chat)} class="fp-row" disabled={!!chat.unavailable}
        onClick={() => locate(chat)}>
        {icon("focus")}
        <span class="fp-caption">{chat.title}<small>{chat.unavailable ||
          [status(chat), chat.preview, chat.sessionId || chat.id].filter(Boolean).join(" · ")}</small></span>
      </button>)}
      {!matches.length && <p>No matching conversations.</p>}
    </section>
  </>;
}

export function Field(props: FieldProps) {
  // Don't carry a menu, gesture or camera across a project or account change.
  return <Board key={JSON.stringify([props.scope, props.project.id, props.desktop?.cameraKey])} {...props} />;
}

// The pane keeps geometry across navigation, without retaining conversation payloads.
export type FieldLayouts = Map<string, DesktopLayout>;
export const PaneLayouts = createContext<FieldLayouts | undefined>(undefined);

function Board(props: FieldProps) {
  const { scope, project, chats, pick, highlight, desktop } = props;
  const inert = props.inert || desktop?.active === false;
  const gridId = useId();
  const { places, state } = usePlacementSnapshot(scope, project.id);
  const { viewport, size, layout, camera, center, handlers, tap, origin, hover } = useCamera(
    desktop?.cameraKey ?? scope, project.id, !!pick, inert,
  );
  const index = useRef<ReturnType<typeof desktopMarkers>>();
  const layouts = useContext(PaneLayouts);
  const saved = layouts?.get(project.id);
  // A remount starts with an empty snapshot while IndexedDB opens.
  const reservations = desktop && state === "loading" && saved ? saved.places : places;
  const points = useMemo(() => desktop ? (index.current = desktopMarkers(chats, reservations, index.current ?? saved))
    : markers(chats, places, layout.width, layout.height), [chats, reservations, layout, !!desktop]);
  useLayoutEffect(() => {
    if (index.current) layouts?.set(project.id, index.current.layout);
  }, [points, layouts, project.id]);
  const [menu, setMenu] = useState<"projects" | "chats" | null>(null);
  const [notice, setNotice] = useState("");
  const [selected, select] = useState(highlight);
  const current = useRef<HTMLButtonElement>(null);
  const closeButton = useRef<HTMLButtonElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const wanted = highlight ? points.entries.get(highlight)?.square : undefined;
  const centered = useRef<string>();
  const focusPending = useRef(false);

  useLayoutEffect(() => {
    setNotice("");
    setMenu(null);
    focusPending.current = false;
  }, [!!pick, inert]);
  useLayoutEffect(() => { select(highlight); }, [highlight]);
  useLayoutEffect(() => {
    if (!highlight) centered.current = undefined;
    if (inert || state === "loading" || !wanted || !size.width || selected !== highlight || centered.current === highlight) return;
    centered.current = highlight;
    focusPending.current = true;
    center({ x: wanted.x + Math.min(95, size.width / 4), y: wanted.y });
  }, [highlight, selected, wanted?.x, wanted?.y, size.width, state, inert]);
  // The destination can be outside the previous viewport.
  useLayoutEffect(() => {
    if (!focusPending.current || !current.current) return;
    current.current.focus({ preventScroll: true });
    focusPending.current = false;
  });

  function close() {
    setMenu(null);
    trigger.current?.focus({ preventScroll: true });
  }
  useLayoutEffect(() => {
    if (inert || (!menu && !pick)) return;
    const search = desktop && menu === "chats" && closeButton.current?.closest("aside")?.querySelector("input");
    (search || closeButton.current)?.focus({ preventScroll: true });
    function escape(e: KeyboardEvent) {
      if (!plainEscape(e) || overlayOpen()) return;
      e.preventDefault();
      e.stopImmediatePropagation();
      if (menu) close();
      else pick?.onCancel();
    }
    document.addEventListener("keydown", escape, true);
    return () => document.removeEventListener("keydown", escape, true);
  }, [menu, pick, inert]);

  // A placement receipt can arrive after Find centered an automatic slot.
  // Follow only that destination, until the user moves the camera.
  const found = useRef<{ key: string; square: Square; camera: Square }>();
  useLayoutEffect(() => {
    const target = found.current;
    if (!target) return;
    const point = selected && points.entries.get(selected);
    if (!point || inert || menu || pick || entryKey(point.chat) !== target.key || target.camera !== camera) {
      found.current = undefined;
    } else if (point.square.x !== target.square.x || point.square.y !== target.square.y) {
      locate(point.chat);
    }
  });

  function locate(chat: FieldChat) {
    const point = points.entries.get(chat.id);
    if (!point || inert) return;
    setMenu(null);
    select(chat.id);
    focusPending.current = true;
    const destination = { x: point.square.x + Math.min(95, size.width / 4), y: point.square.y };
    found.current = { key: entryKey(chat), square: point.square, camera: destination };
    center(destination);
  }

  // Camera and hover updates must not reconcile every search result.
  const find = useMemo(() => <Find chats={chats} locate={locate} />, [chats, points, size.width, inert]);

  function choose(square: Square) {
    if (state !== "ready") {
      setNotice("Can’t check saved squares yet. Try again or start off the Field.");
      return;
    }
    // Missing and archived sessions keep their durable reservations, even
    // when they have no active marker or row to display.
    if (points.occupied(square)) {
      setNotice("Square occupied. Pick another square.");
      return;
    }
    setNotice("");
    if (pick) pick.onChoose(square);
    else props.onNew(square);
  }

  return <div class="fp-board" data-desktop={desktop && true} inert={inert} role="region" aria-label="Field">
    <div class="fp-viewport" ref={viewport} {...inert ? {} : handlers} onClick={e => {
      if (inert) return;
      const square = tap(e);
      if (menu) { close(); return; }
      const button = (e.target as Element).closest("button");
      if (pick && square) choose(square);
      else if (button) {
        if (!square && e.detail !== 0) return;
        const marker = points.entries.get(button.dataset.entry!);
        if (pick) setNotice("Square occupied. Pick another square.");
        else if (marker) props.onOpen(marker.chat);
      } else if (square) choose(square);
    }}>
      {grid(gridId, origin)}
      <div class="fp-world" style={{ transform: `translate(${origin.x}px,${origin.y}px)` }}>
        {!points.entries.size && !pick && <div class="fp-empty">Tap a square to place a conversation here.</div>}
        {hover && <div class="fp-hover" style={{ left: hover.x, top: hover.y }} />}
        {points.visible(origin, size.width, size.height).map(({ chat, square, badge }) => {
          const col = square.x + origin.x;
          const reverse = !desktop && col > size.width - 215 && col > size.width / 2;
          const room = Math.max(65, (reverse ? col : size.width - col) - 45);
          const title = desktop ? status(chat) : chat.director ? "Director · " + chat.title : "Conversation";
          const preview = desktop ? chat.title : chat.preview || chat.title;
          const active = selected === chat.id;
          return <div class="fp-point" key={entryKey(chat)}
            style={{ left: square.x, top: square.y, "--fp-room": room + "px",
              "--fp-tint": badge === undefined ? "var(--v-four)" : colors[badge % colors.length] }}>
            <button type="button" class="fp-node" data-title={desktop && chat.title} data-entry={chat.id}
              data-reverse={reverse} data-highlight={active}
              ref={active ? current : undefined} aria-label={title + " · " + preview}>
              {seal(46, badge)}
              <span class="fp-name"><b>{title}</b><span>{preview}</span></span>
            </button>
          </div>;
        })}
      </div>
    </div>
    {!pick && <>
      <div class="fp-corner fp-left">
        <button type="button" class="fp-project" aria-expanded={menu === "projects"} onClick={e => {
          trigger.current = e.currentTarget;
          setMenu(menu === "projects" ? null : "projects");
        }}>{logo()}<span>{project.name}</span>{icon("down")}</button>
      </div>
      <div class="fp-corner fp-right">
        {(camera.x !== 0 || camera.y !== 0) &&
          <button type="button" aria-label="Recenter Field" title="Recenter Field" onClick={() => {
            center({ x: 0, y: 0 });
            select(undefined);
            setMenu(null);
          }}>{icon("focus", 19)}</button>}
        <button type="button" class="fp-chats" aria-expanded={menu === "chats"} onClick={e => {
          trigger.current = e.currentTarget;
          setMenu(menu === "chats" ? null : "chats");
        }}>{desktop ? icon("focus", 17) : icon("chat", 17)}{desktop ? "Find" : "Chats"}</button>
      </div>
    </>}
    {pick && <div class="fp-pick">Tap an empty square<button type="button" onClick={pick.onCancel}>Cancel</button></div>}
    {notice && <div class="fp-notice" role="status">{notice}</div>}
    {menu && <aside class="fp-panel" data-menu={menu} aria-label={menu === "projects" ? "Projects" : desktop ? "Find" : "Chats"}>
      <header>
        <h2>{menu === "projects" ? "Projects" : desktop ? "Find conversation" : "Chats · " + project.name}</h2>
        <button type="button" aria-label="Close" ref={closeButton} onClick={close}>×</button>
      </header>
      {desktop && menu === "chats" ? find : <section>
        {menu === "projects" ? props.projects.map(p => <button type="button" key={p.id} class="fp-row"
          aria-current={p.id === project.id} onClick={() => { close(); props.onProject(p.id); }}>
          {logo()}<span class="fp-caption">{p.name}</span>{p.id === project.id && icon("check", 20)}
        </button>) : chatsPanel(props, places, close)}
      </section>}
    </aside>}
  </div>;
}
