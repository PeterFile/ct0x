import { act, fireEvent, render, screen } from "@testing-library/react";
import { createRef } from "react";
import { expect, it, vi } from "vitest";
import { Input } from "./Input";

it("清除原生表单字段后归还焦点，重置恢复默认值", () => {
  const ref = createRef<HTMLInputElement>();
  const change = vi.fn();
  const clear = vi.fn();
  render(<form>
    <Input ref={ref} label="联系人" name="client" defaultValue="甲" required clearable onValueChange={change} onClear={clear} />
  </form>);
  const field = screen.getByRole("textbox", { name: "联系人" });
  expect(ref.current).toBe(field);
  fireEvent.change(field, { target: { value: " 乙 " } });
  const form = field.closest("form")!;
  expect(new FormData(form).get("client")).toBe(" 乙 ");
  fireEvent.click(screen.getByRole("button", { name: "清除" }));
  expect(field).toHaveFocus();
  expect(field).toBeInvalid();
  expect(new FormData(form).get("client")).toBe("");
  expect(change.mock.calls).toEqual([[" 乙 "], [""]]);
  expect(clear).toHaveBeenCalledOnce();
  act(() => form.reset());
  expect(field).toHaveValue("甲");
  expect(screen.getByRole("button", { name: "清除" })).toBeEnabled();
});

it("受控值由调用方更新，错误替代提示并保留外部描述", () => {
  const change = vi.fn();
  const view = (value: string, error?: string) => <>
    <p id="help">请填写工作邮箱</p>
    <Input type="email" value={value} label="邮箱" aria-describedby="help" hint="用于通知"
      validation="success" error={error} onValueChange={change} />
  </>;
  const { rerender } = render(view("first", "格式有误"));
  const input = screen.getByLabelText("邮箱");
  expect(input).toBeInvalid();
  expect(input).toHaveAccessibleDescription("请填写工作邮箱 格式有误");
  expect(screen.getByRole("alert")).toHaveTextContent("格式有误");
  fireEvent.change(input, { target: { value: "new@example.org" } });
  expect(change).toHaveBeenCalledExactlyOnceWith("new@example.org");
  expect(input).toHaveValue("first");
  rerender(view("new@example.org"));
  expect(input).toBeValid();
  expect(input).toHaveAccessibleDescription("请填写工作邮箱 用于通知 已通过验证");
});

it("只读和禁用时隐藏清除操作，原生表单仅包含只读值", () => {
  render(<form>
    <Input label="只读" name="fixed" defaultValue="甲" readOnly clearable />
    <Input label="禁用" name="disabled" defaultValue="乙" disabled clearable />
  </form>);
  const field = screen.getByLabelText("只读");
  expect(field).toHaveAttribute("readonly");
  expect(screen.getByLabelText("禁用")).toBeDisabled();
  expect(screen.queryByRole("button")).toBeNull();
  expect([...new FormData(field.closest("form")!)]).toEqual([["fixed", "甲"]]);
});

it("外部标记和组件错误均可标明无效，移除后恢复有效", () => {
  const view = (invalid: boolean, error?: string) => <Input label="备注" aria-invalid={invalid} error={error} />;
  const { rerender } = render(view(true));
  const field = screen.getByRole("textbox", { name: "备注" });
  expect(field).toBeInvalid();
  rerender(view(false, "请修改备注"));
  expect(field).toBeInvalid();
  expect(field).toHaveAccessibleDescription("请修改备注");
  rerender(view(false));
  expect(field).toBeValid();
});
