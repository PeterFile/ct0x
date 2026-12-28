import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { stubDialogMethods } from "../../test/dialog";
import { Chat } from "./Chat";
import { MessageReferences, ReferenceDialog, ReferenceList, SyncMessage } from "./References";
import { recipientNames } from "./mentions";
import type { Message, Task } from "../../api/types";

stubDialogMethods();

const path = "/api/v1/projects/p1/channels/c1";
const file = { kind: "file", copy_id: "p1", copy_name: "项目原目录", path: "docs/说明.md" };
const tasks = [
  { id: "old", title: "旧版导出", status: "completed", revision: 2, assignee_member_id: "a" },
  { id: "active", title: "新版导出", status: "running", revision: 1, assignee_member_id: "b" },
  { id: "other", title: "其他工作", status: "waiting_answer", revision: 1, assignee_member_id: "a" },
];
const message = { project_id: "p1", channel_id: "c1", id: "m1", content: "请同步我的原话", source_kind: "local_user_chat",
  sequence: 1, sender_id: "user", created_at: "2026-12-02T10:00:00Z" };
const button = (name: string) => screen.getByRole("button", { name });

function setup({ readOnly = false, subareaId, sourceKind = "local_user_chat" }: { readOnly?: boolean; subareaId?: string; sourceKind?: string } = {}) {
  const posted: { url: string; body: unknown; key: string }[] = [];
  vi.stubGlobal("fetch", vi.fn(async (url: string, options: RequestInit) => {
    if (options.method === "POST") {
      const body = JSON.parse(String(options.body));
      posted.push({ url, body, key: new Headers(options.headers).get("Idempotency-Key")! });
      if (url.endsWith("/sync")) {
        if (posted.length === 1) throw Error("断线");
        return Response.json({ state: "queued", task_id: "active" });
      }
      return Response.json({ message: { ...message, ...body, id: "m2", sequence: 2 } });
    }
    if (url.includes("/references")) return Response.json({ items: [file] });
    if (url.includes("/tasks")) return Response.json({ items: tasks });
    return Response.json({ items: [{ ...message, source_kind: sourceKind, subarea_id: subareaId }] });
  }));
  render(<Chat path={path} subareaId={subareaId} readOnly={readOnly} messageRevision={0} visible members={[]} uploads={[]} onUpload={vi.fn()} onRemoveUpload={vi.fn()}
    onRetryUpload={vi.fn()} onDecision={vi.fn()} onOpenTask={vi.fn()} onSent={vi.fn()} />);
  return posted;
}

afterEach(() => {
  localStorage.clear();
  vi.unstubAllGlobals();
});

it("同一任务和引用只保留一个入口，同名异号、异版标题或不同子区保留独立语义", () => {
  const scope = { project_id: "p1", channel_id: "c1", created_at: message.created_at };
  const task: Task = { ...scope, title: "核对统计口径", status: "awaiting_review", id: "same", revision: 4, assignee_member_id: "a" };
  const source: Message = { ...scope, ...message, source_kind: "local_user_chat", task_id: task.id, references: [
    { kind: "task", task_id: task.id, revision: 4, title: task.title },
    { kind: "task", task_id: "other", title: task.title },
    { ...file, kind: "file" },
  ] };
  const names = recipientNames([{ ...scope, id: "a", name: "林青", role: "项目", lifecycle: "permanent", status: "left", join_kind: "manual" }]);
  const open = vi.fn();
  const props = { message: source, task, names, latest: task.id, onOpenTask: open };
  const view = render(<MessageReferences {...props} />);
  const links = within(screen.getByRole("list", { name: "引用来源" }));
  expect(links.getAllByRole("button")).toHaveLength(2);
  const shared = links.getByRole("button", { name: "查看关联任务" });
  expect(shared).toHaveTextContent("引用及关联 核对统计口径");
  expect(shared).toHaveTextContent("部分完成 待审阅");
  expect(shared).toHaveTextContent("林青 已离开");
  const sourceFile = links.getByText("docs/说明.md", { selector: "code" });
  expect(sourceFile.parentElement).toHaveTextContent("项目原目录 docs/说明.md");
  expect(sourceFile.closest("button")).toBeNull();
  fireEvent.click(shared);
  fireEvent.click(links.getByRole("button", { name: "任务 核对统计口径" }));
  expect(open.mock.calls).toEqual([["same"], ["other"]]);
  view.rerender(<MessageReferences {...props} task={{ ...task, revision: 5, title: "修订后的口径", pause_state: "paused" }} />);
  expect(screen.getByRole("button", { name: "查看关联任务" })).toHaveTextContent(/修订后的口径.*已暂停/);
  expect(links.getAllByRole("button", { name: "任务 核对统计口径" })).toHaveLength(2);
  const inside = { ...source, references: undefined, subarea_id: task.id };
  view.rerender(<MessageReferences {...props} subareaId={task.id} message={inside} />);
  expect(button("查看关联任务")).toHaveTextContent(/^查看关联任务$/);
  expect(button("查看关联任务")).toHaveAccessibleDescription(/核对统计口径.*部分完成.*已离开/);
  view.rerender(<MessageReferences {...props} subareaId="another" message={inside} />);
  expect(button("查看关联任务")).toHaveTextContent("核对统计口径");
  view.rerender(<MessageReferences {...props} latest={undefined} />);
  expect(screen.queryByRole("button", { name: "查看关联任务" })).toBeNull();
  expect(screen.getAllByRole("button", { name: "任务 核对统计口径" })).toHaveLength(2);
});

