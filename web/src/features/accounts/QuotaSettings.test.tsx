import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { accountsPath, type ProviderAccount } from "../../api/accounts";
import { type ApiRequest, type RequestOptions } from "../../api/client";
import { quotasPath, type AccountQuota, type QuotaReport } from "../../api/quotas";
import { accountDriver } from "../../test/accountDriver";
import { providerStatus } from "../../test/provider";
import OperationsPanel from "../operations";
import { QuotaMonitor, QuotaShortcut, Quotas } from "./QuotaMonitor";
import { AccountUsage } from "./QuotaSettings";
import { useWrite } from "../operations/shared";

const account: ProviderAccount = {
  id: "work", provider_id: "codex", label: "工作账号", priority: 1, revision: 4, auth_revision: 1,
  paused: false, default: true, login_command: "", auth_present: true,
};
const target = { provider_id: account.provider_id, account_id: account.id };
const driver = accountDriver("codex", "Codex");
const providers = [
  { ...driver, capabilities: { ...driver.capabilities, quota: true } },
  { ...providerStatus, id: "meter", display_name: "额度助手", capabilities: { ...providerStatus.capabilities, quota: true } },
  accountDriver("orbit", "轨道"),
];
const current: AccountQuota = {
  ...target, label: account.label, status: "ok", auth_revision: 1, default: true, paused: false, stale: false,
  plan: "pro", updated_at: "2026-01-01T10:30:00Z",
  windows: [{ key: "five_hour", minutes: 300, used_percent: 85, resets_at: "2026-01-01T11:00:00Z" },
    { key: "seven_day", minutes: 10080, used_percent: 12.5 }],
  balance: { unit: "credits", amount: 0 },
};
const report: QuotaReport = {
  monitoring: true, threshold: 80,
  alerts: [{ ...target, key: "five_hour", id: "first", used_percent: 85, threshold: 80, created_at: "2026-01-01T10:30:00Z" }],
  items: [current, { ...current, account_id: "", label: "", auth_revision: 0, default: false, status: "login", stale: true },
    { ...current, provider_id: "meter", account_id: "", windows: [], balance: undefined, ordinary_usage_allowed: false,
      extra_usage: { limit: 50, used: 22, unit: "USD" } },
    { ...current, provider_id: "orbit", account_id: "", status: "unsupported", windows: [], balance: undefined }],
};

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it("展示默认账号的剩余额度和提醒，过期的本机数据与积分余额分别标明", async () => {
  const open = vi.fn();
  const request = vi.fn(async (path: string, options?: RequestOptions) => {
    if (path === accountsPath) return [account];
    if (path === "/api/v1/providers") return providers;
    if (options?.method !== "GET") return report;
    throw new Error(path);
  });
  const reload = vi.fn();
  render(<Quotas.Provider value={{ data: report, providers, reload }}>
    <QuotaShortcut open={open} />
    <OperationsPanel section="accounts" revision={0} members={[]} request={request as ApiRequest} />
  </Quotas.Provider>);
  const shortcut = screen.getByRole("button", { name: "查看账号与额度，1 条提醒" });
  expect(shortcut).toHaveTextContent("Codex 5h 15% 周 87.5%");
  fireEvent.click(shortcut);
  expect(open).toHaveBeenCalledOnce();
  const named = within(await screen.findByRole("group", { name: "Codex · 工作账号额度" }));
  expect(named.getByRole("meter", { name: "周剩余额度" })).toHaveAttribute("aria-valuenow", "87.5");
  expect(named.getByText(/余额 0 积分/)).toBeVisible();
  expect(screen.getByRole("group", { name: "Codex · 本机配置额度" })).toHaveTextContent("请重新登录 · 上次数据");
  const other = screen.getByRole("group", { name: "额度助手 · 本机配置额度" });
  expect(screen.queryByRole("button", { name: "添加 额度助手 账号" })).toBeNull();
  expect(screen.getByRole("button", { name: "添加 轨道 账号" })).toBeVisible();
  expect(screen.queryByRole("button", { name: "刷新轨道 · 本机配置额度" })).toBeNull();
  expect(other).toHaveTextContent("普通额度不可用");
  expect(other).toHaveTextContent("未提供余额 · 额外消费 22 USD · 消费上限 50 USD");
  expect(screen.getByText(/达到 80% 提醒线/)).toBeVisible();
  async function click(name: string, path: string, method: string, body: unknown) {
    const button = screen.getByRole("button", { name });
    await waitFor(() => expect(button).toBeEnabled());
    const before = reload.mock.calls.length;
    fireEvent.click(button);
    await waitFor(() => expect(reload).toHaveBeenCalledTimes(before + 1));
    expect(request).toHaveBeenCalledWith(path, { method, body });
  }
  await click("刷新Codex · 工作账号额度", quotasPath + "/refresh", "POST", target);
  await click("刷新额度助手 · 本机配置额度", quotasPath + "/refresh", "POST", { provider_id: "meter", account_id: "" });
  await click("关闭Codex · 工作账号 · 5 小时提醒", quotasPath + "/dismiss", "POST", { id: "first" });
  fireEvent.change(screen.getByRole("spinbutton"), { target: { value: "75" } });
  fireEvent.click(screen.getByRole("checkbox", { name: "自动监控额度" }));
  await click("保存设置", quotasPath, "PUT", { monitoring: false, threshold: 75 });
});

it("本地倒计时不会刷新服务商或自动恢复已耗尽额度，重新认证后不复用旧窗口", () => {
  vi.useFakeTimers();
  vi.setSystemTime(new Date("2026-01-01T10:30:00Z"));
  const request = vi.fn();
  const reload = vi.fn();
  function View({ revision }: { revision: number }) {
    const write = useWrite(request, reload);
    return <Quotas.Provider value={{ data: report, reload }}>
      <AccountUsage provider={providers[0]} account={{ ...account, auth_revision: revision }} write={write} />
    </Quotas.Provider>;
  }
  const view = render(<View revision={1} />);
  expect(screen.getByText("30 分钟后重置")).toBeVisible();
  act(() => vi.advanceTimersByTime(30 * 60000));
  expect(screen.getByText("已到重置时间，待确认")).toBeVisible();
  expect(screen.getByText("剩余 15%")).toBeVisible();
  expect(request).not.toHaveBeenCalled();
  expect(reload).not.toHaveBeenCalled();
  view.rerender(<View revision={2} />);
  expect(screen.queryByRole("meter")).toBeNull();
});

it("同一条提醒在事件更新后只显示一次，停用监控后收起提醒与摘要", async () => {
  const fetch = vi.fn(async (path: string) => Response.json(path === "/api/v1/providers" ? providers : report));
  vi.stubGlobal("fetch", fetch);
  const monitor = (revision: number) => <QuotaMonitor revision={revision}><QuotaShortcut open={vi.fn()} /></QuotaMonitor>;
  const view = render(monitor(1));
  expect(await screen.findByText("1")).toBeVisible();
  view.rerender(monitor(2));
  await waitFor(() => expect(fetch.mock.calls.filter(([path]) => path === quotasPath)).toHaveLength(2));
  await waitFor(() => expect(screen.getByRole("button", { name: /查看账号与额度/ })).toHaveTextContent("Codex 5h 15%"));
  expect(screen.getAllByText("1")).toHaveLength(1);
  fetch.mockImplementation(async () => Response.json({ ...report, monitoring: false }));
  view.rerender(monitor(3));
  await waitFor(() => expect(screen.queryByText("1")).toBeNull());
  expect(screen.getByRole("button", { name: "查看账号与额度" })).toHaveTextContent("账号与额度");
});
