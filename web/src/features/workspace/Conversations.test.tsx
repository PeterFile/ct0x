import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeAll, expect, it, vi } from "vitest";
import { pendingWrites } from "../../api/client";
import type { BotConversation, Channel, ConversationIndex, DirectChat, Project } from "../../api/types";
import { setLocale } from "../../i18n";
import { stubDialogMethods } from "../../test/dialog";
import { ProjectTree } from "./ProjectTree";
import { writeDetails } from "./writeDetails";

beforeAll(stubDialogMethods);
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  localStorage.clear();
});

const created_at = "2026-12-28T13:00:00Z";
const projects: Project[] = ["日历", "迭代", "未归属项目", "未归属项目"].map((name, i) => ({
  id: "p" + i, name, unassigned: i >= 2, workspace_id: "workspace", node_id: "node", created_at,
}));
const bot: BotConversation = { id: "lin", name: "小林", avatar: { shape: "cloud", tint: "blue" }, primary_chat_id: "d", last_message: "第一段的最新回复" };
const chats: DirectChat[] = ["校对", "支线", "设计稿"].map((title, i) => ({
  id: ["d", "d2", "d3"][i], title, bot_id: bot.id, bot_name: bot.name, bot_avatar: bot.avatar, unread: 0,
  project_id: i === 2 ? "p1" : undefined, created_at, updated_at: created_at,
}));
const channels: Channel[] = Array.from({ length: 15 }, (_, i) => ({
  project_id: i < 2 ? "p0" : i < 13 ? "p1" : "p" + (i - 11), id: "c" + i, name: "讨论 " + i, created_at,
}));
const button = (name: string) => screen.getByRole("button", { name });
const views = () => within(screen.getByRole("group", { name: "会话导航" }));
const group = (name: string) => screen.getByRole("region", { name });
const labels = (parent: HTMLElement) => Array.from(parent.querySelectorAll("button.tree-channel"), node => node.getAttribute("aria-label"));
const channelRows = channels.map(channel => ({ channel, pinned: false }));
const items = [{ direct_chat_id: "d2", pinned: true }, channelRows[0], { direct_chat_id: "d", pinned: false },
  { ...channelRows[1], pinned: true }, { direct_chat_id: "d3", pinned: false }, ...channelRows.slice(2)];

function fixture(initial: ConversationIndex = { bots: [bot], items }, directChats = chats) {
  const direct = { chats: directChats, open: vi.fn(), refresh: vi.fn(), refreshProjects: vi.fn(), manageBots: vi.fn(),
    botRevision: 0, projectRevision: 0, providerRevision: 0 };
  const actions = { onMutation: vi.fn(), onProject: vi.fn(), onChannel: vi.fn(), onDeleted: vi.fn(), onOpenMembers: vi.fn() };
  const tree = (conversations: ConversationIndex, conversationError?: string) => <ProjectTree
    {...actions} projects={projects} direct={direct} projectId="p0" channelId="c0" conversations={conversations}
    currentSubarea={{ title: "计划", onSelect: vi.fn() }} conversationError={conversationError} />;
  const view = render(tree(initial));
  return { ...actions, direct, update: (next: ConversationIndex, error?: string) => view.rerender(tree(next, error)) };
}

it("英文会话导航保留频道、私聊原名和置顶分组，归档写入仍需核对原范围", async () => {
  try {
    await setLocale("en-US");
    fixture();
    expect(labels(group("Pinned"))).toEqual(["Direct chat 支线", "讨论 1"]);
    expect(button("Subarea 计划")).toBeVisible();
    expect(button("Projects")).toBeVisible();
    const context = { projects: [{ ...projects[0], archived_at: created_at }] };
    const write = { key: "original", path: "/api/v1/projects/p0", method: "PATCH" } as const;
    expect(writeDetails({ ...write, body: { name: "恢复" } }, context)).toMatchObject({
      action: "Edit", summary: "恢复", blocked: "The original scope was archived. Check the project or channel.",
    });
    expect(writeDetails({ ...write, body: { archived: false } }, context)).toMatchObject({ action: "Restore", blocked: "" });
  } finally {
    await setLocale("zh-CN");
  }
});

