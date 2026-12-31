import { Code, ConnectError, createClient } from "@connectrpc/connect";
import { render } from "preact";

import { type AlertBook, emptyBook, endHere, listAlerts, markSeen, takeItem } from "./alertbook";
import type { DesktopSession } from "./desktop/context";
import { connectLabels } from "./desktop/labels";
import { desktopRowReads, resetLivePanes, restoreConversation } from "./desktop/restore";
import { renderClient } from "./fieldworkspace";
import { createClients, createTransport } from "./client";
import { pageDevice, register } from "./device";
import { Tabs } from "./gen/vada/v1/tabs_pb";
import type { HostStatusResponse, Pane } from "./gen/vada/v1/vada_pb";
import { localHeadStore } from "./headfold";
import { watchInbox } from "./inboxtake";
import { listHolds } from "./listholds";
import { loadConversations, loadRows } from "./load";
import { bundledBuild, holdsUnsentText, watchPageBuild } from "./pagebuild";
import { type Viewing, watchPresence } from "./presence";
import { changesRows } from "./refresh";
import { type Address, type Entry, formatAddress, parseAddress } from "./router";
import type { Row } from "./rows";
import { realClock, type SeenWindow } from "./seen";
import { windowTitle } from "./titleparts";
import { noUsage, type UsageData } from "./usagedata";
import { createUsageReads } from "./usageload";

const defaultIntervalMs = 5000;

// How long a stream that failed unavailable waits before it reopens from the last seq it delivered.
const defaultRetryMs = 1000;

// How long an event waits before its reload, so the events of a burst share one reload.
const eventReloadMs = 100;

// The element index.html provides for the page to mount into.
const pageRootId = "app";

interface Loaded {
  rows: Row[];
  error: string;
}

// PageBuild is the build the page was bundled with and how it reloads itself.
export interface PageBuild {
  build: string;
  reload: () => void;
}

// The page's own build and reload: the build scripts/build-web.sh bundled it with, and a reload of the window.
const bundledPage: PageBuild = { build: bundledBuild, reload: () => window.location.reload() };

// A loaded or popped address that names an entry, held until the list its entry is in has answered its first load.
type Held = Address & { entry: Entry };

// pause resolves after ms, or as soon as signal aborts, so stopping the page does not wait out a retry.
function pause(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    if (signal.aborted) return resolve();
    const timer = setTimeout(finish, ms);
    function finish() {
      signal.removeEventListener("abort", finish);
      clearTimeout(timer);
      resolve();
    }
    signal.addEventListener("abort", finish);
  });
}

// coalesced makes the call that runs run, one at a time. A call while a run is in flight starts none. A queued call
// marks one more run, which starts when the one in flight ends, however many queued calls landed meanwhile; any other
// call is dropped. Nothing runs once stopped holds.
// A foreground desktop read can supersede the current request. Polls
// and events then share the new read, even if the old one never finishes.
function coalesced(run: () => Promise<void>, stopped: () => boolean) {
  let flying: Promise<void> | undefined;
  let again = false;
  const go = (queued: boolean, supersede = false): void => {
    if (stopped()) {
      return;
    }
    if (flying && !supersede) {
      again ||= queued;
      return;
    }
    again = false;
    const request = run();
    flying = request;
    void request.finally(() => {
      if (request !== flying) return;
      flying = undefined;
      if (again) go(true);
    });
  };
  return go;
}

// pageStorage is the page's local storage, or null where the browser refuses to give it.
function pageStorage(): Storage | null {
  try {
    return window.localStorage;
  } catch {
    return null;
  }
}

