import { fireEvent, render, screen } from "@testing-library/react";
import { createRef } from "react";
import { expect, it, vi } from "vitest";
import { Button } from "./Button";

it("按钮默认不提交表单，图标按钮保留可访问名称和原生焦点", () => {
  const submit = vi.fn(event => event.preventDefault());
  const click = vi.fn();
  const ref = createRef<HTMLButtonElement>();
  render(<form onSubmit={submit}>
    <Button ref={ref} variant="ghost" aria-label="预览" leadingIcon={<svg aria-hidden />} onClick={click} />
  </form>);
  const preview = screen.getByRole("button", { name: "预览" });
  ref.current?.focus();
  expect(preview).toHaveFocus();
  fireEvent.click(preview);
  expect(click).toHaveBeenCalledOnce();
  expect(submit).not.toHaveBeenCalled();
});

it("加载时保留按钮名称并阻止重复提交，加载结束后恢复操作", () => {
  const submit = vi.fn(event => event.preventDefault());
  const click = vi.fn();
  const form = (loading: boolean) => <form onSubmit={submit}>
    <Button type="submit" onClick={click} loading={loading}>保存</Button>
  </form>;
  const { rerender } = render(form(true));
  const save = screen.getByRole("button", { name: "保存", busy: true });
  save.focus();
  fireEvent.click(save);
  expect(click).not.toHaveBeenCalled();
  expect(submit).not.toHaveBeenCalled();

  rerender(form(false));
  expect(save).toHaveFocus();
  expect(save).not.toHaveAttribute("aria-busy");
  fireEvent.click(save);
  expect(click).toHaveBeenCalledOnce();
  expect(submit).toHaveBeenCalledOnce();
});

it("行内操作和关闭按钮保留焦点、忙碌状态与原生表单行为", () => {
  const submit = vi.fn(event => event.preventDefault());
  const close = vi.fn();
  const ref = createRef<HTMLButtonElement>();
  render(<form onSubmit={submit}>
    <Button variant="link" ref={ref} aria-expanded={false} aria-busy disabled>重新读取</Button>
    <Button variant="icon" aria-label="关闭收件箱" data-tip="关闭" onClick={close}><svg aria-hidden /></Button>
    <Button variant="link" type="submit">继续</Button>
  </form>);
  const retry = screen.getByRole("button", { name: "重新读取", busy: true, expanded: false });
  expect(retry).toBe(ref.current);
  expect(retry).toBeDisabled();
  const dismiss = screen.getByRole("button", { name: "关闭收件箱" });
  dismiss.focus();
  fireEvent.click(dismiss);
  expect(dismiss).toHaveFocus();
  expect(close).toHaveBeenCalledOnce();
  expect(submit).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "继续" }));
  expect(submit).toHaveBeenCalledOnce();
});
