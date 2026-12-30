import type { ComponentChildren } from "preact";
import { memo } from "preact/compat";
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "preact/hooks";
import { App } from "./app";
import { DesktopContext, type AppInputs, type DesktopSession } from "./desktop/context";
import { plainEscape, visible } from "./desktop/focus";
import { selectedPane } from "./desktop/tabs";
import { renderWorkspace } from "./desktop/workspace";
import { Field, placeSession, useFieldPlaces, type FieldChat, type Square } from "./field";
import { checkout, fieldInventory, rowCheckout, type Home } from "./fieldprojects";
import { subjects } from "./fieldsubjects";
import { fieldReading } from "./fieldreading";
import { resolveProject, useConversationModels } from "./fieldservices";
import { FieldStarter, useFieldStarts, type FieldStart } from "./fieldstarter";
import { FieldStrip, useFieldTabs, type FieldDesktop } from "./fieldtabs";
import type { HostStatusResponse } from "./gen/vada/v1/vada_pb";
import { liveHosts } from "./hostreach";
import { colors, icon, logo, seal } from "./field/field";
import { replyAuthor } from "./reply";
import { watchPresence } from "./seen";
import { viewingOf } from "./presence";
import type { Row } from "./rows";
import { startedSession, useStartedSessions } from "./started";

function recall(key: string) {
  try { return window.sessionStorage.getItem(key); } catch { return null; }
}
function remember(key: string, value: string) {
  try { window.sessionStorage.setItem(key, value); } catch { /* Optional navigation state. */ }
}

export function renderClient(app: AppInputs, session?: DesktopSession) {
  return <Client app={app} session={session} />;
}

// Keep the original Inbox mounted. Its cursor, open panels, scroll and
// in-flight work belong to that page even when Field owns the keyboard.
function Client({app,session}: {app: AppInputs; session?: DesktopSession}) {
  const key = "vada.field.mode." + (session?.bridge.scope.window ?? "browser");
  const [enabled, enable] = useState(() => recall(key) === "field");
  const [source, setSource] = useState<Home>();
  const leave = () => { remember(key,"inbox"); enable(false); };
  const legacy = {...app, suspended:enabled, onField:(row: Row | null) => {
    setSource(row ? rowCheckout(row) : undefined);
    remember(key,"field");
    enable(true);
  }};
  const draw = (desktop?: FieldDesktop) =>
    <Access app={app} desktop={desktop} source={source} leave={leave} />;
  if (session) return renderWorkspace(legacy, session, enabled ? draw : undefined);
  return <><App {...legacy} />{enabled && draw()}</>;
}

interface Inputs {
  app: AppInputs;
  desktop?: FieldDesktop;
  source?: Home;
  leave(): void;
}