// start renders App into root and loads the rows. Each rows load that reports a seq above 0 opens Events.Watch from it. An
// event that changes no row (changesRows), such as the streaming text of an agent's reply, reloads nothing. The events of a
// burst share one reload after eventReloadMs. The rows load runs one at a time: a reload asked for while one is in flight
// runs once that one ends, however many were asked for meanwhile, except that a tick's reload is dropped. A tick also reads
// the host's status and moves the age labels to the current time, and while the stream is down it reloads the rows too.
// While the stream is open, a tick lists the conversations alone, so a row whose answer now reads archived leaves the inbox
// with no event. A stream that fails unavailable reopens from the last seq it delivered after retryMs. Once the stream ends
// or fails any other way, the poll reloads the rows, and the next successful rows load reopens the stream.
//
// While win's document is hidden the page fetches nothing and holds no stream: hiding it closes Events.Watch and marks
// the page stale, a tick does nothing, a rows load that lands opens no stream, and a page hidden at start opens none.
// When it becomes visible a stale page reads the host, and reloads the rows, whose load reopens Events.Watch. The usage the
// inbox band draws is read by
// createUsageReads, which the page ticks at start, on each tick and on becoming visible, and which makes no call while
// the page is hidden. The host's status is read under its own guard, and a refused read hands App null. The page also reports its input: watchPresence sends each Presence.Report request, its input age and
// the view App shows, and a failed report is dropped. The returned function stops reloading, aborts the stream, stops
// the presence watch, ends the inbox reader and unmounts App. The page's alert inbox is read once at start, and a read
// that fails is read again after retryMs until one answers; its one inbox reader takes the items the inbox sends, and
// each is drawn as the alert it is. The page's address is bound to the URL
// hash: a loaded hash is given to App once the list its entry is in has answered, and falls back to its view when that
// list lacks the entry. App's reports are written to the history, and a popstate applies the address Back or Forward
// lands on.
//
// A page an earlier serve sent reloads itself: once a Host.Status answer names a page build other than page's, the page
// reloads through page.reload at the first moment it is hidden and no text box under root holds unsent text, checked at
// that answer, at each change of visibility, at each input under root and at each tick (watchPageBuild).
export function start(
  root: HTMLElement,
  clients: ReturnType<typeof createClients>,
  intervalMs = defaultIntervalMs,
  retryMs = defaultRetryMs,
  win: SeenWindow = window,
  page: PageBuild = bundledPage,
  desktop?: DesktopSession,
): () => void {
  const session = desktop && { restore: restoreConversation, ...desktop };
  let loaded: Loaded = { rows: [], error: "" };
  // The page's alert inbox: book holds the alerts and their marks that the stack, the notice centre and both bells draw,
  // and alertsFailed is whether the latest Inbox.List failed. alertsRetry is the timer that reads the list again.
  let book: AlertBook = emptyBook;
  let alertsFailed = false;
  let alertsRetry: ReturnType<typeof setTimeout> | undefined;
  let host: HostStatusResponse | null = null;
  let quotaTimer: ReturnType<typeof setTimeout> | undefined;
  let stopped = false;
  let hostLoading = false;
  let owner: string | undefined;
  let beginRows = desktop && desktopRowReads();
  const awaitingOwner = () => !!desktop && owner === undefined;
  let eventTimer: ReturnType<typeof setTimeout> | undefined;
  let stream: AbortController | null = null;
  // The panes of the last full rows load, which a conversations load rebuilds the rows from.
  let lastPanes: Pane[] | null = null;
  // Whether a tick or an event asked for a load while the page was hidden.
  let stale = false;
  // The address App is given, which is undefined until one applies, so App opens nothing before then. holding is the
  // address with an entry that waits on its list's first answer. rowsAnswered is whether the rows have
  // answered their first load, and rowsComplete whether the latest answer was whole.
  let address: Address | undefined;
  let holding: Held | null = null;
  let rowsAnswered = false;
  let rowsComplete = false;
  let panesComplete = false;

  const hidden = () => win.document.visibilityState === "hidden";
  // usage is the latest usage the reads have landed, which App draws in the inbox's band.
  let usage: UsageData = noUsage;
  // usageReads keeps that usage current on the ticks the page makes. Each read that lands draws the page, unless the page
  // has stopped.
  const newUsageReads = (scope = beginRows) => createUsageReads({
    clients,
    hidden,
    now: () => Math.floor(Date.now() / 1000),
    onChange: (data) => {
      if (stopped || scope !== beginRows) {
        return;
      }
      usage = data;
      draw();
    },
  });
  let usageReads = newUsageReads();
  // The phone header's hidden setting, kept in the page's local storage.
  const headStore = localHeadStore(pageStorage());
  const build = watchPageBuild(page.build, hidden, () => holdsUnsentText(root), page.reload);
  const onInput = () => build.check();
  const isStopped = () => stopped;

  // Keep the discovery callback stable across draws, but expire it on a
  // switch even if the same account subsequently signs back in.
  const ownerCallbacks = (scope = beginRows) => ({
    onOwnerChange(status: HostStatusResponse) {
      if (!stopped && scope === beginRows && status.ownerScope !== owner) acceptStatus(status);
    },
    onAlertsSeen(ids: string[], leave: boolean) {
      if (!stopped && scope === beginRows) onAlertsSeen(ids, leave);
    },
  });
  let callbacks = desktop && ownerCallbacks();

  // Sample on every draw (including the first answer). While a snapshot is
  // visible its ages and reset boundaries also move between polls, even if a
  // read hangs. Align to Unix seconds rather than one second after an answer.
  const draw = () => {
    const ms = Date.now();
    if (usage.quota?.rows.size && !hidden() && quotaTimer === undefined) {
      quotaTimer = setTimeout(() => {
        quotaTimer = undefined;
        if (!stopped && !hidden() && usage.quota?.rows.size) draw();
      }, 1000 - ms % 1000);
    }
    render(
      renderClient({
        rows: loaded.rows,
        ...(desktop && { rowsComplete, panesComplete, onOwnerChange: callbacks?.onOwnerChange }),
        answered: rowsAnswered,
        listFailed: loaded.error !== "",
        onRetry: reloadRows,
        onRoleChange: rowsChanged,
        now: Math.floor(ms / 1000),
        clients,
        alerts: book,
        alertsFailed,
        onAlertsSeen: callbacks?.onAlertsSeen ?? onAlertsSeen,
        seenWindow: win,
        host,
        onViewing,
        address,
        onAddress,
        onWindow,
        headStore,
        usage,
      }, session),
      root,
    );
  };

  // listAnswered reports whether the rows have answered whole, which a session, a pane and a project's page wait for. The
  // accounts page and the hosts view are drawn from no list, so they have answered at once.
  const listAnswered = (entry: Entry): boolean => {
    switch (entry.kind) {
      case "session":
      case "pane":
      case "project":
        return rowsComplete;
      case "accounts":
      case "hosts":
        return true;
    }
  };

  // settleAddress decides the held address once the list its entry is in has answered. If that list holds the entry,
  // the address stays as the prop and App opens it. If not, the prop becomes the address's view with no entry, and the
  // URL is replaced with that form.
  const settleAddress = () => {
    if (holding === null || !listAnswered(holding.entry)) {
      return;
    }
    const pending = holding;
    holding = null;
    if (listHolds(pending, loaded.rows)) {
      address = pending;
      return;
    }
    address = { view: pending.view, entry: null };
    window.history.replaceState(null, "", formatAddress(address));
  };

  // takeAddress makes next the address App is given: one with no entry at once, and one with an entry once it is held
  // and settled.
  const takeAddress = (next: Address) => {
    if (next.entry === null) {
      address = next;
      return;
    }
    holding = { view: next.view, entry: next.entry };
    settleAddress();
  };

  // onAddress writes App's reports to the history and nothing else. App reports from an effect and opens any prop whose
  // form differs from the one it shows, so a report fed back as the prop could arrive stale and undo a later change.
  const onAddress = (next: Address, mode: "push" | "replace") => {
    holding = null;
    const form = formatAddress(next);
    if (mode === "push") {
      window.history.pushState(null, "", form);
    } else {
      window.history.replaceState(null, "", form);
    }
  };

  // A wide window opened at the root also shows a conversation. Remember that
  // implicit choice on this history entry, independently of any other tab.
  const onWindow = (label: string, shown: Address) => {
    document.title = windowTitle(label);
    if (window.location.hash || holding || window.history.state?.vada) return;
    if (shown.entry?.kind === "session" || shown.entry?.kind === "pane") {
      window.history.replaceState({ ...window.history.state, vada: formatAddress(shown) }, "", window.location.href);
    }
  };

  // An explicit link takes precedence over a choice saved on the bare entry.
  const windowHash = () => {
    const remembered = window.history.state?.vada;
    return window.location.hash || (typeof remembered === "string" ? remembered : "");
  };

  // onPopState applies the address Back or Forward lands on. The undefined draw opens nothing, and makes the next prop
  // a change of form, so a step back to the form the prop held still opens it.
  const onPopState = () => {
    address = undefined;
    holding = null;
    draw();
    takeAddress(parseAddress(windowHash()));
    draw();
  };

  // Ordinary polls and checkout discovery can both reveal a new account.
  // Start desktop reads only once the first status identifies their owner.
  const acceptStatus = (status: HostStatusResponse | null) => {
    host = status;
    if (desktop && status && owner !== status.ownerScope) {
      owner = status.ownerScope;
      beginRows = desktopRowReads();
      callbacks = ownerCallbacks();
      hostLoading = false;
      resetLivePanes(clients);
      closeStreams();
      clearTimeout(eventTimer);
      eventTimer = undefined;
      loaded = { rows: [], error: "" };
      lastPanes = null;
      rowsAnswered = rowsComplete = panesComplete = false;
      clearTimeout(quotaTimer);
      quotaTimer = undefined;
      usage = noUsage;
      usageReads = newUsageReads();
      reader?.stop();
      clearTimeout(alertsRetry);
      book = emptyBook;
      alertsFailed = false;
      onViewing({ case: undefined });
      render(null, root);
      clients.places.landed(clients.places.take());
      reader = openInbox();
      readAlerts();
      usageReads.tick();
      if (!hidden()) reloadRows();
    }
    draw();
    if (status) build.served(status.pageBuild);
  };

  const loadHostStatus = async () => {
    if (hostLoading) return;
    hostLoading = true;
    const scope = beginRows;
    const status = await clients.host.status({}).catch(() => null);
    if (stopped || scope !== beginRows) return;
    hostLoading = false;
    acceptStatus(status);
  };

  const labels = desktop && connectLabels(desktop.bridge, () => loaded.rows, rows => {
    loaded = { ...loaded, rows };
    draw();
  }, () => reloadRows());

  // A desktop retry or reconnect can overtake a held response. The generation
  // fences the old snapshot even for services that return no sequence.
  const readRows = async () => {
    if (awaitingOwner()) return;
    const scope = beginRows;
    const current = scope?.();
    const generation = labels?.generation();
    const next = await loadRows(clients);
    if (stopped || scope !== beginRows || generation !== labels?.generation()) {
      return;
    }
    if (current && !current(next)) return;
    rowsAnswered = true;
    // A partial list during a restart must not move the cursor, erase a deep link or
    // replace a pane's start time with zero. Keep polling the full lists until they recover.
    rowsComplete = next.complete;
    // loadRows reports an error only when Panes.List itself failed.
    panesComplete = next.error === "";
    if (!rowsComplete && (!desktop || !panesComplete)) {
      if (lastPanes === null) {
        loaded = { ...loaded, error: next.error || "sessions unavailable" };
      }
      if (desktop || lastPanes === null) draw();
      return;
    }
    if (desktop) {
      const identities = new Map(next.panes.map(pane => [`pane:${pane.host}:${pane.id}`, pane.claudeSession]));
      for (const row of next.rows) {
        if (row.kind !== "pane") continue;
        row.expectedSession = row.archiveId;
        if (!row.archiveId) row.liveIdentity = identities.get(row.key);
      }
    }
    if (!rowsComplete) {
      // Refresh live identities without declaring missing conversations gone.
      const live = next.rows.filter(row => row.kind === "pane" && !row.archiveId);
      const replaced = new Set(live.map(row => row.key));
      const retained = loaded.rows.filter(row => row.kind !== "pane" || (row.archiveId && !replaced.has(row.key)));
      loaded = { rows: [...live, ...retained], error: lastPanes ? "" : "sessions unavailable" };
      draw();
      return;
    }
    labels?.refreshTitle(next.rows);
    loaded = { ...loaded, rows: next.rows, error: next.error };
    lastPanes = next.panes;
    settleAddress();
    draw();
    // A seq of 0 is a failed Sessions.List or an empty store; a stream from 0 would replay every stored event, so
    // the poll carries on until a load reports a seq. A hidden page holds no stream; showing it reloads the rows.
    if (stream === null && next.seq > 0n && !hidden()) {
      void watchEvents(next.seq);
    }
  };
  const runRows = coalesced(readRows, isStopped);
  // Browser reloads queue behind an in-flight read. Desktop reloads can overtake it.
  const reloadRows = () => runRows(true, !!desktop);
  // pollRows asks for a rows load that is dropped while one is in flight, as a tick's is: the load in flight is as new
  // as the tick, and the next tick polls again.
  const pollRows = () => runRows(false);
  // runConversations runs one conversations load at a time, and a call while one is in flight is dropped, as a tick's
  // rows load is. A failed list leaves the rows as they were.
  const runConversations = coalesced(async () => {
    const panes = lastPanes;
    if (panes === null) return;
    const rows = await loadConversations(clients, panes);
    if (stopped || rows === null || panes !== lastPanes) {
      return;
    }
    loaded = { ...loaded, rows };
    draw();
  }, isStopped);
  // pollConversations asks for a conversations load that is dropped while one is in flight, as a tick's is.
  const pollConversations = () => runConversations(false);
  // Conversation status and Events.Watch may announce the same change.
  // Share the burst timer and poll queue across every retained tab.
  const rowsChanged = () => {
    if (hidden()) {
      stale = true;
      return;
    }
    if (eventTimer !== undefined) {
      return;
    }
    eventTimer = setTimeout(() => {
      eventTimer = undefined;
      if (stopped) {
        return;
      }
      if (hidden()) {
        stale = true;
        return;
      }
      runRows(true);
    }, eventReloadMs);
  };

  // watchEvents streams the events after seq and holds the stream slot while it does. A stream that fails unavailable
  // reopens from the last seq it delivered after retryMs, still holding the slot, so the poll does not open a second
  // stream meanwhile. Any other end leaves the poll to reload and reopen the stream.
  const watchEvents = async (after: bigint) => {
    const controller = new AbortController();
    stream = controller;
    let seq = after;
    try {
      while (!stopped && !controller.signal.aborted) {
        try {
          for await (const event of clients.events.watch({ after: seq }, { signal: controller.signal })) {
            if (stopped || controller.signal.aborted) {
              return;
            }
            seq = event.seq;
            if (changesRows(event)) rowsChanged();
          }
          return;
        } catch (error) {
          if (ConnectError.from(error).code !== Code.Unavailable) {
            return;
          }
        }
        await pause(retryMs, controller.signal);
        // A live role hint may share the drained cursor and is not replayed.
        if (!controller.signal.aborted && !hidden()) runRows(true);
      }
    } finally {
      if (stream === controller) {
        stream = null;
      }
    }
  };

  // The view App shows is kept for the presence watch, which reads it at each report. A change of it
  // sends at once while the page is visible and focused. The watch is made before the first draw, so onViewing never meets no watch.
  let viewing: Viewing = { case: undefined };
  const presence = watchPresence(
    win,
    (request) => {
      // A failed report is dropped without a page error; the next input sends again.
      void clients.presence.report(request).catch(() => undefined);
    },
    realClock,
    () => viewing,
  );
  const onViewing = (next: Viewing) => {
    viewing = next;
    presence.viewChanged();
  };

  // closeStreams ends Events.Watch. The stream slot is freed at once, so the rows load that showing the page starts
  // reopens Events.Watch even before the aborted stream has wound down.
  const closeStreams = () => {
    stream?.abort();
    stream = null;
  };

  // onAlertsSeen marks the alerts the owner has seen on this device, and takes them off the stack when leave is true.
  // It draws the page, then sends the seen acks at the time now, unix seconds.
  const onAlertsSeen = (ids: string[], leave: boolean) => {
    book = markSeen(book, ids);
    if (leave) {
      book = endHere(book, ids);
    }
    draw();
    reader?.seen(ids, BigInt(Math.floor(Date.now() / 1000)));
  };

  // readAlerts reads Inbox.List. A read that fails sets the notice centre's failed note, and is read again after retryMs,
  // until one answers. Nothing else reads the list again.
  const readAlerts = (): void => {
    const scope = beginRows;
    clients.inbox.list({}).then(
      (response) => {
        if (stopped || scope !== beginRows) {
          return;
        }
        book = listAlerts(book, response.alerts);
        alertsFailed = false;
        draw();
      },
      () => {
        if (stopped || scope !== beginRows) {
          return;
        }
        alertsFailed = true;
        draw();
        alertsRetry = setTimeout(readAlerts, retryMs);
      },
    );
  };

  // reader is the page's one inbox reader. Each alert or cleared item it takes is applied to the book and drawn, and its
  // seen acks go out through onAlertsSeen. The outbox takes each receipt, and the reader's Acks carry the places of the
  // conversations the page follows.
  if (desktop) clients.outbox.coordinate(navigator.locks);
  const openInbox = () => {
    const storage = pageStorage();
    // A window still on the previous account can keep broadcasting and advancing its cursor.
    const prefix = JSON.stringify(["vada.device.inbox", owner]);
    const device = desktop ? {
      locks: navigator.locks,
      channel: new BroadcastChannel(prefix),
    } : undefined;
    const cursor = desktop && storage ? {
      getItem: (key: string) => storage.getItem(prefix + key),
      setItem: (key: string, value: string) => storage.setItem(prefix + key, value),
    } : storage;
    return watchInbox(clients.inbox, cursor, clients.places, (response) => {
      clients.outbox.take(response);
      book = takeItem(book, response.item);
      draw();
    }, undefined, device);
  };
  let reader = desktop ? undefined : openInbox();

  // onVisibility closes the streams of a page that is hidden and marks it stale, and reloads a stale page as it becomes
  // visible: the host and the rows, which reopen Events.Watch.
  const onVisibility = () => {
    if (stopped) {
      return;
    }
    if (hidden()) {
      clearTimeout(quotaTimer);
      quotaTimer = undefined;
      closeStreams();
      stale = true;
      build.check();
      return;
    }
    draw();
    if (!awaitingOwner()) usageReads.tick();
    if (!stale) {
      return;
    }
    stale = false;
    void loadHostStatus();
    reloadRows();
  };

  const loadedHash = windowHash();
  if (!desktop && loadedHash !== "") {
    takeAddress(parseAddress(loadedHash));
  }
  if (!desktop) window.addEventListener("popstate", onPopState);
  win.document.addEventListener("visibilitychange", onVisibility);
  root.addEventListener("input", onInput);
  draw();
  if (hidden()) {
    stale = true;
  } else {
    if (!desktop) reloadRows();
    void loadHostStatus();
  }
  if (!desktop) {
    usageReads.tick();
    readAlerts();
  }
  const timer = setInterval(() => {
    build.check();
    if (hidden()) {
      stale = true;
      return;
    }
    void loadHostStatus();
    if (!awaitingOwner()) usageReads.tick();
    // Installed titles include pane labels, absent from the conversations-only poll.
    if (desktop || stream === null || !rowsComplete) {
      pollRows();
    } else {
      pollConversations();
    }
    draw();
  }, intervalMs);

  return () => {
    stopped = true;
    labels?.close();
    if (desktop) resetLivePanes(clients);
    window.removeEventListener("popstate", onPopState);
    win.document.removeEventListener("visibilitychange", onVisibility);
    root.removeEventListener("input", onInput);
    presence.stop();
    clearInterval(timer);
    clearTimeout(quotaTimer);
    clearTimeout(eventTimer);
    clearTimeout(alertsRetry);
    closeStreams();
    reader?.stop();
    render(null, root);
  };
}

// Importing this module in a test has no DOM to mount into, so it starts nothing.
const mount = globalThis.document?.getElementById(pageRootId);
if (mount) {
  // Every load registers the page's device before start opens a stream, and before the inbox is taken from. A
  // registration that is refused is dropped, and the page starts all the same: a call the server refuses as
  // unregistered registers the device again.
  const device = pageDevice();
  const transport = createTransport({ device });
  const clients = createClients(transport);
  void register(clients.devices, device)
    .catch(() => undefined)
    .then(() => {
      const bridge = window.vadaDesktop;
      start(mount, clients, undefined, undefined, window, bundledPage, bridge ? { bridge, tabs: createClient(Tabs, transport) } : undefined);
    });
}
