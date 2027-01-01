import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeAll, expect, it, vi } from "vitest";
import type { Channel, Project } from "../../api/types";
import { pendingWrites } from "../../api/client";
import { writeDetails } from "./writeDetails";
import { holdDialogExit, stubDialogMethods } from "../../test/dialog";
import { summarizeInbox } from "../inbox/inboxData";
import type { ComponentProps, ReactElement } from "react";
import { ProjectTree as Tree, projectMarks } from "./ProjectTree";

beforeAll(stubDialogMethods);

function ProjectTree({ channels = [], ...props }: ComponentProps<typeof Tree> & { channels?: Channel[] }) {
  return <Tree {...props} conversations={{ bots: [], items: channels.map(channel => ({ channel, pinned: false })) }} />;
}

function renderProjects(node: ReactElement) {
  const view = render(node);
  fireEvent.click(screen.getByRole("button", { name: "项目" }));
  return view;
}

const projects: Project[] = [
  { id: "p1", workspace_id: "w1", node_id: "n1", name: "核心平台", created_at: "2026-01-01T00:00:00Z" },
  { id: "p2", workspace_id: "w1", node_id: "n1", name: "计费中心", created_at: "2026-01-02T00:00:00Z" },
];

const channels: Channel[] = [
  { id: "c1", project_id: "p1", name: "架构评审", created_at: "2026-01-01T00:00:00Z" },
];

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
});

function botTree(primary = false) {
  const direct = { chats: [], open: vi.fn(), refresh: vi.fn(), refreshProjects: vi.fn(), manageBots: vi.fn(),
    botRevision: 0, projectRevision: 0, providerRevision: 0 };
  const actions = { onChannel: vi.fn(), onProject: vi.fn(), onMutation: vi.fn(), onDeleted: vi.fn(), onBotTarget: vi.fn() };
  const conversations = { bots: [{ id: "round", name: "小圆", primary, avatar: { shape: "cloud", tint: "blue" } }], items: [{ channel: channels[0], pinned: false }] };
  const tree = (botVisit = 0, leaveBot?: (action: () => void) => void) => <Tree {...actions} direct={direct}
    projects={projects} conversations={conversations} quickCreate={<button>新建</button>} botVisit={botVisit} leaveBot={leaveBot} />;
  return { tree, ...actions, direct };
}

it("同一列表区分群聊、只读交接和普通私聊", () => {
  const { direct, onChannel, onProject, onMutation, onDeleted } = botTree();
  const group = { ...channels[0], name: "周报群", bot_group: true };
  const chat = { id: "original", title: "原聊", bot_id: "round", bot_name: "小圆", bot_avatar: { shape: "leaf", tint: "cyan" },
    unread: 0, created_at: "2026-01-01", updated_at: "2026-01-01" };
  const chats = [chat, { ...chat, id: "delivery", title: "收件记录", handoff: true }, { ...chat, id: "retired", title: "已删项目", read_only: true }];
  const items = [{ channel: group, pinned: false }, ...chats.map(c => ({ direct_chat_id: c.id, pinned: false }))];
  render(<Tree projects={projects} conversations={{ bots: [], items }} direct={{ ...direct, chats }}
    onProject={onProject} onChannel={onChannel} onMutation={onMutation} onDeleted={onDeleted} />);
  const groupRow = screen.getByRole("button", { name: "周报群" });
  expect(groupRow).toHaveAccessibleDescription("Bot 群聊");
  expect(groupRow.querySelector("svg")).not.toBeNull();
  for (const title of ["私聊 收件记录", "私聊 已删项目"]) {
    const row = screen.getByRole("button", { name: title });
    expect(row).toHaveAccessibleDescription("小圆，只读");
    expect(within(row).getByText("只读")).toBeVisible();
  }
  const original = screen.getByRole("button", { name: "私聊 原聊" });
  expect(original).toHaveAccessibleDescription("小圆");
  expect(within(original).queryByText("只读")).toBeNull();
});

it("只在确认工作区没有 Bot 后引导创建首个主 Bot", () => {
  const { onChannel, onProject, onMutation, onDeleted, onBotTarget } = botTree();
  const actions = { onChannel, onProject, onMutation, onDeleted, onBotTarget };
  const start = () => screen.queryByRole("button", { name: "创建第一个 Bot" });
  const { rerender } = render(<Tree {...actions} projects={projects} />);
  expect(start()).toBeNull();
  rerender(<ProjectTree {...actions} projects={projects} conversationError="网络中断" />);
  expect(start()).toBeNull();
  rerender(<ProjectTree {...actions} projects={projects} />);
  expect(start()).toHaveAccessibleDescription("它会成为工作区的主 Bot");
  fireEvent.click(start()!);
  expect(onBotTarget).toHaveBeenCalledWith({ kind: "new" });
  fireEvent.click(screen.getByRole("button", { name: "Bot" }));
  expect(start()).toBeVisible();
});

it("更换主 Bot 等待目录刷新，不打开私聊或提前移动星标", async () => {
  const { tree, onMutation, direct } = botTree();
  const send = vi.fn(async () => Response.json({ workspace_id: "w1", id: "round", primary: true }));
  vi.stubGlobal("fetch", send);
  const { rerender } = render(tree(1));
  const row = screen.getByRole("button", { name: "小圆" });
  expect(screen.queryByRole("button", { name: "创建第一个 Bot" })).toBeNull();
  fireEvent.keyDown(row, { key: "F10", shiftKey: true });
  fireEvent.click(screen.getByRole("menuitem", { name: "设为主 Bot" }));
  await waitFor(() => expect(onMutation).toHaveBeenCalledWith("bot"));
  expect(send).toHaveBeenCalledWith("/api/v1/bots/round/primary", expect.objectContaining({ method: "PUT" }));
  expect(row).not.toHaveAccessibleDescription("主 Bot");
  const updated = botTree(true);
  rerender(updated.tree(1));
  expect(row).toHaveAccessibleDescription("主 Bot");
  fireEvent.contextMenu(row);
  expect(screen.getByRole("menuitem", { name: "主 Bot" })).toBeDisabled();
  fireEvent.click(screen.getByRole("menuitem", { name: "工作日志" }));
  expect(updated.onBotTarget).toHaveBeenCalledWith({ kind: "log", id: "round" });
  expect(updated.direct.open).not.toHaveBeenCalled();
  expect(direct.open).not.toHaveBeenCalled();
  expect(pendingWrites()).toEqual([]);
});

it("切换主 Bot 收到其他 Bot 的回执时保留待核对写入", async () => {
  const { tree, onMutation } = botTree();
  vi.stubGlobal("fetch", async () => Response.json({ workspace_id: "w1", id: "other", primary: true }));
  render(tree(1));
  fireEvent.click(screen.getByRole("button", { name: "管理 小圆" }));
  fireEvent.click(screen.getByRole("menuitem", { name: "设为主 Bot" }));
  await screen.findByText(/主 Bot 回执与原请求不符/);
  expect(onMutation).not.toHaveBeenCalled();
  const writes = pendingWrites();
  expect(writes).toHaveLength(1);
  expect(writeDetails(writes[0], {})).toMatchObject({ action: "设为主 Bot", summary: "" });
});

