import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { clearSentSubarea, SubareaBar, SubareaEntry, Subareas, SubareaSplitHeader, type SubareaContext } from "./Subareas";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";
import { App } from "../../App";
import type { ExecutorSwitchInput, RunTarget, Task } from "../../api/types";
import { stubDialogMethods } from "../../test/dialog";

stubDialogMethods();
const path = "/api/v1/projects/p/channels/c";
const scope = { project_id: "p", channel_id: "c" };
const now = "2026-12-13T11:12:00Z";
const common = { ...scope, created_at: now, sender_id: "m", source_kind: "member" };
const task = { ...scope, id: "a", status: "waiting_answer", title: "整理目录", revision: 1, assignee_member_id: "m", created_at: now };
const tasks = [
  { ...task, preview: { sender_id: "m", excerpt: "旧目录已经整理好了", created_at: now, recent_senders: ["m", "user"] } },
  { ...task, title: "重排目录", id: "b", status: "failed" },
  { ...task, id: "c", title: "校对目录", status: "completed" },
];
const entry = { ...common, id: "100", sequence: 100, task_id: "a", subarea_entry: true, source_kind: "platform", sender_id: "platform", content: "已安排任务：整理目录" };
const question = { ...common, id: "101", sequence: 101, task_id: "a", subarea_id: "a", content: "保留分组吗？" };
const main = { ...common, id: "102", sequence: 102, content: "频道最新答复" };
const quote = { ...common, id: "103", sequence: 103, source_kind: "local_user_chat", sender_id: "user", reply_to_message_id: "101",
  quote_excerpt: question.content, quoted_source_kind: "member", content: "先讨论这个问题" };
const inbox = { ...scope, project_name: "测试", channel_name: "编辑", unread: 1, mentions: 0 };
const decision = { ...scope, id: "d", task_id: "a", subarea_id: "a", task_revision: 1, status: "open", version: 2,
  created_at: now, kind: "decision", author_member_id: "m", owner_member_id: "m", source_message_id: "101",
  question: { text: question.content, items: [{ id: "q", text: question.content, kind: "single",
    options: [{ id: "yes", label: "按原分组" }, { id: "no", label: "取消分组" }] }] } };
const writes: { url: string; body: unknown }[] = [];
const reads: string[] = [];
let source: EventTarget;
let subscription: string;
const button = (name: string | RegExp) => screen.getByRole("button", { name });
const composer = () => screen.getByRole("textbox", { name: "消息" });
const timeline = () => within(screen.getByRole("region", { name: "消息时间线" }));

beforeEach(() => {
  history.replaceState(null, "", "/");
  writes.length = reads.length = 0;
  localStorage.clear();
  localStorage.setItem("aw:v1:selection", JSON.stringify({ projectId: "p", channels: { p: "c" } }));
  vi.stubGlobal("EventSource", class extends EventTarget {
    constructor(url: string) { super(); source = this; subscription = url; }
    close() {}
  });
  let answered = false;
  const page = (items: unknown[], next_cursor = "") => Response.json({ items, next_cursor });
  vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
    const { pathname, searchParams } = new URL(url, "http://localhost");
    const id = searchParams.get("subarea_id");
    if (init?.method === "POST") {
      const body = JSON.parse(String(init.body));
      writes.push({ url, body });
      if (url.endsWith("/subareas")) return Response.json({ ...tasks[1], ...body });
      if (url.endsWith("/answer")) {
        answered = true;
        return Response.json({ ...decision, status: "answered", answer_text: "按原分组", answer_progress: "saved" });
      }
      if (url.endsWith("/messages")) return Response.json({ message: { ...main, ...body, sequence: 104, id: "104" } });
      return Response.json({});
    }
    reads.push(url);
    if (pathname.endsWith("/workspace")) return Response.json({ name: "工作区" });
    if (pathname.endsWith("/projects")) return page([{ id: "p", name: "测试" }]);
    const channels = [{ ...scope, name: "编辑", id: "c" }, { ...scope, name: "讨论", id: "other" }];
    if (pathname.endsWith("/channels")) return page(channels);
    if (pathname.endsWith("/conversations")) return Response.json({ bots: [], items: channels.map(channel => ({ channel, pinned: false })) });
    if (pathname.endsWith("/members")) return page([{ ...scope, name: "小林", id: "m", status: "active" }]);
    if (pathname.endsWith("/tasks")) return page(tasks);
    if (pathname.endsWith("/task-graph")) return Response.json({ nodes: tasks.map(item => ({ ...item, depends_on: [], editable: false })) });
    if (pathname.endsWith("/me/inbox")) return Response.json([{ ...inbox, subarea_id: "a", subarea_name: task.title, through_message_id: "101" },
      { ...inbox, through_message_id: "102" }]);
    if (pathname.endsWith("/inbox")) return page(id === "a" ? [question] : [main]);
    if (pathname.endsWith("/pending-decisions")) {
      if (searchParams.get("status") === "answered") return page(answered ? [{ ...decision, status: "answered",
        answer_text: "按原分组", answer_progress: "resumed" }] : []);
      return page(answered ? [] : [decision]);
    }
    if (pathname.endsWith("/messages")) {
      if (searchParams.get("after_sequence")) return page([]);
      if (searchParams.get("before") === "prior") return page([{ ...question, id: "90", sequence: 90, content: "更早的子区消息" }]);
      return id === "a" ? page([question], "prior") : id ? page([]) : page([entry, main, quote]);
    }
    if (pathname.endsWith("/history")) return page([question]);
    return page([]);
  });
});

it("搜索子区时保护输入法，取消列表后归还焦点并可再次打开", () => {
  render(<Subareas onBrowse={vi.fn()} context={{
    path, tasks: [], readOnly: false, members: [], questions: [], receipts: [], unread: new Map(),
    onAnswer: vi.fn(), onOpen: vi.fn(), onRefresh: vi.fn(),
  }} />);
  const trigger = button("子区");
  fireEvent.click(trigger);
  const dialog = screen.getByRole("dialog", { name: "子区" });
  const search = screen.getByRole("searchbox");
  expect(search).toHaveFocus();
  fireEvent.compositionStart(search);
  fireEvent(dialog, new Event("cancel", { cancelable: true }));
  expect(dialog).toHaveAttribute("open");
  fireEvent.compositionEnd(search);
  fireEvent(dialog, new Event("cancel", { cancelable: true }));
  expect(trigger).toHaveFocus();
  expect(trigger).toHaveAttribute("aria-expanded", "false");
  fireEvent.click(trigger);
  expect(screen.getByRole("searchbox")).toHaveFocus();
});

it("顶栏子区入口只显示图标，不渲染状态标记或计数角标", () => {
  const trigger = (items: Task[], error?: string, questions: SubareaContext["questions"] = []) => <Subareas onBrowse={vi.fn()} context={{
    path, tasks: items, error, readOnly: false, members: [], questions, receipts: [], unread: new Map(),
    onAnswer: vi.fn(), onOpen: vi.fn(), onRefresh: vi.fn(),
  }} />;
  const assertCleanTrigger = () => {
    const el = button("子区");
    expect(el).toHaveTextContent(/^$/);
    expect(el.children).toHaveLength(1);
    expect(el.querySelector(".kubai-icon-message-square-text")).toBeInTheDocument();
    expect(el.querySelector(".status-mark")).toBeNull();
    expect(el.querySelector(".subarea-count")).toBeNull();
    expect(el.querySelector(".notification-count")).toBeNull();
  };
  const { rerender } = render(trigger(tasks as Task[]));
  assertCleanTrigger();
  expect(button("子区")).toHaveAccessibleDescription("2 个活跃");
  rerender(trigger([{ ...task, status: "running" }]));
  assertCleanTrigger();
  expect(button("子区")).toHaveAccessibleDescription("进行中");
  rerender(trigger([{ ...task, status: "completed" }]));
  assertCleanTrigger();
  expect(button("子区")).toHaveAccessibleDescription("全部完成");
  rerender(trigger([], "读取失败"));
  assertCleanTrigger();
  expect(button("子区")).toHaveAccessibleDescription("读取失败");
  rerender(trigger([task as Task], undefined, [decision as SubareaContext["questions"][number]]));
  assertCleanTrigger();
  expect(button("子区")).toHaveAccessibleDescription("1 项待答");
  rerender(trigger([]));
  assertCleanTrigger();
});

