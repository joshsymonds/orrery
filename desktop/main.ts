import { app, BrowserWindow, ipcMain, Menu, session, shell, type WebFrameMain } from "electron";
import { createHash } from "node:crypto";
import { mkdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { appId, type Command, type HostEvent, type Profile, type Scope, type Sender, type Workspace } from "../web/src/desktop/contracts";
import { allowedResource, browserURL, serviceOrigin } from "./authority";
import * as state from "./state";
import { Windows, type NativeWindow } from "./windows";

export const webPreferences = { sandbox: true, contextIsolation: true, nodeIntegration: false } as const;

export interface WindowHost {
  store: state.WorkspaceStore;
  dispatch(sender: Sender, command: Command): Promise<HostEvent>;
}

function configuration(): Profile {
  const input = process.env.ORRERY_URL ?? readFileSync(join(app.getPath("appData"), appId, "service"), "utf8").trim();
  const profile = process.env.ORRERY_PROFILE ?? "default";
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

const offline = "data:text/html;charset=utf-8," + encodeURIComponent(
  '<meta http-equiv="Content-Security-Policy" content="default-src &#39;none&#39;">' +
  '<title>Orrery</title><h1>Orrery unavailable</h1><p>Check your connection and access.</p>' +
  '<a href="orrery:retry">Reconnect</a>');

function documentAccess() {
  let resolve!: (allowed: boolean) => void;
  const ready = new Promise<boolean>(done => { resolve = done; });
  return { ready, resolve, authorized: false, host: undefined as WindowHost | undefined };
}

interface View {
  scope: Scope;
  native: NativeWindow;
  access: ReturnType<typeof documentAccess>;
  deny(): void;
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
    const allowed = !!view && (d.url === offline || allowedResource(service, d.url, d.resourceType));
    if (allowed && d.resourceType === "mainFrame") view?.navigating();
    if (allowed && view && d.method === "POST" && d.frame && d.frame === d.webContents?.mainFrame &&
        new URL(d.url).pathname.startsWith("/orrery.v1.")) requests.set(d.id, view.access);
    answer({ cancel: !allowed });
  });
  ses.webRequest.onHeadersReceived((d, answer) => {
    const view = views.get(d.webContentsId ?? -1);
    const headers = d.responseHeaders ?? {};
    const redirect = d.statusCode >= 300 && d.statusCode < 400;
    const main = d.resourceType === "mainFrame" && d.url !== offline;
    const denied = d.statusCode === 401 || d.statusCode === 403;
    const cancel = redirect || (main && d.statusCode !== 200);
    if (main) {
      headers["Content-Security-Policy"] = ["default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-src 'self'; worker-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'"];
      headers["Referrer-Policy"] = ["no-referrer"];
    }
    answer({ cancel, responseHeaders: headers });
    if (denied && view && (main || requests.get(d.id) === view.access)) {
      // Every window in this partition uses the same service and device.
      for (const other of views.values()) other.deny();
    } else if (main && cancel) view?.deny();
  });
  ses.webRequest.onErrorOccurred(d => { requests.delete(d.id); });
  ses.webRequest.onCompleted(d => {
    const access = requests.get(d.id);
    requests.delete(d.id);
    // Devices.Register itself is exempt from the device check. Wait for
    // the page's normal, guarded Inbox.List before releasing any snapshot.
    const view = views.get(d.webContentsId ?? -1);
    if (!access || !view || access !== view.access ||
        new URL(d.url).pathname !== "/orrery.v1.Inbox/List") return;
    const type = Object.entries(d.responseHeaders ?? {}).find(([name]) => name.toLowerCase() === "content-type")?.[1][0];
    if (d.statusCode === 200 && type && /^application\/(json|proto)(;|$)/i.test(type)) {
      access.authorized = true;
      access.resolve(true);
    } else if (!access.authorized) view.deny();
  });

  function trusted(frame: WebFrameMain | null, web: Electron.WebContents) {
    return !!frame && frame === web.mainFrame && allowedResource(service, frame.url, "mainFrame");
  }
  ipcMain.on("orrery:scope", event => {
    event.returnValue = trusted(event.senderFrame, event.sender) ? views.get(event.sender.id)?.scope ?? null : null;
  });
  ipcMain.on("orrery:open-link", (event, href: unknown) => {
    const web = event.sender;
    if (!views.get(web.id)?.access.authorized || !trusted(event.senderFrame, web)) return;
    const url = browserURL(href);
    if (url) void shell.openExternal(url).catch(() => console.warn("Cannot open the default browser."));
  });
  ipcMain.handle("orrery:command", async (event, value) => {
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
      title: "Orrery", width: 1120, height: 800, transparent: true, resizable: true,
      backgroundColor: "#00000000", frame: false,
      webPreferences: { ...webPreferences, partition, preload: join(__dirname, "preload.js"),
        devTools: false, webviewTag: false, navigateOnDragDrop: false },
    });
    const web = win.webContents;
    const handle = web.id;
    let blocked = false;
    let initial = true;
    function reset() {
      view.access.resolve(false);
      view.access = documentAccess();
      windows.disconnect(id);
      win.setTitle("Orrery");
    }
    function deny() {
      if (blocked || win.isDestroyed()) return;
      blocked = true;
      win.hide();
      reset();
      void win.loadURL(offline).then(() => win.show(), () => win.destroy());
    }
    function connect() {
      blocked = false;
      void win.loadURL(service + "/").catch(deny);
    }
    function close() {
      void windows.remove(id).then(removed => {
        if (removed && !win.isDestroyed()) win.destroy();
      }).catch(deny);
    }
    const view: View = {
      scope: { ...profile, window: id }, access: documentAccess(), deny,
      navigating() {
        // A newly created window may already have a pending detach offer.
        // Revoke the previous document only on subsequent loads.
        if (!initial) reset();
        initial = false;
      },
      native: {
        send(event) { if (!web.isDestroyed() && view.access.authorized) web.send("orrery:event", event); },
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
      if (!blocked && !event.isMainFrame && allowedResource(service, event.url, "subFrame")) return;
      if (!blocked && event.isMainFrame && event.url === web.getURL() &&
          allowedResource(service, event.url, "mainFrame")) return;
      event.preventDefault();
      if (blocked && event.isMainFrame && event.url === "orrery:retry") connect();
    });
    web.on("console-message", event => event.preventDefault());
    web.on("render-process-gone", deny);
    win.on("page-title-updated", event => event.preventDefault());
    win.on("focus", () => windows.notify(id, { kind: "activated" }));
    win.on("blur", () => windows.notify(id, { kind: "deactivated" }));
    win.on("close", event => {
      event.preventDefault();
      if (windows.connected(id)) windows.notify(id, { kind: "closing" });
      else win.destroy();
    });
    win.on("closed", () => {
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
  console.error("Orrery could not start. Check the service origin and private profile.");
  app.exit(1);
});
