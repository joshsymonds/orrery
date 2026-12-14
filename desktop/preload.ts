import type { DesktopBridge } from "../web/src/desktop/contracts";

import { contextBridge, ipcRenderer } from "electron";
import { validEvent, type Scope } from "../web/src/desktop/contracts";

if (process.isMainFrame && /^https?:$/.test(location.protocol)) {
  const scope: Scope | null = ipcRenderer.sendSync("orrery:scope");
  if (scope && location.origin === scope.service) {
    const bridge: DesktopBridge = {
      scope,
      async invoke(command) {
        const event = await ipcRenderer.invoke("orrery:command", command);
        if (!validEvent(event, scope) || event.request !== command.request) throw new Error("Invalid host reply");
        return event;
      },
      subscribe(listener) {
        const receive = (_: unknown, value: unknown) => {
          if (validEvent(value, scope)) listener(value);
        };
        ipcRenderer.on("orrery:event", receive);
        return () => { ipcRenderer.removeListener("orrery:event", receive); };
      },
    };
    contextBridge.exposeInMainWorld("orreryDesktop", bridge);
    window.addEventListener("DOMContentLoaded", () => {
      const style = document.createElement("style");
      style.textContent = ".dt-bar .dt-space { -webkit-app-region: drag; }";
      document.head.append(style);
    }, { once: true });
  }
}
