import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { pendingWrites, readLocal, request, writeLocal, type Write } from "../../api/client";
import { restoreClientState } from "../../api/clientState";
import { appendDraftAttachment, draftStorageKey } from "../chat/draft";
import { RemoteWrites } from "./RemoteWrites";

vi.hoisted(() => document.head.insertAdjacentHTML("beforeend", '<meta name="ct0x-client" content="1">'));

const journal = "aw:v1:writes";
const scope = { project_id: "p", channel_id: "c" };
const channel = "/api/v1/projects/p/channels/c";
const message = { path: channel + "/messages", key: "original", method: "POST", body: { content: "这次只发一遍" } } as const;
const receipt = { message: { ...scope, ...message.body, id: "m", sender_id: "user", source_kind: "local_user_chat", sequence: 42 } };
const draft = "aw:v1:draft:" + channel;
const host = vi.fn<typeof fetch>();

beforeEach(async () => {
  host.mockReset();
  vi.stubGlobal("fetch", (url: string, options?: RequestInit) =>
    url === "/_client/state" ? Promise.resolve(options?.method === "PUT" ? new Response(null, { status: 204 }) : Response.json({}))
      : host(url, options));
  await restoreClientState();
  await writeLocal(journal, []);
  await writeLocal(draft, { ...message.body, recipients: [] });
});

afterEach(() => vi.unstubAllGlobals());

it("上游提交后丢响应，重连仅用原键核对，清除匹配的待核记录与草稿", async () => {
  host.mockRejectedValueOnce(new Error("断线")).mockResolvedValueOnce(Response.json(receipt));
  await expect(request(message.path, message)).rejects.toThrow(/结果未知/);
  const view = render(<RemoteWrites online={false} />);
  expect(screen.getByText(/写入待确认/)).toBeVisible();
  expect(host).toHaveBeenCalledTimes(1);
  const confirmed = vi.fn();
  window.addEventListener("aw:remote-confirmed", confirmed, { once: true });
  view.rerender(<RemoteWrites online />);
  await waitFor(() => expect(confirmed).toHaveBeenCalledTimes(1));
  expect(confirmed.mock.calls[0][0].detail).toEqual({ write: message, result: receipt });
  expect(host.mock.calls.map(([url]) => url)).toEqual([message.path, message.path + "/receipt"]);
  expect(host).toHaveBeenLastCalledWith(message.path + "/receipt", expect.objectContaining({
    method: "POST", body: JSON.stringify(message.body), headers: expect.objectContaining({ "Idempotency-Key": message.key }),
  }));
  expect(pendingWrites()).toEqual([]);
  expect(readLocal(draft, null)).toBeNull();
  expect(screen.queryByText(/写入待确认/)).toBeNull();
});

it("核对失败、冲突、已删除、状态非 200 或回执错位时保留原记录，主动核对也不重发", async () => {
  await writeLocal(journal, [message]);
  const newer = { content: "编辑中的下一条", recipients: [] };
  await writeLocal(draft, newer);
  host.mockRejectedValueOnce(new Error("主机离线"))
    .mockResolvedValueOnce(Response.json({}, { status: 409 }))
    .mockResolvedValueOnce(Response.json({}, { status: 404 }))
    .mockResolvedValueOnce(Response.json(receipt, { status: 201 }))
    .mockResolvedValueOnce(Response.json({ message: { ...receipt.message, channel_id: "wrong" } }))
    .mockResolvedValueOnce(Response.json(receipt));
  render(<RemoteWrites online />);
  for (let i = 1; i <= 5; i++) {
    await waitFor(() => expect(host).toHaveBeenCalledTimes(i));
    await waitFor(() => expect(screen.getByRole("button", { name: "核对结果" })).toBeEnabled());
    expect(pendingWrites()).toEqual([message]);
    fireEvent.click(screen.getByRole("button", { name: "核对结果" }));
  }
  await waitFor(() => expect(pendingWrites()).toEqual([]));
  expect(host.mock.calls.map(([url]) => url)).toEqual(Array(6).fill(message.path + "/receipt"));
  expect(readLocal(draft, null)).toEqual(newer);
});

