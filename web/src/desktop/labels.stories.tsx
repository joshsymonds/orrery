import type { Stories } from "../catalog/story";
import accents from "./accents.json";
import { DesktopLabels as Controls } from "./labels";

export const DesktopLabels: Stories = {
  following: () => <Controls title="Notes" tab={{ label: null, accent: null }} edit={async () => {}}
    rename={async () => ({ kind: "done", answer: {} })} />,
  override: () => <Controls title="Work" tab={{ label: "Review", accent: accents.Mint }} edit={async () => {}} />,
};
