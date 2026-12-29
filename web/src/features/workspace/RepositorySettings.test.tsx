import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeAll, expect, it, vi } from "vitest";
import { stubDialogMethods } from "../../test/dialog";
import { ScopeSettings } from "./ScopeSettings";

beforeAll(stubDialogMethods);
afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
});

const path = "/api/v1/projects/p";
const repo = { id: "r", project_id: "p", node_id: "node", name: "界面", root_path: "/tmp/site", primary: false, revision: 1,
  setup_path: ".agent-workspace/setup.sh", has_trust: false };
const setup = { path: repo.setup_path, commit: "a".repeat(40), sha256: "c".repeat(64), trusted: false, content: "echo 仅供预览\n", preview_id: "secret", expires_at: 2000000000 };

async function open() {
  const target = { id: "p", workspace_id: "w", node_id: "node", name: "示例", created_at: "2026-01-01T00:00:00Z" };
  render(<ScopeSettings settings={{ type: "project", target, path }} parentArchived={false} onClose={vi.fn()} onMutation={vi.fn()} onDeleted={vi.fn()} />);
  fireEvent.change(screen.getByRole("textbox", { name: "名称" }), { target: { value: "名称草稿" } });
  const trigger = screen.getByRole("tab", { name: "Git 仓库" });
  fireEvent.click(trigger);
  await act(() => vi.dynamicImportSettled());
  return trigger;
}

it("预览需要显式确认，过期后必须重新核对，不保留可重放的信任请求", async () => {
  const writes: unknown[] = [];
  let version = 0;
  vi.stubGlobal("fetch", async (url: string, options: RequestInit) => {
    if (url === path + "/repositories") return Response.json([repo]);
    if (url.endsWith("/setup")) return Response.json({ ...setup, preview_id: "preview-" + ++version });
    writes.push([url, options.method, JSON.parse(options.body as string), localStorage.getItem("aw:v1:writes")]);
    return Response.json({ error: { message: "确认已过期", code: "precondition_failed" } }, { status: 412 });
  });
  const trigger = await open();
  fireEvent.click(await screen.findByRole("button", { name: "管理仓库 界面" }));
  expect(await screen.findByText("echo 仅供预览")).toBeVisible();
  expect(screen.getByText(/不在摘要中/)).toBeVisible();
  expect(screen.getByText("SHA-256")).not.toBeVisible();
  fireEvent.click(screen.getByText("查看版本与摘要"));
  expect(screen.getByText(setup.sha256)).toBeVisible();
  expect(screen.getByText(setup.commit)).toBeVisible();
  const approve = screen.getByRole("button", { name: "信任此脚本" });
  expect(approve).toBeDisabled();
  fireEvent.click(screen.getByRole("checkbox"));
  fireEvent.click(approve);
  expect(await screen.findByText(/确认已过期/)).toBeVisible();
  expect(writes).toEqual([[path + "/repositories/r/setup/trust", "PUT", { confirm: true, preview_id: "preview-1", expires_at: setup.expires_at }, null]]);
  expect(screen.queryByRole("button", { name: "信任此脚本" })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "重新预览" }));
  expect(await screen.findByRole("button", { name: "信任此脚本" })).toBeDisabled();
  expect(screen.queryByText(/确认已过期/)).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "返回仓库列表" }));
  expect(await screen.findByRole("button", { name: "管理仓库 界面" })).toHaveFocus();
  fireEvent.click(screen.getByRole("tab", { name: "基本设置" }));
  expect(trigger).toHaveAttribute("aria-selected", "false");
  expect(screen.getByRole("textbox", { name: "名称" })).toHaveValue("名称草稿");
});

