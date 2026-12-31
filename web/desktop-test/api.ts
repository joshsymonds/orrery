import type { Page } from "playwright-core";
import type { Row } from "../src/rows";

export const modes = ["package", "tabs", "labels", "restore", "panes", "focus", "combined", "appearance"] as const;
export type Mode = typeof modes[number];
export interface SyntheticService {
  origin: string;
  discovery(ownerScope: string, checkouts: {dir: string; repositoryId: string}[]): Promise<void>;
  seed(rows: Row[]): Promise<void>;
  authorize(device: string, allowed: boolean): Promise<void>;
  online(enabled: boolean): Promise<void>;
  hold(method: string): Promise<() => Promise<void>>;
  failNext(method: string, reason: string): Promise<void>;
  calls(method: string): Promise<readonly unknown[]>;
  items(session: string, items: { kind: string; time: number; tool?: string; id?: string; input?: string;
    text?: string; prompt_id?: string; error?: boolean; added?: number; removed?: number }[]): Promise<void>;
  stream(session: string, text: string): Promise<void>;
}
export interface InstalledWindow {
  id: string;
  page: Page;
  activate(): Promise<void>;
  close(): Promise<void>;
}
export interface InstalledDriver {
  launch(profile: string): Promise<InstalledWindow>;
  windows(): Promise<InstalledWindow[]>;
  restart(): Promise<InstalledWindow[]>;
  drag(from: InstalledWindow, to: InstalledWindow | null, tab: string): Promise<void>;
}
export interface Compositor {
  background(rgb: string): Promise<void>;
  observe(window: InstalledWindow): Promise<{
    bounds: { x: number; y: number; width: number; height: number };
    focused: boolean;
    png: Uint8Array;
  }>;
}
export interface Capture {
  service: SyntheticService;
  browser(origin: string): Promise<Page>;
  installed: InstalledDriver;
  compositor: Compositor;
  // Record each named result and throw on failure. Redact before writing
  // traces, diagnostics or artifacts, including on exceptional exits.
  assert(name: string, passed: boolean, detail?: string): void;
  trace(name: string, data: unknown): void;
  redact(data: unknown): string;
}
export interface Scenario {
  assertions: readonly [string, ...string[]];
  run(capture: Capture): Promise<void>;
}
export type Scenarios = Partial<Record<Mode, Scenario>>;
