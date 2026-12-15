// The usage popover: every account's windows at reading size, in the band's columns and order. Each window cell adds its
// countdown to the reset, with the reset's clock in its tip. Under each name go the plan, or when it is limited, when its
// limit lifts; then when it was read. The default account's row reads "in use". An "Accounts and routes" link calls
// onAccounts. Escape, and a press outside the popover, call onClose. The band draws it beside the band, and the collapsed
// rail beside the rail. Under the accounts, when spend is given, a foot totals the seven days' spend: what billed, each seat
// that billed with its amount, and the subscription traffic priced at list. A null spend, which is what a page holds before
// a Spend read lands, draws no foot.
// When use is given, every row but the default offers Use. Use asks in its row which account would become the default, and
// Make default sends one Accounts.SetDefault through setDefault. A call that did not finish says in its row why, or that it
// could not tell. A call that set the default calls onDone, and every call calls onRead, so the page reads the accounts again.
// Under 760px, narrow, the popover is a sheet rather than a box beside the band: its table opens as a Sheet, and Use asks in
// a Sheet of its own, in place of the question in its row. A call that ends short says its words in that Sheet.

import type { JSX } from "preact";
import { useEffect, useRef, useState } from "preact/hooks";

import { couldNotTell, nothingChanged } from "./accountswrite";
import type { Account } from "./gen/orrery/v1/accounts_pb";
import { ageText } from "./inboxrow";
import { Sheet } from "./sheet";
import { QuotaRows, snapshotView } from "./usageband";
import { windowClaims } from "./usagedata";
import { type BandRow, dollarsText, type SpendTotals, type WindowDraw } from "./usagemodel";
import type { UsageTableInput } from "./usagequotaview";
import { type AccountsClient, setDefault } from "./usageuse";

// windowHues are the hue classes of the window cells, in the order of windowClaims: 5h, 7d, and Fable for 7d_oi.
const windowHues = ["d5", "d7", "fb"] as const;

const secondsPerMinute = 60;
const secondsPerHour = 3600;
const secondsPerDay = 86400;

// clockFormat is the 24-hour clock of the viewer's zone, two digits each side of the colon.
const clockFormat = new Intl.DateTimeFormat("en-GB", { hour: "2-digit", minute: "2-digit", hourCycle: "h23" });

// dayFormat is the short weekday of a day, for a reset that falls on another day.
const dayFormat = new Intl.DateTimeFormat("en-GB", { weekday: "short" });

// askBody is what Make default does, in the question Use asks and under the sheet's title.
const askBody = "Directories with no pin send their requests to it.";

// untilText is how long from now until the time at, in the words the popover uses: "3d", "2h 20m", "2h", "45m". A time that
// has passed reads as none left.
export function untilText(at: number, now: number): string {
  const seconds = Math.max(0, at - now);
  const days = Math.floor(seconds / secondsPerDay);
  const hours = Math.floor((seconds % secondsPerDay) / secondsPerHour);
  const minutes = Math.floor((seconds % secondsPerHour) / secondsPerMinute);
  if (days > 0) {
    return `${days}d`;
  }
  if (hours > 0) {
    return minutes > 0 ? `${hours}h ${minutes}m` : `${hours}h`;
  }
  return `${minutes}m`;
}

// resetTip is a window's reset as its tip reads: its clock, with the weekday when the reset is not on today's date.
export function resetTip(at: number, now: number): string {
  const reset = new Date(at * 1000);
  const clock = clockFormat.format(reset);
  return reset.toDateString() === new Date(now * 1000).toDateString()
    ? `resets ${clock}`
    : `resets ${dayFormat.format(reset)} ${clock}`;
}

// whoText is what sits under a row's name: when its limit lifts while it is limited, else its plan.
function whoText(row: BandRow): string {
  if (row.limited) {
    return row.liftsAt === null ? "limited" : `limited until ${clockFormat.format(new Date(row.liftsAt * 1000))}`;
  }
  return row.account.plan;
}

// nameOf is the name of the account with id, or the id itself when no account holds it.
function nameOf(accounts: readonly Account[], id: string): string {
  return accounts.find((account) => account.id === id)?.name ?? id;
}

