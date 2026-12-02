import type { ReactNode } from "react";

export type ShellNavigation = { id: string; label: string; reminder?: string };

export interface AppShellProps {
  projects: ReactNode;
  chat: ReactNode;
  context: ReactNode;
  page: ReactNode;
  pane: "list" | "chat";
  contextId?: string;
  pageId?: string;
  navigation: readonly ShellNavigation[];
  journal?: ReactNode;
  onNavigate: (id: string) => void;
  onList: () => void;
  onChat: () => void;
}
