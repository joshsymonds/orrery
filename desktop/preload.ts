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
    // Handle real anchor activations in the isolated world. Leave scripted
    // popups blocked and expose no browser-launch method to the page.
    function openLink(event: MouseEvent) {
      if (!event.isTrusted || event.defaultPrevented || event.button !== (event.type === "auxclick" ? 1 : 0)) return;
      const link = event.target instanceof Element ? event.target.closest("a[href]") : null;
      if (!(link instanceof HTMLAnchorElement) || link.target !== "_blank" || link.hasAttribute("download")) return;
      event.preventDefault();
      ipcRenderer.send("orrery:open-link", link.href);
    }
    window.addEventListener("click", openLink);
    window.addEventListener("auxclick", openLink);
    window.addEventListener("DOMContentLoaded", () => {
      const style = document.createElement("style");
      style.textContent = ".dt-bar .dt-space { -webkit-app-region: drag; }";
      document.head.append(style);
    }, { once: true });
  }
}
