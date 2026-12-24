import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { accountsPath, type ProviderAccount } from "../../api/accounts";
import { pendingWrites, type ApiRequest, type RequestOptions } from "../../api/client";
import { quotasPath, type AccountQuota, type QuotaReport } from "../../api/quotas";
import { accountDriver } from "../../test/accountDriver";
import { providerStatus } from "../../test/provider";
import OperationsPanel from "../operations";
import { QuotaMonitor, QuotaShortcut, Quotas } from "./QuotaMonitor";
import { formatResetCountdown } from "./QuotaPopover";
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
    { key: "seven_day", minutes: 10080, used_percent: 12.5, resets_at: "2026-01-05T03:30:00Z" }],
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
  localStorage.clear();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it("格式化倒计时为紧凑的 d / h / m，并在到期时标为待确认恢复", () => {
  const now = Date.parse("2026-01-01T10:30:00Z");
  expect(formatResetCountdown("2026-01-05T03:30:00Z", now)).toEqual({ text: "3d 17h", expired: false });
  expect(formatResetCountdown("2026-01-01T15:19:00Z", now)).toEqual({ text: "4h 49m", expired: false });
  expect(formatResetCountdown("2026-01-01T11:00:00Z", now)).toEqual({ text: "30m", expired: false });
  expect(formatResetCountdown("2026-01-01T10:30:00Z", now)).toEqual({ text: "待确认恢复", expired: true });
});

