import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { accountsPath, type ProviderAccount } from "../../api/accounts";
import { pendingWrites, request as apiRequest, type ApiRequest, type RequestOptions } from "../../api/client";
import { quotasPath, type AccountQuota, type QuotaReport } from "../../api/quotas";
import { accountDriver } from "../../test/accountDriver";
import { providerStatus } from "../../test/provider";
import OperationsPanel from "../operations";
import { QuotaMonitor, QuotaShortcut, Quotas } from "./QuotaMonitor";
import { formatResetCountdown } from "./QuotaPopover";
import { AccountUsage, QuotaSettings } from "./QuotaSettings";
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
  expect(codexSection.getByText("Pro")).toBeVisible();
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

  const named = within(await screen.findByRole("group", { name: "Codex 工作账号额度" }));
  expect(named.getByRole("meter", { name: "周剩余额度" })).toHaveAttribute("aria-valuenow", "87.5");
  expect(named.getByText(/余额 0 积分/)).toBeVisible();
  expect(screen.getByRole("group", { name: "Codex 本机配置额度" })).toHaveTextContent("请重新登录 上次数据");
  const other = screen.getByRole("group", { name: "额度助手 本机配置额度" });
  expect(screen.queryByRole("button", { name: "添加 额度助手 账号" })).toBeNull();
  expect(screen.getByRole("button", { name: "添加 轨道 账号" })).toBeVisible();
  expect(screen.queryByRole("button", { name: "刷新轨道 本机配置额度" })).toBeNull();
  expect(other).toHaveTextContent("普通额度不可用");
  expect(other).toHaveTextContent("未提供余额 额外消费 22 USD 消费上限 50 USD");
  expect(screen.getByText(/达到 80% 提醒线/)).toBeVisible();
  async function click(name: string, path: string, method: string, body: unknown) {
    const button = screen.getByRole("button", { name });
    await waitFor(() => expect(button).toBeEnabled());
    const before = reload.mock.calls.length;
    fireEvent.click(button);
    await waitFor(() => expect(reload).toHaveBeenCalledTimes(before + 1));
    expect(request).toHaveBeenCalledWith(path, { method, body });
  }
  await click("刷新Codex 工作账号额度", quotasPath + "/refresh", "POST", target);
  await click("刷新额度助手 本机配置额度", quotasPath + "/refresh", "POST", { provider_id: "meter", account_id: "" });
  await click("关闭Codex 工作账号 5 小时提醒", quotasPath + "/dismiss", "POST", { id: "first" });
  fireEvent.change(screen.getByRole("spinbutton"), { target: { value: "75" } });
  fireEvent.click(screen.getByRole("switch", { name: "自动监控额度" }));
  await click("保存设置", quotasPath, "PUT", { monitoring: false, threshold: 75 });
});

it("额度加载、读取失败与空结果分开显示，重试后焦点留在使用量浮层", () => {
  const reload = vi.fn();
  const view = (data?: QuotaReport, error?: string) =>
    <Quotas.Provider value={{ data, error, reload, providers }}><QuotaShortcut /></Quotas.Provider>;
  const { rerender } = render(view());
  const trigger = screen.getByRole("button", { name: "查看账号与额度" });
  fireEvent.click(trigger);
  const dialog = screen.getByRole("dialog", { name: "使用量" });
  const popover = within(dialog);
  expect(popover.getByRole("status")).toHaveTextContent("正在读取额度…");
  rerender(view(undefined, "服务暂不可用"));
  expect(popover.getByRole("alert")).toHaveTextContent("无法读取额度信息：服务暂不可用");
  expect(popover.queryByText("暂无支持额度查询的服务商。")).toBeNull();
  const retry = popover.getByRole("button", { name: "重试" });
  retry.focus();
  fireEvent.click(retry);
  expect(reload).toHaveBeenCalledOnce();
  rerender(view({ ...report, alerts: [], items: [] }));
  expect(dialog).toHaveFocus();
  const empty = popover.getByText("暂无支持额度查询的服务商。");
  expect(empty.closest('[role="status"], [role="alert"]')).toBeNull();
  expect(popover.queryByRole("button", { name: "重试" })).toBeNull();
  fireEvent.keyDown(dialog, { key: "Escape" });
  expect(trigger).toHaveFocus();
});

