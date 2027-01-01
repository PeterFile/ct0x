import { useSyncExternalStore } from "react";
import { readStored, writeLocal } from "./api/clientState";
import { t } from "./i18n/general";

type Preferences = {
  theme: "system" | "light" | "dark";
  fontSize: "small" | "standard" | "large";
  sendKey: "enter" | "ctrl";
  desktop: boolean;
  completed: boolean;
  decisions: boolean;
  sound: boolean;
};

const key = "aw:v1:preferences";
const defaults: Preferences = {
  theme: "dark", fontSize: "standard", sendKey: "enter",
  desktop: false, completed: true, decisions: true, sound: true,
};
const listeners = new Set<() => void>();
let values = defaults;
let storageError: "read" | "write" | undefined;
let notificationError = false;
let systemLight: MediaQueryList | undefined;

function subscribe(notify: () => void) {
  listeners.add(notify);
  return () => { listeners.delete(notify); };
}

function refresh() {
  for (const notify of listeners) notify();
}

function applyAppearance() {
  document.documentElement.dataset.theme = values.theme === "system" ? systemLight?.matches ? "light" : "dark" : values.theme;
  document.documentElement.dataset.fontSize = values.fontSize;
}

export function restorePreferences() {
  storageError = undefined;
  notificationError = false;
  try {
    const saved: Partial<Preferences> = JSON.parse(readStored(key) ?? "{}");
    values = {
      theme: saved.theme === "system" || saved.theme === "light" ? saved.theme : defaults.theme,
      fontSize: saved.fontSize === "small" || saved.fontSize === "large" ? saved.fontSize : defaults.fontSize,
      sendKey: saved.sendKey === "ctrl" ? saved.sendKey : defaults.sendKey,
      desktop: saved.desktop === true,
      completed: saved.completed !== false,
      decisions: saved.decisions !== false,
      sound: saved.sound !== false,
    };
  } catch {
    values = defaults;
    storageError = "read";
  }
  applyAppearance();
  refresh();
}

export function startPreferences() {
  systemLight = window.matchMedia?.("(prefers-color-scheme: light)");
  restorePreferences();
  systemLight?.addEventListener("change", applyAppearance);
  window.addEventListener("storage", event => {
    if (event.key === key || event.key === null) restorePreferences();
  });
  window.addEventListener("focus", refresh);
  navigator.permissions?.query({ name: "notifications" }).then(status => status.addEventListener("change", refresh)).catch(() => {});
}

export function setPreferences(change: Partial<Preferences>) {
  values = { ...values, ...change };
  if (change.desktop) notificationError = false;
  applyAppearance();
  try {
    writeLocal(key, values);
    storageError = undefined;
  } catch {
    storageError = "write";
  }
  refresh();
}

export function notificationPermission() {
  return typeof Notification === "function" && typeof Notification.requestPermission === "function"
    ? Notification.permission : "unsupported";
}

function desktopEnabled() {
  return values.desktop && notificationPermission() === "granted";
}

export function useDesktopEnabled() {
  return useSyncExternalStore(subscribe, desktopEnabled);
}

export function useSendKey() {
  return useSyncExternalStore(subscribe, () => values.sendKey);
}

export function usePreferences() {
  const current = useSyncExternalStore(subscribe, () => values);
  const permission = useSyncExternalStore(subscribe, notificationPermission);
  return { ...current, permission, storageError, notificationError };
}

export function notifyDesktop(kind: "completed" | "decisions", id: string) {
  if (!desktopEnabled() || !values[kind]) return;
  function failed() {
    notificationError = true;
    setPreferences({ desktop: false });
  }
  try {
    const notice = new Notification("ct0x", {
      body: kind === "completed" ? t("有任务已完成，请在工作区查看结果。") : t("有新事项需要你确认，请查看收件箱。"),
      tag: kind + "-" + id, silent: !values.sound,
    });
    notice.onerror = failed;
    notice.onclick = () => {
      window.focus();
      notice.close();
    };
  } catch {
    failed();
  }
}