it("子区待答和列表同时读取失败时分别告知，重读列表不触发提问或跳转", () => {
  const onBrowse = vi.fn();
  const onRefresh = vi.fn();
  const onOpen = vi.fn();
  render(<Subareas onBrowse={onBrowse} context={{
    path, tasks: [], error: "无权读取", questionError: "暂不可用", readOnly: false,
    members: [], questions: [], receipts: [], unread: new Map(), onAnswer: vi.fn(), onOpen, onRefresh,
  }} />);
  fireEvent.click(button("子区"));
  const notices = screen.getAllByRole("alert");
  expect(notices).toHaveLength(2);
  expect(notices[0]).toHaveTextContent(/子区待答读取失败.*暂不可用/);
  expect(notices[1]).toHaveTextContent(/子区读取失败.*无权读取/);
  const retry = button("重新读取子区");
  expect(notices[1]).toContainElement(retry);
  expect(retry).toHaveAttribute("type", "button");
  fireEvent.click(retry);
  expect(onBrowse).toHaveBeenCalledTimes(2);
  expect(onOpen).not.toHaveBeenCalled();
  expect(onRefresh).not.toHaveBeenCalled();
});

it("读取子区失败不误报为空，重试不触发其他数据刷新", () => {
  const onBrowse = vi.fn();
  const onRefresh = vi.fn();
  render(<Subareas onBrowse={onBrowse} context={{
    path, tasks: [], error: "权限已变更", readOnly: false, members: [], questions: [], receipts: [], unread: new Map(),
    onAnswer: vi.fn(), onOpen: vi.fn(), onRefresh,
  }} />);
  fireEvent.click(button("子区"));
  expect(screen.getByRole("alert")).toHaveTextContent("子区读取失败：权限已变更");
  expect(screen.queryByText("暂无子区")).toBeNull();
  fireEvent.click(button("重新读取子区"));
  expect(onBrowse).toHaveBeenCalledTimes(2);
  expect(onRefresh).not.toHaveBeenCalled();
});

it("首屏没有任务消息时顶栏仍保留子区无障碍状态并只显示图标", async () => {
  const fetch = globalThis.fetch;
  vi.stubGlobal("fetch", (url: string, init?: RequestInit) => url.includes("/messages")
    ? Promise.resolve(Response.json({ items: [main] })) : fetch(url, init));
  render(<App />);
  await screen.findByText(main.content);
  await waitFor(() => expect(button("子区")).toHaveAccessibleDescription("1 项待答"));
  expect(button("子区")).toHaveTextContent(/^$/);
  expect(button("子区").querySelector(".subarea-count")).toBeNull();
  expect(reads.some(url => url.includes("/tasks"))).toBe(true);
  fireEvent.click(button("子区"));
  expect(await screen.findByText(task.title)).toBeVisible();
});

it("主频道和子区分别恢复输入，引用跳转、翻页和实时补读只进入目标消息流", async () => {
  const app = render(<App />);
  await screen.findByText(main.content, {}, { timeout: 5000 });
  expect(timeline().queryByText(question.content, { selector: "h3" })).toBeNull();
  fireEvent.change(composer(), { target: { value: "主频道草稿" } });
  fireEvent.click(button(question.content));
  await screen.findByRole("form", { name: question.content }, { timeout: 5000 });
  expect(timeline().queryByText(main.content)).toBeNull();
  expect(composer()).toHaveValue("");
  fireEvent.click(button("加载更早的消息"));
  expect(await screen.findByText("更早的子区消息")).toBeVisible();
  expect(reads.some(url => url.includes("/messages?") && url.includes("subarea_id=a") && url.includes("before=prior"))).toBe(true);
  fireEvent.change(composer(), { target: { value: "子区草稿" } });
  app.unmount();
  render(<App />);
  await screen.findByRole("form", { name: question.content }, { timeout: 5000 });
  expect(composer()).toHaveValue("子区草稿");
  expect(subscription).toContain("activity_subarea_id=a");
  act(() => source.dispatchEvent(new MessageEvent("message", { lastEventId: "new", data: JSON.stringify({ ...scope, type: "message", id: "new", at: now }) })));
  await waitFor(() => expect(reads.some(url => url.includes("after_sequence=101") && url.includes("subarea_id=a"))).toBe(true));
  fireEvent.click(button("发送"));
  await waitFor(() => expect(writes).toEqual([{ url: path + "/messages", body: { content: "子区草稿", subarea_id: "a" } }]));
  fireEvent.click(button("返回主频道"));
  expect(await screen.findByText(main.content, {}, { timeout: 5000 })).toBeVisible();
  expect(composer()).toHaveValue("主频道草稿");
  expect(subscription).not.toContain("activity_subarea_id");
});

it("仅在当前频道下选中正在阅读的子区，切换子区、返回或换频道时同步更新", async () => {
  render(<App />);
  await screen.findByText(main.content, {}, { timeout: 5000 });
  const sidebar = within(screen.getByRole("navigation", { name: "项目与频道" }));
  const current = () => sidebar.queryAllByRole("button", { name: /^子区 /, current: "page" });
  expect(current()).toHaveLength(0);
  fireEvent.click(button("子区"));
  const menu = within(screen.getByRole("dialog", { name: "子区" }));
  const target = await menu.findByRole("button", { name: /整理目录.*小林.*旧目录已经整理好了/ });
  expect(menu.getAllByText("暂无消息")).toHaveLength(2);
  fireEvent.click(target);
  await screen.findByRole("region", { name: "当前子区" });
  expect(current().map(item => item.textContent)).toEqual(["整理目录"]);
  expect(button("编辑")).not.toHaveAttribute("aria-current");
  fireEvent.click(button("子区"));
  fireEvent.click(within(screen.getByRole("dialog", { name: "子区" })).getByText("重排目录"));
  expect(current().map(item => item.textContent)).toEqual(["重排目录"]);
  fireEvent.click(button("编辑"));
  expect(current()).toHaveLength(0);
  expect(button("编辑")).toHaveAttribute("aria-current", "page");
  fireEvent.click(await timeline().findByRole("button", { name: /整理目录.*小林/ }));
  expect(current()).toHaveLength(1);
  fireEvent.click(button("讨论"));
  expect(current()).toHaveLength(0);
  expect(button("讨论")).toHaveAttribute("aria-current", "page");
});

it("子区按名称筛选，失败可查，主频道入口和弹窗原位回答同一问题", async () => {
  render(<App />);
  await screen.findByText(main.content, {}, { timeout: 5000 });
  const entry = timeline();
  fireEvent.click(await entry.findByRole("button", { name: "整理目录，1 项待答" }));
  fireEvent.click(entry.getByLabelText("按原分组"));
  fireEvent.click(button("子区"));
  const menu = within(screen.getByRole("dialog", { name: "子区" }));
  expect(menu.getByRole("region", { name: "活跃" })).toHaveTextContent("重排目录");
  expect(menu.getByRole("region", { name: "已完成" })).not.toHaveTextContent("重排目录");
  fireEvent.change(menu.getByRole("searchbox"), { target: { value: "整理" } });
  expect(menu.queryByText("校对目录")).toBeNull();
  fireEvent.click(menu.getByRole("button", { name: "整理目录，1 项待答" }));
  expect(menu.getByLabelText("按原分组")).toBeChecked();
  fireEvent.click(menu.getByRole("button", { name: "确认答复" }));
  await waitFor(() => expect(writes.filter(item => item.url !== "/api/v1/me/inbox/read")).toEqual([{
    url: expect.stringMatching(/\/answer$/), body: { version: 2, answers: [{ question_id: "q", option_ids: ["yes"] }] },
  }]));
  expect(await entry.findByText(/工作已恢复/)).toBeVisible();
});

