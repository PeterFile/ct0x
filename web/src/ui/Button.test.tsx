import { fireEvent, render, screen } from "@testing-library/react";
import { MotionConfig } from "motion/react";
import { createRef } from "react";
import { expect, expectTypeOf, it, vi } from "vitest";
import { Button, type ButtonProps } from "./Button";

it("纯图标按钮需要名称或标签引用", () => {
  expectTypeOf<{ variant: "icon" }>().not.toExtend<ButtonProps>();
  render(<>
    <span id="previous">上一条</span>
    <Button variant="icon" aria-labelledby="previous"><svg aria-hidden /></Button>
    <Button variant="icon" aria-label="下一条"><svg aria-hidden /></Button>
  </>);
  expect(screen.getByRole("button", { name: "上一条" })).toBeVisible();
  expect(screen.getByRole("button", { name: "下一条" })).toBeVisible();
});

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

it.each([true, false])("减少动态效果时立即显示和撤下静态加载标记，带前置图标为 %s", leading => {
  const view = (loading: boolean) => <MotionConfig reducedMotion="always">
    <Button loading={loading} leadingIcon={leading && <span aria-hidden>✓</span>}>保存</Button>
  </MotionConfig>;
  const { rerender } = render(view(false));
  const save = screen.getByRole("button", { name: "保存" });
  save.focus();

  rerender(view(true));
  expect(save).toHaveAccessibleName("保存");
  expect(save).toHaveAttribute("aria-busy", "true");
  const spinner = save.querySelector("svg");
  expect(spinner).toBeVisible();
  expect(spinner).toHaveStyle({ animation: "none" });
  expect(screen.getByText(leading ? "✓" : "保存")).not.toBeVisible();
  if (leading) expect(screen.getByText("保存")).toBeVisible();

  rerender(view(false));
  expect(spinner).not.toBeInTheDocument();
  expect(screen.getByText(leading ? "✓" : "保存")).toBeVisible();
  expect(save).toHaveFocus();
});

it("加载结束时开启减少动态效果，立即恢复文字并保留按钮焦点", () => {
  const view = (loading: boolean, reduce: boolean) => <MotionConfig reducedMotion={reduce ? "always" : "never"}>
    <Button loading={loading}>保存</Button>
  </MotionConfig>;
  const { rerender } = render(view(true, false));
  const save = screen.getByRole("button", { name: "保存", busy: true });
  save.focus();
  const spinner = save.querySelector("svg");
  rerender(view(false, false));
  expect(spinner).toBeInTheDocument();

  rerender(view(false, true));
  expect(spinner).not.toBeInTheDocument();
  expect(screen.getByText("保存")).toBeVisible();
  expect(save).toHaveFocus();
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

it("已显示的操作可以接收新的焦点引用，替换或撤回时清理旧引用", () => {
  const ref = createRef<HTMLButtonElement>();
  const release = vi.fn();
  const mount = vi.fn(() => release);
  const { rerender } = render(<Button variant="link">查看子区</Button>);
  const action = screen.getByRole("button", { name: "查看子区" });

  rerender(<Button variant="link" ref={ref}>查看子区</Button>);
  ref.current?.focus();
  expect(action).toHaveFocus();

  rerender(<Button variant="link" ref={mount}>查看子区</Button>);
  expect(ref.current).toBeNull();
  expect(mount).toHaveBeenCalledWith(action);
  rerender(<Button variant="link">查看子区</Button>);
  expect(release).toHaveBeenCalledOnce();
  expect(action).toHaveFocus();
});

it("切换到危险操作时更新按钮外观并保持键盘焦点", () => {
  const { rerender } = render(<Button variant="secondary">重试原请求</Button>);
  const retry = screen.getByRole("button", { name: "重试原请求" });
  retry.focus();
  rerender(<Button variant="destructive">重试原请求</Button>);
  expect(retry).toHaveAttribute("data-variant", "destructive");
  expect(retry).toHaveFocus();
});
