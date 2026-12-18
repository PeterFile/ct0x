import type { ReactNode } from "react";
import type { IconName } from "../Icon";

export type ShellNavigation = { id: IconName; label: string; reminder?: string };

export interface AppShellProps {
  projects: ReactNode;
  projectTools?: ReactNode;
  header?: ReactNode;
  chat: ReactNode;
  subarea?: ReactNode;
  context: ReactNode;
  page: ReactNode;
  pane: "list" | "chat";
  contextId?: string;
  contextLabel?: string;
  pageId?: string;
  title: string;
  status: "connecting" | "live" | "offline";
  layout: "single" | "split" | "full";
  navigation: readonly ShellNavigation[];
  inbox?: ReactNode;
  notice?: ReactNode;
  onNavigate: (id: string) => void;
  onList: () => void;
  onChat: () => void;
  onCloseSubarea?: () => void;
}