// askWords is the question Use asks in its row: which account would become the default, and what that does.
function askWords(account: string, accounts: readonly Account[]): string {
  return `Make ${nameOf(accounts, account)} the default? ${askBody}`;
}

// defaultWords is the toast's words for a Use that set the default: the account, which is now the default.
export function defaultWords(account: string, accounts: readonly Account[]): string {
  return `${nameOf(accounts, account)} is the default account.`;
}

// UseCalls is what offers Use on the popover's rows. accounts is the client Make default writes through. onDone is called
// when a call has set the default, with the account it set. onRead is called when a call ends, however it ended, so the page
// reads the accounts again.
export interface UseCalls {
  accounts: AccountsClient;
  onDone: (account: string) => void;
  onRead: () => void;
}

// UseState is what Use shows of an account: nothing; the question asked in its row, and whether the call is under way; or the
// words a call ended with, in its row.
export type UseState =
  | { kind: "none" }
  | { kind: "asking"; account: string; making: boolean }
  | { kind: "words"; account: string; words: string };

// RowUse is what a row draws of Use: the question it asks or the words it shows, whether a call is under way, and its presses.
// While a call is under way, no Use, Cancel or Make default is pressed.
interface RowUse {
  question: string | null;
  busy: boolean;
  words: string | null;
  onAsk: () => void;
  onCancel: () => void;
  onMake: () => void;
}

// WindowCell draws one window of a row: its value over a bar, and its countdown to the reset. A window no current reading
// carries reads as no reading.
function WindowCell({ draw, hue, now }: { draw: WindowDraw | null; hue: (typeof windowHues)[number]; now: number }): JSX.Element {
  if (draw === null || draw.percent === null) {
    return (
      <span class="up-win">
        <span class="up-v">no reading</span>
      </span>
    );
  }
  const level = draw.level === null ? "" : ` level-${draw.level}`;
  const width = Math.min(Math.max(draw.percent, 0), 100);
  return (
    <span class={`up-win ${hue}${level}`} title={draw.reset === null ? undefined : resetTip(draw.reset, now)}>
      <span class="up-v">{`${draw.percent}%`}</span>
      <span class="up-bar">
        <i style={{ width: `${width}%` }} />
      </span>
      <span class="up-r">{draw.reset === null ? "" : `in ${untilText(draw.reset, now)}`}</span>
    </span>
  );
}

// AccountRow draws one account: its name, what sits under it, when it was read, its Use or its "in use", and its three windows.
// A question or the words of a call sit under the row, across its columns.
function AccountRow({ row, now, use, storedOnly }: {
  row: BandRow; now: number; use: RowUse | null; storedOnly: boolean;
}): JSX.Element {
  const who = storedOnly ? row.account.plan : whoText(row);
  return (
    <div class={row.isDefault ? "up-row inuse" : "up-row"} data-account={row.account.id}>
      <div class="up-acct">
        <span class="up-nm">{row.account.name}</span>
        {who !== "" && <span class="up-who">{who}</span>}
        {!storedOnly && row.readAt !== null && (
          <span class={row.stale === null ? "up-read" : "up-read stale"}>{`read ${ageText(row.readAt, now)} ago`}</span>
        )}
        {use !== null && !row.isDefault && (
          <button type="button" class="up-use" disabled={use.busy} onClick={use.onAsk}>
            Use
          </button>
        )}
        {row.isDefault && <span class="up-inuse">{storedOnly ? "Routing default" : "in use"}</span>}
      </div>
      {!storedOnly && row.windows.map((draw, index) => (
        <WindowCell key={windowClaims[index]} draw={draw} hue={windowHues[index]} now={now} />
      ))}
      {use !== null && use.question !== null && (
        <div class="up-ask">
          <span class="up-q">{use.question}</span>
          <button type="button" class="btn quiet" disabled={use.busy} onClick={use.onCancel}>
            <span>Cancel</span>
          </button>
          <button type="button" class="btn primary" disabled={use.busy} onClick={use.onMake}>
            <span>Make default</span>
          </button>
        </div>
      )}
      {use !== null && use.words !== null && (
        <div class="up-note" role="status">
          {use.words}
        </div>
      )}
    </div>
  );
}

