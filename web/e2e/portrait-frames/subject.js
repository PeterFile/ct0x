import { createElement } from "react";
import { createRoot } from "react-dom/client";
import { flushSync } from "react-dom";
import { Avatar } from "../../src/Avatar";
import "../../src/features/members/avatar.css";

export function mount(host, items) {
  for (const { id, shape, tint } of items) {
    localStorage.setItem("aw:v1:avatar:" + id, JSON.stringify({ shape, tint }));
  }
  const root = createRoot(host);
  return mood => flushSync(() => root.render(items.map(({ id, size }) =>
    createElement(Avatar, { key: id, id, size, mood }))));
}