it("断开时中止核对，迟到成功回执不能清除被替换的原键", async () => {
  let finish!: (response: Response) => void;
  host.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
  await writeLocal(journal, [message]);
  const view = render(<RemoteWrites online />);
  await waitFor(() => expect(host).toHaveBeenCalledTimes(1));
  const next = { ...message, body: { content: "另一条" } };
  await writeLocal(journal, [next]);
  view.rerender(<RemoteWrites online={false} />);
  expect(host.mock.calls[0][1]?.signal?.aborted).toBe(true);
  await act(async () => finish(Response.json(receipt)));
  expect(pendingWrites()).toEqual([next]);
  expect(readLocal(draft, null)).not.toBeNull();
});

it("仅查询已开放的远程 JSON 操作，保留不支持的请求和查询参数", async () => {
  const pin = { path: "/api/v1/conversations/pin", method: "PUT", key: "pin", body: { ...scope, pinned: true } };
  const others = [
    { ...message, key: "upload", path: channel + "/attachments?name=example" },
    { ...message, key: "other", path: "/api/v1/remote" },
    { ...message, key: "invalid", path: "/api/v1/projects/../channels/c/messages" },
    { ...message, key: "write", path: channel + "/messages/receipt" },
    { ...pin, key: "wrong", method: "POST" },
  ];
  await writeLocal(journal, [...others, pin, { ...message, path: message.path + "?limit=1" }]);
  host.mockImplementation(async url => Response.json(String(url).startsWith(pin.path) ? pin.body : receipt));
  render(<RemoteWrites online />);
  await waitFor(() => expect(pendingWrites()).toEqual(others));
  expect(host.mock.calls.map(([url]) => url)).toEqual([pin.path + "/receipt", message.path + "/receipt?limit=1"]);
  expect(host.mock.calls[0][1]?.method).toBe("POST");
});

it("逐笔比对任务、私聊、收件箱与审批，错配的选项、目标和读位不得清账", async () => {
  const task = channel + "/tasks/t";
  const direct = "/api/v1/direct-chats/d/messages";
  const decisions = "/api/v1/me/decisions/q/answer";
  const inbox = "/api/v1/me/inbox/read";
  const valid = new Map<string, unknown>([
    [task + "/pause", { ...scope, id: "t", status: "open", pause_state: "paused" }],
    [task + "/attempts", { ...scope, id: "a", task_id: "t", state: "starting" }],
    [direct, { message: { ...message.body, id: "m", direct_chat_id: "d", sender_id: "user", source_kind: "local_user_chat", sequence: 1 } }],
    [decisions, { ...scope, id: "q", version: 1, status: "answered", answer_id: "a", answer_message_id: "m", answer_option_index: 0,
      question: { permission: true, options: [{ effect: "deny_once" }, { effect: "allow_once" }] } }],
    [inbox, 1],
  ]);
  const invalid = new Map<string, unknown>([
    [task + "/pause", { ...scope, id: "t", status: "open" }],
    [task + "/attempts", { ...scope, id: "a", task_id: "other", state: "starting" }],
    [direct, receipt],
    [decisions, { ...(valid.get(decisions) as object), answer_option_index: 1 }],
    [inbox, 2],
  ]);
  const writes: Write[] = Array.from(valid.keys(), (path, i) => ({
    path, key: "k" + i, method: "POST", body: path === decisions ? { version: 1, permission: "deny_once" } :
      path === inbox ? { channels: [{ ...scope, through_message_id: "last" }] } : path === direct ? message.body : {},
  }));
  await writeLocal(journal, writes);
  let responses = invalid;
  host.mockImplementation(async url => Response.json(responses.get(String(url).slice(0, -"/receipt".length))));
  render(<RemoteWrites online />);
  await waitFor(() => expect(host).toHaveBeenCalledTimes(writes.length));
  await waitFor(() => expect(screen.getByRole("button", { name: "核对结果" })).toBeEnabled());
  expect(pendingWrites()).toEqual(writes);
  responses = valid;
  fireEvent.click(screen.getByRole("button", { name: "核对结果" }));
  await waitFor(() => expect(pendingWrites()).toEqual([]));
  expect(host).toHaveBeenCalledTimes(2 * writes.length);
});

