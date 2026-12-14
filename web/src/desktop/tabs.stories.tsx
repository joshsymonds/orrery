import { useLayoutEffect, useMemo, useState } from "preact/hooks";
import type { Stories } from "../catalog/story";
import { fixture } from "./fixture";
import { connectTabs, renderTabStrip } from "./tabs";

function Strip({pin}: {pin:boolean}) {
  const {app,bridge,state} = useMemo(() => {
    const model = fixture();
    const win = model.state.windows[0];
    if (pin) win.pins.push(win.tabs[0].id);
    return model;
  }, [pin]);
  const [snapshot, draw] = useState(state);
  const controls = useMemo(() => connectTabs(bridge,draw,message => { throw new Error(message); },() => {}),[bridge]);
  useLayoutEffect(() => controls.start(),[controls]);
  return renderTabStrip({app,bridge,window:snapshot.windows[0],revision:snapshot.revision,windows:snapshot.windows,controls,views:[]});
}

export const DesktopTabs: Stories = {
  today: () => <Strip pin={false} />,
  pin: () => <Strip pin />,
};
