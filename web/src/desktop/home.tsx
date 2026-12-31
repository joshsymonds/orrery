import { useEffect, useLayoutEffect, useMemo, useState } from "preact/hooks";
import { Field, placeSession, type Square } from "../field";
import { checkout, fieldInventory, type Home, type Project } from "../fieldprojects";
import { liveHosts } from "../hostreach";
import type { HostStatusResponse } from "../gen/vada/v1/vada_pb";
import type { AppInputs, ViewContext } from "./context";
import type { WindowState, Workspace } from "./contracts";
import type { Controls } from "./tabs";
import { useDesktopStarts } from "./fieldstarts";
import { showBackground } from "./appearance";

function load<T>(key: string): T | undefined {
  try { return JSON.parse(window.localStorage.getItem(key) ?? "null") ?? undefined; }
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

type Location = { project: string; target?: Home };
const locationKey = (scope: string, pane: string) => JSON.stringify(["vada.desktop.field",scope,pane]);
const homeKey = (scope: string, id: string) => "vada.field.home."+JSON.stringify([scope,id]);

// A single lookup serves every pane. Listed conversations and fleet services
// can be used while the host is still resolving its checkout inventory.
function useDiscovery(app: AppInputs, scope: string, needed: boolean) {
  const [status, set] = useState<HostStatusResponse | null>();
  const [attempt, retry] = useState(0);
  const refresh = () => retry(n => n+1);
  const reachable = JSON.stringify(liveHosts(app.host ?? null,app.now).sort());
  useEffect(() => {
    if (!needed || !scope) return;
    const controller = new AbortController();
    const signal = controller.signal;
    set(undefined);
    window.addEventListener("online",refresh);
    void app.clients.host.status({includeFolders:true,includeCheckouts:true},{signal}).then(
      next => { if (!signal.aborted) set(next.ownerScope === app.host?.ownerScope ? next : null); },
      () => { if (!signal.aborted) set(null); },
    );
    return () => {
      controller.abort();
      window.removeEventListener("online",refresh);
    };
  }, [app.clients,scope,attempt,reachable,needed]);
  return {status,refresh};
}

export function useFields(app: AppInputs, scope: string, controls: Controls, workspace?:Workspace, win?: WindowState) {
  const panes = win?.tabs.flatMap(t => t.panes.filter(p => p.target.kind === "inbox")) ?? [];
  const {status,refresh} = useDiscovery(app,scope,!!panes.length);
  const [notice,notify] = useState("");
  const [,redraw] = useState(0);
  const cache = useMemo(() => ({
    locations:new Map<string,Location | undefined>(),
    homes:new Map<string,Home>(), checked:new Set<string>(), claims:new Map<string,Square>(),
  }), [scope]);
  const {homes,checked,claims,locations} = cache;
  const update = () => redraw(n => n+1);
  useEffect(() => {
    function changed(event: StorageEvent) {
      if (!event.key?.startsWith("vada.field.home.")) return;
      for (const id of checked) if (event.key === homeKey(scope,id)) {
        checked.delete(id);
        homes.delete(id);
        update();
        break;
      }
    }
    window.addEventListener("storage",changed);
    return () => window.removeEventListener("storage",changed);
  },[cache]);
  // Read legacy homes once per identity, even across reordered polls.
  if (scope && panes.length) for (const {archiveId:id} of app.rows) {
    if (!id || checked.has(id)) continue;
    checked.add(id);
    const target = load<Home & {square?:Square}>(homeKey(scope,id));
    if (!target || typeof target.host !== "string" || typeof target.repositoryId !== "string" ||
        typeof target.dir !== "string" || !target.dir.startsWith("/")) continue;
    homes.set(id,checkout(target));
    if (target.square) claims.set(id,target.square);
  }
  function saveHome(id: string, home: Home, square?: Square) {
    checked.add(id);
    homes.set(id,home);
    if (square) claims.set(id,square);
    if (!save(homeKey(scope,id),{...home,square})) notify("Could not save the project on this device.");
    update();
  }
  useEffect(() => {
    for (const [id,square] of claims) {
      const home = homes.get(id);
      if (!home) continue;
      claims.delete(id);
      void placeSession(scope,home.id,{projectId:home.id,sessionId:id},square).then(result => {
        if (result === "unavailable") notify("Could not save the square. It will be retried on reload.");
        else {
          if (result === "occupied") notify("That square is taken. The conversation has an automatic position.");
          save(homeKey(scope,id),home);
        }
      });
    }
  });
  const form = useDesktopStarts(app,scope,controls,workspace,saveHome);
  const drafts = [...form.starts.entries()];
  const targets = status?.hosts.flatMap(host => host.checkouts.map(c =>
    ({host:host.name,dir:c.dir,repositoryId:c.repositoryId}))) ?? [];
  const {projects} = fieldInventory(targets,panes.length ? app.rows : [],homes,undefined,true);
  const ordered = [...projects.values()].sort((a,b) => Number(!!b.chats.length)-Number(!!a.chats.length));
  const selected = new Map<string,{project:Project; target?:Home}>();
  const titles = new Map<string,string>();
  const choose = (pane:string, project:Project, target = project.targets[0]) => {
    const location = {project:project.id,target};
    locations.set(pane,location);
    if (!save(locationKey(scope,pane),location)) notify("Could not save the selected checkout.");
    update();
  };
  for (const {id} of panes) {
    if (!locations.has(id)) locations.set(id,scope ? load<Location>(locationKey(scope,id)) : undefined);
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
  function render(view:ViewContext,browse:()=>void) {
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
    const open = (role:"shipper"|"scheduler") => {
      if (role === "shipper" && changed) return reselect();
      const rows = app.rows.filter(row => row.serviceRole === role && !row.archived &&
        (role === "scheduler" || (!!project.repositoryId && row.repositoryId === project.repositoryId)));
      const name = role === "shipper" ? "Shipper" : "Scheduler";
      if (!rows.length) return notify("No "+name+" is listed for this "+(role === "shipper" ? "repository." : "fleet."));
      if (rows.length !== 1) return notify("Multiple "+name+" conversations are listed. Refresh to check the binding.");
      notify("");
      view.openConversation!(rows[0]);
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
      {(notice || status === null) && <div role="status" class="dt-field-note">
        {notice || "Checkout discovery failed."}
        <button onClick={() => { notify(""); refresh(); app.onRetry?.(); }}>Refresh</button>
      </div>}
      <div class="dt-board">
        <Field scope={scope} project={project} projects={ordered} chats={project.chats}
          desktop={{active,cameraKey:locationKey(scope,pane)}} inert={!!overlay} pick={pick}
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
