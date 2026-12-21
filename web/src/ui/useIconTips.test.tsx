import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { useIconTips } from "./useIconTips";

function Tools() {
  useIconTips();
  return <>
    <button className="icon-button" aria-label="关闭"><svg /></button>
    <button aria-label="子区" data-tip="子区 · 进行中"><svg /></button>
    <button title="保留文字说明">文字</button>
    <button data-tip="完整名称">完整名称</button>
  </>;
}

afterEach(() => vi.useRealTimers());

it("纯图标提示复用名称或动态说明，离开、滚动和卸载时清除", () => {
  vi.useFakeTimers();
  const view = render(<Tools />);
  const close = screen.getByRole("button", { name: "关闭" });
  const area = screen.getByRole("button", { name: "子区" });
  fireEvent.pointerOver(close);
  fireEvent.pointerOut(close);
  vi.advanceTimersByTime(300);
  expect(screen.queryByRole("tooltip")).toBeNull();
  fireEvent.pointerOver(close);
  vi.advanceTimersByTime(300);
  expect(screen.getByRole("tooltip")).toHaveTextContent("关闭");
  fireEvent.pointerOver(area);
  vi.advanceTimersByTime(300);
  expect(screen.getByRole("tooltip")).toHaveTextContent("子区 · 进行中");
  fireEvent.scroll(document);
  expect(screen.queryByRole("tooltip")).toBeNull();
  fireEvent.pointerOver(screen.getByText("文字"));
  vi.advanceTimersByTime(300);
  expect(screen.queryByRole("tooltip")).toBeNull();
  const named = screen.getByText("完整名称");
  Object.defineProperty(named, "innerText", { value: "完整名称" });
  fireEvent.pointerOver(named);
  vi.advanceTimersByTime(300);
  expect(screen.queryByRole("tooltip")).toBeNull();
  fireEvent.pointerOut(named);
  Object.defineProperty(named, "scrollWidth", { value: 100 });
  fireEvent.pointerOver(named);
  vi.advanceTimersByTime(300);
  expect(screen.getByRole("tooltip")).toHaveTextContent("完整名称");
  fireEvent.pointerOut(named);
  close.focus();
  vi.advanceTimersByTime(300);
  expect(screen.getByRole("tooltip")).toHaveTextContent("关闭");
  view.unmount();
  expect(screen.queryByRole("tooltip")).toBeNull();
});
