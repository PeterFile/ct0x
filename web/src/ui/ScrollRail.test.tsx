import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { ScrollRail } from "./ScrollRail";

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

function setup(content = 220, viewport = 200) {
  let measure = () => {};
  vi.stubGlobal("ResizeObserver", class {
    constructor(update: () => void) { measure = update; }
    observe() {}
    disconnect() {}
  });
  const media = Object.assign(new EventTarget(), { matches: true });
  vi.stubGlobal("matchMedia", () => media);
  const view = render(<div role="region">
    <ScrollRail mode="menu" />
    <span>全部模型</span>
  </div>);
  const list = screen.getByRole("region");
  Object.defineProperties(list, {
    clientHeight: { value: viewport },
    scrollHeight: { get: () => content },
  });
  act(() => measure());
  return { list, media, ...view, resize(height: number) { content = height; act(() => measure()); } };
}

it("只多一项的菜单滑块不超过轨道四成，长列表保留最短滑块且拖动可达末尾", () => {
  const { list, resize } = setup();
  const track = list.querySelector<HTMLElement>(".scroll-track")!;
  const thumb = list.querySelector<HTMLElement>(".scroll-thumb")!;
  expect(parseFloat(thumb.style.height)).toBeCloseTo((200 - 12) * .4);
  resize(8000);
  expect(thumb.style.height).toBe("32px");
  track.setPointerCapture = vi.fn();
  fireEvent.pointerDown(thumb, { pointerId: 1, button: 0, clientY: 10 });
  fireEvent.pointerMove(track, { pointerId: 1, clientY: 180 });
  expect(list.scrollTop).toBe(7800);
  fireEvent.pointerMove(track, { pointerId: 1, clientY: -10 });
  expect(list.scrollTop).toBe(0);
  fireEvent.lostPointerCapture(track, { pointerId: 1 });
  fireEvent.pointerMove(track, { pointerId: 1, clientY: 130 });
  expect(list.scrollTop).toBe(0);
  resize(120);
  expect(track).not.toBeVisible();
});

it.each([36, 79, 80, 81, 320])("长列表在 %ipx 轨道上仍能拖到两端", size => {
  const viewport = size + 12;
  const { list } = setup(1_000_000, viewport);
  const track = list.querySelector<HTMLElement>(".scroll-track")!;
  const thumb = list.querySelector<HTMLElement>(".scroll-thumb")!;
  const length = parseFloat(thumb.style.height);
  expect(length).toBeCloseTo(size < 80 ? size * .4 : 32);
  track.setPointerCapture = vi.fn();
  fireEvent.pointerDown(thumb, { pointerId: 1, button: 0, clientY: 0 });
  fireEvent.pointerMove(track, { pointerId: 1, clientY: size - length });
  expect(list.scrollTop).toBeCloseTo(1_000_000 - viewport);
  fireEvent.pointerMove(track, { pointerId: 1, clientY: 0 });
  expect(list.scrollTop).toBe(0);
});

it("滚动菜单时显示滑块，停滚 800ms 后隐藏", () => {
  vi.useFakeTimers();
  const { list } = setup();
  fireEvent.scroll(list);
  act(() => { vi.advanceTimersByTime(799); });
  expect(list).toHaveAttribute("data-scrolling", "true");
  act(() => { vi.advanceTimersByTime(1); });
  expect(list).not.toHaveAttribute("data-scrolling");
});

it("强制色切换回原生滚动并停止拖动，恢复后保留滚动位置", () => {
  const { list, media } = setup(900);
  const track = list.querySelector<HTMLElement>(".scroll-track")!;
  const thumb = list.querySelector<HTMLElement>(".scroll-thumb")!;
  track.setPointerCapture = vi.fn();
  list.scrollTop = 90;
  fireEvent.pointerDown(thumb, { pointerId: 2, button: 0, clientY: 20 });
  media.matches = false;
  act(() => { media.dispatchEvent(new Event("change")); });
  expect(track).not.toBeVisible();
  expect(list).not.toHaveAttribute("data-rail");
  media.matches = true;
  act(() => { media.dispatchEvent(new Event("change")); });
  expect(track).toBeVisible();
  fireEvent.pointerMove(track, { pointerId: 2, clientY: 150 });
  expect(list.scrollTop).toBe(90);
});