it("Bot 页签切换顶部新建，进入和返回编辑时选择 Bot，普通刷新保持会话选择", () => {
  const { tree, onBotTarget } = botTree();
  const { rerender } = render(tree());
  const button = (name: string) => screen.getByRole("button", { name });
  expect(button("新建")).toBeVisible();
  fireEvent.click(button("Bot"));
  expect(screen.queryByRole("button", { name: "新建" })).toBeNull();
  fireEvent.click(button("新建 Bot"));
  fireEvent.click(button("从模板创建"));
  expect(onBotTarget.mock.calls).toEqual([[{ kind: "new" }], [{ kind: "copy" }]]);
  fireEvent.click(button("会话"));
  expect(button("新建")).toBeVisible();
  rerender(tree(1));
  expect(button("Bot")).toHaveAttribute("aria-pressed", "true");
  fireEvent.click(button("会话"));
  rerender(tree(1));
  expect(button("会话")).toHaveAttribute("aria-pressed", "true");
  rerender(tree(2));
  expect(button("新建 Bot")).toBeVisible();
});

it("从 Bot 菜单查工作日志不会新建私聊", () => {
  const { tree, onBotTarget, direct } = botTree();
  render(tree(1));
  fireEvent.click(screen.getByRole("button", { name: "管理 小圆" }));
  fireEvent.click(screen.getByRole("menuitem", { name: "工作日志" }));
  expect(onBotTarget).toHaveBeenCalledWith({ kind: "log", id: "round" });
  expect(direct.open).not.toHaveBeenCalled();
});

it("行尾菜单、右键与键盘都能管理 Bot，不创建主聊，退出菜单恢复焦点", () => {
  const send = vi.fn();
  vi.stubGlobal("fetch", send);
  const { tree, onBotTarget, direct } = botTree();
  render(tree(1));
  const row = screen.getByRole("button", { name: "小圆" });
  const more = screen.getByRole("button", { name: "管理 小圆" });
  fireEvent.click(more);
  const edit = screen.getByRole("menuitem", { name: "编辑 Bot" });
  expect(edit).toHaveFocus();
  fireEvent.click(edit);
  expect(more).toHaveFocus();
  fireEvent.contextMenu(row);
  fireEvent.click(screen.getByRole("menuitem", { name: "Bot 文档" }));
  fireEvent.keyDown(row, { key: "F10", shiftKey: true });
  fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape" });
  expect(row).toHaveFocus();
  expect(onBotTarget.mock.calls).toEqual([[{ kind: "edit", id: "round" }], [{ kind: "documents", id: "round" }]]);
  expect(send).not.toHaveBeenCalled();
  expect(direct.open).not.toHaveBeenCalled();
});

it("保留 Bot 草稿时不切换页签、搜索跳转或新建主聊，确认离开才提交", async () => {
  const send = vi.fn(async () => Response.json({ id: "chat", bot_id: "round" }));
  vi.stubGlobal("fetch", send);
  const { tree, onChannel, onProject, direct } = botTree();
  const leave = vi.fn<(action: () => void) => void>();
  render(tree(1, leave));
  const button = (name: string) => screen.getByRole("button", { name });
  fireEvent.click(button("会话"));
  expect(button("Bot")).toHaveAttribute("aria-pressed", "true");
  for (const name of ["架构评审", "核心平台", "小圆"]) {
    fireEvent.click(button("搜索"));
    const input = screen.getByRole("combobox");
    fireEvent.change(input, { target: { value: name } });
    fireEvent.keyDown(input, { key: "Enter" });
  }
  expect(onChannel).not.toHaveBeenCalled();
  expect(onProject).not.toHaveBeenCalled();
  fireEvent.contextMenu(button("小圆"));
  fireEvent.click(button("小圆"));
  expect(screen.queryByRole("menu")).toBeNull();
  expect(send).not.toHaveBeenCalled();
  expect(direct.open).not.toHaveBeenCalled();
  expect(leave).toHaveBeenCalledTimes(5);
  await act(async () => leave.mock.calls.at(-1)![0]());
  await vi.waitFor(() => expect(direct.open).toHaveBeenCalledExactlyOnceWith("chat"));
  expect(send).toHaveBeenCalledExactlyOnceWith("/api/v1/bots/round/primary-chat", expect.objectContaining({ method: "POST" }));
});

function footerLabels(dialog: HTMLElement) {
  const footer = dialog.querySelector("footer")!;
  return within(footer as HTMLElement).getAllByRole("button").map(button => button.textContent || button.getAttribute("aria-label"));
}

it.each(["创建空白项目", "从文件夹创建"])("取消%s后焦点回到空态中实际触发的操作", label => {
  renderProjects(<ProjectTree projects={[]} onProject={vi.fn()} onChannel={vi.fn()} onMutation={vi.fn()} onDeleted={vi.fn()} />);
  const origin = screen.getByRole("button", { name: label });
  fireEvent.click(origin);
  const dialog = screen.getByRole("dialog");
  expect(dialog).toHaveAttribute("open");
  fireEvent(dialog, new Event("cancel", { cancelable: true }));
  expect(origin).toHaveFocus();
});

it("只在成功读到空集合时合并创建入口，归档或读取失败保留原入口", () => {
  const actions = { onChannel: vi.fn(), onProject: vi.fn(), onMutation: vi.fn(), onDeleted: vi.fn() };
  const view = renderProjects(<ProjectTree {...actions} projects={[]} />);
  expect(screen.getByRole("heading", { name: "创建第一个项目", level: 2 })).toBeVisible();
  expect(screen.getByRole("button", { name: "创建空白项目" })).toBeVisible();
  expect(screen.getByRole("button", { name: "从文件夹创建" })).toBeVisible();
  expect(screen.queryByRole("button", { name: "新建项目" })).toBeNull();
  expect(screen.queryByRole("button", { name: "打开已有文件夹" })).toBeNull();
  view.rerender(<ProjectTree {...actions} projects={[{ ...projects[0], archived_at: projects[0].created_at }]} />);
  expect(screen.queryByText("创建空白项目")).toBeNull();
  expect(screen.getByRole("button", { name: "新建项目" })).toBeVisible();
  view.rerender(<ProjectTree {...actions} projects={projects} projectId="p1" channels={[]} />);
  expect(screen.queryByRole("button", { name: "在「核心平台」中新建频道" })).toBeNull();
  expect(screen.getByRole("button", { name: "创建第一个频道" })).toBeVisible();
  view.rerender(<ProjectTree {...actions} projects={projects} projectId="p1" channels={[]} error alerts={<p role="alert">频道读取失败</p>} />);
  expect(screen.queryByText("创建第一个频道")).toBeNull();
  expect(screen.getByRole("alert")).toHaveTextContent("频道读取失败");
});

