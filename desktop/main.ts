import { app, BrowserWindow, ipcMain, Menu, net, session, shell, type WebFrameMain } from "electron";
import { createHash } from "node:crypto";
import { mkdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { appId, type Command, type HostEvent, type Profile, type Scope, type Sender, type Workspace } from "../web/src/desktop/contracts";
import { allowedResource, browserURL, serviceOrigin } from "./authority";
import { offlinePage, retries, type Failure } from "./connection";
import * as state from "./state";
import { Windows, type NativeWindow } from "./windows";

export const webPreferences = { sandbox: true, contextIsolation: true, nodeIntegration: false } as const;

export interface WindowHost {
  store: state.WorkspaceStore;
  dispatch(sender: Sender, command: Command): Promise<HostEvent>;
}

function configuration(): Profile {
  const input = process.env.VADA_URL ?? readFileSync(join(app.getPath("appData"), appId, "service"), "utf8").trim();
  const profile = process.env.VADA_PROFILE ?? "default";
  if (!profile.trim()) throw new Error("Missing profile");
  return { service: serviceOrigin(input), profile };
}

// The store provider owns persistence. The standalone interface build also
// supports a session-only workspace before that provider is linked.
function workspaceStore(root: string): state.WorkspaceStore {
  const provider = Reflect.get(state, "createWorkspaceStore");
  if (typeof provider === "function") return provider(root);
  let current: Workspace | null = null;
  return {
    async read() { return current; },
    async compareAndSwap(_, expected, next) {
      if (current && current.revision !== expected) return { result: "conflict", state: current };
      current = next;
      return { result: "committed", state: next };
    },
  };
}

function documentAccess() {
  let resolve!: (allowed: boolean) => void;
  const ready = new Promise<boolean>(done => { resolve = done; });
  return { ready, resolve, authorized: false, host: undefined as WindowHost | undefined };
}

interface View {
  scope: Scope;
  native: NativeWindow;
  access: ReturnType<typeof documentAccess>;
  offline?: string;
  deny(reason?: Failure): void;
  connection(online: boolean): void;
  navigating(): void;
}

async function run() {
  process.umask(0o077);
  app.enableSandbox();
  app.setName(appId);
  app.setDesktopName(appId + ".desktop");
  const profile = configuration();
  const { service } = profile;
  const key = createHash("sha256").update(JSON.stringify(profile)).digest("hex");
  const root = join(app.getPath("appData"), appId, key);
  mkdirSync(root, { recursive: true, mode: 0o700 });
  app.setPath("userData", root);
  app.setPath("sessionData", root);
  if (!app.requestSingleInstanceLock()) return app.quit();
  await app.whenReady();
  Menu.setApplicationMenu(null);
  const partition = "persist:" + key;
  const ses = session.fromPartition(partition, { cache: false });
  ses.setPermissionCheckHandler(() => false);
  ses.setPermissionRequestHandler((_web, _permission, answer) => answer(false));
  ses.setDevicePermissionHandler(() => false);
  ses.on("will-download", event => event.preventDefault());

  const views = new Map<number, View>();
  const requests = new Map<number, View["access"]>();
  const windows = new Windows(workspaceStore(root), profile, open);
  ses.webRequest.onBeforeRequest((d, answer) => {
    const view = views.get(d.webContentsId ?? -1);
    const allowed = !!view && (d.url === view.offline || allowedResource(service, d.url, d.resourceType));
    if (allowed && d.resourceType === "mainFrame") view?.navigating();
    if (allowed && view && d.method === "POST" && d.frame && d.frame === d.webContents?.mainFrame &&
        new URL(d.url).pathname.startsWith("/vada.v1.")) requests.set(d.id, view.access);
    answer({ cancel: !allowed });
  });
  ses.webRequest.onHeadersReceived((d, answer) => {
    const view = views.get(d.webContentsId ?? -1);
    const headers = d.responseHeaders ?? {};
    const redirect = d.statusCode >= 300 && d.statusCode < 400;
    const main = d.resourceType === "mainFrame" && d.url !== view?.offline;
    const denied = d.statusCode === 401 || d.statusCode === 403;
    const cancel = redirect || (main && d.statusCode !== 200);
    if (main) {
      headers["Content-Security-Policy"] = ["default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; frame-src 'self'; worker-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'"];
      headers["Referrer-Policy"] = ["no-referrer"];
    }
    answer({ cancel, responseHeaders: headers });
    if (denied && view && (main || requests.get(d.id) === view.access)) {
      // Every window in this partition uses the same service and device.
      for (const other of views.values()) other.deny("access");
    } else if (main && cancel) view?.deny("service");
    else if (view && !view.access.authorized && d.url === service + "/main.js" && d.statusCode >= 400) {
      view.deny(denied ? "access" : "service");
    }
  });
  ses.webRequest.onErrorOccurred(d => {
    const view = views.get(d.webContentsId ?? -1);
    const access = requests.get(d.id);
    requests.delete(d.id);
    if (!view || d.error === "net::ERR_ABORTED") return;
    if (d.resourceType === "mainFrame" || (!view.access.authorized && d.url === service + "/main.js")) {
      view.deny("network");
    } else if (access && access === view.access && d.url === service + "/vada.v1.Tabs/Sync") {
      view.connection(false);
    }
  });
  ses.webRequest.onCompleted(d => {
    const access = requests.get(d.id);
    requests.delete(d.id);
    // Devices.Register itself is exempt from the device check. Wait for
    // the page's normal, guarded Inbox.List before releasing any snapshot.
    const view = views.get(d.webContentsId ?? -1);
    if (!access || !view || access !== view.access) return;
    const path = new URL(d.url).pathname;
    if (path === "/vada.v1.Tabs/Sync") view.connection(d.statusCode === 200);
    if (path !== "/vada.v1.Inbox/List") return;
    // The page retries temporary inbox failures every second. Leave its
    // request queue waiting for the first guarded success, without reloading.
    if (d.statusCode >= 500 || d.statusCode === 429) return;
    const type = Object.entries(d.responseHeaders ?? {}).find(([name]) => name.toLowerCase() === "content-type")?.[1][0];
    if (d.statusCode === 200 && type && /^application\/(json|proto)(;|$)/i.test(type)) {
      access.authorized = true;
      access.resolve(true);
    } else if (!access.authorized) view.deny("access");
  });

  function trusted(frame: WebFrameMain | null, web: Electron.WebContents) {
    return !!frame && frame === web.mainFrame && allowedResource(service, frame.url, "mainFrame");
  }
  ipcMain.on("vada:scope", event => {
    event.returnValue = trusted(event.senderFrame, event.sender) ? views.get(event.sender.id)?.scope ?? null : null;
  });
  const preferences = state.createPreferenceStore(root);
  function authorized(event: Electron.IpcMainEvent) {
    return views.get(event.sender.id)?.access.authorized && trusted(event.senderFrame, event.sender);
  }
  ipcMain.on("vada:read-preference", (event, key: unknown) => {
    event.returnValue = authorized(event) ? preferences.read(key) : null;
  });
  ipcMain.on("vada:write-preference", (event, key: unknown, value: unknown) => {
    event.returnValue = authorized(event) ? preferences.write(key, value) : false;
  });
  // Older renderers still request a best-effort Chromium flush.
  ipcMain.on("vada:flush-storage", event => {
    if (authorized(event)) ses.flushStorageData();
  });
  ipcMain.on("vada:open-link", (event, href: unknown) => {
    const web = event.sender;
    if (!views.get(web.id)?.access.authorized || !trusted(event.senderFrame, web)) return;
    const url = browserURL(href);
    if (url) void shell.openExternal(url).catch(() => console.warn("Cannot open the default browser."));
  });
  ipcMain.handle("vada:command", async (event, value) => {
    const web = event.sender;
    const view = views.get(web.id);
    const frame = event.senderFrame;
    if (!view || !trusted(frame, web)) return null;
    const access = view.access;
    const current = () => !web.isDestroyed() && view.access === access && access.authorized && trusted(frame, web);
    if (!await access.ready || !current()) return null;
    const sender: Sender = { ...view.scope, topLevel: true, authorized: true, origin: new URL(web.getURL()).origin };
    access.host ??= windows.bind(view.native, current);
    try {
      return await access.host.dispatch(sender, value);
    } catch {
      view.deny();
      return null;
    }
  });

  function open(id: string) {
    const win = new BrowserWindow({
      title: "Vada", width: 1120, height: 800, transparent: true, resizable: true,
      backgroundColor: "#00000000", frame: false,
      webPreferences: { ...webPreferences, partition, preload: join(__dirname, "preload.js"),
        devTools: false, webviewTag: false, navigateOnDragDrop: false },
    });
    const web = win.webContents;
    const handle = web.id;
    let retry: ReturnType<typeof setTimeout> | undefined;
    let online = true;
    let initial = true;
    function reset() {
      online = true;
      view.access.resolve(false);
      view.access = documentAccess();
      windows.disconnect(id);
      win.setTitle("Vada");
    }
    // Probe only the configured origin, outside the workspace partition.
    // Keep the local page steady until the server can serve the app again.
    function schedule(page: string) {
      retry = setTimeout(async () => {
        const response = await net.fetch(service + "/", {
          method: "HEAD", credentials: "omit", redirect: "error", cache: "no-store",
          signal: AbortSignal.timeout(3000),
        }).catch(() => null);
        if (win.isDestroyed() || view.offline !== page) return;
        if (response?.status === 200) connect();
        else if (response?.status === 401 || response?.status === 403) deny("access");
        else schedule(page);
      }, 1000);
    }
    function deny(reason: Failure = "workspace") {
      if (win.isDestroyed() || (view.offline && reason !== "access")) return;
      const page = offlinePage(service, reason);
      if (view.offline === page) return;
      clearTimeout(retry);
      view.offline = page;
      win.hide();
      reset();
      void win.loadURL(page).then(() => {
        if (win.isDestroyed() || view.offline !== page) return;
        win.showInactive();
        if (retries(reason)) schedule(page);
      }, () => {
        if (view.offline === page && !win.isDestroyed()) win.destroy();
      });
    }
    function connect() {
      clearTimeout(retry);
      view.offline = undefined;
      void win.loadURL(service + "/").catch(() => deny("network"));
    }
    function close() {
      void windows.remove(id).then(removed => {
        if (removed && !win.isDestroyed()) win.destroy();
      }).catch(() => deny());
    }
    const view: View = {
      scope: { ...profile, window: id }, access: documentAccess(), deny,
      connection(next) {
        if (view.access.authorized && online !== next && !web.isDestroyed()) {
          online = next;
          web.send("vada:connected", next);
        }
      },
      navigating() {
        // A newly created window may already have a pending detach offer.
        // Revoke the previous document only on subsequent loads.
        if (!initial) reset();
        initial = false;
      },
      native: {
        send(event) { if (!web.isDestroyed() && view.access.authorized) web.send("vada:event", event); },
        title(value) { win.setTitle(value); },
        focus() { win.focus(); },
        focused() { return win.isFocused(); },
        close,
      },
    };
    views.set(handle, view);
    web.setWindowOpenHandler(() => ({ action: "deny" }));
    web.on("will-attach-webview", event => event.preventDefault());
    web.on("will-redirect", event => event.preventDefault());
    web.on("will-frame-navigate", event => {
      if (!view.offline && !event.isMainFrame && allowedResource(service, event.url, "subFrame")) return;
      if (!view.offline && event.isMainFrame && event.url === web.getURL() &&
          allowedResource(service, event.url, "mainFrame")) return;
      event.preventDefault();
      if (!view.access.authorized && event.isMainFrame && event.url === "vada:retry") connect();
    });
    web.on("console-message", event => event.preventDefault());
    web.on("render-process-gone", () => deny());
    win.on("page-title-updated", event => event.preventDefault());
    win.on("focus", () => windows.notify(id, { kind: "activated" }));
    win.on("blur", () => windows.notify(id, { kind: "deactivated" }));
    win.on("close", event => {
      event.preventDefault();
      if (windows.connected(id)) windows.notify(id, { kind: "closing" });
      else win.destroy();
    });
    win.on("closed", () => {
      clearTimeout(retry);
      views.delete(handle);
      view.access.resolve(false);
      windows.disconnect(id);
    });
    connect();
  }
  app.on("second-instance", () => BrowserWindow.getAllWindows()[0]?.focus());
  app.on("window-all-closed", () => app.quit());
  await windows.start();
}

void run().catch(() => {
  console.error("Vada could not start. Check the service origin and private profile.");
  app.exit(1);
});
