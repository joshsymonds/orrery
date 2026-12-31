import type { DesktopLayout } from "./grid";

// Opaque IDs supplied by the workspace. Coordinates are world pixels on a 30px pitch.
export interface Square { x: number; y: number }
export interface FieldProject { id: string; name: string }
export interface FieldTarget { projectId: string; sessionId: string }

export interface FieldChat {
  // Stable entry key (e.g. Design ID). A Director session can appear for several Designs.
  id: string;
  sessionId?: string;
  title: string;
  preview: string;
  director?: boolean;
  draft?: boolean;
  activity?: string;
  unread?: boolean;
  unavailable?: string;
  archived?: boolean;
}

// Keep geometry across navigation without retaining chat payloads.
export type FieldLayouts = Map<string, DesktopLayout>;

export interface FieldProps {
  desktop?: { cameraKey: string; active: boolean; layouts?: FieldLayouts };
  inert?: boolean;
  scope: string;
  project: FieldProject;
  projects: readonly FieldProject[];
  chats: readonly FieldChat[];
  drafts?: readonly { id: string; title: string; square?: Square }[];
  onProject: (id: string) => void;
  onOpen: (chat: FieldChat) => void;
  onDraft?: (id: string) => void;
  onNew: (square: Square) => void;
  // During Pick a square / Place on Field keep the original project mounted.
  // The caller owns the draft or confirmed thread and returns to it on cancel.
  pick?: { onChoose: (square: Square) => void; onCancel: () => void };
  // On Show on Field mount with the correct project and this chat entry ID.
  highlight?: string;
}