it("引用文件和历史任务时保留原话，不隐式指定执行任务", async () => {
  const posted = setup();
  await screen.findByText(message.content);
  const input = screen.getByRole("textbox", { name: "消息" });
  const openReference = () => {
    fireEvent.click(button("添加附件或引用文件、任务"));
    fireEvent.click(screen.getByRole("menuitem", { name: "引用文件或任务" }));
  };
  fireEvent.change(input, { target: { value: "只讨论背景" } });
  openReference();
  expect(screen.getByRole("searchbox", { name: "搜索项目文件" })).toHaveFocus();
  fireEvent.click(await screen.findByRole("button", { name: "项目原目录 docs/说明.md" }));
  expect(input).toHaveFocus();
  fireEvent.click(button("移除引用 项目原目录 docs/说明.md"));
  openReference();
  fireEvent.click(await screen.findByRole("button", { name: "项目原目录 docs/说明.md" }));
  openReference();
  fireEvent.click(screen.getByRole("tab", { name: "历史任务" }));
  expect(screen.getByRole("searchbox", { name: "搜索历史任务" })).toHaveFocus();
  fireEvent.change(screen.getByRole("searchbox", { name: "搜索历史任务" }), { target: { value: "旧版" } });
  fireEvent.click(await screen.findByRole("button", { name: /旧版导出/ }));
  expect(input).toHaveFocus();
  fireEvent.click(button("发送"));
  const timeline = within(screen.getByRole("region", { name: "消息时间线" }));
  const row = within((await timeline.findByText("只讨论背景")).closest("article")!);
  const sent = row.getByText("docs/说明.md", { selector: "code" });
  expect(sent).toBeVisible();
  expect(sent.parentElement).toHaveTextContent("项目原目录 docs/说明.md");
  expect(posted).toHaveLength(1);
  expect(posted[0].body).toEqual({ content: "只讨论背景", references: [file, { kind: "task", task_id: "old", title: "旧版导出", revision: 2 }] });
  expect(input).toHaveValue("");
});

it("长路径保留副本和可区分的文件名，展开和移除互不代替", () => {
  const prefix = "资料/原件/".repeat(14);
  const first = { ...file, kind: "file" as const, path: prefix + "第一轮/原始/访谈.md" };
  const second = { ...first, path: prefix + "第二轮/原始/访谈.md" };
  const tree = { ...first, copy_id: "w", copy_name: "子区工作树 访谈 9af0d765" };
  const remove = vi.fn();
  render(<ReferenceList items={[first, second, tree]} onRemove={remove} />);
  expect(screen.getByText("…/第一轮/原始/访谈.md")).toBeVisible();
  expect(screen.getByText("…/第二轮/原始/访谈.md")).toBeVisible();
  const trigger = screen.getByText("…/原始/访谈.md").closest("summary")!;
  expect(trigger).toHaveAccessibleName(tree.copy_name + " " + tree.path);
  fireEvent.click(trigger);
  expect(trigger.nextElementSibling).toHaveTextContent(tree.path);
  expect(trigger.nextElementSibling).toBeVisible();
  expect(remove).not.toHaveBeenCalled();
  fireEvent.click(button("移除引用 " + tree.copy_name + " " + tree.path));
  expect(remove).toHaveBeenCalledExactlyOnceWith(tree);
});

