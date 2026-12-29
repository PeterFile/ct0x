import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { Message } from "../../api/types";
import { streamKey } from "../../api/client";
import { useTimeline } from "./history";

const scope = { project_id: "p1", channel_id: "c1", sender_id: "m1", source_kind: "member" as const, created_at: "2026-12-20T00:00:00Z" };
const items: Message[] = Array.from({ length: 40 }, (_, i) => ({
  ...scope, id: `m${i + 1}`, sequence: i + 1, content: `记录 ${i + 1}`,
}));

function Harness({ jump }: { jump?: { id: string; ticket: number } }) {
  const timeline = useTimeline(
    "/api/v1/projects/p1/channels/c1",
    true,
    {
      ready: true, items, loadAround: vi.fn(async () => {}), failure: "", retrying: false,
      retry: () => {}, paging: undefined, gapFailures: new Map(), gaps: new Map(), add: () => {}, loadPage: vi.fn(async () => {}),
    } as unknown as Parameters<typeof useTimeline>[2],
    jump,
    "t1",
  );
  return <div ref={timeline.list} onScroll={timeline.rememberScroll} role="region" aria-label="消息时间线">
    <div ref={timeline.stream}>
      {items.map(item => <article key={item.id} data-message={item.id}>{item.content}</article>)}
    </div>
  </div>;
}

afterEach(() => {
  localStorage.clear();
  vi.unstubAllGlobals();
});

it.each([0, 44])("顶部悬浮 %ipx 时定位到可读区域，输入区高度变化后保留新阅读位置", inset => {
  const callbacks: Array<() => void> = [];
  vi.stubGlobal("ResizeObserver", class {
    constructor(private callback: () => void) {}
    observe() { callbacks.push(this.callback); }
    disconnect() {}
  });
  let height = 400;
  let scrollTop = 0;
  const rowHeight = 40;
  const scrollHeight = inset + items.length * rowHeight;

  const { rerender } = render(<Harness jump={{ id: "m25", ticket: 1 }} />);
  const list = screen.getByRole("region", { name: "消息时间线" });
  list.style.paddingTop = inset + "px";
  Object.defineProperties(list, {
    clientWidth: { get: () => 800, configurable: true },
    clientHeight: { get: () => height, configurable: true },
    scrollHeight: { get: () => scrollHeight, configurable: true },
    scrollTop: {
      get: () => scrollTop,
      set: value => { scrollTop = Math.max(0, Math.min(value, scrollHeight - height)); },
      configurable: true,
    },
  });
  list.getBoundingClientRect = () => new DOMRect(0, 0, 800, height);
  list.querySelectorAll<HTMLElement>("[data-message]").forEach((node, index) => {
    node.getBoundingClientRect = () => new DOMRect(0, inset + index * rowHeight - scrollTop, 800, rowHeight);
  });

  rerender(<Harness jump={{ id: "m25", ticket: 2 }} />);
  expect(scrollTop).toBe(24 * rowHeight);
  fireEvent.scroll(list);

  const key = `aw:v1:position:${streamKey("/api/v1/projects/p1/channels/c1", "t1")}`;
  scrollTop = 10 * rowHeight + 10;
  height = 376;
  act(() => { callbacks.forEach(fn => fn()); });
  expect(scrollTop).toBe(10 * rowHeight + 10);
  expect(JSON.parse(localStorage.getItem(key)!)).toEqual({ message: "m11", offset: -10 });

  scrollTop = 5 * rowHeight;
  height = 352;
  fireEvent.scroll(list);
  expect(scrollTop).toBe(5 * rowHeight);
  expect(JSON.parse(localStorage.getItem(key)!)).toEqual({ message: "m6", offset: 0 });

  height = 420;
  act(() => { callbacks.forEach(fn => fn()); });
  expect(scrollTop).toBe(5 * rowHeight);
  expect(JSON.parse(localStorage.getItem(key)!)).toEqual({ message: "m6", offset: 0 });
});