it("读取失败保留重试入口，脚本不可读时仍可撤销旧信任，移除前说明保留目录", async () => {
  let listing = 0;
  let trusted = true;
  let removed = false;
  const unavailable = () => Response.json({ error: { message: "无法读取", code: "unavailable" } }, { status: 503 });
  vi.stubGlobal("fetch", async (url: string, options: RequestInit) => {
    if (url.endsWith("/repositories")) return ++listing === 1 ? unavailable() : Response.json(removed ? [] : [{ ...repo, has_trust: trusted }]);
    if (url.endsWith("/setup")) return unavailable();
    if (options.method === "DELETE" && url.endsWith("/setup/trust")) trusted = false;
    if (options.method === "DELETE" && url.endsWith("/r")) removed = true;
    return Response.json({ ...repo, revision: 2, has_trust: false });
  });
  await open();
  expect(await screen.findByText(/无法读取/)).toBeVisible();
  expect(screen.queryByText("尚未添加仓库")).toBeNull();
  expect(screen.getByRole("button", { name: "添加仓库" })).toBeDisabled();
  fireEvent.click(screen.getByRole("button", { name: "重新读取仓库" }));
  const row = await screen.findByRole("button", { name: "管理仓库 界面" });
  expect(screen.getByRole("region", { name: "仓库列表" })).toHaveFocus();
  fireEvent.click(row);
  expect(await screen.findByText(/无法读取/)).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "撤销信任" }));
  await waitFor(() => expect(screen.queryByRole("button", { name: "撤销信任" })).toBeNull());
  expect(trusted).toBe(false);
  await waitFor(() => expect(screen.getByText("已撤销信任。").closest('[role="status"]')).toBeVisible());
  fireEvent.click(screen.getByRole("button", { name: "移除仓库" }));
  expect(screen.queryByText("已撤销信任。")).toBeNull();
  expect(screen.getByText(/保留本机目录/)).toBeVisible();
  expect(removed).toBe(false);
  fireEvent.click(screen.getByRole("button", { name: "确认移除" }));
  await waitFor(() => expect(screen.getByText("尚未添加仓库")).toBeVisible());
  expect(screen.getByRole("status")).toHaveTextContent("已移除仓库，保留本机目录。");
  expect(screen.queryByRole("button", { name: "关闭通知" })).toBeNull();
  expect(removed).toBe(true);
});

it("原脚本消失后提示任务受阻，仍可撤销信任", async () => {
  vi.stubGlobal("fetch", async (url: string) => url.endsWith("/repositories")
    ? Response.json([{ ...repo, has_trust: true }])
    : Response.json({ path: repo.setup_path, commit: setup.commit, trusted: false }));
  await open();
  fireEvent.click(await screen.findByRole("button", { name: "管理仓库 界面" }));
  expect(await screen.findByText(/找不到已信任的脚本/)).toBeVisible();
  expect(screen.queryByText(/无需初始化/)).toBeNull();
  expect(screen.getByRole("button", { name: "撤销信任" })).toBeEnabled();
  expect(screen.queryByRole("button", { name: "信任此脚本" })).toBeNull();
});

it("编辑仓库时取消放弃会保留字段，确认放弃后回到原行，切换仓库不串用草稿", async () => {
  const other = { ...repo, id: "other", name: "服务", root_path: "/tmp/server" };
  vi.stubGlobal("fetch", async (url: string) => Response.json(url.endsWith("/setup") ? setup : [repo, other]));
  await open();
  const row = await screen.findByRole("button", { name: "管理仓库 界面" });
  fireEvent.click(row);
  const dialog = screen.getByRole("dialog");
  const name = screen.getByRole("textbox", { name: "仓库名称" });
  fireEvent.change(name, { target: { value: "编辑中的名称" } });
  fireEvent.change(screen.getByRole("textbox", { name: "初始化脚本相对路径" }), { target: { value: "dev.sh" } });
  fireEvent.click(screen.getByRole("button", { name: "关闭仓库编辑" }));
  expect(screen.getByRole("button", { name: "继续编辑" })).toHaveFocus();
  fireEvent(dialog, new Event("cancel", { cancelable: true }));
  expect(screen.getByRole("textbox", { name: "仓库名称" })).toHaveValue("编辑中的名称");
  expect(screen.getByRole("textbox", { name: "初始化脚本相对路径" })).toHaveValue("dev.sh");
  fireEvent.click(dialog);
  fireEvent.click(screen.getByRole("button", { name: "放弃修改" }));
  await waitFor(() => expect(screen.getByRole("button", { name: "管理仓库 界面" })).toHaveFocus());
  fireEvent.click(screen.getByRole("button", { name: "管理仓库 服务" }));
  expect(screen.getByRole("textbox", { name: "仓库名称" })).toHaveValue("服务");
  expect(screen.getByRole("textbox", { name: "初始化脚本相对路径" })).toHaveValue(repo.setup_path);
  expect(await screen.findByText("echo 仅供预览")).toBeVisible();
});