it.each([0, 5, 8, 10, 15])("最近 %i 条按 5、10 和全部逐级浏览", total => {
  fixture({ bots: [], items: channelRows.slice(0, total) });
  expect(views().getByRole("button", { name: "会话", pressed: true })).toBeVisible();
  expect(labels(group("最近会话"))).toHaveLength(Math.min(5, total));
  if (!total) expect(group("最近会话")).toHaveTextContent("暂无最近会话");
  expect(!!screen.queryByRole("button", { name: "展开" })).toBe(total > 5);
  if (total <= 5) return;
  fireEvent.click(button("展开"));
  expect(labels(group("最近会话"))).toHaveLength(Math.min(10, total));
  expect(button("讨论 5")).toHaveFocus();
  expect(!!screen.queryByRole("button", { name: "查看全部会话" })).toBe(total > 10);
  if (total <= 10) return;
  fireEvent.click(button("查看全部会话"));
  expect(button("返回会话")).toHaveFocus();
  expect(labels(screen.getByRole("navigation", { name: "项目与频道" }))).toHaveLength(total);
  fireEvent.click(button("返回会话"));
  expect(button("查看全部会话")).toHaveFocus();
});

it("全部会话缩短后返回时，焦点回到会话分段按钮", () => {
  const { update } = fixture();
  fireEvent.click(button("展开"));
  fireEvent.click(button("查看全部会话"));
  update({ bots: [bot], items: channelRows.slice(0, 2) });
  fireEvent.click(button("返回会话"));
  expect(views().getByRole("button", { name: "会话", pressed: true })).toHaveFocus();
});

it("频道与私聊按后端顺序混排，置顶不挤占最近，展开后全部会话仍按消息时间", () => {
  const { update } = fixture();
  expect(labels(group("置顶"))).toEqual(["私聊 支线", "讨论 1"]);
  expect(labels(group("最近会话"))).toEqual(["讨论 0", "私聊 校对", "私聊 设计稿", "讨论 2", "讨论 3"]);
  expect(button("私聊 支线").firstElementChild).toHaveTextContent("支线");
  expect(button("讨论 0").firstElementChild).toHaveTextContent("讨论 0");
  expect(button("私聊 校对").firstElementChild).toHaveTextContent("校对");
  expect(button("私聊 校对")).toHaveAccessibleDescription("小林");
  fireEvent.click(button("置顶"));
  expect(screen.queryByRole("button", { name: "私聊 支线" })).toBeNull();
  fireEvent.click(button("置顶"));
  fireEvent.click(button("展开"));
  fireEvent.click(button("查看全部会话"));
  expect(labels(screen.getByRole("navigation", { name: "项目与频道" })).slice(0, 5)).toEqual(
    ["私聊 支线", "讨论 0", "私聊 校对", "讨论 1", "私聊 设计稿"]);
  update({ bots: [bot], items: [...items].reverse() }, "网络中断");
  expect(screen.getByRole("alert")).toHaveTextContent("会话读取失败");
  expect(labels(screen.getByRole("navigation", { name: "项目与频道" }))[0]).toBe("讨论 14");
});

it("项目分组独立展开，空白合并，跨项目的管理与跳转只针对所选行", async () => {
  const send = vi.fn(async (_path: string) => Response.json({ items: [] }));
  vi.stubGlobal("fetch", send);
  const { onChannel, onProject } = fixture();
  fireEvent.click(button("项目"));
  fireEvent.click(button("迭代"));
  expect(button("日历")).toHaveAttribute("aria-expanded", "true");
  expect(button("迭代")).toHaveAttribute("aria-expanded", "true");
  expect(labels(group("迭代"))[0]).toBe("私聊 设计稿");
  expect(button("子区 计划")).toBeVisible();
  fireEvent.click(button("未归属项目"));
  expect(labels(group("未归属项目"))).toEqual(["讨论 13", "讨论 14"]);
  expect(screen.queryByRole("button", { name: "管理项目 未归属项目" })).toBeNull();
  expect(onProject).not.toHaveBeenCalled();
  fireEvent.click(button("讨论 3"));
  expect(onChannel).toHaveBeenCalledWith("p1", "c3");
  const trigger = button("管理频道 讨论 3");
  fireEvent.click(trigger);
  await waitFor(() => expect(send).toHaveBeenCalledTimes(2));
  expect(send.mock.calls.every(args => String(args[0]).includes("/projects/p1/channels/c3/"))).toBe(true);
  expect(screen.queryByRole("button", { name: "添加成员" })).toBeNull();
  const dialog = screen.getByRole("dialog", { name: "频道设置" });
  fireEvent.click(within(dialog).getByRole("button", { name: "关闭弹窗" }));
  expect(trigger).toHaveFocus();
  fireEvent.click(button("返回会话"));
  expect(button("项目")).toHaveFocus();
});