it("选中归档频道会展开两级归档，单独收起频道不影响项目，切换项目后重置频道列表", () => {
  const archived = { ...projects[0], archived_at: projects[0].created_at };
  const channel = { ...channels[0], archived_at: channels[0].created_at };
  const props = { projects: [archived, projects[1]], onProject: vi.fn(), onChannel: vi.fn(), onMutation: vi.fn(), onDeleted: vi.fn() };
  const view = renderProjects(<ProjectTree {...props} projectId="p1" channels={[channel]} channelId="c1" />);
  const row = screen.getByRole("button", { name: channel.name });
  const toggle = screen.getByText("已归档频道");
  expect(row).toBeVisible();
  fireEvent.click(toggle);
  expect(row).not.toBeVisible();
  expect(screen.getByText(archived.name)).toBeVisible();
  fireEvent.click(toggle);
  fireEvent.click(screen.getByText("已归档项目"));
  expect(toggle).not.toBeVisible();
  fireEvent.click(screen.getByText("已归档项目"));
  expect(row).toBeVisible();
  fireEvent.click(row);
  expect(props.onChannel).toHaveBeenCalledExactlyOnceWith("p1", "c1");
  view.rerender(<ProjectTree {...props} projectId="p2" channels={[{ ...channel, id: "c2", project_id: "p2", name: "旧账" }]} />);
  expect(screen.getByText("旧账")).not.toBeVisible();
});

it("首个频道表单锁定原项目，失效时不改建其他项目", async () => {
  const send = vi.fn();
  vi.stubGlobal("fetch", send);
  const props = { projects, channels: [], onProject: vi.fn(), onChannel: vi.fn(), onMutation: vi.fn(), onDeleted: vi.fn() };
  const view = renderProjects(<ProjectTree {...props} projectId="p1" />);
  fireEvent.click(screen.getByText("创建第一个频道"));
  const modal = within(screen.getByRole("dialog", { name: "在「核心平台」中新建频道" }));
  const input = modal.getByRole("textbox", { name: "频道名称" });
  fireEvent.change(input, { target: { value: "进度" } });
  view.rerender(<ProjectTree {...props} projectId="p2" />);
  fireEvent.click(modal.getByRole("button", { name: "创建" }));
  expect(await modal.findByRole("alert")).toHaveTextContent("原项目已变更");
  expect(send).not.toHaveBeenCalled();
  expect(input).toHaveValue("进度");
});

it("新建表单仅有一处关闭，空白名称在原位重填，放弃前能继续编辑", () => {
  const send = vi.fn();
  vi.stubGlobal("fetch", send);
  renderProjects(<ProjectTree projects={projects} projectId="p1" channels={channels}
    onProject={vi.fn()} onChannel={vi.fn()} onMutation={vi.fn()} onDeleted={vi.fn()} />);
  fireEvent.click(screen.getByRole("button", { name: "核心平台" }));
  fireEvent.click(screen.getByRole("button", { name: "在「核心平台」中新建频道" }));
  const dialog = screen.getByRole("dialog", { name: "在「核心平台」中新建频道" });
  const form = within(dialog);
  const name = form.getByRole("textbox", { name: "频道名称" });
  const description = form.getByRole("textbox", { name: "简介（可选）" });
  expect(footerLabels(dialog)).toEqual(["创建"]);
  expect(description).not.toHaveAttribute("placeholder");
  fireEvent.change(name, { target: { value: "  " } });
  fireEvent.change(description, { target: { value: "本周访谈" } });
  description.focus();
  fireEvent.click(form.getByRole("button", { name: "创建" }));
  expect(name).toHaveFocus();
  expect(name).toHaveAccessibleDescription("请输入名称。");
  fireEvent.change(name, { target: { value: "周报" } });
  expect(form.queryByRole("alert")).toBeNull();
  fireEvent.click(form.getByRole("button", { name: "关闭弹窗" }));
  expect(form.getByText("关闭会放弃本次填写的内容。")).toBeVisible();
  fireEvent.click(form.getByRole("button", { name: "继续填写" }));
  expect(name).toHaveValue("周报");
  expect(description).toHaveValue("本周访谈");
  fireEvent.click(dialog);
  fireEvent.click(form.getByRole("button", { name: "放弃填写" }));
  expect(dialog).not.toBeVisible();
  expect(send).not.toHaveBeenCalled();
});

it("新建频道在组合输入与拖出时保留原稿，放弃后立即重开不会串用旧表单", async () => {
  renderProjects(<ProjectTree projects={projects} projectId="p1" channels={channels}
    onProject={vi.fn()} onChannel={vi.fn()} onMutation={vi.fn()} onDeleted={vi.fn()} />);
  const trigger = screen.getByRole("button", { name: "在「核心平台」中新建频道" });
  fireEvent.click(trigger);
  const dialog = screen.getByRole("dialog");
  const field = screen.getByRole("textbox", { name: "频道名称" });
  fireEvent.change(field, { target: { value: "旧稿" } });
  fireEvent.compositionStart(field);
  fireEvent(dialog, new Event("cancel", { cancelable: true }));
  fireEvent.compositionEnd(field);
  expect(screen.queryByRole("alert")).toBeNull();
  fireEvent.pointerDown(field);
  fireEvent.click(dialog, { detail: 1 });
  expect(screen.queryByRole("alert")).toBeNull();
  fireEvent(dialog, new Event("cancel", { cancelable: true }));
  expect(screen.getByRole("button", { name: "继续填写" })).toHaveFocus();
  fireEvent(dialog, new Event("cancel", { cancelable: true }));
  expect(field).toHaveFocus();
  expect(field).toHaveValue("旧稿");
  fireEvent(dialog, new Event("cancel", { cancelable: true }));
  const finish = holdDialogExit(dialog);
  fireEvent.click(screen.getByRole("button", { name: "放弃填写" }));
  expect(trigger).toHaveFocus();
  expect(field).toBeInTheDocument();
  fireEvent.click(trigger);
  const fresh = screen.getByRole("textbox", { name: "频道名称" });
  expect(fresh).toHaveValue("");
  fireEvent.change(fresh, { target: { value: "新稿" } });
  await act(async () => finish());
  expect(fresh).toHaveFocus();
  expect(fresh).toHaveValue("新稿");
});

it("目录选择只暂停项目表单，返回恢复原稿与焦点，创建期间不可取消或重复提交", async () => {
  const send = vi.fn().mockResolvedValueOnce(Response.json({
    node_id: "n1", path: "/example", selectable: true, items: [], truncated: false,
  })).mockResolvedValueOnce(Response.json({ ...projects[0], default_channel_id: "c1" }));
  vi.stubGlobal("fetch", send);
  const onChannel = vi.fn();
  renderProjects(<ProjectTree projects={[]} onProject={vi.fn()} onChannel={onChannel} onMutation={vi.fn()} onDeleted={vi.fn()} />);
  fireEvent.click(screen.getByRole("button", { name: "从文件夹创建" }));
  const dialog = screen.getByRole("dialog");
  const field = screen.getByRole("textbox", { name: "项目名称" });
  fireEvent.change(field, { target: { value: "核心平台" } });
  const browse = screen.getByRole("button", { name: "浏览本机目录" });
  fireEvent.click(browse);
  expect(dialog).not.toBeVisible();
  expect(await screen.findByDisplayValue("/example")).toHaveFocus();
  fireEvent.click(screen.getByRole("button", { name: "选择当前目录" }));
  expect(browse).toHaveFocus();
  expect(field).toHaveValue("核心平台");
  const create = screen.getByRole("button", { name: "创建" });
  fireEvent.click(create);
  fireEvent.click(create);
  fireEvent(dialog, new Event("cancel", { cancelable: true }));
  expect(dialog).toBeVisible();
  expect(create).toBeDisabled();
  await vi.waitFor(() => expect(onChannel).toHaveBeenCalledWith("p1", "c1"));
  expect(send).toHaveBeenCalledTimes(2);
  expect(JSON.parse(send.mock.calls[1][1].body)).toEqual({ name: "核心平台", root_path: "/example", create_default_channel: true });
});

