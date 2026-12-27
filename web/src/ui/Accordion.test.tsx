import { createRef } from "react";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { Accordion, Disclosure } from "./Accordion";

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

it("原生切换在异步通知前就更新内容的键盘可达性", async () => {
  const toggle = vi.fn();
  render(<Disclosure label="查看历史原文" onToggle={toggle}><pre tabIndex={0}>原文</pre></Disclosure>);
  const summary = screen.getByText("查看历史原文");
  const source = screen.getByText("原文");
  fireEvent.click(summary);
  await Promise.resolve();
  expect(toggle).not.toHaveBeenCalled();
  expect(source.closest("[inert]")).toBeNull();
  fireEvent.click(summary);
  await Promise.resolve();
  expect(toggle).not.toHaveBeenCalled();
  expect(source.closest("[inert]")).not.toBeNull();
});

it("原生开关只通知本层，收起后保留表单值和标题焦点入口", async () => {
  const summary = createRef<HTMLElement>();
  const changes: boolean[] = [];
  const nested = vi.fn();
  const capture = vi.fn();
  render(<Disclosure label="发送" summaryProps={{ ref: summary, "aria-label": "发送经验" }}
    onToggle={event => changes.push(event.currentTarget.open)} onChangeCapture={capture}>
    <form aria-label="发送表单"><input aria-label="成员" name="member" /></form>
    <Disclosure label="查看来源" onToggle={nested}>原始消息</Disclosure>
  </Disclosure>);
  const input = screen.getByLabelText("成员");
  expect(input.closest("[inert]")).not.toBeNull();
  expect(summary.current).toHaveAccessibleName("发送经验");
  summary.current!.focus();
  expect(screen.getByText("发送")).toHaveFocus();
  fireEvent.click(summary.current!);
  await waitFor(() => expect(changes).toEqual([true]));
  expect(input.closest("[inert]")).toBeNull();
  fireEvent.change(input, { target: { value: "小林" } });
  expect(capture).toHaveBeenCalledTimes(1);
  fireEvent.click(screen.getByText("查看来源"));
  await waitFor(() => expect(nested).toHaveBeenCalledTimes(1));
  expect(screen.getByText("原始消息").closest("[inert]")).toBeNull();
  expect(changes).toEqual([true]);
  fireEvent.click(summary.current!);
  await waitFor(() => expect(changes).toEqual([true, false]));
  expect(input.closest("[inert]")).not.toBeNull();
  fireEvent.click(summary.current!);
  await waitFor(() => expect(changes).toEqual([true, false, true]));
  expect(screen.getByRole("textbox")).toHaveValue("小林");
});

it("只传 open 时仍能手动收起，更新内容不会重开", async () => {
  const view = (text: string) => <Disclosure open label="核对">{text}</Disclosure>;
  const { rerender } = render(view("待核对"));
  expect(screen.getByText("待核对")).toBeVisible();
  fireEvent.click(screen.getByText("核对"));
  await waitFor(() => expect(screen.getByText("待核对").closest("[inert]")).not.toBeNull());
  rerender(view("已核对"));
  expect(screen.getByText("已核对")).not.toBeVisible();
  fireEvent.click(screen.getByText("核对"));
  await waitFor(() => expect(screen.getByText("已核对").closest("[inert]")).toBeNull());
  expect(screen.getByText("已核对")).toBeVisible();
});

it("受控单项只请求切换，外部决定是否展开与挂载内容", () => {
  const change = vi.fn();
  const view = (open: boolean) => <Disclosure open={open} onOpenChange={change} label="轮次">
    <input aria-label="搜索" />
    {open && <p>第一轮</p>}
  </Disclosure>;
  const { rerender } = render(view(false));
  const toggle = screen.getByText("轮次");
  fireEvent.click(toggle);
  expect(change).toHaveBeenCalledExactlyOnceWith(true);
  expect(screen.queryByText("第一轮")).toBeNull();
  expect(screen.getByLabelText("搜索").closest("[inert]")).not.toBeNull();
  rerender(view(true));
  fireEvent.click(toggle);
  expect(change).toHaveBeenLastCalledWith(false);
  expect(screen.getByText("第一轮")).toBeVisible();
  expect(screen.getByLabelText("搜索").closest("[inert]")).toBeNull();
  rerender(view(false));
  expect(screen.queryByText("第一轮")).toBeNull();
});
