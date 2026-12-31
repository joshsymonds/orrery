import { Code, ConnectError } from "@connectrpc/connect";
import type { JSX } from "preact";
import { createPortal } from "preact/compat";
import { useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from "preact/hooks";

import { DesktopContext } from "./desktop/context";
import { durableSession, rowTarget } from "./desktop/contracts";
import { overlayOpen, plainEscape, ReaderFocus, readyReader, selectedOwner, visible, writable } from "./desktop/focus";
import { ownsRow } from "./desktop/restore";
import { renderRetained } from "./desktop/retained";
import { openConversationTab, tabActions } from "./desktop/tabs";
import { AccountsPage } from "./accountspage";
import { renameable, renameConversation, renameNote } from "./desktop/labels";
import * as actions from "./actions";
import type { Clients } from "./actions";
import { ActivityLines } from "./activitylines";
import { type AlertBook, centreRows, emptyBook, unreadCount, unseenIds } from "./alertbook";
import { type AskTarget, conversationAsk } from "./askmodel";
import { type AskState, askKey, observe, press, settle } from "./askstate";
import { type DockHandle } from "./dock";
import { type Conversation, shownConversation } from "./conversation";
import { ConvoRow, type RunItem } from "./convorow";
import { findMatches } from "./find";
import { follow, type Trouble } from "./follow";
import type { NoticeKey } from "./gen/vada/v1/notice_pb";
import type { HostStat, HostStatusResponse } from "./gen/vada/v1/vada_pb";
import type { UsageSessionTotal } from "./gen/vada/v1/usage_pb";
import { Icon, stateWord } from "./glyphs";
import { type HeadStore, memoryHeadStore } from "./headfold";
import { type HeldMove, type HeldThing, heldMove } from "./held";
import { HeldCard, type HeldPill, HeldSheet } from "./heldcard";
import { hostsToChoose, liveHosts } from "./hostreach";
import { HostsView } from "./hostsview";
import { type HostSight, heardWords, hostOffline, sightOf } from "./hostreach";
import type { FieldReading } from "./fieldreading";
import { Inbox } from "./inbox";
import { InboxRail } from "./inboxrail";
import { ageText, InboxRow, type RowMore } from "./inboxrow";
import type { BoxOpen, EscapeTarget } from "./keymap";
import { listHolds } from "./listholds";
import { type Move, movesBetween, type Placed, spotsOf } from "./moves";
import { NoticeCentre } from "./noticecentre";
import { type NoticeFields, noticeHead } from "./noticewords";
import { NewPanel } from "./picker";
import { type Viewing, viewingOf } from "./presence";
import { ProjectPage } from "./projectpage";
import { Scheduled } from "./scheduled";
import { ScheduleForm, type ScheduleTarget } from "./scheduleform";
import { countSchedules, pending as pendingSchedule, scheduleProject, schedulesOf, useSchedules } from "./schedules";
import type { ScheduleRun } from "./gen/vada/v1/schedules_pb";
import { engineLabel } from "./harness";
import { newestItemKey, type ReaderHandle } from "./reader";
import { flyoutOf, type FlyoutRow, railTiles } from "./railtiles";
import { type Address, type Entry, formatAddress, type View } from "./router";
import type { Row } from "./rows";
import { realClock, type SeenClock, type SeenWindow, watchSeen } from "./seen";
import { type Sending, type SentText, sendingEntry, unsentEntries, withoutTexts } from "./sending";
import {
  type AskCalls,
  type AskNote,
  type ColumnHead,
  type FindState,
  headState,
  ReaderColumn,
  sessionGoal,
} from "./readercolumn";
import { RenameField } from "./renamefield";
import { Sheet } from "./sheet";
import { Starter } from "./starter";
import { startedSession, useStartedSessions } from "./started";
import { RunningCard, runningPill, runningThingOf, runningTitle } from "./runningcard";
import { SidePanel } from "./sidepanel";
import type { StripHost } from "./strip";
import { lastPathElement } from "./titleparts";
import { TitleRow } from "./titlerow";
import { Toast } from "./toast";
import { buildTree, checkoutKey, type Convo, type Project, projectCheckout, projectOf, scheduleRoutes, withProjects } from "./tree";
import { countsOf, type Narrow, narrow as narrowTree, projectWaiting, search as searchTree } from "./treefilter";
import { UsageDetail, UsageStrip, usageGroups } from "./desktop/usage";
import { snapshotView, UsageBand } from "./usageband";
import type { UsageData } from "./usagedata";
import { useUsage } from "./usageload";
import { bandRows, defaultRow, spendTotals } from "./usagemodel";
import { UsagePanel } from "./usagepanel";
import { defaultWords, UsagePopover } from "./usagepopover";
import { projectQuota } from "./usagequotaview";
import { UsageReadout } from "./usagereadout";
import { activityOf, type WorkConversation } from "./work";

interface Flyout {
  key: string;
}

// The conversation the reader holds, with the row key it belongs to, so a row never shows another row's transcript.
interface Stream {
  key: string;
  conversation: Conversation;
}

// The cursor is held by entry key, so it survives new entries. index is where it sat, used when its entry leaves.
interface Cursor {
  key: string;
  index: number;
  // A deliberately empty reader must stay empty across list refreshes.
  cleared?: true;
}

// A pending open is the entry an opened address names, with the view it names. The entry is decided only in a pass whose
// view is that view.
interface PendingOpen {
  view: View;
  entry: Entry;
}

// A running thing opened as a held card: its id, which is its background task's, and the entry the
// cursor rested on when it opened, which holds it while the cursor rests there.
interface OpenedRunning {
  id: string;
  cursor: string;
}

// The row the palette answered: the pane Picker.Run answered, or the session Control.Start started, by its kind and id.
interface PendingTarget {
  started?: boolean;
  kind: Row["kind"];
  id: string;
}

// The place the Starter opens with: the folder and the host typed into it. Both are absent for a blank form.
interface StarterPlace {
  folder?: string;
  host?: string;
}

// The toast's notice: the row an archive under 760px just archived, which Undo unarchives; or the default account a
// Use set, which says so and offers no action. A list answer that moves rows leaves no toast: the moved rows are marked
// in the list, and nothing is drawn over the page.
type ToastNotice =
  | { kind: "archived"; row: Row }
  | { kind: "usage"; text: string };

// The note a page's More menu left under a row's title row, which names the row it is for.
interface HeadNote {
  key: string;
  text: string;
}

const noHeadNote: HeadNote = { key: "", text: "" };

const stateWorking = "working";
// The prefix of a running thing's key in the tree and on the rail: running:<id>.
const runningPrefix = "running:";
const noProjectText = "Nothing in the inbox is in this project.";
const seenFailedText = "could not mark seen";
// noAskNote is the Ask note of no call: no key, and no reason.
const noAskNote: AskNote = { key: "", text: "" };
const takeBackFailedText = "could not take the queued messages back";
const interruptFailedText = "could not interrupt";
const archiveFailedText = "could not change archive";
const noAnswerText = "the server did not answer";
// The codes a call's failure reads as the server not answering.
const noAnswerCodes = new Set([Code.Unavailable, Code.DeadlineExceeded, Code.Unknown]);
// How long the toast stays, in milliseconds on the App's clock, when neither of its actions is pressed first.
const toastMs = 5000;

// The query of the wide layout, the same one style.css's wide block uses. Only that layout collapses the inbox to its
// rail: a narrower window always draws it as the stacked layout does.
const wideQuery = "(min-width: 760px)";

// The query of the layout at 1250px and under, where a held card takes the room of
// the inbox, which draws as its rail.
const overlayQuery = "(max-width: 1250px)";

// The query of reduced motion, the one tokens.css's reduced block uses. While it matches, a moved row is drawn with no
// mark, and still lands in its new place.
const reduceQuery = "(prefers-reduced-motion: reduce)";
// How long a moved row's mark stays, in milliseconds on the App's clock: the layout move's length in tokens.css.
const moveMs = 280;

// The call an App makes for seen alerts when none is given: it makes none.
const noAlertsSeen = (): void => {};

export function App(props: AppProps) {
  const view = useContext(DesktopContext);
  // A focus change while restoration is pending cancels the same intent
  // that the eventual composer will consume.
  const [focus] = useState(() => new ReaderFocus());
  const activeView = !props.suspended && props.fieldThread?.active !== false && (!view || !!selectedOwner(view));
  useLayoutEffect(() => {
    if (!activeView) return;
    document.addEventListener("focusin", focus.cancel);
    document.addEventListener("pointerdown", focus.cancel);
    return () => {
      document.removeEventListener("focusin", focus.cancel);
      document.removeEventListener("pointerdown", focus.cancel);
    };
  }, [focus, activeView]);
  return view ? renderRetained(view, props, LiveApp, focus) : <LiveApp {...props} focus={focus} />;
}

interface AppProps {
  onSeen?: (row: Row) => void;
  onField?: (row: Row | null) => void;
  suspended?: boolean;
  fieldThread?: FieldReading;
  onSessionStarted?: (row: Row) => void;
  rowsComplete?: boolean;
  restoredRow?: Row;
  onTargetChanged?: () => void;
  rows: Row[];
  // Whether the rows have answered their first load. Until they have, the inbox says loading.
  answered?: boolean;
  // Whether the latest rows load failed. While it has, the inbox says the server did not answer, in place of the tree,
  // and onRetry loads the rows again.
  listFailed?: boolean;
  onRetry?: () => void;
  onRoleChange?: () => void;
  now: number;
  clients: Clients;
  seenClock?: SeenClock;
  seenWindow?: SeenWindow;
  // alerts is the page's alert inbox: the notice centre and both bells are drawn from it.
  alerts?: AlertBook;
  // onAlertsSeen receives the alert ids and whether a specific notice was opened.
  onAlertsSeen?: (ids: string[], leave: boolean) => void;
  // alertsFailed is whether the latest read of the alert inbox failed, which the notice centre says.
  alertsFailed?: boolean;
  host?: HostStatusResponse | null;
  onOwnerChange?: (status:HostStatusResponse) => void;
  panesComplete?: boolean;
  onViewing?: (viewing: Viewing) => void;
  address?: Address;
  onWindow?: (label: string, shown: Address) => void;
  onAddress?: (address: Address, mode: "push" | "replace") => void;
  headStore?: HeadStore;
  // The page owns the inventory, even before its first answer. Only standalone rails read on collapse.
  usage?: UsageData;
}

function LiveApp({
  suspended, onField, onSeen, fieldThread,
  focus,
  restoredRow,
  onTargetChanged,
  rows: inventoryRows,
  onSessionStarted,
  answered = true,
  listFailed = false,
  onRetry,
  onRoleChange,
  now,
  clients,
  seenClock,
  seenWindow,
  alerts = emptyBook,
  onAlertsSeen = noAlertsSeen,
  alertsFailed = false,
  host = null,
  onViewing,
  address,
  onAddress,
  onWindow,
  headStore,
  usage: pageUsage,
}: AppProps & { focus: ReaderFocus }) {
  const openTab = useContext(tabActions);
  const desktop = useContext(DesktopContext);
  const [browsing, browse] = useState(false);
  const owner = suspended || fieldThread?.active === false ? null : desktop ? selectedOwner(desktop) : "browser";
  const activeView = !!owner;
  const local = useStartedSessions(inventoryRows);
  const listedRows = local.rows;
  // sight is each listed host's entry by name: the page judges each host offline, or says when it was last heard, at its clock.
  const sight = useMemo(() => sightOf(host), [host]);
  // rows are the listed rows, with each row on a host the page judges offline at now marked so. Judged again as the clock moves.
  const rows = useMemo(() => markOffline(listedRows, sight, now), [listedRows, sight, now]);
  const [view, setView] = useState<View>(restoredRow?.archived ? "archived" : "inbox");
  const [cursor, setCursor] = useState<Cursor>({ key: restoredRow?.key ?? "", index: 0 });
  // The search text while the search field is open, and null while it is shut.
  const [searchText, setSearchText] = useState<string | null>(null);
  // The chip the tree is narrowed by.
  const [narrowBy, setNarrowBy] = useState<Narrow>("");
  // The focus the search field takes once the render that draws it has run.
  const focusSearch = useRef(false);
  // Whether the notice centre is open. Its opener sets it; the centre is drawn from it.
  const [noticesOpen, setNoticesOpen] = useState(false);
  const [open, setOpen] = useState(false);
  // Whether the strips under the title rows are drawn. m hides and shows every one of them.
  const [stripsShown, setStripsShown] = useState(true);
  // Whether a row has been opened by a click or Enter. Under 760px an opened entry's page
  // draws alone, in the list's place; at 760px and wider it changes nothing about the inbox.
  const [rowOpened, setRowOpened] = useState(!!restoredRow);
  // Whether the inbox is collapsed to its rail, which the inbox foot's control, the rail's mark and b set. It holds
  // through openings, views and a narrowing below 760px, where the stacked layout draws the inbox whatever it holds.
  const [inboxCollapsed, setInboxCollapsed] = useState(false);
  // The flyout open beside a collapsed inbox's rail, if any.
  const [flyout, setFlyout] = useState<Flyout | null>(null);
  // Whether the window is wide, read at mount and followed on the query's change event. A window narrowed below 760px
  // closes any flyout, and keeps rowOpened and the collapse, so widening it again shows the inbox as it was.
  const [wideWindow, setWide] = useState(() => window.matchMedia(wideQuery).matches);
  // Split tabs give each side its own Back button instead of two permanent inboxes.
  const wide = wideWindow && desktop?.tab.panes.length !== 2;
  useEffect(() => {
    const query = window.matchMedia(wideQuery);
    const follow = () => {
      setWide(query.matches);
      if (!query.matches) {
        setFlyout(null);
      }
    };
    query.addEventListener("change", follow);
    return () => {
      query.removeEventListener("change", follow);
    };
  }, []);
  // Whether the window is at 1250px or narrower, read at mount and followed on the query's change event.
  const [overlay, setOverlay] = useState(() => window.matchMedia(overlayQuery).matches);
  useEffect(() => {
    const query = window.matchMedia(overlayQuery);
    const sync = () => setOverlay(query.matches);
    query.addEventListener("change", sync);
    return () => {
      query.removeEventListener("change", sync);
    };
  }, []);
  // Whether reduced motion is asked for, read at mount and followed on the query's change event. While it is, a moved row
  // draws no mark.
  const [reduced, setReduced] = useState(() => window.matchMedia(reduceQuery).matches);
  useEffect(() => {
    const query = window.matchMedia(reduceQuery);
    const sync = () => setReduced(query.matches);
    query.addEventListener("change", sync);
    return () => {
      query.removeEventListener("change", sync);
    };
  }, []);
  // Whether the session finder is open.
  const [pickerOpen, setPickerOpen] = useState(false);
  // The Starter's place while it is open, or null while it is shut. N, the inbox's New, a folder row and New session
  // here open it. The palette and the Starter are never open together: opening the palette shuts the Starter.
  const [starter, setStarter] = useState<StarterPlace | null>(null);
  useEffect(() => {
    if (pickerOpen) {
      setStarter(null);
    }
  }, [pickerOpen]);
  // The key of the project whose page is open, which a project's head or an address opens.
  const [projectSource, setProjectSource] = useState("");
  const [projectKey, setProjectKey] = useState<string | null>(null);
  // The id of the schedule drawn unfolded on the project's page, and what the schedule form is open for.
  const [openSchedule, setOpenSchedule] = useState("");
  const [scheduling, setScheduling] = useState<ScheduleTarget | null>(null);
  // Whether the accounts and routes page is open: the gear in the inbox foot opens it, and the address #/accounts names it.
  // It takes the conversation's place, and any navigation shuts it.
  const [accountsOpen, setAccountsOpen] = useState(false);
  // Whether the hosts view is open: the inbox head's Hosts control opens it, and the address #/hosts names it. Like the
  // accounts page it takes the conversation's place, and any navigation shuts it.
  const [hostsOpen, setHostsOpen] = useState(false);
  // The row the palette answered, which the cursor moves to once the loaded rows hold it: the pane Picker.Run
  // answered, or the session Control.Start started.
  const [pending, setPending] = useState<PendingTarget | null>(null);
  // Lay out the first snapshot even in a background tab so restore can
  // position it. Defer subsequent stream redraws until selection.
  const showing = useRef(true);
  showing.current = !desktop || desktop.window.selected === desktop.tab.id;
  const latestStream = useRef<Stream | null>(null);
  const [, refreshStream] = useState<Stream>();
  const stream = latestStream.current;
  // The rows the cursor has rested on, each with its own composer, so a draft waits where it was typed. A row stays
  // here while it is missing from the list, as it is for a poll whose list call failed, so its draft is not lost.
  const [visited, setVisited] = useState<Row[]>([]);
  const inputRef = useRef<HTMLInputElement>(null);
  const composerInputs = useRef(new Map<string, HTMLTextAreaElement>());
  // The handles of the cursor's and the pinned row's composers, by row key, which an Escape calls.
  const composerHandles = useRef(new Map<string, DockHandle>());
  const pinnedHandles = useRef(new Map<string, DockHandle>());
  // The handles of the cursor's and the pinned column's readers. An empty reply box's Page Up and Page Down page them.
  const cursorReader = useRef<ReaderHandle | null>(null);
  const pinnedReader = useRef<ReaderHandle | null>(null);
  // The row pinned beside the list, with its own stream. The rows that have been pinned each keep a composer, as the
  // visited rows do, so a draft or a failed send survives the pin's close and its reopening on that row.
  const [pinned, setPinned] = useState<Row | null>(null);
  const [pinStream, setPinStream] = useState<Stream | null>(null);
  // What keeps a followed row's conversation from being current, by reader key: a refusal, which is not asked for again
  // until its row is followed afresh, a failing stream follow is trying again, or an earlier page that failed. Its
  // reader says why. A row followed afresh starts with none.
  const [troubles, setTroubles] = useState<Map<string, Trouble>>(() => new Map());
  const [pinnedRows, setPinnedRows] = useState<Row[]>([]);
  const pinnedInputs = useRef(new Map<string, HTMLTextAreaElement>());
  // The find bars of the cursor's and the pinned column, each open on the row it was opened on. null is a shut bar.
  const [cursorFind, setCursorFind] = useState<FindState | null>(null);
  const [pinnedFind, setPinnedFind] = useState<FindState | null>(null);
  // An explicit opening also focuses the composer when the row was already selected.
  const [boxOpened, setBoxOpened] = useState<BoxOpen | null>(null);
  // The older page of each followed stream. Its reader calls it at the reader's top, to load the page before its oldest
  // item; each follow effect sets its own.
  const cursorOlder = useRef<() => void>(() => {});
  const pinnedOlder = useRef<() => void>(() => {});
  const handler = useRef<(event: KeyboardEvent) => void>();
  // A service can reply again in the same second. Its successful read covers only
  // this list's row. A late success for a replaced row must not overwrite a newer read.
  const latestRows = useRef(rows);
  latestRows.current = rows;
  // Ordinary rows stay read until their changed time advances.
  const [seenWritten, setSeenWritten] = useState<Map<string, number | WeakRef<Row>>>(() => new Map());
  const [seenError, setSeenError] = useState("");
  // The answer's life for the middle conversation's own question, and the note its Ask's last call left.
  const [askState, setAskState] = useState<AskState>({ phase: "idle" });
  const [askNote, setAskNote] = useState<AskNote>(noAskNote);
  // The fixed lines an Escape leaves when taking queued messages back or interrupting a row fails, one per failure.
  const [escapeErrors, setEscapeErrors] = useState<string[]>([]);
  // The headless session rows the owner has interrupted, by row key, each with the turn_since its stream held at the press
  // (0 when no stream held one). A marked row reads interrupting on its dock's line while the list still says it is
  // working. The mark clears once the row's stream reports interrupting or a turn other than the one held, or once the
  // list no longer says working.
  const [interrupts, setInterrupts] = useState<Map<string, number>>(() => new Map());
  const [archiveError, setArchiveError] = useState("");
  // The toast's notice: the row an archive under 760px just archived, or the moves a list answer made. Each notice makes its
  // own object, so a later one replaces the toast and restarts its lifetime.
  const [toast, setToast] = useState<ToastNotice | null>(null);
  // The per-device store the hidden header is kept in, read once, and whether the header is hidden now. The note a More
  // menu's archive left is under the title row of the row it names.
  const [keptHead] = useState<HeadStore>(() => headStore ?? memoryHeadStore());
  const [headHidden, setHeadHidden] = useState(() => keptHead.hidden());
  const [headNote, setHeadNote] = useState<HeadNote>(noHeadNote);
  // The key of the entry whose ⋯ menu is open, if any: one menu is open at a time. It counts as open only while the entry
  // is drawn.
  const [menuKey, setMenuKey] = useState<string | null>(null);
  // The archive marks the landed Archive and Unarchive calls left, by row key. Each shows in place of
  // the list's own archived field until the next list answer, which carries that field.
  const [rowMarks, setRowMarks] = useState<Map<string, boolean>>(() => new Map());
  // The Rename field, open on a row, with the note its last call left and whether a call is in flight. Null while it is shut.
  const [renaming, setRenaming] = useState<Renaming | null>(null);
  // The titles landed renames gave rows, by row key. Each shows in place of the row's own label until a list answer carries it.
  const [renamed, setRenamed] = useState<ReadonlyMap<string, string>>(() => new Map());
  // The moved rows a list answer left a mark on, by row key, each with its move. A mark clears moveMs after its answer, on
  // the App's clock, and reduced motion draws none. moveTimers holds each mark's clearing timer by row key, so a row that
  // moves again restarts its own.
  const [moving, setMoving] = useState<ReadonlyMap<string, Move>>(() => new Map());
  const moveTimers = useRef(new Map<string, unknown>());
  // The projects whose cards are folded, and the projects whose ended line is open, by project key. They start unfolded
  // and shut.
  const [folded, setFolded] = useState<Set<string>>(() => new Set());
  const [endedOpen, setEndedOpen] = useState<Set<string>>(() => new Set());
  // The running thing opened as a held card.
  const [openedRunning, setOpenedRunning] = useState<OpenedRunning | null>(null);
  // Whether the Usage panel is open beside the middle conversation. Opening a running thing shuts it.
  const [usagePanelOpen, setUsagePanelOpen] = useState(false);
  // The motion of the held layout (D16), and what the last commit drew of it. The panes hold the custom properties a move reads.
  const [motion, setMotion] = useState<HeldMotion>(noMotion);
  const shownDesk = useRef<DeskShown | null>(null);
  const panesRef = useRef<HTMLDivElement>(null);
  // The messages each row's composer sent that the row's stored conversation does not hold yet, by row key. Each shows
  // as sending in its row's reader until its delivered receipt and a later delta arrive, or its stored prompt does.
  const [sendingByRow, setSendingByRow] = useState<Map<string, Sending[]>>(() => new Map());
  const seenWatch = useRef<ReturnType<typeof watchSeen>>();
  const restedSeen = useRef<() => void>();
  // The row the cursor rested on at the last commit, when the inbox drew it unarchived. A list answer
  // that archives it leaves it drawn while the cursor rests on it.
  const drawnOpen = useRef<Row | null>(null);
  // The spots the last rows answer drew each conversation at, in the inbox and the Archived view, which the next answer's
  // moves are read against. It is null until the first answer.
  const lastSpots = useRef<Map<string, Placed> | null>(null);

  // The address App reports. lastForm is the form it last reported or applied. cause is the mode the next address change
  // takes. Explicit navigation pushes and subsequent changes from the data replace. A cause
  // is set together with a render of its own, and the report of that render consumes it, so a cause that changes no
  // address is never carried to a later change. engaged is whether any
  // cause has come since mount, which a change with no cause waits for. applied is set when an address is applied, and
  // the report after it takes the form App shows without reporting it. pendingOpen is the entry an address names, with its
  // view, until it is applied or dropped.
  const lastForm = useRef<string | null>(null);
  const cause = useRef<"push" | null>(null);
  const engaged = useRef(false);
  const applied = useRef(false);
  const [, setAddressTick] = useState(0);
  const pendingOpen = useRef<PendingOpen | null>(null);

  // renderAddress guarantees a render after a cause or an applied address, whether or not the action changes any state.
  // Without it, a cause whose action changes nothing, such as reopening a row, would reach no render, and the next
  // unrelated change would consume it.
  const renderAddress = () => setAddressTick((tick) => tick + 1);
  // An open or a crumb return pushes the address if it changes.
  // An opening closes any flyout, and leaves the inbox as it was.
  const navigated =
    <A extends unknown[]>(action: (...args: A) => void) =>
    (...args: A) => {
      cause.current = "push";
      engaged.current = true;
      renderAddress();
      setFlyout(null);
      // An opening leaves the accounts page and the hosts view, so the conversation's place is the entry's again.
      setAccountsOpen(false);
      setHostsOpen(false);
      action(...args);
    };
  // adopt records an applied address. It reports nothing. Its render is the one whose
  // report takes the applied form, so that form is never left waiting for a later change.
  const adopt = () => {
    applied.current = true;
    engaged.current = true;
    renderAddress();
  };

  const words = (searchText ?? "")
    .toLowerCase()
    .split(/\s+/)
    .filter((word) => word !== "");
  // The open entry the inbox keeps drawn though a list answer archived or ended it, by key, or "" when none. The inbox
  // reads it as unarchived and not ended, in its old place; the Archived view lists it as the answer says.
  const keptKey = heldOpenKey(drawnOpen.current, cursor.key, view, rows, rowMarks);
  const shownRows = useMemo(() => rows.map((row) =>
    readAsSeen(
      withRenamed(withRowMark(row.key === keptKey ? { ...row, archived: false, ended: false } : row, rowMarks), renamed),
      seenWritten,
    ),
  ), [rows, keptKey, rowMarks, renamed, seenWritten]);
  // The trees before the chips and the search narrow them. The rail's tiles come from the inbox's tree whatever view the
  // list shows, so a project keeps its tile and count in the Archived view.
  const serving = host?.host ?? "";
  const book = useSchedules(clients.schedules, inventoryRows, activeView && !fieldThread);
  const { schedules } = book;
  const routes = useMemo(() => scheduleRoutes(inventoryRows, serving), [inventoryRows, serving]);
  const scheduleCounts = useMemo(() => countSchedules(schedules, serving, routes), [schedules, serving, routes]);
  // A project with work still to start keeps its place after its last conversation leaves the list, and one whose schedules
  // are over is found under Archived.
  const railTree = useMemo(() => withProjects(
    buildTree({ rows: shownRows, host: serving, view: "inbox" }),
    schedules.filter(pendingSchedule).map((schedule) => scheduleProject(schedule, serving, routes)),
  ), [shownRows, serving, schedules, routes]);
  const tree = useMemo(
    () => (view === "inbox" ? railTree : withProjects(
      buildTree({ rows: shownRows, host: serving, view }),
      schedules.filter((schedule) => !pendingSchedule(schedule)).map((schedule) => scheduleProject(schedule, serving, routes)),
    )),
    [railTree, shownRows, serving, view, schedules, routes],
  );
  const counts = countsOf(tree);
  // Each project's waiting number over the whole tree, before the chips and the search narrow it: a folded card says it.
  const waitingOf = new Map(tree.map((project) => [project.key, projectWaiting(project)]));
  const projects = searchTree(narrowTree(tree, view === "inbox" ? narrowBy : ""), words);
  // A chip whose count reaches zero turns its narrowing off, so the tree is not left narrowed to what it cannot show.
  useEffect(() => {
    if ((narrowBy === "waiting" && counts.waiting === 0) || (narrowBy === "new" && counts.fresh === 0)) {
      setNarrowBy("");
    }
  }, [narrowBy, counts.waiting, counts.fresh]);
  // The inbox is collapsed to its rail only at 760px and wider: under 760px the stacked layout draws it, whatever the
  // collapse holds.
  const collapsed = wide && inboxCollapsed;
  // The Archived head's count: the archived conversations.
  const archivedCount = shownRows.filter((row) => row.archived).length;
  const flat = treeEntries(projects, folded, endedOpen);
  // The open ⋯ menu's entry, when the list draws it: a menu whose entry is not drawn counts as closed.
  const menuDrawn = menuKey !== null && flat.some((item) => item.key === menuKey);
  const openMenu = menuDrawn ? menuKey : null;
  // Desktop Inbox panes never own a reader. Falling back to row zero
  // would subscribe to a conversation and mark it seen before it was opened.
  const inboxHome = desktop?.pane.target.kind === "inbox";
  const index = inboxHome || cursor.cleared ? -1 : resolveIndex(flat, cursor);
  const listedCursor = restoredRow && cursor.key === restoredRow.key
    ? rows.find(row => row.key === restoredRow.key) ?? restoredRow
    : index >= 0 ? flat[index] : null;
  const watched = stream?.key === listedCursor?.key ? stream?.conversation.state?.session : undefined;
  const cursorRow = useMemo(() => {
    // A keyed Start can recover a prior attempt elsewhere. Until the list
    // catches up, only the matching stream can supply its actual placement.
    if (!listedCursor || listedCursor.host || listedCursor.archiveKind !== "headless" ||
        watched?.id !== listedCursor.id || !watched.host) return listedCursor;
    return markOffline([{...listedCursor, host:watched.host, project:watched.dir}], sight, now)[0];
  }, [listedCursor, watched, sight, now]);
  // cursorRow is the row the cursor rests on, whose conversation the reader column draws. Its stream is kept under its key,
  // so a stream never shows under another row.
  const cursorKey = cursorRow?.key ?? "";
  // Under 760px the cursor's row is the address only once it is opened, so the inbox's address names no row.
  const pageDrawn = wide || rowOpened;
  // The project whose page is open, while a page is drawn. The project page takes the page area, so the
  // conversation does not draw while it is shown.
  const shownProject = pageDrawn && projectKey !== null ? routes.get(projectKey) ?? projectKey : null;
  // The collapsed inbox's rail draws a tile per project of the inbox, whatever the view, and the tile of the project that
  // holds the open page is current. The flyout is drawn only while the inbox is collapsed, on a project the rail draws.
  const flyoutProject = collapsed && flyout !== null ? railTree.find((project) => project.key === flyout.key) : undefined;
  const flyoutModel = flyoutProject === undefined ? null : flyoutOf(flyoutProject);
  // The row the seen watch rests on: none while the accounts page or the hosts view covers the conversation.
  // Wait for the retained watch to verify both the occupant and the listed activity.
  const bare = desktop && cursorRow?.kind === "pane" && !cursorRow.archiveId;
  const waitingForPane = bare && (!cursorRow.liveIdentity || stream?.key !== cursorKey ||
    stream.conversation.state?.pane?.claudeSession !== cursorRow.liveIdentity ||
    Number(stream.conversation.state.pane.changed) !== cursorRow.changed);
  const watchedRow = accountsOpen || hostsOpen || waitingForPane ? null : cursorRow;
  // Inventory can already say seen while the controller report is still
  // pending. Keep its failure with the activity, across fresh listing rows.
  const liveActivity = bare
    ? JSON.stringify([host?.ownerScope, cursorRow.host, cursorRow.id, cursorRow.liveIdentity, cursorRow.changed])
    : undefined;
  const [failedLiveRead, setFailedLiveRead] = useState<string>();
  const reporting = useRef<string>();
  // The middle conversation's session totals, the one read the title row's readout and the Usage panel both draw. The
  // panel shows only while the read holds some totals.
  const usageTotals = useSessionTotals(clients, fieldThread ? null : cursorRow);
  const usageShown = usagePanelOpen && usageTotals.length > 0;
  // The panel shuts when the middle has no totals: when the latest read answers none, and when the middle moves to another
  // conversation, whose totals are none until its own read answers, as a move of the cursor shuts a list panel. So a later
  // read with totals does not reopen it. A turn's end keeps the last totals until its own answer lands, so it does not shut it.
  useEffect(() => {
    if (usageTotals.length === 0) {
      setUsagePanelOpen(false);
    }
  }, [usageTotals.length]);
  // openUsage opens the Usage panel beside the conversation, folding back a running thing held open. closeUsage shuts it,
  // and the readout's press opens it or shuts it.
  const openUsage = () => {
    setOpenedRunning(null);
    setUsagePanelOpen(true);
  };
  const closeUsage = () => setUsagePanelOpen(false);
  const toggleUsage = () => (usageShown ? closeUsage() : openUsage());
  // The readout is drawn in the middle conversation's title row once its read answers some totals.
  const usageReadout =
    usageTotals.length > 0 ? (
      <UsageReadout totals={usageTotals} open={usageShown} onOpen={toggleUsage} />
    ) : undefined;
  const shownIndex = Math.max(index, 0);
  // A shown project page is the address, then the accounts page or the hosts view, and otherwise the cursor's row. A running
  // thing held open has no address of its own: it is the cursor's conversation's.
  const shownAddress: Address = {
    view,
    entry:
      shownProject !== null
        ? { kind: "project", key: shownProject }
        : accountsOpen
          ? { kind: "accounts" }
          : hostsOpen
            ? { kind: "hosts" }
            : pageDrawn && cursorRow !== null
              ? shownEntry(cursorRow)
              : null,
  };
  const shownForm = formatAddress(shownAddress);
  const windowLabel = pageDrawn && !accountsOpen && !hostsOpen && shownProject === null
    ? cursorRow?.label ?? ""
    : "";

  // The held cursor follows the entry shown, so a first render or a clamp does not leave it on a stale key.
  useEffect(() => {
    if (cursor.key !== cursorKey || cursor.index !== shownIndex) {
      setCursor({ key: cursorKey, index: shownIndex });
    }
  }, [cursor, cursorKey, shownIndex]);

  // Each commit records the cursor's row when the inbox drew it unarchived, which the next list answer reads. A row drawn
  // archived records nothing.
  useLayoutEffect(() => {
    drawnOpen.current = cursorRow !== null && !cursorRow.archived ? cursorRow : null;
  });

  const paused = suspended || fieldThread?.active === false;
  const targetChanged = useRef(onTargetChanged);
  targetChanged.current = onTargetChanged;
  // The cursor's row is followed while the cursor rests on it: a move to another row, or an unmount, stops the stream.
  useEffect(() => {
    if (paused || cursorRow === null) {
      return undefined;
    }
    setTroubles((previous) => withoutKey(previous, cursorKey));
    let lastStatus = JSON.stringify([cursorRow.roleStatus, cursorRow.schedulerHosts]);
    const followed = follow(
      clients,
      { kind: cursorRow.kind, id: cursorRow.id, host: cursorRow.host },
      (conversation, fromDelta) => {
        // A pane stream may announce reuse before the list catches up.
        const state = conversation.state;
        if (restoredRow?.key === cursorKey && state && targetChanged.current &&
            ((state.pane && state.pane.vadaId !== restoredRow.archiveId) ||
             (state.session && state.session.id !== restoredRow.archiveId))) {
          targetChanged.current();
          return;
        }
        // A queue or policy update can arrive without a transcript item.
        // Refresh the shared list once per change, including in a retained tab.
        if (cursorRow.serviceRole && state?.session?.id === cursorRow.id) {
          const status = JSON.stringify([state.session.roleStatus, state.session.schedulerHosts]);
          if (status !== lastStatus) {
            lastStatus = status;
            onRoleChange?.();
          }
        }
        const first = latestStream.current?.key !== cursorKey;
        latestStream.current = { key: cursorKey, conversation };
        if (first || showing.current) refreshStream(latestStream.current);
        setInterrupts((previous) => withoutTakenOver(previous, cursorKey, conversation));
        if (fromDelta) {
          setSendingByRow((previous) => afterDelta(previous, cursorKey));
        }
      },
      { resume: latestStream.current?.key === cursorKey ? latestStream.current.conversation : undefined,
        onTrouble: (trouble) => setTroubles((previous) => new Map(previous).set(cursorKey, trouble)) },
    );
    cursorOlder.current = followed.older;
    return followed.stop;
  }, [cursorKey, clients, paused, restoredRow?.archiveId]);

  useEffect(() => {
    setVisited((previous) => keepEntries(previous, rows, cursorRow));
  }, [rows, cursorKey]);

  useEffect(() => {
    setPinnedRows((previous) => keepEntries(previous, rows, pinned));
  }, [rows, pinned]);

  // A new list answer carries serve's archived field, so the archive marks held until now give way to it.
  useEffect(() => {
    setRowMarks((previous) => (previous.size === 0 ? previous : new Map()));
  }, [rows]);

  // A landed rename's title holds on its row until a list answer carries it, so an answer read before the rename landed
  // does not bring the old title back.
  useEffect(() => {
    setRenamed((previous) => keepRenamed(previous, rows));
  }, [rows]);

  // The pinned row is followed while it stays pinned: its close, or an unmount, stops the stream.
  const pinnedKey = pinned?.key ?? "";
  useEffect(() => {
    if (pinned === null) {
      return undefined;
    }
    setTroubles((previous) => withoutKey(previous, pinned.key));
    const followed = follow(
      clients,
      { kind: pinned.kind, id: pinned.id, host: pinned.host },
      (conversation, fromDelta) => {
        setPinStream({ key: pinned.key, conversation });
        setInterrupts((previous) => withoutTakenOver(previous, pinned.key, conversation));
        if (fromDelta) {
          setSendingByRow((previous) => afterDelta(previous, pinned.key));
        }
      },
      { onTrouble: (trouble) => setTroubles((previous) => new Map(previous).set(pinned.key, trouble)) },
    );
    pinnedOlder.current = followed.older;
    return followed.stop;
  }, [pinnedKey, clients]);

  // A pinned row keeps its last shape while it is missing from the list, as a visited row does.
  useEffect(() => {
    setPinned((previous) => (previous === null ? null : (rows.find((row) => row.key === previous.key) ?? previous)));
  }, [rows]);

  // An interrupt mark clears once its row is in the list and no longer working. A row missing from the list keeps its
  // mark, as a pinned row keeps its last shape.
  useEffect(() => {
    setInterrupts((previous) => {
      const kept = new Map(
        [...previous].filter(([key]) => {
          const row = rows.find((item) => item.key === key);
          return row === undefined || row.state === stateWorking;
        }),
      );
      return kept.size === previous.size ? previous : kept;
    });
  }, [rows]);

  // A find bar closes when its column's row changes: the cursor moves to another entry, or the pin closes or moves.
  useEffect(() => {
    setCursorFind((previous) => (previous !== null && previous.key !== cursorKey ? null : previous));
  }, [cursorKey]);
  useEffect(() => {
    setPinnedFind((previous) => (previous !== null && previous.key !== pinnedKey ? null : previous));
  }, [pinnedKey]);

  // A move of the cursor folds back a running thing held open, unless the cursor moved onto the entry it is held over.
  useLayoutEffect(() => {
    setOpenedRunning((previous) => (previous?.cursor === cursorKey ? previous : null));
  }, [cursorKey]);

  // onViewing reports the viewing key of the cursor's row each time that row's kind or id changes, so the page's presence
  // reports name what it shows.
  useEffect(() => {
    if (activeView) onViewing?.(viewingOf(cursorRow));
  }, [cursorRow?.kind, cursorRow?.id, activeView]);

  // A search field opened by / or the head's control takes its focus once the render that draws it has run.
  useLayoutEffect(() => {
    if (focusSearch.current && inputRef.current !== null) {
      focusSearch.current = false;
      inputRef.current.focus();
    }
  });

  const writeSeen = (row: Row) => {
    if (desktop && row.kind === "pane" && !row.archiveId) {
      if (!activeView || watchedRow !== row || !row.liveIdentity || !readyReader(desktop, row)) return;
      if (!liveActivity || reporting.current === liveActivity) return;
      reporting.current = liveActivity;
      const live = { pane: row.id, claudeSession: row.liveIdentity, changed: BigInt(row.changed) };
      // Only the workspace tracks these reads. The reader's timestamp cache
      // cannot distinguish two occupants of the same pane.
      return lineWrite(async () => {
        const result = await clients.panes.markSeen({ host: row.host, live });
        if (result.queued) throw new Error("Live read not confirmed");
      }, seenFailedText, error => {
        if (reporting.current !== liveActivity) return;
        reporting.current = undefined;
        setFailedLiveRead(error ? liveActivity : undefined);
      }, () => onSeen?.(row));
    }
    return lineWrite(
      () => actions.markSeen(clients, row),
      seenFailedText, setSeenError,
      () => {
        if (row.serviceRole && (!row.unseen || !latestRows.current.includes(row))) return;
        onSeen?.(row);
        const mark = row.serviceRole ? new WeakRef(row) : row.changed;
        setSeenWritten((previous) => new Map(previous).set(row.key, mark));
      },
    );
  };

  // Only a successful local archive closes a reader. Check the live selection
  // when the reply arrives: the owner may already be reading another row.
  const closeArchived = useRef<(row: Row) => void>();
  useLayoutEffect(() => {
    closeArchived.current = (row) => {
      const matches = (other: Row | null) => other?.archiveKind === row.archiveKind && other.archiveId === row.archiveId;
      if (matches(pinned)) closePin();
      if (!matches(cursorRow) || !pageDrawn || shownProject !== null || accountsOpen || hostsOpen) return;
      if (desktop?.onArchived && restoredRow) {
        desktop.onArchived(row);
        return;
      }
      // Replace the archived address. Falling through to the next list index
      // would also subscribe to and mark an unrelated conversation seen.
      engaged.current = true;
      setCursor({key:"", index:0, cleared:true});
      setRowOpened(false);
      setInboxCollapsed(false);
      setFlyout(null);
      if (pinned && !matches(pinned)) setBoxOpened({column:"pinned", key:pinned.key});
    };
  });

  const markArchived = (row: Row, archived: boolean) => {
    setRowMarks(previous => new Map(previous).set(row.key, archived));
    if (archived) closeArchived.current?.(row);
  };

  // setArchive archives a row, or unarchives it in the Archived view, through actions.setArchived. A pane with no session ID
  // has no archive kind, so it does nothing. A landed call marks the row as the call left it until the next list answer; a
  // failed call leaves the row where it was. A refused call goes to refused with the server's reason when refused is given,
  // and otherwise to the list's line.
  const setArchive = (row: Row, archived: boolean, refused?: (reason: string) => void) => {
    if (row.archiveKind === "none") {
      return;
    }
    const write = () => actions.setArchived(clients, row, archived);
    const landed = () => {
      markArchived(row, archived);
      if (archived && !wide) {
        setToast({ kind: "archived", row });
      }
    };
    if (refused === undefined) {
      void lineWrite(write, archiveFailedText, setArchiveError, landed);
    } else {
      void write().then(landed, (error: unknown) => refused(ConnectError.from(error).rawMessage));
    }
  };

  // The toast goes toastMs after it shows, on the App's clock, and a later notice restarts that count.
  // Unmount or its replacement clears the timer.
  const toastClock = seenClock ?? realClock;
  useEffect(() => {
    if (toast === null) {
      return;
    }
    const timer = toastClock.setTimeout(() => setToast(null), toastMs);
    return () => toastClock.clearTimeout(timer);
  }, [toast, toastClock]);
  // Undo unarchives the row the toast names, through the same call an Unarchive from its menu makes, which leaves a row
  // with no archive kind alone, and takes the toast away. A usage toast offers no Undo.
  const undoToast = () => {
    if (toast === null || toast.kind === "usage") {
      return;
    }
    setToast(null);
    setArchive(toast.row, false);
  };
  const undoAction = { label: "Undo", onAction: undoToast };

  // archiveFromHead archives the row a page's More menu names, through actions.setArchived. A
  // landed call marks the row archived, as the list's archive does. A failed one puts its reason under the title row of
  // that row, and changes nothing.
  const archiveFromHead = (row: Row) => {
    if (row.archiveKind === "none") {
      return;
    }
    void actions.setArchived(clients, row, true).then(
      () => {
        markArchived(row, true);
        setHeadNote((previous) => (previous.key === row.key ? noHeadNote : previous));
      },
      (error: unknown) =>
        setHeadNote({ key: row.key, text: `Could not archive this session: ${failureReason(error)}. Nothing changed.` }),
    );
  };

  // A menu whose entry leaves the list closes, so it does not reopen when the entry returns. While a menu is open, a
  // pointerdown anywhere closes it: the ⋯ and the menu stop their own pointerdowns, so only a press outside reaches here.
  useEffect(() => {
    if (menuKey !== null && !menuDrawn) {
      setMenuKey(null);
    }
  }, [menuKey, menuDrawn]);
  useEffect(() => {
    if (menuKey === null) {
      return;
    }
    const close = () => setMenuKey(null);
    document.addEventListener("pointerdown", close);
    return () => document.removeEventListener("pointerdown", close);
  }, [menuKey]);

  // The seen watch runs for the page's life: its write marks the row it last rested on. Unmount stops it.
  useEffect(() => {
    if (!activeView) return;
    const watch = watchSeen(
      seenWindow ?? window,
      () => restedSeen.current?.(),
      seenClock,
      fieldThread?.inputTime?.(),
    );
    seenWatch.current = watch;
    return () => {
      watch.stop();
      seenWatch.current = undefined;
    };
  }, [clients, seenClock, seenWindow, activeView]);

  // Each render tells the watch the cursor's row, and whether it reads as unseen. A changed row is a new key, so a change
  // made while the cursor rests on it gets its own dwell.
  useEffect(() => {
    if (!activeView || !watchedRow) {
      seenWatch.current?.rest("", false);
      return;
    }
    restedSeen.current = () => void writeSeen(watchedRow);
    seenWatch.current?.rest(
      JSON.stringify([watchedRow.key, watchedRow.liveIdentity, watchedRow.changed]), watchedRow.unseen,
    );
    return () => { restedSeen.current = undefined; };
  });

  // The conversation the cursor's reader holds, only when its stream belongs to the entry the cursor rests on.
  const cursorConversation = stream !== null && stream.key === cursorKey ? stream.conversation : null;
  // The conversation the pinned reader holds, only when its stream belongs to the pinned row.
  const pinnedConversation =
    pinStream !== null && pinned !== null && pinStream.key === pinned.key ? pinStream.conversation : null;
  // The middle conversation's own question, and the key that names it for the answer's life and the Ask's calls. The
  // key is null while the stream shows no question.
  const cursorAsk = cursorRow === null ? null : conversationAsk(cursorRow, cursorConversation);
  const cursorAskKey = cursorRow === null || cursorAsk === null ? null : askKey(cursorRow, cursorAsk);
  // The answer's life starts idle for each middle conversation. Once its stream is live, the life moves on with the
  // question the stream shows: a sent answer folds to its line, and a refused one clears when the question changes.
  useEffect(() => {
    setAskState({ phase: "idle" });
    setAskNote(noAskNote);
  }, [cursorKey]);
  // shownAsk is the question the live stream shows now, which a reply that lands after the stream moved on reads.
  const shownAsk = useRef<{ live: boolean; key: string | null }>({ live: false, key: null });
  shownAsk.current = { live: cursorConversation !== null, key: cursorAskKey };
  useEffect(() => {
    if (cursorConversation === null) {
      return;
    }
    setAskState((previous) => observe(previous, cursorAskKey));
    setAskNote((previous) => (previous.key === cursorAskKey ? previous : noAskNote));
  }, [cursorConversation, cursorAskKey]);
  // answerCursor answers the middle conversation's own question with its option choice: a tap and a digit both come
  // here. The press starts the answer and the server's reply settles it. A digit past the last option, or a press while
  // an answer is in flight, sends nothing.
  const answerCursor = (choice: number) => {
    if (cursorRow === null || cursorAsk === null || cursorAskKey === null) {
      return;
    }
    const option = cursorAsk.options.at(choice - 1);
    // The answered line draws after the item that is newest now, so the items that arrive after the press draw after it.
    const started =
      option === undefined ? null : press(askState, cursorAskKey, option, cursorAsk.question, newestItemKey(cursorConversation));
    if (started === null) {
      return;
    }
    const row = cursorRow;
    const key = cursorAskKey;
    const conversation = stream !== null && stream.key === row.key ? stream.conversation : null;
    setAskState(started);
    void actions
      .answer(clients, row, conversation, choice, () =>
        // A queued answer whose receipt fails later draws the refusal, if the Ask still shows its question as sent.
        setAskState((previous) =>
          previous.phase === "sent" && previous.key === key ? { ...previous, phase: "error" } : previous,
        ),
      )
      .catch(() => false)
      .then((sent) =>
        setAskState((previous) => {
          if (previous.phase !== "sending" || previous.key !== key) {
            return previous;
          }
          // The stream may have dropped the question before the reply landed: the settled answer reads it now.
          const settled = settle(previous, sent);
          return shownAsk.current.live ? observe(settled, shownAsk.current.key) : settled;
        }),
      );
  };
  // askCall makes one of the middle question's own calls against its target. A refused call's reason becomes the Ask's
  // note; a call the server took draws nothing, since the stream redraws the question.
  const askCall = (call: (target: AskTarget) => Promise<string>) => {
    if (cursorAsk === null || cursorAskKey === null) {
      return;
    }
    const key = cursorAskKey;
    void call(cursorAsk.target).then((reason) => setAskNote({ key, text: reason }));
  };
  // The cursor column's Ask: its answer, its note and its calls. Archive this session archives the middle row, as the
  // inbox menu does, and a refusal's reason is the Ask's note.
  const askCalls: AskCalls = {
    state: askState,
    note: askNote,
    onAnswer: answerCursor,
    onNotNow: () => askCall((target) => actions.notNow(clients, target)),
    onBringBack: () => askCall((target) => actions.bringBack(clients, target)),
    onDecline: () => askCall((target) => actions.decline(clients, target)),
    onArchive: () => {
      if (cursorRow === null || cursorAskKey === null) {
        return;
      }
      const key = cursorAskKey;
      setArchive(cursorRow, true, (reason) => setAskNote({ key, text: reason }));
    },
  };
  // renameRow makes the Rename call the field names for a row: Panes.Rename for a pane, Control.Rename for a headless
  // session. A landed call draws the new title on the row at once, shuts the field, and re-lists the rows. A refusal keeps
  // the field open with the reason the server gave. A call with no answer keeps it open with the could-not-tell line and
  // re-lists, so the row shows what stands.
  const renameRow = async (row: Row, title: string) => {
    setRenaming((previous) => (previous?.row.key === row.key ? { ...previous, note: "", saving: true } : previous));
    const outcome = await renameConversation(clients, row, title, desktop);
    if (outcome.kind === "done") {
      if (!desktop) setRenamed((previous) => new Map(previous).set(row.key, title));
      setRenaming((previous) => (previous?.row.key === row.key ? null : previous));
      if (!desktop) onRetry?.();
      return;
    }
    const note = renameNote(outcome);
    setRenaming((previous) => (previous?.row.key === row.key ? { ...previous, note, saving: false } : previous));
    if (outcome.kind === "unknown") {
      if (!desktop) onRetry?.();
    }
  };
  // The More menu of a list row: its items, each acting on that row alone. Mark seen is drawn while the row is unseen, and
  // Rename while the row is renameable. Archive, or Unarchive in the Archived view, is drawn while the row can be archived.
  // Open in a new window opens the row's address in a new window, in the view the page shows. Under 760px the menu is a
  // sheet, under the row's title the line of its project, state in words and age.
  const rowMore = (row: Row): RowMore => ({
    open: openMenu === row.key,
    toggle: () => setMenuKey((current) => (current === row.key ? null : row.key)),
    close: () => setMenuKey(null),
    sheet: wide
      ? undefined
      : [lastPathElement(row.project), stateWord(row.state), ageText(row.changed, now)]
          .filter((part) => part !== "")
          .join(" · "),
    items: [
      {
        label: "Open in a new window",
        icon: "open",
        onSelect: () => {
          if (openTab) return openTab(row, "window");
          window.open(formatAddress({ view, entry: shownEntry(row) }), "_blank");
        },
      },
      ...(row.unseen
        ? [{ label: "Mark seen", icon: "check" as const, onSelect: () => void writeSeen(row) }]
        : []),
      ...(renameable(row)
        ? [{ label: desktop ? "Rename conversation" : "Rename", icon: "edit" as const, onSelect: () => setRenaming({ row, note: "", saving: false }) }]
        : []),
      ...(row.archiveKind === "none"
        ? []
        : [
            "sep" as const,
            {
              label: view === "archived" ? "Unarchive" : "Archive",
              icon: "archive" as const,
              onSelect: () => setArchive(row, view !== "archived"),
            },
          ]),
    ],
  });
  // The conversations the readers draw, each without the prompts its queue still holds or has discarded.
  const cursorShown = useMemo(() => shownConversation(cursorConversation), [cursorConversation]);
  const pinnedShown = useMemo(() => shownConversation(pinnedConversation), [pinnedConversation]);
  // A column's find bar shows only while its row is the column's. Its matches are the query's over the column's
  // conversation, and its current match is clamped to them where it is read.
  const cursorFinding = cursorFind !== null && cursorFind.key === cursorKey ? cursorFind : null;
  const cursorMatches = useMemo(
    () => findMatches(cursorShown?.items ?? [], cursorFinding?.query ?? "", cursorShown?.unfinished ?? []),
    [cursorShown, cursorFinding?.query],
  );
  const cursorCurrent = cursorFinding === null ? -1 : findCurrent(cursorFinding.current, cursorMatches.length);
  const pinnedFinding = pinnedFind !== null && pinnedFind.key === pinnedKey ? pinnedFind : null;
  const pinnedMatches = useMemo(
    () => findMatches(pinnedShown?.items ?? [], pinnedFinding?.query ?? "", pinnedShown?.unfinished ?? []),
    [pinnedShown, pinnedFinding?.query],
  );
  const pinnedCurrent = pinnedFinding === null ? -1 : findCurrent(pinnedFinding.current, pinnedMatches.length);
  // The messages each reader shows as sending: its row's entries the conversation it holds has not sent yet.
  const cursorSending =
    cursorRow === null ? [] : unsentEntries(sendingByRow.get(cursorRow.key) ?? [], cursorConversation);
  const pinnedSending = pinned === null ? [] : unsentEntries(sendingByRow.get(pinned.key) ?? [], pinnedConversation);
  // A stored prompt that a reader's stream holds ends its entry, so the entry leaves the page.
  useEffect(() => {
    setSendingByRow((previous) =>
      pruneSent(previous, [
        { key: cursorKey, conversation: cursorConversation },
        { key: pinnedKey, conversation: pinnedConversation },
      ]),
    );
  }, [cursorConversation, pinnedConversation, cursorKey, pinnedKey]);
  // addSending records a message a row's composer sent as it starts.
  const addSending = (rowKey: string, sent: SentText) =>
    setSendingByRow((previous) => new Map(previous).set(rowKey, [...(previous.get(rowKey) ?? []), sendingEntry(sent)]));
  // deliverSending marks a message delivered: its row draws as the owner's own, no longer as sending. The entry leaves
  // once a delta of its row arrives after this mark, or once its prompt arrives, by afterDelta and pruneSent.
  const deliverSending = (rowKey: string, promptId: string) =>
    setSendingByRow((previous) => {
      const entries = previous.get(rowKey);
      if (entries === undefined || !entries.some((entry) => entry.promptId === promptId && !entry.delivered)) {
        return previous;
      }
      return new Map(previous).set(
        rowKey,
        entries.map((entry) => (entry.promptId === promptId ? { ...entry, delivered: true } : entry)),
      );
    });
  // retractSending drops a message whose send failed.
  const retractSending = (rowKey: string, promptId: string) =>
    setSendingByRow((previous) => {
      const entries = previous.get(rowKey);
      if (entries === undefined || !entries.some((entry) => entry.promptId === promptId)) {
        return previous;
      }
      return new Map(previous).set(rowKey, entries.filter((entry) => entry.promptId !== promptId));
    });
  // dropTaken removes the texts an Escape took back from the row: its sending entries, and the local queued entry each of
  // its composers holds. The row's session queue is the server's own, and a stream's next delta replaces it.
  const dropTaken = (key: string, texts: string[]) => {
    setSendingByRow((previous) => withoutSent(previous, key, texts));
    composerHandles.current.get(key)?.forget(texts);
    pinnedHandles.current.get(key)?.forget(texts);
  };
  // takeBack puts texts an Escape took back into the target's composer after the text it holds, and drops the row's
  // sending and local entries for them. No texts changes nothing.
  const takeBack = ({ row, column }: EscapeTarget, texts: string[]) => {
    if (texts.length > 0) {
      dropTaken(row.key, texts);
      (column === "pinned" ? pinnedHandles : composerHandles).current.get(row.key)?.append(texts);
    }
  };
  // markAtPress sets a row's interrupt mark at the press, holding the turn_since its stream holds: the cursor's or the
  // pin's, whichever streams the row, and 0 when neither does.
  const markAtPress = (key: string) => {
    const conversation = key === cursorKey ? cursorConversation : key === pinnedKey ? pinnedConversation : null;
    const turn = Number(conversation?.state?.turnSince ?? 0n);
    setInterrupts((previous) => new Map(previous).set(key, turn));
  };
  // escapeRow takes back a row's queued messages and interrupts it when it was working at the press. A pane pulls its
  // queued input back, then gets the Escape key. A session takes back nothing by itself: its interrupt answers the
  // texts of the queued messages Claude cancelled, and those are taken back. A session that is not working is not
  // interrupted and takes nothing back. A headless session's interrupt is marked on the page at once, before the calls
  // below are made. A failed take back shows its line, and a pane's interrupt still goes out. A failed interrupt shows
  // its line and clears the mark. The composer keeps focus.
  const escapeRow = async (target: EscapeTarget): Promise<void> => {
    const { row, state } = target;
    const interrupting = state === stateWorking;
    const marked = interrupting && row.kind === "session";
    const failures: string[] = [];
    if (marked) {
      markAtPress(row.key);
    }
    let texts: string[] = [];
    if (row.kind === "pane") {
      try {
        texts = await actions.withdraw(clients, row);
      } catch {
        failures.push(takeBackFailedText);
      }
      takeBack(target, texts);
    }
    if (interrupting) {
      let cancelled: string[] = [];
      try {
        // A queued Escape whose receipt fails later draws the interrupt's line, as a failed Escape draws it.
        cancelled = await actions.interrupt(clients, row, () =>
          setEscapeErrors((previous) =>
            previous.includes(interruptFailedText) ? previous : [...previous, interruptFailedText],
          ),
        );
      } catch {
        failures.push(interruptFailedText);
        if (marked) {
          setInterrupts((previous) => withoutKey(previous, row.key));
        }
      }
      takeBack(target, cancelled);
    }
    setEscapeErrors(failures);
  };
  // interruptRow is Send now's interrupt on a session row: the row's interrupt mark is set at once, as Escape sets it, and
  // cleared when the interrupt is refused. It resolves the texts the interrupt cancelled.
  const interruptRow = async (row: Row): Promise<string[]> => {
    markAtPress(row.key);
    try {
      return await actions.interrupt(clients, row);
    } catch (failure) {
      setInterrupts((previous) => withoutKey(previous, row.key));
      throw failure;
    }
  };
  const toggleOpen = () => setOpen((value) => !value);
  const toggleStrips = () => setStripsShown((value) => !value);
  // hideHeader hides the phone header until it is opened, and the setting is kept on the device. showHeader opens it.
  const hideHeader = () => {
    keptHead.setHidden(true);
    setHeadHidden(true);
  };
  const showHeader = () => {
    keptHead.setHidden(false);
    setHeadHidden(false);
  };
  const moveTo = (target: number) => {
    if (flat.length === 0) {
      return;
    }
    const next = clamp(target, flat.length);
    setProjectKey(null);
    setCursor({ key: flat[next].key, index: next });
  };

  // selectItem moves the cursor to an entry the list shows, as a click on that entry does. It is an open.
  const selectItem = navigated((row: Row) => {
    moveTo(flat.findIndex((candidate) => candidate.key === row.key));
  });

  // openView sets the view, as the v key and the foot's Archived and Back to the inbox do. It is an open.
  const openView = navigated(setView);

  // App reports its address after each render, once, when the form it shows differs from the one it last reported or
  // applied. An address still pending reports nothing and leaves its cause to the
  // render that settles it. This effect comes before the effects that set a cause or apply an address, so a cause they
  // set reaches the next render's report, and an address they apply does not reach this one. It is a layout effect, so
  // it reports in the commit of the render it reports: a passive effect could run after a key press has set a cause,
  // and consume that cause against the render before it.
  useLayoutEffect(() => {
    if (pendingOpen.current !== null) {
      return;
    }
    const taken = cause.current;
    cause.current = null;
    const previous = lastForm.current;
    lastForm.current = shownForm;
    if (applied.current) {
      applied.current = false;
      return;
    }
    if (shownForm === previous || (taken === null && !engaged.current)) {
      return;
    }
    onAddress?.(shownAddress, taken === "push" ? "push" : "replace");
  });

  useLayoutEffect(() => onWindow?.(windowLabel, shownAddress), [onWindow, windowLabel, shownForm]);

  // Only a native pane owns a desktop reader. Reopening that same pane
  // needs an explicit focus intent because its selection number won't change.
  const openNative = (row: Row) => {
    if (!desktop?.openConversation) return false;
    if (inboxHome && (shownProject !== null || hostsOpen || accountsOpen)) navigated(backToInbox)();
    if (ownsRow(desktop, row)) setBoxOpened({ column: "cursor", key: row.key });
    desktop.openConversation(row);
    return true;
  };

  // The palette's answered row takes the cursor once the loaded rows hold it, so a row that arrives in a later render
  // is reached too. A filter that hides the row is accepted: the cursor then stays where it is. The answer is an open.
  useEffect(() => {
    if (pending === null) {
      return;
    }
    const found = rows.find((row) => row.kind === pending.kind && row.id === pending.id);
    if (found === undefined) {
      return;
    }
    setPending(null);
    // An Inbox cursor would mount the browser's split view while the tab update is in flight.
    // Use the same handoff as a row click, including when the new row is filtered out.
    if (openNative(found)) return;
    const target = flat.findIndex((item) => item.key === found.key);
    if (pending.started && found.kind === "session") {
      navigated(waitTo)(found.key);
      if (!wide) openPageAlone();
    } else if (target >= 0) {
      navigated(moveTo)(target);
    }
  }, [pending, rows, flat, desktop]);

  // revealKey opens what hides the row under key: its project's card when the card is folded, and its ended line when the row
  // sits behind that line. Then the row is drawn, so the cursor can rest on it.
  const revealKey = (key: string) => {
    for (const project of tree) {
      const behind = project.ended.some((convo) => convo.key === key);
      if (behind || project.convos.some((convo) => convo.key === key)) {
        setFolded((previous) => withMember(previous, project.key, false));
      }
      if (behind) {
        setEndedOpen((previous) => withMember(previous, project.key, true));
      }
    }
  };

  // waitTo moves the cursor to a requested row, revealing it first. The cursor finds it by key once the list is drawn
  // again.
  const waitTo = (key: string) => {
    revealKey(key);
    setProjectKey(null);
    setCursor({ key, index: shownIndex });
  };

  // openPageAlone opens the cursor's page under 760px, where it draws alone.
  const openPageAlone = () => setRowOpened(true);

  // openProject opens a project's page from its head or its address: the address names the project, and the page draws
  // in the page area. It is a navigation.
  const openProject = navigated((key: string, source: string = cursorRow?.serviceRole ? "" : cursorKey) => {
    setProjectSource(source);
    setProjectKey(key);
    setRowOpened(true);
  });

  // usageOpen is whether the usage popover is open: the band's press opens it beside the band, and the collapsed rail's tile
  // opens it beside the rail. It shuts on Escape, on a press outside it, and when the accounts and routes page opens.
  const [usageOpen, setUsageOpen] = useState(false);
  const [usageProvider, setUsageProvider] = useState<string>();

  // openAccounts opens the accounts and routes page, from the inbox foot's gear. The page takes the conversation's place, so an
  // open project page shuts, and so does the usage popover. It is a navigation.
  const openAccounts = navigated(() => {
    setProjectKey(null);
    setUsageOpen(false);
    setAccountsOpen(true);
  });

  // openHosts opens the hosts view, from the inbox head's Hosts control. It takes the conversation's place as the accounts
  // page does, so an open project page shuts, and so does the usage popover. It is a navigation.
  const openHosts = navigated(() => {
    setProjectKey(null);
    setUsageOpen(false);
    setHostsOpen(true);
  });

  const standalone = useUsage(clients, pageUsage === undefined && collapsed);
  const usage = pageUsage ?? standalone;
  // usageSpend is the seven days' spend the band's line and the usage popover's foot total, or null until a Spend read
  // lands.
  const usageSpend = usage.spend === null ? null : spendTotals(usage.spend, usage.registry);
  // Show the confirmed listing after a write until the regular account reader catches up.
  const [accountRead, setAccountRead] = useState<{base: UsageData["accounts"]; accounts: UsageData["accounts"]; defaultAccount:string}>();
  const rereadAccounts = async () => {
    try {
      const {accounts, defaultAccount} = await clients.accounts.list({});
      setAccountRead({base:usage.accounts,accounts,defaultAccount});
    } catch {
      setToast({kind:"usage",text:"Could not refresh accounts. Waiting for the next reading."});
    }
  };
  // usageMade is a Use that set the default account: the toast says so, and the popover shuts.
  const usageMade = (account: string) => {
    setToast({ kind: "usage", text: defaultWords(account, usage.accounts) });
    setUsageOpen(false);
  };
  // A routing default changes the stored controls, never the provider's verified markers.
  const stored = accountRead?.base === usage.accounts ? { ...usage, accounts:accountRead.accounts, defaultAccount:accountRead.defaultAccount } : usage;
  const usageRows = bandRows(stored, now);
  const legacyBand = usage.answered && usageRows.length > 0;
  // A failed refresh of an old server still has field-one meters. Before any
  // answer, however, an unavailable read needs no accounts to be visible.
  const legacyQuota = legacyBand && usage.quota?.mode === "Legacy" ? usage.quota : undefined;
  const legacyUnavailable = legacyQuota?.unavailable;
  const quota = usage.quota && !legacyQuota
    ? snapshotView(projectQuota(usage.quota, now, (id) =>
        usageRows.some((row) => row.account.id === id && !row.isDefault) ? ["Use"] : []))
    : undefined;
  const showStrip = desktop?.usageSlot && desktop.tab.id === desktop.window.selected && desktop.pane.id === desktop.tab.selectedPane;
  const groups = showStrip ? usageGroups(usageRows, quota, now) : [];
  // A separate accounts or spend request can fail while the quota readings are current.
  const status = legacyUnavailable || quota?.mode === "Unavailable" ? "Usage unavailable"
    : groups.length ? "" : usage.failed ? "Usage unavailable" : usage.answered ? "No usage readings" : "Loading usage…";
  const readout = { groups, status, now, spend: usageSpend };
  const selectedProvider = groups.find(group => group.provider === usageProvider)?.provider ??
    groups.find(group => group.provider === "Claude")?.provider ?? groups[0]?.provider;
  const usageDetail = usageOpen && !desktop ? (
    <UsagePopover
      rows={usageRows}
      quota={quota}
      legacyUnavailable={legacyUnavailable}
      now={now}
      spend={usageSpend}
      use={{ accounts: clients.accounts, onDone: usageMade, onRead: () => void rereadAccounts() }}
      narrow={!desktop && !wide}
      onAccounts={openAccounts}
      onClose={() => setUsageOpen(false)}
    />
  ) : undefined;

  // openProjectItem is the press a project page's conversation makes: it opens the row the tree holds under the key and shuts
  // the page. A row the chip or the search keeps out of the list is let back in first, by clearing them, so the cursor rests
  // on the row pressed and not on a neighbour. A key the tree holds no row of opens nothing.
  const openProjectItem = navigated((key: string) => {
    const holds = (listed: readonly Project[]) =>
      listed.some((project) => [...project.convos, ...project.ended].some((convo) => convo.key === key));
    if (!holds(tree)) {
      return;
    }
    if (desktop?.openConversation) {
      const row = shownRows.find(candidate => candidate.key === key);
      if (row) openNative(row);
      return;
    }
    if (!holds(projects)) {
      setNarrowBy("");
      setSearchText(null);
    }
    waitTo(key);
    if (!wide) {
      openPageAlone();
    }
  });

  // openStarter opens the Starter with the folder and host given typed, or with neither for a blank form, as N and
  // the inbox's New open it. The palette shuts, since the two are never open together.
  const openStarter = (place: StarterPlace = {}) => {
    setPickerOpen(false);
    setStarter(place);
  };

  // openSearchField sets the search field's text, and the field opens when the text is not null. A field that is not
  // drawn yet takes its focus in the layout effect after the render that draws it.
  const openSearchField = (text: string | null) => {
    if (text !== null && inputRef.current === null) {
      focusSearch.current = true;
    }
    setSearchText(text);
  };

  // App opens the address its prop holds: on mount, and again when the prop's formatted form changes, unless that form
  // is the address App shows now. An open sets the view at once, and holds its entry in pendingOpen until the view
  // settles it, since the rows can arrive after the mount.
  const addressForm = address === undefined ? "" : formatAddress(address);
  useEffect(() => {
    if (address === undefined) {
      return;
    }
    // Ignore the echo of an address App already reported.
    if (addressForm === shownForm) {
      pendingOpen.current = null;
      lastForm.current = shownForm;
      return;
    }
    setView(address.view);
    // An address that names no project shuts the project page, as a move of the cursor does.
    if (address.entry?.kind !== "project") {
      setProjectKey(null);
    }
    // The accounts page and the hosts view are drawn from no list, so their addresses are applied at once, and hold no
    // pending entry.
    const accountsAddress = address.entry?.kind === "accounts";
    const hostsAddress = address.entry?.kind === "hosts";
    setAccountsOpen(accountsAddress);
    setHostsOpen(hostsAddress);
    pendingOpen.current =
      address.entry === null || accountsAddress || hostsAddress ? null : { view: address.view, entry: address.entry };
    if (address.entry === null && !wide) {
      setRowOpened(false);
    }
    if (address.entry === null || accountsAddress || hostsAddress) {
      adopt();
    }
  }, [addressForm]);

  // The pending entry is decided in the first pass whose view is its address's view, so a pass still on the old view
  // decides nothing. Until the loaded list holds the entry, App keeps waiting: the rows it is given, unfiltered and
  // unmarked, are the check start() makes. Once they hold it, the view either shows it or hides it. A shown row moves the
  // cursor to its key and opens, as a click does, with no seen write and no reply box. A hidden one, by the filter or a local
  // archive mark, is dropped: the cursor stays where it is, and App reports its shown address with replace. This effect is
  // declared after the held cursor's effect, so its cursor move wins over that effect in the commit it applies.
  useEffect(() => {
    const pending = pendingOpen.current;
    if (pending === null || pending.view !== view) {
      return;
    }
    if (!listHolds(pending, rows)) {
      return;
    }
    // A project's page waits for the first load, so it does not say the tree holds nothing of the project before the
    // tree holds it.
    if (pending.entry.kind === "project" && !answered) {
      return;
    }
    const { entry } = pending;
    pendingOpen.current = null;
    if (entry.kind === "project") {
      setProjectSource("");
      setProjectKey(entry.key);
      setRowOpened(true);
      adopt();
      return;
    }
    // The accounts page and the hosts view open in the address effect, which applies their addresses at once, so no pending
    // entry is one.
    if (entry.kind !== "accounts" && entry.kind !== "hosts") {
      const key = addressKey(entry);
      // A reload closes the ended line. Reopen it for the addressed conversation,
      // respecting the current search and any local archive action.
      if (projects.some((project) => project.ended.some((convo) => convo.key === key))) {
        waitTo(key);
        setRowOpened(true);
        adopt();
        return;
      }
      const row = flat.find((candidate) => candidate.key === key);
      if (row !== undefined) {
        selectItem(row);
        setRowOpened(true);
        adopt();
        return;
      }
    }
    // lastForm is cleared so the render that follows reports the shown address, even when it equals the last form App
    // reported.
    engaged.current = true;
    lastForm.current = null;
    renderAddress();
  }, [addressForm, flat, answered]);

  // Activity stays in the bell until explicitly read. Receiving a notice or
  // focusing another pane must not acknowledge it on the owner's other devices.
  const alertRows = centreRows(alerts);
  const seenUnder = (key: NoticeKey | undefined) =>
    onAlertsSeen(key === undefined ? [] : unseenIds(alerts, key), true);

  // Browser notices move the cursor. Desktop notices open a native reader.
  const openNotice = navigated((notice: NoticeFields) => {
    if (desktop?.openConversation) {
      // The native reader is independent of filters, folds and the current list view.
      const key = notice.key;
      const row = shownRows.find(row => row.kind === "pane"
        ? row.id === key?.pane && row.host === key.host
        : row.id === key?.session);
      if (row) openNative(row);
      return;
    }
    const row = noticeEntry(treeEntries(tree, folded, endedOpen), notice.key);
    if (row !== undefined) {
      selectItem(row);
    }
  });

  // Closing a pin returns focus to the main conversation.
  const closePin = () => {
    setPinned(null);
    if (cursorRow) setBoxOpened({ column: "cursor", key: cursorRow.key });
    setPinStream(null);
  };

  // toggleInbox collapses the inbox to its rail or expands it, closing any flyout: the inbox foot's control, the rail's
  // mark do this. Under 760px, where the stacked layout draws the inbox, it does nothing.
  const toggleInbox = () => {
    if (wide) {
      setInboxCollapsed((value) => !value);
      setFlyout(null);
    }
  };
  // expandInbox expands a collapsed inbox, closing any flyout.
  const expandInbox = () => {
    setInboxCollapsed(false);
    setFlyout(null);
  };
  const hoverTile = (key: string) => setFlyout((previous) => (previous?.key === key ? previous : { key }));
  const hoverOff = () => setFlyout(null);
  // openFlyoutItem opens a flyout's row into its reply box, as a click on the row does. The inbox stays
  // collapsed. The rail's flyouts are always the inbox's, so in the Archived view the inbox view comes back first, and the row
  // opens once it has drawn. That open is a passive effect
  // declared after the held cursor's effect, as the address's pending open is, so its cursor move wins in its commit.
  const pendingFlyoutItem = useRef<FlyoutRow | null>(null);
  const openFlyoutItem = (item: FlyoutRow) => {
    setFlyout(null);
    if (view !== "inbox") {
      pendingFlyoutItem.current = item;
      openView("inbox");
      return;
    }
    openProjectItem(item.key);
    setBoxOpened({ column: "cursor", key: item.key });
  };
  // openRun opens the conversation a scheduled run started, in the view that lists it, or is undefined when neither does. A
  // run in the other view opens once that view has drawn, as a flyout's row does.
  const pendingRun = useRef<Row | null>(null);
  const showRun = (row: Row) => {
    if (openNative(row)) return;
    if (row.archived !== (view === "archived")) {
      pendingRun.current = row;
      return openView(row.archived ? "archived" : "inbox");
    }
    openProjectItem(row.key);
  };
  const openRun = (run: ScheduleRun): (() => void) | undefined => {
    const row = run.session === "" ? undefined : shownRows.find((candidate) => candidate.archiveId === run.session);
    return row && (() => showRun(row));
  };
  useEffect(() => {
    const row = pendingRun.current;
    if (row !== null && row.archived === (view === "archived")) {
      pendingRun.current = null;
      showRun(row);
    }
  }, [view]);
  // scheduleFrom opens the form for a schedule that inherits a headless conversation's host and model. vadad takes no
  // selection from a tmux conversation, so work left from one gets the project's host and the defaults.
  const scheduleFrom = (row: Row) => {
    const headless = row.archiveKind === "headless";
    setScheduling({
      project: { host: row.host, dir: row.project },
      name: projectOf(row.project, row.host, serving).name,
      creator: headless ? row.archiveId : "",
      host: row.host,
      engine: headless ? engineLabel(row) : "",
      unseen: !headless,
    });
  };
  useEffect(() => {
    const item = pendingFlyoutItem.current;
    if (item !== null && view === "inbox") {
      pendingFlyoutItem.current = null;
      openFlyoutItem(item);
    }
  }, [view]);
  // goToProject is a click on a project's tile, or its flyout entry: it opens the flyout's cursor row, which is the
  // project's oldest row that waits on you, else its first new row, and with neither it opens the project's page.
  const goToProject = (key: string) => {
    const project = railTree.find((candidate) => candidate.key === key);
    if (project === undefined) {
      return;
    }
    const first = flyoutOf(project).rows[0];
    if (first === undefined) {
      openProject(key);
    } else {
      openFlyoutItem(first);
    }
  };
  // projectKeyOf is the key of the project whose card in the inbox holds a row, or "" when no card holds it.
  const projectKeyOf = (row: Row): string =>
    tree.find((project) => [...project.convos, ...project.ended].some((convo) => convo.key === row.key))?.key ?? "";
  // headOf is what a row's head draws: the strip's host and its meters, the note the More menu's archive left for it, and
  // the More menu's items for it. Nothing in the head names what waits on the owner. The project's name in the title row opens the
  // project's page. More's Open in a new window opens the row's address in a new window, in the view the page shows, as the
  // row's own More does.
  const headOf = (row: Row, conversation: Conversation | null, middle = false): ColumnHead => {
    const strip = row.serviceRole || (!row.host && row.kind === "session" && row.archiveKind === "headless") ? null : stripHost(row, host);
    return {
      host: strip,
      entry: strip === null ? undefined : sight.get(strip.host),
      showStrip: stripsShown,
      onProject: projectKeyOf(row) === "" ? undefined : () => openProject(projectKeyOf(row), row.key),
      usage: middle ? usageReadout : undefined,
      // The band under the phone's head carries the move the sheet that hangs from it carries (flows 10a).
      sheetMove: middle && sheetHeld ? drawn.move : undefined,
      note: headNote.key === row.key ? headNote.text : "",
      menu: {
        stripsShown,
        toggleStrips,
        openWindow: () => {
          if (openTab) return openTab(row, "window");
          window.open(formatAddress({ view, entry: shownEntry(row) }), "_blank");
        },
        markSeen: () => void writeSeen(row),
        schedule: !row.serviceRole && row.project !== "" ? () => scheduleFrom(row) : undefined,
        rename: desktop && renameable(row) ? () => setRenaming({ row, note: "", saving: false }) : undefined,
        archive: row.archived || row.archiveKind === "none" ? null : () => archiveFromHead(row),
        pin: !desktop && middle && wide && pinned === null ? () => {
          setPinned(row);
          setPinStream(null);
          setBoxOpened({ column: "pinned", key: row.key });
        } : undefined,
      },
    };
  };
  // The note under a row's title row is cleared once the row it names leaves both reader columns.
  useEffect(() => {
    setHeadNote((previous) => (previous.key === cursorKey || previous.key === pinnedKey ? previous : noHeadNote));
  }, [cursorKey, pinnedKey]);

  const focusPending = useRef(false);
  useLayoutEffect(() => {
    if (focusPending.current) {
      focusPending.current = false;
      panesRef.current?.querySelector<HTMLElement>(".row.cur")?.focus();
    }
  });

  // backToInbox is a row's page's Back under 760px: the inbox draws again, and the row takes the focus once the render
  // that draws the list has run.
  const backToInbox = () => {
    focusPending.current = true;
    setProjectKey(null);
    setRowOpened(false);
  };
  // closeAccounts is the accounts page's Back under 760px: the inbox draws again, as a row's page's Back does.
  const closeAccounts = navigated(() => backToInbox());
  // closeHosts is the hosts view's Back under 760px, which returns to the inbox as the accounts page's does.
  const closeHosts = navigated(() => backToInbox());

  // replyBoxTarget is the row whose reply box is focused, when it is the cursor's or the pinned row's, with the row's
  // state at the press. Any other box is none.
  const replyBoxTarget = (box: HTMLElement): EscapeTarget | null => {
    if (cursorRow !== null && composerInputs.current.get(cursorRow.key) === box) {
      return { row: cursorRow, column: "cursor", state: headState(cursorRow, cursorConversation) };
    }
    if (pinned !== null && pinnedInputs.current.get(pinned.key) === box) {
      return { row: pinned, column: "pinned", state: headState(pinned, pinnedConversation) };
    }
    return null;
  };

  // conversationWork is the cursor's row with its session, whether it is a pane, and the background tasks its stream holds.
  // runningLines are what runs for it, as its activity lines draw them.
  const conversationWork = cursorRow === null ? null : workConversation(cursorRow, cursorConversation);
  const runningLines = activityOf(conversationWork);
  // The running thing held open: the one an opened press named, while the cursor rests on the row it opened over and no
  // project page, accounts page or hosts view is shown, and while it runs.
  const runningId =
    openedRunning !== null &&
    openedRunning.cursor === cursorKey &&
    shownProject === null &&
    !accountsOpen &&
    !hostsOpen
      ? openedRunning.id
      : "";
  const runningThing = runningThingOf(
    runningLines.find((line) => line.key === runningId),
    cursorConversation?.items ?? [],
  );
  // Only the Archived view draws running things under a conversation.
  const runItems: RunItem[] = runningLines.map((line) => ({
    key: `${runningPrefix}${line.key}`,
    who: line.who,
    what: line.what,
    quiet: line.type === "shell",
  }));
  const tiles = railTiles(railTree, shownProject ?? cursorKey);
  // openThing is the running thing open over its conversation at any width. At the desk it is held as a card set into the
  // conversation, as heldThing; under 760px it is the sheet under the conversation's head (sheetHeld).
  const openThing: HeldThing | null = runningThing === null ? null : { key: runningThing.key, convo: cursorKey };
  const heldThing: HeldThing | null = wide ? openThing : null;
  // closeRunning folds the running thing's card back, from its Fold back, the sheet's X or a press on its lit line.
  const closeRunning = navigated(() => setOpenedRunning(null));
  // openActivity is a press on an activity line above the composer, or on a running row in the tree, by its id: it holds the
  // line's running thing open as a card, shutting the Usage panel beside it, or folds it back when it is the one open.
  const openActivity = navigated((id: string) => {
    if (runningId === id && runningThing !== null) {
      setOpenedRunning(null);
      return;
    }
    setUsagePanelOpen(false);
    setOpenedRunning({ id, cursor: cursorKey });
  });
  // Under 760px the notice centre is a page of its own, which draws alone: the list, the reader and the pages under it
  // hide while it is open, and Back shows them as they were.
  const noticesPage = !wide && noticesOpen;
  // sheetHeld is whether the phone's sheet holds the running thing under its conversation's head.
  const sheetHeld = !wide && pageDrawn && !noticesPage && openThing !== null;
  // The list hides under 760px while the opened row's or project's page, the accounts page, the hosts view or the notice
  // centre draws alone.
  const listHides =
    !wide &&
    (noticesPage || shownProject !== null || accountsOpen || hostsOpen || (rowOpened && cursorRow !== null));

  // projectSection draws the page of the project under key, as the tree holds it. A key the tree holds no project of
  // draws the line that says so, with a Back of its own, since the list is hidden under 760px while the page draws.
  const projectSection = (key: string) => {
    const group = tree.find((candidate) => candidate.key === key) ??
      schedules.map((schedule) => scheduleProject(schedule, serving, routes)).find((candidate) => candidate.key === key);
    if (group === undefined) {
      return (
        <section class="read" aria-label="project">
          <div class="head">
            <TitleRow crumbs={[{ label: "Project" }]} onBack={navigated(backToInbox)} />
          </div>
          <p class="side-note">{noProjectText}</p>
        </section>
      );
    }
    const project = projectCheckout(group, serving, desktop?.history.projectSource ?? projectSource);
    return (
      <ProjectPage
        project={project}
        now={now}
        narrow={!wide}
        onOpen={openProjectItem}
        onNewHere={(dir) => openStarter({ folder: dir, host: project.host })}
        onBack={navigated(backToInbox)}
        onSchedule={() => setScheduling({
          project: { host: project.host, dir: project.dir },
          name: project.name,
          creator: "",
          host: project.host,
          engine: "",
        })}
      >
        <Scheduled
          client={clients.schedules}
          schedules={schedulesOf(schedules, key, serving, routes)}
          book={book}
          now={now}
          open={openSchedule}
          onToggle={(id) => setOpenSchedule((previous) => (previous === id ? "" : id))}
          onEdit={(schedule) => setScheduling({ schedule })}
          onOpenRun={openRun}
        />
      </ProjectPage>
    );
  };

  // The rows drawn with a mark, and the projects whose ended line's button draws one. A move into an open ended line marks
  // its row, which is drawn; a move behind a shut one marks that line, since its row is not drawn. Reduced motion draws no
  // mark, and the rows still land where the answer put them.
  const markedRows: ReadonlySet<string> = reduced ? new Set() : new Set(moving.keys());
  const markedLines: ReadonlySet<string> = reduced
    ? new Set()
    : new Set(
        [...moving.values()]
          .filter((move) => move.to.line === "ended" && !endedOpen.has(move.to.project))
          .map((move) => move.to.project),
      );

  // drawn is the motion the layout draws now. Under reduced motion none is drawn, and each change is a plain swap to the state after.
  const drawn = reduced ? noMotion : motion;
  // renderConvo draws a conversation of the tree: its row, and in the Archived view what runs for it. The thing held now marks
  // its conversation and carries the move; the thing being let go still marks its conversation, as leave, until its tab and
  // necks have faded.
  const renderConvo = (convo: Convo, project: Project) => {
    const fading = drawn.tree !== null && drawn.tree.convo === convo.key;
    const existing = desktop && openConversationTab(desktop.window, rowTarget(convo.row), desktop.app);
    return (
      <ConvoRow
        convo={convo}
        renderRow={(row) => (
          <InboxRow
            key={row.key}
            row={row}
            now={now}
            cursor={row.key === cursorKey}
            showHost={row.host !== project.host}
            tabAccent={existing?.tab.accent}
            moving={markedRows.has(row.key)}
            more={rowMore(row)}
            onOpen={() => {
              if (desktop?.sidebar && (panesRef.current?.clientWidth ?? 0) < 760) desktop.toggleSidebar?.();
              // A reader sidebar keeps its own Back/Forward history. A
              // Field, a live opening or an existing reader needs a handoff.
              if ((inboxHome || existing || !row.archiveId ||
                  (desktop && !durableSession(desktop.pane.target))) && openNative(row)) return;
              selectItem(row);
              setRowOpened(true);
              setBoxOpened({ column: "cursor", key: row.key });
            }}
            onSeen={() => {
              if (!desktop?.openConversation) selectItem(row);
              void writeSeen(row);
            }}
          />
        )}
        onSelect={(key) => openActivity(key.slice(runningPrefix.length))}
        held={fading ? drawn.tree : heldThing?.convo === convo.key ? heldThing : null}
        move={fading ? "leave" : drawn.move}
        running={view === "archived" && heldThing?.convo === convo.key ? runItems : undefined}
      />
    );
  };

  // notes are the error lines the list shows above its rows, in the order they were set, each led by the warning.
  const notes = [seenError, ...escapeErrors, archiveError]
    .filter((line) => line !== "")
    .map((line) => (
      <p class="inote error" role="alert" key={line}>
        <Icon name="warn" />
        <span>{line}</span>
      </p>
    ));

  // Under 760px one page draws at a time. The reader draws only once a row has been opened, so the inbox is the home page
  // until then. A shown project page, the accounts page and the hosts view take the page area, so no reader draws. At 760px
  // and wider the list and the conversation sit abreast.
  const readerRow =
    pageDrawn && !noticesPage && shownProject === null && !accountsOpen && !hostsOpen ? cursorRow : null;
  const ready = !desktop || readyReader(desktop, readerRow);
  const currentComposer = () => (readerRow === null ? undefined : composerInputs.current.get(readerRow.key));
  useLayoutEffect(() => {
    const pinnedOpen = boxOpened?.column === "pinned";
    const box = pinnedOpen ? pinnedInputs.current.get(boxOpened.key) : currentComposer();
    if (boxOpened && (box || boxOpened.key !== cursorKey || !owner)) setBoxOpened(null);
    const target = desktop?.pane.target;
    const reader = target?.kind === "session" || target?.kind === "pane"
      ? durableSession(target) ?? JSON.stringify(target) : readerRow?.key ?? null;
    const apply = () => {
      const active = document.activeElement;
      // Find can still own DOM focus during the commit that hides its Field.
      const editing = active && (!desktop || visible(active)) &&
        active.closest("input, textarea, select, [contenteditable]") &&
        active !== box && !active.closest(".reply, .pin-reply");
      focus.update(owner, reader, boxOpened, ready && (!desktop || document.hasFocus()) ? box : undefined,
        !!(pickerOpen || starter || renaming || noticesOpen || openMenu ||
          (editing && !boxOpened) || (active === inputRef.current && !boxOpened)));
    };
    if (fieldThread) return;
    apply();
    if (!desktop || !owner || document.hasFocus()) return;
    window.addEventListener("focus", apply, { once: true });
    return () => window.removeEventListener("focus", apply);
  });

  // Route plain keys only to the selected conversation. Paging also works while drafting.
  handler.current = (event: KeyboardEvent) => {
    if (!owner || (desktop && !document.hasFocus())) return;
    if (event.key === "i" || event.key === "PageUp" || event.key === "PageDown" || event.key === "End") {
      const active = document.activeElement;
      // Typing into a draft needs no document-wide overlay scan.
      if (event.key === "i" && (event.repeat || active?.closest("input, textarea, select, [contenteditable], [role=textbox]"))) return;
      if (!ready || event.defaultPrevented || event.isComposing || event.keyCode === 229 ||
          event.ctrlKey || event.metaKey || event.altKey || event.shiftKey ||
          pickerOpen || starter || noticesOpen || openMenu || flyout || renaming || overlayOpen()) return;
      if (event.key === "i") {
        const box = pinned && active?.closest(".read.pinned") ? pinnedInputs.current.get(pinned.key) : currentComposer();
        if (!box || !writable(box)) return;
        box.focus({ preventScroll: true });
        if (document.activeElement === box) event.preventDefault();
        return;
      }
      if (active && active !== document.body && active !== document.documentElement) {
        if (!visible(active) || !active.closest(".read")) return;
        if (active.closest("input, textarea, select, [contenteditable]") &&
            !active.matches(".dock-input textarea")) return;
      }
      const handle = active?.closest(".read.pinned") ? pinnedReader.current : cursorReader.current;
      if (handle?.page(event.key === "PageUp" ? "up" : event.key === "PageDown" ? "down" : "end")) {
        event.preventDefault();
      }
      return;
    }
    if (fieldThread || !plainEscape(event)) return;
    if (pickerOpen) setPickerOpen(false);
    else if (starter !== null) setStarter(null);
    else if (noticesOpen) setNoticesOpen(false);
    else if (openMenu !== null) setMenuKey(null);
    else {
      const active = document.activeElement;
      const reply = active instanceof HTMLElement && visible(active) ? replyBoxTarget(active) : null;
      if (flyout !== null && reply?.state !== stateWorking) {
        setFlyout(null);
        event.preventDefault();
        return;
      }
      if (renaming || overlayOpen() || !ready) return;
      if (event.target instanceof Element && event.target !== active) return;
      if (desktop && (!reply || event.target !== active || !active || !writable(active))) return;
      if (!reply && active?.closest("input, textarea, select, [contenteditable]")) return;
      const target = reply ?? (readerRow && {
        row: readerRow, column: "cursor" as const, state: headState(readerRow, cursorConversation),
      });
      if (!target || target.state !== stateWorking || active?.closest("[hidden]")) return;
      void escapeRow(target);
    }
    event.preventDefault();
  };
  // Transfer keyboard ownership in the same commit as composer focus. A passive effect
  // leaves the previous split pane listening during the first keystroke after a switch.
  useLayoutEffect(() => {
    if (!activeView) return;
    const listener = (event: KeyboardEvent) => handler.current?.(event);
    document.addEventListener("keydown", listener);
    return () => document.removeEventListener("keydown", listener);
  }, [activeView]);

  // activityLines are what runs under the middle conversation, drawn above its composer while its reader is drawn.
  const activityLines = readerRow === null ? [] : runningLines;
  // held is what the held card and the sheet draw: who the running thing is and what it is for, that it runs with its
  // clock, and what it is doing.
  const held = runningThing === null ? null : {
    title: runningTitle(runningThing),
    pill: runningPill(runningThing, now),
    body: () => <RunningCard thing={runningThing} now={now} />,
  };
  // shownHeld is the thing the card or the sheet holds on this width: the desk's held thing, or the phone's open thing while its
  // sheet holds it.
  const shownHeld: HeldThing | null = wide ? heldThing : sheetHeld ? openThing : null;

  // The motion of the held layout (D16). The commit that changes the held thing turns what the last commit drew into a leaving
  // card or tab, and reads the custom properties the move runs on: the chat's distance to its new place, and the aim of the open
  // row. That commit sets next, and the commit after it sets move, so a move that repeats the last one still starts. Each part
  // is left as the animation of the element that carries it ends.
  useLayoutEffect(() => {
    const panes = panesRef.current;
    const place = deskPlace(panes);
    const before = shownDesk.current;
    shownDesk.current = {
      parts: shownHeld === null || held === null ? null : { thing: shownHeld, ...held },
      sheet: !wide,
      chatLeft: place.chatLeft,
      aim: place.aim,
    };
    if (before === null) {
      return;
    }
    const change = motionOf(before.parts?.thing ?? null, shownHeld, wide);
    if (change === "") {
      return;
    }
    if (reduced) {
      setMotion(noMotion);
      return;
    }
    if (before.chatLeft !== null && place.chatLeft !== null) {
      panes?.style.setProperty("--held-dx", `${before.chatLeft - place.chatLeft}px`);
    }
    if (place.aim !== null) {
      panes?.style.setProperty("--held-aim", `${place.aim}px`);
    }
    const leaves = change === "switch" || change === "close";
    setMotion({
      move: "",
      next: change,
      card: leaves && before.parts !== null ? { ...before.parts, aim: before.aim, sheet: before.sheet } : null,
      tree: wide && change === "close" ? (before.parts?.thing ?? null) : null,
    });
  });
  useLayoutEffect(() => {
    if (motion.next !== "") {
      setMotion((current) => ({ ...current, move: current.next, next: "" }));
    }
  }, [motion]);
  // A leaving card or tab stays only while an animation runs on it, to be taken out at its animationend. One that runs none has
  // no animationend to wait for, so it is taken out at once, rather than staying for ever.
  useLayoutEffect(() => {
    const panes = panesRef.current;
    if (motion.card !== null && !animating(panes, leavingCardSelector)) {
      setMotion((current) => ({ ...current, card: null }));
    }
    if (motion.tree !== null && !animating(panes, leavingTreeSelector)) {
      setMotion((current) => ({ ...current, tree: null }));
    }
  }, [motion]);
  // A leaving card keeps the aim it folds to, its own row's, where the panes hold the aim of the open row.
  useLayoutEffect(() => {
    if (motion.card !== null && !motion.card.sheet && motion.card.aim !== null) {
      panesRef.current
        ?.querySelector<HTMLElement>('.held-card[data-move="leave"]')
        ?.style.setProperty("--held-aim", `${motion.card.aim}px`);
    }
  }, [motion.card]);
  // endMove runs on each animationend the panes hear. The element that carries a move clears its data-move when its own
  // animation ends, and a leaving card or sheet is taken out of the state once its own animation ends. The tab's ground
  // fades out before its necks have drawn back (D20), so the leaving tree is taken out at the animationend of a leaving neck,
  // or at the tab's, when no neck is still drawing back.
  const endMove = (event: AnimationEvent) => {
    const target = event.target;
    if (!(target instanceof Element)) {
      return;
    }
    // The column's chat and head crumbs animate on their own, so the animationend that bubbles up from them ends the column's move.
    const carrier = target.matches(columnFadeSelector) ? target.closest(columnMarkSelector) : target;
    const carried = carrier?.getAttribute("data-move") ?? null;
    if (carrier === null || carried === null) {
      return;
    }
    if (carried !== "leave") {
      carrier.removeAttribute("data-move");
    } else if (carrier.matches(".held-card, .held-sheet")) {
      setMotion((current) => (current.card === null ? current : { ...current, card: null }));
    } else if (carrier.matches(leavingNeckSelector) || !animating(panesRef.current, leavingNeckSelector)) {
      setMotion((current) => (current.tree === null ? current : { ...current, tree: null }));
    }
  };
  // The leaving copy of a card or sheet takes no press: it is folding away, and pointer-events are off while it is.
  const leavingPress = () => undefined;
  const leaving = drawn.card;
  const leavingCard =
    leaving !== null && !leaving.sheet ? (
      <HeldCard title={leaving.title} pill={leaving.pill} move="leave" onFoldBack={leavingPress}>
        {leaving.body()}
      </HeldCard>
    ) : null;
  const leavingSheet =
    leaving !== null && leaving.sheet ? (
      <HeldSheet title={leaving.title} pill={leaving.pill} move="leave" onClose={leavingPress}>
        {leaving.body()}
      </HeldSheet>
    ) : null;
  // heldCard is the held thing's card at the desk, carrying the move. The card folding away comes before it in deskCards, so
  // the held card keeps its place among the children of the column.
  const heldCard =
    heldThing === null || held === null ? null : (
      <HeldCard title={held.title} pill={held.pill} move={drawn.move} onFoldBack={closeRunning}>
        {held.body()}
      </HeldCard>
    );
  // heldSheet is the thing the phone's sheet holds under its conversation's head, when sheetHeld says it does.
  const heldSheet =
    !sheetHeld || held === null ? null : (
      <HeldSheet title={held.title} pill={held.pill} move={drawn.move} onClose={closeRunning}>
        {held.body()}
      </HeldSheet>
    );
  const deskCards = leavingCard === null && heldCard === null ? undefined : (
    <>
      {leavingCard}
      {heldCard}
    </>
  );
  const sheetCards = leavingSheet === null && heldSheet === null ? undefined : (
    <>
      {leavingSheet}
      {heldSheet}
    </>
  );
  const middleColumn = (
    <ReaderColumn
      column="cursor"
      fieldThread={fieldThread}
      clients={clients}
      now={now}
      sight={sight}
      row={readerRow}
      conversation={cursorConversation}
      trouble={troubles.get(cursorKey)}
      rows={visited}
      interrupts={interrupts}
      head={(row, conversation) => headOf(row, conversation, true)}
      narrow={!wide}
      hidden={headHidden}
      onHide={hideHeader}
      onShow={showHeader}
      onBack={wide ? undefined : navigated(backToInbox)}
      finding={cursorFinding}
      matches={cursorMatches}
      current={cursorCurrent}
      onFind={setCursorFind}
      inputs={composerInputs}
      handles={composerHandles}
      reader={cursorReader}
      older={cursorOlder}
      sending={cursorSending}
      addSending={addSending}
      deliverSending={deliverSending}
      retractSending={retractSending}
      open={open}
      onToggleOpen={toggleOpen}
      ask={askCalls}
      onInterrupt={(row) =>
        void escapeRow({ row, column: "cursor", state: headState(row, cursorConversation) })
      }
      interrupt={interruptRow}
      activity={<>
        {watchedRow && liveActivity && failedLiveRead === liveActivity && <p role="alert" class="inote error">
          {seenFailedText} <button onClick={() => void writeSeen(watchedRow)}>Retry</button>
        </p>}
        <ActivityLines
          lines={activityLines}
          now={now}
          open={runningThing === null ? null : runningId}
          onOpen={openActivity}
        />
      </>}
      held={deskCards}
      holds={heldThing !== null}
      sheet={sheetCards}
      move={wide ? drawn.move : ""}
    />
  );
  const listOnly = inboxHome && !accountsOpen && !hostsOpen && shownProject === null && !openThing;
  const reading = desktop && !listOnly && !accountsOpen && !hostsOpen && shownProject === null &&
    !noticesPage && !openThing && cursorRow && desktop.pane.target.kind !== "inbox";
  const sidebar = reading && desktop.sidebar;
  const renderField = listOnly && !browsing && !noticesPage ? desktop?.renderField : undefined;
  // A Field or standalone reader has no list to animate. Establish a fresh
  // baseline when the list appears so hidden changes never replay as moves.
  const trackMoves = !desktop || (showing.current && !renderField && (reading ? !!sidebar : !listHides));
  // A list answer is read against the last: each conversation it draws at another spot has moved, and is marked for moveMs
  // on the App's clock. The open entry the answer holds in its place does not move, and neither does a row the owner moved
  // from this page. The first answer moves nothing. A move leaves no toast.
  useEffect(() => {
    if (!trackMoves) {
      lastSpots.current = null;
      setMoving(previous => previous.size ? new Map() : previous);
      return;
    }
    const spots = spotsOfAnswer(rows, serving);
    const before = lastSpots.current;
    lastSpots.current = spots;
    if (before === null) {
      return;
    }
    const moves = movesBetween(before, spots).filter((move) => move.row.key !== keptKey && !rowMarks.has(move.row.key));
    if (moves.length === 0) {
      return;
    }
    setMoving((previous) => {
      const next = new Map(previous);
      for (const move of moves) {
        next.set(move.row.key, move);
      }
      return next;
    });
    for (const move of moves) {
      const key = move.row.key;
      const pending = moveTimers.current.get(key);
      if (pending !== undefined) {
        toastClock.clearTimeout(pending);
      }
      moveTimers.current.set(
        key,
        toastClock.setTimeout(() => {
          moveTimers.current.delete(key);
          setMoving((previous) => {
            if (!previous.has(key)) {
              return previous;
            }
            const next = new Map(previous);
            next.delete(key);
            return next;
          });
        }, moveMs),
      );
    }
  }, [rows, trackMoves]);
  // Clear outstanding marks on unmount or when the list disappears.
  useEffect(() => {
    const timers = moveTimers.current;
    return () => {
      for (const handle of timers.values()) {
        toastClock.clearTimeout(handle);
      }
      timers.clear();
    };
  }, [trackMoves]);
  // A held card may temporarily collapse the browser inbox to its rail.
  const railed = !desktop && !listOnly && (collapsed || (heldThing !== null && overlay));
  // Keep the band's spend line current behind the rail, but mount the open detail only at the visible trigger.
  const usageBand = quota || legacyBand ? (
    <UsageBand
      rows={usageRows}
      quota={quota}
      legacyUnavailable={legacyUnavailable}
      now={now}
      spend={usageSpend}
      onOpen={() => setUsageOpen(true)}
      onAccounts={openAccounts}
      popover={railed ? undefined : usageDetail}
    />
  ) : undefined;
  const usageRow = collapsed ? defaultRow(usageRows) : null;
  const tile = quota ? { quota } : usageRow ? { row: usageRow, legacyUnavailable } : undefined;
  // The usage popover shuts whenever the inbox collapses or expands, so it never opens beside the rail from the band.
  useEffect(() => {
    setUsageOpen(false);
  }, [collapsed]);

  useEffect(() => { if (!activeView) setUsageOpen(false); }, [activeView]);
  if (fieldThread) return <>
    {fieldThread.header?.(fieldThread.active ? sessionGoal(clients, readerRow, cursorConversation) : undefined)}
    {seenError && watchedRow?.unseen && <p role="alert">{seenError}{" "}
      <button onClick={() => void writeSeen(watchedRow)}>Retry</button>
    </p>}
    {escapeErrors.map(error => <p key={error} role="alert">{error}</p>)}
    {middleColumn}
  </>;
  const meters = desktop?.usageSlot && showStrip && createPortal(<>
        <UsageStrip {...readout} open={usageOpen} selected={selectedProvider} toggle={provider => {
          if (provider) setUsageProvider(provider);
          setUsageOpen(!usageOpen || !!provider && provider !== selectedProvider);
        }}/>
        {usageOpen && <UsageDetail {...readout} selected={selectedProvider} select={setUsageProvider}
          clients={clients} quota={quota} refresh={rereadAccounts} onAccounts={openAccounts} close={() => setUsageOpen(false)}/>}
      </>, desktop.usageSlot);
  if (renderField) {
    return <>{meters}{renderField(() => browse(true))}</>;
  }
  return (
    <main class="app" hidden={suspended}>
      {meters}
      <div
        ref={panesRef}
        class={`panes${pinned !== null ? " split" : ""}${overlay ? " overlay" : ""}`}
        data-desktop-list={reading ? (sidebar ? "sidebar" : "hidden") : undefined}
        data-inbox={listOnly ? "list" : railed ? "collapsed" : "expanded"}
        data-side={heldThing !== null ? "held" : usageShown ? "panel" : "rail"}
        onAnimationEnd={endMove}
      >
        {railed && (
          <InboxRail
            tiles={tiles}
            flyout={flyoutModel}
            now={now}
            onMark={expandInbox}
            onTile={goToProject}
            onHover={hoverTile}
            onHoverOff={hoverOff}
            onFlyoutRow={openFlyoutItem}
            onFlyoutPage={openProject}
            usage={
              tile && { ...tile, onOpen: () => setUsageOpen((open) => !open), popover: usageDetail }
            }
            onNew={() => openStarter()}
            onSearch={() => {
              expandInbox();
              openSearchField("");
            }}
            unread={unreadCount(alerts)}
            onNotices={() => setNoticesOpen(true)}
            onPicker={() => setPickerOpen(true)}
          />
        )}
        {noticesOpen && (
          <NoticeCentre
            rows={alertRows}
            failed={alertsFailed}
            head={(row) => noticeHead(row, shownRows)}
            now={now}
            narrow={!wide}
            onOpen={(row) => {
              seenUnder(row.key);
              setNoticesOpen(false);
              openNotice(row);
            }}
            onReadAll={() => onAlertsSeen(unseenIds(alerts), false)}
            onClose={() => setNoticesOpen(false)}
          />
        )}
        <div class="list" hidden={reading ? !sidebar : listHides}>
          {(!reading || sidebar) && <Inbox
            onField={desktop?.renderField ? navigated(() => {
              backToInbox();
              setNoticesOpen(false);
              browse(false);
            }) : onField && (() => onField(cursorRow))}
            view={view}
            state={!answered ? "loading" : listFailed ? "error" : "ready"}
            projects={projects}
            waitingOf={waitingOf}
            counts={counts}
            narrow={view === "inbox" ? narrowBy : ""}
            onNarrow={setNarrowBy}
            search={searchText}
            onSearch={openSearchField}
            searchRef={inputRef}
            folded={folded}
            onFold={(key) => setFolded((previous) => withMember(previous, key, !previous.has(key)))}
            endedOpen={endedOpen}
            onEnded={(key) => setEndedOpen((previous) => withMember(previous, key, !previous.has(key)))}
            renderConvo={renderConvo}
            archivedCount={archivedCount}
            onView={openView}
            onRetry={onRetry}
            onNew={() => openStarter()}
            unread={unreadCount(alerts)}
            onNotices={() => setNoticesOpen(true)}
            onHosts={openHosts}
            onPicker={() => setPickerOpen(true)}
            onOpenProject={openProject}
            onCollapse={desktop ? (sidebar ? desktop.toggleSidebar : undefined) : wide && !listOnly ? toggleInbox : undefined}
            onAccounts={openAccounts}
            moving={markedLines}
            notes={notes}
            desktop={!!desktop}
            band={desktop ? undefined : usageBand}
            sight={sight}
            now={now}
            scheduled={scheduleCounts}
          />}
        </div>
        {shownProject !== null && !noticesPage && projectSection(shownProject)}
        {accountsOpen && !noticesPage && (
          <section class="read accounts-read" aria-label="Accounts and routes">
            <AccountsPage clients={clients} narrow={!wide} onBack={closeAccounts} />
          </section>
        )}
        {hostsOpen && !noticesPage && (
          <section class="read hosts-read" aria-label="Hosts">
            <TitleRow crumbs={[{ label: "Hosts" }]} onBack={wide ? undefined : closeHosts} />
            <HostsView status={host} now={now} />
          </section>
        )}
        {middleColumn}
        <ReaderColumn
          column="pinned"
          clients={clients}
          now={now}
          sight={sight}
          row={pinned}
          conversation={pinnedConversation}
          trouble={pinned === null ? undefined : troubles.get(pinned.key)}
          rows={pinnedRows}
          interrupts={interrupts}
          head={headOf}
          narrow={!wide}
          hidden={headHidden}
          onHide={hideHeader}
          onShow={showHeader}
          onBack={closePin}
          finding={pinnedFinding}
          matches={pinnedMatches}
          current={pinnedCurrent}
          onFind={setPinnedFind}
          inputs={pinnedInputs}
          handles={pinnedHandles}
          reader={pinnedReader}
          older={pinnedOlder}
          sending={pinnedSending}
          addSending={addSending}
          deliverSending={deliverSending}
          retractSending={retractSending}
          open={false}
          interrupt={interruptRow}
          onInterrupt={(row) =>
            void escapeRow({ row, column: "pinned", state: headState(row, pinnedConversation) })
          }
        />
        {usageShown && wide && (
          <SidePanel label="Usage" tone="quiet" href={shownForm} onClose={closeUsage}>
            <UsagePanel totals={usageTotals} />
          </SidePanel>
        )}
        {usageShown && !wide && (
          <Sheet title="Usage" onClose={closeUsage}>
            <UsagePanel totals={usageTotals} headless />
          </Sheet>
        )}
      </div>
      {toast !== null && (toast.kind !== "archived" || !wide) && (
        <Toast
          text={toast.kind === "usage" ? toast.text : `Archived “${toast.row.label}”.`}
          actions={toast.kind === "usage" ? [] : [undoAction]}
        />
      )}
      {renaming !== null && (
        <RenameField
          key={renaming.row.key}
          title={renaming.row.label}
          note={renaming.note}
          saving={renaming.saving}
          onSave={(title) => void renameRow(renaming.row, title)}
          onCancel={() => setRenaming(null)}
        />
      )}
      {pickerOpen && (
        <NewPanel
          clients={clients}
          rows={rows}
          sheet={!wide}
          onRun={(pane) => {
            setPickerOpen(false);
            setPending({ kind: "pane", id: pane, started: true });
          }}
          onStartIn={(dir) => openStarter({ folder: dir, host: host?.host ?? "" })}
          onClose={() => setPickerOpen(false)}
        />
      )}
      {scheduling !== null && (
        <ScheduleForm
          client={clients.schedules}
          target={scheduling}
          hosts={hostsToChoose(host, now)}
          sheet={!wide}
          onSaved={(schedule) => {
            book.take(schedule);
            setScheduling(null);
            setOpenSchedule(schedule.id);
            const saved = scheduleProject(schedule, serving, routes);
            const checkout = checkoutKey(saved.dir, saved.host, serving);
            const source = shownRows.find(row => checkoutKey(row.project, row.host, serving) === checkout);
            openProject(saved.key, source?.key);
          }}
          onClose={() => setScheduling(null)}
        />
      )}
      {starter !== null && (
        <Starter
          clients={clients}
          hosts={liveHosts(host, now)}
          defaultHost={host?.defaultHost || host?.host || ""}
          folder={starter.folder}
          host={starter.host}
          sheet={!wide}
          onStarted={(session) => {
            setStarter(null);
            (onSessionStarted ?? local.add)(startedSession(session, now));
            if (!desktop) {
              setView("inbox");
              setNarrowBy("");
              setSearchText(null);
            }
            setPending({ kind: "session", id: session, started: true });
          }}
          onClose={() => setStarter(null)}
        />
      )}
    </main>
  );
}

function readAsSeen(row: Row, written: ReadonlyMap<string, number | WeakRef<Row>>): Row {
  const mark = written.get(row.key);
  const covered = typeof mark === "number" ? row.changed <= mark : row === mark?.deref();
  return row.unseen && covered ? { ...row, unseen: false } : row;
}

// HeldParts is what a held card or sheet draws, as a render drew it: the thing, its title, its pill, and its body.
interface HeldParts {
  thing: HeldThing;
  title: string;
  pill: HeldPill;
  body: () => JSX.Element;
}

// LeavingCard is a card or sheet folding away: its parts as they last drew, the aim its fold runs to, and whether it is the
// phone's sheet.
interface LeavingCard extends HeldParts {
  aim: number | null;
  sheet: boolean;
}

// HeldMotion is the motion the held layout draws (D16). move is what the held thing, its tab and its necks carry. next is the
// move the commit after the one that clears move draws, so a move that repeats the last one still starts its animations. card
// is the card folding away and tree the held thing whose tab and necks fade away; each stays drawn until its own animationend.
interface HeldMotion {
  move: HeldMove;
  next: HeldMove;
  card: LeavingCard | null;
  tree: HeldThing | null;
}

const noMotion: HeldMotion = { move: "", next: "", card: null, tree: null };

// DeskShown is what the held layout drew at the last commit: the parts of the held card or sheet, whether it was the phone's
// sheet, and where the cursor's column and the open row stood.
interface DeskShown {
  parts: HeldParts | null;
  sheet: boolean;
  chatLeft: number | null;
  aim: number | null;
}

// motionOf is the move a change of the held thing draws, from before to after. At the desk every change draws its move. On the
// phone only the sheet's opening and closing draw one: the chat does not move, and a sheet that changes to another thing is a
// plain swap.
function motionOf(before: HeldThing | null, after: HeldThing | null, wide: boolean): HeldMove {
  const move = heldMove(before, after);
  return wide || move === "open" || move === "close" ? move : "";
}

// offsetWithin is the top and left of element within root, summed over the offsets between them. offsetTop and offsetLeft leave
// out the transforms a move is running, so a place read during a move is the one the layout gives. It is null when root is not
// among element's offset parents.
function offsetWithin(element: HTMLElement, root: HTMLElement): { top: number; left: number } | null {
  let top = 0;
  let left = 0;
  let at: HTMLElement | null = element;
  while (at !== null && at !== root) {
    top += at.offsetTop;
    left += at.offsetLeft;
    at = (at.offsetParent as HTMLElement | null) ?? null;
  }
  return at === root ? { top, left } : null;
}

// deskPlace reads where the held layout stands within panes: the left edge of the cursor's chat, which is its reader, and the aim
// of the held card, the middle of the open row from the card's top, which is --held-aim. Both come from offsetTop and offsetLeft.
function deskPlace(panes: HTMLElement | null): { chatLeft: number | null; aim: number | null } {
  const reader = panes?.querySelector<HTMLElement>('section[aria-label="reader"] > .reader') ?? null;
  const card = panes?.querySelector<HTMLElement>(".held-card") ?? null;
  const row = panes?.querySelector<HTMLElement>('[data-held="open"]') ?? null;
  const chat = panes !== null && reader !== null ? offsetWithin(reader, panes) : null;
  const cardAt = panes !== null && card !== null ? offsetWithin(card, panes) : null;
  const rowAt = panes !== null && row !== null ? offsetWithin(row, panes) : null;
  return {
    chatLeft: chat?.left ?? null,
    aim: cardAt !== null && rowAt !== null && row !== null ? rowAt.top + row.offsetHeight / 2 - cardAt.top : null,
  };
}

// leavingCardSelector and leavingTreeSelector name the card or sheet folding away, and the tab and necks fading away, while
// they carry leave.
const leavingCardSelector = '.held-card[data-move="leave"], .held-sheet[data-move="leave"]';
const leavingTreeSelector = '[data-held][data-move="leave"]';
// leavingNeckSelector names the necks of a leaving tree, the rows and marks that draw back into their rows, which are every leaving
// element but the tab, .convo-block[data-held="tab"].
const leavingNeckSelector = '[data-held][data-move="leave"]:not(.convo-block[data-held="tab"])';
// columnMarkSelector is the column that carries a move, and columnFadeSelector the parts of it whose animations run on their own,
// as style.css draws them: the chat's reader and send box, which move or fade, and the head's crumbs and machine band, which
// fade.
const columnMarkSelector = ".read[data-move]";
const columnFadeSelector =
  ".read[data-move] > .reader, .read[data-move] > .send, .read[data-move] .convo-head .crumbs, .read[data-move] .convo-head .machine-band";

// animating says whether an element under root that matches selector runs an animation now, on the element itself or on its
// ::before or ::after, where a neck draws back. An element's own getAnimations leaves out its pseudo-elements, so the animations
// are read from the document, each by the element it is on. A document with no Web Animations runs none.
function animating(root: HTMLElement | null, selector: string): boolean {
  if (root === null || typeof root.ownerDocument.getAnimations !== "function") {
    return false;
  }
  return root.ownerDocument.getAnimations().some((animation) => {
    const target = (animation.effect as KeyframeEffect | null)?.target ?? null;
    return target !== null && root.contains(target) && target.matches(selector);
  });
}

// heldOpenKey is the key of the open row the inbox keeps drawn while a list answer archives it, or ends it while the row was
// drawn unended. That is the cursor's row, drawn unarchived at the last commit, which the answer now archives with no local
// archive mark of its own, or drawn unended, which the answer now ends. The cursor's move to another row ends the hold, as
// does any other view than the inbox. It is "" when nothing is held.
function heldOpenKey(
  drawn: Row | null,
  cursorKey: string,
  view: View,
  rows: readonly Row[],
  rowMarks: ReadonlyMap<string, boolean>,
): string {
  if (view !== "inbox" || drawn === null || drawn.key !== cursorKey) {
    return "";
  }
  const answered = rows.find((row) => row.key === drawn.key);
  const held = answered !== undefined && (answered.archived || (answered.ended === true && drawn.ended !== true));
  return held && !rowMarks.has(drawn.key) ? drawn.key : "";
}

// spotsOfAnswer is where a rows answer draws each conversation, in the inbox and the Archived view. It reads the answer's own
// rows alone: no local archive mark and no held open row.
function spotsOfAnswer(rows: readonly Row[], host: string): Map<string, Placed> {
  return spotsOf(buildTree({ rows, host, view: "inbox" }), buildTree({ rows, host, view: "archived" }));
}

// withRowMark applies the archive mark a landed call left to a row. A row with no mark is returned as it is.
function withRowMark(row: Row, marks: Map<string, boolean>): Row {
  const mark = marks.get(row.key);
  return mark === undefined ? row : { ...row, archived: mark };
}

// Renaming is the Rename field's state: the row it is open on, the note its last call left, and whether a call is in flight.
interface Renaming {
  row: Row;
  note: string;
  saving: boolean;
}

// withRenamed applies the title a landed rename gave a row. A row with no title held is returned as it is.
function withRenamed(row: Row, titles: ReadonlyMap<string, string>): Row {
  const title = titles.get(row.key);
  return title === undefined ? row : { ...row, label: title };
}

// keepRenamed drops each held title that the rows answer carries, or whose row the answer no longer lists, and keeps the
// rest. It returns previous as it is when it drops none.
function keepRenamed(previous: ReadonlyMap<string, string>, rows: readonly Row[]): ReadonlyMap<string, string> {
  const listed = new Map(rows.map((row) => [row.key, row.label]));
  const kept = [...previous].filter(([key, title]) => {
    const label = listed.get(key);
    return label !== undefined && label !== title;
  });
  return kept.length === previous.size ? previous : new Map(kept);
}

// lineWrite runs one write whose failure shows a fixed line. A failure sets the line to failed and runs no landed; a
// write that lands clears the line and runs landed.
async function lineWrite(
  write: () => Promise<unknown>,
  failed: string,
  setLine: (text: string) => void,
  landed: () => void,
): Promise<void> {
  try {
    await write();
  } catch {
    setLine(failed);
    return;
  }
  setLine("");
  landed();
}

// keepEntries adds the entry to the entries that keep a box and refreshes each kept entry from the latest list. An
// entry missing from the list is kept as it was. It returns previous itself when nothing changes, so an unchanged list
// does not render again.
function keepEntries<T extends { key: string }>(previous: T[], latest: T[], added: T | null): T[] {
  const kept = previous.map((held) => latest.find((entry) => entry.key === held.key) ?? held);
  if (added !== null && !kept.some((entry) => entry.key === added.key)) {
    kept.push(added);
  }
  const unchanged = kept.length === previous.length && kept.every((entry, position) => entry === previous[position]);
  return unchanged ? previous : kept;
}

// markOffline marks each row on a host the page judges offline at now, as the host's entry in sight gives it: the row is
// unreachable, so it draws offline and takes no input, and it carries the words that say when its host was last heard. A
// row on a host that is live, or not listed, is given as it is.
export function markOffline(rows: Row[], sight: HostSight, now: number): Row[] {
  return rows.map((row) => {
    if (row.serviceRole) return row;
    const entry = sight.get(row.host);
    return hostOffline(entry, now) ? { ...row, unreachable: true, heard: heardWords(entry, now) } : row;
  });
}

// stripHost is the host a page's strip names, with the meters the head's machine band draws for it (round 8, D7). Every
// host's meters are its own HostEntry's stats, as the status lists them, and draw nothing while the entry does not answer.
// A pane or headless session row on another host names that host, with the stats of its entry, or none when the status
// lists no entry for it. A row with no host, such as a Sessions.List row, and a page with no row take the status's first
// entry, the controller's, since serve lists it first; so does a row on the serving host that no entry names. With no
// status there is no host part.
export function stripHost(row: Row | null, host: HostStatusResponse | null): StripHost | null {
  if (host === null) {
    return null;
  }
  const rowHost = row?.host ?? "";
  if (rowHost !== "" && rowHost !== host.host) {
    return { host: rowHost, stats: entryStats(host.hosts.find((candidate) => candidate.name === rowHost)) };
  }
  const own = rowHost === "" ? undefined : host.hosts.find((candidate) => candidate.name === host.host);
  return { host: host.host, stats: entryStats(own ?? host.hosts[0]) };
}

// entryStats are the stats an entry in Host.Status draws as meters: the newest the host reported, and none for an entry
// that does not answer or that is not listed.
function entryStats(entry: HostStatusResponse["hosts"][number] | undefined): HostStat[] {
  return entry === undefined || !entry.reachable ? [] : entry.stats;
}

// failureReason is why a call failed, as a page's note says it: that the server did not answer, for a call that never
// reached it or failed unavailable, past its deadline or unknown, and the error's own message otherwise.
function failureReason(error: unknown): string {
  const failure = ConnectError.from(error);
  return noAnswerCodes.has(failure.code) ? noAnswerText : failure.rawMessage;
}

// withoutKey is a copy of marks without key, or marks itself when it holds no key, so a state set with it changes only
// when the key was there.
function withoutKey<Value>(marks: Map<string, Value>, key: string): Map<string, Value> {
  if (!marks.has(key)) {
    return marks;
  }
  const next = new Map(marks);
  next.delete(key);
  return next;
}

// withoutTakenOver drops key's interrupt mark once conversation, the stream the page holds for that row, takes over from
// it: the stream reports interrupting, or a turn other than the one the mark held at the press. A stream with no state
// yet keeps the mark, and marks comes back as it is when key holds none.
function withoutTakenOver(
  marks: Map<string, number>,
  key: string,
  conversation: Conversation | null,
): Map<string, number> {
  const held = marks.get(key);
  const state = conversation?.state;
  if (held === undefined || state === undefined || (!state.interrupting && Number(state.turnSince) === held)) {
    return marks;
  }
  return withoutKey(marks, key);
}

// pruneSent drops the sent entries of each row whose conversation is held, and returns previous itself when none is sent.
function pruneSent(
  previous: Map<string, Sending[]>,
  held: { key: string; conversation: Conversation | null }[],
): Map<string, Sending[]> {
  let next = previous;
  for (const { key, conversation } of held) {
    const entries = previous.get(key);
    if (entries === undefined) {
      continue;
    }
    const kept = unsentEntries(entries, conversation);
    if (kept === entries) {
      continue;
    }
    if (next === previous) {
      next = new Map(previous);
    }
    if (kept.length === 0) {
      next.delete(key);
    } else {
      next.set(key, kept);
    }
  }
  return next;
}

// afterDelta drops the delivered sent entries of one row: a delta that a row's stream applies after a message's delivered
// receipt ends that message's sending, since the page then holds the conversation as it stands past the send. An entry
// whose receipt has not arrived stays. It returns previous itself when none is dropped.
function afterDelta(previous: Map<string, Sending[]>, key: string): Map<string, Sending[]> {
  const entries = previous.get(key);
  if (entries === undefined) {
    return previous;
  }
  const kept = entries.filter((entry) => !entry.delivered);
  if (kept.length === entries.length) {
    return previous;
  }
  const next = new Map(previous);
  if (kept.length === 0) {
    next.delete(key);
  } else {
    next.set(key, kept);
  }
  return next;
}

// withoutSent drops the texts from the sending entries of one row, and returns previous itself when none is dropped.
function withoutSent(previous: Map<string, Sending[]>, key: string, texts: string[]): Map<string, Sending[]> {
  const entries = previous.get(key);
  if (entries === undefined) {
    return previous;
  }
  const kept = withoutTexts(entries, texts);
  if (kept === entries) {
    return previous;
  }
  const next = new Map(previous);
  if (kept.length === 0) {
    next.delete(key);
  } else {
    next.set(key, kept);
  }
  return next;
}

// resolveIndex finds the cursor's entry, or the index it sat at, clamped into the entries; -1 when there are none.
function resolveIndex(items: Row[], cursor: Cursor): number {
  if (items.length === 0) {
    return -1;
  }
  const found = items.findIndex((item) => item.key === cursor.key);
  return found >= 0 ? found : clamp(cursor.index, items.length);
}

// noticeEntry finds the row a notice's key names among the rows the list shows: a pane row by pane id, or a session row by
// session id. A key that names neither, such as a limit's, finds nothing.
function noticeEntry(rows: Row[], key: NoticeKey | undefined): Row | undefined {
  const pane = key?.pane ?? "";
  const session = key?.session ?? "";
  return rows.find((row) => (row.kind === "pane" ? pane !== "" && row.id === pane : session !== "" && row.id === session));
}

// workConversation is what a row's work is drawn from: its session, whether it is a pane, the background tasks its stream
// holds, and the call that blocks it, when its stream holds one.
function workConversation(row: Row, conversation: Conversation | null): WorkConversation {
  return {
    session: row.archiveKind === "none" ? "" : row.archiveId,
    pane: row.kind === "pane",
    background: conversation?.state?.background ?? [],
    blocking: conversation?.state?.blocking,
  };
}

// shownEntry is the entry App's address names for a row: a session by its id, or a pane by its host and id.
function shownEntry(row: Row): Entry {
  return row.kind === "session" ? { kind: "session", id: row.id } : { kind: "pane", host: row.host, pane: row.id };
}

// addressKey is the key the list gives the row an address names, which the cursor is moved to.
function addressKey(entry: Extract<Entry, { kind: "session" | "pane" }>): string {
  return entry.kind === "session" ? `session:${entry.id}` : `pane:${entry.host}:${entry.pane}`;
}

// usageRead is the latest read of a session's totals: the session it was for, and the totals it answered.
interface UsageRead {
  session: string;
  totals: UsageSessionTotal[];
}

// useSessionTotals is the totals of the row's session, from SessionTotals. It reads once when the row's conversation opens,
// which is when the row's session becomes the one the middle draws, and again when the row's state moves from working to
// any other state, as a turn ends. A row with no archiveId makes no read. The totals are those of the latest read for the
// row's session: a read that fails answers none, and so does one that answers no totals, and none is held while the
// session's first read is pending.
function useSessionTotals(clients: Clients, row: Row | null): UsageSessionTotal[] {
  const session = row?.archiveId ?? "";
  const state = row?.state ?? "";
  const [read, setRead] = useState<UsageRead>({ session: "", totals: [] });
  const last = useRef<{ session: string; state: string } | null>(null);
  const latest = useRef(0);
  useEffect(() => {
    const previous = last.current;
    last.current = { session, state };
    const opened = previous === null || previous.session !== session;
    const turnEnded = !opened && previous?.state === stateWorking && state !== stateWorking;
    if (!opened && !turnEnded) {
      return;
    }
    // A read from before this one is ignored once this one starts, so the latest read is the one that answers.
    const ask = ++latest.current;
    if (session === "") {
      return;
    }
    clients.usage.sessionTotals({ session }).then(
      (answer) => {
        if (ask === latest.current) {
          setRead({ session, totals: answer.totals });
        }
      },
      () => {
        if (ask === latest.current) {
          setRead({ session, totals: [] });
        }
      },
    );
  }, [clients, session, state]);
  return read.session === session ? read.totals : [];
}

function clamp(index: number, length: number): number {
  return Math.min(Math.max(index, 0), length - 1);
}

// findCurrent is the match a find bar shows: the stored one, clamped into the matches, and -1 when none match.
function findCurrent(stored: number, matches: number): number {
  return matches === 0 ? -1 : clamp(stored, matches);
}

// treeEntries lists the rows the tree draws, in the order it draws them: each project not folded, its conversations, then,
// while its ended line is open, its ended conversations.
function treeEntries(
  projects: readonly Project[],
  folded: ReadonlySet<string>,
  endedOpen: ReadonlySet<string>,
): Row[] {
  return projects
    .filter((project) => !folded.has(project.key))
    .flatMap((project) => [...project.convos, ...(endedOpen.has(project.key) ? project.ended : [])])
    .map((convo) => convo.row);
}

// withMember is the set with key in it when member, or out of it, and previous itself when it already is.
function withMember(previous: Set<string>, key: string, member: boolean): Set<string> {
  if (previous.has(key) === member) {
    return previous;
  }
  const next = new Set(previous);
  if (member) {
    next.add(key);
  } else {
    next.delete(key);
  }
  return next;
}