it("项目设置保存时拒绝重复提交和取消，失败后可继续编辑，退场时可重新打开", async () => {
  let finishSave!: (response: Response) => void;
  const send = vi.fn(() => new Promise<Response>(resolve => { finishSave = resolve; }));
  vi.stubGlobal("fetch", send);
  renderProjects(<ProjectTree projects={projects} projectId="p1" channels={channels}
    onProject={vi.fn()} onChannel={vi.fn()} onMutation={vi.fn()} onDeleted={vi.fn()} />);
  const trigger = screen.getByRole("button", { name: "管理项目 核心平台" });
  fireEvent.click(trigger);
  const field = screen.getByRole("textbox", { name: "名称" });
  fireEvent.change(field, { target: { value: "旧稿" } });
  const save = screen.getByRole("button", { name: "保存项目" });
  fireEvent.click(save);
  const dialog = screen.getByRole("dialog", { busy: true });
  fireEvent.click(save);
  fireEvent.click(dialog);
  fireEvent(dialog, new Event("cancel", { cancelable: true }));
  expect(dialog).toBeVisible();
  expect(send).toHaveBeenCalledOnce();
  finishSave(Response.json({ error: { message: "名称重复" } }, { status: 409 }));
  expect(await screen.findByText("保存失败：名称重复")).toBeVisible();
  fireEvent(dialog, new Event("cancel", { cancelable: true }));
  expect(screen.getByRole("button", { name: "继续编辑" })).toHaveFocus();
  fireEvent(dialog, new Event("cancel", { cancelable: true }));
  expect(field).toHaveFocus();
  expect(field).toHaveValue("旧稿");
  const finish = holdDialogExit(dialog);
  fireEvent.click(screen.getByRole("button", { name: "关闭弹窗" }));
  fireEvent.click(screen.getByRole("button", { name: "放弃修改" }));
  expect(trigger).toHaveFocus();
  expect(field).toBeInTheDocument();
  fireEvent.click(trigger);
  await act(async () => finish());
  expect(screen.getByRole("textbox", { name: "名称" })).toHaveValue("核心平台");
  expect(screen.getByRole("textbox", { name: "名称" })).toHaveFocus();
});

it("折叠后恢复项目未读合计，隐藏来源不从合计消失，频道菜单可用键盘退出", () => {
  const source = { project_id: "p1", project_name: "核心平台", channel_id: "c1", channel_name: "架构评审", unread: 2, mentions: 0, through_message_id: "m1" };
  const props = { projects, channels, projectId: "p1", channelId: "c1", onProject: vi.fn(), onChannel: vi.fn(), onMutation: vi.fn(), onDeleted: vi.fn() };
  const view = renderProjects(<ProjectTree {...props} inbox={summarizeInbox([source])} />);
  const project = screen.getByRole("button", { name: "核心平台" });
  const channel = screen.getByRole("button", { name: "架构评审" });
  expect(project).not.toHaveTextContent("未读");
  expect(project).toHaveAccessibleDescription("2 条未读");
  expect(channel).toHaveTextContent("未读 2");
  fireEvent.click(screen.getByRole("button", { name: "核心平台" }));
  expect(project).toHaveTextContent("未读 2");
  expect(channel).not.toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "核心平台" }));
  view.rerender(<ProjectTree {...props} inbox={summarizeInbox([source, { ...source, channel_id: "hidden", unread: 1 }])} />);
  expect(project).toHaveTextContent("未读 3");
  fireEvent.keyDown(channel, { key: "F10", shiftKey: true });
  const menu = screen.getByRole("menu", { name: "频道 架构评审 操作" });
  fireEvent.keyDown(menu, { key: "Escape" });
  expect(channel).toHaveFocus();
});

it("项目与频道弹窗保持次主按钮顺序、单行删除确认标签与文本输入框，并可关闭删除提示", async () => {
  const send = vi.fn(async () => Response.json({ scope: { project_id: "p1" }, audit_id: "a1" }));
  vi.stubGlobal("fetch", send);
  const onDeleted = vi.fn();
  const inbox = summarizeInbox([
    { project_id: "p1", project_name: "核心平台", channel_id: "c1", channel_name: "架构评审", unread: 2, mentions: 0, through_message_id: "m1" },
  ]);
  const marks = projectMarks(projects);
  expect([...marks.values()].every(mark => mark.shape === 0)).toBe(true);

  renderProjects(<ProjectTree
    projects={projects}
    channels={channels}
    projectId="p1"
    inbox={inbox}
    onProject={vi.fn()}
    onChannel={vi.fn()}
    onMutation={vi.fn()}
    onDeleted={onDeleted}
  />);

  expect(screen.getByRole("button", { name: "核心平台" })).toHaveAttribute("data-unread", "true");
  expect(screen.getByRole("button", { name: "核心平台" })).toHaveAccessibleDescription("2 条未读");
  expect(screen.getByRole("button", { name: "架构评审" }).closest(".tree-scope-row")).toHaveAttribute("data-unread", "true");

  fireEvent.click(screen.getByRole("button", { name: "新建项目" }));
  const createDialog = screen.getByRole("dialog", { name: "新建空白项目" });
  expect(within(createDialog).getByRole("textbox", { name: "项目名称" })).toHaveAttribute("placeholder", "例如：核心平台");
  expect(within(createDialog).getByRole("textbox", { name: "项目名称" })).toHaveFocus();
  expect(within(createDialog).getByRole("button", { name: "关闭弹窗" })).toBeVisible();
  expect(footerLabels(createDialog)).toEqual(["创建"]);
  fireEvent.click(createDialog);
  expect(createDialog).not.toBeVisible();

  fireEvent.click(screen.getByRole("button", { name: "管理项目 核心平台" }));
  const settingsDialog = screen.getByRole("dialog", { name: "项目设置" });
  expect(footerLabels(settingsDialog)).toEqual(["归档", "归档说明", "保存项目"]);
  expect(screen.getByRole("button", { name: "关闭弹窗" })).toBeVisible();

  fireEvent.click(within(settingsDialog).getByRole("button", { name: "永久删除项目" }));
  const deleteDialog = screen.getByRole("dialog", { name: "永久删除项目" });
  expect(deleteDialog).toHaveTextContent("关联的私聊将保留为只读历史");
  expect(deleteDialog).toHaveTextContent("不再使用项目记忆和文件");
  expect(deleteDialog).toHaveTextContent("不能预览或下载");
  const confirmInput = within(deleteDialog).getByRole<HTMLInputElement>("textbox", { name: "输入名称 核心平台 确认" });
  expect(confirmInput.tagName).toBe("INPUT");
  expect(confirmInput).toHaveAttribute("type", "text");
  expect(confirmInput).toHaveAttribute("name", "confirm_name");
  expect(confirmInput).toHaveFocus();
  expect(confirmInput.labels).toHaveLength(1);
  expect(confirmInput.labels![0].querySelectorAll(":scope > span.ws-field-label")).toHaveLength(1);
  expect(confirmInput.labels![0]).toHaveTextContent("输入名称 核心平台 确认");
  expect(confirmInput).toBeRequired();
  expect(footerLabels(deleteDialog)).toEqual(["返回设置", "确认永久删除"]);

  const confirmButton = within(deleteDialog).getByRole("button", { name: "确认永久删除" });
  expect(confirmButton).toBeDisabled();
  fireEvent.change(confirmInput, { target: { value: "核心平台 " } });
  expect(confirmButton).toBeDisabled();
  expect(confirmInput).toHaveAccessibleDescription(/将永久删除.*请核对完整名称及首尾空格。/);
  expect(confirmInput).toBeInvalid();
  fireEvent.change(confirmInput, { target: { value: "核心平台" } });
  expect(confirmInput).toBeValid();
  expect(new FormData(confirmInput.form!).getAll("confirm_name")).toEqual(["核心平台"]);
  expect(confirmButton).toBeEnabled();

  fireEvent.click(confirmButton);
  const notice = await screen.findByText("核心平台已永久删除。");
  expect(notice).toBeVisible();
  expect(onDeleted).toHaveBeenCalledWith({ project_id: "p1" });
  fireEvent.click(screen.getByRole("button", { name: "关闭删除结果" }));
  expect(screen.queryByText("核心平台已永久删除。")).toBeNull();
});