it("重新读取额度失败时保留上次结果，重试只读取报告", () => {
  const reload = vi.fn();
  const fetch = vi.fn();
  vi.stubGlobal("fetch", fetch);
  render(<Quotas.Provider value={{ data: report, providers, error: "连接中断", reload }}><QuotaShortcut /></Quotas.Provider>);
  fireEvent.click(screen.getByRole("button", { name: /查看账号与额度/ }));
  const popover = within(screen.getByRole("dialog", { name: "使用量" }));
  expect(popover.getByRole("alert")).toHaveTextContent("显示上次结果：连接中断");
  expect(popover.getByRole("progressbar", { name: "Codex 5h 额度" })).toHaveAttribute("aria-valuenow", "15");
  fireEvent.click(popover.getByRole("button", { name: "重试" }));
  expect(reload).toHaveBeenCalledOnce();
  expect(fetch).not.toHaveBeenCalled();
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

  expect(popover).toHaveFocus();
  fireEvent.keyDown(popover, { key: "Escape", isComposing: true });
  expect(popover).toHaveFocus();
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
  expect(fiveHourBar).not.toHaveAttribute("aria-valuenow");
  expect(fiveHourBar).not.toHaveAttribute("aria-valuetext");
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

it("侧栏托盘优先显示周额度剩余，缺少周额度时优先长周期并回退最紧窗口，周额度耗尽才标红", () => {
  const priorityReport: QuotaReport = {
    monitoring: true,
    threshold: 80,
    alerts: [],
    items: [
      {
        ...current,
        windows: [
          { key: "five_hour", minutes: 300, used_percent: 100 },
          { key: "seven_day", minutes: 10080, used_percent: 28 },
        ],
      },
      {
        ...current,
        provider_id: "meter",
        account_id: "",
        label: "",
        windows: [
          { key: "five_hour", minutes: 300, used_percent: 92 },
          { key: "primary", minutes: 1440, used_percent: 35 },
        ],
      },
    ],
  };

  const view = render(
    <Quotas.Provider value={{ data: priorityReport, providers, reload: vi.fn() }}>
      <QuotaShortcut onNavigate={vi.fn()} />
    </Quotas.Provider>,
  );

  const shortcut = screen.getByRole("button", { name: "查看账号与额度" });
  expect(shortcut).toHaveTextContent("72%");
  expect(shortcut).toHaveTextContent("65%");
  expect(shortcut).not.toHaveTextContent("0%");
  expect(shortcut).not.toHaveTextContent("8%");
  expect(shortcut).not.toHaveAttribute("data-warning");
  expect(shortcut).not.toHaveAttribute("data-danger");

  fireEvent.click(shortcut);
  const popover = screen.getByRole("dialog", { name: "使用量" });
  const codexRegion = within(within(popover).getByRole("region", { name: "Codex额度" }));
  expect(codexRegion.getByText("5h 剩余")).toBeVisible();
  expect(codexRegion.getByText("周剩余")).toBeVisible();

  const shortOnlyReport: QuotaReport = {
    monitoring: true,
    threshold: 80,
    alerts: [],
    items: [{ ...current, windows: [{ key: "five_hour", minutes: 300, used_percent: 40 }] }],
  };
  view.rerender(
    <Quotas.Provider value={{ data: shortOnlyReport, providers, reload: vi.fn() }}>
      <QuotaShortcut onNavigate={vi.fn()} />
    </Quotas.Provider>,
  );
  expect(shortcut).toHaveTextContent("60%");
  expect(shortcut).not.toHaveAttribute("data-danger");

  const weeklyExhaustedReport: QuotaReport = {
    monitoring: true,
    threshold: 80,
    alerts: [],
    items: [{
      ...current,
      windows: [
        { key: "five_hour", minutes: 300, used_percent: 10 },
        { key: "seven_day", minutes: 10080, used_percent: 100 },
      ],
    }],
  };
  view.rerender(
    <Quotas.Provider value={{ data: weeklyExhaustedReport, providers, reload: vi.fn() }}>
      <QuotaShortcut onNavigate={vi.fn()} />
    </Quotas.Provider>,
  );
  expect(shortcut).toHaveTextContent("0%");
  expect(shortcut).not.toHaveTextContent("90%");
  expect(shortcut).toHaveAttribute("data-danger", "true");
});

it("关闭自动监控后托盘、弹窗与设置页均隐藏提醒，仍保留可读额度展示与手动刷新入口", () => {
  const pausedReport: QuotaReport = {
    monitoring: false,
    threshold: 80,
    alerts: [{ ...target, key: "five_hour", id: "suppressed", used_percent: 90, threshold: 80, created_at: "2026-01-01T10:30:00Z" }],
    items: [current],
  };

  function View() {
    const write = useWrite(vi.fn() as ApiRequest, vi.fn());
    return (
      <Quotas.Provider value={{ data: pausedReport, providers, reload: vi.fn() }}>
        <QuotaShortcut onNavigate={vi.fn()} />
        <QuotaSettings providers={providers} write={write} />
        <AccountUsage provider={providers[0]} account={account} write={write} />
      </Quotas.Provider>
    );
  }

  render(<View />);

  const shortcut = screen.getByRole("button", { name: "查看账号与额度" });
  expect(shortcut).toHaveTextContent("剩余87.5%");
  expect(shortcut).not.toHaveAttribute("data-warning");
  expect(screen.queryByLabelText(/条额度提醒/)).toBeNull();
  expect(screen.getByRole("button", { name: "刷新额度" })).toBeEnabled();

  expect(screen.getByText("监控已关闭，暂停自动刷新和提醒，仍可手动刷新。")).toBeVisible();
  expect(screen.queryByText(/达到 80% 提醒线/)).toBeNull();
  expect(screen.queryByRole("button", { name: /关闭.*提醒/ })).toBeNull();
  expect(screen.getByRole("meter", { name: "周剩余额度" })).toHaveAttribute("aria-valuenow", "87.5");
  expect(screen.getByRole("button", { name: "刷新Codex 工作账号额度" })).toBeEnabled();

  fireEvent.click(shortcut);
  const popover = screen.getByRole("dialog", { name: "使用量" });
  expect(within(popover).getByText("监控已暂停")).toBeVisible();
  expect(within(popover).getByRole("progressbar", { name: "Codex 5h 额度" })).toBeVisible();
  expect(within(popover).getByRole("progressbar", { name: "Codex 周额度" })).toBeVisible();
});

it("单个刷新与全部刷新在断网或服务错误失败时均不向 pendingWrites 写入任何记录", async () => {
  const twoProviderReport: QuotaReport = {
    monitoring: true,
    threshold: 80,
    alerts: [],
    items: [
      current,
      {
        ...current,
        provider_id: "meter",
        account_id: "",
        label: "",
        windows: [{ key: "seven_day", minutes: 10080, used_percent: 25 }],
      },
    ],
  };

  const fetchMock = vi.fn()
    .mockRejectedValueOnce(new TypeError("offline"))
    .mockResolvedValueOnce(new Response(JSON.stringify({ error: { code: "unavailable", message: "服务暂不可用" } }), { status: 503 }))
    .mockRejectedValueOnce(new TypeError("offline"))
    .mockRejectedValueOnce(new TypeError("offline"))
    .mockResolvedValueOnce(Response.json(twoProviderReport))
    .mockRejectedValueOnce(new TypeError("offline"));
  vi.stubGlobal("fetch", fetchMock);

  const reload = vi.fn();
  function View() {
    const write = useWrite(apiRequest, reload);
    return (
      <Quotas.Provider value={{ data: twoProviderReport, providers, reload }}>
        <QuotaShortcut onNavigate={vi.fn()} />
        <AccountUsage provider={providers[0]} account={account} write={write} />
      </Quotas.Provider>
    );
  }

  render(<View />);
  expect(pendingWrites()).toEqual([]);
  expect(localStorage.getItem("aw:v1:writes")).toBeNull();

  fireEvent.click(screen.getByRole("button", { name: "查看账号与额度" }));
  const popover = screen.getByRole("dialog", { name: "使用量" });

  fireEvent.click(within(popover).getByRole("button", { name: "刷新 Codex 额度" }));
  expect(await within(popover).findByRole("alert")).toHaveTextContent("无法连接服务。");
  expect(reload).not.toHaveBeenCalled();
  expect(pendingWrites()).toEqual([]);
  expect(localStorage.getItem("aw:v1:writes")).toBeNull();

  const dismiss = within(popover).getByRole("button", { name: "关闭刷新错误" });
  dismiss.focus();
  fireEvent.click(dismiss);
  expect(within(popover).queryByRole("alert")).toBeNull();
  expect(popover).toHaveFocus();
  expect(within(popover).getByRole("progressbar", { name: "Codex 5h 额度" })).toHaveAttribute("aria-valuenow", "15");

  fireEvent.click(within(popover).getByRole("button", { name: "刷新全部额度" }));
  expect(await within(popover).findByRole("alert")).toHaveTextContent("服务暂不可用");
  expect(reload).not.toHaveBeenCalled();
  expect(pendingWrites()).toEqual([]);
  expect(localStorage.getItem("aw:v1:writes")).toBeNull();

  const accountRefresh = screen.getByRole("button", { name: "刷新Codex 工作账号额度" });
  fireEvent.click(accountRefresh);
  await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(4));
  await waitFor(() => expect(accountRefresh).toBeEnabled());
  expect(reload).not.toHaveBeenCalled();
  expect(pendingWrites()).toEqual([]);
  expect(localStorage.getItem("aw:v1:writes")).toBeNull();

  fireEvent.click(within(popover).getByRole("button", { name: "刷新全部额度" }));
  await waitFor(() => expect(reload).toHaveBeenCalledTimes(1));
  expect(await within(popover).findByRole("alert")).toHaveTextContent("无法连接服务。");
  expect(pendingWrites()).toEqual([]);
  expect(localStorage.getItem("aw:v1:writes")).toBeNull();
});

it("关闭监控后 QuotaMonitor 停止 30 秒自动轮询", async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  const pausedReport: QuotaReport = { ...report, monitoring: false, alerts: [] };
  const fetchMock = vi.fn(async (url: string) => {
    if (url === quotasPath) return Response.json(pausedReport);
    if (url === "/api/v1/providers") return Response.json(providers);
    throw new Error(url);
  });
  vi.stubGlobal("fetch", fetchMock);
  render(<QuotaMonitor revision={0}><QuotaShortcut onNavigate={vi.fn()} /></QuotaMonitor>);
  await waitFor(() => expect(fetchMock).toHaveBeenCalledWith(quotasPath, expect.anything()));
  expect(await screen.findByRole("button", { name: "刷新额度" })).toBeEnabled();
  const initialQuotaReads = fetchMock.mock.calls.filter(([url]) => url === quotasPath).length;
  expect(initialQuotaReads).toBe(1);
  await act(async () => { vi.advanceTimersByTime(65000); });
  expect(fetchMock.mock.calls.filter(([url]) => url === quotasPath).length).toBe(initialQuotaReads);
});