// UsagePopover draws every row: the band's account names and windows at reading size, with a header over the columns and
// the link to the accounts and routes page, then the spend foot when spend is given. Escape, and a press outside it, call
// onClose. initialUse is the Use state the popover opens with; the stories draw a question or words with it, and the page
// gives none. narrow draws the popover as a sheet, under 760px: the table in a Sheet, and a Use's question in a Sheet of
// its own.
export function UsagePopover({
  rows = [],
  quota,
  legacyUnavailable,
  now,
  spend,
  use,
  initialUse,
  narrow = false,
  summary,
  onAccounts,
  onClose,
}: UsageTableInput & {
  now: number;
  spend?: SpendTotals | null;
  use?: UseCalls;
  initialUse?: UseState;
  narrow?: boolean;
  summary?: JSX.Element;
  onAccounts: () => void;
  onClose: () => void;
}): JSX.Element {
  const root = useRef<HTMLDivElement>(null);
  const [pending, setPending] = useState<UseState>(initialUse ?? { kind: "none" });
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        onClose();
      }
    };
    const onPress = (event: Event) => {
      const target = event.target;
      const inside = target instanceof Node && root.current !== null && root.current.contains(target);
      if (!inside) {
        onClose();
      }
    };
    document.addEventListener("keydown", onKey);
    document.addEventListener("pointerdown", onPress);
    return () => {
      document.removeEventListener("keydown", onKey);
      document.removeEventListener("pointerdown", onPress);
    };
  }, [onClose]);

  const view = snapshotView(quota);
  const title = view || summary ? "Account usage" : "Claude accounts";
  const accounts = rows.map((row) => row.account);

  // Use belongs to the stored list, never a sample. Drop an open confirmation if its stored target
  // disappears, becomes default, or its verified association changes under the question.
  const association = (id: string) => {
    const links = view?.rows.flatMap((sample) => {
      if (sample.kind !== "account" || sample.storedAccountId !== id) return [];
      return [JSON.stringify([sample.key, ...sample.actions])];
    });
    return JSON.stringify(links?.sort());
  };
  const askedLink = useRef<string | undefined>(undefined);
  const invalid = pending.kind === "asking" && !pending.making && (
    !rows.some((row) => row.account.id === pending.account && !row.isDefault) ||
    askedLink.current !== association(pending.account)
  );
  useEffect(() => {
    if (invalid) setPending({ kind: "none" });
  }, [invalid]);

  // makeDefault makes account the default with one Accounts.SetDefault. It says how the call ended in the row. A call that set
  // the default calls onDone; every call calls onRead.
  async function makeDefault(calls: UseCalls, account: string): Promise<void> {
    setPending({ kind: "asking", account, making: true });
    const outcome = await setDefault(calls.accounts, account);
    calls.onRead();
    if (outcome.kind === "done") {
      setPending({ kind: "none" });
      calls.onDone(account);
      return;
    }
    setPending({
      kind: "words",
      account,
      words: outcome.kind === "refused" ? `Not made the default: ${outcome.reason} ${nothingChanged}` : couldNotTell,
    });
  }

  // rowUse is what the row of an account draws of Use, or null when the popover is given no calls to make the default with.
  const rowUse = (row: BandRow): RowUse | null => {
    if (use === undefined) {
      return null;
    }
    const calls = use;
    const id = row.account.id;
    const asked = !invalid && pending.kind === "asking" && pending.account === id ? pending : null;
    const words = pending.kind === "words" && pending.account === id ? pending.words : null;
    return {
      question: asked === null ? null : askWords(id, accounts),
      busy: pending.kind === "asking" && pending.making,
      words,
      onAsk: () => {
        askedLink.current = association(id);
        setPending({ kind: "asking", account: id, making: false });
      },
      onCancel: () => setPending({ kind: "none" }),
      onMake: () => void makeDefault(calls, id),
    };
  };

  // table is the accounts' table: the link to the accounts and routes page, the rows, and the spend foot. The popover draws it
  // under its title; under 760px the sheet's own title stands over it, so it has no title of its own there.
  const table = (
    <>
      <div class="up-head">
        {!narrow && <h3 class="up-title">{title}</h3>}
        <a
          class="up-link"
          href="#/accounts"
          onClick={(event) => {
            event.preventDefault();
            onAccounts();
          }}
        >
          Accounts and routes
        </a>
      </div>
      {legacyUnavailable && <strong role="status">Unavailable</strong>}
      {view && <QuotaRows view={view} detail now={now} />}
      {view && rows.length > 0 && <strong>Stored accounts</strong>}
      {(!view || rows.length > 0) && (
        <div class={view ? "stored-table" : "up-table"}>
          {!view && (
            <>
              <span class="up-hd nm">account</span>
              <span class="up-hd c5">5h</span>
              <span class="up-hd c7">7d</span>
              <span class="up-hd cf">Fable</span>
            </>
          )}
          {rows.map((row) => (
            <AccountRow key={row.account.id} row={row} storedOnly={!!view} now={now} use={rowUse(row)} />
          ))}
        </div>
      )}
      {spend && <SpendFoot spend={spend} />}
    </>
  );

  // A press in the popover is not a press on the band, which would open it again, so the popover stops it here.
  if (narrow) {
    // Under 760px a Use asks in a Sheet of its own: while a question is asked, or a call has ended short, that Sheet stands in
    // place of the table, and Cancel or Back returns to the table. The stop on the click keeps a press in a sheet from reaching
    // the band.
    const calls = use;
    const asked = calls !== undefined && !invalid && pending.kind !== "none" ? pending : null;
    return (
      <div class="upop-sheets" ref={root} onClick={(event) => event.stopPropagation()}>
        {calls !== undefined && asked !== null ? (
          // Escape and a press on the scrim go back to the table, except while a call is under way, which the sheet waits out.
          <Sheet
            title={`Make ${nameOf(accounts, asked.account)} the default?`}
            onClose={() => {
              if (asked.kind === "words" || !asked.making) {
                setPending({ kind: "none" });
              }
            }}
          >
            <div class="sheet-body">
              {asked.kind === "asking" ? (
                <>
                  <p class="sure">{askBody}</p>
                  <div class="foot">
                    <button
                      type="button"
                      class="btn quiet"
                      disabled={asked.making}
                      onClick={() => setPending({ kind: "none" })}
                    >
                      <span>Cancel</span>
                    </button>
                    <button
                      type="button"
                      class="btn primary"
                      disabled={asked.making}
                      onClick={() => void makeDefault(calls, asked.account)}
                    >
                      <span>Make default</span>
                    </button>
                  </div>
                </>
              ) : (
                <>
                  <p class="sure" role="status">
                    {asked.words}
                  </p>
                  <div class="foot">
                    <button type="button" class="btn quiet" onClick={() => setPending({ kind: "none" })}>
                      <span>Back</span>
                    </button>
                  </div>
                </>
              )}
            </div>
          </Sheet>
        ) : (
          <Sheet title={title} onClose={onClose}>
            <div class="sheet-body">{table}</div>
          </Sheet>
        )}
      </div>
    );
  }
  return (
    <div class={view ? "upop quota-pop" : "upop"} role="dialog" aria-label={title} ref={root} onClick={(event) => event.stopPropagation()}>
      {summary}
      {summary ? <details><summary>All accounts and billing</summary>{table}</details> : table}
    </div>
  );
}

// SpendFoot draws the popover's foot: the billed total over the seven days, a line for each seat that billed with its
// amount, and the subscription traffic at list price.
function SpendFoot({ spend }: { spend: SpendTotals }): JSX.Element {
  return (
    <div class="up-foot">
      <FootLine label="billed, last 7 days" amount={spend.billed} />
      {spend.seats.map((seat) => (
        <FootLine key={seat.seat} label={seat.seat} amount={seat.billed} />
      ))}
      <FootLine label="subscription traffic, at list price" amount={spend.subscriptionList} />
    </div>
  );
}

// FootLine draws one line of the foot: its label, and its amount in nano US dollars drawn in dollars.
function FootLine({ label, amount }: { label: string; amount: bigint }): JSX.Element {
  return (
    <div class="up-frow">
      <span class="up-lbl">{label}</span>
      <span class="up-v">{dollarsText(amount)}</span>
    </div>
  );
}
