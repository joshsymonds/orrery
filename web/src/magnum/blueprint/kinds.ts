import { beats } from "./beats";
import { blocked } from "./blocked";
import { boxes } from "./boxes";
import { calls } from "./calls";
import { lines } from "./lines";
import { measure } from "./measure";
import type { Drawing } from "./model";
import { scenario } from "./scenario";
import { talk } from "./talk";
import { world } from "./world";

// SheetKind is the kind of drawing a sheet is, as the wireframe names them: fifteen kinds, each drawn by one function.
export type SheetKind =
  | "web"
  | "phone"
  | "tui"
  | "cli"
  | "api"
  | "config"
  | "schema"
  | "code"
  | "talk"
  | "seq"
  | "fault"
  | "world"
  | "measure"
  | "scenario"
  | "none";

// drawings gives the drawing function of each kind. A web page and a phone screen are boxes; the six text kinds are lines;
// a sheet of kind none is the goal with nothing yet to show it is done, drawn as BlockedGoal draws it.
export const drawings: Readonly<Record<SheetKind, Drawing>> = {
  web: boxes,
  phone: boxes,
  tui: lines,
  cli: lines,
  api: lines,
  config: lines,
  schema: lines,
  code: lines,
  talk,
  seq: calls,
  fault: beats,
  world,
  measure,
  scenario,
  none: blocked,
};
