import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { pendingWrites } from "../../api/client";
import { branchesPath } from "../../api/directChats";
import type { DirectChat } from "../../api/types";
import { stubDialogMethods } from "../../test/dialog";
import { BranchOrigin, NewDirectChat } from "./DirectChats";
import { Journal } from "./Journal";

stubDialogMethods();
afterEach(() => { vi.unstubAllGlobals(); localStorage.clear(); });

const project = { id: "p", name: "出版", node_id: "local", workspace_id: "w", created_at: "2026-12-26" };
const bot = { id: "lin", name: "小林", role: "校对", provider_id: "pi", avatar: { shape: "cloud", tint: "blue" } };
const chat: DirectChat = {
  id: "chat", title: "讨论", project_id: project.id, bot_id: bot.id, bot_name: bot.name, bot_avatar: bot.avatar,
  created_at: project.created_at, updated_at: project.created_at, unread: 0,
};
const source = { direct_chat_id: chat.id, message_id: "m" };
const caps = { direct: true, ordinary_kernel: false, workspace: true, gated_launch: true };
const provider = { id: "pi", display_name: "本机", capabilities: caps, boundary_enforcement: "os_sandbox" };
const main = { id: "p", project_id: "p", node_id: "local", name: "主站", primary: true, root_path: "/private/hidden" };
const extra = { ...main, id: "other", name: "客户端", primary: false };
const repositories = "/api/v1/projects/p/repositories";
const primaryPin = { repository_id: main.id, base_commit: "a".repeat(40), source_revision: "1".repeat(64) };
const otherPin = { repository_id: extra.id, base_commit: "b".repeat(64), source_revision: "2".repeat(64) };
const primaryBase = { ...primaryPin, repository_name: main.name };
const otherBase = { ...otherPin, repository_name: extra.name };
const branch = { source, source_title: chat.title, message_count: 1, anchor_message_id: "copy", worktree: otherBase };
const result = { ...chat, title: "讨论的分支", id: "new", through_message_id: "copy", last_message_id: "copy", branch };
const button = (name: string) => screen.getByRole("button", { name });
const create = () => button("创建分支");
const toggle = () => screen.getByRole("switch", { name: "独立代码工作树" });
const choose = (value: string) => fireEvent.change(screen.getByRole("combobox", { name: "代码仓库" }), { target: { value } });
const conflict = (message: string, status = 412) => Response.json({ error: { message } }, { status });

function setup(current = chat, status = provider) {
  const choices = vi.fn(async () => Response.json([main, extra]));
  const preview = vi.fn(async (id: string) => Response.json(id === main.id ? primaryBase : otherBase));
  const submit = vi.fn(async (_init: RequestInit) => Response.json(result));
  const agents = [status, { id: "unsafe", display_name: "普通", capabilities: caps, boundary_enforcement: "unavailable" }];
  vi.stubGlobal("fetch", async (path: string, init: RequestInit) => {
    if (path.startsWith("/api/v1/bots?")) return Response.json({ items: [bot] });
    if (path === "/api/v1/providers") return Response.json(agents);
    if (path === repositories) return choices();
    if (path.startsWith(repositories + "/") && path.endsWith("/branch-base")) return preview(path.split("/")[6]);
    if (path === branchesPath && init.method === "POST") return submit(init);
    throw Error(path);
  });
  const list = { chats: [current], projects: [project], projectRevision: 0, providerRevision: 0, botRevision: 0,
    open: vi.fn(), refresh: vi.fn(), refreshProjects: vi.fn(), manageBots: vi.fn() };
  const props = { list, branch: { source, title: current.title, chat: current }, close: vi.fn() };
  const view = render(<NewDirectChat {...props} />);
  return { choices, preview, submit, list, props, ...view };
}

async function enable() {
  await waitFor(() => expect(toggle()).toBeEnabled());
  fireEvent.click(toggle());
}

