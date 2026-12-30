import type { Stories } from "../catalog/story";
import { sampleSlices } from "../fixtures/slices";
import { rowsFrom } from "../rows";
import { Field as View } from "./field";

const rows = rowsFrom(sampleSlices.panes.panes, sampleSlices.sessions.sessions, sampleSlices.headless.sessions);
const project = { id: "coast", name: "Coast" };
const noop = () => {};
const props = {
  project, scope: "story", projects: [project], onProject: noop, onOpen: noop, onNew: noop,
  chats: rows.map(row => ({
    id: row.key, sessionId: row.archiveId, title: row.label, preview: row.summary,
    archived: row.archived, activity: row.state, director: row.archiveKind === "headless",
  })),
};

export const Field: Stories = {
  project: () => <div style={{ height: "80vh" }}><View {...props} /></div>,
  empty: () => <div style={{ height: "80vh" }}><View {...props} chats={[]} /></div>,
  picking: () => <div style={{ height: "80vh" }}><View {...props} pick={{ onCancel: noop, onChoose: noop }} /></div>,
};
