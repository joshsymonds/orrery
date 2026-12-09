// PageStory draws App as one page of a catalog. It draws App from the start, as main.tsx does before its first load has
// answered, so the inbox says loading until then. It reads the rows, the epics and the host over a fixture transport as
// main.tsx's start does, reads the alert inbox over the same transport as main.tsx does, then gives App the alerts at the
// address it is given, which stays that address for the story's whole life. When a call the fixture serves changes the
// rows, it reads the rows again, as main.tsx does on an event. A list that failed is drawn as main.tsx draws it. A call
// the fixture refuses draws a failure element that names it.

import type { VNode } from "preact";
import { useEffect, useRef, useState } from "preact/hooks";

import { type AlertBook, emptyBook, endHere, listAlerts, markSeen, takeItem } from "../alertbook";
import { App } from "../app";
import type { createClients } from "../client";
import { type EpicsView, epicsView } from "../epics";
import { liveEpoch } from "../fixtures/clock";
import { createFixtureTransport, type FixtureTransport } from "../fixtures/transport";
import type { Contract } from "../gen/orrery/v1/contracts_pb";
import type { HostStatusResponse } from "../gen/orrery/v1/orrery_pb";
import { type InboxReader, watchInbox } from "../inboxtake";
import { loadRows } from "../load";
import { changedOnly, loadEpics } from "../loadepics";
import type { Row } from "../rows";
import { type Address, formatAddress } from "../router";

interface PageStoryProps {
  // address is the address App is given. App never reports a change back into it.
  address: Address;
  // after runs once the first load has drawn, with the element App is drawn in, to reach a state no address names. A
  // rejection is reported with console.error.
  after?: (root: HTMLElement) => Promise<void>;
  // fixture is the fixture transport the story reads from. A fresh one is made when none is given.
  fixture?: FixtureTransport;
}

// Loaded is what the first load answers with, held as main.tsx's start holds it. rowsFailed and epicsFailed are whether
// the rows' load and the epics' load failed.
interface Loaded {
  rows: Row[];
  rowsFailed: boolean;
  epicsFailed: boolean;
  epics: EpicsView;
  contracts: Contract[];
  host: HostStatusResponse | null;
}

// now is the instant the fixtures are set at, in unix seconds, as App takes it.
const now = Date.parse(liveEpoch) / 1000;

// retryMs is how long a failed read of the alert list waits before it is read again, as main.tsx waits. The fixture's
// list never fails, so the wait never runs.
const retryMs = 1000;

const noop = () => {};

// load reads the rows, the epics and the host over clients, as main.tsx's start reads them.
async function load(clients: ReturnType<typeof createClients>): Promise<Loaded> {
  const [rows, epics, host] = await Promise.all([
    loadRows(clients),
    loadEpics(clients, new Map(), changedOnly),
    clients.host.status({}).catch(() => null),
  ]);
  return {
    rows: rows.rows,
    rowsFailed: rows.error !== "",
    epicsFailed: epics.error !== "",
    epics: epicsView(epics.epics, epics.details),
    contracts: epics.contracts,
    host,
  };
}

