import { fireEvent, render, screen, waitFor } from "@testing-library/react";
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

it("按住步进按钮时禁用，恢复后保留单次步进的值和正常尺寸", async () => {
  const view = (disabled: boolean) => <form aria-label="数量设置">
    <NumberInput name="units" label="数量" defaultValue={3} disabled={disabled} />
  </form>;
  const { rerender } = render(view(false));
  const form = screen.getByRole<HTMLFormElement>("form");
  const minus = () => screen.getByRole("button", { name: "减少数量" });
  const transform = () => getComputedStyle(minus()).transform || "none";
  fireEvent.pointerDown(minus(), { pointerType: "mouse", button: 0 });
  fireEvent.mouseDown(minus(), { button: 0 });
  await waitFor(() => expect(transform()).not.toBe("none"));
  rerender(view(true));
  fireEvent.pointerUp(minus(), { pointerType: "mouse" });
  expect(new FormData(form).has("units")).toBe(false);
  expect(transform()).toBe("none");
  rerender(view(false));
  expect(new FormData(form).get("units")).toBe("2");
  expect(transform()).toBe("none");
  fireEvent.click(minus());
  expect(new FormData(form).get("units")).toBe("1");
});