it("置顶频道和取消置顶私聊都发送明确范围，收到回执才刷新目录", async () => {
  const writes: unknown[] = [];
  vi.stubGlobal("fetch", async (path: string, init: RequestInit) => {
    const body = JSON.parse(String(init.body));
    writes.push({ path, method: init.method, body });
    return Response.json(body);
  });
  const { onMutation, direct } = fixture();
  fireEvent.click(button("置顶 讨论 0"));
  await waitFor(() => expect(onMutation).toHaveBeenCalledWith("channel"));
  fireEvent.click(button("取消置顶 支线"));
  await waitFor(() => expect(direct.refresh).toHaveBeenCalledOnce());
  expect(writes).toEqual([
    { path: "/api/v1/conversations/pin", method: "PUT", body: { project_id: "p0", channel_id: "c0", pinned: true } },
    { path: "/api/v1/conversations/pin", method: "PUT", body: { direct_chat_id: "d2", pinned: false } },
  ]);
  expect(pendingWrites()).toEqual([]);
});

it("方向键只移动焦点，激活空 Bot 列表后没有新建私聊入口", () => {
  fixture({ items: [], bots: [] });
  expect(views().getAllByRole("button")).toHaveLength(2);
  expect(screen.queryByRole("button", { name: "新建私聊" })).toBeNull();
  fireEvent.keyDown(button("会话"), { key: "ArrowRight" });
  expect(button("Bot")).toHaveFocus();
  expect(button("Bot")).toHaveAttribute("aria-pressed", "false");
  expect(button("最近会话")).toBeVisible();
  fireEvent.click(button("Bot"));
  expect(button("Bot")).toHaveAttribute("aria-pressed", "true");
  expect(screen.getByText("暂无 Bot")).toBeVisible();
  expect(screen.queryByRole("button", { name: "新建私聊" })).toBeNull();
});

it("Bot 只展示主聊摘要，已有主聊直接进入，缺少主聊时创建，不可见时不创建替代会话", async () => {
  const send = vi.fn(async () => Response.json({ id: "new", bot_id: "new-bot" }));
  vi.stubGlobal("fetch", send);
  const { direct } = fixture({ items, bots: [bot, { ...bot, id: "new-bot", name: "新同事", primary_chat_id: undefined, last_message: undefined },
    { ...bot, id: "old", name: "已归档", primary_chat_id: undefined, primary_unavailable: true, last_message: undefined }] });
  fireEvent.click(button("Bot"));
  expect(screen.queryByRole("button", { name: "新建私聊" })).toBeNull();
  expect(button("新同事")).toHaveTextContent(/^新同事$/);
  expect(button("小林")).toHaveTextContent("第一段的最新回复");
  expect(screen.queryByText("支线")).toBeNull();
  fireEvent.click(button("小林"));
  expect(direct.open).toHaveBeenCalledWith("d");
  fireEvent.click(button("已归档"));
  expect(screen.getByRole("alert")).toHaveTextContent("主会话所属项目暂不可用");
  expect(send).not.toHaveBeenCalled();
  fireEvent.click(button("小林"));
  expect(screen.queryByRole("alert")).toBeNull();
  fireEvent.click(button("新同事"));
  await waitFor(() => expect(direct.open).toHaveBeenCalledWith("new"));
  expect(send).toHaveBeenCalledWith("/api/v1/bots/new-bot/primary-chat", expect.objectContaining({ method: "POST" }));
});