it("简报区分进入子区和查看任务详情，姓名被截短后仍保留负责人状态", () => {
  const name = "负责核对文档和依赖关系的同事";
  const context: SubareaContext = {
    path, readOnly: false, members: [{ ...scope, id: "m", name, status: "left" } as SubareaContext["members"][number]],
    questions: [], receipts: [], unread: new Map(), onDetails: vi.fn(), onOpen: vi.fn(), onAnswer: vi.fn(), onRefresh: vi.fn(),
  };
  const entry = (assignee?: string) => <SubareaEntry task={{ ...task, assignee_member_id: assignee } as Task} context={context} />;
  const { rerender } = render(entry("m"));
  const open = button(/整理目录.*不可用/);
  expect(open).not.toHaveAttribute("data-tip");
  expect(within(open).getByText(name)).toBeVisible();
  expect(within(open).getByText("（不可用）")).toBeVisible();
  const detail = button("查看任务详情");
  expect(detail).toHaveAccessibleDescription(task.title);
  fireEvent.click(detail);
  expect(context.onDetails).toHaveBeenCalledExactlyOnceWith(task.id);
  expect(context.onOpen).not.toHaveBeenCalled();
  fireEvent.click(open);
  expect(context.onOpen).toHaveBeenCalledExactlyOnceWith(task.id);
  rerender(entry("unknown"));
  expect(open).toHaveTextContent("负责人不可用");
  expect(open).not.toHaveTextContent(name);
  rerender(entry());
  expect(open).toHaveTextContent("待分派");
  expect(open).not.toHaveTextContent("不可用");
});

it("同文预览展开待答时隐藏重复摘录，头像叠放直接展示参与成员且未确认按范围显示", () => {
  const preview = { sender_id: "m", excerpt: question.content, created_at: now, recent_senders: ["m", "user"] };
  const context: SubareaContext = {
    path, readOnly: false, tasks: [{ ...task, preview } as Task], members: [{ ...scope, id: "m", name: "小林", status: "active" } as SubareaContext["members"][number]],
    questions: [decision] as SubareaContext["questions"], receipts: [], unread: new Map(), waiting: new Set(["d"]),
    onAnswer: vi.fn(), onOpen: vi.fn(), onRefresh: vi.fn(),
  };
  const view = render(<Subareas context={context} onBrowse={vi.fn()} />);
  expect(button("子区")).toHaveTextContent(/^$/);
  expect(button("子区").querySelector(".subarea-count")).toBeNull();
  expect(button("子区")).toHaveAccessibleDescription("1 项待答，其中 1 项待确认");
  fireEvent.click(button("子区"));
  expect(screen.getByText(/本频道子区共 1 项待答/)).toBeVisible();
  const open = button(/整理目录.*小林.*保留分组/);
  expect(open).toHaveTextContent("保留分组吗？");
  const stack = open.querySelector(".subarea-avatar-stack");
  expect(stack).toHaveAttribute("role", "group");
  expect(stack).toHaveAttribute("aria-label", "参与成员：小林、你");
  expect(stack?.querySelectorAll(".subarea-avatar-stack-item")).toHaveLength(2);
  expect(screen.queryByText(/最近发言人/)).toBeNull();
  expect(document.querySelector(".subarea-activity-detail")).toBeNull();
  const toggle = button("整理目录，1 项待答");
  fireEvent.click(toggle);
  expect(toggle).toHaveAccessibleDescription("其中 1 项待确认");
  expect(screen.queryByText("其中 1 项答复待确认")).toBeNull();
  expect(open).not.toHaveTextContent("保留分组吗？");
  fireEvent.click(toggle);
  expect(open).toHaveTextContent("保留分组吗？");
  view.rerender(<Subareas context={{ ...context, readOnly: true }} onBrowse={vi.fn()} />);
  expect(screen.queryByRole("button", { name: /项待答|创建/ })).toBeNull();
  expect(context.onOpen).not.toHaveBeenCalled();
  expect(context.onAnswer).not.toHaveBeenCalled();
});

it("未提交的选择在简报收起后可辨认，切回时仍保留，未读不因开合变化", async () => {
  render(<App />);
  await screen.findByText(main.content);
  const entry = timeline();
  const toggle = await entry.findByRole("button", { name: "整理目录，1 项待答" });
  fireEvent.click(toggle);
  fireEvent.click(entry.getByLabelText("按原分组"));
  fireEvent.click(toggle);
  expect(toggle).toHaveTextContent("未发送");
  fireEvent.click(toggle);
  expect(entry.getByLabelText("按原分组")).toBeChecked();
  expect(writes.filter(item => item.url !== "/api/v1/me/inbox/read")).toHaveLength(0);
});

it("收件箱独立列出子区并只提交该区已读上界", async () => {
  render(<App />);
  await screen.findByText(main.content, {}, { timeout: 5000 });
  fireEvent.click(button("收件箱"));
  fireEvent.click(screen.getByRole("tab", { name: "未读消息" }));
  fireEvent.click(button("测试 / 编辑 / 整理目录"));
  await waitFor(() => expect(reads.some(url => url.includes("/inbox?") && url.includes("subarea_id=a"))).toBe(true));
  fireEvent.click(button("标为已读 测试 / 编辑 / 整理目录"));
  await waitFor(() => expect(writes[0].body).toEqual({ channels: [{ ...scope, subarea_id: "a", through_message_id: "101" }] }));
});

it("创建子区的草稿独立保存，指定负责人后进入新消息流", async () => {
  render(<App />);
  await screen.findByText(main.content, {}, { timeout: 5000 });
  fireEvent.change(composer(), { target: { value: "尚未发送" } });
  fireEvent.click(button("子区"));
  fireEvent.click(button("创建"));
  expect(screen.getByText("#编辑")).toBeVisible();
  expect(button("创建并开始")).toBeDisabled();
  expect(button("创建并开始")).toHaveProperty("type", "submit");
  expect(button("返回列表")).toHaveProperty("type", "button");
  expect(screen.getByText("填写名称后可创建")).toBeVisible();
  fireEvent.change(screen.getByLabelText("子区名称"), { target: { value: "重排目录" } });
  fireEvent.change(screen.getByLabelText("需求"), { target: { value: "按日期排序" } });
  fireEvent.change(screen.getByLabelText("负责人"), { target: { value: "m" } });
  const create = within(screen.getByRole("dialog", { name: "子区" }));
  fireEvent.click(create.getByRole("button", { name: "引用文件或任务" }));
  expect(document.querySelectorAll("dialog[open]")).toHaveLength(1);
  expect(screen.queryByRole("dialog", { name: "子区" })).toBeNull();
  fireEvent.click(within(screen.getByRole("dialog", { name: "引用文件或任务" })).getByRole("button", { name: "关闭" }));
  expect(create.getByRole("button", { name: "引用文件或任务" })).toHaveFocus();
  expect(screen.getByLabelText("子区名称")).toHaveValue("重排目录");
  fireEvent.click(create.getByRole("button", { name: "引用文件或任务" }));
  fireEvent.click(screen.getByRole("tab", { name: "历史任务" }));
  fireEvent.click(await screen.findByRole("button", { name: /校对目录/ }));
  expect(create.getByRole("button", { name: "引用文件或任务" })).toHaveFocus();
  fireEvent.click(button("关闭子区"));
  fireEvent.click(button("子区"));
  fireEvent.click(button("创建"));
  expect(screen.getByLabelText("需求")).toHaveValue("按日期排序");
  expect(screen.getByText("未创建的草稿")).toBeVisible();
  fireEvent.click(button("创建并开始"));
  await screen.findByRole("region", { name: "当前子区" });
  expect(writes).toEqual([{ url: "/api/v1/me/inbox/read", body: { channels: [{ ...scope, through_message_id: "102" }] } },
    { url: path + "/subareas", body: {
      title: "重排目录", description: "按日期排序", assignee_member_id: "m",
      references: [{ kind: "task", task_id: "c", title: "校对目录", revision: 1 }],
    } }]);
  expect(composer()).toHaveValue("");
  fireEvent.click(button("返回主频道"));
  expect(composer()).toHaveValue("尚未发送");
});

