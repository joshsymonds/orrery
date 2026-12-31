import { randomUUID } from "node:crypto";
import {
  appId, version, validWorkspace, type Command, type HostEvent, type Profile, type WindowState, type Workspace,
} from "../web/src/desktop/contracts";
import { Authority } from "./authority";
import type { WindowHost } from "./main";
import type { WorkspaceStore } from "./state";

type Transfer = Extract<Command, { kind: "transfer" }>;

export function move(state: Workspace, offer: Transfer, destination: string): Workspace | null {
  const source = state.windows.find(w => w.id === offer.window);
  const target = state.windows.find(w => w.id === destination);
  const tab = source?.tabs.find(t => t.id === offer.tab);
  if (!source || !target || !tab || source === target ||
      destination !== offer.destination || state.revision !== offer.revision) return null;
  const tabs = source.tabs.filter(t => t !== tab);
  const selected = source.selected === tab.id ? tabs[0]?.id ?? null : source.selected;
  return { ...state, revision: state.revision + 1, windows: state.windows.map(w =>
    w === source ? { ...source, tabs, selected, pins: source.pins.filter(id => id !== tab.id) } :
    w === target ? { ...target, tabs: [...target.tabs, tab], selected: tab.id,
      pins: source.pins.includes(tab.id) ? [...target.pins, tab.id] : target.pins } : w) };
}

function empty(id: string): WindowState {
  return { id, tabs: [], pins: [], selected: null, recent: [] };
}

export interface NativeWindow {
  send(event: HostEvent): void;
  focus(): void;
  focused(): boolean;
  close(): void;
  title(value: string): void;
}

type Body<T> = T extends HostEvent ? Omit<T, "version" | "appId" | keyof Profile | "window" | "request"> : never;

export class Windows {
  private clients = new Map<string, NativeWindow>();
  private closing = new Map<string,string>();
  private pending = new Map<string, Transfer>();
  private used = new Set<string>();
  private queue = Promise.resolve();
  private state: Workspace;

  constructor(private store: WorkspaceStore, profile: Profile, private open: (id: string) => void) {
    this.state = { version, appId, ...profile, revision: 0, windows: [empty(randomUUID())] };
  }

  async start() {
    const saved = await this.store.read(this.state);
    if (saved) {
      if (!validWorkspace(saved, this.state)) throw new Error("Invalid workspace");
      this.state = saved.windows.length ? saved : { ...saved, windows: this.state.windows };
    }
    for (const w of this.state.windows) this.open(w.id);
  }

  private event(window: string, body: Body<HostEvent>, request: string = randomUUID()): HostEvent {
    const { service, profile } = this.state;
    return { version, appId, service, profile, window, request, ...body };
  }

  notify(id: string, body: Body<HostEvent>) {
    this.clients.get(id)?.send(this.event(id, body));
  }

  disconnect(id: string) {
    this.clients.delete(id);
    this.closing.delete(id);
    for (const offer of this.pending.values()) {
      if (offer.window === id || offer.destination === id) this.finish(offer, "cancelled");
    }
  }

  private offer(c: Transfer) {
    this.notify(c.destination, { kind: "offer", transfer: c.transfer, tab: c.tab, source: c.window,
      ...("live" in c ? {live:c.live} : {}) });
  }

  private finish(offer: Transfer, kind: "committed" | "cancelled") {
    this.pending.delete(offer.transfer);
    for (const id of [offer.window, offer.destination]) {
      this.notify(id, { kind, transfer: offer.transfer, revision: this.state.revision });
    }
  }

  private pinned(win: WindowState, owner?: string) {
    return win.tabs.some(tab => win.pins.includes(tab.id) && (!owner || tab.owner === owner));
  }

  // Closing a window only closes the current account's tabs. Relocate
  // parked tabs and their Undo history in the same durable transaction.
  async remove(id: string) {
    return this.serial(async () => {
      const owner = this.closing.get(id);
      this.closing.delete(id);
      const win = this.state.windows.find(w => w.id === id);
      if (!win || this.pinned(win,owner)) return false;
      const remaining = this.state.windows.filter(w => w !== win);
      if (!remaining.length) return true;
      const dest = remaining[0];
      const parked = win.tabs.filter(t => owner && t.owner !== owner);
      remaining[0] = {...dest,tabs:[...dest.tabs,...parked],
        selected:dest.selected ?? parked[0]?.id ?? null,
        pins:[...dest.pins,...win.pins],
        recent:[...dest.recent,...win.recent.filter(t => owner && t.owner !== owner)]};
      return this.save(remaining);
    });
  }

