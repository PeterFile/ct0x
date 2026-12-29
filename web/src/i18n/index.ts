import { useSyncExternalStore } from "react";
import { localeKey, readStored, writeLocal } from "../api/clientState";
import { t } from "./core";
import { activateLocale, getLocale, type Locale } from "./messages";

export { byLocale, getLocale, translator, type Locale } from "./messages";

const listeners = new Set<() => void>();

function subscribe(notify: () => void) {
  listeners.add(notify);
  return () => listeners.delete(notify);
}

export function useLocale() {
  return useSyncExternalStore(subscribe, getLocale, getLocale);
}

function applyLocale(next: Locale) {
  activateLocale(next);
  document.documentElement.lang = next;
  document.title = t("ct0x / 协作工作台");
  const description = document.querySelector<HTMLMetaElement>('meta[name="description"]');
  if (description) description.content = t("ct0x，本地项目协作工作台。");
  for (const notify of listeners) notify();
}

export function restoreLocale() {
  let stored: unknown;
  try {
    stored = JSON.parse(readStored(localeKey) ?? "null");
  } catch {
    stored = null;
  }
  applyLocale(stored === "en-US" ? stored : "zh-CN");
}

export async function setLocale(next: Locale, persist = true) {
  applyLocale(next);
  if (persist) {
    try {
      await writeLocal(localeKey, next);
    } catch {
      return false;
    }
  }
  return true;
}
