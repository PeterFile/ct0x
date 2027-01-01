import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { request } from "../../api/client";
import type { Decision, DirectChat, DirectDecision } from "../../api/types";
import { Journal } from "./Journal";

afterEach(() => { vi.unstubAllGlobals(); localStorage.clear(); });

const chat: DirectChat = {
  id: "a", title: "工作记录", bot_id: "bot", bot_name: "小林", bot_avatar: { shape: "cloud", tint: "blue" },
  created_at: "2026-12-26", updated_at: "2026-12-26", unread: 0,
};
const question: DirectDecision = {
  id: "dq_1", relay: "direct_chat", kind: "decision", project_id: "", direct_chat_id: "a", direct_chat_title: chat.title,
  source_message_id: "m", bot_id: "bot", author_member_id: "", author_turn_id: "turn", author_name: chat.bot_name, version: 3,
  question: { text: "放在哪里？", action: "native_reply" }, created_at: chat.created_at, status: "open",
};
const pending = { method: "POST", path: "/api/v1/me/decisions/dq_1/answer", key: "original",
  answerOrigin: { project_id: "", bot_id: "bot", author_turn_id: "turn" },
  body: { version: 3, text: "放在附录", direct_source: { direct_chat_id: "a", message_id: "m" } } };
const answered: DirectDecision = { ...question, status: "answered", answer_id: "answer", answer_message_id: "reply",
  answered_at: "2026-12-26T10:00:00Z", answer_text: "放在附录", answer_progress: "saved" };

it("待答读取失败时保留频道和私聊的原请求，核对后只允许手动重试同一份答复", async () => {
  const records = [pending, { method: "POST", path: "/api/v1/me/decisions/other/answer", key: "other", body: { version: 1, text: "频道答复" } }];
  localStorage.setItem("aw:v1:writes", JSON.stringify(records));
  const send = vi.fn().mockResolvedValueOnce(Response.json({ ...answered, bot_id: "different" }))
    .mockResolvedValueOnce(Response.json(answered));
  vi.stubGlobal("fetch", send);
  const retry = vi.fn();
  const view = render(<Journal onRetry={retry} directChats={[chat]} />);
  expect(screen.queryByRole("button", { name: "清除失效记录" })).toBeNull();
  for (const button of screen.getAllByRole("button", { name: "重试原请求" })) expect(button).toBeDisabled();
  view.rerender(<Journal onRetry={retry} decisions={[question]} />);
  expect(screen.getByRole("button", { name: "重试原请求" })).toBeDisabled();
  view.rerender(<Journal onRetry={retry} directChats={[chat]} decisions={[question]} />);
  expect(send).not.toHaveBeenCalled();
  expect(screen.getByRole("article", { name: /私聊 工作记录 · 小林/ })).toHaveTextContent("放在附录");
  fireEvent.click(screen.getByRole("button", { name: "重试原请求" }));
  await screen.findByRole("alert");
  expect(retry).not.toHaveBeenCalled();
  expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual(expect.arrayContaining(records));
  fireEvent.click(screen.getByRole("button", { name: "重试原请求" }));
  const receipt = await screen.findByText("已收到待决答复请求的回执。");
  expect(receipt.closest('[role="status"]')).toHaveTextContent("私聊 工作记录 · 小林 已收到待决答复请求的回执。");
  expect(screen.getByText("无法确认原事项仍可作答，请在收件箱核对最新状态。")).toBeVisible();
  expect(screen.queryByRole("button", { name: "关闭通知" })).toBeNull();
  expect(retry).toHaveBeenCalledExactlyOnceWith(pending, answered);
  expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([records[1]]);
  for (const [path, init] of send.mock.calls) {
    expect(path).toBe(pending.path);
    expect(JSON.parse(init.body)).toEqual(pending.body);
    expect(new Headers(init.headers).get("Idempotency-Key")).toBe("original");
  }
});

it("关联项目已永久删除后只允许清理原答复记录，保留草稿和只读历史", () => {
  localStorage.setItem("aw:v1:writes", JSON.stringify([pending]));
  localStorage.setItem("aw:v1:answer:dq_1:3", "保留原稿");
  vi.stubGlobal("fetch", vi.fn());
  render(<Journal onRetry={vi.fn()} directChats={[{ ...chat, read_only: true }]} decisions={[]} />);
  expect(screen.getByText(/此私聊已只读/)).toBeVisible();
  expect(screen.queryByRole("button", { name: "重试原请求" })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "清除失效记录" }));
  expect(localStorage.getItem("aw:v1:answer:dq_1:3")).toBe("保留原稿");
  expect(fetch).not.toHaveBeenCalled();
});

it("私聊已答但丢失写入回执，历史读取失败仍保留原件，再次核对成功不重发", async () => {
  localStorage.setItem("aw:v1:writes", JSON.stringify([pending]));
  const send = vi.fn().mockResolvedValueOnce(Response.json({}, { status: 503 }))
    .mockResolvedValueOnce(Response.json({ items: [answered] }));
  vi.stubGlobal("fetch", send);
  const retry = vi.fn();
  render(<Journal onRetry={retry} directChats={[chat]} decisions={[]} />);
  await screen.findByText(/暂时无法核对原问题/);
  expect(screen.getByRole("button", { name: "重试原请求" })).toBeDisabled();
  expect(screen.queryByRole("button", { name: "清除失效记录" })).toBeNull();
  expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([pending]);
  fireEvent.click(screen.getByRole("button", { name: "重新读取问题" }));
  const check = await screen.findByRole("button", { name: "核对已答回执" });
  expect(retry).not.toHaveBeenCalled();
  fireEvent.click(check);
  expect(retry).toHaveBeenCalledExactlyOnceWith(pending, answered);
  expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([]);
  expect(send).toHaveBeenCalledTimes(2);
  for (const [path, init] of send.mock.calls) {
    expect(path).toBe("/api/v1/direct-chats/a/decisions?limit=100");
    expect(init.method).toBe("GET");
  }
});

it.each([
  { items: [{ ...answered, source_message_id: "other" }] }, { items: [{ ...answered, author_turn_id: "other" }] },
  { items: [{ ...answered, answer_progress: "resumed", native_reply_state: "sending" }] },
  { items: [{ ...answered, direct_chat_id: "b", id: "dq_2" }] },
  { items: [answered, { ...answered, direct_chat_id: "b", id: "dq_2" }] }, { items: [] }, { items: [null] }, {},
])("私聊历史不完整或回执来源和进度错配时不能清除原请求 %#", async wrong => {
  localStorage.setItem("aw:v1:writes", JSON.stringify([pending]));
  const send = vi.fn().mockResolvedValueOnce(Response.json(wrong))
    .mockResolvedValueOnce(Response.json({ items: [{ ...answered, answer_text: "放在正文" }] }));
  vi.stubGlobal("fetch", send);
  render(<Journal onRetry={vi.fn()} directChats={[chat]} decisions={[]} />);
  await screen.findByText(/原问题与私聊不符/);
  expect(screen.queryByRole("button", { name: "清除失效记录" })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "重新读取问题" }));
  await screen.findByText(/私聊回执与原答复不符/);
  expect(screen.getByRole("button", { name: "重试原请求" })).toBeDisabled();
  expect(screen.queryByRole("button", { name: "清除失效记录" })).toBeNull();
  expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([pending]);
});