function Access(props: Inputs) {
  const {app,leave,desktop} = props;
  const [origin] = useState(desktop?.window.selected);
  const returnToInbox = () => {
    if (!desktop || !desktop.window.tabs.length) return leave();
    const inboxes = desktop.window.tabs.filter(t => selectedPane(t).target.kind === "inbox");
    const inbox = inboxes.find(t => t.id === origin) ?? inboxes[0];
    if (!inbox) void desktop.controls.open({kind:"inbox"},"here").then(leave);
    else void desktop.controls.edit(win => {
      if (win.tabs.some(t => t.id === inbox.id)) win.selected = inbox.id;
    }).then(leave);
  };
  const [status, setStatus] = useState<HostStatusResponse | null>();
  const [attempt,retry] = useState(0);
  // A failed ordinary poll must not undo a previously observed owner switch.
  const lastOwner = useRef<string>();
  if (app.host) lastOwner.current = app.host.ownerScope;
  const owner = lastOwner.current;
  const reachable = JSON.stringify(liveHosts(app.host ?? null,app.now).sort());
  useEffect(() => {
    const refresh = () => retry(attempt => attempt + 1);
    window.addEventListener("online",refresh);
    return () => window.removeEventListener("online",refresh);
  }, []);
  useEffect(() => {
    const request = new AbortController();
    const {signal} = request;
    void app.clients.host.status({includeFolders:true,includeCheckouts:true},{signal}).then(
      result => { if (!signal.aborted) setStatus(result); },
      () => { if (!signal.aborted) setStatus(null); },
    );
    return () => request.abort();
  }, [app.clients,owner,attempt,reachable]);
  const root = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const vp = window.visualViewport;
    if (!vp) return;
    const measure = () => {
      if (!root.current || vp.scale !== 1) return;
      root.current.style.height = vp.height+"px";
      root.current.style.top = vp.offsetTop+"px";
    };
    measure();
    vp.addEventListener("resize",measure);
    vp.addEventListener("scroll",measure);
    return () => {
      vp.removeEventListener("resize",measure);
      vp.removeEventListener("scroll",measure);
    };
  }, []);
  const scope = status?.ownerScope && (owner === undefined || owner === status.ownerScope)
    ? JSON.stringify([status.ownerScope, desktop?.window.id ? window.vadaDesktop?.scope.profile : null]) : "";
  useLayoutEffect(() => {
    if (!scope) app.onViewing?.(viewingOf(null));
  }, [scope]);
  return <div class="field-workspace" ref={root}>
    {scope && status ? <Workspace {...props} key={scope} scope={scope} status={status} returnToInbox={returnToInbox} refresh={() => retry(n => n+1)} /> :
      <div class="fw-error" role="status">
        {status === undefined ? "Opening Field…" : <>Could not load Field for this account.
          <button onClick={() => retry(n => n+1)}>Retry</button></>}
        <button onClick={returnToInbox}>Inbox</button>
      </div>}
  </div>;
}

function mappedRepository(project: string): string {
  try {
    const parts = JSON.parse(project);
    if (parts[0] === "repository" && typeof parts[1] === "string") return parts[1];
  } catch { /* A damaged local entry cannot identify a mapped checkout. */ }
  return "";
}

function homeKey(scope: string, id: string) {
  return "vada.field.home."+JSON.stringify([scope,id]);
}
function loadHomes(scope: string, rows: Row[]) {
  const homes = new Map<string,Home>();
  const pending = new Map<string,Square>();
  for (const row of rows) {
    if (!row.archiveId) continue;
    try {
      const target = JSON.parse(window.localStorage.getItem(homeKey(scope,row.archiveId)) ?? "null");
      if (typeof target?.host === "string" && typeof target.repositoryId === "string" &&
          typeof target.dir === "string" && target.dir.startsWith("/")) {
        homes.set(row.archiveId,checkout(target));
        if (Number.isSafeInteger(target.square?.x) && Number.isSafeInteger(target.square?.y)) {
          pending.set(row.archiveId,target.square);
        }
      }
    } catch { /* Resolve from the current list. */ }
  }
  return {homes,pending};
}

function overlay() {
  return Array.from(document.querySelectorAll(
    '[role="dialog"]:not([aria-label="Start a session"]), [role="menu"], dialog[open], .fp-panel',
  )).some(visible);
}

// Keep the mounted Dock and backscroll. As in desktop/retained, hidden
// readers receive the pause transition, then catch up on selection.
const RetainedReader = memo(({draw}: {
  active: boolean;
  clients: AppInputs["clients"];
  draw(): ComponentChildren;
}) => <>{draw()}</>, (previous,next) =>
  !previous.active && !next.active && previous.clients === next.clients);

type Catalog = ReturnType<typeof useConversationModels>;

// Keep one discovery request per machine while its drafts remain open.
// Tab changes must not restart a slow provider or mix two hosts' choices.
function HostCatalog({clients,host,publish}: {
  clients: AppInputs["clients"];
  host: string;
  publish(catalog: Catalog): void;
}) {
  const catalog = useConversationModels(clients,host);
  useLayoutEffect(() => {
    publish(catalog);
  }, [catalog.loading,catalog.failed,catalog.host,catalog.loading ? undefined : catalog.groups]);
  return null;
}