it("频道右键菜单支持设置、归档与恢复、删除确认，并遵循已归档项目与 Esc 焦点恢复", async () => {
  const send = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input);
    if (init?.method === "PATCH") {
      if (url.endsWith("/c-fail")) {
        return Response.json({ error: { code: "conflict", message: "频道正在执行任务，暂无法归档。" } }, { status: 409 });
      }
      return Response.json({ id: "c1", project_id: "p1", name: "架构评审", created_at: "2026-01-01T00:00:00Z" });
    }
    if (url.includes("/members")) return Response.json({ items: [], next_cursor: "" });
    if (url.includes("/policy")) return Response.json({});
    return Response.json({});
  });
  vi.stubGlobal("fetch", send);
  const onMutation = vi.fn();

  const treeProjects: Project[] = [
    ...projects,
    { id: "p3", workspace_id: "w1", node_id: "n1", name: "历史项目", created_at: "2026-01-03T00:00:00Z", archived_at: "2026-02-01T00:00:00Z" },
  ];
  const treeChannels: Channel[] = [
    { id: "c1", project_id: "p1", name: "架构评审", created_at: "2026-01-01T00:00:00Z" },
    { id: "c-fail", project_id: "p1", name: "发布值守", created_at: "2026-01-02T00:00:00Z" },
    { id: "c2", project_id: "p1", name: "旧版讨论", created_at: "2026-01-03T00:00:00Z", archived_at: "2026-02-01T00:00:00Z" },
  ];

  const { rerender } = renderProjects(<ProjectTree
    projects={treeProjects}
    channels={treeChannels}
    projectId="p1"
    onProject={vi.fn()}
    onChannel={vi.fn()}
    onMutation={onMutation}
    onDeleted={vi.fn()}
  />);

  expect(screen.getByRole("button", { name: "管理频道 架构评审" })).toBeInTheDocument();
  const activeButton = screen.getByRole("button", { name: "架构评审" });
  const activeRow = activeButton.closest(".tree-scope-row") as HTMLElement;

  fireEvent.contextMenu(activeRow, { clientX: 80, clientY: 120 });
  expect(activeRow).toHaveAttribute("data-menu-open", "true");
  const menu = screen.getByRole("menu", { name: "频道 架构评审 操作" });
  expect(within(menu).getAllByRole("menuitem").map(item => item.textContent)).toEqual(["频道设置", "归档频道", "删除频道"]);
  expect(within(menu).getByText("架构评审")).toBeVisible();
  const separator = within(menu).getByRole("separator");
  expect(separator.previousElementSibling).toHaveTextContent("归档频道");
  expect(separator.nextElementSibling).toHaveTextContent("删除频道");

  fireEvent.keyDown(menu, { key: "Escape" });
  expect(screen.queryByRole("menu")).toBeNull();
  expect(activeRow).not.toHaveAttribute("data-menu-open");
  expect(activeButton).toHaveFocus();

  fireEvent.contextMenu(activeRow, { clientX: 80, clientY: 120 });
  fireEvent.click(screen.getByRole("menuitem", { name: "频道设置" }));
  expect(screen.queryByRole("menu")).toBeNull();
  const settingsDialog = screen.getByRole("dialog", { name: "频道设置" });
  expect(settingsDialog).toBeVisible();
  fireEvent.click(within(settingsDialog).getByRole("button", { name: "关闭弹窗" }));

  fireEvent.contextMenu(activeRow, { clientX: 80, clientY: 120 });
  fireEvent.click(screen.getByRole("menuitem", { name: "归档频道" }));
  await vi.waitFor(() => expect(onMutation).toHaveBeenCalledWith("channel"));
  const archiveCall = send.mock.calls.find(([url, init]) => String(url) === "/api/v1/projects/p1/channels/c1" && init?.method === "PATCH");
  expect(JSON.parse(String(archiveCall?.[1]?.body))).toEqual({ archived: true });

  const failRow = screen.getByRole("button", { name: "发布值守" }).closest(".tree-scope-row") as HTMLElement;
  fireEvent.contextMenu(failRow, { clientX: 80, clientY: 150 });
  fireEvent.click(screen.getByRole("menuitem", { name: "归档频道" }));
  const alert = await screen.findByRole("alert");
  expect(alert).toHaveAttribute("data-tone", "danger");
  expect(alert).toHaveTextContent("频道正在执行任务，暂无法归档。");
  expect(alert).toHaveTextContent("归档频道「发布值守」失败");
  const dismiss = within(alert).getByRole("button", { name: "关闭错误提示" });
  const project = screen.getByRole("button", { name: "核心平台" });
  Object.defineProperty(project, "getClientRects", { value: () => [project.getBoundingClientRect()] });
  dismiss.focus();
  fireEvent.click(dismiss);
  expect(screen.queryByRole("alert")).toBeNull();
  expect(project).toHaveFocus();

  fireEvent.contextMenu(activeRow, { clientX: 80, clientY: 120 });
  fireEvent.click(screen.getByRole("menuitem", { name: "删除频道" }));
  const deleteDialog = screen.getByRole("dialog", { name: "永久删除频道" });
  expect(deleteDialog).not.toHaveTextContent("关联的私聊");
  expect(deleteDialog).toBeVisible();
  expect(within(deleteDialog).getByRole("textbox", { name: "输入名称 架构评审 确认" })).toHaveFocus();
  fireEvent.click(within(deleteDialog).getByRole("button", { name: "关闭弹窗" }));

  const archivedRow = screen.getByRole("button", { name: "旧版讨论" }).closest(".tree-scope-row") as HTMLElement;
  fireEvent.contextMenu(archivedRow, { clientX: 80, clientY: 200 });
  const archivedMenu = screen.getByRole("menu", { name: "频道 旧版讨论 操作" });
  expect(within(archivedMenu).getAllByRole("menuitem").map(item => item.textContent)).toEqual(["频道设置", "恢复频道", "删除频道"]);
  fireEvent.click(within(archivedMenu).getByRole("menuitem", { name: "恢复频道" }));
  await vi.waitFor(() => expect(onMutation).toHaveBeenCalledTimes(2));
  const restoreCall = send.mock.calls.find(([url, init]) => String(url) === "/api/v1/projects/p1/channels/c2" && init?.method === "PATCH");
  expect(JSON.parse(String(restoreCall?.[1]?.body))).toEqual({ archived: false });

  rerender(<ProjectTree
    projects={treeProjects}
    channels={[{ id: "c3", project_id: "p3", name: "归档内频道", created_at: "2026-01-04T00:00:00Z" }]}
    projectId="p3"
    onProject={vi.fn()}
    onChannel={vi.fn()}
    onMutation={onMutation}
    onDeleted={vi.fn()}
  />);

  const inArchivedProjectRow = screen.getByRole("button", { name: "归档内频道" }).closest(".tree-scope-row") as HTMLElement;
  fireEvent.contextMenu(inArchivedProjectRow, { clientX: 80, clientY: 120 });
  const inArchivedMenu = screen.getByRole("menu", { name: "频道 归档内频道 操作" });
  expect(within(inArchivedMenu).getAllByRole("menuitem").map(item => item.textContent)).toEqual(["频道设置", "删除频道"]);
  expect(within(inArchivedMenu).getAllByRole("separator")).toHaveLength(1);

  rerender(<ProjectTree
    projects={treeProjects}
    channels={[]}
    projectId="p2"
    onProject={vi.fn()}
    onChannel={vi.fn()}
    onMutation={onMutation}
    onDeleted={vi.fn()}
  />);
  expect(screen.queryByRole("menu")).toBeNull();
});

