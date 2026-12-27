import { fireEvent, render, screen } from "@testing-library/react";
import { createRef } from "react";
import { expect, it, vi } from "vitest";
import { SegmentedControl } from "./SegmentedControl";

const items = [
  { value: 1, label: "今天", icon: <svg><title>日历</title></svg> },
  { value: 7, label: "近 7 天", disabled: true },
  { value: 30, label: "近 30 天" },
  { value: 0, label: "全部日期" },
];

it("可通过选中项回焦，标签的零计数保留在名称里，装饰图标不参与命名", () => {
  const active = createRef<HTMLButtonElement>();
  const picker = (value?: string) => <SegmentedControl label="审核状态" value={value}
    activeRef={active} onChange={vi.fn()} items={[
      { value: "pending", label: <>待审核 <span>0</span></>, icon: <svg><title>时钟</title></svg> },
      { value: "approved", label: "已批准" },
    ]} />;
  const { rerender } = render(picker("pending"));
  active.current?.focus();
  expect(screen.getByRole("button", { name: "待审核 0", pressed: true })).toHaveFocus();
  rerender(picker("approved"));
  active.current?.focus();
  expect(screen.getByRole("button", { name: "已批准", pressed: true })).toHaveFocus();
  rerender(picker());
  expect(active.current).toBeNull();
});

it("按钮由外部选中，点击已选项仍能重试，禁用项不能提交或触发切换", () => {
  const change = vi.fn();
  const submit = vi.fn(event => event.preventDefault());
  const picker = (value?: number) => <form onSubmit={submit}>
    <SegmentedControl label="日期范围" items={items} value={value} onChange={change} />
  </form>;
  const { rerender } = render(picker());
  expect(screen.queryByRole("button", { pressed: true })).toBeNull();
  const today = screen.getByRole("button", { name: "今天" });
  fireEvent.click(today);
  expect(today).toHaveAttribute("aria-pressed", "false");
  rerender(picker(1));
  expect(today).toHaveAttribute("aria-pressed", "true");
  fireEvent.click(today);
  fireEvent.click(screen.getByRole("button", { name: "近 7 天" }));
  fireEvent.click(screen.getByRole("button", { name: "全部日期" }));
  expect(change.mock.calls).toEqual([[1], [1], [0]]);
  expect(submit).not.toHaveBeenCalled();
});

it("方向键跳过禁用项，首尾循环，输入法和修饰键保留默认行为，移动焦点不触发查询", () => {
  const change = vi.fn();
  render(<SegmentedControl compact label="日期范围" items={items} value={1} onChange={change} />);
  const [today, , month, all] = screen.getAllByRole("button");
  today.focus();
  fireEvent.keyDown(today, { key: "ArrowRight" });
  expect(month).toHaveFocus();
  fireEvent.keyDown(month, { key: "Home", isComposing: true });
  fireEvent.keyDown(month, { key: "End", altKey: true });
  expect(month).toHaveFocus();
  fireEvent.keyDown(month, { key: "End" });
  expect(all).toHaveFocus();
  fireEvent.keyDown(all, { key: "ArrowRight" });
  expect(today).toHaveFocus();
  fireEvent.keyDown(today, { key: "ArrowLeft" });
  expect(all).toHaveFocus();
  fireEvent.keyDown(all, { key: "Home" });
  expect(today).toHaveFocus();
  expect(change).not.toHaveBeenCalled();
});
