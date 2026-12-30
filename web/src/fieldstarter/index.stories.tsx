import { useLayoutEffect, useState } from "preact/hooks";
import type { Stories } from "../catalog/story";
import { createFixtureTransport } from "../fixtures/transport";
import { FieldStarter as View, useFieldStarts } from "./index";

function Question({placed = false, sheet = false}) {
  const [clients] = useState(() => createFixtureTransport().clients);
  const [key] = useState(() => placed ? "placed" : "off");
  const starts = useFieldStarts(clients,"catalog",() => {});
  useLayoutEffect(() => {
    starts.open(key,{host:"dock",dir:"/work/client",name:"Client",project:"client"},placed ? {x:30,y:30} : undefined);
  },[starts,key]);
  return <div class="field-workspace" style={{position:"relative",height:"80vh"}}>
    <View starts={starts} draftKey={key} clients={clients} hosts={["dock"]} sheet={sheet}
      useCatalog={(_, host) => ({host,loading:false,failed:false,groups:[]})}
      resolve={async (_, dir) => ({name:"Client",project:"client",dir,repositoryId:"client"})}
      onPick={() => starts.place(key,{x:30,y:30})} onClose={() => {}} />
  </div>;
}

export const FieldStarter: Stories = {
  question: () => <Question />,
  placed: () => <Question placed sheet />,
};
