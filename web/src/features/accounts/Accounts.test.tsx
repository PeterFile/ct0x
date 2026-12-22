import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { accountsPath, type ProviderAccount } from "../../api/accounts";
import type { ApiRequest, RequestOptions } from "../../api/client";
import { accountDriver } from "../../test/accountDriver";
import { providerStatus } from "../../test/provider";
import OperationsPanel from "../operations";

const account: ProviderAccount = {
  id: "work", provider_id: "codex", label: "工作账号", priority: 1, revision: 4, auth_revision: 1,
  paused: false, default: false, login_command: "CODEX_HOME=/home/work codex login", auth_present: true,
};

async function show(request: (path: string, options?: RequestOptions) => Promise<unknown>) {
  const providers = [accountDriver("codex", "Codex"), accountDriver("claude", "Claude Code"),
    { ...accountDriver("orbit", "轨道", "在终端完成确认"), install: "missing" }, providerStatus];
  const load = async (path: string, options?: RequestOptions) => path === "/api/v1/providers" ? providers : request(path, options);
  render(<OperationsPanel section="accounts" revision={0} members={[]} request={load as ApiRequest} />);
  await act(() => vi.dynamicImportSettled());
}

async function click(name: string) {
  const button = await screen.findByRole("button", { name });
  await waitFor(() => expect(button).toBeEnabled());
  fireEvent.click(button);
}

it("创建账号后按服务商显示登录命令，检查凭据后重新读取状态", async () => {
  const created = { ...account, provider_id: "orbit", login_command: "ORBIT_HOME=/home/orbit orbit sign-in", auth_present: false };
  const request = vi.fn().mockResolvedValueOnce([]).mockResolvedValueOnce(created)
    .mockResolvedValueOnce([created]).mockResolvedValueOnce({ ...created, auth_present: true })
    .mockResolvedValue([{ ...created, auth_present: true }]);
  await show(request);
  await click("添加 轨道 账号");
  fireEvent.change(screen.getByLabelText("账号别名"), { target: { value: "  工作账号  " } });
  await click("添加并查看登录命令");
  expect(await screen.findByText(created.login_command)).toBeVisible();
  expect(screen.getByText(/在终端完成确认/)).toBeVisible();
  expect(request).toHaveBeenCalledWith(accountsPath, { method: "POST", body: { provider_id: "orbit", label: "工作账号" } });
  expect(screen.getByRole("article")).toHaveTextContent("未检测到凭据");
  await click("已登录，检查凭据");
  expect(request).toHaveBeenCalledWith(accountsPath + "/work", { method: "PATCH", body: { reauth: true, revision: 4 } });
  await waitFor(() => expect(screen.getByRole("article")).toHaveTextContent("已检测到凭据"));
  expect(screen.queryByText(created.login_command)).toBeNull();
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

it("列表按优先级排序，编辑仅提交选中账号的别名、顺序和版本", async () => {
  const backup = { ...account, id: "other", label: "备用账号", priority: 2 };
  const request = vi.fn().mockResolvedValueOnce([backup, account]).mockResolvedValueOnce(backup)
    .mockResolvedValue([{ ...backup, priority: 1 }, { ...account, priority: 2, label: "项目账号" }]);
  await show(request);
  const rows = await screen.findAllByRole("article");
  expect(rows[0]).toHaveTextContent("工作账号");
  fireEvent.click(within(rows[0]).getByRole("button", { name: "管理" }));
  fireEvent.change(screen.getByLabelText("账号别名"), { target: { value: "项目账号" } });
  fireEvent.change(screen.getByLabelText("备用顺序"), { target: { value: "2" } });
  await click("保存");
  expect(request).toHaveBeenCalledWith(accountsPath + "/work", { method: "PATCH", body: { label: "项目账号", priority: 2, revision: 4 } });
  expect(await screen.findByRole("article", { name: "项目账号" })).toBeVisible();
  expect(screen.getAllByRole("article")[0]).toHaveTextContent("备用账号");
});

it.each([
  ["设为默认", {}, { default: true }],
  ["恢复本机默认", { default: true }, { default: false }],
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
  await click("添加并查看登录命令");
  expect(await screen.findByRole("alert")).toHaveTextContent("账号别名已存在");
  expect(screen.getByLabelText("账号别名")).toHaveValue("研发");
});
