import { useState } from "react";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { deferredDialog } from "./deferredView";

function panel(load: () => Promise<{ default: typeof Example }>, options?: { showPending?: boolean }) {
  const View = deferredDialog("差异", load, options);
  const submit = vi.fn();
  function Panel({ revision }: { revision: number }) {
    const [open, setOpen] = useState(false);
    return <form onSubmit={submit}>
      <input aria-label="聊天草稿" />
      <button type="button" onClick={() => setOpen(true)}>查看</button>
      {open && <View revision={revision} onClose={() => setOpen(false)} />}
    </form>;
  }
  const view = render(<Panel revision={1} />);
  const trigger = screen.getByRole("button", { name: "查看" });
  function show() {
    trigger.focus();
    fireEvent.click(trigger);
  }
  return { show, trigger, submit, advance: () => view.rerender(<Panel revision={2} />), unmount: view.unmount };
}

function Example({ revision, onClose }: { revision: number; onClose: () => void }) {
  return <dialog open>版本 {revision}<button type="button" onClick={onClose}>关闭</button></dialog>;
}

it("失败后只在原位置重试，使用最新上下文，不提交外层表单", async () => {
  const load = vi.fn().mockRejectedValueOnce(new Error("private URL")).mockResolvedValue({ default: Example });
  const { show, trigger, advance, submit } = panel(load);
  fireEvent.change(screen.getByLabelText("聊天草稿"), { target: { value: "继续讨论" } });
  show();
  expect(screen.getByRole("status")).toHaveTextContent("正在打开差异");
  const error = await screen.findByRole("alert");
  expect(error).toHaveFocus();
  expect(error).toHaveTextContent("差异载入失败");
  expect(error).not.toHaveTextContent("private URL");
  advance();
  expect(load).toHaveBeenCalledOnce();
  fireEvent.click(screen.getByRole("button", { name: "重新载入" }));
  expect(trigger).toHaveFocus();
  expect(await screen.findByRole("dialog")).toHaveTextContent("版本 2");
  expect(screen.getByLabelText("聊天草稿")).toHaveValue("继续讨论");
  fireEvent.click(screen.getByRole("button", { name: "关闭" }));
  show();
  expect(screen.getByRole("dialog")).toHaveTextContent("版本 2");
  expect(load).toHaveBeenCalledTimes(2);
  expect(submit).not.toHaveBeenCalled();
});

it("取消载入后不迟到打开，再次进入可复用已到达的模块", async () => {
  let resolve!: (module: { default: typeof Example }) => void;
  const pending = new Promise<{ default: typeof Example }>(finish => { resolve = finish; });
  const load = vi.fn(() => pending);
  const { show, trigger, submit } = panel(load);
  show();
  fireEvent.click(screen.getByRole("button", { name: "取消" }));
  expect(trigger).toHaveFocus();
  await act(async () => resolve({ default: Example }));
  expect(screen.queryByRole("dialog")).toBeNull();
  show();
  expect(screen.getByRole("dialog")).toBeVisible();
  expect(load).toHaveBeenCalledOnce();
  expect(submit).not.toHaveBeenCalled();
});

it("等待模块时在入口按 Esc 可以取消，组合输入和其他控件上的按键不会误关", async () => {
  let resolve!: (module: { default: typeof Example }) => void;
  const pending = new Promise<{ default: typeof Example }>(finish => { resolve = finish; });
  const { show, trigger, submit } = panel(() => pending);
  show();
  fireEvent.keyDown(trigger, { key: "Escape", isComposing: true });
  fireEvent.keyDown(trigger, { key: "Escape", keyCode: 229 });
  const input = screen.getByLabelText("聊天草稿");
  input.focus();
  fireEvent.keyDown(input, { key: "Escape" });
  expect(screen.getByRole("status")).toBeVisible();
  trigger.focus();
  fireEvent.keyDown(trigger, { key: "Escape" });
  expect(screen.queryByRole("status")).toBeNull();
  expect(trigger).toHaveFocus();
  await act(async () => resolve({ default: Example }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(submit).not.toHaveBeenCalled();
});

it("用户转向其他内容后失败不抢焦点，在错误处按 Esc 可关闭并还焦", async () => {
  const load = vi.fn().mockRejectedValue(new Error("offline"));
  const { show, trigger } = panel(load);
  show();
  const text = screen.getByLabelText("聊天草稿");
  text.focus();
  const error = await screen.findByRole("alert");
  expect(text).toHaveFocus();
  error.focus();
  fireEvent.keyDown(error, { key: "Escape", isComposing: true });
  expect(error).toBeVisible();
  fireEvent.keyDown(error, { key: "Escape" });
  expect(screen.queryByRole("alert")).toBeNull();
  expect(trigger).toHaveFocus();
  expect(load).toHaveBeenCalledOnce();
});

it("关闭等待提示时不显示载入状态，按 Esc 可取消，失败时仍显示错误与重试", async () => {
  let resolve!: (module: { default: typeof Example }) => void;
  const pending = new Promise<{ default: typeof Example }>(finish => { resolve = finish; });
  const waiting = panel(() => pending, { showPending: false });
  waiting.show();
  expect(screen.queryByRole("status")).toBeNull();
  expect(screen.queryByText(/正在打开/)).toBeNull();
  fireEvent.keyDown(waiting.trigger, { key: "Escape", isComposing: true });
  fireEvent.keyDown(waiting.trigger, { key: "Escape", keyCode: 229 });
  fireEvent.keyDown(waiting.trigger, { key: "Escape" });
  await act(async () => resolve({ default: Example }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(waiting.trigger).toHaveFocus();
  expect(waiting.submit).not.toHaveBeenCalled();
  waiting.unmount();

  const load = vi.fn().mockRejectedValueOnce(new Error("offline")).mockResolvedValue({ default: Example });
  const failed = panel(load, { showPending: false });
  failed.show();
  expect(screen.queryByRole("status")).toBeNull();
  expect(screen.queryByText(/正在打开/)).toBeNull();
  const error = await screen.findByRole("alert");
  expect(error).toHaveFocus();
  expect(error).toHaveTextContent("差异载入失败");
  fireEvent.click(screen.getByRole("button", { name: "重新载入" }));
  expect(await screen.findByRole("dialog")).toHaveTextContent("版本 1");
  expect(screen.queryByRole("alert")).toBeNull();
  expect(load).toHaveBeenCalledTimes(2);
});