  private serial<T>(fn: () => Promise<T>) {
    const result = this.queue.then(fn);
    this.queue = result.then(() => undefined, () => undefined);
    return result;
  }

  private async save(windows: WindowState[]) {
    const next = { ...this.state, windows, revision: this.state.revision + 1 };
    if (!validWorkspace(next, this.state)) return false;
    const result = await this.store.compareAndSwap(this.state, this.state.revision, next);
    this.state = result.state;
    for (const id of this.clients.keys()) this.notify(id, { kind: "snapshot", state: this.state });
    return result.result === "committed";
  }

  connected(id: string) {
    return this.clients.has(id);
  }

  bind(client: NativeWindow, current: () => boolean): WindowHost {
    const ledger = new Authority();
    return {
      store: this.store,
      dispatch: (sender, command) => {
        if (!ledger.admit(sender, command)) {
          return Promise.resolve(this.event(sender.window, { kind: "refused" }));
        }
        return this.dispatch(command, client, current);
      },
    };
  }

  private dispatch(c: Command, client: NativeWindow, current: () => boolean) {
    return this.serial(async () => {
      const reply = (body: Body<HostEvent>) => this.event(c.window, body, c.request);
      const refused = reply({ kind: "refused" });
      const ok = reply({ kind: "ok" });
      const own = this.state.windows.find(w => w.id === c.window);
      if (!current() || !own) return refused;
      if (c.kind === "hello") {
        const first = !this.clients.has(c.window);
        this.clients.set(c.window, client);
        this.notify(c.window, { kind: "snapshot", state: this.state });
        this.notify(c.window, { kind: client.focused() ? "activated" : "deactivated" });
        if (first) {
          for (const offer of this.pending.values()) {
            if (offer.destination === c.window) this.offer(offer);
          }
        }
        const welcome = reply({ kind: "welcome", capabilities: c.requested });
        // Invoke replies and the notification channel can overtake each other.
        // End the initial batch on the same channel as snapshot and offers.
        client.send(welcome);
        return welcome;
      }
      if (this.clients.get(c.window) !== client) return refused;
      switch (c.kind) {
        case "title":
          client.title(c.title.replace(/\p{Cc}/gu, ""));
          return ok;
        case "activate":
          client.focus();
          return ok;
        case "close": {
          const owner = "owner" in c ? c.owner : own.tabs.find(t => t.id === own.selected)?.owner;
          if (this.pinned(own,owner)) return refused;
          if (owner) this.closing.set(c.window,owner);
          client.close();
          return ok;
        }
        case "create":
          if (this.state.windows.some(w => w.id === c.newWindow) ||
              !await this.save([...this.state.windows, empty(c.newWindow)])) return refused;
          this.open(c.newWindow);
          return ok;
        case "update":
          if (c.revision !== this.state.revision) {
            this.notify(c.window, { kind: "snapshot", state: this.state });
            return reply({ kind: "conflict" });
          }
          if (own.pins.some(id => !c.next.tabs.some(t => t.id === id))) return refused;
          return await this.save(this.state.windows.map(w => w === own ? c.next : w))
            ? ok : reply({ kind: "conflict" });
        case "transfer":
          if (this.used.has(c.transfer)) return refused;
          // Record the pending move before opening a new renderer. Its
          // first hello can then never race an empty-window home edit.
          if ("create" in c) {
            if (c.revision !== this.state.revision || !own.tabs.some(t => t.id === c.tab) ||
                this.state.windows.some(w => w.id === c.destination) ||
                !await this.save([...this.state.windows,empty(c.destination)])) return refused;
            this.used.add(c.transfer);
            this.pending.set(c.transfer,{...c,revision:this.state.revision});
            this.open(c.destination);
            return ok;
          }
          if (!move(this.state, c, c.destination)) return refused;
          this.used.add(c.transfer);
          this.pending.set(c.transfer, c);
          this.offer(c);
          return ok;
        case "ack": {
          const offer = this.pending.get(c.transfer);
          if (!offer || offer.destination !== c.window) return refused;
          const next = c.decision === "accept" && move(this.state, offer, c.window);
          const committed = next && await this.save(next.windows);
          this.finish(offer, committed ? "committed" : "cancelled");
          return reply({ kind: committed ? "committed" : "cancelled", transfer: c.transfer,
            revision: this.state.revision });
        }
      }
    });
  }
}