type PickMode = { tab: string; project: string; session?: string };
function Workspace({app,desktop,source,leave,scope,status,refresh,returnToInbox}: Inputs & {returnToInbox():void; scope: string; status: HostStatusResponse; refresh():void}) {
  const [windowId] = useState(() => {
    if (desktop) return desktop.window.id;
    const id = recall("vada.field.window") || crypto.randomUUID();
    remember("vada.field.window",id);
    return id;
  });
  const localScope = JSON.stringify([scope,windowId]);
  const {clients,now} = app;
  // Opening a marker or selecting a tab precedes mounting its reader.
  const activity = useRef<ReturnType<typeof watchPresence>>();
  useLayoutEffect(() => {
    activity.current = watchPresence(app.seenWindow ?? window, () => {}, app.seenClock);
    return () => activity.current?.stop();
  }, [app.seenWindow,app.seenClock]);
  const [seen, setSeen] = useState(new Map<string,number>());
  const rows = useMemo(() => app.rows.map(row => {
    const mark = seen.get(row.archiveId);
    return mark !== undefined && row.unseen && row.changed <= mark ? {...row,unseen:false} : row;
  }), [app.rows,seen]);
  const local = useStartedSessions(rows);
  const homeKeyForWindow = "vada.field.active."+localScope;
  const [chosen,choose] = useState<Home | undefined>(() => {
    if (source && recall(homeKeyForWindow+".from") !== JSON.stringify(source)) return source;
    try {
      const saved = JSON.parse(recall(homeKeyForWindow) ?? "null");
      if (typeof saved?.host === "string" && typeof saved.repositoryId === "string" &&
          typeof saved.dir === "string" && saved.dir.startsWith("/")) return checkout(saved);
    } catch { /* Use a current project. */ }
  });
  const hosts = liveHosts(app.host ?? status,now);
  // Reachability can change before checkout discovery catches up. Keep the
  // selected home even if its path is missing or now maps to another project.
  const unlisted = useMemo(() => {
    if (!chosen) return;
    const host = status.hosts.find(h => h.name === chosen.host);
    if (!host?.checkouts.some(c => c.dir === chosen.dir && c.repositoryId === chosen.repositoryId)) return chosen;
  }, [chosen,status]);
  const {homes,pending} = useMemo(() => loadHomes(scope,local.rows),[scope,local.rows]);
  const inventory = useMemo(() => fieldInventory(
    status.hosts.flatMap(host => host.checkouts.map(c => ({host:host.name,dir:c.dir,repositoryId:c.repositoryId}))),
    local.rows,homes,unlisted), [local.rows,status,homes,unlisted]);
  const {projects,sessions} = inventory;
  const bindings = useMemo(() => subjects(scope,!!desktop),[scope,!!desktop]);
  const tabs = useFieldTabs(localScope,local.rows,desktop,{onInbox:leave,blocked:overlay,onCopy:bindings.onCopy});
  const [notice,notify] = useState("");
  const [pick,setPick] = useState<PickMode>();
  const [highlight,show] = useState<string>();
  const [projectMenu,menu] = useState(false);
  const [invalid, invalidate] = useState<{id:string; rows:Row[]}>();
  const [sheet,resize] = useState(() => window.matchMedia("(max-width: 760px)").matches);
  useLayoutEffect(() => {
    const media = window.matchMedia("(max-width: 760px)");
    const update = () => resize(media.matches);
    media.addEventListener("change",update);
    return () => media.removeEventListener("change",update);
  }, []);
  const saveHome = (id: string, target: Home, square?: Square) => {
    try { window.localStorage.setItem(homeKey(scope,id),JSON.stringify({...target,square})); }
    catch { notify("Could not save the project on this device."); }
  };
  async function place(id: string, project: string, square: Square) {
    const result = await placeSession(scope,project,{projectId:project,sessionId:id},square);
    if (result === "occupied") notify("That square is taken. Open the chat and choose another square.");
    else if (result !== "placed") notify("Could not save this square. The conversation is still in Chats.");
    return result === "placed";
  }
  // Record the square synchronously with its home before opening IndexedDB.
  // Replaying the same claim is idempotent and never moves a saved marker.
  const claiming = useRef(new Set<string>());
  function claim(id: string, home: Home, square: Square) {
    if (claiming.current.has(id)) return;
    claiming.current.add(id);
    void place(id,home.id,square).then(() => {
      claiming.current.delete(id);
      saveHome(id,home);
    });
  }
  useEffect(() => {
    for (const [id,square] of pending) {
      const entry = sessions.get(id);
      if (entry && !entry.row.directorDesigns?.length) claim(id,entry.home,square);
    }
  }, [pending]);
  function confirmed(start: FieldStart, edited: boolean) {
    const {id,host,dir,prompt,model,harness,project,square} = start;
    // A newly selected destination might not have had a listed conversation.
    const repositoryId = start.expectedRepositoryId ?? mappedRepository(project);
    const row = app.rows.find(row => row.kind === "session" && row.id === id) ??
      {...startedSession(id,now),host,project:dir,label:prompt.trim().slice(0,512).split("\n")[0],repositoryId,model,harness};
    const home = checkout({host,dir,repositoryId});
    saveHome(id,home,square);
    local.add(row);
    if (square) claim(id,home,square);
    tabs.started(start.key,row,edited);
    if (edited) notify("Started the original question. Your edits are still in the draft.");
    app.onRetry?.();
  }
  const storage = useMemo(() => {
    try { return desktop ? window.localStorage : window.sessionStorage; }
    catch { return null; }
  }, [!!desktop]);
  const starts = useFieldStarts(clients,localScope,confirmed,storage);
  useLayoutEffect(() => {
    starts.reconcile(app.rows.filter(r => r.kind === "session" && r.archiveKind === "headless").map(r => r.id));
  }, [app.rows,starts]);
  const [catalogs,setCatalogs] = useState(new Map<string,Catalog>());
  const requestedHosts = new Set([...starts.entries()].map(([,d]) => d.host).filter(host => hosts.includes(host)));
  const selected = tabs.items.find(item => item.id === tabs.selected);
  const draft = selected?.kind === "draft" ? starts.get(selected.id) : undefined;
  const thread = selected?.session ? sessions.get(selected.session) : undefined;
  const browsing = !selected || !!pick;
  useLayoutEffect(() => {
    if (source) remember(homeKeyForWindow+".from",JSON.stringify(source));
  },[source,homeKeyForWindow]);
  const requested = draft?.project ?? thread?.home.id ?? chosen?.id;
  const project = projects.get(requested ?? "") ?? (!selected ? [...projects.values()][0] : undefined);
  const targets = project?.targets ?? [];
  // A remapped choice is only a prefill. Starter resolves it again and asks
  // for a project decision. Never silently select another checkout instead.
  const target = targets.find(t => t.host === thread?.row.host && t.dir === thread.row.project) ??
    targets.find(t => t.host === draft?.origin.host && t.dir === draft.origin.dir) ??
    targets.find(t => t.host === chosen?.host && t.dir === chosen.dir) ??
    (chosen && chosen.id === project?.id ? chosen : targets[0]);
  const targetIndex = targets.indexOf(target);
  useLayoutEffect(() => {
    if (!target) return;
    if (target.id !== chosen?.id || target.host !== chosen.host || target.dir !== chosen.dir) choose(target);
    remember(homeKeyForWindow,JSON.stringify(target));
  }, [target]);
  const places = useFieldPlaces(scope,project?.id ?? "");
  const badges = useMemo(() => {
    const indexes = new Map<FieldChat,number>();
    for (const p of projects.values()) {
      let index = 0;
      for (const c of p.chats) if (c.director) indexes.set(c,index++);
    }
    return indexes;
  }, [projects]);
  const byTab = new Map<string,FieldChat>();
  for (const item of tabs.items) {
    if (!item.session || (invalid?.id === item.session && invalid.rows === app.rows)) continue;
    const entry = sessions.get(item.session);
    const subject = entry && bindings.resolve(item.id,entry.choices);
    if (subject) byTab.set(item.id,subject);
  }
  const chat = selected && byTab.get(selected.id);
  const hasMarker = !!chat?.director || (!!chat?.sessionId && places.has(chat.sessionId));
  const open = (chat: FieldChat) => {
    const id = chat.sessionId;
    const found = id && sessions.get(id);
    if (!found || !id || chat.unavailable) return;
    if (!homes.has(id)) saveHome(id,found.home);
    const copy = tabs.open(found.row);
    if (copy) bindings.bind(copy,chat.id);
  };
  const switchTo = (id: string) => {
    choose(projects.get(id)?.targets[0]);
    menu(false);
    show(undefined);
    tabs.select(null);
  };
  function start(square?: Square) {
    if (!target || !project) {
      tabs.select(null);
      notify("Choose an available project before starting.");
      return;
    }
    const id = crypto.randomUUID();
    starts.open(id,{project:project.id,name:project.name,host:target.host,dir:target.dir},square);
    tabs.draft(id,project.name);
  }
  useLayoutEffect(() => {
    if (tabs.selected !== pick?.tab) setPick(undefined);
    if (tabs.selected) show(undefined);
    menu(false);
  }, [tabs.selected]);
  useLayoutEffect(() => {
    if (!chat || browsing) app.onViewing?.(viewingOf(null));
  }, [thread?.row.key,chat?.id,browsing]);
  useLayoutEffect(() => {
    const key = (event: KeyboardEvent) => {
      if (!plainEscape(event) || desktop?.active === false) return;
      if (projectMenu) menu(false);
      else if (!selected || overlay()) return;
      else tabs.select(null);
      event.preventDefault();
    };
    window.addEventListener("keydown",key);
    return () => window.removeEventListener("keydown",key);
  });
  const visited = useRef(new Set<string>());
  const openIds = new Set(tabs.items.map(item => item.id));
  for (const id of visited.current) {
    if (!openIds.has(id)) visited.current.delete(id);
  }
  if (selected?.kind === "reader") visited.current.add(selected.id);
  const picker = pick && project && pick.project === project.id ? {
    onCancel:() => setPick(undefined),
    onChoose:(square:Square) => {
      if (!pick.session) starts.place(pick.tab,square);
      else if (pick.session === chat?.sessionId) void place(pick.session,pick.project,square);
      setPick(undefined);
    },
  } : undefined;
  const copyKey = (id: string, subject: FieldChat) => subject.director ? JSON.stringify([id,subject.id]) : id;
  const withDraft = new Set<string>();
  if (!selected) {
    for (const [id,subject] of byTab) {
      if (subject.sessionId && fieldReading(scope,subject.sessionId,copyKey(id,subject),false,!!desktop).pane.draft) {
        withDraft.add(subject.id);
      }
    }
  }
  return <>
    {[...requestedHosts].map(host => <HostCatalog key={host} clients={clients} host={host}
      publish={catalog => setCatalogs(previous => new Map(previous).set(host,catalog))} />)}
    <div class="fw-stage" style={{"--v-accent":draft ? "var(--v-three)" : "var(--v-one)"}}>
      {project && (!selected || draft || picker) && <Field inert={!!draft && !picker}
        scope={scope} project={project} projects={[...projects.values()]} chats={withDraft.size ?
          project.chats.map(c => withDraft.has(c.id) ? {...c,draft:true} : c) : project.chats}
        highlight={highlight} onProject={switchTo} onNew={start} onOpen={open} pick={picker}
        drafts={[...starts.entries()].flatMap(([id,d]) => d.project === project.id ?
          [{id,title:d.prompt || "New conversation",square:d.off ? undefined : d.square}] : [])}
        onDraft={id => tabs.draft(id, project.name)} />}
      {!selected && <div class="fw-back">
        <button type="button" onClick={returnToInbox}>Inbox</button>
        {(targets.length > 1 || (target && targetIndex < 0)) && <select aria-label="Active checkout" value={targetIndex}
          onChange={event => choose(targets[Number(event.currentTarget.value)])}>
          {targetIndex < 0 && <option value="-1" disabled>{target.host} · {target.dir} (project changed)</option>}
          {targets.map((t,i) => <option value={i}>{t.host} · {t.dir}</option>)}
        </select>}
      </div>}
      {!picker && draft && selected && <FieldStarter key={selected.id} starts={starts} draftKey={selected.id}
        clients={clients} hosts={hosts} sheet={sheet} useCatalog={(_,host) =>
          catalogs.get(host) ?? {host,groups:[],loading:!!host,failed:false}}
        resolve={async (host,dir,signal) => {
          const destination = checkout({host,...await resolveProject(clients,host,dir,signal)});
          return {dir:destination.dir,repositoryId:destination.repositoryId,project:destination.id,name:projects.get(destination.id)?.name ?? destination.name};
        }} onClose={() => tabs.select(null)} onPick={() => setPick({tab:selected.id,project:draft.project})} />}
      {tabs.items.map(item => {
        const session = item.session;
        if (!session || !visited.current.has(item.id)) return;
        const entry = sessions.get(session);
        const subject = byTab.get(item.id);
        if (!entry || !subject) return;
        const active = selected?.id === item.id && !picker;
        return <RetainedReader active={active} clients={clients} key={JSON.stringify([item.id,subject.id,entry.row.key])}
          draw={() => {
            const {home} = entry;
            const row = entry.row.kind === "pane" ? {...entry.row,expectedSession:session} : entry.row;
            const name = projects.get(home.id)!.name;
            const badge = badges.get(subject);
            const reading = fieldReading(scope,session,copyKey(item.id,subject),active && desktop?.active !== false,!!desktop);
            reading.inputTime = () => activity.current?.inputTime();
            reading.director = subject.director;
            const by = subject.director ? "Director · "+subject.title : name;
            reading.header = goal =>
              <header>
                <button class="fw-home" onClick={() => menu(!projectMenu)}>{logo()}<span>{name}</span>{icon("down")}</button>
                <h1>{subject.title}</h1>
                {goal}
                <button class="fw-place" onClick={() => {
                  if (hasMarker) { show(subject.id); tabs.select(null); }
                  else setPick({tab:item.id,project:home.id,session});
                }}>{icon(hasMarker ? "focus" : "pin")}{hasMarker ? "Show on Field" : "Place on Field"}</button>
              </header>;
            return <article class="fw-thread" hidden={!active}
                data-session={session} style={{"--v-accent":badge === undefined ? "var(--v-four)" : colors[badge % colors.length]}}>
              <replyAuthor.Provider value={<span class="fw-author">{seal(32,badge)}{by}</span>}>
                <DesktopContext.Provider value={null}>
                <App rows={[row]} restoredRow={row} clients={clients} now={now} host={app.host}
                  fieldThread={reading}
                  onSeen={row => setSeen(previous => {
                    const mark = previous.get(row.archiveId);
                    return mark !== undefined && mark >= row.changed ? previous : new Map(previous).set(row.archiveId,row.changed);
                  })}
                  onTargetChanged={() => {
                    invalidate({id:session,rows:app.rows});
                    app.onRetry?.();
                  }} onViewing={app.onViewing} seenClock={app.seenClock}
                  seenWindow={app.seenWindow} onRetry={app.onRetry} />
                </DesktopContext.Provider>
              </replyAuthor.Provider>
            </article>;
          }} />;
      })}
      {projectMenu && <div class="fw-projects" role="menu">
        {[...projects.values()].map(p => <button onClick={() => switchTo(p.id)}>{p.name}</button>)}
        <button onClick={() => menu(false)}>Cancel</button>
      </div>}
      {(!project || (selected && !chat && !draft)) && <div class="fw-error" role="status">
        {selected ? "Conversation unavailable" : "No project checkouts available."}
        <button onClick={() => { refresh(); app.onRetry?.(); }}>Try again</button><button onClick={returnToInbox}>Inbox</button>
      </div>}
    </div>
    {notice && <div role="status" class="fw-notice">{notice}<button onClick={() => notify("")}>Dismiss</button></div>}
    <FieldStrip tabs={tabs} project={project?.name ?? "Field"} onNew={() => start()} display={item => {
      const entry = item.session && sessions.get(item.session);
      if (!entry || !item.session) return {};
      const subject = byTab.get(item.id);
      const badge = subject && badges.get(subject);
      return {project:entry.home.name,label:subject?.director ? subject.title : undefined,
        seal:seal(27,badge),tint:badge === undefined ? undefined : colors[badge % colors.length]};
    }} />
  </>;
}
