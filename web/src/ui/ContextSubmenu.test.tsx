import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { ContextMenu } from "./ContextMenu";

afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

function menu(left = false) {
  vi.useFakeTimers();
  vi.spyOn(window, "innerWidth", "get").mockReturnValue(800);
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
    if (this.getAttribute("aria-label") === "操作") return new DOMRect(left ? 550 : 100, 100, 200, 120);
    if (this.getAttribute("role") === "menu") return new DOMRect(left ? 344 : 306, 100, 200, 100);
    return new DOMRect(left ? 556 : 106, 106, 188, 32);
  });
  const onClose = vi.fn();
  const onSelect = vi.fn();
  render(<ContextMenu x={left ? 550 : 100} y={100} label="操作" onClose={onClose} groups={[[
    { id: "copy", label: "复制", onSelect, submenu: { label: "其他复制方式", items: [
      { id: "quote", label: "复制为引用", onSelect },
      { id: "id", label: "复制编号", onSelect },
    ] } },
    { id: "share", label: "分享", onSelect, submenu: { label: "其他分享方式", items: [
      { id: "export", label: "导出", onSelect },
    ] } },
    { id: "close", label: "关闭", onSelect },
  ]]} />);
  return {
    onClose, onSelect,
    copy: screen.getByRole("menuitem", { name: "复制" }),
    more: screen.getByRole("menuitem", { name: "其他复制方式" }),
    share: screen.getByRole("menuitem", { name: "分享" }),
    close: screen.getByRole("menuitem", { name: "关闭" }),
  };
}

const advance = (ms: number) => act(() => { vi.advanceTimersByTime(ms); });
const move = (item: HTMLElement, clientX: number, clientY: number) =>
  fireEvent.pointerMove(item, { clientX, clientY, pointerType: "mouse" });

it.each([false, true])("斜穿相邻行时保留子菜单，进入后取消切换，左展 %s", left => {
  const { copy, share, onClose } = menu(left);
  move(copy, left ? 680 : 170, 123);
  advance(219);
  expect(screen.queryByRole("menu", { name: "其他复制方式" })).toBeNull();
  advance(1);
  const child = screen.getByRole("menu", { name: "其他复制方式" });
  expect(parseFloat(child.style.left)).toBe(left ? 344 : 306);
  move(share, left ? 610 : 240, 150);
  advance(800);
  expect(child).toBeVisible();
  fireEvent.pointerOver(child, { pointerType: "mouse" });
  advance(1200);
  expect(child).toBeVisible();
  fireEvent.pointerOut(child, { pointerType: "mouse" });
  advance(359);
  expect(child).toBeVisible();
  advance(1);
  expect(child).not.toBeInTheDocument();
  expect(onClose).not.toHaveBeenCalled();
});

it("安全区切换最多等待 1200ms，区内继续移动不重置上限", () => {
  const { copy, share } = menu();
  move(copy, 170, 123);
  advance(220);
  move(share, 240, 150);
  advance(1000);
  move(share, 260, 153);
  advance(199);
  expect(screen.getByRole("menu", { name: "其他复制方式" })).toBeVisible();
  advance(1);
  expect(screen.getByRole("menu", { name: "其他分享方式" })).toBeVisible();
});

it("折返离开安全区后按普通延时切换，移到普通操作也会收起子菜单", () => {
  const { copy, share, close } = menu();
  move(copy, 170, 123);
  advance(220);
  move(share, 240, 150);
  advance(250);
  move(share, 225, 150);
  advance(179);
  expect(screen.getByRole("menu", { name: "其他复制方式" })).toBeVisible();
  advance(1);
  expect(screen.getByRole("menu", { name: "其他分享方式" })).toBeVisible();
  move(close, 225, 175);
  advance(180);
  expect(screen.getAllByRole("menu")).toHaveLength(1);
});

it("左右键和 Escape 只关闭当前层级，点击子项只触发一次操作", () => {
  const { copy, more, onSelect, onClose } = menu();
  fireEvent.keyDown(copy, { key: "ArrowRight" });
  expect(more).toHaveAttribute("aria-expanded", "true");
  const first = screen.getByRole("menuitem", { name: "复制为引用" });
  expect(first).toHaveFocus();
  fireEvent.keyDown(first, { key: "ArrowDown" });
  const last = screen.getByRole("menuitem", { name: "复制编号" });
  expect(last).toHaveFocus();
  fireEvent.keyDown(last, { key: "Escape", isComposing: true });
  expect(last).toHaveFocus();
  fireEvent.keyDown(last, { key: "ArrowLeft" });
  expect(copy).toHaveFocus();
  expect(more).toHaveAttribute("aria-expanded", "false");
  fireEvent.click(more);
  fireEvent.keyDown(screen.getByRole("menuitem", { name: "复制为引用" }), { key: "Escape" });
  expect(more).toHaveFocus();
  expect(onClose).not.toHaveBeenCalled();
  fireEvent.click(more);
  const option = screen.getByRole("menuitem", { name: "复制编号" });
  fireEvent.pointerDown(option);
  fireEvent.click(option);
  expect(onSelect).toHaveBeenCalledTimes(1);
  expect(onClose).toHaveBeenCalledExactlyOnceWith("select");
});

it("触屏不预开子菜单，离开和键盘导航会取消尚未到期的悬停", () => {
  const { copy, more } = menu();
  fireEvent.pointerMove(copy, { pointerType: "touch" });
  advance(250);
  expect(more).toHaveAttribute("aria-expanded", "false");
  move(copy, 170, 123);
  fireEvent.pointerOut(copy, { pointerType: "mouse" });
  advance(250);
  expect(more).toHaveAttribute("aria-expanded", "false");
  move(copy, 170, 123);
  fireEvent.keyDown(copy, { key: "ArrowDown" });
  advance(250);
  expect(more).toHaveFocus();
  expect(more).toHaveAttribute("aria-expanded", "false");
  fireEvent.click(more);
  fireEvent.pointerOut(more, { pointerType: "touch" });
  advance(500);
  expect(more).toHaveAttribute("aria-expanded", "true");
});