it("频道答复先核对原消息与范围，重启核对只发送原请求正文", async () => {
  const path = "/api/v1/me/decisions/choice/answer";
  const input = { method: "POST", key: "answer", body: { version: 3, option_index: 0 },
    channelOrigin: { ...scope, subarea_id: "t", message_id: "source" } } as const;
  const result = { ...scope, subarea_id: "t", id: "choice", version: 3, status: "answered", answer_option_index: 0,
    answer_id: "answer", answer_message_id: "reply", source_message_id: "source" };
  host.mockResolvedValueOnce(Response.json({ ...result, source_message_id: "other" }))
    .mockResolvedValueOnce(Response.json({ ...result, subarea_id: "other" }))
    .mockResolvedValueOnce(Response.json(result));
  await expect(request(path, input)).rejects.toThrow(/回执/);
  render(<RemoteWrites online />);
  await waitFor(() => expect(screen.getByRole("button", { name: "核对结果" })).toBeEnabled());
  expect(pendingWrites()).toEqual([{ ...input, path }]);
  fireEvent.click(screen.getByRole("button", { name: "核对结果" }));
  await waitFor(() => expect(pendingWrites()).toEqual([]));
  expect(host.mock.calls.map(([url]) => url)).toEqual([path, path + "/receipt", path + "/receipt"]);
  for (const [, init] of host.mock.calls) expect(JSON.parse(String(init?.body))).toEqual(input.body);
});

it("同一连接收到旧回执时保留同键已变更的记录", async () => {
  let finish!: (response: Response) => void;
  host.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
  await writeLocal(journal, [message]);
  render(<RemoteWrites online />);
  await waitFor(() => expect(host).toHaveBeenCalledTimes(1));
  const next = { ...message, path: "/api/v1/direct-chats/other/messages" };
  await writeLocal(journal, [next]);
  await act(async () => finish(Response.json(receipt)));
  await waitFor(() => expect(screen.getByRole("button", { name: "核对结果" })).toBeEnabled());
  expect(host.mock.calls[0][1]?.signal?.aborted).toBe(false);
  expect(pendingWrites()).toEqual([next]);
  expect(readLocal(draft, null)).not.toBeNull();
});

it("实时连接未断时也在写失败后自动查一次，不抢在仍发送的命令前核对", async () => {
  let drop!: () => void;
  host.mockImplementationOnce(() => new Promise((_, reject) => { drop = () => reject(new Error("响应中断")); }))
    .mockResolvedValueOnce(Response.json(receipt));
  render(<RemoteWrites online />);
  const sent = request(message.path, message);
  await waitFor(() => expect(host).toHaveBeenCalledTimes(1));
  expect(screen.queryByText(/写入待确认/)).toBeNull();
  await act(async () => {
    drop();
    await expect(sent).rejects.toThrow(/结果未知/);
  });
  await waitFor(() => expect(pendingWrites()).toEqual([]));
  expect(host.mock.calls.map(([url]) => url)).toEqual([message.path, message.path + "/receipt"]);
});

