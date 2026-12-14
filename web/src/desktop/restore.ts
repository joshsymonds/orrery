import type { Row } from "../rows";
import type { AppInputs } from "./context";
import type { Pane } from "./contracts";

export type Resolution =
  | { availability: "pending" | "missing" }
  | { availability: "ready"; row: Row };
export type RestoreConversation = (pane: Pane, app: AppInputs) => Resolution;
