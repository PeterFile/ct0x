import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { MotionConfig } from "motion/react";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { useState } from "react";
import { createPortal } from "react-dom";
import { afterEach, expect, it, vi } from "vitest";
import { Toast, type ToastItem } from "./Toast";

afterEach(() => {
  vi.useRealTimers();
});

it("页面和弹窗通知固定在右上角，倒计时不显示横线", () => {
  const styles = readFileSync(resolve(import.meta.dirname, "toast.css"), "utf8");
  render(<>
    <style>{styles}</style>
    <div style={{ overflow: "hidden", transform: "scale(1)" }}>
      <Toast items={[{ id: "send", title: "消息未获接受", variant: "error", duration: 6000 }]} onDismiss={vi.fn()} />
    </div>
    <dialog open><Toast compact items={[{ id: "save", title: "已保存", duration: 1000 }]} onDismiss={vi.fn()} /></dialog>
  </>);
  for (const card of [screen.getByRole("alert"), within(screen.getByRole("dialog")).getByRole("status")]) {
    const style = getComputedStyle(card.parentElement!);
    expect(style.position).toBe("fixed");
    expect(style.top).not.toMatch(/^(auto)?$/);
    expect(style.right).not.toMatch(/^(auto)?$/);
    expect(card.querySelector(".toast-track")).toBeNull();
  }
});

it("保存后弹窗切换时不在已移除的挂载点弹出通知，新弹窗只打开一次", () => {
  const show = vi.fn(function (this: HTMLElement) {
    if (!this.isConnected) throw new DOMException("Detached popover", "InvalidStateError");
  });
  const previous = Object.getOwnPropertyDescriptor(HTMLDivElement.prototype, "showPopover");
  Object.defineProperty(HTMLDivElement.prototype, "showPopover", { configurable: true, value: show });
  try {
    const receipt = <Toast items={[{ id: "save", title: "技能已保存。" }]} onDismiss={vi.fn()} />;
    const { rerender } = render(<div data-testid="old-slot" />);
    const old = screen.getByTestId("old-slot");
    rerender(<><dialog open />{createPortal(receipt, old)}</>);
    expect(old.isConnected).toBe(false);
    expect(show).not.toHaveBeenCalled();
    const dialog = screen.getByRole("dialog");
    rerender(<><dialog open />{createPortal(receipt, dialog)}</>);
    expect(dialog).toHaveTextContent("技能已保存。");
    expect(show).toHaveBeenCalledOnce();
  } finally {
    if (previous) Object.defineProperty(HTMLDivElement.prototype, "showPopover", previous);
    else Reflect.deleteProperty(HTMLDivElement.prototype, "showPopover");
  }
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

it("紧凑通知展开时首条在前，连续关闭时保持退场宽度和末条位置", () => {
  const items = [{ id: "a", title: "十月份的工作报表已生成" }, { id: "b", title: "已发送" }];
  const styles = readFileSync(resolve(import.meta.dirname, "toast.css"), "utf8");
  const stack = (rows: ToastItem[]) => <>
    <style>{styles}</style>
    <Toast compact items={rows} onDismiss={vi.fn()} />
  </>;
  const { rerender } = render(stack(items));
  const first = screen.getByRole("status");
  fireEvent.mouseEnter(first);
  const second = screen.getAllByRole("status")[1];
  const layer = (card: HTMLElement) => Number(getComputedStyle(card).zIndex);
  expect(layer(first)).toBeGreaterThan(layer(second));
  Object.assign(first.style, { width: "240px", height: "48px" });
  Object.assign(second.style, { width: "120px", height: "48px" });
  rerender(stack(items.slice(1)));
  expect(first).toHaveAttribute("inert");
  expect(layer(first)).toBeLessThan(layer(second));
  expect(getComputedStyle(first).position).toBe("absolute");
  expect(getComputedStyle(first).maxWidth).toBe("none");
  rerender(stack([]));
  expect(second).toHaveAttribute("inert");
  expect(getComputedStyle(second).position).toBe("relative");
  expect(getComputedStyle(first).maxWidth).toBe("none");
  expect(getComputedStyle(first).insetInline).toBe("auto");
});

it.each(["never", "always"] as const)("加载完成后原地切换图标，减少动画偏好为 %s", async reducedMotion => {
  const notice = (variant: "loading" | "success") => <MotionConfig reducedMotion={reducedMotion}>
    <Toast items={[{ id: "write", variant, title: variant === "loading" ? "提交中" : "已保存" }]} onDismiss={vi.fn()} />
  </MotionConfig>;
  const { rerender } = render(notice("loading"));
  const card = screen.getByRole("status");
  const spinner = card.querySelector(".toast-spinner");
  expect(spinner).toBeInTheDocument();
  rerender(notice("success"));
  expect(card).toHaveTextContent("已保存");
  if (reducedMotion === "always") expect(spinner).not.toBeInTheDocument();
  else expect(spinner).toBeInTheDocument();
  await waitFor(() => expect(card.querySelector(".toast-icon")).toBeInTheDocument());
  expect(spinner).not.toBeInTheDocument();
});
