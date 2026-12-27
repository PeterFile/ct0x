import { fireEvent, render, screen, within } from "@testing-library/react";
import { useState } from "react";
import { expect, it, vi } from "vitest";
import { FilterBar, type FilterDefinition, type FilterValue } from "./FilterBar";

const definitions: FilterDefinition[] = [
  { id: "state", label: "状态", options: [
    { value: "open", label: "待处理", count: 12 },
    { value: "done", label: "已完成", count: 0 },
  ] },
  { id: "owner", label: "负责人", optional: true, options: [{ value: "alice", label: "Alice" }] },
];
const empty: FilterValue = { search: "", filters: {} };
const button = (name: string) => screen.getByRole("button", { name });
const option = (name: string) => screen.getByRole("checkbox", { name });
const search = (name: string) => screen.getByRole("searchbox", { name });

function Controlled({ change }: { change: (value: FilterValue) => void }) {
  const [value, setValue] = useState(empty);
  return <FilterBar definitions={definitions} value={value} results={{ matched: 0, total: 12 }}
    onChange={next => { change(next); setValue(next); }} />;
}

it("搜索即刻提交，输入法组字期间不发送半个词，回车不提交外围表单", () => {
  const change = vi.fn();
  const submit = vi.fn();
  render(<form onSubmit={submit}><Controlled change={change} /></form>);
  expect(screen.getByText("匹配 0 项，共 12 项")).toBeVisible();
  const field = search("搜索");
  fireEvent.compositionStart(field);
  fireEvent.change(field, { target: { value: "zi" } });
  expect(change).not.toHaveBeenCalled();
  fireEvent.change(field, { target: { value: "字" } });
  fireEvent.compositionEnd(field);
  expect(change).toHaveBeenCalledExactlyOnceWith({ ...empty, search: "字" });
  fireEvent.change(field, { target: { value: "字母" } });
  expect(change).toHaveBeenLastCalledWith({ ...empty, search: "字母" });
  expect(fireEvent.keyDown(field, { key: "Enter" })).toBe(false);
  fireEvent.click(button("清空搜索"));
  expect(field).toHaveFocus();
  expect(change).toHaveBeenLastCalledWith(empty);
  expect(submit).not.toHaveBeenCalled();
});

it("选项搜索只过滤当前面板，保留隐藏选项和零计数，清空也需要应用", () => {
  const change = vi.fn();
  render(<Controlled change={change} />);
  fireEvent.click(button("状态"));
  const panel = within(screen.getByRole("dialog", { name: "状态" }));
  expect(panel.getByText("0")).toBeVisible();
  expect(button("清空")).toBeDisabled();
  fireEvent.click(option("待处理"));
  fireEvent.change(search("搜索状态"), { target: { value: "完成" } });
  expect(screen.queryByRole("checkbox", { name: "待处理" })).toBeNull();
  fireEvent.click(option("已完成"));
  expect(panel.getByText("已选 2 项")).toBeVisible();
  expect(change).not.toHaveBeenCalled();
  fireEvent.click(button("应用"));
  expect(change).toHaveBeenCalledExactlyOnceWith({ search: "", filters: { state: ["open", "done"] } });
  expect(button("状态")).toHaveFocus();
  expect(button("状态")).toHaveTextContent(/待处理.*已完成/);
  fireEvent.click(button("状态"));
  expect(option("已完成")).toBeChecked();
  fireEvent.click(button("清空"));
  expect(search("搜索状态")).toHaveFocus();
  expect(option("待处理")).not.toBeChecked();
  expect(change).toHaveBeenCalledOnce();
  fireEvent.click(button("应用"));
  expect(change).toHaveBeenLastCalledWith(empty);
});

it("方向键移动焦点，Escape 与外部点击丢弃草稿，再次打开从已应用条件开始", () => {
  const change = vi.fn();
  render(<Controlled change={change} />);
  fireEvent.click(button("状态"));
  const field = search("搜索状态");
  expect(field).toHaveFocus();
  fireEvent.keyDown(field, { key: "ArrowDown" });
  expect(option("待处理")).toHaveFocus();
  fireEvent.keyDown(option("待处理"), { key: "End" });
  expect(option("已完成")).toHaveFocus();
  fireEvent.click(option("已完成"));
  fireEvent.keyDown(field, { key: "Escape", isComposing: true });
  expect(option("已完成")).toBeChecked();
  expect(fireEvent.keyDown(field, { key: "Escape" })).toBe(false);
  expect(button("状态")).toHaveFocus();
  fireEvent.click(button("状态"));
  expect(option("已完成")).not.toBeChecked();
  fireEvent.click(option("待处理"));
  fireEvent.pointerDown(document.body);
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(change).not.toHaveBeenCalled();
});

