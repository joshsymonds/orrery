import type { ComponentChildren, JSX, Ref, VNode } from "preact";
import { Fragment } from "preact";

import { Dir } from "./dir";
import { FilterChip } from "./filterchip";
import { Icon } from "./glyphs";
import type { HostSight } from "./hostreach";
import { noticesTip } from "./inboxrail";
import { Mark, wordmark } from "./mark";
import type { ScheduleCount } from "./schedules";
import type { Convo, Project, View } from "./tree";
import { type Counts, type Narrow } from "./treefilter";

// InboxProps are the Inbox's inputs: the view and the load state, the projects already narrowed and searched, each
// project's waiting number over the whole tree by its key, the counts for the chips, and the presses and the state they
// change. search is null while the search field is closed. unread is the notices the log holds unread, which the bell
// counts, and onNotices is the bell's press.
export interface InboxProps {
  view: View;
  state: "loading" | "error" | "ready";
  projects: Project[];
  waitingOf: ReadonlyMap<string, number>;
  counts: Counts;
  narrow: Narrow;
  onNarrow: (by: Narrow) => void;
  search: string | null;
  onSearch: (text: string | null) => void;
  searchRef?: Ref<HTMLInputElement>;
  folded: ReadonlySet<string>;
  onFold: (key: string) => void;
  endedOpen: ReadonlySet<string>;
  onEnded: (key: string) => void;
  // renderConvo draws a conversation of the tree, with the project whose card holds it.
  renderConvo: (convo: Convo, project: Project) => VNode;
  archivedCount: number;
  onView: (view: View) => void;
  onRetry?: () => void;
  onNew: () => void;
  onField?: () => void;
  unread: number;
  onNotices: () => void;
  // onHosts is the head's Hosts control, which opens the hosts view. The head draws it only when given.
  onHosts?: () => void;
  onPicker?: () => void;
  // onOpenProject is the press on a project's head, which opens the project's page.
  onOpenProject?: (key: string) => void;
  // onCollapse is the foot's control that collapses the inbox to its rail. The foot draws it only when given.
  onCollapse?: () => void;
  // onAccounts is the foot's gear, which opens the accounts and routes page. The foot draws it only when given.
  onAccounts?: () => void;
  // moving is the projects whose ended line's button is marked as moving: a move landed behind that shut line.
  moving?: ReadonlySet<string>;
  // notes are the page's error lines, drawn above the rows, under the chips and the search field, as round 6 draws them.
  notes?: ComponentChildren;
  // band is the usage band, drawn right under the head, as round 8 draws it. The inbox draws it only when given.
  desktop?: boolean;
  band?: ComponentChildren;
  // sight is each listed host's entry, and now the page's clock in unix seconds: a card's head says when its host was last
  // heard, offline once the page judges it so. Absent, the card heads say
  // nothing of their hosts' hearing.
  sight?: HostSight;
  now?: number;
  // scheduled is each project's schedules, by project key. The inbox says the pending ones and Archived the finished.
  scheduled?: ReadonlyMap<string, ScheduleCount>;
}

