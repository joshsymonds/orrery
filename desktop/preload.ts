import type { DesktopBridge } from "../web/src/desktop/contracts";

import { connectionPanel } from "./connection";
import { contextBridge, ipcRenderer } from "electron";
import { validEvent, type Scope } from "../web/src/desktop/contracts";

if (process.isMainFrame && /^https?:$/.test(location.protocol)) {
  const scope: Scope | null = ipcRenderer.sendSync("vada:scope");
  if (scope && location.origin === scope.service) {
    const bridge: DesktopBridge = {
      orderedStartup: true,
      scope,
      readPreference(key) { return ipcRenderer.sendSync("vada:read-preference", key); },
      writePreference(key, value) { return ipcRenderer.sendSync("vada:write-preference", key, value); },
      flushStorage() { ipcRenderer.send("vada:flush-storage"); },
      async invoke(command) {
        const event = await ipcRenderer.invoke("vada:command", command);
        if (!validEvent(event, scope) || event.request !== command.request) throw new Error("Invalid host reply");
        return event;
      },
      subscribe(listener) {
        const receive = (_: unknown, value: unknown) => {
          if (validEvent(value, scope)) listener(value);
        };
        ipcRenderer.on("vada:event", receive);
        return () => { ipcRenderer.removeListener("vada:event", receive); };
      },
    };
    contextBridge.exposeInMainWorld("vadaDesktop", bridge);
    // Handle real anchor activations in the isolated world. Leave scripted
    // popups blocked and expose no browser-launch method to the page.
    function openLink(event: MouseEvent) {
      if (!event.isTrusted || event.defaultPrevented || event.button !== (event.type === "auxclick" ? 1 : 0)) return;
      const link = event.target instanceof Element ? event.target.closest("a[href]") : null;
      if (!(link instanceof HTMLAnchorElement) || link.target !== "_blank" || link.hasAttribute("download")) return;
      event.preventDefault();
      ipcRenderer.send("vada:open-link", link.href);
    }
    window.addEventListener("click", openLink);
    window.addEventListener("auxclick", openLink);
    window.addEventListener("DOMContentLoaded", () => {
      const style = document.createElement("style");
      style.textContent = ".dt-bar .dt-space { -webkit-app-region: drag; }";
      document.head.append(style);
      const root = document.getElementById("app");
      if (!root) return;
      if (!root.querySelector(".dt-workspace")) {
        const cover = document.createElement("div");
        const panel = cover.attachShadow({mode:"closed"});
        panel.innerHTML = connectionPanel(scope.service, "opening");
        document.body.append(cover);
        const slow = setTimeout(() => {
          panel.innerHTML = connectionPanel(scope.service, "inbox");
        }, 1000);
        const loaded = new MutationObserver(() => {
          if (!root.querySelector(".dt-workspace, [role=alert]")) return;
          clearTimeout(slow);
          loaded.disconnect();
          cover.remove();
        });
        loaded.observe(root, { childList:true, subtree:true });
      }

      // An interruption after opening must never replace the reader or take
      // focus from a draft. The next successful tab sync clears this notice.
      const notice = document.createElement("div");
      notice.setAttribute("role", "status");
      notice.style.cssText = `position:fixed; top:12px; left:50%; transform:translateX(-50%);
        width:max-content; max-width:85vw; padding:9px 16px; border-radius:12px;
        font:14px/1.5 system-ui,sans-serif; background:#24273a; color:#f9d7ae;
        border:1px solid #615263; box-shadow:0 4px 18px #0004; pointer-events:none; z-index:2147483647`;
      notice.textContent = "Tab sync paused · Reconnecting to " + new URL(scope.service).host;
      ipcRenderer.on("vada:connected", (_, online: boolean) => {
        if (online) notice.remove();
        else document.body.append(notice);
      });
    }, { once: true });
  }
}
