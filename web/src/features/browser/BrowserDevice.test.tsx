import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { DirectChat } from "../../api/types";
import { restoreLocale, setLocale } from "../../i18n";
import { stubDialogMethods } from "../../test/dialog";
import { BrowserSettings, BrowserShare } from "./BrowserDevice";

stubDialogMethods();
const chat: DirectChat = {
  id: "chat-a", title: "库存核对", bot_id: "bot-a", bot_name: "甲", bot_avatar: { shape: "", tint: "" },
  created_at: "", updated_at: "", unread: 0,
};
const button = (name: string) => screen.getByRole("button", { name });
const ready = () => Response.json({ running: true, model: "Codex · test", target: "bound" });

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
  restoreLocale();
});

it("本机设备启动、撤销、停止和语言切换", async () => {
  const actions: string[] = [];
  vi.stubGlobal("fetch", vi.fn(async (_: string, init: RequestInit) => {
    const { action } = JSON.parse(String(init.body));
    actions.push(action);
    return Response.json({ running: action === "start" || action === "revoke" });
  }));
  render(<BrowserSettings />);
  await screen.findByText("已停止");
  fireEvent.click(button("启动浏览器"));
  await screen.findByText("已启动");
  fireEvent.click(button("撤销待发送授权"));
  await screen.findByText(/已撤销待发送的分享/);
  await act(async () => { await setLocale("en-US"); });
  fireEvent.click(button("Stop browser"));
  await screen.findByText("Stopped");
  expect(actions).toEqual(["status", "start", "revoke", "stop"]);
});

it("只把原私聊身份和问题发给主机，不把预览文本写入草稿", async () => {
  const sent = vi.fn();
  const fetch = vi.fn(async (path: string, init: RequestInit) => {
    if (path.endsWith("/browser-device")) return ready();
    return Response.json({ message: { id: "m1", sequence: 1, direct_chat_id: chat.id, project_id: "", sender_id: "user",
      source_kind: "local_user_chat", content: JSON.parse(String(init.body)).content }, deliveries: [] });
  });
  vi.stubGlobal("fetch", fetch);
  render(<BrowserShare chat={chat} disabled={false} onSent={sent} />);
  fireEvent.click(button("分享网页"));
  await screen.findByText(/Codex · test/);
  expect(screen.getByRole("dialog")).toHaveTextContent(/配对设备/);
  expect(screen.getByRole("dialog")).toHaveTextContent("模型只会收到 Bot 名称、本轮问题和选区");
  expect(screen.getByRole("dialog")).toHaveTextContent("不会分享历史、记忆、技能或项目文件");
  expect(button("发起主机确认")).toBeDisabled();
  fireEvent.change(screen.getByRole("textbox"), { target: { value: "核对库存" } });
  fireEvent.click(button("发起主机确认"));
  await waitFor(() => expect(sent).toHaveBeenCalledOnce());
  expect(fetch.mock.calls[1][0]).toBe("/api/v1/direct-chats/chat-a/browser-messages");
  expect(JSON.parse(String(fetch.mock.calls[1][1].body))).toEqual({ content: "核对库存", bot_id: "bot-a", target: "bound" });
  expect(localStorage.getItem("aw:v1:writes")).toBeNull();
});

it("缺少执行隔离时不能发起确认", async () => {
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ running: true, reason: "此执行器不能隔离" })));
  render(<BrowserShare chat={chat} disabled={false} onSent={vi.fn()} />);
  fireEvent.click(button("分享网页"));
  expect(await screen.findByRole("alert")).toHaveTextContent("此执行器不能隔离");
  expect(screen.queryByRole("button", { name: "发起主机确认" })).not.toBeInTheDocument();
});

it("回执丢失时不再发送", async () => {
  const fetch = vi.fn(async (path: string) => {
    if (path.endsWith("/browser-device")) return ready();
    throw Error();
  });
  vi.stubGlobal("fetch", fetch);
  const sent = vi.fn();
  render(<BrowserShare chat={chat} disabled={false} onSent={sent} />);
  fireEvent.click(button("分享网页"));
  await screen.findByText(/Codex · test/);
  fireEvent.change(screen.getByRole("textbox"), { target: { value: "核对库存" } });
  fireEvent.click(button("发起主机确认"));
  expect(await screen.findByRole("alert")).toHaveTextContent(/勿重复提交/);
  expect(button("发起主机确认")).toBeDisabled();
  expect(sent).not.toHaveBeenCalled();
  expect(fetch).toHaveBeenCalledTimes(2);
});