it("团队主会话丢响应后只向原主机查原键，身份或 Bot 不符时保留原请求", async () => {
  const write = { path: "/api/v1/bots/assistant/primary-chat", method: "POST", key: "original", body: { team_host_id: "team-a" } } as const;
  const chat = { id: "main", bot_id: "assistant", team_host_id: "team-a" };
  host.mockRejectedValueOnce(new Error("断线"))
    .mockResolvedValueOnce(Response.json({ ...chat, team_host_id: "team-b" }))
    .mockResolvedValueOnce(Response.json({ ...chat, bot_id: "other" }))
    .mockResolvedValueOnce(Response.json(chat));
  await expect(request(write.path, write)).rejects.toThrow(/结果未知/);
  const view = render(<RemoteWrites online teamHostID="team-b" />);
  expect(host).toHaveBeenCalledTimes(1);
  expect(pendingWrites()).toEqual([write]);
  view.rerender(<RemoteWrites online teamHostID="team-a" />);
  for (const calls of [2, 3]) {
    await waitFor(() => expect(host).toHaveBeenCalledTimes(calls));
    const retry = await screen.findByRole("button", { name: "核对结果" });
    expect(pendingWrites()).toEqual([write]);
    fireEvent.click(retry);
  }
  await waitFor(() => expect(pendingWrites()).toEqual([]));
  expect(host.mock.calls.map(([url]) => url)).toEqual([write.path, ...Array(3).fill(write.path + "/receipt")]);
  expect(host).toHaveBeenLastCalledWith(write.path + "/receipt", expect.objectContaining({
    method: "POST", body: JSON.stringify(write.body), headers: expect.objectContaining({ "Idempotency-Key": write.key }),
  }));
});

it("主会话及分支回执带查询串时也不发给其他团队", async () => {
  const writes = [
    { path: "/api/v1/bots/assistant/primary-chat?limit=1", method: "POST", key: "p", body: { team_host_id: "team-a" } },
    { path: "/api/v1/direct-chats/branches?limit=1", method: "POST", key: "b",
      body: { team_host_id: "team-a", bot_id: "assistant", source: { direct_chat_id: "chat", message_id: "message" } } },
  ];
  await writeLocal(journal, writes);
  host.mockImplementation(async () => Response.json({}, { status: 400 }));
  const view = render(<RemoteWrites online teamHostID="team-b" />);
  expect(host).not.toHaveBeenCalled();
  expect(pendingWrites()).toEqual(writes);
  view.rerender(<RemoteWrites online teamHostID="team-a" />);
  await waitFor(() => expect(host).toHaveBeenCalledTimes(2));
  expect(host.mock.calls.map(([url]) => url)).toEqual([
    "/api/v1/bots/assistant/primary-chat/receipt?limit=1", "/api/v1/direct-chats/branches/receipt?limit=1",
  ]);
  expect(pendingWrites()).toEqual(writes);
});

const bots = ["小林", "小周"].map((name, i) => ({ bot_id: "b" + i, name, team_host_id: "team-a", public_role: "核对" }));
const group = { group_name: "选题会", bots };
const creation = { ...group, ...scope };
const join = { ...scope, group_name: "", bots: [bots[0]], member_id: "new" };
const sent = { ...receipt, team_host_id: "team-a", message: { ...receipt.message, recipient_member_ids: ["a", "b"] } };

