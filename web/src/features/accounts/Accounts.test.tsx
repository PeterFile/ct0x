import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { accountsPath, type ProviderAccount } from "../../api/accounts";
import type { ApiRequest, RequestOptions } from "../../api/client";
import { accountDriver } from "../../test/accountDriver";
import { providerStatus } from "../../test/provider";
import { Quotas } from "./QuotaMonitor";
import OperationsPanel from "../operations";

afterEach(() => {
  vi.unstubAllGlobals();
  window.history.replaceState(null, "", "/");
});

const account: ProviderAccount = {
  id: "work", provider_id: "codex", label: "工作账号", priority: 1, revision: 4, auth_revision: 1,
  paused: false, default: false, login_command: "CODEX_HOME=/home/work codex login", auth_present: true,
};

async function show(request: (path: string, options?: RequestOptions) => Promise<unknown>) {
  const providers = [accountDriver("codex", "Codex"), accountDriver("claude", "Claude Code"),
    { ...accountDriver("orbit", "轨道", "在终端完成确认"), install: "missing" }, providerStatus];
  const load = async (path: string, options?: RequestOptions) => path === "/api/v1/providers" ? providers : request(path, options);
  const view = render(<OperationsPanel section="accounts" revision={0} members={[]} request={load as ApiRequest} />);
  await act(() => vi.dynamicImportSettled());
  return view;
}

async function click(name: string) {
  const button = await screen.findByRole("button", { name });
  await waitFor(() => expect(button).toBeEnabled());
  fireEvent.click(button);
}

it("加载期间显示单一账号骨架屏，创建账号后检查凭据并隐藏正常态噪音", async () => {
  const created = { ...account, provider_id: "orbit", login_command: "ORBIT_HOME=/home/orbit orbit sign-in", auth_present: false };
  const request = vi.fn().mockResolvedValueOnce([]).mockResolvedValueOnce(created)
    .mockResolvedValueOnce([created]).mockResolvedValueOnce({ ...created, auth_present: true })
    .mockResolvedValue([{ ...created, auth_present: true }]);
  await show(request);
  expect(screen.queryByText(/0 个账号/)).toBeNull();
  await click("添加 轨道 账号");
  const alias = screen.getByRole("textbox", { name: "账号别名" });
  expect(alias).toHaveFocus();
  expect(alias).toBeRequired();
  const primaryButtons = document.querySelectorAll('button[data-variant="primary"]');
  expect(primaryButtons).toHaveLength(1);
  expect(primaryButtons[0]).toHaveTextContent("添加账号");
  for (const value of ["   ", "名".repeat(65)]) {
    fireEvent.change(alias, { target: { value } });
    expect(alias).toBeInvalid();
    await click("添加账号");
    expect(request).toHaveBeenCalledOnce();
  }
  fireEvent.change(alias, { target: { value: "  工作账号  " } });
  await click("添加账号");
  expect(await screen.findByText(created.login_command)).toBeVisible();
  expect(screen.getByText(/在运行工作区的电脑上/)).toBeVisible();
  expect(screen.getByText(/在终端完成确认/)).toBeVisible();
  expect(request).toHaveBeenCalledWith(accountsPath, { method: "POST", body: { provider_id: "orbit", label: "工作账号" } });
  expect(screen.getByRole("article")).toHaveTextContent("未检测到凭据");
  await click("已登录，检查凭据");
  expect(request).toHaveBeenCalledWith(accountsPath + "/work", { method: "PATCH", body: { reauth: true, revision: 4 } });
  await waitFor(() => expect(screen.queryByText(created.login_command)).toBeNull());
  expect(screen.queryByText("已检测到凭据")).toBeNull();
  expect(screen.queryByText("顺序 1")).toBeNull();
});

it("多接口未返回前统一显示 accounts 骨架屏", async () => {
  let resolveAccounts!: (value: ProviderAccount[]) => void;
  const load = async (path: string) => {
    if (path === "/api/v1/providers") return [accountDriver("codex", "Codex")];
    return new Promise<ProviderAccount[]>(resolve => { resolveAccounts = resolve; });
  };
  const { container } = render(<OperationsPanel section="accounts" revision={0} members={[]} request={load as ApiRequest} />);
  await act(() => vi.dynamicImportSettled());
  expect(container.querySelector('.read-skeleton[data-kind="accounts"]')).toBeInTheDocument();
  await act(async () => resolveAccounts([]));
  expect(await screen.findByRole("region", { name: "Codex" })).toBeVisible();
});

