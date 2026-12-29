import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { pendingWrites } from "../../api/client";
import { directMemoryCandidate } from "../../api/directMemory";
import { directPath } from "../../api/directChats";
import type { DirectChat } from "../../api/types";
import { stubDialogMethods } from "../../test/dialog";
import { Chat } from "./Chat";

stubDialogMethods();

const chat: DirectChat = {
  id: "chat", title: "日程", bot_id: "calendar", bot_name: "留白", bot_avatar: { shape: "cloud", tint: "blue" },
  created_at: "2026-12-22T12:00:00Z", updated_at: "2026-12-22T12:00:00Z", unread: 0,
};
const path = directPath(chat.id);
const identity = { bot_id: chat.bot_id, chat_id: chat.id };
const before = { ...identity, preview_id: "proof", base_revision: "before" };

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
});

function open(respond: (path: string, init: RequestInit) => Response) {
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) =>
    init.method === "POST" ? respond(url, init) : Response.json({ items: [] }));
  render(<Chat direct={chat} path={path} messageRevision={0} visible members={[]} uploads={[]}
    onUpload={vi.fn()} onRemoveUpload={vi.fn()} onRetryUpload={vi.fn()} onDecision={vi.fn()} onOpenTask={vi.fn()} onSent={vi.fn()} />);
  return screen.getByRole("textbox", { name: "消息" });
}

async function send(input: HTMLElement, text: string) {
  fireEvent.change(input, { target: { value: text } });
  const button = screen.getByRole("button", { name: "发送" });
  await waitFor(() => expect(button).toBeEnabled());
  fireEvent.click(button);
}

it("私聊先核对保密范围和正文，断线后只用原请求核对，记忆不进入写入日志", async () => {
  const writes: { body: unknown; key: string | null }[] = [];
  const content = "请记住并保密：按周五归档";
  const input = open((url, init) => {
    if (url === path + "/memory/preview") return Response.json({ ...before, action: "add", private: true, content: "按周五归档" });
    expect(url).toBe(path + "/memory/actions");
    writes.push({ body: JSON.parse(String(init.body)), key: new Headers(init.headers).get("Idempotency-Key") });
    if (writes.length === 1) throw new Error("disconnect");
    return Response.json({ ...identity, preview_id: "proof", revision: "after", action: "add" });
  });
  await send(input, content);
  expect(await screen.findByRole("region", { name: "私聊记忆" })).toHaveTextContent("仅私聊可用");
  expect(writes).toHaveLength(0);
  fireEvent.click(screen.getByRole("button", { name: "保存记忆" }));
  fireEvent.click(await screen.findByRole("button", { name: "重试原请求" }));
  expect(await screen.findByText("已记住")).toBeVisible();
  expect(input).toHaveValue("");
  expect(writes).toHaveLength(2);
  expect(writes[0].body).toEqual({ content, base_revision: "before", preview_id: "proof" });
  expect(writes[0].key).toBeTruthy();
  expect(writes[1]).toEqual(writes[0]);
  expect(pendingWrites()).toEqual([]);
  expect(JSON.stringify(localStorage)).not.toContain("按周五归档");
});

it("多条匹配要明确选择，修改草稿会阻止旧预览执行", async () => {
  const input = open(url => {
    expect(url).toBe(path + "/memory/preview");
    return Response.json({ ...before, action: "remove", matches: [
      { id: "x", content: "周报只看摘要" }, { id: "y", content: "周报仅发本人", private: true },
    ] });
  });
  await send(input, "忘记周报");
  expect(await screen.findByText("请选择要操作的记忆")).toBeVisible();
  expect(screen.queryByRole("button", { name: "确认忘掉" })).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole("radio", { name: /周报仅发本人/ }));
  expect(screen.getByRole("button", { name: "确认忘掉" })).toBeEnabled();
  fireEvent.change(input, { target: { value: "换一个要求" } });
  expect(screen.queryByRole("button", { name: "确认忘掉" })).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "取消" }));
  expect(input).toHaveValue("换一个要求");
});

it("回查只渲染本次返回的资料，旧条目只显示隐藏数量", async () => {
  const input = open(url => {
    expect(url).toBe(path + "/memory/preview");
    return Response.json({ ...identity, action: "references", reply_id: "reply", hidden: 2,
      references: [{ kind: "memory", item_id: "x", revision: "r1", content: "需要作者和页码" }] });
  });
  await send(input, "你这次调用了哪些记忆？");
  const card = await screen.findByRole("region", { name: "本轮记忆来源" });
  expect(card).toHaveTextContent("MEMORY.md · 需要作者和页码");
  expect(card).toHaveTextContent("2 条参考已变更");
  expect(input).toHaveValue("");
  expect(pendingWrites()).toEqual([]);
});

it("跨私聊预览不会显示内容，原文仍可编辑", async () => {
  const input = open(() => Response.json({ ...before, chat_id: "other", action: "add", content: "跨聊内容" }));
  await send(input, "记住我爱喝咖啡");
  expect(await screen.findByText(/记忆预览与当前私聊不符/)).toBeVisible();
  expect(screen.queryByText("跨聊内容")).not.toBeInTheDocument();
  expect(input).toHaveValue("记住我爱喝咖啡");
});

it("引用、附件和回复不能发起记忆变更，允许指定回复的来源查询", () => {
  expect(directMemoryCandidate({ content: "“忘记周报”" })).toBe(false);
  expect(directMemoryCandidate({ content: "记住周报", attachment_ids: ["file"] })).toBe(false);
  expect(directMemoryCandidate({ content: "忘掉周报", reply_to_message_id: "bot-reply" })).toBe(false);
  expect(directMemoryCandidate({ content: "忘掉关于周报的记忆", reply_to_message_id: "bot-reply" })).toBe(false);
  expect(directMemoryCandidate({ content: "你这次调用了哪些记忆", reply_to_message_id: "bot-reply" })).toBe(true);
});

it("已有条目标成保密时展示原文和可用范围，回执必须对应已选条目", async () => {
  const content = "把记忆里的周报设为保密";
  const input = open((url, init) => {
    if (url === path + "/memory/preview") return Response.json({
      ...before, action: "protect", private: true, matches: [{ id: "item", content: "周报先审核" }],
    });
    expect(JSON.parse(String(init.body))).toEqual({ id: "item", preview_id: "proof", base_revision: "before", content });
    return Response.json({ ...identity, action: "protect", revision: "after", preview_id: "proof", id: "wrong" });
  });
  await send(input, content);
  const preview = await screen.findByRole("region", { name: "私聊记忆" });
  expect(preview).toHaveTextContent("将记忆设为保密");
  expect(preview).toHaveTextContent("周报先审核");
  expect(preview).toHaveTextContent("仅私聊可用");
  fireEvent.click(screen.getByRole("button", { name: "保存记忆" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("尚未核对记忆变更");
  expect(input).toHaveValue(content);
  expect(screen.queryByText("已设为保密")).not.toBeInTheDocument();
});