it("Bot 只使用主聊的最后消息时间和未读，其他私聊更活跃也不会替换它", () => {
  vi.useFakeTimers({ toFake: ["Date"], now: new Date(2026, 11, 29, 10, 30) });
  const index = (time: string): ConversationIndex => ({ bots: [bot], items: [
    { direct_chat_id: "d2", pinned: false, last_message_at: "2026-12-29T10:29:00" },
    { direct_chat_id: "d", pinned: false, last_message_at: time },
  ] });
  const { update } = fixture(index("2026-12-29T08:36:00"), [{ ...chats[1], unread: 9 }, { ...chats[0], unread: 2 }]);
  fireEvent.click(button("Bot"));
  const row = button("小林");
  expect(row).toHaveAttribute("aria-description", "2 条未读，第一段的最新回复");
  expect(within(row).getByText("08:36")).toHaveAttribute("datetime", "2026-12-29T08:36:00");
  update(index("2026-12-28T23:59:00"));
  expect(row).toHaveTextContent("昨天");
  update(index("2026-12-24T12:00:00"));
  expect(row).toHaveTextContent("周四");
  update(index("2026-12-22T12:00:00"));
  expect(row).toHaveTextContent("12/22");
  update(index("invalid"));
  expect(row).toHaveTextContent(/^小林第一段的最新回复$/);
});

it("错配回执保留原请求，日志区分主聊与置顶", async () => {
  vi.stubGlobal("fetch", async () => Response.json({ id: "other", bot_id: "other-bot" }));
  const { direct } = fixture({ items, bots: [{ ...bot, primary_chat_id: undefined }] });
  fireEvent.click(button("置顶 校对"));
  expect(await screen.findByRole("alert")).toHaveTextContent("置顶回执");
  fireEvent.click(button("Bot"));
  fireEvent.click(button("小林"));
  await screen.findByText(/主会话回执/);
  expect(direct.open).not.toHaveBeenCalled();
  const log = pendingWrites().map(write => writeDetails(write, { directChats: chats }));
  expect(log.map(item => item.action)).toEqual(["置顶会话", "打开主会话"]);
  expect(log[0].target).toContain("私聊 校对");
});

it("本地检索保留组合输入，支持方向键和回车，取消后还原焦点", () => {
  const send = vi.fn();
  vi.stubGlobal("fetch", send);
  const { onChannel, onProject, direct } = fixture();
  const origin = button("搜索");
  expect(button("讨论 0").querySelector("svg")).toBeNull();
  fireEvent.click(origin);
  const input = screen.getByRole("combobox");
  expect(input).toHaveFocus();
  expect(screen.getByRole("option", { name: "讨论 0 日历" }).querySelector("svg")).toBeNull();
  expect(screen.getByRole("option", { name: "日历 项目" }).querySelector("svg")).not.toBeNull();
  fireEvent.compositionStart(input);
  fireEvent.change(input, { target: { value: "讨论 1" } });
  fireEvent.keyDown(input, { key: "Enter", isComposing: true });
  expect(onChannel).not.toHaveBeenCalled();
  fireEvent.compositionEnd(input);
  fireEvent.keyDown(input, { key: "ArrowDown" });
  fireEvent.keyDown(input, { key: "ArrowDown" });
  fireEvent.keyDown(input, { key: "ArrowUp" });
  expect(screen.getByRole("option", { selected: true })).toHaveTextContent("讨论 10");
  fireEvent.keyDown(input, { key: "Enter" });
  expect(onChannel).toHaveBeenCalledWith("p1", "c10");
  fireEvent.click(origin);
  fireEvent.change(input, { target: { value: "迭代" } });
  fireEvent.keyDown(input, { key: "Enter" });
  expect(onProject).toHaveBeenCalledWith("p1");
  fireEvent.click(origin);
  fireEvent.change(input, { target: { value: "小林" } });
  fireEvent.keyDown(input, { key: "Enter" });
  expect(direct.open).toHaveBeenCalledWith("d");
  fireEvent.click(origin);
  fireEvent.change(input, { target: { value: "不存在" } });
  expect(within(screen.getByRole("dialog")).getByRole("status")).toHaveTextContent("没有匹配的结果");
  fireEvent.keyDown(input, { key: "Escape" });
  expect(origin).toHaveFocus();
  expect(send).not.toHaveBeenCalled();
});