it("左下角模型余额入口居中留白、比例与设置刷新图标统一，且悬停和展开不显示大范围背景高亮", () => {
  const css = readFileSync(resolve(import.meta.dirname, "quota.css"), "utf8");
  const shellCss = readFileSync(resolve(import.meta.dirname, "../../shell/shell.css"), "utf8");
  const shellTsx = readFileSync(resolve(import.meta.dirname, "../../shell/AppShell.tsx"), "utf8");
  const monitorTsx = readFileSync(resolve(import.meta.dirname, "QuotaMonitor.tsx"), "utf8");
  const utility = shellCss.match(/\.ws-utility\s*\{([^}]*)\}/)?.[1] ?? "";
  const shortcut = css.match(/\.ws-utility\s+\.quota-shortcut\s*\{([^}]*)\}/)?.[1] ?? "";
  const chips = css.match(/\.quota-tray-chips\s*\{([^}]*)\}/)?.[1] ?? "";
  const chip = css.match(/\.quota-chip\s*\{([^}]*)\}/)?.[1] ?? "";
  const providerIcon = css.match(/\.quota-chip\s+\.ops-provider-icon\s*\{([^}]*)\}/)?.[1] ?? "";
  const chipValue = css.match(/\.quota-chip-value\s*\{([^}]*)\}/)?.[1] ?? "";
  const refresh = css.match(/\.ws-utility\s+\.quota-bar-refresh\s*\{([^}]*)\}/)?.[1] ?? "";

  expect(utility).toMatch(/min-height:\s*44px/);
  expect(utility).toMatch(/gap:\s*8px/);
  expect(shortcut).toMatch(/flex:\s*0\s+1\s+auto/);
  expect(shortcut).toMatch(/margin-inline-start:\s*auto/);
  expect(shortcut).toMatch(/gap:\s*8px/);
  expect(shortcut).toMatch(/background:\s*transparent/);
  expect(chips).toMatch(/gap:\s*10px/);
  expect(chip).toMatch(/gap:\s*5px/);
  expect(providerIcon).toMatch(/width:\s*15px/);
  expect(providerIcon).toMatch(/height:\s*15px/);
  expect(chipValue).toMatch(/font-size:\s*var\(--text-compact\)/);
  expect(refresh).toMatch(/margin-inline-start:\s*auto/);
  expect(refresh).toMatch(/width:\s*28px/);
  expect(refresh).toMatch(/height:\s*28px/);
  expect(shellTsx).toMatch(/<Icon\s+name="settings"\s+size=\{15\}\s*\/>/);
  expect(monitorTsx).toMatch(/<Icon\s+name="refresh"\s+size=\{15\}\s*\/>/);
  expect(monitorTsx).toMatch(/<Icon\s+name="alertTriangle"\s+size=\{14\}\s+className="quota-chip-alert"\s*\/>/);
  expect(css).toMatch(/\.ws-utility\s+\.quota-shortcut:hover:not\(:disabled\),\s*\.ws-utility\s+\.quota-shortcut:enabled:active,\s*\.ws-utility\s+\.quota-shortcut\[aria-expanded="true"\]\s*\{[^}]*background:\s*transparent/);
  expect(css).toMatch(/\.ws-utility\s+\.quota-shortcut:focus-visible\s*\{[^}]*background:\s*var\(--color-selected-strong\)/);
});