it("立即切换的重试沿用原请求，拒绝其他等待请求或未开始停止的回执", async () => {
  const path = "/api/v1/projects/p/channels/c/tasks/a/executor-switch";
  const write = { path, key: "same-switch", method: "POST" as const, body: { action: "force", turn_id: "run", switch_id: "choice" } };
  const receipt = { id: "choice", turn_id: "run", status: "stopping", target: { provider_id: "codex" } };
  const replies = [{ ...receipt, id: "different" }, { ...receipt, status: "waiting" }, receipt];
  const keys: (string | null)[] = [];
  vi.stubGlobal("fetch", async (_url: string, init: RequestInit) => {
    keys.push(new Headers(init.headers).get("Idempotency-Key"));
    return Response.json(replies.shift());
  });
  await expect(request(path, write)).rejects.toThrow(/切换回执与原请求不符/);
  const recovered = vi.fn();
  render(<Journal onRetry={recovered} />);
  expect(screen.getByRole("article")).toHaveAccessibleName(/切换 Agent 和模型 立即切换/);
  expect(screen.getByText(/重试可能中断本轮工作/)).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "重试原请求" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("切换回执与原请求不符");
  expect(recovered).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "重试原请求" }));
  expect(await screen.findByRole("status")).toHaveTextContent("已收到切换 Agent 和模型请求的回执");
  expect(recovered).toHaveBeenCalledWith(write, receipt);
  expect(keys).toEqual(["same-switch", "same-switch", "same-switch"]);
});

it.each([false, true])("技能写入按原快照或频道范围核对，提升=%s", async promote => {
  const path = "/api/v1/skills";
  const scope = { project_id: "p", channel_id: "c" };
  const body = { ...scope, name: "audit", content: promote ? "" : "  按原文提交。\n", ...(promote && { promote_from: "source" }) };
  const write = { method: "POST" as const, path, body, key: "draft-key", ...(promote && { skillChecksum: "sum" }) };
  const record = { id: "snapshot", name: body.name, source: promote ? "user" : "project_draft", content_sha256: "sum",
    source_uri: "work/audit", ...(!promote && scope) };
  const wrong = [{ ...record, id: "" }, { ...record, name: "another" }, { ...record, project_id: "other" },
    { ...record, channel_id: "other" }, { ...record, source: promote ? "project_draft" : "user" }, { ...record, content_sha256: "" }];
  if (promote) wrong.push({ ...record, content_sha256: "changed" });
  const replies = [...wrong, record];
  const send = vi.fn(async (_url: string, _options: RequestInit) => Response.json(replies.shift()));
  vi.stubGlobal("fetch", send);
  for (let i = 0; i < wrong.length; i++) {
    await expect(request(path, write)).rejects.toThrow(/技能快照/);
    expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([write]);
  }
  const retry = vi.fn();
  render(<Journal onRetry={retry} />);
  expect(screen.getByRole("article")).toHaveAccessibleName(promote ? /原频道.*提升为全局技能/ : /原频道.*保存技能草稿/);
  expect(screen.getByText("audit")).toBeVisible();
  expect(screen.queryByText(/原快照|SHA-256|按原文提交|请求详情/)).toBeNull();
  expect(screen.getByRole("article")).not.toHaveTextContent(write.key);
  expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([write]);
  fireEvent.click(screen.getByRole("button", { name: "重试原请求" }));
  await screen.findByText("已收到技能请求的回执。");
  expect(retry).toHaveBeenCalledExactlyOnceWith(write, record);
  expect(send).toHaveBeenCalledTimes(wrong.length + 1);
  for (const [url, init] of send.mock.calls) {
    expect(url).toBe(path);
    expect(new Headers(init.headers).get("Idempotency-Key")).toBe(write.key);
    expect(JSON.parse(String(init.body))).toEqual(body);
  }
});

it("定向分享只有同一来源频道的通知和单个目标成员的排队回执才结清", async () => {
  const path = "/api/v1/projects/p/project-experiences/exp%2F1/share";
  const body = { channel_id: "c", recipient_member_id: "worker" };
  const write = { path, method: "POST" as const, body, key: "original-share" };
  const message = { project_id: "p", channel_id: "c", sender_id: "user", source_kind: "local_user_policy",
    id: "notice", content: "请查看本次分享的项目经验，核对适用范围和出处。", sequence: 8 };
  const delivery = { ...body, project_id: "p", message_id: message.id, state: "queued", id: "delivery" };
  const receipt = { message, deliveries: [delivery] };
  const wrong = [
    ...[{ project_id: "other" }, { channel_id: "other" }, { subarea_id: "private" }, { sender_id: "robot" },
      { source_kind: "local_user_chat" }, { content: "" }].map(change => ({ ...receipt, message: { ...message, ...change } })),
    ...[{ project_id: "other" }, { channel_id: "other" }, { recipient_member_id: "other" }, { state: "failed" },
      { message_id: "another" }].map(change => ({ message, deliveries: [{ ...delivery, ...change }] })),
    { message, deliveries: [] }, { message, deliveries: [delivery, delivery] },
  ];
  const replies = [...wrong, receipt];
  const send = vi.fn(async (_path: string, _init: RequestInit) => Response.json(replies.shift()));
  vi.stubGlobal("fetch", send);
  for (let i = 0; i < wrong.length; i++) {
    await expect(request(path, write)).rejects.toThrow(/经验投递回执/);
    expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([write]);
  }
  const retry = vi.fn();
  render(<Journal onRetry={retry} />);
  expect(screen.getByRole("article")).toHaveAccessibleName(/原频道.*分享经验.*排队投递/);
  expect(screen.getByText(/接收成员.*成员信息暂不可用/)).toBeVisible();
  expect(screen.queryByText(/worker|exp\/1|经验 ID/)).toBeNull();
  expect(screen.getByText(/该成员能否查看来源/)).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "重试原请求" }));
  expect(await screen.findByText("已收到分享经验请求的回执。")).toBeVisible();
  expect(retry).toHaveBeenCalledExactlyOnceWith(write, receipt);
  expect(send).toHaveBeenCalledTimes(wrong.length + 1);
  for (const [url, init] of send.mock.calls) {
    expect(url).toBe(path);
    expect(JSON.parse(String(init.body))).toEqual(body);
    expect(new Headers(init.headers).get("Idempotency-Key")).toBe(write.key);
  }
});

