import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "preact/hooks";
import { Field, placeSession, type FieldLayouts, type Square } from "../field";
import { checkout, fieldInventory, type Home, type Project } from "../fieldprojects";
import type { Row } from "../rows";
import { liveHosts } from "../hostreach";
import type { HostStatusResponse } from "../gen/vada/v1/vada_pb";
import type { AppInputs, ViewContext } from "./context";
import type { WindowState, Workspace } from "./contracts";
import type { Controls } from "./tabs";
import { useDesktopStarts } from "./fieldstarts";
import { readPreference, writePreference } from "./preferences";
import { showBackground } from "./appearance";

function load<T>(key: string, read = readPreference): T | undefined {
  try { return JSON.parse(read(key) ?? "null") ?? undefined; }
  catch { return; }
}

function save(key: string, value: unknown) {
  try {
    window.localStorage.setItem(key,JSON.stringify(value));
    window.vadaDesktop?.flushStorage?.();
    return true;
  }
  catch { return false; }
}

type Location = { project: string; target?: Home; restored?: boolean };
const locationKey = (scope: string, pane: string) => JSON.stringify(["vada.desktop.field",scope,pane]);
const homeKey = (scope: string, id: string) => "vada.field.home."+JSON.stringify([scope,id]);

// A single lookup serves every pane. Listed conversations and fleet services
// can be used while the host is still resolving its checkout inventory.
function useDiscovery(app: AppInputs, scope: string, needed: boolean) {
  const [status, set] = useState<HostStatusResponse>();
  const [failed, setFailed] = useState(false);
  const [attempt, retry] = useState(0);
  const refresh = () => retry(n => n+1);
  const reachable = JSON.stringify(liveHosts(app.host ?? null,app.now).sort());
  const request = useRef<AbortController>();
  const lookup = async () => {
    request.current?.abort();
    const controller = request.current = new AbortController();
    const {signal} = controller;
    try {
      const next = await app.clients.host.status({includeFolders:true,includeCheckouts:true},{signal});
      if (signal.aborted) return;
      if (next.ownerScope !== app.host?.ownerScope) {
        set(undefined);
        app.onOwnerChange?.(next);
        return;
      }
      setFailed(false);
      set(next);
      return next;
    } catch {
      // A failed recheck must not turn an established checkout into a
      // repository-only service and let a retry skip verification.
      if (!signal.aborted) setFailed(true);
    }
  };
  useEffect(() => {
    if (!needed || !scope) return;
    window.addEventListener("online",refresh);
    void lookup();
    return () => {
      request.current?.abort();
      window.removeEventListener("online",refresh);
    };
  }, [app.clients,scope,attempt,reachable,needed]);
  return {status,failed,refresh,lookup};
}