it("已用提醒线只提交 1 至 94 的整数，无效草稿失焦和回车后不会退回已保存的值", async () => {
  const request = vi.fn().mockResolvedValue(report);
  const reload = vi.fn();
  function View() {
    const write = useWrite(request, vi.fn());
    return <Quotas.Provider value={{ data: report, providers, reload }}>
      <QuotaSettings providers={providers} write={write} />
    </Quotas.Provider>;
  }
  render(<View />);
  const field = screen.getByRole<HTMLInputElement>("spinbutton", { name: /已用达到/ });
  const save = screen.getByRole("button", { name: "保存设置" });
  for (const value of ["", "0", "94.5", "50.5", "95"]) {
    fireEvent.change(field, { target: { value } });
    fireEvent.keyDown(field, { key: "Enter" });
    fireEvent.blur(field);
    fireEvent.click(save);
    expect(field).toBeInvalid();
    expect(field.value).toBe(value);
    expect(request).not.toHaveBeenCalled();
  }
  for (const threshold of [1, 94]) {
    fireEvent.change(field, { target: { value: String(threshold) } });
    fireEvent.click(save);
    await waitFor(() => expect(save).toBeEnabled());
    expect(request).toHaveBeenLastCalledWith(quotasPath, { method: "PUT", body: { monitoring: true, threshold } });
  }
});