it("保存期间不能重复提交或退出，拒绝回执后允许继续修改", async () => {
  let finish!: (response: Response) => void;
  const write = vi.fn(() => new Promise<Response>(resolve => { finish = resolve; }));
  vi.stubGlobal("fetch", async (url: string, options: RequestInit) => {
    if (options.method === "PATCH") return write();
    return Response.json(url.endsWith("/setup") ? setup : [repo]);
  });
  await open();
  fireEvent.click(await screen.findByRole("button", { name: "管理仓库 界面" }));
  const field = screen.getByRole("textbox", { name: "仓库名称" });
  fireEvent.change(field, { target: { value: "编辑中的名称" } });
  const save = screen.getByRole("button", { name: "保存仓库设置" });
  fireEvent.click(save);
  expect(save).toBeDisabled();
  expect(field).toBeDisabled();
  fireEvent.click(save);
  const dialog = screen.getByRole("dialog", { busy: true });
  fireEvent(dialog, new Event("cancel", { cancelable: true }));
  expect(dialog).toBeVisible();
  expect(write).toHaveBeenCalledOnce();
  finish(Response.json({ error: { code: "conflict", message: "版本已变化" } }, { status: 409 }));
  expect(await screen.findByText(/版本已变化/)).toBeVisible();
  expect(field).toBeEnabled();
  expect(field).toHaveValue("编辑中的名称");
});

it("切换页签时忽略上次读取的结果，项目草稿和弹窗保持不变", async () => {
  let resolve!: (response: Response) => void;
  const read = vi.fn().mockImplementationOnce(() => new Promise<Response>(finish => { resolve = finish; }))
    .mockImplementationOnce(async () => Response.json([repo]));
  vi.stubGlobal("fetch", read);
  const trigger = await open();
  const dialog = screen.getByRole("dialog");
  const basic = screen.getByRole("tab", { name: "基本设置" });
  fireEvent.click(basic);
  expect(screen.getByRole("textbox", { name: "名称" })).toHaveValue("名称草稿");
  fireEvent.click(trigger);
  const row = await screen.findByRole("button", { name: "管理仓库 界面" });
  await act(async () => resolve(Response.json([])));
  expect(row).toBeEnabled();
  expect(read).toHaveBeenCalledTimes(2);
  expect(screen.getAllByRole("dialog", { hidden: true })).toEqual([dialog]);
  fireEvent.click(basic);
  expect(screen.getByRole("textbox", { name: "名称" })).toHaveValue("名称草稿");
});

it("选目录与仓库编辑共用弹窗，取消后忽略旧请求，保留两层草稿与返回焦点", async () => {
  let resolve!: (response: Response) => void;
  const first = new Promise<Response>(finish => { resolve = finish; });
  const directory = (path: string) => Response.json({ node_id: "node", path, items: [], selectable: true, truncated: false });
  let visits = 0;
  vi.stubGlobal("fetch", async (url: string) => url.endsWith("/repositories") ? Response.json([]) :
    ++visits === 1 ? first : directory("/workspace/second"));
  await open();
  const dialog = screen.getByRole("dialog");
  fireEvent.click(await screen.findByRole("button", { name: "添加仓库" }));
  fireEvent.change(screen.getByRole("textbox", { name: "仓库名称" }), { target: { value: "用户端" } });
  expect(screen.getByRole("tab", { name: "基本设置" })).toBeDisabled();
  const browse = () => screen.getByRole("button", { name: "浏览本机目录" });
  fireEvent.click(browse());
  expect(screen.getAllByRole("dialog", { hidden: true })).toEqual([dialog]);
  expect(screen.getByLabelText("绝对路径")).toHaveFocus();
  expect(screen.queryByRole("button", { name: "确认添加" })).toBeNull();
  fireEvent(dialog, new Event("cancel", { cancelable: true }));
  expect(browse()).toHaveFocus();
  fireEvent.click(browse());
  await waitFor(() => expect(screen.getByLabelText("绝对路径")).toHaveValue("/workspace/second"));
  await act(async () => resolve(directory("/workspace/stale")));
  expect(screen.getByLabelText("绝对路径")).toHaveValue("/workspace/second");
  fireEvent.click(screen.getByRole("button", { name: "选择当前目录" }));
  expect(browse()).toHaveFocus();
  expect(screen.getByRole("textbox", { name: "仓库名称" })).toHaveValue("用户端");
  expect(screen.getByText("/workspace/second")).toBeVisible();
  expect(screen.getByRole("button", { name: "确认添加" })).toBeEnabled();
  fireEvent.click(screen.getByRole("button", { name: "返回仓库列表" }));
  fireEvent.click(screen.getByRole("button", { name: "放弃修改" }));
  await waitFor(() => expect(screen.getByRole("button", { name: "添加仓库" })).toHaveFocus());
  fireEvent.click(screen.getByRole("tab", { name: "基本设置" }));
  expect(screen.getByRole("textbox", { name: "名称" })).toHaveValue("名称草稿");
  expect(screen.getAllByRole("dialog", { hidden: true })).toEqual([dialog]);
});