// messageOf is the message of an error, or the error's text when it is not an Error.
function messageOf(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

export function PageStory({ address, after, fixture }: PageStoryProps): VNode {
  const [transport] = useState(() => fixture ?? createFixtureTransport());
  const [loaded, setLoaded] = useState<Loaded | null>(null);
  // The alert book the stack, the notice centre and both bells draw, read over the fixture as main.tsx reads it, and
  // whether the latest read of the alert list failed.
  const [book, setBook] = useState<AlertBook>(emptyBook);
  const [alertsFailed, setAlertsFailed] = useState(false);
  // The reader the alert inbox is read through, while the story is mounted.
  const inbox = useRef<InboxReader | null>(null);
  // The count of refused calls heard. A change of it draws the page again, which reads the unserved list.
  const [, setHeard] = useState(0);
  const root = useRef<HTMLDivElement>(null);
  const drawn = loaded !== null;

  // The subscription is made before the load, so a call the load makes is heard as it is made.
  useEffect(() => transport.onUnserved(() => setHeard((count) => count + 1)), [transport]);

  // A call the fixture serves that changes the rows is heard as main.tsx hears an event, and the rows are read again. A
  // reload that fails draws the rows' list as failed, as the first load does.
  useEffect(() => {
    let live = true;
    const unregister = transport.onRowsChanged(() => {
      loadRows(transport.clients).then(
        (next) => {
          if (live) {
            setLoaded((prior) => (prior === null ? prior : { ...prior, rows: next.rows, rowsFailed: next.error !== "" }));
          }
        },
        (error: unknown) => {
          console.error(`story ${formatAddress(address)}: the rows' load failed: ${messageOf(error)}`);
        },
      );
    });
    return () => {
      live = false;
      unregister();
    };
  }, [transport]);

  useEffect(() => {
    let live = true;
    load(transport.clients).then(
      (next) => {
        if (live) {
          setLoaded(next);
        }
      },
      (error: unknown) => {
        console.error(`story ${formatAddress(address)}: the first load failed: ${messageOf(error)}`);
      },
    );
    return () => {
      live = false;
    };
  }, [transport]);

  // The alert inbox is read as main.tsx's start reads it: its list once, read again after retryMs until one answers, and
  // one reader, which takes each item the inbox sends into the book. The reader is stopped on unmount, and nothing
  // reaches the page after it.
  useEffect(() => {
    let live = true;
    let retry: ReturnType<typeof setTimeout> | undefined;
    const reader = watchInbox(transport.clients.inbox, null, transport.clients.places, (response) => {
      setBook((prior) => takeItem(prior, response.item));
    });
    inbox.current = reader;
    const readList = (): void => {
      transport.clients.inbox.list({}).then(
        (response) => {
          if (live) {
            setBook((prior) => listAlerts(prior, response.alerts));
            setAlertsFailed(false);
          }
        },
        () => {
          if (live) {
            setAlertsFailed(true);
            retry = setTimeout(readList, retryMs);
          }
        },
      );
    };
    readList();
    return () => {
      live = false;
      clearTimeout(retry);
      reader.stop();
      inbox.current = null;
    };
  }, [transport]);

  // onAlertsSeen marks the alerts seen and, when leave is true, takes them off the stack, as main.tsx does, and sends
  // the seen acks through the reader, which the fixture absorbs.
  const onAlertsSeen = (ids: string[], leave: boolean) => {
    setBook((prior) => {
      const seen = markSeen(prior, ids);
      return leave ? endHere(seen, ids) : seen;
    });
    inbox.current?.seen(ids, BigInt(Math.floor(Date.now() / 1000)));
  };

  // after runs once the first load has drawn. A synchronous throw from it is a rejection too, so both are reported.
  useEffect(() => {
    const element = root.current;
    if (!drawn || after === undefined || element === null) {
      return;
    }
    new Promise<void>((resolve) => resolve(after(element))).catch((error: unknown) => {
      console.error(`story ${formatAddress(address)}: ${messageOf(error)}`);
    });
  }, [drawn]);

  const refused = transport.unserved;
  // data-loaded is set once the first load has answered, so a test can wait for the page's data. Its Try now is drawn as
  // round 6 draws it and reads nothing again.
  return (
    <div ref={root} data-page-story="" data-loaded={drawn ? "" : undefined}>
      <App
        rows={loaded?.rows ?? []}
        answered={drawn}
        listFailed={loaded !== null && (loaded.rowsFailed || loaded.epicsFailed)}
        epics={loaded?.epics}
        contracts={loaded?.contracts}
        now={now}
        clients={transport.clients}
        alerts={book}
        alertsFailed={alertsFailed}
        onAlertsSeen={onAlertsSeen}
        host={loaded?.host}
        onViewing={noop}
        onRetry={noop}
        address={address}
        onAddress={noop}
      />
      {refused.length > 0 && <p data-story-failure="">{`not served by the fixture: ${refused.join(", ")}`}</p>}
    </div>
  );
}
