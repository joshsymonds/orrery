import type { Stories } from "../catalog/story";
import { fixture } from "./fixture";
import { renderWorkspace } from "./workspace";

export const DesktopWorkspace: Stories = {
  today: () => {
    const {app,bridge} = fixture();
    return renderWorkspace(app,{bridge});
  },
};
