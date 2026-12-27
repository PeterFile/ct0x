import { act, fireEvent, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { Tabs } from "./Tabs";

const items = [
  { value: "first", label: "概览", content: "当前工作区" },
  { value: "disabled", label: "归档", disabled: true, content: "已归档" },
  { value: "last", label: "记录", count: 0, content: "更新记录" },
];

it("垂直选项按上下方向键循环切换，跳过禁用项并更新面板关联", () => {
  const select = vi.fn();
  render(<Tabs label="栏目" items={items} variant="vertical" onValueChange={select} />);
  const first = screen.getByRole("tab", { name: "概览", selected: true });
  const last = screen.getByRole("tab", { name: "记录" });
  expect(last).toHaveAccessibleDescription("0 项");
  expect(screen.getByRole("tab", { name: "归档" })).toBeDisabled();
  act(() => first.focus());
  fireEvent.keyDown(first, { key: "ArrowRight" });
  fireEvent.keyDown(first, { key: "End", ctrlKey: true });
  expect(select).not.toHaveBeenCalled();
  fireEvent.keyDown(first, { key: "ArrowDown" });
  expect(last).toHaveFocus();
  expect(select).toHaveBeenCalledExactlyOnceWith("last");
  const panel = screen.getByRole("tabpanel", { name: "记录" });
  expect(panel).toHaveTextContent("更新记录");
  expect(last).toHaveAttribute("aria-controls", panel.id);
  expect(document.getElementById(first.getAttribute("aria-controls")!)).not.toBeVisible();
  fireEvent.keyDown(last, { key: "ArrowDown" });
  expect(first).toHaveFocus();
  expect(screen.getByRole("tabpanel")).toHaveTextContent("当前工作区");
});

it("手动激活仅在确认时请求切换，焦点离开后从已选项重新进入", () => {
  const select = vi.fn();
  render(<Tabs items={items} activationMode="manual" variant="pill" value="first" onValueChange={select} />);
  const first = screen.getByRole("tab", { name: "概览" });
  const last = screen.getByRole("tab", { name: "记录" });
  act(() => first.focus());
  fireEvent.keyDown(first, { key: "ArrowRight", keyCode: 229 });
  expect(first).toHaveFocus();
  fireEvent.keyDown(first, { key: "ArrowRight" });
  expect(last).toHaveFocus();
  expect(last).toHaveAttribute("tabindex", "0");
  expect(select).not.toHaveBeenCalled();
  fireEvent.click(last);
  expect(select).toHaveBeenCalledExactlyOnceWith("last");
  expect(screen.getByRole("tabpanel")).toHaveTextContent("当前工作区");
  act(() => last.blur());
  expect(first).toHaveAttribute("tabindex", "0");
  expect(last).toHaveAttribute("tabindex", "-1");
});

it("仅切换外部视图时不生成空面板", () => {
  render(<Tabs items={[{ value: "activity", label: "活动" }]} />);
  expect(screen.getByRole("tab", { name: "活动" })).not.toHaveAttribute("aria-controls");
  expect(screen.queryByRole("tabpanel", { hidden: true })).toBeNull();
});