it("复制登录命令失败后可重试，提示随结果更新且不会检查凭据", async () => {
  const writeText = vi.fn().mockRejectedValueOnce(new Error()).mockResolvedValue(undefined);
  vi.stubGlobal("navigator", { clipboard: { writeText } });
  const request = vi.fn().mockResolvedValue([account]);
  await show(request);
  await click("重新登录");
  await click("复制命令");
  expect(await screen.findByText("无法访问剪贴板，请手动复制命令。")).toBeVisible();
  await click("复制命令");
  expect(await screen.findByText("已复制登录命令。")).toBeVisible();
  expect(screen.queryByText("无法访问剪贴板，请手动复制命令。")).toBeNull();
  expect(writeText).toHaveBeenCalledWith(account.login_command);
  expect(request).toHaveBeenCalledOnce();
});

it("没有账号或额度能力时展示带前往服务商动作的空态并可刷新", async () => {
  const catalog = vi.fn().mockResolvedValueOnce([providerStatus]).mockResolvedValue([accountDriver("codex", "Codex")]);
  const list = vi.fn().mockResolvedValueOnce([]).mockResolvedValue([{ ...account, default: true }]);
  const request = async (path: string) => path === "/api/v1/providers" ? catalog() : list();
  render(<OperationsPanel section="accounts" revision={0} members={[]} request={request as ApiRequest} />);
  await act(() => vi.dynamicImportSettled());
  const empty = await screen.findByText("当前服务商均未提供账号管理或额度查询。");
  expect(empty.closest('[role="status"], [role="alert"]')).toBeNull();
  expect(screen.getByRole("link", { name: "前往服务商" })).toHaveAttribute("href", expect.stringContaining("#aw?page=providers"));
  expect(screen.queryByRole("tab", { name: "自动切换" })).toBeNull();
  await click("刷新列表");
  const row = await screen.findByRole("article", { name: "工作账号" });
  expect(within(row).getByRole("heading")).toHaveTextContent("默认");
  expect(within(row).getByRole("button", { name: "管理" })).toBeEnabled();
  expect(empty).not.toBeInTheDocument();
});

it("保留未登记和没有账号能力的历史账号，不提供登录、管理或新增入口", async () => {
  await show(async () => [{ ...account, provider_id: "retired" }, { ...account, id: "other", provider_id: "local", label: "历史" }]);
  for (const name of ["retired", "本机助手"]) {
    const group = within(await screen.findByRole("region", { name }));
    expect(group.getByRole("article")).toHaveTextContent("仅供查看");
    expect(group.queryByRole("button")).toBeNull();
  }
  expect(screen.queryByRole("button", { name: /添加 Pi/ })).toBeNull();
});

it("目录读取失败仍显示只读账号，重试后恢复操作", async () => {
  const catalog = vi.fn().mockRejectedValueOnce(new Error()).mockResolvedValue([accountDriver("codex", "Codex")]);
  const request = async (path: string) => path === "/api/v1/providers" ? catalog() : [account];
  render(<OperationsPanel section="accounts" revision={0} members={[]} request={request as ApiRequest} />);
  await act(() => vi.dynamicImportSettled());
  expect(await screen.findByRole("article", { name: "工作账号" })).toHaveTextContent("仅供查看");
  expect(screen.queryByRole("button", { name: "管理" })).toBeNull();
  await click("重新读取服务商目录");
  expect(await screen.findByRole("button", { name: "管理" })).toBeVisible();
});