it("同步前核对长消息和文件路径时各自开合，保留子区筛选且不发送", async () => {
  const content = "请确认原始导出数据。".repeat(12);
  const reference = { ...file, kind: "file" as const, path: "资料/原件/".repeat(14) + "访谈/记录.md" };
  const load = vi.fn(async () => Response.json({ items: tasks }));
  vi.stubGlobal("fetch", load);
  render(<SyncMessage path={path} names={new Map()} close={vi.fn()}
    message={{ ...message, source_kind: "local_user_chat", content, references: [reference] }} />);
  await screen.findByRole("button", { name: /新版导出/ });
  const search = screen.getByRole("searchbox", { name: "搜索活跃子区" });
  fireEvent.change(search, { target: { value: "新版" } });
  const excerpt = screen.getByText(content.slice(0, 80) + "…");
  expect(screen.getByText(content)).not.toBeVisible();
  fireEvent.click(excerpt);
  fireEvent.click(screen.getByLabelText(reference.copy_name + " " + reference.path));
  expect(screen.getByText(content)).toBeVisible();
  fireEvent.click(excerpt);
  expect(screen.getByText(content)).not.toBeVisible();
  expect(screen.getByText(reference.path)).toBeVisible();
  expect(search).toHaveValue("新版");
  expect(load).toHaveBeenCalledOnce();
});

it("同步到指定的活跃子区，断线后使用同一请求重试", async () => {
  const posted = setup();
  const row = within((await screen.findByText(message.content)).closest("article")!);
  fireEvent.click(row.getByRole("button", { name: "消息操作" }));
  fireEvent.click(screen.getByRole("menuitem", { name: "同步到子区" }));
  const choice = await screen.findByRole("button", { name: /新版导出/ });
  expect(screen.getByText("点选活跃子区即把原话发给负责人")).toBeVisible();
  expect(within(screen.getByRole("dialog")).getByText(message.content)).toBeVisible();
  fireEvent.click(button("显示编号"));
  expect(choice).toHaveTextContent("active");
  expect(posted).toHaveLength(0);
  fireEvent.click(button("收起编号"));
  expect(screen.queryByRole("button", { name: /旧版导出/ })).toBeNull();
  const search = screen.getByRole("searchbox", { name: "搜索活跃子区" });
  fireEvent.change(search, { target: { value: "新版" } });
  expect(screen.queryByRole("button", { name: /其他工作/ })).toBeNull();
  fireEvent.click(choice);
  const retry = await screen.findByRole("button", { name: "重试原子区同步" });
  expect(screen.getByRole("alert")).toHaveTextContent("写入结果未知");
  expect(screen.queryByRole("searchbox")).toBeNull();
  expect(screen.getByText(/原子区为「新版导出」/)).toBeVisible();
  fireEvent.click(retry);
  await screen.findByText(/已同步到新版导出/);
  expect(posted).toHaveLength(2);
  expect(posted[0]).toMatchObject({ url: path + "/messages/m1/sync", body: { task_id: "active" } });
  expect(posted[0].key).toBeTruthy();
  expect(posted[1]).toEqual(posted[0]);
});