it.each([
  ["compact", "requested", "idle", "请求压缩", "重试可能启动该会话的压缩"],
  ["recover-compaction", "replaced", "requested", "建立替代会话并继续", "核实原进程已退出后"],
])("重试 %s 必须沿用原会话，只由范围和状态都匹配的回执结清", async (suffix, state, invalid, action, warning) => {
  const path = "/api/v1/projects/p/channels/c/sessions/s%2F1/" + suffix;
  const write = { path, method: "POST" as const, body: null, key: "compact-or-recover" };
  const session = { id: "s/1", member_id: "member", project_id: "p", channel_id: "c", compaction_state: state };
  const values = [{ ...session, project_id: "other" }, { ...session, channel_id: "other" }, { ...session, id: "other" },
    { ...session, member_id: "" }, { ...session, compaction_state: invalid }, session];
  const send = vi.fn(async (_url: string, _init: RequestInit) => Response.json(values.shift()));
  vi.stubGlobal("fetch", send);
  for (let i = 0; i < 5; i++) {
    await expect(request(path, write)).rejects.toThrow(/收件箱/);
    expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([write]);
  }
  const retry = vi.fn();
  render(<Journal onRetry={retry} />);
  expect(screen.getByRole("article")).toHaveAccessibleName(new RegExp(action));
  expect(screen.getByRole("article")).not.toHaveTextContent(/s\/1|compact-or-recover/);
  expect(screen.getByText(warning, { exact: false })).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "重试原请求" }));
  await screen.findByText(/已收到.*请求的回执/);
  expect(retry).toHaveBeenCalledExactlyOnceWith(write, session);
  expect(send).toHaveBeenCalledTimes(6);
  for (const [url, init] of send.mock.calls) {
    expect(url).toBe(path);
    expect(new Headers(init.headers).get("Idempotency-Key")).toBe(write.key);
  }
});

it.each([
  ["channels/c/tasks/t/attempts", { state: "starting" }, { task_id: "wrong" }, /重试原请求可能启动新一轮执行/],
  ["attempts/at/cancel", { state: "cancel_requested" }, { state: "running" }, /仅请求取消本轮执行/],
  ["attempts/at/release-worktree", { worktree: { state: "released" } }, { worktree: { state: "active" } }, /检查通过后移除/],
] as const)("执行写入 %s 拒绝不同轮次或未确认回执，重试保留原目标", async (suffix, valid, invalid, warning) => {
  const path = "/api/v1/projects/p/" + suffix;
  const write = { path, method: "POST" as const, body: suffix.endsWith("attempts") ? {} : null, key: "attempt" };
  const receipt = { project_id: "p", channel_id: "c", task_id: "t", id: "at", ...valid };
  const replies = [{ ...receipt, project_id: "other" }, { ...receipt, ...invalid }, receipt];
  const send = vi.fn(async () => Response.json(replies.shift()));
  vi.stubGlobal("fetch", send);
  for (let count = 0; count < 2; count++) {
    await expect(request(path, write)).rejects.toThrow(/回执/);
    expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([write]);
  }
  const retry = vi.fn();
  render(<Journal onRetry={retry} />);
  expect(screen.getByText(warning)).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "重试原请求" }));
  await screen.findByText(/已收到.*请求的回执/);
  expect(retry).toHaveBeenCalledExactlyOnceWith(write, receipt);
  expect(send).toHaveBeenCalledTimes(3);
});

it("停止整项任务按项目、频道、任务和原原因核对，错回执留在危险重试入口", async () => {
  const path = "/api/v1/projects/p/channels/c/tasks/t%2F2/cancel";
  const write = { path, method: "POST" as const, body: { reason: "等待确认" }, key: "stop" };
  const receipt = { project_id: "p", channel_id: "c", id: "t/2", status: "stopped", cancel_reason: "等待确认" };
  const replies = [{ ...receipt, project_id: "another" }, { ...receipt, channel_id: "other" },
    { ...receipt, id: "t" }, { ...receipt, status: "running" }, { ...receipt, cancel_reason: "无关" }, receipt];
  const send = vi.fn(async () => Response.json(replies.shift()));
  vi.stubGlobal("fetch", send);
  for (let count = 0; count < 5; count++) {
    await expect(request(path, write)).rejects.toThrow("停止回执与原请求不符");
    expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([write]);
  }
  const retry = vi.fn();
  render(<Journal onRetry={retry} />);
  expect(screen.getByText(/重试可能撤销当前委托/)).toBeVisible();
  const submit = screen.getByRole("button", { name: "重试原请求" });
  expect(submit).toHaveAttribute("data-variant", "destructive");
  fireEvent.click(submit);
  expect(await screen.findByText("已收到停止任务请求的回执。")).toBeVisible();
  expect(retry).toHaveBeenCalledExactlyOnceWith(write, receipt);
  expect(send).toHaveBeenCalledTimes(6);
});

it("写入待确认时按原标识重试，收到回执后清除待确认项", async () => {
  const path = "/api/v1/projects/p/channels/c/messages";
  const body = { content: "核对发票" };
  const result = { message: { id: "m", project_id: "p", channel_id: "c", sender_id: "user", sequence: 1, content: body.content } };
  const send = vi.fn(async (_path: string, _init: RequestInit) => Response.json(result));
  send.mockRejectedValueOnce(new TypeError("连接中断"));
  vi.stubGlobal("fetch", send);
  await expect(request(path, { method: "POST", body, key: "original" })).rejects.toThrow();
  const onRetry = vi.fn();
  render(<Journal onRetry={onRetry} />);
  expect(screen.getByText("核对发票")).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "重试原请求" }));
  expect(await screen.findByText("本浏览器暂无待确认的写入")).toBeVisible();
  expect(screen.getByRole("status")).toHaveTextContent("已收到消息请求的回执。");
  expect(onRetry).toHaveBeenCalledWith({ path, body, key: "original", method: "POST" }, result);
  expect(send.mock.calls[1]).toEqual(send.mock.calls[0]);
});

it("消息回执不属于当前原稿时保留请求，不能用别的频道或子区的消息确认", async () => {
  const path = "/api/v1/projects/p/channels/c/messages";
  const body = { content: "核对发票", subarea_id: "topic" };
  const message = { ...body, id: "saved", project_id: "p", channel_id: "c", sequence: 1, sender_id: "user" };
  const receipts = [{ ...message, channel_id: "other" }, { ...message, subarea_id: "other" },
    { ...message, content: "另一条消息" }, { ...message, sender_id: "" }, message];
  const send = vi.fn(async () => Response.json({ message: receipts.shift() }));
  vi.stubGlobal("fetch", send);
  const write = { path, body, key: "original", method: "POST" as const };
  for (let n = 0; n < 4; n++) {
    await expect(request(path, write)).rejects.toThrow("消息回执与原请求不符");
    expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([write]);
  }
  const retry = vi.fn();
  render(<Journal onRetry={retry} />);
  fireEvent.click(screen.getByRole("button", { name: "重试原请求" }));
  await screen.findByText("本浏览器暂无待确认的写入");
  expect(retry).toHaveBeenCalledWith(write, { message });
  expect(send).toHaveBeenCalledTimes(5);
});

