import { createRef, StrictMode } from "react";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { stubDialogMethods } from "../test/dialog";
import { Dialog, DialogSurface } from "./Dialog";
import { Drawer } from "./Drawer";

stubDialogMethods();

it("原生对话框保留标题、说明、取消拦截和关闭回调，输入法按键不会退出", () => {
  const ref = createRef<HTMLDialogElement>();
  const closed = vi.fn();
  const cancel = vi.fn(event => event.preventDefault());
  const key = vi.fn();
  render(<section onKeyDown={key}>
    <Dialog ref={ref} title="丢弃草稿？" aria-label="丢弃草稿" description="未保存的内容将丢失。"
      tone="danger" onCancel={cancel} onClose={closed} />
  </section>);
  expect(screen.queryByRole("dialog")).toBeNull();
  ref.current!.showModal();
  const dialog = screen.getByRole("dialog", { name: "丢弃草稿" });
  expect(dialog).toHaveAccessibleDescription("未保存的内容将丢失。");
  expect(fireEvent.keyDown(dialog, { key: "Escape", isComposing: true })).toBe(false);
  expect(fireEvent.keyDown(dialog, { key: "Escape", keyCode: 229 })).toBe(false);
  expect(key).not.toHaveBeenCalled();
  expect(fireEvent(dialog, new Event("cancel", { cancelable: true }))).toBe(false);
  expect(cancel).toHaveBeenCalledOnce();
  expect(dialog).toBeVisible();
  ref.current!.close();
  expect(closed).toHaveBeenCalledOnce();
  expect(screen.queryByRole("dialog")).toBeNull();
});

it("只从遮罩按下并点击才请求关闭，忙碌时关闭按钮、遮罩和取消键均无效", () => {
  const dismiss = vi.fn();
  const view = (busy: boolean) => <Dialog open title="发送" onDismiss={dismiss} busy={busy}>
    <input aria-label="收件人" />
  </Dialog>;
  const { rerender } = render(view(true));
  const dialog = screen.getByRole("dialog", { name: "发送", busy: true });
  const close = screen.getByRole("button", { name: "关闭" });
  expect(close).toBeDisabled();
  fireEvent.pointerDown(dialog);
  fireEvent.click(dialog, { detail: 1 });
  expect(fireEvent(dialog, new Event("cancel", { cancelable: true }))).toBe(false);
  expect(dismiss).not.toHaveBeenCalled();
  rerender(view(false));
  fireEvent.pointerDown(screen.getByRole("textbox"));
  fireEvent.click(dialog, { detail: 1 });
  expect(dismiss).not.toHaveBeenCalled();
  fireEvent.pointerDown(dialog);
  fireEvent.click(dialog, { detail: 1 });
  expect(dismiss).toHaveBeenCalledOnce();
  expect(dialog).toBeVisible();
  fireEvent.click(close);
  expect(dismiss).toHaveBeenCalledTimes(2);
});

it("抽屉暂停父弹窗，返回时恢复触发器和两层的输入", async () => {
  const trigger = createRef<HTMLButtonElement>();
  const input = createRef<HTMLInputElement>();
  const exit = vi.fn();
  const closed = vi.fn();
  const dismiss = vi.fn();
  const view = (open: boolean) => <>
    <dialog aria-label="列表"><input aria-label="搜索" /><button ref={trigger}>编辑</button></dialog>
    <Drawer open={open} title="仓库设置" trigger={trigger.current} initialFocus={input}
      onDismiss={dismiss} onClose={closed} onExitComplete={exit}>
      <input aria-label="名称" ref={input} />
    </Drawer>
  </>;
  const { rerender } = render(view(false));
  const list = trigger.current!.closest("dialog")!;
  list.showModal();
  fireEvent.change(screen.getByLabelText("搜索"), { target: { value: "项目" } });
  rerender(view(true));
  expect(list).not.toBeVisible();
  const drawer = screen.getByRole("dialog", { name: "仓库设置" });
  expect(input.current).toHaveFocus();
  fireEvent.change(input.current!, { target: { value: "界面" } });
  fireEvent(drawer, new Event("cancel", { cancelable: true }));
  expect(dismiss).toHaveBeenCalledOnce();
  rerender(view(false));
  await waitFor(() => expect(exit).toHaveBeenCalledOnce());
  expect(closed).toHaveBeenCalledOnce();
  expect(screen.getByLabelText("搜索")).toHaveValue("项目");
  expect(trigger.current).toHaveFocus();
  rerender(view(true));
  expect(screen.getByRole("textbox", { name: "名称" })).toHaveValue("界面");
});