it("相同路径不同副本和同名任务分别判断已引用，查看编号不选取", async () => {
  const choose = vi.fn();
  const another = { ...file, copy_id: "other", copy_name: "另一个副本" };
  const matches = ["12345678-a", "12345678-b"].map(id => ({ ...tasks[0], id }));
  vi.stubGlobal("fetch", vi.fn(async (url: string) => Response.json(url.includes("/tasks") ?
    { items: [...matches, tasks[2]] } : { items: [file, another], partial: true })));
  render(<ReferenceDialog path={path} selected={[{ ...file, kind: "file" }, { kind: "task", task_id: matches[0].id, title: matches[0].title }]}
    onSelect={choose} onClose={vi.fn()} />);
  expect(await screen.findByText("只列出了部分文件，请细化搜索。")).toBeVisible();
  expect(button("项目原目录 docs/说明.md")).toBeDisabled();
  expect(button("另一个副本 docs/说明.md")).toBeEnabled();
  fireEvent.click(screen.getByRole("tab", { name: "历史任务" }));
  const rows = await screen.findAllByRole("button", { name: /旧版导出/ });
  expect(rows[0]).toBeDisabled();
  expect(rows[1]).toBeEnabled();
  expect(rows[0]).toHaveTextContent("12345678-a");
  expect(rows[1]).toHaveTextContent("12345678-b");
  expect(button("其他工作")).not.toHaveTextContent("other");
  fireEvent.click(button("显示编号"));
  expect(button("其他工作")).toHaveTextContent("other");
  expect(choose).not.toHaveBeenCalled();
  fireEvent.click(rows[1]);
  expect(choose).toHaveBeenCalledExactlyOnceWith({ kind: "task", task_id: "12345678-b", title: "旧版导出", revision: 2 });
});

it("在途同步关闭再开复用同一份回执，明确拒绝后才允许重选", async () => {
  let finish!: (res: Response) => void;
  const writes: unknown[] = [];
  vi.stubGlobal("fetch", vi.fn(async (_url: string, init: RequestInit) => {
    if (init.method !== "POST") return Response.json({ items: tasks });
    writes.push(JSON.parse(String(init.body)));
    return new Promise<Response>(resolve => { finish = resolve; });
  }));
  const open = () => render(<SyncMessage path={path} names={new Map()} close={vi.fn()}
    message={{ ...message, source_kind: "local_user_chat", project_id: "p1", channel_id: "c1", references: [{ ...file, kind: "file" }] }} />);
  const view = open();
  fireEvent.click(await screen.findByRole("button", { name: /新版导出/ }));
  await screen.findByText(/正在同步到新版导出/);
  view.unmount();
  open();
  expect(screen.getByText(/正在同步到新版导出/)).toBeVisible();
  expect(screen.getByText("原消息引用")).toBeVisible();
  expect(screen.queryByRole("searchbox")).toBeNull();
  expect(screen.queryByRole("button", { name: "重试原子区同步" })).toBeNull();
  finish(Response.json({ error: { message: "权限已收回" } }, { status: 403 }));
  expect(await screen.findByRole("alert")).toHaveTextContent("权限已收回");
  await waitFor(() => expect(screen.getByRole("searchbox")).toBeVisible());
  expect(writes).toEqual([{ task_id: "active" }]);
});

it.each([{ readOnly: true }, { subareaId: "active" }, { sourceKind: "member" }])("仅主频道可写的本人原话显示同步操作 %o", async options => {
  setup(options);
  await screen.findByText(message.content);
  expect(screen.queryByRole("button", { name: "同步到子区" })).toBeNull();
  fireEvent.click(button("消息操作"));
  expect(screen.queryByRole("menuitem", { name: "同步到子区" })).toBeNull();
  expect(screen.getByRole("menuitem", { name: "复制消息" })).toBeVisible();
});

it("退场中再次打开引用时清空上次筛选，先前的关闭不能打断新搜索", async () => {
  setup();
  await screen.findByText(message.content);
  const input = screen.getByRole("textbox", { name: "消息" });
  const open = () => {
    fireEvent.click(button("添加附件或引用文件、任务"));
    fireEvent.click(screen.getByRole("menuitem", { name: "引用文件或任务" }));
  };
  open();
  const previous = screen.getByRole("dialog", { name: "引用文件或任务" });
  let finish!: () => void;
  const finished = new Promise<void>(resolve => { finish = resolve; });
  Object.defineProperty(previous, "getAnimations", { value: () => [{ finished }] });
  fireEvent.click(screen.getByRole("tab", { name: "历史任务" }));
  fireEvent.change(screen.getByRole("searchbox"), { target: { value: "旧版" } });
  fireEvent.click(within(previous).getByRole("button", { name: "关闭" }));
  expect(input).toHaveFocus();
  expect(previous).toBeInTheDocument();
  open();
  finish();
  await screen.findByRole("button", { name: "项目原目录 docs/说明.md" });
  const search = screen.getByRole("searchbox", { name: "搜索项目文件" });
  expect(search).toHaveValue("");
  expect(search).toHaveFocus();
});