it("子区表单保留前置选择，详情栏显示前置状态和负责人", async () => {
  const context: SubareaContext = {
    path, readOnly: false, members: [], tasks: tasks as Task[], questions: [], receipts: [], unread: new Map(),
    onAnswer: vi.fn(), onOpen: vi.fn(), onRefresh: vi.fn(),
  };
  render(<><Subareas context={context} onBrowse={vi.fn()} />
    <SubareaBar task={{ ...task, status: "waiting_dependencies" }} context={context} onDetails={vi.fn()} /></>);
  const state = screen.getByRole("img", { name: "等待前置" });
  expect(state).toHaveTextContent("等待前置");
  expect(state).toHaveAccessibleDescription("负责人不可用");
  fireEvent.click(button("子区"));
  fireEvent.click(button("创建"));
  fireEvent.change(screen.getByLabelText("子区名称"), { target: { value: "检查排版" } });
  fireEvent.click(screen.getByText("前置任务"));
  fireEvent.click(await screen.findByRole("checkbox", { name: task.title }));
  fireEvent.click(button("关闭子区"));
  fireEvent.click(button("子区"));
  fireEvent.click(button("创建"));
  expect(await screen.findByRole("checkbox", { name: task.title })).toBeChecked();
  fireEvent.click(button("创建并等待前置"));
  await waitFor(() => expect(context.onOpen).toHaveBeenCalledWith("b"));
  expect(writes).toEqual([{ url: path + "/subareas", body: { title: "检查排版", depends_on: ["a"] } }]);
});

it("子区仅选第二仓，重开后按标识识别改名仓库，并在明确负责人后原样重试", async () => {
  const onOpen = vi.fn();
  const context: SubareaContext = {
    path, readOnly: false, members: [{ ...scope, id: "m", name: "小林", status: "active" } as SubareaContext["members"][number]],
    questions: [], receipts: [], unread: new Map(), onAnswer: vi.fn(), onOpen, onRefresh: vi.fn(),
    taskProject: { id: "p", node_id: "local", root_path: "/app" },
  };
  const second = { id: "b", name: "网页仓", node_id: "local", project_id: "p", primary: false, root_path: "/web" };
  const calls: RequestInit[] = [];
  vi.stubGlobal("fetch", async (url: string, options: RequestInit) => {
    if (url.endsWith("/repositories")) return Response.json([
      { ...second, id: "p", name: "主仓", primary: true, root_path: "/app" }, second,
    ]);
    calls.push(options);
    if (calls.length === 1) throw new TypeError("断线");
    return Response.json({ ...task, ...JSON.parse(String(options.body)) });
  });
  const open = () => {
    fireEvent.click(button("子区"));
    fireEvent.click(button("创建"));
  };
  render(<Subareas context={context} onBrowse={vi.fn()} />);
  open();
  fireEvent.change(screen.getByLabelText("子区名称"), { target: { value: "核对导航" } });
  const budget = screen.getByLabelText("任务消费上限（美元，可选）");
  fireEvent.change(budget, { target: { value: "0.0000001" } });
  expect(button("创建并开始")).toBeDisabled();
  fireEvent.change(budget, { target: { value: "0.125001" } });
  expect(button("创建并开始")).toBeEnabled();
  fireEvent.click(await screen.findByText("工作仓库"));
  fireEvent.click(screen.getByRole("checkbox", { name: "网页仓" }));
  expect(button("创建并开始")).toBeDisabled();
  fireEvent.change(screen.getByLabelText("负责人"), { target: { value: "m" } });
  fireEvent.click(button("关闭子区"));
  second.name = "前端";
  open();
  expect(screen.getByLabelText("任务消费上限（美元，可选）")).toHaveValue("0.125001");
  expect(await screen.findByRole("checkbox", { name: "前端" })).toBeChecked();
  expect(screen.getByRole("checkbox", { name: "主仓" })).not.toBeChecked();
  fireEvent.click(button("创建并开始"));
  await screen.findByText(/再次创建将原样重试/);
  fireEvent.click(button("重试创建并开始"));
  await waitFor(() => expect(onOpen).toHaveBeenCalledWith("a"));
  expect(JSON.parse(String(calls[0].body))).toEqual({ title: "核对导航", repository_ids: ["b"], assignee_member_id: "m", initial_budget_usd: 0.125001 });
  expect(calls[1].body).toBe(calls[0].body);
  expect(new Headers(calls[1].headers).get("Idempotency-Key")).toBe(new Headers(calls[0].headers).get("Idempotency-Key"));
  expect(localStorage.getItem("aw:v1:create:" + path)).toBeNull();
});

it("创建回执未知时区分原样重试与新草稿，返回保留筛选，归档立即恢复只读", async () => {
  const context: SubareaContext = {
    path, readOnly: false, members: [], tasks: tasks as Task[], questions: [], receipts: [], unread: new Map(),
    onAnswer: vi.fn(), onOpen: vi.fn(), onRefresh: vi.fn(),
  };
  const calls: RequestInit[] = [];
  vi.stubGlobal("fetch", async (_url: string, options: RequestInit) => {
    calls.push(options);
    throw new TypeError("断线");
  });
  const view = render(<Subareas context={context} onBrowse={vi.fn()} />);
  fireEvent.click(button("子区"));
  fireEvent.change(screen.getByRole("searchbox"), { target: { value: "校对" } });
  fireEvent.click(button("创建"));
  const title = screen.getByLabelText("子区名称");
  fireEvent.change(title, { target: { value: "   " } });
  expect(button("创建并开始")).toBeDisabled();
  fireEvent.change(title, { target: { value: "核对清单" } });
  fireEvent.click(button("创建并开始"));
  expect(await screen.findByRole("alert")).toHaveTextContent(/再次创建将原样重试/);
  expect(screen.getAllByRole("alert")).toHaveLength(1);
  fireEvent.click(button("重试创建并开始"));
  await screen.findByText(/再次创建将原样重试/);
  expect(calls).toHaveLength(2);
  expect(calls[0].body).toBe(calls[1].body);
  expect(new Headers(calls[0].headers).get("Idempotency-Key")).toBe(new Headers(calls[1].headers).get("Idempotency-Key"));
  fireEvent.change(title, { target: { value: "新的清单" } });
  expect(screen.getByText(/使用当前草稿会另建子区/)).toBeVisible();
  fireEvent.click(button("返回列表"));
  expect(screen.getByRole("searchbox")).toHaveValue("校对");
  fireEvent.click(button("创建"));
  expect(screen.getByLabelText("子区名称")).toHaveValue("新的清单");
  view.rerender(<Subareas context={{ ...context, readOnly: true }} onBrowse={vi.fn()} />);
  expect(screen.queryByRole("heading", { name: "创建子区" })).toBeNull();
  expect(screen.getByRole("heading", { name: "子区" })).toBeVisible();
  expect(screen.getByText(/只能查看子区/)).toBeVisible();
  expect(screen.queryByLabelText("子区名称")).toBeNull();
  expect(context.onOpen).not.toHaveBeenCalled();
});

