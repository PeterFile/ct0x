import { fireEvent, render, screen } from "@testing-library/react";
import { MotionConfig } from "motion/react";
import { expect, it, vi } from "vitest";
import { Input } from "./Input";
import { NumberInput } from "./NumberInput";
import { ChipInput } from "./TagInput";
import { Textarea } from "./Textarea";

function expectOpaque(element: HTMLElement) {
  expect(element).toBeVisible();
  for (let node: HTMLElement | null = element; node; node = node.parentElement) {
    expect(Number(getComputedStyle(node).opacity || 1)).toBe(1);
  }
}

it("减少动态效果时，校验说明立即显示和移除，输入焦点和草稿不变", () => {
  const view = (invalid: boolean) => <MotionConfig reducedMotion="always">
    <Input label="名称" error={invalid && "名称重复"} />
    <Textarea label="说明" error={invalid && "说明过长"} />
    <NumberInput label="数量" error={invalid && "数量不足"} />
  </MotionConfig>;
  const { rerender } = render(view(false));
  const field = screen.getByLabelText("说明");
  field.focus();
  fireEvent.change(field, { target: { value: "第一行\n第二行" } });
  rerender(view(true));
  for (const message of ["名称重复", "说明过长", "数量不足"]) {
    expectOpaque(screen.getByText(message, { selector: "p" }));
  }
  rerender(view(false));
  expect(screen.queryAllByText(/名称重复|说明过长|数量不足/)).toHaveLength(0);
  expect(field).toHaveFocus();
  expect(field).toHaveValue("第一行\n第二行");
});

it("切换减少动态效果时保留清除按钮焦点，清除后立即归还焦点并移除按钮", () => {
  const clear = vi.fn();
  const view = (reduce: boolean) => <MotionConfig reducedMotion={reduce ? "always" : "never"}>
    <Input label="名称" required clearable onClear={clear} />
  </MotionConfig>;
  const { rerender } = render(view(false));
  const field = screen.getByLabelText("名称");
  fireEvent.change(field, { target: { value: "草稿" } });
  const button = screen.getByRole("button", { name: "清除" });
  button.focus();
  rerender(view(true));
  expect(button).toHaveFocus();
  expect(button).toBeVisible();
  fireEvent.click(button);
  expect(screen.queryByRole("button", { name: "清除" })).toBeNull();
  expect(clear).toHaveBeenCalledOnce();
  expect(field).toHaveFocus();
  expect(field).toBeInvalid();
});

it("减少动态效果时，键盘确认立即关闭建议，移除标签不残留按钮", () => {
  const change = vi.fn();
  render(<MotionConfig reducedMotion="always">
    <ChipInput label="技能" suggestions={[{ value: "校对" }]} validate={null} onValueChange={change} />
  </MotionConfig>);
  const field = screen.getByRole("combobox", { name: "技能" });
  fireEvent.change(field, { target: { value: "校" } });
  expectOpaque(screen.getByRole("option", { name: /校对/ }));
  fireEvent.keyDown(field, { key: "Enter" });
  expect(screen.queryByRole("listbox")).toBeNull();
  const remove = screen.getByRole("button", { name: "移除 校对" });
  expectOpaque(remove);
  fireEvent.click(remove);
  expect(screen.queryByRole("button")).toBeNull();
  expect(change.mock.calls).toEqual([[["校对"]], [[]]]);
  expect(field).toHaveFocus();
});
