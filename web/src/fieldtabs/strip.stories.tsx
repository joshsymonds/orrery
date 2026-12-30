import { useLayoutEffect, useMemo } from "preact/hooks";
import type { Stories } from "../catalog/story";
import { fixture } from "../desktop/fixture";
import { useFieldTabs } from "./navigation";
import { FieldStrip as Strip } from "./strip";

function Preview() {
  const rows = useMemo(() => fixture().app.rows, []);
  const tabs = useFieldTabs("catalog", rows);
  useLayoutEffect(() => {
    for (const row of rows) tabs.open(row);
    tabs.select(null);
  }, []);
  return <Strip tabs={tabs} project="Vada" onNew={() => tabs.draft(crypto.randomUUID(),"Vada")}/>;
}

export const FieldStrip: Stories = { conversations: () => <Preview/> };
