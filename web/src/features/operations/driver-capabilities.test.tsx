import { stubDialogMethods } from "../../test/dialog";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type { QuotaReport } from "../../api/quotas";
import { accountDriver } from "../../test/accountDriver";
import { Quotas } from "../accounts/QuotaMonitor";
import OperationsPanel from ".";
import type { ApiRequest } from "./shared";

stubDialogMethods();

const driver = accountDriver("seabird", "海燕");

it("服务商详情保持打开时，按最新能力独立切换模型连接和程序选择", async () => {
  const connection = { candidates: [{ provider: "lab", model: "fast" }] };
  const installation = { id: driver.id, name: driver.display_name, candidates: [
    { install: "installed", path: "/opt/seabird", version: "1.0" },
  ] };
  let capabilities = { ...driver.capabilities, connection_config: true };
  const request = async (path: string) => {
    if (path === "/api/v1/me/accounts") return [];
    if (path === "/api/v1/providers") return [{ ...driver, capabilities, connection }];
    if (path.endsWith("/candidates")) return [installation];
    if (path.endsWith("/discovered")) return [];
    throw Error(path);
  };
  const panel = (revision: number) =>
    <OperationsPanel section="providers" revision={revision} members={[]} request={request as ApiRequest} />;
  const { rerender } = render(panel(0));
  fireEvent.click(await screen.findByRole("button", { name: "添加服务" }));
  fireEvent.click(await screen.findByRole("button", { name: /^海燕/ }));
  const connect = { name: "检测并连接" };
  const save = { name: "指定运行程序" };
  expect(await screen.findByRole("button", connect)).toBeVisible();
  expect(screen.queryByRole("button", save)).toBeNull();

  capabilities = { ...capabilities, connection_config: false, binary_selection: true };
  rerender(panel(1));
  expect(await screen.findByRole("button", save)).toBeVisible();
  expect(screen.queryByRole("button", connect)).toBeNull();
  expect(screen.queryByRole("combobox", { name: "模型选择" })).toBeNull();

  capabilities = { ...capabilities, connection_config: true };
  rerender(panel(2));
  expect(await screen.findByRole("button", connect)).toBeVisible();
  expect(screen.getByRole("button", save)).toBeVisible();
});

it("同一服务商切换账号和额度能力时，保留的账号配置和额度数据不会开启已撤销的操作", async () => {
  const report: QuotaReport = {
    monitoring: true, threshold: 80, alerts: [], items: [{
      provider_id: driver.id, account_id: "", auth_revision: 0, default: true, paused: false, stale: false, status: "ok",
    }],
  };
  let capabilities = driver.capabilities;
  const request = async (path: string) => path === "/api/v1/providers" ? [{ ...driver, capabilities }] : [];
  const panel = (revision: number) => <Quotas.Provider value={{ data: report, reload: vi.fn() }}>
    <OperationsPanel section="accounts" revision={revision} members={[]} request={request as ApiRequest} />
  </Quotas.Provider>;
  const { rerender } = render(panel(0));
  await act(() => vi.dynamicImportSettled());
  const add = { name: "添加 海燕 账号" };
  const refresh = { name: "刷新额度" };
  expect(await screen.findByRole("button", add)).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "管理海燕" }));
  expect(screen.queryByRole("menuitem", refresh)).toBeNull();
  fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape" });

  capabilities = { ...capabilities, accounts: false, quota: true };
  rerender(panel(1));
  await screen.findByRole("group", { name: "海燕 本机配置额度" });
  fireEvent.click(screen.getByRole("button", { name: "管理海燕" }));
  expect(await screen.findByRole("menuitem", refresh)).toBeVisible();
  fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape" });
  expect(screen.queryByRole("button", add)).toBeNull();

  capabilities = { ...capabilities, accounts: true, quota: false };
  rerender(panel(2));
  expect(await screen.findByRole("button", add)).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "管理海燕" }));
  expect(screen.queryByRole("menuitem", refresh)).toBeNull();
  fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape" });
});