it("只有读到空队列才能显示本浏览器没有记录，无法读取时允许原地重查", async () => {
  localStorage.setItem("aw:v1:writes", "{");
  const retry = vi.fn();
  render(<Journal onRetry={retry} />);
  expect(screen.getByRole("alert")).toHaveTextContent("无法读取本浏览器");
  expect(screen.queryByText(/暂无待确认/)).toBeNull();
  localStorage.removeItem("aw:v1:writes");
  fireEvent.click(screen.getByRole("button", { name: "重新读取" }));
  expect(screen.getByRole("group", { name: "本浏览器的暂存记录" })).toHaveFocus();
  await waitFor(() => expect(screen.getByText("本浏览器暂无待确认的写入")).toBeVisible());
  expect(screen.queryByRole("status")).toBeNull();
  expect(retry).not.toHaveBeenCalled();
  expect(screen.queryByText(/均已收到/)).toBeNull();
  expect(screen.queryByRole("alert")).toBeNull();
});

it("最后一次写入明确被拒绝后保留拒绝原因，不把空列表当作成功", async () => {
  const send = vi.fn().mockResolvedValue(Response.json({ error: { message: "频道已归档" } }, { status: 403 }));
  vi.stubGlobal("fetch", send);
  const item = { method: "POST", key: "draft", path: "/api/v1/projects/p/channels/c/messages", body: { content: "原稿" } };
  localStorage.setItem("aw:v1:writes", JSON.stringify([item]));
  const recovered = vi.fn();
  render(<Journal onRetry={recovered} />);
  fireEvent.click(screen.getByRole("button", { name: "重试原请求" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("消息 发起请求 频道已归档");
  await waitFor(() => expect(screen.getByText("本浏览器暂无待确认的写入")).toBeVisible());
  expect(screen.queryByRole("status")).toBeNull();
  expect(recovered).not.toHaveBeenCalled();
  expect(send).toHaveBeenCalledTimes(1);
});

it("相同的提交方法说明整树丢弃、原分支写入和结束工作的实际风险", () => {
  const items = [
    ["worktree/discard", { revision: "tree-1", confirmation: "移除记录" }],
    ["apply-worktree", { revision: "tree-2", new_branch: "review/target" }],
    ["reconcile", { mode: "one_click_no_write_ops" }],
  ].map(([endpoint, body], i) => ({ method: "POST", key: "extra-" + i, path: "/api/v1/projects/p/attempts/attempt-01/" + endpoint, body }));
  localStorage.setItem("aw:v1:writes", JSON.stringify(items));
  render(<Journal onRetry={vi.fn()} />);
  expect(screen.getByText(/将丢弃整个工作树/)).toBeVisible();
  expect(screen.getByText(/继续写入新分支 review\/target/)).toBeVisible();
  expect(screen.getByText(/已有文件修改不会撤销/)).toBeVisible();
  expect(screen.queryByText(/执行锁|PID|attempt-01|tree-1|tree-2/)).toBeNull();
  expect(screen.getAllByRole("button", { name: "重试原请求" })).toHaveLength(3);
});

it("只复用同版本的选项与单次授权，旧题不得套用新版文案或重试", () => {
  const records = [
    { version: 3, permission: "allow_once" }, { version: 3, option_index: 0 }, { version: 2, option_index: 0 },
  ].map((body, i) => ({ method: "POST", key: "answer-" + i, path: "/api/v1/me/decisions/d" + i + "/answer", body }));
  localStorage.setItem("aw:v1:writes", JSON.stringify(records));
  const decisions = records.map((_, i) => ({
    id: "d" + i, version: 3, status: "open", project_id: "p", channel_id: "c", project_name: "手册", channel_name: "规划",
    question: i === 0 ? { text: "允许吗", permission: true, facts: "读取项目目录" } :
      { text: "放哪", options: [{ label: i === 1 ? "附录" : "新版选项" }] },
  })) as Decision[];
  render(<Journal decisions={decisions} onRetry={vi.fn()} />);
  expect(screen.getByText("读取项目目录")).toBeVisible();
  expect(screen.getByText("仅允许本次")).toBeVisible();
  expect(screen.getByText("附录")).toBeVisible();
  expect(screen.queryByText("原选项 1")).toBeNull();
  expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual(records);
  expect(screen.queryByText("新版选项")).toBeNull();
  expect(screen.getAllByRole("button", { name: "重试原请求" })).toHaveLength(2);
  expect(screen.getByText(/请在收件箱核对/)).toBeVisible();
});

it("重试聊天答复时异题回执不能触发清稿和已提交提示", async () => {
  const body = { version: 3, text: "放入附录", chat_source: { project_id: "p", channel_id: "c", message_id: "m" } };
  const decision = { id: "d", version: 3, status: "open", project_id: "p", channel_id: "c", question: { text: "放在哪里" } } as Decision;
  const write = { method: "POST", path: "/api/v1/me/decisions/d/answer", key: "prior", body };
  localStorage.setItem("aw:v1:writes", JSON.stringify([write]));
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({ ...decision, status: "answered", source_message_id: "other" })));
  const onRetry = vi.fn();
  render(<Journal decisions={[decision]} onRetry={onRetry} />);
  fireEvent.click(screen.getByRole("button", { name: "重试原请求" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("服务尚未确认作答");
  expect(screen.queryByText(/已收到待决答复/)).toBeNull();
  expect(onRetry).not.toHaveBeenCalled();
  expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([write]);
});

it("其他窗口已清除的请求不能从旧页面再次提交", () => {
  const send = vi.fn();
  vi.stubGlobal("fetch", send);
  localStorage.setItem("aw:v1:writes", JSON.stringify([{ method: "POST", key: "old", path: "/api/v1/skills", body: { name: "整理" } }]));
  render(<Journal onRetry={vi.fn()} />);
  localStorage.removeItem("aw:v1:writes");
  fireEvent.click(screen.getByRole("button", { name: "重试原请求" }));
  expect(screen.getByRole("alert")).toHaveTextContent("原请求已变化");
  expect(send).not.toHaveBeenCalled();
});

it("另一窗口改动工作树所属仓库后，旧页面不能重试释放", () => {
  const owner = { id: "run", project_id: "p", channel_id: "c", task_id: "task", task_revision: 1, repository_id: "web" };
  const write = { method: "POST", key: "release", path: "/api/v1/projects/p/attempts/second/release-worktree", worktreeOwner: owner };
  const send = vi.fn();
  vi.stubGlobal("fetch", send);
  localStorage.setItem("aw:v1:writes", JSON.stringify([write]));
  render(<Journal onRetry={vi.fn()} />);
  const changed = { ...write, worktreeOwner: { ...owner, repository_id: "api" } };
  localStorage.setItem("aw:v1:writes", JSON.stringify([changed]));
  fireEvent.click(screen.getByRole("button", { name: "重试原请求" }));
  expect(screen.getByRole("alert")).toHaveTextContent("原请求已变化");
  expect(send).not.toHaveBeenCalled();
  expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([changed]);
});

it("讨论预算用尽的明确回执不计作已委派，也不保留为未知请求", async () => {
  const receipt = { project_id: "p", channel_id: "c", task_id: "t", status: "budget_exhausted", notice: "当前协作已达到预算" };
  vi.stubGlobal("fetch", vi.fn(async () => Response.json(receipt, { status: 201 })));
  await expect(request("/api/v1/projects/p/channels/c/tasks/t/delegations", {
    method: "POST", body: { question: "复核原文", delegate_member_id: "member" },
  })).rejects.toThrow("委派未登记。当前协作已达到预算");
  expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([]);
});

it("委派对象或任务错误时保留原始问题，按原标识恢复正确登记", async () => {
  const path = "/api/v1/projects/p/channels/c/tasks/t/delegations";
  const body = { delegate_member_id: "member", question: "保留问题原话" };
  const receipt = { ...body, project_id: "p", channel_id: "c", task_id: "t", id: "d", assignment_id: "assign", author_turn_id: "owner" };
  const replies = [{ ...receipt, delegate_member_id: "other" }, { ...receipt, task_id: "other" }, { ...receipt, question: "别的原文" }, receipt];
  const send = vi.fn(async () => Response.json(replies.shift()));
  vi.stubGlobal("fetch", send);
  const write = { path, method: "POST" as const, body, key: "original" };
  for (let index = 0; index < 3; index++) {
    await expect(request(path, write)).rejects.toThrow("协作回执与原请求不符");
    expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([write]);
  }
  const retry = vi.fn();
  render(<Journal onRetry={retry} />);
  expect(screen.getByText(body.question)).toBeVisible();
  expect(screen.getByText("原协作成员 成员信息暂不可用")).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "重试原请求" }));
  await screen.findByText("本浏览器暂无待确认的写入");
  expect(retry).toHaveBeenCalledExactlyOnceWith(write, receipt);
  expect(send).toHaveBeenCalledTimes(4);
});

it("合回未完成、缺少分支或返回其他目标分支不清除原提交，完整重放才解除待确认", async () => {
  const path = "/api/v1/projects/p/attempts/run/apply-worktree";
  const body = {
    mode: "new_branch", new_branch: "review/topic", revision: "approved",
    author: { name: "作者", email: "author@example.invalid" }, message: "确认后的说明",
  };
  const write = { path, method: "POST" as const, key: "review-request", body };
  const receipt = { applied: true, branch: "refs/heads/review/topic" };
  const replies = [{ ...receipt, applied: false }, { applied: true }, { ...receipt, branch: "other" }, receipt];
  const send = vi.fn(async () => Response.json(replies.shift()));
  vi.stubGlobal("fetch", send);
  for (let count = 0; count < 3; count++) {
    await expect(request(path, write)).rejects.toThrow("尚未收到目标分支的最终合回回执");
    expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([write]);
  }
  const retry = vi.fn();
  render(<Journal onRetry={retry} />);
  expect(screen.getByText(/可能继续写入新分支 review\/topic/)).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "重试原请求" }));
  await screen.findByText("已收到合回工作树请求的回执。");
  expect(retry).toHaveBeenCalledExactlyOnceWith(write, receipt);
  expect(send).toHaveBeenCalledTimes(4);
});

