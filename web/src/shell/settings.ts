import type { IconName } from "../Icon";
import { t } from "../i18n/shell";

export const settingsPages = [
  { id: "general", label: "通用", icon: "general" },
  { id: "models", label: "模型与账号", icon: "providers" },
  { id: "usage", label: "用量分析", icon: "usage" },
  { id: "skills", label: "技能", icon: "skills" },
  { id: "devices", label: "设备与访问", icon: "remote" },
] as const satisfies readonly { id: string; label: Parameters<typeof t>[0]; icon: IconName }[];

export type SettingsPage = typeof settingsPages[number]["id"];

export function settingsNavigation() {
  return settingsPages.map(item => ({ ...item, label: t(item.label) }));
}