it("列表按优先级排序，多账号显示顺序且编辑仅提交选中账号的别名、顺序和版本", async () => {
  const backup = { ...account, id: "other", label: "备用账号", priority: 2 };
  const request = vi.fn().mockResolvedValueOnce([backup, account]).mockResolvedValueOnce(backup)
    .mockResolvedValue([{ ...backup, priority: 1 }, { ...account, priority: 2, label: "项目账号" }]);
  await show(request);
  const rows = await screen.findAllByRole("article");
  expect(rows[0]).toHaveTextContent("工作账号");
  expect(rows[0]).toHaveTextContent("顺序 1");
  fireEvent.click(within(rows[0]).getByRole("button", { name: "管理" }));
  fireEvent.change(screen.getByLabelText("账号别名"), { target: { value: "项目账号" } });
  fireEvent.change(screen.getByLabelText("备用顺序"), { target: { value: "2" } });
  await click("保存账号");
  expect(request).toHaveBeenCalledWith(accountsPath + "/work", { method: "PATCH", body: { label: "项目账号", priority: 2, revision: 4 } });
  expect(await screen.findByRole("article", { name: "项目账号" })).toBeVisible();
  expect(screen.getAllByRole("article")[0]).toHaveTextContent("备用账号");
});

it.each([
  ["设为默认", {}, { default: true }],
  ["恢复本机配置", { default: true }, { default: false }],
  ["暂停使用", { default: true }, { paused: true }],
  ["恢复使用", { paused: true }, { paused: false }],
])("对当前版本执行%s", async (label, initial, patch) => {
  const request = vi.fn().mockResolvedValueOnce([{ ...account, ...initial }]).mockResolvedValueOnce(account).mockResolvedValue([account]);
  await show(request);
  await click("管理");
  await click(label);
  await waitFor(() => expect(request).toHaveBeenCalledTimes(3));
  expect(request).toHaveBeenCalledWith(accountsPath + "/work", { method: "PATCH", body: { ...patch, revision: 4 } });
});

it("没有凭据时禁止设为默认，取消移除不提交，确认后只移除目标", async () => {
  const request = vi.fn().mockResolvedValueOnce([{ ...account, auth_present: false }]).mockResolvedValueOnce(account).mockResolvedValue([]);
  await show(request);
  await click("管理");
  expect(screen.getByRole("button", { name: "设为默认" })).toBeDisabled();
  await click("移除账号");
  expect(screen.getByText(/确认从工作区移除/)).toBeVisible();
  expect(screen.getByText(/本机登录文件会保留/)).toBeVisible();
  await click("取消");
  expect(request).toHaveBeenCalledTimes(1);
  await click("移除账号");
  await click("确认移除");
  expect(request).toHaveBeenCalledWith(accountsPath + "/work", { method: "DELETE", body: { revision: 4 } });
  await waitFor(() => expect(screen.queryByRole("article")).toBeNull());
});

it("列表读取失败可重试，创建失败保留别名", async () => {
  const request = vi.fn().mockRejectedValueOnce(new Error()).mockResolvedValueOnce([])
    .mockRejectedValueOnce({ status: 409, problem: { message: "账号别名已存在" } });
  await show(request);
  await click("重新读取账号列表");
  await click("添加 Claude Code 账号");
  fireEvent.change(screen.getByLabelText("账号别名"), { target: { value: "研发" } });
  await click("添加账号");
  expect(await screen.findByRole("alert")).toHaveTextContent("账号别名已存在");
  expect(screen.getByLabelText("账号别名")).toHaveValue("研发");
});

it.each([
  [{ auth_present: false }, "暂未检测到凭据，请检查登录结果。"],
  [{ id: "wrong" }, "检查结果与当前账号不符，请刷新列表核对。"],
  [{ provider_id: "other" }, "检查结果与当前账号不符，请刷新列表核对。"],
] as const)("检查未确认时留在当前账号，不显示绿色成功提示 %s", async (result, text) => {
  const original = { ...account, auth_present: false };
  const request = vi.fn().mockResolvedValueOnce([original]).mockResolvedValueOnce({ ...account, ...result })
    .mockResolvedValueOnce([original]).mockResolvedValueOnce(account).mockResolvedValue([account]);
  await show(request);
  await click("登录");
  await click("已登录，检查凭据");
  const row = await screen.findByRole("article", { name: account.label });
  const notice = await within(row).findByText(text);
  expect(notice).toHaveAttribute("role", "status");
  expect(document.querySelector('.toast-card[data-variant="success"]')).toBeNull();
  expect(screen.queryByText("已检测到凭据，登录配置已更新。")).toBeNull();
  expect(screen.getByText(account.login_command)).toBeVisible();
  await click("已登录，检查凭据");
  expect(await screen.findByText("已检测到凭据，登录配置已更新。")).toBeVisible();
  await click("管理");
  expect(screen.queryByText("已检测到凭据，登录配置已更新。")).toBeNull();
  expect(screen.queryByText(text)).toBeNull();
  expect(request.mock.calls.filter(([, options]) => options?.method === "PATCH")).toHaveLength(2);
});