it.each([
  { path: "/api/v1/bot-groups", body: group, success: creation, wrong: { ...creation, bots: bots.slice(1) } },
  { path: "/api/v1/bot-groups", body: group, success: creation, wrong: { ...creation, bots: bots.map(b => ({ ...b, public_role: "已改" })) } },
  { path: channel + "/bot-group/members", body: bots[0], success: join, wrong: { ...join, channel_id: "other" } },
  { path: channel + "/bot-group/members", body: bots[0], success: join, wrong: { ...join, bots: [bots[1]] } },
  { path: message.path, body: { ...message.body, recipient_member_ids: ["a", "b"], team_host_id: "team-a" },
    success: sent, wrong: { ...sent, message: { ...sent.message, recipient_member_ids: ["b"] } } },
])("团队群聊丢响应后仅原主机可确认，错位回执不能清账 $path", async ({ path, body, success, wrong }) => {
  const write = { path, method: "POST", key: "team-write", body } as const;
  host.mockRejectedValueOnce(new Error("断线")).mockResolvedValueOnce(Response.json(wrong)).mockResolvedValueOnce(Response.json(success));
  await expect(request(path, write)).rejects.toThrow(/结果未知/);
  const view = render(<RemoteWrites online teamHostID="team-b" />);
  expect(host).toHaveBeenCalledTimes(1);
  expect(pendingWrites()).toEqual([write]);
  view.rerender(<RemoteWrites online teamHostID="team-a" />);
  await waitFor(() => expect(host).toHaveBeenCalledTimes(2));
  const retry = await screen.findByRole("button", { name: "核对结果" });
  expect(pendingWrites()).toEqual([write]);
  fireEvent.click(retry);
  await waitFor(() => expect(pendingWrites()).toEqual([]));
  expect(host.mock.calls.map(([url]) => url)).toEqual([path, path + "/receipt", path + "/receipt"]);
  expect(host).toHaveBeenLastCalledWith(path + "/receipt", expect.objectContaining({
    method: "POST", body: JSON.stringify(body), headers: expect.objectContaining({ "Idempotency-Key": write.key }),
  }));
});

it("团队群的附件消息丢响应，原主机回执只清除同一主机同一附件草稿", async () => {
  const content = "[资料.txt](" + channel + "/attachments/file/content)";
  const body = { content, attachment_ids: ["file"], team_host_id: "team-a" };
  appendDraftAttachment(channel, { id: "file", markdown: content }, "team-a");
  const write = { ...message, body };
  host.mockRejectedValueOnce(new Error("断线")).mockResolvedValueOnce(Response.json({
    team_host_id: "team-a", message: { ...receipt.message, content },
  }));
  await expect(request(write.path, write)).rejects.toThrow(/结果未知/);
  const key = draftStorageKey(channel, "team-a");
  const view = render(<RemoteWrites online teamHostID="team-b" />);
  expect(readLocal(key, null)).not.toBeNull();
  view.rerender(<RemoteWrites online teamHostID="team-a" />);
  await waitFor(() => expect(readLocal(key, null)).toBeNull());
  expect(host.mock.calls.map(([url]) => url)).toEqual([message.path, message.path + "/receipt"]);
  expect(readLocal(draft, null)).toEqual({ ...message.body, recipients: [] });
});

it("等待团队附件回执期间继续输入，未知结果不动草稿，确认后保留新文字和收件人", async () => {
  const key = draftStorageKey(channel, "team-a");
  const file = { id: "file", markdown: "[记录.txt](" + channel + "/attachments/file/content)" };
  const body = { content: file.markdown, attachment_ids: ["file"], team_host_id: "team-a", recipient_member_ids: ["a"] };
  const current = { team_host_id: "team-a", content: "下一条", attachments: [file], recipients: ["a"] };
  const write = { ...message, body };
  host.mockRejectedValueOnce(new Error("断线")).mockResolvedValueOnce(Response.json({})).mockResolvedValueOnce(Response.json({
    team_host_id: "team-a", message: { ...receipt.message, content: file.markdown, recipient_member_ids: ["a"] },
  }));
  await expect(request(write.path, write)).rejects.toThrow(/结果未知/);
  await writeLocal(key, current);
  render(<RemoteWrites online teamHostID="team-a" />);
  await waitFor(() => expect(host).toHaveBeenCalledTimes(2));
  const retry = await screen.findByRole("button", { name: "核对结果" });
  expect(readLocal(key, null)).toEqual(current);
  expect(pendingWrites()).toEqual([write]);
  fireEvent.click(retry);
  await waitFor(() => expect(readLocal(key, null)).toEqual({ team_host_id: "team-a", content: "下一条", recipients: ["a"] }));
  expect(pendingWrites()).toEqual([]);
  expect(host.mock.calls.map(([url]) => url)).toEqual([message.path, message.path + "/receipt", message.path + "/receipt"]);
});
