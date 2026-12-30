import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { pendingWrites } from "../../api/client";
import type { ConversationIndex, Project } from "../../api/types";
import { stubDialogMethods } from "../../test/dialog";
import { QuickChannel } from "./QuickChannel";
import { Journal } from "./Journal";

stubDialogMethods();

const projects: Project[] = ["研发", "设计", "未归属项目", "旧版"].map((name, index) => ({
  id: "p" + index, name, workspace_id: "w", node_id: "n", created_at: "2026-01-01",
  archived_at: index === 3 ? "2026-02-03" : undefined, unassigned: index === 2,
}));
const bots = ["阿辰", "小岚"].map((name, i) => ({ id: "b" + i, name, avatar: { shape: "cloud", tint: "blue" } }));
const channel = (id: string, project_id: string, at?: string, archived_at?: string) => ({
  channel: { id, name: id, project_id, created_at: "2026-01-02", archived_at },
  pinned: false, last_user_message_at: at,
});
const history: ConversationIndex = {
  items: [
    { direct_chat_id: "direct", pinned: true, last_message_at: "2026-03-04T00:00:00Z" },
    channel("notice", "p0"),
    channel("archived", "p0", "2026-02-03T18:30:00Z", "2026-02-04"),
    channel("blank", "p2", "2026-02-03T18:00:00Z"),
    channel("gone", "p3", "2026-02-03T17:00:00Z"),
    channel("removed", "p0", "2026-02-03T16:00:00Z"),
    channel("old", "p0", "2026-02-03T15:00:00Z"),
    channel("last", "p1", "2026-02-03T15:00:00.000005Z"),
  ], bots,
};
const empty: ConversationIndex = { items: [], bots };
const props = {
  projects, conversations: history, removedScopes: new Set(["/api/v1/projects/p0/channels/removed"]),
  onCreated: vi.fn(), onRefresh: vi.fn(),
};
const path = "/api/v1/quick-channels";
const result = (id: string, project_id: string) => ({ id, project_id, name: "新频道", created_at: "2026-02-10" });
const button = (name: string) => screen.getByRole("button", { name });
const click = (name: string) => fireEvent.click(button(name));
const change = (value: string) => fireEvent.change(screen.getByRole("combobox", { name: "选择项目" }), { target: { value } });

afterEach(() => {
  vi.unstubAllGlobals();
  vi.clearAllMocks();
  localStorage.clear();
});

it("在最后发言的可用频道所属项目里连续创建并进入两个同名新频道", async () => {
  const send = vi.fn().mockResolvedValueOnce(Response.json(result("first", "p1")))
    .mockResolvedValueOnce(Response.json(result("second", "p1")));
  vi.stubGlobal("fetch", send);
  render(<QuickChannel {...props} />);
  click("新建");
  expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  await waitFor(() => expect(props.onCreated).toHaveBeenCalledWith(result("first", "p1")));
  click("新建");
  await waitFor(() => expect(props.onCreated).toHaveBeenCalledWith(result("second", "p1")));
  expect(send).toHaveBeenCalledTimes(2);
  for (const [url, init] of send.mock.calls) {
    expect(url).toBe(path);
    expect(init.method).toBe("POST");
    expect(JSON.parse(init.body)).toEqual({ project_id: "p1" });
  }
  expect(send.mock.calls[0][1].headers["Idempotency-Key"]).not.toBe(send.mock.calls[1][1].headers["Idempotency-Key"]);
});

it("没有发言记录时选择空白会话和成员，取消后焦点回到新建", async () => {
  const send = vi.fn().mockResolvedValue(Response.json(result("blank", "blank-project")));
  vi.stubGlobal("fetch", send);
  render(<QuickChannel {...props} conversations={empty} />);
  click("新建");
  const modal = screen.getByRole("dialog", { name: "新建会话" });
  expect(screen.getByRole("combobox")).toHaveFocus();
  expect(within(modal).queryByRole("option", { name: "未归属项目" })).toBeNull();
  expect(within(modal).queryByRole("option", { name: "旧版" })).toBeNull();
  fireEvent(modal, new Event("cancel", { cancelable: true }));
  expect(button("新建")).toHaveFocus();
  click("新建");
  fireEvent.click(screen.getByRole("checkbox", { name: "小岚" }));
  click("创建会话");
  await waitFor(() => expect(props.onCreated).toHaveBeenCalledWith(result("blank", "blank-project")));
  expect(JSON.parse(send.mock.calls[0][1].body)).toEqual({ bot_ids: ["b1"] });
});

it("下拉选择已有项目后锁定目标，项目归档或成员移除不会改建到其他项目", async () => {
  const send = vi.fn().mockResolvedValue(Response.json(result("first", "p0")));
  vi.stubGlobal("fetch", send);
  const { rerender } = render(<QuickChannel {...props} />);
  click("选择项目和成员");
  expect(screen.getByRole("combobox")).toHaveValue("p1");
  change("p0");
  fireEvent.click(screen.getByRole("checkbox", { name: "小岚" }));
  fireEvent.click(screen.getByRole("checkbox", { name: "阿辰" }));
  rerender(<QuickChannel {...props} projects={projects.slice(1)} />);
  expect(button("创建会话")).toBeDisabled();
  rerender(<QuickChannel {...props} conversations={{ ...history, bots: bots.slice(1) }} />);
  expect(button("创建会话")).toBeDisabled();
  expect(send).not.toHaveBeenCalled();
  rerender(<QuickChannel {...props} />);
  click("创建会话");
  await waitFor(() => expect(props.onCreated).toHaveBeenCalledWith(result("first", "p0")));
  expect(JSON.parse(send.mock.calls[0][1].body)).toEqual({ project_id: "p0", bot_ids: ["b0", "b1"] });
});

