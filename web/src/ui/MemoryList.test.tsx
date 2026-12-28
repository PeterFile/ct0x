import { fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { MemoryList } from "./MemoryList";

const item = { id: "one", group: "项目", text: "沿用原编号", source: "磁盘编辑", badge: "新增" };
const base = { title: "记忆列表", count: "共 1 条", items: [item], search: { value: "", onChange: vi.fn() } };
const button = (name: string) => screen.getByRole("button", { name });

it("按原序分组显示来源与计数，只在调用方提供操作时提供入口", () => {
  render(<MemoryList {...base} count="共 3 条" items={[
    item, { id: "two", group: "项目", text: "第二条" }, { id: "three", group: "频道", text: "第三条" },
  ]} />);
  expect(screen.getByRole("heading", { name: "项目" })).toBeVisible();
  expect(screen.getByRole("heading", { name: "频道" })).toBeVisible();
  expect(screen.getByText("共 3 条")).toBeVisible();
  const rows = screen.getAllByRole("article");
  expect(rows[0]).toHaveTextContent("沿用原编号磁盘编辑新增");
  expect(rows[1]).toHaveTextContent("第二条");
  expect(rows[2]).toHaveTextContent("第三条");
  expect(screen.queryByRole("switch")).toBeNull();
  expect(screen.queryByRole("button")).toBeNull();
});

it("暂停由外部状态确认，搜索清除不截断输入法的取消键", () => {
  const pause = { checked: false, onChange: vi.fn(), message: "暂停写入新记忆" };
  const search = { value: "已输入", onChange: vi.fn() };
  const { rerender } = render(<MemoryList {...base} pause={pause} search={search} />);
  const control = screen.getByRole("switch", { name: "暂停记忆" });
  fireEvent.click(control);
  expect(pause.onChange).toHaveBeenCalledWith(true);
  expect(control).not.toBeChecked();
  expect(screen.queryByRole("status")).toBeNull();
  rerender(<MemoryList {...base} pause={{ ...pause, checked: true }} items={[]} search={search} />);
  expect(control).toBeChecked();
  expect(screen.getByText("暂停写入新记忆")).toBeVisible();
  expect(screen.getByText("未找到匹配的记忆")).toBeVisible();
  const input = screen.getByRole("searchbox", { name: "搜索记忆" });
  fireEvent.keyDown(input, { key: "Escape", isComposing: true });
  fireEvent.keyDown(input, { key: "Escape", keyCode: 229 });
  expect(search.onChange).not.toHaveBeenCalled();
  fireEvent.keyDown(input, { key: "Escape" });
  expect(search.onChange).toHaveBeenCalledWith("");
});

it("行内草稿拒绝空白，保留原文空格，取消与保存后回到原按钮", () => {
  const edit = { onSave: vi.fn() };
  render(<MemoryList {...base} edit={edit} onRemove={vi.fn()} />);
  const trigger = button("编辑记忆");
  fireEvent.click(trigger);
  const editor = screen.getByLabelText("记忆内容");
  expect(editor).toHaveFocus();
  expect(editor).toHaveValue(item.text);
  expect(screen.getByRole("searchbox")).toBeDisabled();
  fireEvent.change(editor, { target: { value: "  " } });
  expect(button("保存")).toBeDisabled();
  fireEvent.keyDown(editor, { key: "Escape", isComposing: true });
  expect(editor).toHaveFocus();
  fireEvent.keyDown(editor, { key: "Escape" });
  expect(trigger).toHaveFocus();
  expect(edit.onSave).not.toHaveBeenCalled();
  fireEvent.click(trigger);
  fireEvent.change(screen.getByLabelText("记忆内容"), { target: { value: "  原编号\n第二段" } });
  fireEvent.click(button("保存"));
  expect(edit.onSave).toHaveBeenCalledWith(item.id, "  原编号\n第二段");
  expect(trigger).toHaveFocus();
  expect(screen.getByText(item.text)).toBeVisible();
});

it("删除与撤销等待外部记录，条目消失时不保留其草稿", () => {
  const onRemove = vi.fn();
  const undo = { message: "记忆已移除", onClick: vi.fn() };
  const edit = { onSave: vi.fn() };
  const { rerender } = render(<MemoryList {...base} edit={edit} onRemove={onRemove} />);
  const row = screen.getByRole("article", { name: "记忆 1" });
  fireEvent.click(within(row).getByRole("button", { name: "删除记忆" }));
  expect(onRemove).toHaveBeenCalledWith(item.id);
  expect(row).toBeVisible();
  fireEvent.click(button("编辑记忆"));
  fireEvent.change(screen.getByLabelText("记忆内容"), { target: { value: "本地草稿" } });
  rerender(<MemoryList {...base} items={[]} edit={edit} onRemove={onRemove} undo={undo} />);
  expect(screen.queryByRole("article")).toBeNull();
  expect(screen.getByRole("searchbox")).toHaveFocus();
  fireEvent.click(button("撤销"));
  expect(undo.onClick).toHaveBeenCalledOnce();
  rerender(<MemoryList {...base} edit={edit} onRemove={onRemove} />);
  expect(screen.queryByLabelText("记忆内容")).toBeNull();
  fireEvent.click(button("编辑记忆"));
  expect(screen.getByLabelText("记忆内容")).toHaveValue(item.text);
});