it("只在开启后读取仓库，切仓丢弃迟到的基准，只提交用户核对的完整提交和来源", async () => {
  const { preview, choices, submit, list } = setup({ ...chat, branch: { ...branch, source: { ...source, direct_chat_id: "parent" } } });
  expect(await screen.findByRole("switch", { name: "独立代码工作树" })).not.toBeChecked();
  expect(choices).not.toHaveBeenCalled();
  let resolve!: (value: Response) => void;
  preview.mockReturnValueOnce(new Promise<Response>(done => { resolve = done; }));
  await enable();
  await waitFor(() => expect(preview).toHaveBeenCalledWith(main.id));
  expect(create()).toBeDisabled();
  choose(extra.id);
  expect(await screen.findByLabelText("基准提交")).toHaveTextContent(otherBase.base_commit);
  expect(screen.getByRole("dialog")).toHaveTextContent(/未提交.*合回/);
  expect(screen.getByRole("dialog")).not.toHaveTextContent(main.root_path);
  await act(async () => resolve(Response.json(primaryBase)));
  expect(screen.getByLabelText("基准提交")).toHaveTextContent(otherBase.base_commit);
  fireEvent.click(create());
  await waitFor(() => expect(list.open).toHaveBeenCalledWith(result.id));
  expect(JSON.parse(String(submit.mock.calls[0][0].body))).toEqual({ bot_id: bot.id, title: result.title, source, worktree: otherPin });
  expect(pendingWrites()).toEqual([]);
});

it("切回原仓时等待新预览，不能提交第一次读取的基准", async () => {
  const { preview } = setup();
  await enable();
  await screen.findByText(primaryPin.base_commit);
  let late!: (value: Response) => void;
  let current!: (value: Response) => void;
  preview.mockReturnValueOnce(new Promise<Response>(done => { late = done; }))
    .mockReturnValueOnce(new Promise<Response>(done => { current = done; }));
  choose(extra.id);
  choose(main.id);
  await act(async () => late(Response.json(otherBase)));
  expect(screen.queryByLabelText("基准提交")).toBeNull();
  expect(create()).toBeDisabled();
  const updated = { ...primaryBase, base_commit: "c".repeat(40) };
  await act(async () => current(Response.json(updated)));
  expect(screen.getByLabelText("基准提交")).toHaveTextContent(updated.base_commit);
  expect(create()).toBeEnabled();
});

it("主仓库提交变化后保留原选择，用户主动重新核对才可创建", async () => {
  const { submit, preview } = setup();
  submit.mockResolvedValueOnce(conflict("仓库提交已改变"));
  await enable();
  expect(await screen.findByLabelText("基准提交")).toHaveTextContent(primaryPin.base_commit);
  fireEvent.click(create());
  await screen.findByText(/仓库提交已改变/);
  expect(create()).toBeDisabled();
  expect(toggle()).toBeChecked();
  expect(preview).toHaveBeenCalledTimes(1);
  const next = { ...primaryBase, base_commit: "c".repeat(40) };
  preview.mockResolvedValueOnce(Response.json(next));
  fireEvent.click(button("重新核对基准"));
  await waitFor(() => expect(screen.getByLabelText("基准提交")).toHaveTextContent(next.base_commit));
  expect(create()).toBeEnabled();
  expect(submit).toHaveBeenCalledTimes(1);
});

it("仓库列表为空、读取失败、节点不符、预览错仓和无提交均须重新核对，不能降级", async () => {
  const { choices, preview, submit } = setup();
  choices.mockResolvedValueOnce(Response.json([])).mockResolvedValueOnce(conflict("读取失败", 503))
    .mockResolvedValueOnce(Response.json([{ ...main, node_id: "another" }]));
  preview.mockResolvedValueOnce(Response.json(otherBase)).mockResolvedValueOnce(conflict("仓库尚无提交"));
  await enable();
  for (const reason of [/没有可用的 Git 仓库/, /读取失败/, /节点不符/, /基准与所选仓库不符/, /仓库尚无提交/]) {
    await screen.findByText(reason);
    expect(toggle()).toBeChecked();
    expect(create()).toBeDisabled();
    expect(screen.queryByLabelText("基准提交")).toBeNull();
    fireEvent.click(button("重新核对基准"));
  }
  expect(await screen.findByLabelText("基准提交")).toHaveTextContent(primaryBase.base_commit);
  expect(submit).not.toHaveBeenCalled();
});

