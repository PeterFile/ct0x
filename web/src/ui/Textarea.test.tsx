import { act, fireEvent, render, screen } from "@testing-library/react";
import { createRef } from "react";
import { expect, it, vi } from "vitest";
import { Textarea } from "./Textarea";

it("多行字段保留换行与空白，计数和原生表单重置同步", () => {
  const ref = createRef<HTMLTextAreaElement>();
  const change = vi.fn();
  render(<form><Textarea ref={ref} name="note" label="说明" defaultValue="原文" maxLength={5}
    hint="保留格式" onValueChange={change} toolbar={<button type="button">加粗</button>} /></form>);
  const field = screen.getByLabelText("说明");
  expect(ref.current).toBe(field);
  expect(field).toHaveAttribute("maxlength", "5");
  expect(field).toHaveAccessibleDescription("保留格式 2/5个字符已使用");
  expect(screen.getByRole("button", { name: "加粗" })).toBeEnabled();
  fireEvent.change(field, { target: { value: " 甲\n乙 " } });
  expect(new FormData(field.closest("form")!).get("note")).toBe(" 甲\n乙 ");
  expect(change).toHaveBeenCalledExactlyOnceWith(" 甲\n乙 ");
  expect(screen.getByText("已达到字符上限")).toBeInTheDocument();
  act(() => field.closest("form")!.reset());
  expect(field).toHaveValue("原文");
  expect(screen.queryByText("已达到字符上限")).toBeNull();
  expect(field).toHaveAccessibleDescription("保留格式 2/5个字符已使用");
});

it("受控多行字段保留选区和校验说明，允许隐藏计数或禁用", () => {
  const view = (disabled: boolean) => <>
    <span id="outside">仅项目内可见</span>
    <Textarea aria-label="角色" value={"第一行\n第二行"} aria-describedby="outside" error="角色过长"
      rows={4} autoGrow={false} disabled={disabled} maxLength={4} counter={false} />
  </>;
  const { rerender } = render(view(false));
  const field = screen.getByLabelText<HTMLTextAreaElement>("角色");
  field.setSelectionRange(4, 7);
  rerender(view(false));
  expect(field.value.slice(field.selectionStart, field.selectionEnd)).toBe("第二行");
  expect(field.rows).toBe(4);
  expect(field).toHaveAccessibleDescription("仅项目内可见 角色过长");
  expect(field).toBeInvalid();
  rerender(view(true));
  expect(field).toBeDisabled();
});

it("外部标记和组件错误均可标明无效，移除后恢复有效", () => {
  const view = (invalid: boolean, error?: string) => <Textarea label="备注" aria-invalid={invalid} error={error} />;
  const { rerender } = render(view(true));
  const field = screen.getByRole("textbox", { name: "备注" });
  expect(field).toBeInvalid();
  rerender(view(false, "请修改备注"));
  expect(field).toBeInvalid();
  expect(field).toHaveAccessibleDescription("请修改备注");
  rerender(view(false));
  expect(field).toBeValid();
});
