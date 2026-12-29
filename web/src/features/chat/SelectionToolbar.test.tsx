import { fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { Chat } from "./Chat";

function chat(visible = true) {
  return <Chat channelName="导出" path="/api/v1/projects/p1/channels/c1" messageRevision={0} visible={visible}
    members={[]} uploads={[]} onUpload={vi.fn()} onRemoveUpload={vi.fn()} onRetryUpload={vi.fn()}
    onDecision={vi.fn()} onOpenTask={vi.fn()} onSent={vi.fn()} />;
}

async function openChat() {
  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal("navigator", { clipboard: { writeText } });
  const items = ["起点甲\n乙终点", "另一条消息"].map((content, index) => ({
    id: "m" + index, sequence: index + 1, project_id: "p1", channel_id: "c1", sender_id: "local-user",
    source_kind: "local_user_chat", created_at: "2026-12-02T10:00:00Z", content,
  }));
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ items, next_cursor: "" })));
  const view = render(chat());
  const paragraph = await screen.findByText("起点甲 乙终点");
  const other = screen.getByText("另一条消息");
  function select(end = paragraph) {
    const range = document.createRange();
    range.setStart(paragraph.firstChild!, 2);
    range.setEnd(end.firstChild!, 5);
    range.getBoundingClientRect = () => new DOMRect(100, 120, 80, 30);
    window.getSelection()!.removeAllRanges();
    window.getSelection()!.addRange(range);
  }
  return { ...view, writeText, paragraph, other, select };
}

afterEach(() => {
  window.getSelection()!.removeAllRanges();
  vi.unstubAllGlobals();
  localStorage.clear();
});

it("复制选区或逐行引用，不改草稿或复制整条消息", async () => {
  const { writeText, paragraph, select } = await openChat();
  const draft = screen.getByRole("textbox", { name: "消息" });
  fireEvent.change(draft, { target: { value: "保留我的草稿" } });
  select();
  fireEvent.pointerUp(paragraph, { pointerType: "mouse", button: 0 });
  fireEvent.click(screen.getByRole("button", { name: "复制选文" }));
  expect(writeText).toHaveBeenCalledExactlyOnceWith("甲\n乙");
  expect(screen.queryByRole("toolbar")).toBeNull();
  const feedback = await screen.findByText("消息已复制");
  expect(feedback).toHaveAttribute("role", "status");
  expect(feedback.closest("[data-message]")).toBeNull();
  select();
  fireEvent.keyUp(paragraph, { key: "ArrowRight", shiftKey: true });
  fireEvent.keyDown(paragraph, { key: "Tab" });
  expect(screen.getByRole("button", { name: "复制选文" })).toHaveFocus();
  fireEvent.keyDown(document.activeElement!, { key: "ArrowRight" });
  const quote = screen.getByRole("button", { name: "复制为引用" });
  expect(quote).toHaveFocus();
  fireEvent.click(quote);
  expect(writeText).toHaveBeenNthCalledWith(2, "> 甲\n> 乙");
  expect(draft).toHaveValue("保留我的草稿");
  expect(screen.getByRole("region", { name: "消息时间线" })).toHaveFocus();
  await screen.findByText("消息已复制");
});

it("选文复制失败不占用消息操作行，整条复制仍在原消息反馈", async () => {
  const { writeText, paragraph, select } = await openChat();
  writeText.mockRejectedValueOnce(new Error("复制失败"));
  select();
  fireEvent.pointerUp(paragraph, { pointerType: "mouse", button: 0 });
  fireEvent.click(screen.getByRole("button", { name: "复制选文" }));
  const failure = await screen.findByText("复制失败，重试");
  expect(failure.closest("[data-message]")).toBeNull();
  fireEvent.click(screen.getAllByRole("button", { name: "复制消息" })[0]);
  expect(writeText).toHaveBeenLastCalledWith("起点甲\n乙终点");
  const feedback = await screen.findByText("消息已复制");
  expect(feedback.closest("[data-message]")).toBe(paragraph.closest("[data-message]"));
  expect(failure).not.toBeInTheDocument();
});

it("跨消息选区和触摸操作保留系统菜单，滚动、取消选择和离开聊天收起工具条", async () => {
  const { select, paragraph, other, rerender } = await openChat();
  const toolbar = () => screen.queryByRole("toolbar", { name: "选文操作" });
  const release = () => fireEvent.pointerUp(paragraph, { pointerType: "mouse", button: 0 });
  select(other);
  release();
  expect(toolbar()).toBeNull();
  select();
  fireEvent.pointerUp(paragraph, { pointerType: "touch" });
  expect(toolbar()).toBeNull();
  release();
  expect(toolbar()).toBeVisible();
  fireEvent.scroll(screen.getByRole("region", { name: "消息时间线" }));
  expect(toolbar()).toBeNull();
  release();
  fireEvent.keyDown(paragraph, { key: "Escape" });
  expect(toolbar()).toBeNull();
  release();
  expect(toolbar()).toBeVisible();
  window.getSelection()!.removeAllRanges();
  fireEvent(document, new Event("selectionchange"));
  expect(toolbar()).toBeNull();
  select();
  release();
  expect(toolbar()).toBeVisible();
  rerender(chat(false));
  expect(toolbar()).toBeNull();
});