it("新增筛选可搜索、移除，全部重置同时清除搜索词和已选标签", () => {
  const change = vi.fn();
  render(<Controlled change={change} />);
  fireEvent.change(search("搜索"), { target: { value: "资料" } });
  fireEvent.click(button("添加筛选"));
  expect(button("负责人")).toHaveFocus();
  fireEvent.click(button("负责人"));
  const field = search("搜索负责人");
  fireEvent.change(field, { target: { value: "无" } });
  expect(screen.getByText("没有匹配的选项")).toBeVisible();
  fireEvent.change(field, { target: { value: "ALI" } });
  fireEvent.click(option("Alice"));
  fireEvent.click(button("应用"));
  expect(change).toHaveBeenLastCalledWith({ search: "资料", filters: { owner: ["alice"] } });
  expect(button("负责人")).toHaveTextContent("Alice");
  expect(screen.queryByRole("button", { name: "添加筛选" })).toBeNull();
  fireEvent.click(button("移除负责人筛选"));
  expect(button("添加筛选")).toBeVisible();
  expect(change).toHaveBeenLastCalledWith({ ...empty, search: "资料" });
  fireEvent.click(button("状态"));
  fireEvent.click(option("待处理"));
  fireEvent.click(button("应用"));
  fireEvent.click(button("全部重置"));
  expect(change).toHaveBeenLastCalledWith(empty);
  expect(search("搜索")).toHaveValue("");
  expect(search("搜索")).toHaveFocus();
});

it("父级控制已应用值，禁用时关闭弹层并丢弃草稿", () => {
  const change = vi.fn();
  const view = (disabled = false) => <FilterBar disabled={disabled} definitions={definitions} value={empty} onChange={change} />;
  const { rerender } = render(view());
  fireEvent.click(button("状态"));
  fireEvent.click(option("已完成"));
  fireEvent.click(button("应用"));
  expect(change).toHaveBeenCalledExactlyOnceWith({ search: "", filters: { state: ["done"] } });
  expect(button("状态")).not.toHaveTextContent("已完成");
  fireEvent.click(button("状态"));
  fireEvent.click(option("待处理"));
  rerender(view(true));
  expect(button("状态")).toBeDisabled();
  expect(screen.queryByRole("dialog")).toBeNull();
  rerender(view());
  fireEvent.click(button("状态"));
  expect(option("待处理")).not.toBeChecked();
});

it("单选只保留一个值，方向键移动暂选，未改动的应用不会重新提交", () => {
  const change = vi.fn();
  render(<FilterBar definitions={[{ ...definitions[0], single: true }]}
    value={{ search: "", filters: { state: ["open"] } }} onChange={change} />);
  fireEvent.click(button("状态"));
  const open = screen.getByRole("radio", { name: "待处理" });
  const done = screen.getByRole("radio", { name: "已完成" });
  fireEvent.keyDown(open, { key: "ArrowDown" });
  expect(done).toHaveFocus();
  expect(done).toBeChecked();
  expect(open).not.toBeChecked();
  fireEvent.keyDown(done, { key: "ArrowUp" });
  expect(open).toBeChecked();
  fireEvent.click(button("应用"));
  expect(change).not.toHaveBeenCalled();
  expect(button("状态")).toHaveFocus();
});

it("只有调用方给出总数时才显示计数，筛选未变时也更新总数", () => {
  const props = { definitions, value: empty, onChange: vi.fn() };
  const { rerender } = render(<FilterBar {...props} />);
  expect(screen.queryByRole("status")).toBeNull();
  rerender(<FilterBar {...props} results={{ matched: 5, total: 18 }} />);
  expect(screen.getByRole("status")).toHaveTextContent("匹配 5 项，共 18 项");
  rerender(<FilterBar {...props} results={{ matched: 5, total: 25 }} />);
  expect(screen.getByRole("status")).toHaveTextContent("匹配 5 项，共 25 项");
});