it("负责人失效必须改选，创建中关闭不撤回或跳转，不清理新草稿", async () => {
  const context: SubareaContext = {
    path, readOnly: false, members: [], tasks: [], questions: [], receipts: [], unread: new Map(),
    onAnswer: vi.fn(), onOpen: vi.fn(), onRefresh: vi.fn(),
  };
  const key = "aw:v1:create:" + path;
  localStorage.setItem(key, JSON.stringify({ title: "原稿", assignee_member_id: "old" }));
  let release!: (response: Response) => void;
  const response = new Promise<Response>(resolve => { release = resolve; });
  const fetcher = vi.fn().mockReturnValue(response);
  vi.stubGlobal("fetch", fetcher);
  render(<Subareas context={context} onBrowse={vi.fn()} />);
  fireEvent.click(button("子区"));
  fireEvent.click(button("创建"));
  expect(button("创建并开始")).toBeDisabled();
  const owner = screen.getByRole("combobox");
  expect(owner).toHaveAccessibleDescription("请改选频道默认接话人或其他可用成员。");
  fireEvent.change(owner, { target: { value: "" } });
  fireEvent.click(button("创建并开始"));
  expect(screen.getByText(/关闭不会撤回请求/)).toBeVisible();
  expect(button("返回列表")).toBeDisabled();
  expect(owner).toBeDisabled();
  fireEvent.click(button("关闭子区"));
  fireEvent.click(button("子区"));
  fireEvent.click(button("创建"));
  fireEvent.change(screen.getByLabelText("子区名称"), { target: { value: "下一份" } });
  await act(async () => release(Response.json({ ...task, title: "原稿" })));
  expect(context.onRefresh).toHaveBeenCalledOnce();
  expect(context.onOpen).not.toHaveBeenCalled();
  expect(fetcher).toHaveBeenCalledOnce();
  expect(localStorage.getItem(key)).toContain("下一份");
});

it("暂停和恢复以执行回执为准，已请求暂停期间不允许继续", async () => {
  const onRefresh = vi.fn();
  const context = {
    path, readOnly: false, members: [], questions: [], receipts: [], unread: new Map(),
    onAnswer: vi.fn(), onOpen: vi.fn(), onRefresh,
  };
  const bar = (pause_state?: Task["pause_state"], readOnly = false) =>
    <SubareaBar task={{ ...task, status: pause_state === "paused" ? "blocked" : "running", pause_state }}
      context={{ ...context, readOnly }} onDetails={vi.fn()} />;
  const view = render(bar());
  fireEvent.click(button("请求暂停"));
  await waitFor(() => expect(onRefresh).toHaveBeenCalledOnce());
  expect(writes).toEqual([{ url: path + "/tasks/a/pause", body: {} }]);
  view.rerender(bar("requested"));
  expect(screen.getByRole("img", { name: "已请求暂停" })).toHaveAttribute("data-state", "pause_requested");
  expect(screen.queryByText(/已请求暂停/)).toBeNull();
  expect(screen.queryByRole("button", { name: /请求暂停|继续工作/ })).toBeNull();
  view.rerender(bar("paused", true));
  expect(screen.getByRole("img", { name: "已暂停" })).toHaveAttribute("data-state", "paused");
  expect(screen.queryByText(/已暂停/)).toBeNull();
  expect(screen.queryByRole("button", { name: "继续工作" })).toBeNull();
  view.rerender(bar("paused"));
  fireEvent.click(button("继续工作"));
  await waitFor(() => expect(onRefresh).toHaveBeenCalledTimes(2));
  expect(writes[1]).toEqual({ url: path + "/tasks/a/resume", body: {} });
});

it("只清理已收到回执且未再编辑的创建草稿", () => {
  const key = "aw:v1:create:" + path;
  localStorage.setItem(key, JSON.stringify({ title: "  追加目标 ", description: "已编辑" }));
  clearSentSubarea(path + "/subareas", { title: "追加目标" });
  expect(localStorage.getItem(key)).toContain("已编辑");
  clearSentSubarea(path + "/subareas", { title: "追加目标", description: "已编辑" });
  expect(localStorage.getItem(key)).toBeNull();
  localStorage.setItem(key, JSON.stringify({ title: "追加目标", budgetUSD: "0.25" }));
  clearSentSubarea(path + "/subareas", { title: "追加目标", initial_budget_usd: 1 });
  expect(localStorage.getItem(key)).toContain("0.25");
  clearSentSubarea(path + "/subareas", { title: "追加目标", initial_budget_usd: 0.25 });
  expect(localStorage.getItem(key)).toBeNull();
});