it.each([
  { ...provider, capabilities: { ...caps, workspace: false } },
  { ...provider, capabilities: { ...caps, gated_launch: false } },
  { ...provider, capabilities: { ...caps, ordinary_kernel: true } },
  { ...provider, capabilities: { ...caps, direct: false } },
  { ...provider, boundary_enforcement: "unavailable" },
])("Agent 能力不足时只允许普通分支 %#", async status => {
  const { choices } = setup(chat, status);
  expect(await screen.findByRole("switch")).toBeDisabled();
  expect(create()).toBeEnabled();
  expect(choices).not.toHaveBeenCalled();
});

it("支持普通执行内核的 Agent 可用，切换到无沙箱的 Agent 要求主动关闭或更换", async () => {
  setup(chat, { ...provider, capabilities: { ...caps, direct: false, ordinary_kernel: true } });
  await enable();
  await screen.findByLabelText("基准提交");
  fireEvent.click(screen.getByRole("button", { name: /选择 Agent 和模型/ }));
  const picker = within(screen.getByRole("dialog", { name: "选择 Agent 和模型" }));
  fireEvent.click(picker.getByRole("button", { name: "普通" }));
  fireEvent.click(picker.getByRole("button", { name: "应用选择" }));
  expect(screen.getByText(/沙箱/)).toBeVisible();
  expect(toggle()).toBeChecked();
  expect(create()).toBeDisabled();
  fireEvent.click(toggle());
  expect(create()).toBeEnabled();
});

it("项目缺失或归档时不能读取仓库，不能继续提交过期预览", async () => {
  const { props, list, rerender, choices } = setup();
  await enable();
  await screen.findByLabelText("基准提交");
  for (const projects of [[], [{ ...project, archived_at: project.created_at }]]) {
    rerender(<NewDirectChat {...props} list={{ ...list, projects }} />);
    expect(toggle()).toBeChecked();
    expect(create()).toBeDisabled();
    expect(screen.queryByLabelText("基准提交")).toBeNull();
  }
  expect(choices).toHaveBeenCalledTimes(1);
});

it("未关联项目时说明原因，仍可按原流程创建历史分支", async () => {
  const { choices } = setup({ ...chat, project_id: undefined });
  expect(await screen.findByRole("switch")).toBeDisabled();
  expect(screen.getByText(/未关联项目/)).toBeVisible();
  expect(create()).toBeEnabled();
  expect(choices).not.toHaveBeenCalled();
});

it("代码分支错回执后锁定原请求，重试沿用仓库、提交、项目和原标识", async () => {
  const { submit, list } = setup();
  submit.mockResolvedValueOnce(Response.json({ ...result, branch: { ...branch, worktree: primaryBase } }));
  await enable();
  await screen.findByLabelText("基准提交");
  choose(extra.id);
  await screen.findByText(otherBase.base_commit);
  fireEvent.click(create());
  await screen.findByText(/回执/);
  expect(list.open).not.toHaveBeenCalled();
  expect(toggle()).toBeDisabled();
  expect(screen.getByRole("combobox", { name: "代码仓库" })).toBeDisabled();
  const [saved] = pendingWrites();
  expect(saved.branchProject).toBe(project.id);
  fireEvent.click(button("重试原请求"));
  await waitFor(() => expect(list.open).toHaveBeenCalledWith(result.id));
  expect(submit).toHaveBeenCalledTimes(2);
  for (const [init] of submit.mock.calls) {
    expect(JSON.parse(String(init.body))).toEqual(saved.body);
    expect(new Headers(init.headers).get("Idempotency-Key")).toBe(saved.key);
  }
});

