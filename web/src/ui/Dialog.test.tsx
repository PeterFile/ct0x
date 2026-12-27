import { createRef } from "react";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { stubDialogMethods } from "../test/dialog";
import { Dialog } from "./Dialog";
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
