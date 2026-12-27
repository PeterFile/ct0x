import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { useState } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { Toast, type ToastItem } from "./Toast";

afterEach(() => {
  vi.useRealTimers();
});

it("同一条通知在请求完成时原地更新，计时从完成后开始", () => {
  vi.useFakeTimers();
  const dismiss = vi.fn();
  const item = { id: "write", title: "提交中", duration: 2000 };
  const { rerender } = render(<Toast items={[{ ...item, variant: "loading" }]} onDismiss={dismiss} />);
  const card = screen.getByRole("status");
  act(() => vi.advanceTimersByTime(5000));
  expect(dismiss).not.toHaveBeenCalled();
  rerender(<Toast items={[{ ...item, title: "已保存", variant: "success" }]} onDismiss={dismiss} />);
  expect(screen.getByRole("status")).toBe(card);
  expect(card).toHaveTextContent("已保存");
  act(() => vi.advanceTimersByTime(1999));
  expect(dismiss).not.toHaveBeenCalled();
  act(() => vi.advanceTimersByTime(1));
  expect(dismiss).toHaveBeenCalledExactlyOnceWith("write");
});

it("悬停或聚焦时展开并暂停，离开后按剩余时限关闭", () => {
  vi.useFakeTimers();
  const dismiss = vi.fn();
  const items: ToastItem[] = [
    { id: "new", variant: "info", title: "收到请求", duration: 1000 },
    { id: "old", variant: "warning", title: "需要核对" },
  ];
  render(<Toast items={items} onDismiss={dismiss} />);
  const top = screen.getByRole("status");
  expect(screen.queryByRole("alert")).toBeNull();
  act(() => vi.advanceTimersByTime(400));
  fireEvent.mouseEnter(top);
  expect(screen.getByRole("alert")).toHaveTextContent("需要核对");
  act(() => within(top).getByRole("button").focus());
  fireEvent.mouseLeave(top);
  act(() => vi.advanceTimersByTime(2000));
  expect(dismiss).not.toHaveBeenCalled();
  act(() => within(top).getByRole("button").blur());
  expect(screen.queryByRole("alert")).toBeNull();
  act(() => vi.advanceTimersByTime(599));
  expect(dismiss).not.toHaveBeenCalled();
  act(() => vi.advanceTimersByTime(1));
  expect(dismiss).toHaveBeenCalledExactlyOnceWith("new");
});

it("紧凑通知保留操作，输入法不触发关闭，键盘逐条关闭并恢复焦点", () => {
  const retry = vi.fn();
  function Panel() {
    const [items, setItems] = useState<ToastItem[]>([
      { id: "a", variant: "error", title: "读取失败", description: "服务暂不可用", action: { label: "重试", onClick: retry } },
      { id: "b", title: "草稿已保存" },
    ]);
    return <>
      <button type="button">详情</button>
      <Toast compact items={items} onDismiss={id => setItems(current => current.filter(row => row.id !== id))} />
    </>;
  }
  render(<Panel />);
  const before = screen.getByRole("button", { name: "详情" });
  const action = screen.getByRole("button", { name: "重试" });
  expect(screen.queryByText("服务暂不可用")).toBeNull();
  fireEvent.click(action);
  expect(retry).toHaveBeenCalledOnce();
  act(() => { before.focus(); action.focus(); });
  fireEvent.keyDown(action, { key: "Escape", isComposing: true });
  expect(screen.getByRole("alert")).toHaveTextContent("读取失败");
  fireEvent.keyDown(action, { key: "Escape" });
  expect(screen.queryByRole("alert")).toBeNull();
  const last = within(screen.getByRole("status")).getByRole("button", { name: "关闭通知" });
  expect(last).toHaveFocus();
  fireEvent.click(last);
  expect(before).toHaveFocus();
  expect(screen.queryByRole("status")).toBeNull();
});
