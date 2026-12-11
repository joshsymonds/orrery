import type { JSX } from "preact";

import type { BlueprintLoad } from "../model";
import type { OfferClient } from "./blocked";
import type { SheetHeadClient } from "./head";
import { DesignSheets, type SheetLook } from "./sheets";

// BlueprintLive is what the blueprint directory draws from the shell's live model: the open design, or null when none is open;
// the design's blueprint load as the model keeps it; the client its pictures and the owner's calls on a goal are made through; and
// what the viewer last looked at of each sheet, which marks the sheets new.
export interface BlueprintLive {
  design: string | null;
  load: BlueprintLoad | undefined;
  blueprints: SheetHeadClient & OfferClient;
  looked?: Readonly<Record<string, SheetLook>>;
}

// slateRoom is the room the slate gives a sheet: under 80% of a page's width, so the head's Full size shows.
const slateRoom = 640;

// blueprint draws the open design's sheets from the live model. While no design is open, while its record is being read, when
// the read fails, and when the record has no sheets, it draws the state the blueprints are in instead. The shell places what it
// draws in the slate's sheets slot, so the blueprint mount draws nothing of its own. A lowercase helper, not a component: no story
// of it is catalogued, and web/src/catalog/coverage.ts reads only uppercase exports as components.
export function blueprint(live: BlueprintLive): JSX.Element {
  if (live.design === null) {
    return <p data-blueprint-state="no-design">No design is open, so there are no blueprints to show.</p>;
  }
  const load = live.load;
  if (load === undefined || load.status === "loading") {
    return <p data-blueprint-state="loading">The blueprints are being read.</p>;
  }
  if (load.status === "failed") {
    return <p data-blueprint-state="failed">The blueprints could not be read: {load.reason}</p>;
  }
  if (load.record === undefined || load.record.sheets.length === 0) {
    return <p data-blueprint-state="none">This design has no blueprints yet.</p>;
  }
  return (
    <DesignSheets
      record={load.record}
      looked={live.looked ?? {}}
      roomWidth={slateRoom}
      blueprints={live.blueprints}
    />
  );
}