it("整页栏、子区弹窗和右侧分栏顶栏提供视图切换与更多操作菜单", async () => {
  const onViewChange = vi.fn();
  const onDetails = vi.fn();
  const onClose = vi.fn();
  const onRefresh = vi.fn();
  const context: SubareaContext = {
    path, readOnly: false, tasks: tasks as Task[], members: [{ ...scope, id: "m", name: "小林", status: "active" } as SubareaContext["members"][number]],
    questions: [], receipts: [], unread: new Map(), view: "full", onViewChange,
    onAnswer: vi.fn(), onOpen: vi.fn(), onRefresh,
  };
  const running = { ...task, status: "running" as const };
  const bar = render(<SubareaBar task={running} context={context} channelName="编辑" onDetails={onDetails} />);
  expect(button("详情").querySelector(".kubai-icon-list-checks")).toBeInTheDocument();
  expect(button("切换为右侧分栏").querySelector(".kubai-icon-panel-right")).toBeInTheDocument();
  expect(screen.getByText(running.title)).toBeVisible();
  const barStatus = screen.getByRole("img", { name: "进行中" });
  expect(barStatus).toHaveAccessibleDescription("负责人 小林");
  expect(barStatus).toHaveAttribute("data-state", "running");
  expect(barStatus.querySelector(".status-mark")).toHaveAttribute("data-state", "running");
  expect(barStatus.compareDocumentPosition(screen.getByText(running.title)) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  expect(screen.queryByText("小林")).toBeNull();
  expect(screen.queryByText(/进行中/)).toBeNull();
  fireEvent.click(button("切换为右侧分栏"));
  expect(onViewChange).toHaveBeenCalledWith("split");
  bar.unmount();

  const header = render(<SubareaSplitHeader task={running} context={{ ...context, view: "split" }} onDetails={onDetails} onClose={onClose} />);
  expect(screen.getByText(running.title)).toBeVisible();
  const splitStatus = screen.getByRole("img", { name: "进行中" });
  expect(splitStatus).toHaveAccessibleDescription("负责人 小林");
  expect(splitStatus).toHaveAttribute("data-state", "running");
  expect(splitStatus.querySelector(".status-mark")).toHaveAttribute("data-state", "running");
  expect(splitStatus.compareDocumentPosition(screen.getByText(running.title)) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  expect(screen.queryByText(/子区 /)).toBeNull();
  expect(screen.queryByText("小林")).toBeNull();
  expect(screen.queryByText(/进行中/)).toBeNull();
  expect(button("关闭子区")).toHaveAttribute("aria-keyshortcuts", "Escape");
  fireEvent.click(button("切换为整页浏览"));
  expect(onViewChange).toHaveBeenCalledWith("full");
  const more = button("更多子区操作");
  fireEvent.click(more);
  expect(more).toHaveAttribute("aria-expanded", "true");
  const menu = within(screen.getByRole("menu", { name: "子区操作" }));
  expect(menu.getByRole("menuitem", { name: "请求暂停" }).querySelector(".kubai-icon-pause")).toBeInTheDocument();
  fireEvent.click(menu.getByRole("menuitem", { name: "查看任务详情" }));
  expect(onDetails).toHaveBeenCalledWith(running.id);
  expect(screen.queryByRole("menu", { name: "子区操作" })).toBeNull();
  fireEvent.click(more);
  fireEvent.click(within(screen.getByRole("menu", { name: "子区操作" })).getByRole("menuitem", { name: "请求暂停" }));
  await waitFor(() => expect(onRefresh).toHaveBeenCalledOnce());
  expect(writes).toEqual([{ url: path + "/tasks/a/pause", body: {} }]);
  fireEvent.click(more);
  fireEvent.keyDown(screen.getByRole("menu", { name: "子区操作" }), { key: "Escape" });
  expect(more).toHaveFocus();
  fireEvent.click(more);
  expect(screen.getByRole("menu", { name: "子区操作" })).toBeVisible();
  fireEvent.pointerDown(more);
  fireEvent.click(more);
  expect(screen.queryByRole("menu", { name: "子区操作" })).toBeNull();
  fireEvent.click(more);
  header.rerender(<SubareaSplitHeader task={{ ...running, id: "other-task" }}
    context={{ ...context, view: "split" }} onDetails={onDetails} onClose={onClose} />);
  expect(screen.queryByRole("menu", { name: "子区操作" })).toBeNull();
  header.rerender(<SubareaSplitHeader task={{ ...running, status: "blocked", pause_state: "paused" }}
    context={{ ...context, view: "split" }} onDetails={onDetails} onClose={onClose} />);
  fireEvent.click(more);
  expect(screen.getByRole("menuitem", { name: "继续工作" }).querySelector(".kubai-icon-play")).toBeInTheDocument();
  fireEvent.click(within(screen.getByRole("menu", { name: "子区操作" })).getByRole("menuitem", { name: "继续工作" }));
  await waitFor(() => expect(onRefresh).toHaveBeenCalledTimes(2));
  expect(writes[1]).toEqual({ url: path + "/tasks/a/resume", body: {} });
  fireEvent.click(button("关闭子区"));
  expect(onClose).toHaveBeenCalledOnce();
  header.unmount();

  const trigger = render(<Subareas context={context} onBrowse={vi.fn()} />);
  fireEvent.click(button("子区"));
  const dialog = within(screen.getByRole("dialog", { name: "子区" }));
  const toggle = dialog.getByRole("button", { name: /右侧分栏/ });
  expect(toggle).toHaveClass("icon-button", "subarea-view-switch");
  expect(toggle).toHaveTextContent(/^$/);
  expect(toggle).toHaveAttribute("aria-pressed", "false");
  expect(toggle).toHaveAttribute("data-tip", "分栏");
  expect(toggle.querySelector(".kubai-icon-panel-right")).toBeInTheDocument();
  const create = dialog.getByRole("button", { name: "创建" });
  expect(create).toHaveClass("icon-button", "subarea-create-trigger");
  expect(create).toHaveTextContent(/^$/);
  expect(create).toHaveAttribute("data-tip", "创建");
  expect(create.querySelector(".kubai-icon-plus")).toBeInTheDocument();
  fireEvent.click(toggle);
  expect(onViewChange).toHaveBeenLastCalledWith("split");
  trigger.rerender(<Subareas context={{ ...context, view: "split" }} onBrowse={vi.fn()} />);
  const splitToggle = dialog.getByRole("button", { name: /右侧分栏/ });
  expect(splitToggle).toHaveTextContent(/^$/);
  expect(splitToggle).toHaveAttribute("aria-pressed", "true");
  expect(splitToggle).toHaveAttribute("data-tip", "整页");
  expect(splitToggle.querySelector(".kubai-icon-maximize")).toBeInTheDocument();
});

it("子区行用重叠头像堆叠展示去重发言人、溢出计数和无消息负责人回退，且点击整行打开子区", () => {
  const preview = { sender_id: "m", excerpt: "", created_at: now, recent_senders: ["m", "user", "a", "b", "c", "d", "m"] };
  const members = ["m", "a", "b", "c", "d"].map(id => ({ ...scope, id, name: "成员" + id, status: "active" })) as SubareaContext["members"];
  const onOpen = vi.fn();
  const listTasks: Task[] = [
    { ...task, preview } as Task,
    { ...task, id: "b", title: "无消息子区", assignee_member_id: "a" } as Task,
    { ...task, id: "c", title: "未分派子区", assignee_member_id: undefined } as Task,
  ];
  const context: SubareaContext = {
    path, readOnly: false, tasks: listTasks, members,
    questions: [], receipts: [], unread: new Map(), onAnswer: vi.fn(), onOpen, onRefresh: vi.fn(),
  };
  render(<Subareas context={context} onBrowse={vi.fn()} />);
  fireEvent.click(button("子区"));
  const dialog = screen.getByRole("dialog", { name: "子区" });
  expect(within(dialog).queryByText(/最近发言人/)).toBeNull();
  expect(dialog.querySelector(".subarea-people")).toBeNull();
  expect(dialog.querySelector(".subarea-activity-detail")).toBeNull();

  const crowdedRow = button(/整理目录.*成员m.*附件/);
  expect(crowdedRow).toBeVisible();
  const crowdedStack = crowdedRow.querySelector<HTMLElement>(".subarea-avatar-stack")!;
  expect(crowdedStack).toHaveAttribute("role", "group");
  expect(crowdedStack).toHaveAttribute("aria-label", "参与成员：成员m、你、成员a、成员b，另 2 位");
  expect(crowdedStack.querySelectorAll(".subarea-avatar-stack-item")).toHaveLength(4);
  const overflow = crowdedStack.querySelector(".subarea-avatar-stack-overflow");
  expect(overflow).toHaveTextContent("+2");

  const fallbackRow = button(/无消息子区.*暂无消息/);
  const fallbackStack = fallbackRow.querySelector<HTMLElement>(".subarea-avatar-stack")!;
  expect(fallbackStack).toHaveAttribute("role", "group");
  expect(fallbackStack).toHaveAttribute("aria-label", "参与成员：成员a");
  expect(fallbackStack.querySelectorAll(".subarea-avatar-stack-item")).toHaveLength(1);
  expect(fallbackStack.querySelector(".subarea-avatar-stack-overflow")).toBeNull();

  const emptyRow = button(/未分派子区.*暂无消息/);
  expect(emptyRow.querySelector(".subarea-avatar-stack")).toBeNull();

  fireEvent.click(crowdedStack);
  expect(onOpen).toHaveBeenCalledExactlyOnceWith("a");

  const meta = crowdedRow.querySelector(".subarea-meta")!;
  const previewWrap = meta.querySelector(".subarea-preview")!;
  expect(previewWrap.querySelector(".subarea-sender-avatar .avatar-art")).toHaveAttribute("width", "18");
  expect(previewWrap.querySelector(".subarea-excerpt")).toHaveTextContent("成员m：附件");
  expect(previewWrap.querySelector(":scope > time")).not.toBeNull();
  expect(previewWrap.contains(crowdedStack)).toBe(false);
  expect(meta.children[0]).toBe(previewWrap);
  expect(meta.children[1]).toBe(crowdedStack);

  const css = readFileSync(resolve(import.meta.dirname, "subareas.css"), "utf8");
  const rule = (selector: string) => {
    const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
    const match = css.match(new RegExp(`^${escaped}\\s*\\{([^}]*)\\}`, "m"));
    expect(match, `missing rule ${selector}`).not.toBeNull();
    return match![1];
  };

  expect(rule(".subarea-dialog.ui-dialog")).toContain("background: var(--color-raised);");
  expect(rule(".subarea-dialog .ui-dialog-body")).toContain("padding: 12px 10px 16px;");
  expect(rule(".subarea-dialog .ui-dialog-body")).toContain("scrollbar-gutter: stable both-edges;");
  expect(rule(".subarea-dialog .subarea-entry + .subarea-entry")).toContain("margin-top: 8px;");
  expect(rule(".subarea-dialog .subarea-activity")).toContain("background: var(--color-floating);");
  expect(rule(".subarea-dialog .subarea-activity")).toContain("border: var(--border-rule);");
  expect(rule(".subarea-dialog .subarea-activity")).toContain("padding: 0;");
  expect(rule(".subarea-dialog .subarea-activity:hover")).toContain("background: var(--color-floating);");
  expect(rule(".subarea-dialog .subarea-activity .subarea-open:hover:not(:disabled),\n.subarea-dialog .subarea-activity .subarea-open:focus-visible,\n.subarea-dialog .subarea-activity .subarea-open:enabled:active")).toContain("background: transparent;");
  expect(rule(".subarea-meta")).toContain("gap: 20px;");
  expect(rule(".subarea-preview")).toContain("gap: 6px;");
  expect(css).not.toContain(".subarea-preview > time::before");
});

it("整页栏与右侧分栏通过状态图标描述暴露重名消歧、不可用与待分派负责人而不增加可见冗余文本", () => {
  const members: SubareaContext["members"] = [
    { ...scope, id: "m1", name: "小林", role: "前端", status: "active" } as SubareaContext["members"][number],
    { ...scope, id: "m2", name: "小林", role: "后端", status: "active" } as SubareaContext["members"][number],
    { ...scope, id: "m3", name: "小周", role: "测试", status: "left" } as SubareaContext["members"][number],
  ];
  const baseContext: SubareaContext = {
    path, readOnly: false, tasks: tasks as Task[], members,
    questions: [], receipts: [], unread: new Map(), view: "full",
    onAnswer: vi.fn(), onOpen: vi.fn(), onRefresh: vi.fn(),
  };
  const running = { ...task, status: "running" as const };

  const duplicateBar = render(<SubareaBar task={{ ...running, assignee_member_id: "m2" }} context={baseContext} channelName="编辑" onDetails={vi.fn()} />);
  expect(screen.getByRole("img", { name: "进行中" })).toHaveAccessibleDescription("负责人 小林 后端");
  expect(screen.queryByText(/小林/)).toBeNull();
  duplicateBar.unmount();

  const inactiveSplit = render(<SubareaSplitHeader task={{ ...running, assignee_member_id: "m3" }} context={{ ...baseContext, view: "split" }} onDetails={vi.fn()} onClose={vi.fn()} />);
  expect(screen.getByRole("img", { name: "进行中" })).toHaveAccessibleDescription("负责人 小周（不可用）");
  expect(screen.queryByText(/小周/)).toBeNull();
  inactiveSplit.unmount();

  const missingBar = render(<SubareaBar task={{ ...running, assignee_member_id: "ghost" }} context={baseContext} channelName="编辑" onDetails={vi.fn()} />);
  expect(screen.getByRole("img", { name: "进行中" })).toHaveAccessibleDescription("负责人不可用");
  missingBar.unmount();

  const unassignedSplit = render(<SubareaSplitHeader task={{ ...running, assignee_member_id: undefined }} context={{ ...baseContext, view: "split" }} onDetails={vi.fn()} onClose={vi.fn()} />);
  expect(screen.getByRole("img", { name: "进行中" })).toHaveAccessibleDescription("待分派");
  unassignedSplit.unmount();
});

const switchPath = path + "/tasks/a/executor-switch";
const switching = "切换 Agent 和模型";
const waitForTurn = "等待本轮结束后切换";
const initialModel = { provider_id: "codex", model: "mini", thinking_level: "low" };
const nextModel = { provider_id: "gemini", model: "pro", thinking_level: "high" };
const owner: RunTarget = {
  task_id: "a", turn_id: "turn-a", state: "running", member_id: "m", delegated: false, steerable: false, current_model: initialModel,
};
const waiting: NonNullable<RunTarget["pending_switch"]> = {
  id: "switch-a", turn_id: owner.turn_id, status: "waiting", target: nextModel,
};

async function switchFixture(run: RunTarget | RunTarget[], post: (body: ExecutorSwitchInput) => Promise<Response>) {
  localStorage.setItem("aw:v1:selection", JSON.stringify({ projectId: "p", channels: { p: "c" }, subareaId: "a" }));
  const original = fetch;
  const state = { items: Array.isArray(run) ? run : [run], offline: false, taskStatus: "running" };
  vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
    if (url === switchPath) {
      const body = JSON.parse(String(init?.body));
      writes.push({ url, body });
      return post(body);
    }
    if (url.startsWith("/api/v1/me/run-targets?")) {
      return state.offline ? new Response(null, { status: 503 }) : Response.json({ items: state.items });
    }
    if (url.startsWith(path + "/tasks?")) return Response.json({ items: [{ ...task, status: state.taskStatus }] });
    if (url === "/api/v1/providers") return Response.json([
      { id: "codex", capabilities: { accounts: true }, account_spec: {}, models: [{ id: "mini", thinking_levels: ["low", "medium"] }] },
      { id: "gemini", models: [{ id: "pro", thinking_levels: ["high"] }] },
    ]);
    if (url === "/api/v1/me/inbox/read") return Response.json({});
    return original(url, init);
  });
  await act(async () => { render(<App />); });
  return state;
}