it("选择真实目录后仅提交根目录，不混用已有项目", async () => {
  const send = vi.fn(async (url: string, _init: RequestInit) => {
    if (url === path) return Response.json(result("first", "folder-project"));
    return Response.json({ path: "/本机/项目", node_id: "n", selectable: true, items: [], truncated: false });
  });
  vi.stubGlobal("fetch", send);
  render(<QuickChannel {...props} />);
  click("选择项目和成员");
  change("folder");
  expect(button("创建会话")).toBeDisabled();
  click("浏览本机目录");
  await screen.findByRole("dialog", { name: "选择本机目录" });
  await waitFor(() => expect(button("选择当前目录")).toBeEnabled());
  click("选择当前目录");
  expect(button("浏览本机目录")).toHaveFocus();
  click("创建会话");
  await waitFor(() => expect(props.onCreated).toHaveBeenCalledWith(result("first", "folder-project")));
  expect(JSON.parse(String(send.mock.calls.at(-1)![1].body))).toEqual({ root_path: "/本机/项目" });
});

it("读取失败时允许重试，不把失败当作没有聊天记录", async () => {
  render(<QuickChannel {...props} error="目录读取失败" />);
  click("新建");
  expect(screen.getByText(/目录读取失败/)).toBeVisible();
  expect(button("创建会话")).toBeDisabled();
  click("重新读取");
  expect(props.onRefresh).toHaveBeenCalledOnce();
});

it("错误回执保留原请求，写入待确认只按相同项目和幂等键重放", async () => {
  const send = vi.fn().mockResolvedValueOnce(Response.json(result("outside", "p0")))
    .mockResolvedValueOnce(Response.json(result("right", "p1")));
  vi.stubGlobal("fetch", send);
  const { unmount } = render(<QuickChannel {...props} />);
  click("新建");
  await screen.findByText(/回执与原请求不符/);
  expect(props.onCreated).not.toHaveBeenCalled();
  expect(pendingWrites()).toHaveLength(1);
  unmount();
  const retry = vi.fn();
  render(<Journal projects={projects} onRetry={retry} />);
  expect(screen.getByRole("article", { name: /设计.*新建会话/ })).toBeVisible();
  click("重试原请求");
  await waitFor(() => expect(retry).toHaveBeenCalledOnce());
  expect(send.mock.calls[0][1].body).toBe(send.mock.calls[1][1].body);
  expect(send.mock.calls[0][1].headers["Idempotency-Key"]).toBe(send.mock.calls[1][1].headers["Idempotency-Key"]);
  expect(pendingWrites()).toHaveLength(0);
});

it("隔离群聊与项目，至少选择两人，最多六人，并按群聊回执核验创建结果", async () => {
  const choices = Array.from({ length: 7 }, (_, i) => ({ ...bots[0], id: "member-" + i, name: "伙伴" + i }));
  const send = vi.fn().mockResolvedValue(Response.json({ ...result("group", "standalone"), name: "选题会", bot_group: true }));
  vi.stubGlobal("fetch", send);
  render(<QuickChannel {...props} conversations={{ ...history, bots: choices }} />);
  click("选择项目和成员");
  expect(screen.getByRole("combobox")).toHaveValue("p1");
  click("Bot 群聊");
  expect(screen.queryByRole("combobox", { name: "选择项目" })).toBeNull();
  expect(button("创建群聊")).toBeDisabled();
  fireEvent.change(screen.getByRole("textbox", { name: "群聊名称" }), { target: { value: " 选题会 " } });
  const option = (i: number) => screen.getByRole("checkbox", { name: "伙伴" + i });
  fireEvent.click(option(0));
  expect(button("创建群聊")).toBeDisabled();
  fireEvent.click(option(1));
  expect(button("创建群聊")).toBeEnabled();
  for (let i = 2; i < 6; i++) fireEvent.click(option(i));
  expect(option(6)).toBeDisabled();
  fireEvent.click(option(3));
  expect(option(6)).toBeEnabled();
  fireEvent.click(option(6));
  click("创建群聊");
  await waitFor(() => expect(props.onCreated).toHaveBeenCalledWith(expect.objectContaining({ bot_group: true, name: "选题会" })));
  expect(JSON.parse(send.mock.calls[0][1].body)).toEqual({
    bot_group: true, group_name: "选题会", bot_ids: ["member-0", "member-1", "member-2", "member-4", "member-5", "member-6"],
  });
});

it("普通同名频道回执不能当作群聊创建成功", async () => {
  const send = vi.fn().mockResolvedValue(Response.json({ ...result("wrong", "outside"), name: "新群聊" }));
  vi.stubGlobal("fetch", send);
  render(<QuickChannel {...props} />);
  click("选择项目和成员");
  click("Bot 群聊");
  for (const bot of bots) fireEvent.click(screen.getByRole("checkbox", { name: bot.name }));
  click("创建群聊");
  expect(await screen.findByText(/回执与原请求不符/)).toBeVisible();
  expect(props.onCreated).not.toHaveBeenCalled();
  expect(pendingWrites()).toHaveLength(1);
});