it("经验停用按原频道、决定、关联与替代版本核对，重试不发送浏览器核对字段", async () => {
  const path = "/api/v1/projects/p/project-experiences/ex%2F1/retire";
  const body = { retirement_message_id: "reference", replacement_version: "v2", task_id: "task", report_id: "report" };
  const write = { path, method: "POST" as const, body, key: "original-retire", experienceChannel: "c" };
  const record = { project_id: "p", id: "ex/1", channel_id: "c", retired_at: "2026-12-10T07:44:32Z", retirement: body };
  const wrong = [
    ...[{ id: "other" }, { project_id: "different" }, { channel_id: "different" }, { retired_at: "" },
      { retired_at: "invalid" }, { retirement: null }].map(change => ({ ...record, ...change })),
    ...Object.keys(body).map(key => ({ ...record, retirement: { ...body, [key]: "different" } })),
  ];
  const replies = [...wrong, record];
  const send = vi.fn(async (_url: string, _options: RequestInit) => Response.json(replies.shift()));
  vi.stubGlobal("fetch", send);
  for (let i = 0; i < wrong.length; i++) {
    await expect(request(path, write)).rejects.toThrow(/停用回执/);
    expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([write]);
  }
  await expect(request(path, { ...write, experienceChannel: "other" })).rejects.toThrow("请求与原写入不一致");
  const retry = vi.fn();
  render(<Journal onRetry={retry} />);
  expect(screen.getByRole("article")).toHaveAccessibleName(/原频道.*按原决定停用/);
  expect(screen.getByText(/替代版本.*v2/)).toBeVisible();
  expect(screen.queryByText(/经验 ID|ex\/1|reference|报告 ID|report/)).toBeNull();
  expect(screen.getByText(/来源与原结论仍可查看/)).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "重试原请求" }));
  await screen.findByText("已收到停用经验请求的回执。");
  expect(retry).toHaveBeenCalledExactlyOnceWith(write, record);
  expect(send).toHaveBeenCalledTimes(wrong.length + 1);
  for (const [url, init] of send.mock.calls) {
    expect(url).toBe(path);
    expect(new Headers(init.headers).get("Idempotency-Key")).toBe(write.key);
    expect(JSON.parse(String(init.body))).toEqual(body);
  }
});

