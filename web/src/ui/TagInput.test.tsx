import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { ChipInput } from "./TagInput";

it("输入法选词期间保留原文，分隔后保留尾部草稿，原生重置恢复标签", () => {
  const change = vi.fn();
  render(<form>
    <ChipInput name="skills" defaultValue={["go"]} label="技能" validate={null} avatars={false}
      separators={/[\n,，]/} onValueChange={change} />
  </form>);
  const input = screen.getByRole("textbox", { name: "技能" });
  const form = input.closest("form")!;
  fireEvent.compositionStart(input);
  fireEvent.change(input, { target: { value: "校对，写" } });
  fireEvent.keyDown(input, { key: "Enter" });
  fireEvent.keyDown(input, { key: "Backspace", keyCode: 229 });
  expect(change).not.toHaveBeenCalled();
  expect(input).toHaveValue("校对，写");
  fireEvent.compositionEnd(input);
  expect(change).toHaveBeenCalledExactlyOnceWith(["go", "校对"]);
  expect(input).toHaveValue("写");
  expect(new FormData(form).get("skills")).toBe("go\n校对\n写");
  fireEvent.blur(input);
  expect(change).toHaveBeenLastCalledWith(["go", "校对", "写"]);
  expect(input).toHaveValue("");
  act(() => form.reset());
  expect(new FormData(form).get("skills")).toBe("go");
  expect(screen.getByRole("button", { name: "移除 go" })).toBeEnabled();
});

it("关闭失焦确认后，移除前面的标签不丢失末尾草稿", () => {
  const change = vi.fn();
  render(<form>
    <ChipInput name="skills" defaultValue={["csv", "check"]} label="技能" validate={null}
      commitOnBlur={false} onValueChange={change} />
  </form>);
  const input = screen.getByLabelText("技能");
  const form = input.closest("form")!;
  fireEvent.change(input, { target: { value: "review" } });
  fireEvent.blur(input);
  expect(change).not.toHaveBeenCalled();
  expect(new FormData(form).get("skills")).toBe("csv\ncheck\nreview");
  fireEvent.click(screen.getByRole("button", { name: "移除 csv" }));
  expect(change).toHaveBeenCalledExactlyOnceWith(["check"]);
  expect(input).toHaveFocus();
  expect(input).toHaveValue("review");
  expect(new FormData(form).get("skills")).toBe("check\nreview");
});

it("退格先选中，方向键切换标签，删除后焦点回到输入框", async () => {
  const change = vi.fn();
  render(<ChipInput label="技能" defaultValue={["Go", "go", "交付"]} validate={null} onValueChange={change} />);
  const input = screen.getByLabelText("技能");
  fireEvent.keyDown(input, { key: "Backspace" });
  expect(change).not.toHaveBeenCalled();
  fireEvent.keyDown(input, { key: "ArrowLeft" });
  fireEvent.keyDown(input, { key: "Delete" });
  expect(change).toHaveBeenCalledExactlyOnceWith(["Go", "交付"]);
  expect(input).toHaveFocus();
  expect(screen.getByRole("button", { name: "移除 go" })).toBeDisabled();
  await waitFor(() => expect(screen.queryByRole("button", { name: "移除 go" })).toBeNull());
  fireEvent.keyDown(input, { key: "Backspace" });
  fireEvent.keyDown(input, { key: "Backspace" });
  expect(change).toHaveBeenLastCalledWith(["Go"]);
});

it("受控邮箱支持键盘选择候选、大小写去重与校验，父级决定标签", () => {
  const change = vi.fn();
  const suggestions = [{ value: "a@example.org", label: "小甲" }, { value: "b@example.org", label: "小乙" }];
  const view = (value: string[]) => <ChipInput label="收件人" value={value} suggestions={suggestions} onValueChange={change} />;
  const { rerender } = render(view([]));
  const field = screen.getByRole("combobox", { name: "收件人" });
  fireEvent.change(field, { target: { value: "小" } });
  expect(field).toHaveAttribute("aria-expanded", "true");
  fireEvent.keyDown(field, { key: "ArrowDown" });
  expect(screen.getByRole("option", { selected: true })).toHaveTextContent("小乙");
  fireEvent.keyDown(field, { key: "Enter" });
  expect(change).toHaveBeenCalledExactlyOnceWith(["b@example.org"]);
  expect(screen.queryByRole("button")).toBeNull();
  rerender(view(["b@example.org"]));
  expect(screen.getByRole("button", { name: "移除 小乙" })).toBeVisible();
  fireEvent.change(field, { target: { value: "B@EXAMPLE.ORG" } });
  fireEvent.keyDown(field, { key: "Enter" });
  expect(change).toHaveBeenCalledOnce();
  fireEvent.paste(field, { clipboardData: { getData: () => "小甲 <a@example.org>; c@example.org" } });
  expect(change).toHaveBeenLastCalledWith(["b@example.org", "a@example.org", "c@example.org"]);
  rerender(view(["无效地址"]));
  expect(field).toBeInvalid();
});

it("禁用标签时无法编辑或移除，且不参与提交", () => {
  render(<form><ChipInput label="技能" name="skills" disabled validate={null} defaultValue={["设计"]} /></form>);
  const field = screen.getByLabelText("技能");
  expect(field).toBeDisabled();
  expect(screen.queryByRole("button")).toBeNull();
  expect(new FormData(field.closest("form")!).has("skills")).toBe(false);
});

it("移除标签后，按住回车不会触发新焦点的操作，重新按键仍然生效", () => {
  const save = vi.fn();
  const editor = render(<ChipInput label="技能" defaultValue={["写作"]} validate={null} />);
  render(<button onKeyDown={save}>保存</button>);
  const remove = screen.getByRole("button", { name: "移除 写作" });
  const next = screen.getByRole("button", { name: "保存" });
  fireEvent.keyDown(remove, { key: "Enter" });
  fireEvent.click(remove);
  editor.unmount();
  next.focus();
  expect(fireEvent.keyDown(next, { key: "Enter", repeat: true })).toBe(false);
  expect(save).not.toHaveBeenCalled();
  fireEvent.keyDown(next, { key: "Enter", repeat: true, isComposing: true });
  fireEvent.keyDown(next, { key: "Enter", repeat: true, keyCode: 229 });
  fireEvent.keyDown(next, { key: "Enter" });
  expect(save).toHaveBeenCalledTimes(3);
});

it("已选值缺少建议时仍用可读名称，表单提交原值，重新加载后使用建议名称", () => {
  const view = (ready: boolean) => <form>
    <ChipInput name="skills" label="技能" defaultValue={["private-key"]} validate={null}
      displayValue={() => "已绑定版本"} suggestions={ready ? [{ value: "private-key", label: "校对" }] : []} />
  </form>;
  const { rerender } = render(view(false));
  expect(screen.getByRole("button", { name: "移除 已绑定版本" })).toBeVisible();
  expect(document.body).not.toHaveTextContent("private-key");
  rerender(view(true));
  expect(screen.getByRole("button", { name: "移除 校对" })).toBeVisible();
  expect(new FormData(screen.getByLabelText("技能").closest("form")!).get("skills")).toBe("private-key");
});
