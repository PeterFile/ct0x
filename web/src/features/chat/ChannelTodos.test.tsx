import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { ChannelTodos } from "./ChannelTodos";

afterEach(() => vi.unstubAllGlobals());

it("按需打开频道待办，关联项显示子区真实状态", async () => {
  const open = vi.fn();
  const load = vi.fn(async () => Response.json({ items: [
    { id: "a", title: "记下新想法", done: false },
    { id: "b", title: "整理旧文档", task_id: "task", status: "failed", done: false },
  ] }));
  vi.stubGlobal("fetch", load);
  render(<ChannelTodos path="/channels/a" revision={1} onOpenTask={open} />);
  expect(load).not.toHaveBeenCalled();
  fireEvent.click(screen.getByText("频道待办"));
  expect(await screen.findByText("记下新想法")).toBeVisible();
  expect(screen.getByText("2")).toBeVisible();
  expect(screen.getByText("待办")).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: /整理旧文档.*失败/ }));
  expect(open).toHaveBeenCalledWith("task");
});