it("移除前展示已保存的对象，取消和退出都还焦并保留未保存的别名、顺序", async () => {
  const other = { ...account, id: "other", priority: 2, label: "协作账号" };
  const request = vi.fn().mockResolvedValue([{ ...account, default: true }, other]);
  await show(request);
  const row = within(await screen.findByRole("article", { name: account.label }));
  fireEvent.click(row.getByRole("button", { name: "管理" }));
  fireEvent.change(row.getByLabelText("账号别名"), { target: { value: "新名称" } });
  fireEvent.change(row.getByLabelText("备用顺序"), { target: { value: "2" } });
  const trigger = row.getByRole("button", { name: "移除账号" });
  for (const method of ["keyboard", "button"]) {
    fireEvent.click(trigger);
    expect(row.getByText(/本机登录文件会保留/)).toHaveTextContent(/工作账号.*恢复本机配置/);
    expect(row.queryByRole("button", { name: "保存账号" })).toBeNull();
    const cancel = row.getByRole("button", { name: "取消" });
    expect(cancel).toHaveFocus();
    if (method === "keyboard") fireEvent.keyDown(cancel, { key: "Escape" });
    else fireEvent.click(cancel);
    expect(trigger).toHaveFocus();
    expect(row.getByLabelText("账号别名")).toHaveValue("新名称");
    expect(row.getByLabelText("备用顺序")).toHaveValue("2");
  }
  expect(request).toHaveBeenCalledOnce();
});

it("只有模板使用时摘要仍可辨认，移除前提示固定使用的限制", async () => {
  const request = vi.fn().mockResolvedValue([{ ...account, assignments: [
    { kind: "profile", name: "编辑模板", owner_id: "editor", fixed: true },
  ] }]);
  await show(request);
  fireEvent.click(await screen.findByText("1 个模板使用此账号"));
  expect(screen.getByText("模板 编辑模板 固定使用")).toBeVisible();
  await click("管理");
  await click("移除账号");
  expect(screen.getByText("请先切换固定使用此账号的成员和模板。")).toBeVisible();
  expect(request).toHaveBeenCalledOnce();
});

it("支持通过 URL 持久化账号与自动切换标签页及成员", async () => {
  const direct = "a".repeat(32);
  window.history.replaceState(null, "", "#aw?page=accounts&direct=" + direct);
  const request = vi.fn(async (path: string) => {
    if (path === accountsPath) return [account];
    if (path === "/api/v1/me/routing") return { items: [] };
    return [];
  });
  await show(request);
  fireEvent.click(await screen.findByRole("tab", { name: "自动切换" }));
  expect(window.location.hash).toBe("#aw?page=accounts&tab=routing&direct=" + direct);
  expect(await screen.findByText("暂无可设置的本机成员。")).toBeVisible();
  fireEvent.click(screen.getByRole("tab", { name: "账号与额度" }));
  expect(window.location.hash).toBe("#aw?page=accounts&direct=" + direct);
});

it("账号和服务商已读取时仍等待首份额度报告，避免先显示空行再跳动", async () => {
  const driver = accountDriver("codex", "Codex");
  const load = async (path: string) => path === accountsPath ? [account]
    : [{ ...driver, capabilities: { ...driver.capabilities, quota: true } }];
  const view = (ready: boolean) => <Quotas.Provider value={{ reload: vi.fn(),
    data: ready ? { monitoring: true, threshold: 80, alerts: [], items: [] } : undefined }}>
    <OperationsPanel section="accounts" revision={0} members={[]} request={load as ApiRequest} />
  </Quotas.Provider>;
  const { rerender } = render(view(false));
  await act(() => vi.dynamicImportSettled());
  expect(screen.getByRole("status")).toHaveTextContent("正在读取账号与额度");
  expect(screen.queryByRole("region", { name: "Codex" })).toBeNull();
  rerender(view(true));
  expect(await screen.findByRole("region", { name: "Codex" })).toBeVisible();
  expect(screen.getByRole("switch", { name: "额度低时提醒" })).toBeVisible();
});