it("删除核对与草稿分开，改名和清空简介只在保存后生效，归档只提交状态", async () => {
  const send = vi.fn().mockResolvedValueOnce(Response.json({ error: { message: "名称重复" } }, { status: 409 }))
    .mockResolvedValueOnce(Response.json({ ...projects[0], archived_at: "2026-02-01T12:00:00Z" }));
  vi.stubGlobal("fetch", send);
  const change = vi.fn();
  renderProjects(<ProjectTree projects={[{ ...projects[0], description: "原简介" }]} channels={channels} projectId="p1"
    onProject={vi.fn()} onChannel={vi.fn()} onMutation={change} onDeleted={vi.fn()} />);
  const click = (name: string) => fireEvent.click(screen.getByRole("button", { name }));
  click("管理项目 核心平台");
  fireEvent.change(screen.getByRole("textbox", { name: "名称" }), { target: { value: "  " } });
  click("保存项目");
  expect(screen.getByRole("textbox", { name: "名称" })).toHaveAccessibleDescription("请输入名称。");
  fireEvent.change(screen.getByRole("textbox", { name: "名称" }), { target: { value: "  研究  " } });
  fireEvent.change(screen.getByLabelText("简介"), { target: { value: "" } });
  expect(screen.getByRole("heading", { name: /项目设置.*核心平台/ })).toBeVisible();
  expect(screen.getByRole("button", { name: "归档" })).toHaveAccessibleDescription("归档不会保存上面的修改");
  click("永久删除项目");
  const confirmation = screen.getByLabelText("输入名称 核心平台 确认");
  expect(confirmation).not.toHaveAttribute("placeholder");
  expect(confirmation).toHaveAccessibleDescription(/全部频道.*审计记录.*本机项目目录/);
  fireEvent.change(confirmation, { target: { value: "研究" } });
  expect(screen.getByRole("button", { name: "确认永久删除" })).toBeDisabled();
  expect(confirmation).toHaveAccessibleDescription(/首尾空格/);
  click("返回设置");
  expect(screen.getByRole("textbox", { name: "名称" })).toHaveValue("  研究  ");
  expect(screen.getByLabelText("简介")).toHaveValue("");
  click("关闭弹窗");
  expect(screen.getByText("关闭会放弃未保存的修改。")).toBeVisible();
  click("继续编辑");
  expect(send).not.toHaveBeenCalled();
  click("保存项目");
  expect(await screen.findByText("保存失败：名称重复")).toBeVisible();
  click("归档");
  expect(screen.getByText("只归档，不保存本次修改。")).toBeVisible();
  expect(send).toHaveBeenCalledTimes(1);
  click("确认归档");
  await vi.waitFor(() => expect(change).toHaveBeenCalledWith("project"));
  expect(send.mock.calls.map(([path, req]) => [path, req.method, JSON.parse(req.body)])).toEqual([
    ["/api/v1/projects/p1", "PATCH", { name: "研究", description: "" }],
    ["/api/v1/projects/p1", "PATCH", { archived: true }],
  ]);
});

it("频道设置放弃草稿后等待弹窗退场，再打开频道成员", async () => {
  const onOpenMembers = vi.fn();
  vi.stubGlobal("fetch", async (url: string) => Response.json(url.includes("/members") ? { items: [] } : {}));
  renderProjects(<ProjectTree projects={projects} projectId="p1" channels={channels} channelId="c1" onOpenMembers={onOpenMembers}
    onProject={vi.fn()} onChannel={vi.fn()} onMutation={vi.fn()} onDeleted={vi.fn()} />);
  fireEvent.click(screen.getByRole("button", { name: "管理频道 架构评审" }));
  const dialog = screen.getByRole("dialog");
  const finish = holdDialogExit(dialog);
  fireEvent.change(screen.getByRole("textbox", { name: "名称" }), { target: { value: "新名称" } });
  fireEvent.click(await screen.findByRole("button", { name: "添加成员" }));
  expect(onOpenMembers).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "放弃并前往" }));
  expect(onOpenMembers).not.toHaveBeenCalled();
  expect(dialog).toBeInTheDocument();
  await act(async () => finish());
  expect(dialog).not.toBeInTheDocument();
  expect(onOpenMembers).toHaveBeenCalledOnce();
});

it("策略延迟和失败时不误判接话人，重试后只给出当前频道允许的活跃成员", async () => {
  let respond: (result: Response) => void;
  const policy = new Promise<Response>(resolve => { respond = resolve; });
  const member = { name: "小林", project_id: "p1", channel_id: "c1", status: "active" };
  const members = [{ ...member, id: "a" }, { ...member, id: "b", task_id: "task" }, { ...member, id: "c", status: "left" },
    { ...member, id: "d", channel_id: "other" }, { ...member, id: "e" }];
  let retry = false;
  const send = vi.fn((url: string) => url.endsWith("/policy") ?
    retry ? Response.json({ allowed_worker_ids: ["b", "c", "d", "e"] }) : policy : Response.json({ items: members }));
  vi.stubGlobal("fetch", send);
  renderProjects(<ProjectTree projects={projects} channels={[{ ...channels[0], default_chat_member_id: "a" }]} projectId="p1"
    onProject={vi.fn()} onChannel={vi.fn()} onMutation={vi.fn()} onDeleted={vi.fn()} />);
  fireEvent.click(screen.getByRole("button", { name: "管理频道 架构评审" }));
  const control = screen.getByLabelText("默认接话人");
  expect(control).toBeDisabled();
  expect(control).toHaveAccessibleDescription(/同时管理频道.*不改变任务负责人/);
  expect(screen.getByText("正在读取接话人")).toBeInTheDocument();
  expect(screen.queryByText("当前接话人不可用")).toBeNull();
  respond!(Response.json({ error: { message: "暂不可读" } }, { status: 403 }));
  expect(await screen.findByText("频道策略读取失败：暂不可读")).toBeVisible();
  expect(control).toHaveDisplayValue("接话人读取失败");
  expect(control).toHaveValue("a");
  expect(control).toBeDisabled();
  expect(screen.queryByText("当前接话人不可用")).toBeNull();
  retry = true;
  fireEvent.click(screen.getByText("重新读取接话人"));
  expect(control).toHaveDisplayValue("正在读取接话人");
  expect(control).toHaveValue("a");
  expect(screen.getByRole("group", { name: "接话人设置" })).toHaveFocus();
  expect(await screen.findByText("当前接话人不可用")).toBeDisabled();
  expect(control).toBeEnabled();
  expect(within(control).getAllByRole("option").map(option => option.getAttribute("value"))).toEqual(["a", "e"]);
  fireEvent.change(control, { target: { value: "e" } });
  expect(screen.getByText("改选前 当前接话人不可用")).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "关闭弹窗" }));
  fireEvent.click(screen.getByText("放弃修改"));
  expect(send.mock.calls).toHaveLength(4);
});

