import { liveEpoch } from "../fixtures/clock";
import { sampleSlices } from "../fixtures/slices";
import { createFixtureTransport } from "../fixtures/transport";
import { rowsFrom } from "../rows";
import { appId, rowTarget, version, type Command, type DesktopBridge, type HostEvent, type Workspace } from "./contracts";
import { newTab } from "./tabs";

// A local, deterministic host for catalog interactions and renderer tests.
// Transfer offers stay outstanding until the test publishes the host decision.
export function fixture() {
  const {panes,sessions,headless} = sampleSlices;
  const rows = rowsFrom(panes.panes,sessions.sessions,headless.sessions);
  const app = {rows, clients:createFixtureTransport().clients, now:Date.parse(liveEpoch)/1000};
  const scope = {window:"left", profile:"fixture", service:"https://fixture.test"};
  const tabs = rows.slice(0,3).map(row => newTab(rowTarget(row),[]));
  const state: Workspace = {appId,version,service:scope.service,profile:scope.profile,revision:1,
    windows:[{id:scope.window,tabs,selected:tabs[0].id,pins:[],recent:[]}]};
  const commands: Command[] = [];
  const listeners = new Set<(e:HostEvent) => void>();
  const event = {appId,version,...scope, request:"event"} as const;
  const emit = (e:HostEvent) => listeners.forEach(listener => listener(e));
  const bridge: DesktopBridge = {
    orderedStartup: true,
    scope,
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    async invoke(command) {
      commands.push(command);
      const envelope = {...event,request:command.request};
      if (command.kind === "update") {
        state.windows[0] = command.next;
        state.revision++;
      }
      if (command.kind === "hello" || command.kind === "update") {
        return {...envelope,kind:"snapshot",state:structuredClone(state)};
      }
      return {...envelope,kind:"ok"};
    },
  };
  return {app,bridge,state,emit,event,commands};
}