// Inbox draws the web's inbox column as round 6 draws it: the head with the mark, the name, search, the Hosts control when
// it is given, the bell and New; under it the two chips, each only when its count is not zero, the search field while
// search is open, and the body.
// The head's bell counts the unread notices in the new role, and opens the notice centre. The body is loading, the
// error, "Nothing is running." when nothing is listed, "Nothing matches" when a search finds no project, or each project
// as a card. Archived draws its title and count in place of the chips. The foot leads to Archived, or back.
export function Inbox({
  view,
  state,
  projects,
  waitingOf,
  counts,
  narrow,
  onNarrow,
  search,
  onSearch,
  searchRef,
  folded,
  onFold,
  endedOpen,
  onEnded,
  renderConvo,
  archivedCount,
  onView,
  onRetry,
  onNew,
  onField,
  unread,
  onNotices,
  onHosts,
  onPicker,
  onOpenProject,
  onCollapse,
  onAccounts,
  moving,
  notes,
  band, desktop,
  sight = new Map(),
  now,
  scheduled,
}: InboxProps): JSX.Element {
  // The chips count the drawn tree, so they draw only while it is drawn: not while loading or after a failed read, as on
  // Android's home.
  const showChips = view === "inbox" && state === "ready" && (counts.waiting > 0 || counts.fresh > 0);
  return (
    <nav class="inbox" aria-label="inbox">
      <header class="inbox-head">
        {!desktop && <Mark />}
        <span class="name">{desktop ? "Inbox" : <>Vada{wordmark()}</>}</span>
        <span class="end">
          <button
            type="button"
            class="btn quiet icon-only"
            aria-label="Search conversations"
            onClick={() => onSearch("")}
          >
            <Icon name="search" />
          </button>
          {onHosts !== undefined && (
            <button
              type="button"
              class="btn quiet icon-only"
              aria-label="Hosts"
              title="Hosts"
              onClick={() => onHosts()}
            >
              <Icon name="host" />
            </button>
          )}
          <button
            type="button"
            class="btn quiet icon-only badged"
            aria-label="Notices"
            title={noticesTip(unread)}
            onClick={() => onNotices()}
          >
            <Icon name="bell" />
            {unread > 0 && <span class="n new">{unread}</span>}
          </button>
          <button type="button" class="btn" title="Start a session, or find one" onClick={() => onNew()}>
            <Icon name="plus" />
            New
          </button>
        </span>
      </header>
      {onField && <button type="button" class="btn quiet field-entry" onClick={onField}>Open Field</button>}
      {band}
      {showChips && (
        <div class="inbox-attn">
          {counts.waiting > 0 && (
            <FilterChip
              count={counts.waiting}
              label="waiting for you"
              tone="attention"
              on={narrow === "waiting"}
              onPress={() => onNarrow(narrow === "waiting" ? "" : "waiting")}
            />
          )}
          {counts.fresh > 0 && (
            <FilterChip
              count={counts.fresh}
              label="new"
              tone="new"
              on={narrow === "new"}
              onPress={() => onNarrow(narrow === "new" ? "" : "new")}
            />
          )}
        </div>
      )}
      {view === "archived" && (
        <div class="inbox-attn">
          <div class="sec">
            <span class="name">Archived</span>
            <span class="n">{archivedCount}</span>
          </div>
        </div>
      )}
      {search !== null && (
        <div class="inbox-search">
          <label class="field focused">
            <Icon name="search" />
            <input
              ref={searchRef}
              value={search}
              placeholder="Search conversations"
              aria-label="Search conversations"
              onInput={(event) => onSearch(event.currentTarget.value)}
              onKeyDown={(event) => {
                if (event.key === "Escape") {
                  event.stopPropagation();
                  onSearch(null);
                }
              }}
            />
            <kbd>esc</kbd>
          </label>
        </div>
      )}
      {notes}
      <div class="inbox-rows" data-list={view}>
        <Body
          view={view}
          state={state}
          projects={projects}
          waitingOf={waitingOf}
          narrow={narrow}
          search={search}
          folded={folded}
          onFold={onFold}
          endedOpen={endedOpen}
          onEnded={onEnded}
          renderConvo={renderConvo}
          onRetry={onRetry}
          onNew={onNew}
          onOpenProject={onOpenProject}
          moving={moving}
          sight={sight}
          now={now}
          scheduled={scheduled}
        />
      </div>
      <footer class="inbox-foot">
        {view === "archived" ? (
          <button type="button" class="btn quiet" onClick={() => onView("inbox")}>
            <Icon name="back" />
            Back to the inbox
          </button>
        ) : (
          <button type="button" class="btn quiet" onClick={() => onView("archived")}>
            <Icon name="archive" />
            Archived
          </button>
        )}
        {onAccounts !== undefined && (
          <button
            type="button"
            class="btn quiet icon-only"
            aria-label="Accounts and routes"
            title="Accounts and routes"
            onClick={() => onAccounts()}
          >
            <Icon name="gear" />
          </button>
        )}
        {onPicker !== undefined && (
          <button type="button" class="btn quiet icon-only" aria-label="Find or start a session" title="Find or start a session" onClick={() => onPicker()}>
            <Icon name="chat" />
          </button>
        )}
        {onCollapse !== undefined && (
          <button
            type="button"
            class="btn quiet icon-only"
            aria-label="Collapse the inbox"
            title="Collapse the inbox"
            onClick={() => onCollapse()}
          >
            <Icon name="sidebar" />
          </button>
        )}
      </footer>
    </nav>
  );
}