it("断线后 Agent 刷新使基准失效，提示到写入待确认核对同一请求", async () => {
  const { submit, list, props, rerender } = setup();
  submit.mockRejectedValueOnce(Error("断线"));
  await enable();
  await screen.findByText(primaryPin.base_commit);
  fireEvent.click(create());
  expect(await screen.findByRole("button", { name: "重试原请求" })).toBeEnabled();
  const [saved] = pendingWrites();
  rerender(<NewDirectChat {...props} list={{ ...list, providerRevision: 1 }} />);
  await screen.findByText(/原基准已失效/);
  expect(screen.getByText(/到「写入待确认」核对原请求/)).toBeVisible();
  expect(screen.queryByText(/可使用原请求重试/)).not.toBeInTheDocument();
  expect(button("重试原请求")).toBeDisabled();
  expect(button("重新核对基准")).toBeDisabled();
  expect(toggle()).toBeDisabled();
  expect(button("关闭新建分支")).toBeEnabled();
  expect(submit).toHaveBeenCalledTimes(1);
  expect(pendingWrites()).toEqual([saved]);
  const onRetry = vi.fn();
  submit.mockResolvedValueOnce(Response.json({ ...result, branch: { ...branch, worktree: primaryBase } }));
  rerender(<Journal onRetry={onRetry} projects={[project]} directChats={[chat]} />);
  fireEvent.click(button("重试原请求"));
  await waitFor(() => expect(onRetry).toHaveBeenCalledTimes(1));
  expect(submit).toHaveBeenCalledTimes(2);
  const [init] = submit.mock.calls[1];
  expect(new Headers(init.headers).get("Idempotency-Key")).toBe(saved.key);
  expect(JSON.parse(String(init.body))).toEqual(saved.body);
  expect(pendingWrites()).toEqual([]);
});

it.each(["移除", "更换标识", "修改项目", "更换提交"])("断线时另一个窗口已%s原请求，弹窗不能重发", async operation => {
  const { submit } = setup();
  let disconnect!: () => void;
  submit.mockReturnValueOnce(new Promise<Response>((_, reject) => { disconnect = () => reject(Error("断线")); }));
  await enable();
  await screen.findByText(primaryPin.base_commit);
  fireEvent.click(create());
  const [saved] = pendingWrites();
  const changed = operation === "移除" ? [] : [{ ...saved, ...(
    operation === "更换标识" ? { key: "other" } : operation === "修改项目" ? { branchProject: "another" } :
      { body: { bot_id: bot.id, source, title: result.title, worktree: otherPin } }) }];
  localStorage.setItem("aw:v1:writes", JSON.stringify(changed));
  await act(async () => disconnect());
  fireEvent.click(button("重试原请求"));
  expect(screen.getByRole("alert")).toHaveTextContent(/原请求已变化或已处理/);
  expect(submit).toHaveBeenCalledTimes(1);
  expect(pendingWrites()).toEqual(changed);
});

it("分支来源展开完整基准，删除项目后仅保留静态历史", () => {
  const props = { chat: result, blocked: false, onReturn: vi.fn() };
  const { rerender } = render(<BranchOrigin {...props} />);
  fireEvent.click(button("代码基准"));
  expect(screen.getByLabelText("基准提交")).toHaveTextContent(otherPin.base_commit);
  expect(screen.getByText(extra.name)).toBeVisible();
  fireEvent.click(button("代码基准"));
  expect(screen.queryByLabelText("基准提交")).toBeNull();
  rerender(<BranchOrigin {...props} chat={{ ...result, read_only: true, project_id: undefined }} />);
  expect(screen.getByLabelText("基准提交")).toHaveTextContent(otherPin.base_commit);
  expect(screen.queryByRole("button")).toBeNull();
});