it("禁用遮罩时保留取消键，组合输入和子控件消费的退出键不进入业务返回", () => {
  const back = vi.fn();
  const dismiss = vi.fn();
  render(<Dialog open title="提升为项目经验" onDismiss={dismiss} dismissOnBackdrop={false}
    onKeyDown={event => { if (event.key === "Escape") back(); }}>
    <input aria-label="问题" />
    <button onKeyDown={event => event.preventDefault()}>展开选择</button>
  </Dialog>);
  const dialog = screen.getByRole("dialog");
  const input = screen.getByLabelText("问题");
  fireEvent.pointerDown(dialog);
  fireEvent.click(dialog, { detail: 1 });
  fireEvent.keyDown(screen.getByText("展开选择"), { key: "Escape" });
  fireEvent.compositionStart(input);
  expect(fireEvent.keyDown(input, { key: "Escape" })).toBe(false);
  expect(fireEvent(dialog, new Event("cancel", { cancelable: true }))).toBe(false);
  fireEvent.compositionEnd(input);
  fireEvent.keyDown(input, { key: "Escape", keyCode: 229 });
  expect(back).not.toHaveBeenCalled();
  expect(dismiss).not.toHaveBeenCalled();
  fireEvent.keyDown(input, { key: "Escape" });
  expect(back).toHaveBeenCalledOnce();
  fireEvent(dialog, new Event("cancel", { cancelable: true }));
  expect(dismiss).toHaveBeenCalledOnce();
});

it("重新打开后，先前退场结束不会清空本次编辑", async () => {
  const exit = vi.fn();
  const view = (open: boolean) => <Dialog title="仓库设置" open={open} onDismiss={vi.fn()} onExitComplete={exit} />;
  const { rerender } = render(view(true));
  const dialog = screen.getByRole("dialog");
  let finishFirst!: () => void;
  let finishLast!: () => void;
  const first = new Promise<void>(resolve => { finishFirst = resolve; });
  const last = new Promise<void>(resolve => { finishLast = resolve; });
  Object.defineProperty(dialog, "getAnimations", { value: vi.fn()
    .mockReturnValueOnce([{ finished: first }]).mockReturnValueOnce([{ finished: last }]) });
  rerender(view(false));
  rerender(view(true));
  rerender(view(false));
  finishFirst();
  await Promise.allSettled([first]);
  expect(exit).not.toHaveBeenCalled();
  finishLast();
  await waitFor(() => expect(exit).toHaveBeenCalledOnce());
});

it("自定义布局保留直接表单和原生关闭通知，暂停、嵌套和重开时不误报", () => {
  const closed = vi.fn();
  const exit = vi.fn();
  const form = vi.fn();
  const ref = createRef<HTMLDialogElement>();
  render(<DialogSurface ref={ref} aria-label="选择" onClose={closed} onExitComplete={exit}>
    <form onSubmit={event => { event.preventDefault(); form(); }}>
      <button>提交</button>
    </form>
    <dialog aria-label="子项" />
  </DialogSurface>);
  const node = ref.current!;
  node.showModal();
  fireEvent.click(screen.getByText("提交"));
  expect(form).toHaveBeenCalledOnce();
  expect(screen.getByText("提交").closest("form")?.parentElement).toBe(node);
  fireEvent(node.querySelector("dialog")!, new Event("close"));
  node.dataset.suspended = "true";
  node.close();
  delete node.dataset.suspended;
  node.showModal();
  fireEvent(node, new Event("close"));
  expect(closed).not.toHaveBeenCalled();
  expect(exit).not.toHaveBeenCalled();
  node.close();
  expect(closed).toHaveBeenCalledOnce();
  expect(exit).toHaveBeenCalledOnce();
});