export function useFields(app: AppInputs, scope: string, controls: Controls, workspace?:Workspace, win?: WindowState) {
  const panes = win?.tabs.flatMap(t => t.panes.filter(p => p.target.kind === "inbox")) ?? [];
  const {status,failed,refresh,lookup} = useDiscovery(app,scope,!!panes.length);
  const [notice,notify] = useState("");
  const [,redraw] = useState(0);
  const update = () => redraw(n => n+1);
  const locations = useMemo(() => new Map<string,Location | undefined>(),[scope]);
  const [revision,invalidate] = useState(0);
  const needed = panes.length > 0;
  // A confirmed square is reserved even when its row is absent on the
  // first poll. Inventory stored homes once, independently of the list.
  const {homes,claims} = useMemo(() => {
    const homes = new Map<string,Home>();
    const claims = new Map<string,Square>();
    const prefix = "vada.field.home.";
    if (scope && needed) try {
      const storage = window.localStorage;
      for (let i = 0; i < storage.length; i++) {
        const key = storage.key(i);
        if (!key?.startsWith(prefix)) continue;
        let parts;
        try { parts = JSON.parse(key.slice(prefix.length)); } catch { continue; }
        if (!Array.isArray(parts) || parts[0] !== scope || typeof parts[1] !== "string") continue;
        const target = load<Home & {square?:Square}>(key,k => storage.getItem(k));
        if (!target || typeof target.host !== "string" || typeof target.repositoryId !== "string" ||
            typeof target.dir !== "string" || !target.dir.startsWith("/")) continue;
        homes.set(parts[1],checkout(target));
        if (target.square) claims.set(parts[1],target.square);
      }
    } catch { /* Leave listed conversations available if storage is disabled. */ }
    return {homes,claims};
  },[scope,needed,revision]);
  useEffect(() => {
    const changed = (event: StorageEvent) => {
      if (!event.key || event.key.startsWith("vada.field.home.")) invalidate(n => n+1);
    };
    window.addEventListener("storage",changed);
    return () => window.removeEventListener("storage",changed);
  },[]);
  function saveHome(id: string, home: Home, square?: Square) {
    if (!save(homeKey(scope,id),{...home,square})) {
      notify("Could not save the project on this device.");
      return false;
    }
    invalidate(n => n+1);
    return true;
  }
  // Enqueue recovery before a ready board can accept another placement.
  useLayoutEffect(() => {
    let active = true;
    for (const [id,square] of claims) {
      const home = homes.get(id)!;
      void placeSession(scope,home.id,{projectId:home.id,sessionId:id},square).then(result => {
        if (!active) return;
        if (result === "unavailable") notify("Could not save the square. It will be retried on reload.");
        else {
          if (result === "occupied") notify("That square is taken. The conversation has an automatic position.");
          save(homeKey(scope,id),home);
        }
      });
    }
    return () => { active = false; };
  },[claims]);
  const form = useDesktopStarts(app,scope,controls,workspace,saveHome);
  const drafts = [...form.starts.entries()];
  const {targets,projects,ordered} = useMemo(() => {
    const targets = status?.hosts.flatMap(host => host.checkouts.map(c =>
      ({host:host.name,dir:c.dir,repositoryId:c.repositoryId}))) ?? [];
    const {projects} = fieldInventory(targets,needed ? app.rows : [],homes,undefined,true);
    const ordered = [...projects.values()].sort((a,b) => Number(!!b.chats.length)-Number(!!a.chats.length));
    return {targets,projects,ordered};
  },[app.rows,homes,status,needed]);
  const selected = new Map<string,{project:Project; target?:Home}>();
  const titles = new Map<string,string>();
  const choose = (pane:string, project:Project, target = project.targets[0]) => {
    const location = {project:project.id,target};
    locations.set(pane,location);
    if (!writePreference(locationKey(scope,pane),JSON.stringify(location))) notify("Could not save the selected checkout.");
    update();
  };
  for (const {id} of panes) {
    if (!locations.has(id)) {
      const saved = scope ? load<Location>(locationKey(scope,id)) : undefined;
      locations.set(id,saved && {...saved,restored:true});
    }
    const location = locations.get(id);
    const project = projects.get(location?.project ?? "") ?? ordered[0];
    const target = location?.project === project.id && location.target || project.targets[0];
    selected.set(id,{project,target});
    titles.set(id,"Field · "+project.name);
  }
  // Once a project is selected, later activity or a reordering must not
  // silently change the checkout under New.
  useLayoutEffect(() => {
    if (!scope || !app.answered) return;
    for (const [id,{project,target}] of selected) {
      if (!locations.get(id) && project.id !== "detached") choose(id,project,target);
    }
  });
  for (const id of locations.keys()) if (!selected.has(id)) locations.delete(id);
  // A poll or a tab change can overtake a pending checkout lookup.
  const activePane = win?.tabs.find(t => t.id === win.selected)?.selectedPane;
  const latest = useRef({rows:app.rows,selected,activePane});
  latest.current = {rows:app.rows,selected,activePane};
  function render(view:ViewContext,browse:()=>void,layouts:FieldLayouts) {
    const pane = view.pane.id;
    const current = selected.get(pane)!;
    const {target} = current;
    const active = !!view.owner;
    const pick = active ? form.pick : undefined;
    const project = (pick && projects.get(pick.project)) || current.project;
    const overlay = active && form.overlay;
    const location = locations.get(pane);
    const changed = (location && location.project !== current.project.id) ||
      (target && targets.some(t => t.host === target.host && t.dir === target.dir && t.repositoryId !== target.repositoryId));
    const reselect = () => notify("The checkout changed. Choose the current project or checkout before starting or opening Shipper.");
    const start = (square?:Square) => {
      if (changed && target) return reselect();
      if (!scope || !app.host) return notify("Waiting for host status before starting.");
      form.start(target,square);
    };
    const index = project.targets.findIndex(t => t.host === target?.host && t.dir === target.dir);
    const open = async (role:"shipper"|"scheduler") => {
      if (role === "shipper" && changed) return reselect();
      const service = () => {
        const rows = latest.current.rows.filter(row => row.serviceRole === role && !row.archived &&
          (role === "scheduler" || (!!project.repositoryId && row.repositoryId === project.repositoryId)));
        const name = role === "shipper" ? "Shipper" : "Scheduler";
        if (!rows.length) notify("No "+name+" is listed for this "+(role === "shipper" ? "repository." : "fleet."));
        else if (rows.length !== 1) notify("Multiple "+name+" conversations are listed. Refresh to check the binding.");
        else return rows[0];
      };
      let row = service();
      if (!row) return;
      const mapped = target && targets.some(t => t.host === target.host && t.dir === target.dir);
      // A saved path may have moved while the Field was closed. Only a
      // current listing at that path can stand in for absent inventory.
      const listed = (entry:Row) => target && entry.host === target.host && entry.project === target.dir;
      const requiresBinding = mapped || !listed(row);
      if (role === "shipper" && target && (requiresBinding || (location?.restored && !status))) {
        const fresh = await lookup();
        if (!fresh || location !== locations.get(pane) || latest.current.activePane !== pane) return;
        const choice = latest.current.selected.get(pane);
        if (choice?.project.id !== project.id || choice.target?.host !== target.host ||
            choice.target.dir !== target.dir) return reselect();
        const original = row.archiveId;
        row = service();
        if (!row) return;
        if (row.archiveId !== original) return reselect();
        const bindings = fresh.hosts.filter(h => h.name === target.host)
          .flatMap(h => h.checkouts.filter(c => c.dir === target.dir));
        if ((!bindings.length && (requiresBinding || !listed(row))) ||
            bindings.some(c => c.repositoryId !== project.repositoryId)) return reselect();
      }
      notify("");
      view.openConversation!(row);
    };
    return <div class="dt-field">
      <div class="dt-tools" inert={!!overlay || !!pick}>
        <button class="dt-new" onClick={() => start()}>New</button>
        <button onClick={browse}>Conversations</button>
        <button data-role="shipper" onClick={() => open("shipper")}>Shipper</button>
        <button data-role="scheduler" onClick={() => open("scheduler")}>Scheduler</button>
        <button onClick={() => showBackground(pane)}>Background</button>
        {drafts.length > 0 && <select aria-label="Unsent starts" value=""
          onChange={event => form.resume(event.currentTarget.value)}>
          <option value="" disabled>Drafts ({drafts.length})</option>
          {drafts.map(([key,d]) => <option value={key}>{d.name} · {d.prompt || "New conversation"}</option>)}
        </select>}
        {(project.targets.length > 1 || (target && index < 0)) &&
          <select aria-label="Active checkout" value={String(index)}
            onChange={event => choose(pane,project,project.targets[Number(event.currentTarget.value)])}>
            {index < 0 && <option value="-1" disabled>Checkout changed</option>}
            {project.targets.map((t,i) => <option key={JSON.stringify([t.host,t.dir])} selected={i === index} value={String(i)}>{t.host} · {t.dir}</option>)}
          </select>}
      </div>
      {(notice || failed) && <div role="status" class="dt-field-note">
        {notice || "Checkout discovery failed."}
        <button onClick={() => { notify(""); refresh(); app.onRetry?.(); }}>Refresh</button>
      </div>}
      <div class="dt-board">
        <Field scope={scope} project={project} projects={ordered} chats={project.chats}
          desktop={{active,layouts,cameraKey:locationKey(scope,pane)}} inert={!!overlay} pick={pick}
          onProject={id => { notify(""); choose(pane,projects.get(id)!); }}
          onOpen={chat => {
            const entry = project.chats.find(c => c.id === chat.id);
            if (entry?.row && !entry.unavailable) view.openConversation!(entry.row);
          }}
          onNew={start} />
      </div>
      {overlay}
    </div>;
  }
  return {render,titles};
}