it("对账的项目、执行、模式、终态和审计标识全部对应时才清除原请求", async () => {
  const path = "/api/v1/projects/project/attempts/attempt/reconcile";
  const body = { mode: "secondary_write_hash_confirmed", native_revision: "snapshot",
    process: { pid: 42, pgid: 42, boot_id: "boot", started_at: "2026-12-19T00:00:00Z" } };
  const write = { path, method: "POST" as const, body, key: "audit" };
  const attempt = { project_id: "project", id: "attempt", state: "failed_reconciled" };
  const result = { mode: body.mode, attempt, audit_id: "evidence" };
  const wrong = [
    ...[{ project_id: "other" }, { id: "other" }, { state: "unknown" }].map(change => ({ ...result, attempt: { ...attempt, ...change } })),
    { ...result, audit_id: " " }, { ...result, mode: "one_click_no_write_ops" }, { audit_id: "evidence", attempt },
  ];
  const replies = [...wrong, result];
  const send = vi.fn(async (_url: string, _init: RequestInit) => Response.json(replies.shift()));
  vi.stubGlobal("fetch", send);
  for (const _ of wrong) {
    await expect(request(path, write)).rejects.toThrow(/未收到对应执行的结算回执/);
    expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([write]);
  }
  const retry = vi.fn();
  render(<Journal onRetry={retry} />);
  fireEvent.click(screen.getByRole("button", { name: "重试原请求" }));
  await screen.findByText("已收到核实工作结果请求的回执。");
  expect(retry).toHaveBeenCalledExactlyOnceWith(write, result);
  expect(send).toHaveBeenCalledTimes(wrong.length + 1);
  for (const [url, init] of send.mock.calls) {
    expect(url).toBe(path);
    expect(new Headers(init.headers).get("Idempotency-Key")).toBe(write.key);
    expect(JSON.parse(String(init.body))).toEqual(body);
  }
});

it("不可重试的失效记录提供清除入口且不影响其他待确认记录", () => {
  const blocked = { path: "/api/v1/me/decisions/d1/answer", method: "POST" as const, body: { version: 1, text: "已失效" }, key: "blocked-key" };
  const active = { path: "/api/v1/skills", method: "POST" as const, body: { name: "audit", content: "正文" }, key: "active-key" };
  localStorage.setItem("aw:v1:writes", JSON.stringify([blocked, active]));
  const refresh = vi.fn();
  const decisions: Decision[] = [{
    id: "d1", project_id: "p", channel_id: "c", kind: "decision", status: "open", version: 2,
    relay: "origin_channel", author_member_id: "m", source_message_id: "msg", created_at: "2026-12-01T00:00:00Z",
    question: { text: "是否继续？" },
  }];
  render(<Journal onRetry={vi.fn()} onRefresh={refresh} decisions={decisions} />);
  expect(screen.getAllByRole("article")).toHaveLength(2);
  fireEvent.click(screen.getByRole("button", { name: "清除失效记录" }));
  expect(refresh).toHaveBeenCalledTimes(1);
  expect(screen.getAllByRole("article")).toHaveLength(1);
  expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([active]);
});

it.each(["current", "three_way"])("%s 合回绑定原目标，异分支回执保留请求直到重试匹配", async mode => {
  const path = "/api/v1/projects/p/attempts/run/apply-worktree";
  const body = { mode, revision: "reviewed", ...(mode === "three_way" && { merge_version: "plan" }) };
  const write = { path, method: "POST" as const, body, key: "original", worktreeBranch: "topic/main" };
  const wrong = { applied: true, branch: "other" };
  const receipt = { applied: true, branch: "refs/heads/topic/main" };
  const replies = [wrong, wrong, receipt];
  const send = vi.fn(async (_url: string, _init: RequestInit) => Response.json(replies.shift()));
  vi.stubGlobal("fetch", send);
  const pending = () => JSON.parse(localStorage.getItem("aw:v1:writes")!);
  await expect(request(path, write)).rejects.toThrow("尚未收到目标分支的最终合回回执");
  expect(pending()).toEqual([write]);
  await expect(request(path, { ...write, worktreeBranch: "other" })).rejects.toThrow("请求与原写入不一致");
  expect(send).toHaveBeenCalledTimes(1);
  const retry = vi.fn();
  render(<Journal onRetry={retry} />);
  expect(screen.getByText(/可能继续写入.*topic\/main/)).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "重试原请求" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("尚未收到目标分支的最终合回回执");
  expect(retry).not.toHaveBeenCalled();
  expect(pending()).toEqual([write]);
  fireEvent.click(screen.getByRole("button", { name: "重试原请求" }));
  await screen.findByText("已收到合回工作树请求的回执。");
  expect(retry).toHaveBeenCalledExactlyOnceWith(write, receipt);
  expect(pending()).toEqual([]);
  expect(send).toHaveBeenCalledTimes(3);
  for (const [url, init] of send.mock.calls) {
    expect(url).toBe(path);
    expect(JSON.parse(String(init.body))).toEqual(body);
    expect(new Headers(init.headers).get("Idempotency-Key")).toBe(write.key);
  }
});

it("核对永久删除项目时说明关联私聊的只读范围，保留原名称确认", () => {
  const write = { method: "DELETE", path: "/api/v1/projects/p", key: "remove", body: { confirm_name: "年度复盘" } };
  localStorage.setItem("aw:v1:writes", JSON.stringify([write]));
  render(<Journal onRetry={vi.fn()} />);
  const item = screen.getByRole("article");
  expect(item).toHaveTextContent("年度复盘");
  expect(item).toHaveTextContent("关联的私聊将保留为只读历史");
  expect(item).toHaveTextContent("不再使用项目记忆和文件");
  expect(item).toHaveTextContent("不能预览或下载");
  expect(screen.getByRole("button", { name: "重试原请求" })).toBeEnabled();
});

it("核对新建私聊的原项目，读取失败和归档时保留，确认不存在后可清除", () => {
  const write = { method: "POST", path: "/api/v1/direct-chats", key: "create", body: { bot_id: "b", project_id: "p", title: "周报" } };
  const project = { id: "p", name: "同名项目", node_id: "n", workspace_id: "w", created_at: "2026-01-01T00:00:00Z" };
  localStorage.setItem("aw:v1:writes", JSON.stringify([write]));
  const retry = vi.fn();
  const { rerender } = render(<Journal onRetry={retry} />);
  expect(screen.getByRole("button", { name: "重试原请求" })).toBeDisabled();
  expect(screen.queryByRole("button", { name: "清除失效记录" })).toBeNull();
  rerender(<Journal onRetry={retry} projects={[{ ...project, archived_at: project.created_at }]} />);
  expect(screen.getByRole("button", { name: "重试原请求" })).toBeDisabled();
  expect(screen.queryByRole("button", { name: "清除失效记录" })).toBeNull();
  rerender(<Journal onRetry={retry} projects={[project]} />);
  expect(screen.getByRole("button", { name: "重试原请求" })).toBeEnabled();
  rerender(<Journal onRetry={retry} projects={[{ ...project, id: "replacement" }]} />);
  expect(screen.getByText("原项目已不存在，不能重试新建私聊。")).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "清除失效记录" }));
  expect(screen.getByText("本浏览器暂无待确认的写入")).toBeVisible();
  expect(retry).not.toHaveBeenCalled();
});