async function chooseNextModel() {
  await act(async () => { fireEvent.click(button(switching)); });
  const dialog = within(screen.getByRole("dialog", { name: switching }));
  expect(dialog.getByRole("button", { name: waitForTurn })).toBeDisabled();
  expect(dialog.queryByRole("button", { name: "选择账号" })).toBeNull();
  fireEvent.click(dialog.getByRole("button", { name: /选择 Agent 和模型，当前 codex/ }));
  const picker = within(screen.getByRole("dialog", { name: "选择 Agent 和模型" }));
  for (const name of ["gemini", "pro", "高", "应用选择"]) fireEvent.click(picker.getByRole("button", { name }));
  expect(dialog.getByRole("button", { name: /选择 Agent 和模型，当前 gemini pro 高/ })).toHaveFocus();
}

it("只切换当前负责人的任务配置，等待、取消后保留草稿和焦点", async () => {
  let respond!: (reply: Response) => void;
  const state = await switchFixture([owner, { ...owner, task_id: "other" }, { ...owner, turn_id: "delegate", delegated: true }], async body => {
    if (body.action === "wait") return new Promise(resolve => { respond = resolve; });
    state.items = [owner];
    return Response.json({ ...waiting, status: "cancelled" });
  });
  fireEvent.change(composer(), { target: { value: "请保留这段补充" } });
  await chooseNextModel();
  fireEvent.click(button(waitForTurn));
  expect(button("立即切换")).toBeDisabled();
  fireEvent.click(button(waitForTurn));
  expect(writes).toEqual([{ url: switchPath, body: { turn_id: "turn-a", action: "wait", target: nextModel } }]);
  state.items = [{ ...owner, pending_switch: waiting }];
  await act(async () => { respond(Response.json(waiting)); });
  expect(button("等待切换")).toHaveFocus();
  fireEvent.click(button("等待切换"));
  expect(screen.getByText("gemini pro 高")).toBeVisible();
  await act(async () => { fireEvent.click(button("取消等待")); });
  expect(button(switching)).toHaveFocus();
  expect(writes[1]).toEqual({ url: switchPath, body: { turn_id: "turn-a", action: "cancel", switch_id: "switch-a" } });
  expect(composer()).toHaveValue("请保留这段补充");
});

