import { App } from "../app";
import type { AppInputs, DesktopSession } from "./context";

// Until the installed workspace is mounted, provide only the ordinary page.
export function renderWorkspace(app: AppInputs, _session?: DesktopSession) {
  return <App {...app} />;
}