it("丢失分支回执后，须先核对来源和关联项目，删除后只能清除失效记录", async () => {
  const source = { direct_chat_id: chat.id, message_id: "m" };
  const write = { path: "/api/v1/direct-chats/branches", method: "POST", key: "original", branchProject: "p",
    body: { source, title: "复核", bot_id: "bot" } };
  localStorage.setItem("aw:v1:writes", JSON.stringify([write]));
  const send = vi.fn().mockResolvedValueOnce(Response.json({}, { status: 403 }));
  vi.stubGlobal("fetch", send);
  const project = { id: "p", name: "周报", node_id: "local", workspace_id: "w", created_at: chat.created_at };
  const retry = vi.fn();
  const view = render(<Journal onRetry={retry} projects={[project]} />);
  expect(screen.getByText(/创建分支/)).toBeVisible();
  expect(screen.getByRole("button", { name: "重试原请求" })).toBeDisabled();
  view.rerender(<Journal onRetry={retry} projects={[project]} directChats={[chat]} />);
  expect(screen.getByRole("button", { name: "重试原请求" })).toBeDisabled();
  view.rerender(<Journal onRetry={retry} projects={[project]} directChats={[{ ...chat, project_id: "p" }]} />);
  fireEvent.click(screen.getByRole("button", { name: "重试原请求" }));
  await screen.findByRole("alert");
  expect(retry).not.toHaveBeenCalled();
  expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([write]);
  view.rerender(<Journal onRetry={retry} projects={[]} directChats={[{ ...chat, read_only: true }]} />);
  expect(screen.queryByRole("button", { name: "重试原请求" })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "清除失效记录" }));
  expect(send).toHaveBeenCalledTimes(1);
  expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([]);
});

it("另一窗口改动分支来源项目后，旧页面不能重放创建请求", () => {
  const project = { id: "p", name: "周报", node_id: "local", workspace_id: "w", created_at: chat.created_at };
  const write = { path: "/api/v1/direct-chats/branches", method: "POST", key: "branch", branchProject: "p",
    body: { source: { direct_chat_id: chat.id, message_id: "m" }, title: "复核", bot_id: "bot" } };
  const send = vi.fn();
  vi.stubGlobal("fetch", send);
  localStorage.setItem("aw:v1:writes", JSON.stringify([write]));
  render(<Journal onRetry={vi.fn()} projects={[project]} directChats={[{ ...chat, project_id: "p" }]} />);
  const retry = screen.getByRole("button", { name: "重试原请求" });
  expect(retry).toBeEnabled();
  const changed = { ...write, branchProject: "other" };
  localStorage.setItem("aw:v1:writes", JSON.stringify([changed]));
  fireEvent.click(retry);
  expect(screen.getByRole("alert")).toHaveTextContent("原请求已变化");
  expect(send).not.toHaveBeenCalled();
  expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([changed]);
});

it("待确认的代码分支说明使用原仓库和版本，其他窗口改变基准后不重放旧请求", async () => {
  const source = { direct_chat_id: chat.id, message_id: "m" };
  const worktree = { repository_id: "repo", base_commit: "a".repeat(40), source_revision: "b".repeat(64) };
  const write = { path: "/api/v1/direct-chats/branches", method: "POST", key: "code", branchProject: "p",
    body: { source, title: "复核", bot_id: "bot", worktree } };
  const project = { id: "p", name: "周报", node_id: "local", workspace_id: "w", created_at: chat.created_at };
  const receipt = { ...chat, project_id: "p", title: "复核", id: "new", through_message_id: "copy", last_message_id: "copy",
    branch: { source, source_title: chat.title, anchor_message_id: "copy", message_count: 1, worktree: { ...worktree, repository_name: "周报" } } };
  const send = vi.fn().mockResolvedValueOnce(Response.json(receipt));
  const retry = vi.fn();
  vi.stubGlobal("fetch", send);
  localStorage.setItem("aw:v1:writes", JSON.stringify([write]));
  const props = { onRetry: retry, projects: [project], directChats: [{ ...chat, project_id: "p" }] };
  const { rerender } = render(<Journal {...props} />);
  expect(screen.getByRole("article")).toHaveTextContent("沿用原仓库和已确认的版本");
  expect(screen.getByRole("article")).not.toHaveTextContent("repo");
  expect(screen.queryByText(new RegExp(worktree.base_commit))).toBeNull();
  expect(screen.queryByText(new RegExp(worktree.source_revision))).toBeNull();
  const changed = { ...write, body: { ...write.body, worktree: { ...worktree, source_revision: "c".repeat(64) } } };
  localStorage.setItem("aw:v1:writes", JSON.stringify([changed]));
  fireEvent.click(screen.getByRole("button", { name: "重试原请求" }));
  expect(screen.getByRole("alert")).toHaveTextContent("原请求已变化");
  expect(send).not.toHaveBeenCalled();
  localStorage.setItem("aw:v1:writes", JSON.stringify([write]));
  rerender(<Journal {...props} />);
  fireEvent.click(screen.getByRole("button", { name: "重试原请求" }));
  await screen.findByText(/已收到私聊请求的回执/);
  expect(retry).toHaveBeenCalledExactlyOnceWith(write, receipt);
  expect(send).toHaveBeenCalledTimes(1);
  expect(JSON.parse(send.mock.calls[0][1].body)).toEqual(write.body);
  expect(new Headers(send.mock.calls[0][1].headers).get("Idempotency-Key")).toBe(write.key);
});

it("待核终端启动只能查询原键，不重放命令，查不到时保留记录", async () => {
  const path = "/api/v1/projects/p/channels/c/terminal-runs";
  const write = { path, method: "POST", key: "original", body: { provider_id: "pty", rows: 24, cols: 80 } };
  localStorage.setItem("aw:v1:writes", JSON.stringify([write]));
  const run = { id: "run", project_id: "p", channel_id: "c", provider_id: "pty", state: "starting",
    created_at: chat.created_at, updated_at: chat.updated_at };
  const send = vi.fn().mockResolvedValueOnce(new Response(null, { status: 404 })).mockResolvedValueOnce(Response.json(run));
  vi.stubGlobal("fetch", send);
  const done = vi.fn();
  render(<Journal onRetry={done} />);
  expect(screen.queryByRole("button", { name: "重试原请求" })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "核对终端回执" }));
  await screen.findByText("尚未确认终端操作，请回到原终端查看当前状态。", { exact: false });
  expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([write]);
  fireEvent.click(screen.getByRole("button", { name: "核对终端回执" }));
  await waitFor(() => expect(done).toHaveBeenCalledWith(write, run));
  expect(send.mock.calls.map(([url, init]) => [url, init.method, init.headers["Idempotency-Key"]]))
    .toEqual(Array(2).fill([path + "/receipt", "POST", "original"]));
  expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([]);
});