// scheduledWords is what a project's card says of its schedules in a view, or undefined when that view has none to say.
function scheduledWords(view: View, count: ScheduleCount | undefined): { words: string; problems: number } | undefined {
  if (count === undefined) return undefined;
  if (view === "inbox") return count.pending > 0 ? { words: `${count.pending} scheduled`, problems: count.problems } : undefined;
  return count.finished > 0 ? { words: `${count.finished} finished ${count.finished === 1 ? "schedule" : "schedules"}`, problems: 0 } : undefined;
}

// BodyProps are what the inbox's body draws: the load state, the projects and their whole-tree waiting numbers, the
// narrowing and search that chose them, and the presses the cards and states make.
interface BodyProps {
  view: View;
  state: InboxProps["state"];
  projects: Project[];
  waitingOf: ReadonlyMap<string, number>;
  narrow: Narrow;
  search: string | null;
  folded: ReadonlySet<string>;
  onFold: (key: string) => void;
  endedOpen: ReadonlySet<string>;
  onEnded: (key: string) => void;
  // renderConvo draws a conversation of the tree, with the project whose card holds it.
  renderConvo: (convo: Convo, project: Project) => VNode;
  onRetry?: () => void;
  onNew: () => void;
  onField?: () => void;
  onOpenProject?: (key: string) => void;
  moving?: ReadonlySet<string>;
  sight: HostSight;
  now?: number;
  scheduled?: ReadonlyMap<string, ScheduleCount>;
}

// Body draws the inbox's rows: loading, the error with Try now, the nothing-running state with New, the nothing-matches
// state with the words searched, or each project as a card. With no projects, no search and no narrowing it is the
// nothing-running state. Narrowed with no projects and no search words, it draws nothing. A card's head takes its host's
// entry from sight, and the page's clock, to say when the host was last heard and whether it is offline.
function Body({
  view,
  state,
  projects,
  waitingOf,
  narrow,
  search,
  folded,
  onFold,
  endedOpen,
  onEnded,
  renderConvo,
  onRetry,
  onNew,
  onField,
  onOpenProject,
  moving,
  sight,
  now,
  scheduled,
}: BodyProps): JSX.Element | null {
  if (state === "loading") {
    return (
      <div class="blank">
        <span>loading…</span>
      </div>
    );
  }
  if (state === "error") {
    return (
      <div class="blank">
        <p class="inote error">
          <Icon name="warn" />
          <span>The server did not answer.</span>
        </p>
        <span>Trying again every few seconds.</span>
        {onRetry !== undefined && (
          <button type="button" class="btn" onClick={() => onRetry()}>
            <Icon name="retry" />
            Try now
          </button>
        )}
      </div>
    );
  }
  if (projects.length === 0) {
    const words = search ?? "";
    if (words !== "") {
      return (
        <div class="blank">
          <span class="t-body">Nothing matches “{words}”.</span>
          <span>Search looks at titles, directories, hosts, and states.</span>
        </div>
      );
    }
    if (narrow === "" && view === "inbox") {
      return (
        <div class="blank">
          <span class="t-body">Nothing is running.</span>
          <span>Start a session in a directory and it shows here, grouped by that directory.</span>
          <button type="button" class="btn primary" onClick={() => onNew()}>
            <Icon name="plus" />
            New
          </button>
        </div>
      );
    }
    return null;
  }
  return (
    <>
      {projects.map((project) => project.convos[0]?.row.serviceRole === "scheduler" ?
        <Fragment key={project.key}>{renderConvo(project.convos[0], project)}</Fragment> : (
        <Dir
          key={project.key}
          project={project}
          folded={folded.has(project.key)}
          waiting={waitingOf.get(project.key) ?? 0}
          endedOpen={endedOpen.has(project.key)}
          onFold={() => onFold(project.key)}
          onEnded={() => onEnded(project.key)}
          onOpen={onOpenProject}
          moving={moving?.has(project.key) ?? false}
          entry={sight.get(project.host)}
          now={now}
          scheduled={scheduledWords(view, scheduled?.get(project.key))}
          ended={project.ended.map((convo) => <Fragment key={convo.key}>{renderConvo(convo, project)}</Fragment>)}
        >
          {project.convos.map((convo) => (
            <Fragment key={convo.key}>{renderConvo(convo, project)}</Fragment>
          ))}
        </Dir>
      ))}
    </>
  );
}
