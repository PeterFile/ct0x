import type { KeyboardEvent } from "react";

export function handleMenuKey(event: KeyboardEvent<HTMLElement>, close: (key: "Escape" | "Tab") => void) {
  if (event.defaultPrevented || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
  const key = event.key;
  if (key === "Escape" || key === "Tab") {
    if (key === "Escape") event.preventDefault();
    event.stopPropagation();
    close(key);
    return;
  }
  if (key !== "ArrowDown" && key !== "ArrowUp" && key !== "Home" && key !== "End") return;
  event.preventDefault();
  event.stopPropagation();
  const items = [...event.currentTarget.querySelectorAll<HTMLButtonElement>('button[role="menuitem"]:enabled')];
  if (!items.length) return;
  const current = items.findIndex(item => item === document.activeElement);
  const next = key === "Home" ? 0 : key === "End" ? items.length - 1 :
    key === "ArrowDown" ? (current + 1) % items.length : current <= 0 ? items.length - 1 : current - 1;
  items[next].focus();
}