it("父项目归档只保留频道身份、关闭和删除，回执的范围不符不能切换频道", async () => {
  const onDelete = vi.fn();
  const send = vi.fn().mockResolvedValueOnce(Response.json({ scope: { project_id: "p1", channel_id: "wrong" }, audit_id: "x" }))
    .mockResolvedValueOnce(Response.json({ scope: { project_id: "p1", channel_id: "c1" }, audit_id: "y" }));
  vi.stubGlobal("fetch", send);
  renderProjects(<ProjectTree projects={[{ ...projects[0], archived_at: "2026-03-01T12:00:00Z" }]} channels={channels} projectId="p1"
    onProject={vi.fn()} onChannel={vi.fn()} onMutation={vi.fn()} onDeleted={onDelete} />);
  fireEvent.click(screen.getByRole("button", { name: "管理频道 架构评审" }));
  expect(screen.getByText(/请先在项目设置中恢复项目/)).toBeVisible();
  expect(screen.getByRole("heading", { name: /频道设置.*架构评审/ })).toBeVisible();
  expect(screen.queryByRole("button", { name: /^(归档|恢复|保存频道)$/ })).toBeNull();
  const remove = screen.getByRole("button", { name: "永久删除频道" });
  expect(remove).toBeInstanceOf(HTMLButtonElement);
  expect(remove).toHaveAccessibleDescription("进入名称确认");
  fireEvent.click(remove);
  const name = screen.getByLabelText("输入名称 架构评审 确认");
  fireEvent.change(name, { target: { value: "架构评审" } });
  fireEvent.click(screen.getByText("确认永久删除"));
  expect(await screen.findByText(/删除结果未知/)).toBeVisible();
  expect(name).toHaveAccessibleDescription(/删除结果未知/);
  expect(name).toHaveValue("架构评审");
  expect(onDelete).not.toHaveBeenCalled();
  fireEvent.click(screen.getByText("确认永久删除"));
  await vi.waitFor(() => expect(onDelete).toHaveBeenCalledWith({ project_id: "p1", channel_id: "c1" }));
  expect(send.mock.calls).toHaveLength(2);
  expect(send.mock.calls[0][1].headers["Idempotency-Key"]).toBe(send.mock.calls[1][1].headers["Idempotency-Key"]);
});

it("展开和折叠项目保留键盘焦点，区分悬停与选中子区样式", () => {
  renderProjects(<ProjectTree
    projects={projects}
    channels={channels}
    projectId="p1"
    channelId="c1"
    currentSubarea={{ title: "需求讨论", onSelect: vi.fn() }}
    onProject={vi.fn()}
    onChannel={vi.fn()}
    onMutation={vi.fn()}
    onDeleted={vi.fn()}
  />);

  const expandedToggle = screen.getByRole("button", { name: "核心平台" });
  expect(expandedToggle).toHaveAttribute("aria-expanded", "true");
  expect(expandedToggle).not.toHaveClass("icon-button");
  expandedToggle.focus();

  const collapsedToggle = screen.getByRole("button", { name: "计费中心" });
  expect(collapsedToggle).toHaveAttribute("aria-expanded", "false");
  expect(collapsedToggle).not.toHaveClass("icon-button");

  fireEvent.click(expandedToggle);
  const foldedToggle = screen.getByRole("button", { name: "核心平台" });
  expect(foldedToggle).toHaveAttribute("aria-expanded", "false");
  expect(foldedToggle).toHaveFocus();
  expect(screen.queryByRole("button", { name: "子区 需求讨论" })).toBeNull();

  fireEvent.click(foldedToggle);
  const reopenedToggle = screen.getByRole("button", { name: "核心平台" });
  expect(reopenedToggle).toHaveAttribute("aria-expanded", "true");
  expect(reopenedToggle).toHaveFocus();

  const subarea = screen.getByRole("button", { name: "子区 需求讨论" });
  expect(subarea).toHaveClass("tree-subarea");
  expect(subarea).toHaveAttribute("aria-current", "page");
  expect(screen.getByRole("button", { name: "架构评审" }).closest(".tree-scope-row")).toHaveAttribute("data-selected", "false");

  const css = readFileSync(resolve(import.meta.dirname, "project-tree.css"), "utf8");
  const rule = (selector: string) => {
    const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
    const match = css.match(new RegExp(`^${escaped}\\s*\\{([^}]*)\\}`, "m"));
    expect(match, `missing rule ${selector}`).not.toBeNull();
    return match![1];
  };

  expect(rule(".tree-project-button")).toContain("background: transparent;");
  expect(css).not.toMatch(/^\.tree-project-toggle\[aria-expanded="?true"?\]/m);
  expect(rule(".tree-group-header:hover")).toContain("background: var(--color-message-hover);");
  expect(rule('.tree-scope-row:not([data-selected=true]):is(:hover:not(:has(.channel-settings:hover)), [data-menu-open="true"])')).toContain("background-color: var(--color-message-hover);");
  expect(rule(".tree-subarea")).toContain("background: var(--color-selected);");
  expect(rule(".tree-subarea")).toContain("color: var(--color-heading);");
  expect(rule(".tree-subarea:hover:not(:disabled)")).toContain("background: var(--color-selected-strong);");
  expect(rule(".tree-project-actions .icon-button")).toContain("border-radius: var(--radius-pill);");
  expect(rule(".tree-project-actions .icon-button:hover:not(:disabled)")).toContain("background: var(--color-hover);");
  expect(rule(".tree-scope-row .channel-settings")).toContain("border-radius: var(--radius-pill);");
  expect(rule(".tree-scope-row .channel-settings:hover:not(:disabled)")).toContain("background: var(--color-hover);");
});

