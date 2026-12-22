import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { useIconTips } from "./useIconTips";

function Tools() {
  useIconTips();
  return <>
    <button className="icon-button" aria-label="关闭"><svg /></button>
    <button aria-label="子区" data-tip="子区 · 进行中"><svg /></button>
    <button title="保留文字说明">文字</button>
    <button title="本机助手 · 未安装" data-tip="本机助手 · 未安装" data-tip-on-focus>本机助手</button>
    <button data-tip="2026/12/20 18:25:15" data-tip-on-click>18:25</button>
    <button data-tip="完整名称">完整名称</button>
    <button data-tip="按名称或角色搜索" data-tip-side="above">搜索成员</button>
    <button data-tip="子项全名"><span>子项全名</span></button>
  </>;
}

afterEach(() => vi.useRealTimers());

it("选择成员后将搜索提示放在控件上方，顶部空间不足时才放到下方", () => {
  vi.useFakeTimers();
  render(<Tools />);
  const button = screen.getByText("搜索成员");
  const rect = vi.spyOn(button, "getBoundingClientRect");
  for (const [top, side] of [[200, "above"], [4, "below"]] as const) {
    rect.mockReturnValue(new DOMRect(20, top, 36, 36));
    fireEvent.pointerOver(button);
    vi.advanceTimersByTime(300);
    expect(screen.getByRole("tooltip")).toHaveAttribute("data-side", side);
    fireEvent.pointerOut(button);
  }
});

it("悬停沿用原生标题，键盘进入补充显示相同的安装状态", () => {
  vi.useFakeTimers();
  render(<Tools />);
  const provider = screen.getByTitle("本机助手 · 未安装");
  fireEvent.pointerOver(provider);
  vi.advanceTimersByTime(300);
  expect(screen.queryByRole("tooltip")).toBeNull();
  fireEvent.pointerOut(provider);
  fireEvent.keyDown(document.body, { key: "Tab" });
  provider.focus();
  fireEvent.keyUp(provider, { key: "Tab" });
  vi.advanceTimersByTime(300);
  expect(screen.getByRole("tooltip")).toHaveTextContent(provider.title);
  provider.blur();
  expect(screen.queryByRole("tooltip")).toBeNull();
});

it("只为明确允许点按的时间显示完整提示，Esc 和滚动关闭", () => {
  render(<Tools />);
  const time = screen.getByRole("button", { name: "18:25" });
  fireEvent.click(screen.getByRole("button", { name: "子区" }));
  expect(screen.queryByRole("tooltip")).toBeNull();
  fireEvent.click(time);
  expect(screen.getByRole("tooltip")).toHaveTextContent("2026/12/20 18:25:15");
  expect(fireEvent.keyDown(time, { key: "Escape" })).toBe(false);
  expect(screen.queryByRole("tooltip")).toBeNull();
  expect(fireEvent.keyDown(time, { key: "Escape" })).toBe(true);
  fireEvent.click(time);
  expect(fireEvent.keyDown(screen.getByText("文字"), { key: "Escape" })).toBe(true);
  fireEvent.click(time);
  expect(fireEvent.keyDown(time, { key: "Escape", isComposing: true })).toBe(true);
  fireEvent.click(time);
  fireEvent.scroll(document);
  expect(screen.queryByRole("tooltip")).toBeNull();
});

it("键盘打开原始时间后忽略未移动锚点的延迟聚焦滚动，真正移动或在其他区域滚动时仍关闭", () => {
  render(<div><Tools /></div>);
  const button = screen.getByRole("button", { name: "18:25" });
  const host = button.parentElement!;
  const rect = vi.spyOn(button, "getBoundingClientRect").mockReturnValue(new DOMRect(12, 120, 100, 30));
  button.focus();
  fireEvent.click(button, { detail: 0 });
  fireEvent.scroll(host);
  fireEvent.scroll(host);
  expect(screen.getByRole("tooltip")).toHaveTextContent("2026/12/20 18:25:15");
  expect(fireEvent.keyDown(button, { key: "Escape" })).toBe(false);
  expect(screen.queryByRole("tooltip")).toBeNull();
  expect(button).toHaveFocus();
  fireEvent.click(button, { detail: 0 });
  rect.mockReturnValue(new DOMRect(12, 100, 100, 30));
  fireEvent.scroll(host);
  expect(screen.queryByRole("tooltip")).toBeNull();
  fireEvent.click(button, { detail: 0 });
  fireEvent.scroll(screen.getByText("文字"));
  expect(screen.queryByRole("tooltip")).toBeNull();
  fireEvent.click(button, { detail: 1 });
  fireEvent.scroll(host);
  expect(screen.queryByRole("tooltip")).toBeNull();
});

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
  const child = screen.getByText("子项全名");
  Object.defineProperty(child.parentElement, "innerText", { value: "子项全名" });
  Object.defineProperty(child, "scrollWidth", { value: 200 });
  fireEvent.pointerOver(child);
  vi.advanceTimersByTime(300);
  expect(screen.getByRole("tooltip")).toHaveTextContent("子项全名");
  fireEvent.pointerOut(child);
  fireEvent.keyDown(document.body, { key: "Tab" });
  close.focus();
  fireEvent.keyUp(close, { key: "Tab" });
  vi.advanceTimersByTime(300);
  expect(screen.getByRole("tooltip")).toHaveTextContent("关闭");
  view.unmount();
  expect(screen.queryByRole("tooltip")).toBeNull();
});
