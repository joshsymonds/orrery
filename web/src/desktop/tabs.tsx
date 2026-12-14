import type { DesktopSession, AppInputs } from "./context";
import type { WindowState } from "./contracts";

export interface StripProps extends DesktopSession {
  app: AppInputs;
  window: WindowState;
  revision: number;
}
export function renderTabStrip(_props: StripProps) {
  return null;
}