it("普通频道只显示名称，归档保留专用图标，子区跟随父频道引导线", () => {
  const mixedProjects: Project[] = [
    ...projects,
    { id: "p3", workspace_id: "w1", node_id: "n1", name: "历史项目", created_at: "2026-01-03T00:00:00Z", archived_at: "2026-02-01T00:00:00Z" },
  ];
  const mixedChannels: Channel[] = [
    { id: "c1", project_id: "p1", name: "架构评审", created_at: "2026-01-01T00:00:00Z" },
    { id: "c2", project_id: "p1", name: "旧版讨论", created_at: "2026-01-02T00:00:00Z", archived_at: "2026-02-01T00:00:00Z" },
  ];
  const view = renderProjects(<ProjectTree
    projects={mixedProjects}
    channels={mixedChannels}
    projectId="p1"
    channelId="c1"
    currentSubarea={{ title: "需求讨论", onSelect: vi.fn() }}
    onProject={vi.fn()}
    onChannel={vi.fn()}
    onMutation={vi.fn()}
    onDeleted={vi.fn()}
  />);

  const activeChannel = screen.getByRole("button", { name: "架构评审" });
  expect(activeChannel.querySelector("svg")).toBeNull();

  const archivedChannel = screen.getByRole("button", { name: "旧版讨论" });
  const archivedIcon = archivedChannel.querySelector("svg");
  expect(archivedIcon).not.toBeNull();
  expect(archivedIcon).toHaveAttribute("width", "13");
  expect(archivedIcon).toHaveAttribute("height", "13");

  const activeProject = screen.getByRole("button", { name: "核心平台" }).closest(".tree-project") as HTMLElement;
  const children = activeProject.querySelector(".tree-guide") as HTMLElement;
  expect(children).not.toBeNull();
  expect(children.contains(activeChannel)).toBe(true);
  expect(children.contains(screen.getByRole("button", { name: "子区 需求讨论" }))).toBe(true);
  expect(activeChannel.closest(".tree-scope-row")?.nextElementSibling).toBe(screen.getByRole("button", { name: "子区 需求讨论" }));

  view.rerender(<ProjectTree
    projects={mixedProjects}
    channels={[{ id: "c3", project_id: "p3", name: "归档项目频道", created_at: "2026-01-04T00:00:00Z" }]}
    projectId="p3"
    onProject={vi.fn()}
    onChannel={vi.fn()}
    onMutation={vi.fn()}
    onDeleted={vi.fn()}
  />);
  const inheritedArchivedIcon = screen.getByRole("button", { name: "归档项目频道" }).querySelector("svg");
  expect(inheritedArchivedIcon).not.toBeNull();
  expect(inheritedArchivedIcon).toHaveAttribute("width", "13");

  const css = readFileSync(resolve(import.meta.dirname, "project-tree.css"), "utf8");
  const rule = (selector: string) => {
    const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
    const match = css.match(new RegExp(`^${escaped}\\s*\\{([^}]*)\\}`, "m"));
    expect(match, `missing rule ${selector}`).not.toBeNull();
    return match![1];
  };

  expect(rule(".tree-group")).toContain("margin-block-end: var(--space-4);");
  expect(rule(".tree-guide > .tree-entry:last-child > .tree-scope-row::before")).toContain("bottom: calc(50% - .5px);");
  expect(rule(".tree-project-button")).toContain("font-size: var(--text-small);");
  expect(rule('.tree-project-button[aria-current="page"]')).toContain("color: var(--color-heading);");
  expect(rule('.tree-project-button[aria-current="page"]')).not.toContain("font-weight:");
  expect(rule(".tree-guide > .tree-entry")).toContain("padding-inline-start: var(--space-4);");
  expect(rule(".tree-guide > .tree-entry:not(:last-child)::before")).toContain("bottom: 0;");
  expect(rule(".tree-guide > .tree-entry:last-child > .tree-scope-row::before")).toContain("border-bottom-left-radius: var(--radius-sm);");
  expect(rule(".tree-channel")).toContain("font-size: var(--text-compact);");
  expect(rule(".tree-channel")).toContain("font-weight: var(--weight-normal);");
  expect(css).not.toMatch(/\.tree-scope-row\[data-selected=true\] \.tree-channel\s*\{[^}]*font-weight:/);
  expect(rule(".tree-subarea")).toContain("margin: 2px 0 4px 22px;");
  expect(rule(".tree-subarea")).toContain("font-size: var(--text-meta);");
  expect(rule(".tree-subarea::before")).toContain("border: solid var(--color-field-stroke);");
});

it("接话人名单和策略一起失败只播报一次，重读后可从空名单前往添加成员", async () => {
  const add = vi.fn();
  const send = vi.fn().mockResolvedValueOnce(Response.json({ error: { message: "名单不可用" } }, { status: 503 }))
    .mockResolvedValueOnce(Response.json({ error: { message: "策略不可用" } }, { status: 503 }))
    .mockResolvedValueOnce(Response.json({ items: [] })).mockResolvedValueOnce(Response.json({ allowed_worker_ids: [] }));
  vi.stubGlobal("fetch", send);
  renderProjects(<ProjectTree projects={projects} channels={channels} projectId="p1" channelId="c1" onOpenMembers={add}
    onProject={vi.fn()} onChannel={vi.fn()} onMutation={vi.fn()} onDeleted={vi.fn()} />);
  fireEvent.click(screen.getByRole("button", { name: "管理频道 架构评审" }));
  await screen.findByText("频道策略读取失败：策略不可用");
  const alert = screen.getByRole("alert");
  expect(alert).toHaveTextContent("成员读取失败：名单不可用");
  expect(alert).toHaveTextContent("频道策略读取失败：策略不可用");
  expect(screen.queryByText(/暂无可用接话人/)).toBeNull();
  fireEvent.click(within(alert).getByRole("button", { name: "重新读取接话人" }));
  await screen.findByText("暂无可用接话人。请添加成员或检查频道名单。");
  expect(screen.getByRole("group", { name: "接话人设置" })).toHaveFocus();
  expect(screen.queryByRole("alert")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "添加成员" }));
  expect(add).toHaveBeenCalledOnce();
  expect(send).toHaveBeenCalledTimes(4);
});

it("重开后项目列表核对原创建结果，核对前不能另发同名项目", async () => {
  const body = { name: projects[0].name, create_default_channel: true };
  const write = { method: "POST", path: "/api/v1/projects", key: "lost", body };
  localStorage.setItem("aw:v1:writes", JSON.stringify([write]));
  const send = vi.fn().mockResolvedValue(Response.json({ ...projects[0], default_channel_id: "c1" }));
  vi.stubGlobal("fetch", send);
  const onMutation = vi.fn();
  renderProjects(<ProjectTree projects={[]} onProject={vi.fn()} onChannel={vi.fn()} onMutation={onMutation} onDeleted={vi.fn()} />);
  expect(screen.getByText(/正在确认创建结果/)).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "创建空白项目" }));
  fireEvent.change(screen.getByRole("textbox", { name: "项目名称" }), { target: { value: body.name } });
  fireEvent.click(screen.getByRole("button", { name: "创建" }));
  expect(screen.getByText(/存在同名项目的待确认请求/)).toBeVisible();
  expect(send).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "关闭弹窗" }));
  fireEvent.click(screen.getByRole("button", { name: "放弃填写" }));
  fireEvent.click(screen.getByRole("button", { name: "查看结果" }));
  await waitFor(() => expect(onMutation).toHaveBeenCalledExactlyOnceWith("project"));
  expect(send.mock.calls.map(([url]) => url)).toEqual([write.path + "/receipt"]);
  expect(screen.queryByText(/正在确认创建结果/)).toBeNull();
  expect(pendingWrites()).toEqual([]);
});
