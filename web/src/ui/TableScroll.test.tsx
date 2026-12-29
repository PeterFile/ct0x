import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { MessageContent } from "../features/chat/MessageContent";
import { DataTable } from "./DataTable";

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

it.each([
  ["聊天", <MessageContent path="/messages" content={"|列|\n|---|\n|值|"} />, ".chat-table"],
  ["用量", <DataTable rows={["值"]} rowKey={row => row} columns={[{ key: "field", header: "列", cell: row => row }]} />, ".ui-table-scroll"],
] as const)("%s 宽表的拖动写回原生位置，内容缩窄时收起横轨", (_, element, selector) => {
  const resize = new Set<() => void>();
  vi.stubGlobal("ResizeObserver", class {
    constructor(private update: () => void) {}
    observe() { resize.add(this.update); }
    disconnect() { resize.delete(this.update); }
  });
  const media = Object.assign(new EventTarget(), { matches: true });
  vi.stubGlobal("matchMedia", () => media);
  render(element);
  const viewport = screen.getByRole("table").closest<HTMLElement>(selector)!;
  let width = 800;
  Object.defineProperties(viewport, {
    clientWidth: { value: 400 },
    scrollWidth: { get: () => width },
  });
  const track = viewport.parentElement!.querySelector<HTMLElement>(".table-scroll-track")!;
  expect(track).not.toBeVisible();
  Object.defineProperty(track, "clientWidth", { value: 400 });
  track.setPointerCapture = vi.fn();
  act(() => resize.forEach(run => run()));
  expect(track).toBeVisible();
  expect(viewport).toHaveAttribute("tabindex", "0");
  const thumb = track.firstElementChild as HTMLElement;
  expect(thumb.style.width).toBe("160px");
  fireEvent.pointerDown(thumb, { pointerId: 1, button: 0, clientX: 15 });
  fireEvent.pointerMove(track, { pointerId: 1, clientX: 135 });
  expect(viewport.scrollLeft).toBe(200);
  fireEvent.pointerCancel(track, { pointerId: 1 });
  fireEvent.pointerMove(track, { pointerId: 1, clientX: 255 });
  expect(viewport.scrollLeft).toBe(200);
  viewport.scrollLeft = 400;
  fireEvent.scroll(viewport);
  expect(thumb.style.transform).toBe("translateX(240px)");
  media.matches = false;
  act(() => media.dispatchEvent(new Event("change")));
  expect(track).not.toBeVisible();
  expect(viewport).toHaveAttribute("tabindex", "0");
  media.matches = true;
  act(() => media.dispatchEvent(new Event("change")));
  expect(track).toBeVisible();
  width = 390;
  act(() => resize.forEach(run => run()));
  expect(track).not.toBeVisible();
  expect(viewport).not.toHaveAttribute("tabindex");
});
