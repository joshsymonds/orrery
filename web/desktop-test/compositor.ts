import { execFileSync, spawn } from "node:child_process";
import { readFileSync, readdirSync, writeFileSync } from "node:fs";
import { randomUUID } from "node:crypto";
import { setImmediate } from "node:timers/promises";
import type { Compositor, InstalledWindow } from "./api";

const root = process.env.HOME!;
const niri = process.env.NIRI_BIN!;
export const app = "io.github.joshsymonds.Orrery";
export async function until<T>(read: () => T | undefined): Promise<T> {
  for (;;) {
    const value = read();
    if (value !== undefined) return value;
    await setImmediate();
  }
}
export function ipc(...args: string[]) {
  return execFileSync(niri, ["msg", "--json", ...args], {encoding:"utf8"});
}
export function windows() {
  return JSON.parse(ipc("windows")) as Array<{
    id:number; app_id:string; title:string; is_floating:boolean; is_focused:boolean;
    layout:{tile_pos_in_workspace_view:[number,number]; window_offset_in_tile:[number,number]; window_size:[number,number]};
  }>;
}
export async function nativeTitle(win: InstalledWindow, title: string) {
  await win.page.waitForFunction(expected => document.title === expected, title);
  return windows().some(w => w.app_id === app && String(w.id) === win.id && w.title === title);
}
export async function start() {
  const child = spawn(niri, ["-c", "web/desktop-test/niri.kdl"], {stdio:"inherit"});
  try {
    const files = await until(() => {
      if (child.exitCode !== null || child.signalCode) throw Error("niri exited");
      const files = readdirSync(root);
      if (files.some(f=>f.endsWith(".sock") && f.startsWith("niri."))) return files;
    });
    process.env.NIRI_SOCKET = root + "/" + files.find(f=>f.startsWith("niri.") && f.endsWith(".sock"));
    process.env.WAYLAND_DISPLAY = files.find(f=>/^wayland-\d+$/.test(f))!;
    if (!JSON.parse(ipc("outputs")).winit) throw Error("nested output");
    return child;
  } catch (error) {
    if (child.exitCode === null && !child.signalCode) child.kill();
    throw error;
  }
}

// XTEST injects into the private Xvfb hosting niri's winit output.
export function input(...events: (string|number[])[]) {
  execFileSync("python3", ["-c", `
import ctypes as c, json, os, sys
x = c.CDLL(os.environ['XTST'])
x.XOpenDisplay.restype = c.c_void_p
d = c.c_void_p(x.XOpenDisplay(None))
if not d: raise RuntimeError("display unavailable")
root = x.XDefaultRootWindow(d)
child = c.c_ulong()
coords = [c.c_int() for _ in range(5)]
x.XQueryPointer(d, root, c.byref(c.c_ulong()), c.byref(child), *[c.byref(v) for v in coords])
if not child.value: raise RuntimeError("missing nested surface")
x.XSetInputFocus(d, child, 2, 0)
x.XSync(d, 0)
for event in json.loads(sys.argv[1]):
    if isinstance(event, list):
        ok = x.XTestFakeMotionEvent(d, 0, *event, 0)
    elif event[1:] == "mouse":
        ok = x.XTestFakeButtonEvent(d, 1, int(event[0]=="+"), 0)
    else:
        key = x.XKeysymToKeycode(d, x.XStringToKeysym(event[1:].encode()))
        ok = key and x.XTestFakeKeyEvent(d, key, int(event[0]=="+"), 0)
    if not ok: raise RuntimeError("input rejected")
    x.XSync(d, 0)
x.XCloseDisplay(d)
`, JSON.stringify(events)]);
}
export const compositor:Compositor = {
  async background(rgb) {
    if (!/^#[\da-f]{6}$/i.test(rgb)) throw Error("invalid background");
    const path=root+"/background.kdl";
    const config=readFileSync("web/desktop-test/niri.kdl","utf8");
    writeFileSync(path,config.replace("layout {",'layout {\n    background-color "'+rgb+'"'));
    ipc("action","load-config-file","--path",path);
  },
  async observe(win:InstalledWindow) {
    const w = windows().find(w=>String(w.id)===win.id && w.app_id===app);
    if (!w) throw Error("no matching niri window");
    const [tx,ty] = w.layout.tile_pos_in_workspace_view;
    const [dx,dy] = w.layout.window_offset_in_tile;
    const [width,height] = w.layout.window_size;
    const file = root+"/"+randomUUID()+".png";
    ipc("action","screenshot-screen","--path",file,"--show-pointer=false");
    const png = await until(()=>{
      if (!readdirSync(root).includes(file.split("/").pop()!)) return;
      const data=readFileSync(file);
      if (data.subarray(-8,-4).toString()==="IEND") return data;
    });
    return {bounds:{x:tx+dx,y:ty+dy,width,height},focused:w.is_focused,png};
  }
};
