import type { ReactNode, RefObject } from "react";
import type { IconName } from "../Icon";

export type ShellNavigation = { id: IconName; label: string; reminder?: string };

export interface AppShellProps {
  projects: ReactNode;
  botHome?: ReactNode;
  projectsVisible: boolean;
  onDismissDrawer?: () => void;
  header?: ReactNode;
  chat: ReactNode;
  chatLabel?: string;
  subarea?: ReactNode;
  context: ReactNode;
  page: ReactNode;
  pane: "list" | "chat";
  contextId?: string;
  contextLabel?: string;
  pageId?: string;
  settingsExit?: RefObject<((leave: () => void) => void) | null>;
  status: "connecting" | "live" | "offline";
  layout: "single" | "split" | "full";
  navigation: readonly ShellNavigation[];
  alerts?: ReactNode;
  notice?: ReactNode;
  onNavigate: (id: string) => void;
  onChat: () => void;
  onUseChat?: () => void;
  onCloseSubarea?: () => void;
}
