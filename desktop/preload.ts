import type { DesktopBridge } from "../web/src/desktop/contracts";

declare global {
  interface Window {
    orreryDesktop?: DesktopBridge;
  }
}
