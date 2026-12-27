import { fireEvent, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { Accordion } from "./Accordion";

const items = [
  { id: "draft", label: "草稿", content: <input aria-label="名称" /> },
  { id: "saved", label: "已保存", content: "内容已保存" },
];

it("切换时只展开一项，重复选择可全部收起且不清除输入", () => {
  render(<Accordion items={items} defaultValue="draft" />);
  const field = screen.getByRole("textbox", { name: "名称" });
  fireEvent.change(field, { target: { value: "尚未提交" } });
  fireEvent.click(screen.getByText("已保存"));
  expect(field).not.toBeVisible();
  expect(screen.getByText("内容已保存")).toBeVisible();
  fireEvent.click(screen.getByText("已保存"));
  expect(screen.getByText("内容已保存")).not.toBeVisible();
  expect(field).not.toBeVisible();
  fireEvent.click(screen.getByText("草稿"));
  expect(screen.getByRole("textbox")).toHaveValue("尚未提交");
});

it("受控模式由调用方决定是否展开或收起", () => {
  const change = vi.fn();
  const { rerender } = render(<Accordion items={items} value={null} onValueChange={change} />);
  fireEvent.click(screen.getByText("已保存"));
  expect(change).toHaveBeenCalledWith("saved");
  expect(screen.getByText("内容已保存")).not.toBeVisible();
  rerender(<Accordion items={items} value="saved" onValueChange={change} />);
  expect(screen.getByText("内容已保存")).toBeVisible();
  fireEvent.click(screen.getByText("已保存"));
  expect(change).toHaveBeenLastCalledWith(null);
  expect(screen.getByText("内容已保存")).toBeVisible();
});