it.each([true, false])("立即切换说明中断和接续条件，停止时不可再提交，已有等待=%s", async pending => {
  const stopping = { ...waiting, status: "stopping" as const };
  const state = await switchFixture({ ...owner, pending_switch: pending ? waiting : undefined }, async () => {
    state.items = [{ ...owner, state: "cancel_requested", pending_switch: stopping }];
    return Response.json(stopping);
  });
  if (pending) fireEvent.click(button("等待切换"));
  else await chooseNextModel();
  expect(screen.getByText(/中断本轮.*确认工作已停止.*文件已保存.*权限仍有效.*收件箱/)).toBeVisible();
  expect(button("立即切换")).toHaveAccessibleDescription(/中断本轮.*确认工作已停止.*文件已保存.*权限仍有效.*收件箱/);
  await act(async () => { fireEvent.click(button("立即切换")); });
  fireEvent.click(button("正在停止"));
  expect(screen.queryByRole("button", { name: "立即切换" })).toBeNull();
  expect(screen.queryByRole("button", { name: "取消等待" })).toBeNull();
  expect(writes).toEqual([{ url: switchPath, body: { action: "force", turn_id: "turn-a",
    ...(pending ? { switch_id: "switch-a" } : { target: nextModel }) } }]);
});

it("切换时运行读取失败保留选择，轮次变化后禁止提交", async () => {
  const state = await switchFixture(owner, async () => Response.json({}));
  await chooseNextModel();
  const dialog = within(screen.getByRole("dialog", { name: switching }));
  state.offline = true;
  act(() => source.dispatchEvent(new MessageEvent("turn", { lastEventId: "changed", data: JSON.stringify({ ...scope, type: "turn" }) })));
  const retry = await dialog.findByRole("button", { name: "重新核对切换" });
  expect(dialog.getByRole("button", { name: waitForTurn })).toBeDisabled();
  expect(dialog.getByRole("button", { name: /选择 Agent 和模型，当前 gemini pro 高/ })).toBeVisible();
  state.offline = false;
  state.items = [{ ...owner, turn_id: "turn-b" }];
  await act(async () => { fireEvent.click(retry); });
  expect(dialog.getByText(/本轮运行或切换请求已变化/)).toBeVisible();
  expect(dialog.getByRole("button", { name: "立即切换" })).toBeDisabled();
  fireEvent.click(dialog.getByRole("button", { name: "关闭切换" }));
  expect(button(switching)).toHaveFocus();
  expect(writes).toEqual([]);
});

it("切换回执不匹配时保留原请求，拒绝再发另一种操作", async () => {
  await switchFixture(owner, async () => Response.json({ ...waiting, turn_id: "other" }));
  await chooseNextModel();
  await act(async () => { fireEvent.click(button(waitForTurn)); });
  expect(screen.getByText(/切换回执与原请求不符/)).toBeVisible();
  expect(button("立即切换")).toBeDisabled();
  expect(button(/选择 Agent 和模型，当前 gemini pro 高/)).toBeVisible();
  expect(JSON.parse(localStorage.getItem("aw:v1:writes")!)).toMatchObject([
    { path: switchPath, body: { action: "wait", turn_id: "turn-a", target: nextModel } },
  ]);
});

it("分栏中委派无切换入口，负责人只改推理级别时保留原模型和失败后的选择", async () => {
  localStorage.setItem("aw:v1:subarea-view", JSON.stringify("split"));
  const state = await switchFixture({ ...owner, delegated: true }, async () => Response.json({
    error: { code: "conflict", message: "本轮暂时不能切换。" },
  }, { status: 409 }));
  const split = within(screen.getByRole("complementary", { name: "子区 整理目录" }));
  expect(split.getByRole("option", { name: /当前委派/ })).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: switching })).toBeNull();
  state.items = [owner];
  act(() => source.dispatchEvent(new MessageEvent("turn", { lastEventId: "new-owner", data: JSON.stringify({ ...scope, type: "turn" }) })));
  const trigger = await split.findByRole("button", { name: switching });
  await act(async () => { fireEvent.click(trigger); });
  fireEvent.click(button(/选择 Agent 和模型，当前 codex/));
  fireEvent.click(button("中"));
  fireEvent.click(button("应用选择"));
  expect(screen.queryByRole("button", { name: "选择账号" })).toBeNull();
  await act(async () => { fireEvent.click(button(waitForTurn)); });
  expect(screen.getByText("本轮暂时不能切换。")).toBeVisible();
  expect(button(/选择 Agent 和模型，当前 codex mini 中/)).toBeVisible();
  expect(writes).toEqual([{ url: switchPath, body: { action: "wait", turn_id: "turn-a",
    target: { provider_id: "codex", model: "mini", thinking_level: "medium" } } }]);
});

it("另一处替换了同一轮的切换请求后，原对话框不能撤销或强制切换", async () => {
  const state = await switchFixture({ ...owner, pending_switch: waiting }, async () => Response.json({}));
  fireEvent.click(button("等待切换"));
  const dialog = within(screen.getByRole("dialog", { name: switching }));
  state.items = [{ ...owner, pending_switch: { ...waiting, id: "switch-b" } }];
  act(() => source.dispatchEvent(new MessageEvent("turn", { lastEventId: "replacement", data: JSON.stringify({ ...scope, type: "turn" }) })));
  expect(await dialog.findByText(/本轮运行或切换请求已变化/)).toBeVisible();
  expect(button("取消等待")).toBeDisabled();
  expect(button("立即切换")).toBeDisabled();
  expect(writes).toEqual([]);
});

it("模型选择器先处理 Escape，关闭切换对话框后焦点回到子区入口", async () => {
  await switchFixture(owner, async () => Response.json({}));
  fireEvent.click(button(switching));
  fireEvent.click(button(/选择 Agent 和模型，当前 codex/));
  const picker = screen.getByRole("dialog", { name: "选择 Agent 和模型" });
  fireEvent.keyDown(within(picker).getByRole("searchbox"), { key: "Escape" });
  await waitFor(() => expect(picker).not.toBeInTheDocument());
  expect(button(/选择 Agent 和模型，当前 codex/)).toHaveFocus();
  fireEvent(screen.getByRole("dialog", { name: switching }), new Event("cancel", { cancelable: true }));
  expect(button(switching)).toHaveFocus();
  expect(writes).toEqual([]);
});

it("任务转为等待你时仍可撤销负责人的等待切换，运行结束后不再显示切换", async () => {
  const state = await switchFixture({ ...owner, pending_switch: waiting }, async () => {
    state.items = [];
    return Response.json({ ...waiting, status: "cancelled" });
  });
  const header = within(screen.getByRole("region", { name: "当前子区" }));
  expect(header.getByRole("button", { name: "等待切换" })).toBeVisible();
  state.taskStatus = "waiting_answer";
  act(() => source.dispatchEvent(new MessageEvent("task", { lastEventId: "asked", data: JSON.stringify({ ...scope, type: "task" }) })));
  await header.findByRole("img", { name: "等待你" });
  await waitFor(() => expect(header.getByRole("button", { name: "等待切换" })).toHaveAttribute("aria-disabled", "false"));
  fireEvent.click(header.getByRole("button", { name: "等待切换" }));
  await act(async () => { fireEvent.click(button("取消等待")); });
  expect(writes).toEqual([{ url: switchPath, body: { turn_id: "turn-a", action: "cancel", switch_id: "switch-a" } }]);
  expect(header.queryByRole("button", { name: /等待切换|切换 Agent 和模型/ })).toBeNull();
});