it("原生关闭受控子层时立即恢复父层，卸载后不再夺取焦点", () => {
  const trigger = createRef<HTMLButtonElement>();
  const child = createRef<HTMLDialogElement>();
  const heading = createRef<HTMLHeadingElement>();
  const body = createRef<HTMLDivElement>();
  const dismiss = vi.fn();
  const view = (show: boolean) => <>
    <Dialog open title="列表" onDismiss={vi.fn()}>
      <button ref={trigger}>编辑</button>
      <input aria-label="检索" />
    </Dialog>
    {show && <Dialog open ref={child} trigger={trigger.current} title="编辑仓库" onDismiss={dismiss}
      headingRef={heading} bodyRef={body} initialFocus={heading}><p>仓库名称</p></Dialog>}
  </>;
  const { rerender } = render(view(false));
  rerender(view(true));
  expect(heading.current).toHaveFocus();
  expect(body.current).toContainElement(screen.getByText("仓库名称"));
  child.current!.close();
  expect(trigger.current).toHaveFocus();
  expect(dismiss).not.toHaveBeenCalled();
  const input = screen.getByLabelText("检索");
  input.focus();
  rerender(view(false));
  expect(input).toHaveFocus();
});

it("父子层同时退出时不重新打开已经离开的父层", () => {
  const origin = createRef<HTMLButtonElement>();
  const trigger = createRef<HTMLButtonElement>();
  const view = (list: boolean, editing: boolean) => <>
    <button ref={origin}>设置</button>
    <Dialog title="仓库" open={list} trigger={origin.current} onDismiss={vi.fn()}>
      <button ref={trigger}>编辑</button>
    </Dialog>
    <Drawer title="编辑仓库" open={editing} trigger={trigger.current} onDismiss={vi.fn()} />
  </>;
  const { rerender } = render(view(false, false));
  rerender(view(true, false));
  rerender(view(true, true));
  expect(screen.getByRole("dialog", { name: "编辑仓库" })).toBeVisible();
  rerender(view(false, false));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(origin.current).toHaveFocus();
});

it("严格模式重新挂载时不会把挂载检查当成业务退出", () => {
  const closed = vi.fn();
  const exit = vi.fn();
  const { rerender } = render(<StrictMode><Dialog open title="仓库" onDismiss={vi.fn()}
    onClose={closed} onExitComplete={exit} /></StrictMode>);
  expect(screen.getByRole("dialog", { name: "仓库" })).toBeVisible();
  expect(closed).not.toHaveBeenCalled();
  expect(exit).not.toHaveBeenCalled();
  rerender(<StrictMode><Dialog open={false} title="仓库" onDismiss={vi.fn()} onClose={closed} onExitComplete={exit} /></StrictMode>);
  expect(closed).toHaveBeenCalledOnce();
  expect(exit).toHaveBeenCalledOnce();
});

it("浏览器不支持原生退场时，关闭过程阻止重复交互，重开保留输入与焦点", async () => {
  const field = createRef<HTMLInputElement>();
  const exit = vi.fn();
  const dismiss = vi.fn();
  const view = (open: boolean) => <Dialog title="导出" open={open} onDismiss={dismiss}
    initialFocus={field} onExitComplete={exit}>
    <input ref={field} aria-label="文件名" />
  </Dialog>;
  vi.stubGlobal("CSS", { ...globalThis.CSS, supports: () => false });
  try {
    const { rerender } = render(view(true));
    const node = screen.getByRole("dialog");
    const input = screen.getByLabelText("文件名");
    Object.defineProperty(node, "inert", { value: false, writable: true, configurable: true });
    let finish!: () => void;
    const first = new Promise<void>(done => { finish = done; });
    Object.defineProperty(node, "getAnimations", { value: vi.fn().mockReturnValue([])
      .mockReturnValueOnce([{ transitionProperty: "opacity", finished: first }]) });
    fireEvent.change(input, { target: { value: "本周汇总" } });
    rerender(view(false));
    expect(node).toHaveAttribute("open");
    expect(node.inert).toBe(true);
    expect(fireEvent.keyDown(input, { key: "Enter" })).toBe(false);
    expect(fireEvent(node, new Event("cancel", { cancelable: true }))).toBe(false);
    expect(dismiss).not.toHaveBeenCalled();
    input.blur();
    rerender(view(true));
    await act(async () => { finish(); });
    expect(exit).not.toHaveBeenCalled();
    expect(node.inert).toBe(false);
    expect(input).toHaveFocus();
    expect(input).toHaveValue("本周汇总");
    rerender(view(false));
    await waitFor(() => expect(exit).toHaveBeenCalledOnce());
    expect(node).not.toHaveAttribute("open");
    expect(node.inert).toBe(false);
  } finally {
    vi.unstubAllGlobals();
  }
});