it("没有可读百分比时不显示额度，过期快照增加时不宣告恢复", () => {
  const request = vi.fn();
  function View({ item }: { item: AccountQuota }) {
    const write = useWrite(request, vi.fn());
    const data = { ...report, items: [item], alerts: [] };
    return <Quotas.Provider value={{ data, providers, reload: vi.fn() }}>
      <QuotaShortcut />
      <AccountUsage provider={providers[0]} account={account} write={write} />
    </Quotas.Provider>;
  }
  const windows = [{ key: "five_hour", minutes: 300, used_percent: NaN }];
  const { rerender } = render(<View item={{ ...current, status: "unknown", windows }} />);
  const shortcut = screen.getByRole("button", { name: "查看账号与额度" });
  expect(shortcut).not.toHaveTextContent("%");
  fireEvent.click(shortcut);
  expect(screen.queryByRole("progressbar")).toBeNull();
  expect(screen.queryByRole("meter")).toBeNull();
  rerender(<View item={current} />);
  expect(screen.getByRole("progressbar", { name: "Codex 5h 额度" })).toHaveAttribute("aria-valuenow", "15");
  const refreshed = { ...current, windows: [{ ...windows[0], used_percent: 0 }] };
  rerender(<View item={{ ...refreshed, stale: true }} />);
  expect(within(screen.getByRole("dialog", { name: "使用量" })).getByText("上次数据")).toBeVisible();
  expect(screen.queryByText(/已恢复/)).toBeNull();
  rerender(<View item={refreshed} />);
  expect(screen.getByText("+85% 已恢复")).toBeVisible();
  expect(request).not.toHaveBeenCalled();
});
