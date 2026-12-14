export interface ComposerOwner {
  window: string;
  tab: string;
  pane: string;
  selection: number;
}
export interface Composer {
  owner: ComposerOwner;
  input: HTMLTextAreaElement;
  writable: boolean;
  interrupt(): Promise<void>;
}
export type RegisterComposer = (composer: Composer) => () => void;