it("本机私聊已读只核对原回执，未命中时保留核对入口", async () => {
  const write = { method: "POST", path: "/api/v1/direct-chats/a/read", key: "read", body: { through_message_id: "m" } };
  localStorage.setItem("aw:v1:writes", JSON.stringify([write]));
  const send = vi.fn().mockResolvedValueOnce(new Response(null, { status: 404 }))
    .mockResolvedValueOnce(Response.json({ id: "a", through_message_id: "m" }));
  vi.stubGlobal("fetch", send);
  const recovered = vi.fn();
  render(<Journal onRetry={recovered} directChats={[{ ...chat, through_message_id: "later" }]} />);
  const check = () => screen.getByRole("button", { name: "核对已读回执" });
  expect(screen.queryByRole("button", { name: /重试原请求|清除失效记录/ })).toBeNull();
  fireEvent.click(check());
  expect(await screen.findByRole("alert")).toHaveTextContent("已读回执尚未确认，原记录已保留。");
  expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([write]);
  expect(recovered).not.toHaveBeenCalled();
  fireEvent.click(check());
  await screen.findByText("已核对私聊已读回执。");
  expect(send.mock.calls.map(([url]) => url)).toEqual([write.path + "/receipt", write.path + "/receipt"]);
  expect(recovered).toHaveBeenCalledExactlyOnceWith(write, { id: "a", through_message_id: "m" });
  expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([]);
});

it("本机私聊已读暂存目标无效或失去原会话时不能重试和清除", () => {
  const entry = { method: "POST", path: "/api/v1/direct-chats/a/read", key: "read", body: { through_message_id: "m" } };
  const invalid = { ...entry, key: "invalid", body: {} };
  localStorage.setItem("aw:v1:writes", JSON.stringify([entry, invalid]));
  const send = vi.fn();
  vi.stubGlobal("fetch", send);
  render(<Journal onRetry={vi.fn()} directChats={[]} />);
  expect(screen.queryByRole("button", { name: /重试原请求|清除失效记录/ })).toBeNull();
  const checks = screen.getAllByRole("button", { name: "核对已读回执" });
  expect(checks).toHaveLength(2);
  for (const check of checks) expect(check).toBeDisabled();
  expect(send).not.toHaveBeenCalled();
});

it("本机私聊已读核对时另一处已处理原记录，不能称记录仍在或据此确认", async () => {
  const write = { method: "POST", path: "/api/v1/direct-chats/a/read", key: "read", body: { through_message_id: "m" } };
  localStorage.setItem("aw:v1:writes", JSON.stringify([write]));
  const send = vi.fn().mockImplementationOnce(async () => {
    localStorage.setItem("aw:v1:writes", "[]");
    return Response.json({ id: "a", through_message_id: "m" });
  });
  vi.stubGlobal("fetch", send);
  const recovered = vi.fn();
  render(<Journal onRetry={recovered} directChats={[chat]} />);
  fireEvent.click(screen.getByRole("button", { name: "核对已读回执" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("原请求已变化");
  expect(screen.queryByText(/原记录已保留|已核对私聊已读回执/)).toBeNull();
  expect(recovered).not.toHaveBeenCalled();
  expect(send).toHaveBeenCalledTimes(1);
});

it("来源不可读时不展示原正文、内部路径或标识，仍能查询已保存的结果", async () => {
  const write = { method: "POST", path: "/api/v1/projects/hidden/channels/private/messages", key: "old-id", body: { content: "保密内容" } };
  localStorage.setItem("aw:v1:writes", JSON.stringify([write]));
  const send = vi.fn().mockResolvedValueOnce(Response.json({ error: { message: "hidden" } }, { status: 403 }));
  vi.stubGlobal("fetch", send);
  const onRetry = vi.fn();
  render(<Journal onRetry={onRetry} projects={[]} />);
  const row = screen.getByRole("article");
  expect(row).not.toHaveTextContent(/保密内容|hidden|private|old-id|api\/v1|请求详情/);
  expect(row).not.toHaveAccessibleName(/hidden|private|old-id/);
  expect(screen.getByRole("button", { name: "重试原请求" })).toBeDisabled();
  fireEvent.click(screen.getByRole("button", { name: "查看结果" }));
  expect(await screen.findByRole("alert")).toHaveTextContent("检查连接和访问权限");
  expect(document.body).not.toHaveTextContent("hidden");
  expect(send.mock.calls.map(([url]) => url)).toEqual([write.path + "/receipt"]);
  expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([write]);
  expect(onRetry).not.toHaveBeenCalled();
});

it("创建项目先按原内容只查回执，双击只处理一次，查不到不自动重试", async () => {
  const write = { method: "POST", path: "/api/v1/projects", key: "first", body: { name: "数据分析", root_path: "/places/private" } };
  const result = { name: write.body.name, id: "project" };
  localStorage.setItem("aw:v1:writes", JSON.stringify([write]));
  const send = vi.fn().mockResolvedValueOnce(new Response(null, { status: 404 })).mockResolvedValueOnce(Response.json(result));
  vi.stubGlobal("fetch", send);
  const recovered = vi.fn();
  render(<Journal onRetry={recovered} />);
  expect(screen.getByRole("article")).toHaveAccessibleName(/创建项目「数据分析」/);
  expect(document.body).not.toHaveTextContent("/places/private");
  const button = screen.getByRole("button", { name: "查看结果" });
  fireEvent.click(button);
  fireEvent.click(button);
  expect(await screen.findByRole("alert")).toHaveTextContent("尚未查到结果");
  expect(recovered).not.toHaveBeenCalled();
  expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([write]);
  fireEvent.click(button);
  await waitFor(() => expect(recovered).toHaveBeenCalledExactlyOnceWith(write, result));
  expect(send.mock.calls.map(([url]) => url)).toEqual([write.path + "/receipt", write.path + "/receipt"]);
  expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toEqual([]);
});

it("权限重读时隐藏旧目录中的名称和操作内容，恢复后只展示业务字段", () => {
  const name = "受限数据";
  const projects = [{ id: "p", name, workspace_id: "workspace", node_id: "n", created_at: chat.created_at }];
  const write = { method: "POST", path: "/api/v1/projects/p/channels/c/messages", key: "secret-key", body: { content: "待发送的正文" } };
  localStorage.setItem("aw:v1:writes", JSON.stringify([write]));
  const view = render(<Journal projectsUnavailable projects={projects} onRetry={vi.fn()} />);
  expect(screen.getByRole("article")).not.toHaveTextContent(/受限数据|待发送的正文|secret-key/);
  expect(screen.getByRole("button", { name: "重试原请求" })).toBeDisabled();
  view.rerender(<Journal projects={projects} onRetry={vi.fn()} />);
  expect(screen.getByRole("article")).toHaveAccessibleName(/受限数据/);
  expect(screen.getByText("待发送的正文")).toBeVisible();
  expect(screen.getByRole("button", { name: "重试原请求" })).toBeEnabled();
});