it("展示默认账号的剩余额度和提醒，过期的本机数据与积分余额分别标明", async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  vi.setSystemTime(new Date("2026-01-01T10:30:00Z"));
  const onNavigate = vi.fn();
  const request = vi.fn(async (path: string, options?: RequestOptions) => {
    if (path === accountsPath) return [account];
    if (path === "/api/v1/providers") return providers;
    if (options?.method !== "GET") return report;
    throw new Error(path);
  });
  const reload = vi.fn();
  render(<Quotas.Provider value={{ data: report, providers, reload }}>
    <QuotaShortcut onNavigate={onNavigate} />
    <OperationsPanel section="accounts" revision={0} members={[]} request={request as ApiRequest} />
  </Quotas.Provider>);

  const shortcut = screen.getByRole("button", { name: "查看账号与额度，1 条提醒" });
  expect(shortcut).toHaveTextContent("剩余");
  expect(shortcut).toHaveTextContent("87.5%");
  expect(shortcut).not.toHaveTextContent("账号与额度");
  expect(shortcut).toHaveAttribute("aria-expanded", "false");

  fireEvent.click(shortcut);
  const popover = screen.getByRole("dialog", { name: "使用量" });
  expect(popover).toBeVisible();
  const codexSection = within(within(popover).getByRole("region", { name: "Codex额度" }));
  expect(codexSection.getByText("Codex")).toBeVisible();
  expect(codexSection.getByText("· Pro")).toBeVisible();
  expect(codexSection.getByText("5h 剩余")).toBeVisible();
  expect(codexSection.getByText("周剩余")).toBeVisible();
  expect(codexSection.getByText("距重置 30m")).toBeVisible();
  expect(codexSection.getByText("距重置 3d 17h")).toBeVisible();
  expect(codexSection.getByRole("progressbar", { name: "Codex 5h 额度" })).toHaveAttribute("data-type", "segments");
  expect(codexSection.getByRole("progressbar", { name: "Codex 周额度" })).toHaveAttribute("data-type", "bar");
  expect(within(popover).getByText("额度助手")).toBeVisible();
  expect(within(popover).queryByText("轨道")).toBeNull();

  fireEvent.click(within(popover).getByRole("button", { name: "使用详情" }));
  expect(onNavigate).toHaveBeenLastCalledWith("usage");
  expect(screen.queryByRole("dialog", { name: "使用量" })).toBeNull();

  fireEvent.click(shortcut);
  const reopened = screen.getByRole("dialog", { name: "使用量" });
  fireEvent.click(within(reopened).getByRole("button", { name: "管理账户" }));
  expect(onNavigate).toHaveBeenLastCalledWith("providers");

  fireEvent.click(shortcut);
  const third = screen.getByRole("dialog", { name: "使用量" });
  fireEvent.click(within(third).getByRole("button", { name: "账号与额度设置" }));
  expect(onNavigate).toHaveBeenLastCalledWith("accounts");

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

it("三个及以上服务商自动折叠多余项以保持紧凑，支持展开与按 Esc 归还焦点", () => {
  const threeProviders = [
    ...providers.slice(0, 2),
    { ...providerStatus, id: "claude", display_name: "Claude", capabilities: { ...providerStatus.capabilities, quota: true } },
    { ...providerStatus, id: "gemini", display_name: "Gemini", capabilities: { ...providerStatus.capabilities, quota: true } },
  ];
  const threeReport: QuotaReport = {
    monitoring: true,
    threshold: 80,
    alerts: [],
    items: [
      { ...current, windows: [{ key: "five_hour", minutes: 300, used_percent: 4 }, { key: "seven_day", minutes: 10080, used_percent: 51 }] },
      { ...current, provider_id: "claude", account_id: "", label: "", plan: "max", windows: [{ key: "five_hour", minutes: 300, used_percent: 30 }, { key: "seven_day", minutes: 10080, used_percent: 40 }] },
      { ...current, provider_id: "gemini", account_id: "", label: "", plan: "pro", windows: [{ key: "five_hour", minutes: 300, used_percent: 10 }, { key: "seven_day", minutes: 10080, used_percent: 20 }] },
    ],
  };

  render(
    <Quotas.Provider value={{ data: threeReport, providers: threeProviders, reload: vi.fn() }}>
      <QuotaShortcut onNavigate={vi.fn()} />
    </Quotas.Provider>,
  );

  const shortcut = screen.getByRole("button", { name: "查看账号与额度" });
  expect(shortcut).toHaveTextContent("+1");

  fireEvent.click(shortcut);
  const popover = screen.getByRole("dialog", { name: "使用量" });
  expect(within(popover).getByRole("progressbar", { name: "Codex 5h 额度" })).toBeVisible();
  expect(within(popover).getByRole("progressbar", { name: "Claude 5h 额度" })).toBeVisible();
  expect(within(popover).queryByRole("progressbar", { name: "Gemini 5h 额度" })).toBeNull();

  const geminiSection = within(within(popover).getByRole("region", { name: "Gemini额度" }));
  const geminiToggle = geminiSection.getByRole("button", { expanded: false });
  expect(geminiToggle).toHaveTextContent("80%");
  fireEvent.click(geminiToggle);
  expect(geminiToggle).toHaveAttribute("aria-expanded", "true");
  expect(geminiSection.getByRole("progressbar", { name: "Gemini 5h 额度" })).toBeVisible();

  fireEvent.keyDown(window, { key: "Escape" });
  expect(screen.queryByRole("dialog", { name: "使用量" })).toBeNull();
  expect(shortcut).toHaveFocus();
});

it("到达重置时间时显示待确认恢复动画，刷新确认额度回升后触发恢复动画并按 auth_revision 隔离", async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  vi.setSystemTime(new Date("2026-01-01T11:05:00Z"));

  let resolveRefresh: ((value: Response) => void) | undefined;
  const fetch = vi.fn((path: string, init?: RequestInit) => {
    if (path === `${quotasPath}/refresh` && init?.method === "POST") {
      return new Promise<Response>(resolve => { resolveRefresh = resolve; });
    }
    return Promise.resolve(Response.json(report));
  });
  vi.stubGlobal("fetch", fetch);

  const reload = vi.fn();
  const initialReport: QuotaReport = {
    monitoring: true,
    threshold: 80,
    alerts: [],
    items: [current],
  };

  const view = render(
    <Quotas.Provider value={{ data: initialReport, providers, reload }}>
      <QuotaShortcut onNavigate={vi.fn()} />
    </Quotas.Provider>,
  );

  fireEvent.click(screen.getByRole("button", { name: "查看账号与额度" }));
  const popover = screen.getByRole("dialog", { name: "使用量" });
  const fiveHourBar = within(popover).getByRole("progressbar", { name: "Codex 5h 额度" });
  expect(fiveHourBar).toHaveAttribute("data-recovery", "pending");
  expect(within(popover).getByText("待确认恢复")).toBeVisible();

  fireEvent.click(within(popover).getByRole("button", { name: "刷新 Codex 额度" }));
  await waitFor(() => expect(fiveHourBar).toHaveAttribute("aria-busy", "true"));
  expect(pendingWrites()).toEqual([]);
  expect(within(popover).getByText("正在确认恢复…")).toBeVisible();

  const restoredReport: QuotaReport = {
    ...initialReport,
    items: [{
      ...current,
      windows: [
        { key: "five_hour", minutes: 300, used_percent: 0, resets_at: "2026-01-01T16:05:00Z" },
        current.windows![1],
      ],
    }],
  };

  await act(async () => {
    resolveRefresh?.(Response.json(restoredReport));
    await Promise.resolve();
  });
  expect(reload).toHaveBeenCalledTimes(1);

  view.rerender(
    <Quotas.Provider value={{ data: restoredReport, providers, reload }}>
      <QuotaShortcut onNavigate={vi.fn()} />
    </Quotas.Provider>,
  );

  expect(within(popover).getByRole("progressbar", { name: "Codex 5h 额度" })).toHaveAttribute("data-recovery", "restored");
  expect(within(popover).getByText("+85% 已恢复")).toBeVisible();

  act(() => vi.advanceTimersByTime(2300));
  expect(within(popover).queryByText("+85% 已恢复")).toBeNull();
  expect(within(popover).getByRole("progressbar", { name: "Codex 5h 额度" })).not.toHaveAttribute("data-recovery");

  const reauthReport: QuotaReport = {
    ...initialReport,
    items: [{
      ...current,
      auth_revision: 2,
      windows: [
        { key: "five_hour", minutes: 300, used_percent: 0, resets_at: "2026-01-01T16:05:00Z" },
      ],
    }],
  };
  view.rerender(
    <Quotas.Provider value={{ data: reauthReport, providers, reload }}>
      <QuotaShortcut onNavigate={vi.fn()} />
    </Quotas.Provider>,
  );
  expect(within(popover).queryByText(/已恢复/)).toBeNull();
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

it("点击底栏刷新额度不会写入待确认队列，即使失败或已有旧记录也不会显示写入待确认", async () => {
  localStorage.setItem("aw:v1:writes", JSON.stringify([
    { path: `${quotasPath}/refresh`, method: "POST", key: "stale-refresh", body: target },
  ]));
  expect(pendingWrites()).toEqual([]);

  const fetch = vi.fn(async () => new Response(JSON.stringify({ error: { code: "unavailable", message: "刷新失败" } }), { status: 503 }));
  vi.stubGlobal("fetch", fetch);

  render(
    <Quotas.Provider value={{ data: report, providers, reload: vi.fn() }}>
      <QuotaShortcut onNavigate={vi.fn()} />
    </Quotas.Provider>,
  );

  fireEvent.click(screen.getByRole("button", { name: "刷新额度" }));
  await waitFor(() => expect(fetch).toHaveBeenCalled());
  expect(pendingWrites()).toEqual([]);
});

it("同一条提醒在事件更新后只显示一次，停用监控后收起提醒但外部仍直接显示周额度剩余", async () => {
  const fetch = vi.fn(async (path: string) => Response.json(path === "/api/v1/providers" ? providers : report));
  vi.stubGlobal("fetch", fetch);
  const monitor = (revision: number) => <QuotaMonitor revision={revision}><QuotaShortcut onNavigate={vi.fn()} /></QuotaMonitor>;
  const view = render(monitor(1));
  expect(await screen.findByText("1")).toBeVisible();
  view.rerender(monitor(2));
  await waitFor(() => expect(fetch.mock.calls.filter(([path]) => path === quotasPath)).toHaveLength(2));
  await waitFor(() => expect(screen.getByRole("button", { name: /查看账号与额度/ })).toHaveTextContent("剩余87.5%"));
  expect(screen.getAllByText("1")).toHaveLength(1);
  fetch.mockImplementation(async (path: string) => Response.json(path === "/api/v1/providers" ? providers : {
    ...report,
    monitoring: false,
    items: report.items.map(item => item.provider_id === "codex" && item.default ? { ...item, stale: true } : item),
  }));
  view.rerender(monitor(3));
  await waitFor(() => expect(screen.queryByText("1")).toBeNull());
  const shortcut = screen.getByRole("button", { name: "查看账号与额度" });
  expect(shortcut).toHaveTextContent("剩余87.5%");
  expect(shortcut).not.toHaveTextContent("账号与额度");
});
