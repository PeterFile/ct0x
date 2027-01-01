import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import OperationsPanel from ".";
import type { ApiRequest } from "./shared";
import type { UsageReport, UsageRow } from "../../api/usage";

const scope = { project_id: "p", channel_id: "c" };
const path = "/api/v1/projects/p/channels/c/sessions";
const at = "2026-11-18T04:12:15Z";
const base = { id: "first", member_id: "worker", provider_id: "测试运行器", compaction_state: "idle", updated_at: at, generation: 1 };
const sample = { model: "测试模型", basis: "sampled", window_tokens: 100000, latest_tokens: 42000, peak_tokens: 51000, observed_at: at };

const usage = "/api/v1/me/usage?project_id=p&channel_id=c&session_id=";
const firstUsage = usage + "first&limit=1";
const row: UsageRow = {
  ...scope, id: "receipt", kind: "call", member_id: base.member_id, member_name: "小雨", project_name: "工作", channel_name: "聊天",
  session_id: base.id, provider_id: base.provider_id, time: at, model: "A", message_id: "request", reply_message_id: "reply", run_id: "run",
  input: 24, output: 8, cache_read: 5, cache_write: 2, cost_basis: "actual", cost_usd: 0,
};
const report: UsageReport = {
  totals: { input: 50, output: 10, cache_read: 8, cache_write: 2, unknown_cache_writes: 1, calls: 1, aggregates: 1,
    actual_usd: 0, actual_costs: 1, estimated_usd: 0, estimated_costs: 0, subscription_usd: 0, subscription_costs: 0, unknown_costs: 1 },
  items: [row], days: [], rankings: {}, next_cursor: "page+2?",
};

const logs = "/api/v1/me/session-logs?project_id=p&channel_id=c&session_id=";
const firstLogs = logs + "first&limit=5";

it("压缩回执明确标记发起代次，切换会话时不提前报告完成或修改新会话", async () => {
  let finish!: () => void;
  const api = vi.fn(async (url: string, init?: Parameters<ApiRequest>[1]) => {
    if (url === path) return { items: [base, { ...base, id: "next", generation: 2 }] };
    if (init?.method === "POST") {
      await new Promise<void>(resolve => { finish = resolve; });
      return { ...scope, ...base, compaction_state: "requested" };
    }
    if (url.includes("/usage")) return report;
    return { items: [], session_id: url.includes("/next/") ? "next" : "first" };
  });
  render(<OperationsPanel section="sessions" scope={scope} members={[]} request={api as ApiRequest} revision={0} />);
  const compact = () => screen.getByRole("button", { name: "请求压缩会话" });
  await screen.findByText("第 1 代");
  fireEvent.click(compact());
  fireEvent.click(compact());
  const pending = screen.getByText("请求压缩会话，等待回执…");
  expect(pending).toHaveTextContent(/第 1 代/);
  expect(pending).not.toHaveAttribute("data-tone", "success");
  fireEvent.click(screen.getByRole("button", { name: /切换会话/ }));
  fireEvent.click(screen.getByRole("button", { name: /第 2 代/ }));
  expect(compact()).toBeDisabled();
  expect(pending).not.toHaveTextContent("第 2 代");
  await act(async () => finish());
  const receipt = await screen.findByText("压缩请求已送达。");
  expect(receipt).toHaveTextContent(/第 1 代/);
  expect(receipt).not.toHaveTextContent(/第 2 代|已完成/);
  expect(screen.getByRole("button", { name: /切换会话/ })).toHaveTextContent("第 2 代");
  await waitFor(() => expect(compact()).toBeEnabled());
  expect(api.mock.calls.filter(([, init]) => init?.method === "POST")).toEqual([[path + "/first/compact", { method: "POST", body: null }]]);
});

it.each([
  ["failed", "原执行节点不可用", "压缩未启动 原执行节点不可用"],
  ["failed", "模型摘要未通过来源和结构核验", "结构化摘要失败 模型摘要未通过来源和结构核验"],
  ["requested", "原生压缩进程退出未获证实，需对账", "原生压缩待核对 原生压缩进程退出未获证实，需对账"],
  ["requested", "结构化摘要进程退出未获证实，需对账", "结构化摘要待核对 结构化摘要进程退出未获证实，需对账"],
  ["replaced", "压缩终态未知，已建立独立会话并保留原记录", "原压缩结果未知。已建立独立会话，保留原记录。"],
  ["replaced", "已建立含可回查摘要的独立会话", "已建立独立会话，含可回查摘要。"],
])("按当前会话状态显示 %s 的实际原因 %s", async (state, reason, expected) => {
  const api = async (url: string) => url === path ? { items: [{ ...base, compaction_state: state, compaction_error: reason }] } :
    url === firstUsage ? report : { items: [], session_id: base.id };
  render(<OperationsPanel section="sessions" scope={scope} members={[]} request={api as ApiRequest} revision={0} />);
  expect(await screen.findByText(expected)).toBeVisible();
  expect(!!screen.queryByRole("button", { name: "请求压缩会话" })).toBe(state === "failed");
  expect(!!screen.queryByRole("button", { name: "建立替代会话并继续" })).toBe(state === "requested");
  expect(!!screen.queryByText(/须先核实原进程已退出/)).toBe(state === "requested");
});

it("会话不符时隔离占用、采样、历史和用量，重读只请求本轮", async () => {
  let attempt = 0;
  const request = vi.fn(async (url: string) => {
    if (url === path) return { items: [{ ...base, compaction_state: "failed", compaction_error: "上次压缩未成功" }] };
    if (url === firstUsage) return report;
    if (url === firstLogs) return { items: [] };
    if (++attempt === 1) return { session_id: "unrelated", window: sample, items: [
      { request_id: "other", state: "failed", trigger: "automatic", requested_at: at },
    ] };
    return { session_id: "first", window: { ...sample, latest_tokens: 0, peak_tokens: 0 }, items: [] };
  });
  render(<OperationsPanel section="sessions" scope={scope} members={[]} request={request as ApiRequest} revision={0} />);
  const meter = await screen.findByRole("region", { name: "上下文占用" });
  expect(await within(meter).findByRole("alert")).toHaveTextContent("上下文回执与当前会话不符");
  expect(screen.queryByRole("meter")).toBeNull();
  expect(screen.queryByText(sample.model)).toBeNull();
  expect(screen.queryByText("采样时间")).toBeNull();
  expect(screen.queryByText("自动压缩")).toBeNull();
  expect(screen.getByText("上次压缩未成功")).toBeVisible();
  expect(request.mock.calls.map(([url]) => url)).toEqual([path, path + "/first/context?limit=10"]);
  fireEvent.click(within(meter).getByRole("button", { name: "重新读取会话上下文" }));
  expect(await within(meter).findByText("0%")).toBeVisible();
  const empty = within(meter).getByRole("meter", { name: "上下文占用" });
  expect(empty).toHaveAttribute("aria-valuenow", "0");
  expect(empty).toHaveAttribute("aria-valuemax", "100000");
  expect(empty).toHaveAttribute("aria-valuetext", "0 / 100,000 Token，0%");
  expect(within(meter).getByText("本轮峰值 0")).toBeVisible();
  expect(await screen.findByText("70")).toBeVisible();
  expect(request.mock.calls.map(([url]) => url)).toEqual([path, path + "/first/context?limit=10", path + "/first/context?limit=10", firstUsage, firstLogs]);
});

it.each([
  [{ latest_tokens: undefined }, "暂不可用 / 100K Token"],
  [{ window_tokens: 0 }, "42K / 暂不可用 Token"],
  [{ latest_tokens: -1, window_tokens: -10 }, "暂不可用 / 暂不可用 Token"],
])("缺测或无效的窗口 %j 不画百分比，保留可核对的读数和本代累计", async (partial, capacity) => {
  const request = async (url: string) => {
    if (url === path) return { items: [base] };
    if (url === firstUsage) return report;
    if (url === firstLogs) return { items: [] };
    return { session_id: base.id, window: { ...sample, ...partial }, items: [] };
  };
  render(<OperationsPanel section="sessions" scope={scope} members={[]} request={request as ApiRequest} revision={0} />);
  expect(await screen.findByText("70")).toBeVisible();
  const meter = screen.getByRole("region", { name: "上下文占用" });
  expect(meter).toHaveTextContent(capacity);
  expect(meter).toHaveTextContent("实测");
  expect(meter).toHaveTextContent("本轮峰值 51K");
  expect(meter).not.toHaveTextContent(/%|Infinity|NaN/);
  expect(within(meter).queryByRole("meter")).toBeNull();
  expect(within(meter).getByRole("button").getAttribute("data-tip")).toContain(at);
});

const log = { ...row, id: "latest", native: true, rounds: 2, first_run_id: "old", preview: "导出表格", state: "succeeded",
  created_at: at, usage: report.totals };

it("日志与本代、成员和频道分别核实，错误轮次不展示消息入口，重读恢复", async () => {
  let wrong = true;
  let foreign = true;
  const rounds = logs + "first&anchor_run_id=old&limit=10";
  const request = vi.fn(async (url: string) => {
    if (url === path) return { items: [base] };
    if (url === firstUsage) return report;
    if (url === path + "/first/context?limit=10") return { session_id: base.id, items: [] };
    if (url === firstLogs) return { items: [wrong ? { ...log, member_id: "other", preview: "其他成员的会话" } :
      { ...log, failed_tools: true, failed_rounds: 1, incomplete_usage_runs: 1 }] };
    if (url === rounds) return { items: [{ ...log, rounds: 1, preview: "核对原文", channel_id: foreign ? "other" : scope.channel_id }], next_cursor: "next" };
    if (url === rounds + "&before=next") return { items: [{ ...log, rounds: 1, session_id: "other" }] };
    throw new Error(url);
  });
  const jump = vi.fn();
  render(<OperationsPanel section="sessions" scope={scope} request={request as ApiRequest} revision={0} members={[]} onMessageJump={jump} />);
  const area = within(await screen.findByRole("region", { name: "会话日志" }));
  expect(await area.findByRole("alert")).toHaveTextContent("返回的日志与当前会话不符");
  expect(area.queryByText("其他成员的会话")).toBeNull();
  wrong = false;
  fireEvent.click(area.getByRole("button", { name: "重新读取会话日志" }));
  const source = await area.findByText("导出表格");
  expect(area.getByText("已完成")).toBeVisible();
  expect(area.getByText("有操作失败")).toBeVisible();
  expect(area.getByText("1 轮异常")).toBeVisible();
  expect(area.getByText("2 轮 至少 70 Token")).toBeVisible();
  expect(request.mock.calls.some(([url]) => url === rounds)).toBe(false);
  fireEvent.click(source);
  expect(await area.findByRole("alert")).toHaveTextContent("轮次与当前会话不符");
  expect(area.queryByText("核对原文")).toBeNull();
  expect(area.queryByRole("button", { name: "定位消息" })).toBeNull();
  foreign = false;
  fireEvent.click(area.getByRole("button", { name: "重新读取会话轮次" }));
  const list = await area.findByRole("list", { name: "会话轮次" });
  expect(list).toHaveTextContent("核对原文");
  expect(list.querySelector(".log-time")).toHaveAccessibleDescription(at);
  fireEvent.click(within(list).getByRole("button", { name: "查看答复" }));
  expect(jump).toHaveBeenCalledExactlyOnceWith({ ...scope, message_id: "reply" });
  fireEvent.click(area.getByRole("button", { name: "更早的轮次" }));
  expect(await area.findByRole("alert")).toHaveTextContent("轮次与当前会话不符");
  expect(area.queryByRole("button", { name: "查看答复" })).toBeNull();
  const controls = within(area.getByRole("navigation", { name: "会话轮次分页" }));
  expect(controls.getAllByRole("button")).toHaveLength(1);
  expect(controls.getByRole("button", { name: "回到第一页" })).toBeEnabled();
  fireEvent.click(area.getByRole("button", { name: "回到第一页" }));
  expect(await area.findByRole("button", { name: "查看答复" })).toBeVisible();
  expect(request.mock.calls.filter(([url]) => url === rounds)).toHaveLength(3);
});

it("当前行完整进入视口才收起重复身份，键盘退出不改会话，读屏仍能核对归档和代次", async () => {
  let notify: (ratio: number) => void;
  const disconnect = vi.fn();
  vi.stubGlobal("IntersectionObserver", class {
    constructor(listener: (entries: Partial<IntersectionObserverEntry>[]) => void) {
      notify = ratio => listener([{ intersectionRatio: ratio, isIntersecting: ratio > 0 }]);
    }
    observe() {}
    disconnect = disconnect;
  });
  try {
    const request = vi.fn(async (url: string) => {
      if (url === path) return { items: [{ ...base, id: "other", generation: 2, updated_at: "2026-11-18T11:00:00+08:00" },
        { ...base, archived_at: at }] };
      if (url === firstUsage) return report;
      return { session_id: base.id, items: [] };
    });
    render(<OperationsPanel section="sessions" scope={scope} members={[]} request={request as ApiRequest} revision={0} />);
    const trigger = await screen.findByRole("button", { name: /切换会话.*测试运行器.*第 1 代.*已归档/ });
    fireEvent.click(trigger);
    const group = screen.getByRole("group", { name: "选择会话" });
    const [current, other] = within(group).getAllByRole("button");
    expect(current).toHaveAttribute("aria-pressed", "true");
    expect(current).toHaveAccessibleName(/第 1 代.*已归档/);
    act(() => notify(1));
    expect(trigger).toHaveTextContent(/^收起会话列表$/);
    expect(trigger).toHaveAccessibleName(/收起会话列表.*频道聊天.*第 1 代.*已归档/);
    act(() => notify(0.95));
    expect(trigger).toHaveTextContent("测试运行器");
    expect(trigger).toHaveTextContent("已归档");
    fireEvent.keyDown(trigger, { key: "ArrowDown" });
    expect(current).toHaveFocus();
    fireEvent.keyDown(current, { key: "ArrowDown" });
    expect(other).toHaveFocus();
    fireEvent.keyDown(other, { key: "Escape", isComposing: true });
    expect(group).toBeVisible();
    fireEvent.keyDown(other, { key: "Escape" });
    expect(trigger).toHaveFocus();
    expect(trigger).toHaveAccessibleName(/切换会话.*第 1 代/);
    expect(disconnect).toHaveBeenCalled();
    expect(request.mock.calls.some(([url]) => url.includes("other"))).toBe(false);
  } finally {
    vi.unstubAllGlobals();
  }
});

it("会话和压缩历史分别翻页，后页为空时保留返回路径和原会话代次", async () => {
  let finish!: () => void;
  const request = vi.fn(async (url: string) => {
    if (url === path) return { items: [base], next_cursor: "more+1" };
    if (url === path + "?before=more%2B1") {
      await new Promise<void>(resolve => { finish = resolve; });
      return { items: [] };
    }
    if (url === firstUsage) return report;
    return { session_id: base.id, items: [] };
  });
  render(<OperationsPanel section="sessions" scope={scope} members={[]} request={request as ApiRequest} revision={0} />);
  fireEvent.click(await screen.findByRole("button", { name: "下一页会话" }));
  const compact = screen.getByRole("button", { name: "请求压缩会话" });
  expect(compact).toBeDisabled();
  fireEvent.click(compact);
  expect(request.mock.calls.some(([url]) => url.endsWith("/compact"))).toBe(false);
  await act(async () => finish());
  expect(await screen.findByText("本页暂无会话。")).toBeVisible();
  expect(screen.queryByRole("button", { name: "请求压缩会话" })).toBeNull();
  expect(screen.getByRole("group", { name: "当前页会话" })).toHaveFocus();
  fireEvent.click(screen.getByRole("button", { name: "回到会话首页" }));
  expect(await screen.findByText("第 1 代")).toBeVisible();
  expect(screen.queryByRole("button", { name: /切换会话/ })).toBeNull();
  expect(request.mock.calls.map(([url]) => url).filter(url => url.includes("before="))).toEqual([path + "?before=more%2B1"]);
});

it.each(["idle", "requested"])("归档频道只读，%s 状态不提供压缩或替代会话操作", async state => {
  const request = async (url: string) => {
    if (url === path) return { items: [{ ...base, compaction_state: state, compaction_error: "等待对账" }] };
    if (url === firstUsage) return report;
    return { session_id: base.id, items: [], window: sample };
  };
  render(<OperationsPanel section="sessions" scope={scope} members={[]} request={request as ApiRequest} revision={0} readOnly />);
  expect(await screen.findByText("42%")).toBeVisible();
  expect(screen.queryByRole("button", { name: /请求压缩会话|建立替代会话并继续/ })).toBeNull();
});

it("窗口超限保留真实读数和上限，本代累计只按本代总量展示输入和缓存份额", async () => {
  const request = vi.fn(async (url: string) => {
    if (url === path) return { items: [base] };
    if (url === firstUsage) return report;
    if (url === firstLogs) return { items: [] };
    if (url === path + "/first/context?limit=10") return {
      session_id: base.id, window: { ...sample, latest_tokens: 137500, peak_tokens: 155000 }, items: [],
    };
    throw new Error(url);
  });
  render(<OperationsPanel section="sessions" scope={scope} members={[]} request={request as ApiRequest} revision={0} />);
  const meter = await screen.findByRole("meter", { name: "上下文占用" });
  expect(meter).toHaveAttribute("aria-valuemax", "100000");
  expect(meter).toHaveAttribute("aria-valuenow", "100000");
  expect(meter).toHaveAttribute("aria-valuetext", "137,500 / 100,000 Token，137.5%");
  expect(screen.getByText("137.5K").parentElement).toHaveAccessibleDescription("137,500 / 100,000 Token");
  expect(screen.getByText("超出窗口 37.5K Token")).toHaveAccessibleDescription("37,500 Token");
  expect(screen.getByText("本轮峰值 155K")).toBeVisible();
  const usage = within(await screen.findByRole("region", { name: "累计消耗" }));
  expect(await usage.findByText("70")).toBeVisible();
  expect(usage.queryByText(/100K|137.5%/)).toBeNull();
  expect(screen.queryByRole("slider")).toBeNull();
  fireEvent.click(usage.getByText("用量构成与费用"));
  expect(usage.getByText("输入").nextElementSibling).toHaveTextContent("71.4%");
  expect(usage.getByText("缓存读取").nextElementSibling).toHaveTextContent("11.4%");
  expect(usage.getByText("实际费用").nextElementSibling).toHaveTextContent("$0.00");
});

it("只请求当前选择的会话，缺失窗口不能沿用上一会话的占用量", async () => {
  const other = { ...base, id: "second", generation: 2, updated_at: "2026-11-18T02:12:15Z" };
  const request = vi.fn(async (url: string) => {
    if (url === path) return { items: [other, base] };
    if (url.startsWith(logs)) return { items: [] };
    if (url === firstUsage) return report;
    if (url === usage + "second&limit=1") return { ...report, items: [], totals: { calls: 0, aggregates: 0 }, next_cursor: "" };
    if (url === path + "/first/context?limit=10") return { session_id: "first", items: [], window: sample };
    if (url === path + "/second/context?limit=10") return { session_id: "second", items: [] };
    throw new Error(url);
  });
  const props = { section: "sessions" as const, scope, members: [], request: request as ApiRequest };
  const { rerender } = render(<OperationsPanel {...props} revision={0} />);
  expect(await screen.findByText("42%")).toBeVisible();
  const reading = screen.getByRole("meter", { name: "上下文占用" });
  expect(reading).toHaveAttribute("aria-valuemin", "0");
  expect(reading).toHaveAttribute("aria-valuenow", "42000");
  expect(reading).toHaveAttribute("aria-valuemax", "100000");
  expect(reading).toHaveAttribute("aria-valuetext", "42,000 / 100,000 Token，42%");
  expect(screen.getByText("本轮峰值 51K")).toBeVisible();
  expect(screen.getByText("实测")).toBeVisible();
  expect(await screen.findByText("70")).toBeVisible();
  expect(request.mock.calls.map(([url]) => url)).toEqual([path, path + "/first/context?limit=10", firstUsage, firstLogs]);
  other.updated_at = "2026-11-18T09:12:15Z";
  rerender(<OperationsPanel {...props} revision={1} />);
  await waitFor(() => expect(request.mock.calls.filter(([url]) => url === path)).toHaveLength(2));
  const trigger = screen.getByRole("button", { name: /切换会话.*第 1 代/ });
  fireEvent.click(trigger);
  const options = screen.getByRole("group", { name: "选择会话" });
  expect(options).not.toHaveTextContent(/first|second/);
  fireEvent.keyDown(options, { key: "Escape" });
  expect(trigger).toHaveFocus();
  fireEvent.click(trigger);
  fireEvent.click(screen.getByRole("button", { name: /第 2 代/, pressed: false }));
  expect(trigger).toHaveAttribute("aria-expanded", "false");
  expect(await screen.findByText("暂无可核对的上下文回执")).toBeVisible();
  expect(screen.queryByRole("meter")).toBeNull();
  expect(screen.queryByText("42%")).toBeNull();
  expect(screen.queryByText("暂无压缩记录")).toBeNull();
  expect(await screen.findByText("本代会话暂无用量记录。")).toBeVisible();
  expect(screen.queryByText("70")).toBeNull();
});

it("历史只合并同依据同原始时间的前后采样，保留跨日、缺失和终态未知", async () => {
  const start = "2026-11-18T08:12:15";
  const same = "2026-11-18T08:12:16";
  const end = "2026-11-19T08:12:17";
  const entry = { requested_at: start, state: "completed", trigger: "automatic", mode: "native", before: sample,
    first_after: { ...sample, latest_tokens: 0 }, finished_at: same };
  const items = [
    { ...entry, request_id: "a" }, { ...entry, request_id: "b", native_failed_at: same, finished_at: end, first_after: { ...sample, basis: "estimated" } },
    { ...entry, request_id: "c", first_after: { ...sample, observed_at: "2026-11-18T04:12:15.000Z" } },
    { ...entry, request_id: "d", first_after: undefined }, { ...entry, request_id: "e", before: undefined },
    { ...entry, request_id: "f", requested_at: "unknown", unknown: true },
  ];
  const api = async (url: string) => url === path ? { items: [base] } :
    url === firstUsage ? report : { items, session_id: base.id };
  render(<OperationsPanel section="sessions" scope={scope} members={[]} request={api as ApiRequest} revision={0} />);
  fireEvent.click(await screen.findByText("压缩历史"));
  const rows = within(screen.getByRole("region", { name: "压缩历史" })).getAllByRole("listitem");
  expect(rows).toHaveLength(6);
  expect(rows[0]).toHaveTextContent("自动 原生压缩");
  expect(rows[0]).toHaveTextContent("两次采样均为实测");
  expect(rows.slice(1).every(row => !row.textContent!.includes("两次采样"))).toBe(true);
  const times = (row: HTMLElement) => [...row.querySelectorAll(".compaction-times time")].map(node => node.textContent);
  expect(times(rows[0])).toEqual(["2026/11/18 08:12:15", "08:12:16"]);
  expect(times(rows[1])).toEqual(["2026/11/18 08:12:15", "08:12:16", "2026/11/19 08:12:17"]);
  expect(rows[0].querySelector(".compaction-times time:last-of-type")?.parentElement).toHaveAttribute("aria-description", start);
  expect(rows[1]).toHaveTextContent("原生压缩失败");
  expect(rows[1]).toHaveTextContent("估算");
  expect(rows[3]).toHaveTextContent("后续首轮 Token暂不可用");
  expect(rows[4]).toHaveTextContent("压缩前 Token暂不可用");
  expect(rows[4]).toHaveTextContent("后续首轮 Token0");
  expect(rows[5]).toHaveTextContent("终态未知");
  expect(rows[5]).toHaveTextContent("时间未检测");
  expect(rows[5]).not.toHaveTextContent("后续首轮");
});

it("归档会话压缩后页为空仍可回到本代历史首页", async () => {
  let resolve!: () => void;
  const pending = new Promise<void>(finish => { resolve = finish; });
  const firstPage = path + "/first/context?limit=10";
  const api = vi.fn(async (url: string) => {
    if (url === path) return { items: [{ ...base, archived_at: at }] };
    if (url === firstUsage) return report;
    if (url === firstPage) await pending;
    const items = url.includes("before=") ? [] : [{ request_id: "one", state: "failed", trigger: "manual", requested_at: at }];
    return { items, next_cursor: "page+1", session_id: base.id };
  });
  render(<OperationsPanel section="sessions" scope={scope} members={[]} request={api as ApiRequest} revision={0} />);
  expect(await screen.findByText("正在读取会话上下文…")).toBeVisible();
  expect(screen.queryByText("压缩历史")).toBeNull();
  await waitFor(() => expect(api.mock.calls.filter(([url]) => url === firstPage)).toHaveLength(1));
  await act(async () => resolve());
  const title = await screen.findByText("压缩历史");
  expect(title).toBeVisible();
  fireEvent.click(title);
  expect(screen.getByText("手动压缩")).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "下一页历史" }));
  expect(await screen.findByText("本页没有压缩记录。")).toBeVisible();
  expect(screen.queryByRole("button", { name: "下一页历史" })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "回到历史首页" }));
  expect(await screen.findByText("手动压缩")).toBeVisible();
  expect(api.mock.calls.filter(([url]) => url.includes("/context")).map(([url]) => url)).toEqual([
    path + "/first/context?limit=10", path + "/first/context?limit=10&before=page%2B1", path + "/first/context?limit=10",
  ]);
  expect(api.mock.calls.filter(([url]) => url.includes("/usage"))).toHaveLength(1);
  expect(screen.queryByRole("button", { name: "请求压缩会话" })).toBeNull();
});

it("按真实回执区分零值、缺失峰值、替代、失败和等待对账", async () => {
  const request = vi.fn(async (url: string) => {
    if (url === path) return { items: [{ ...base, compaction_state: "requested", compaction_error: "等待对账" }] };
    if (url === firstUsage) return report;
    if (url === path + "/first/recover-compaction") return { ...base, compaction_state: "replaced" };
    if (url === path + "/first/context?limit=10&before=cursor") return { session_id: "first", items: [
      { request_id: "2", state: "replaced", mode: "structured", trigger: "automatic", requested_at: at, native_failed_at: at, finished_at: at },
    ] };
    return { session_id: "first", window: { ...sample, basis: "estimated", latest_tokens: 0, peak_tokens: undefined }, items: [
      { request_id: "1", state: "requested", unknown: true, requested_at: at, mode: "native", before: sample },
    ], next_cursor: "cursor" };
  });
  render(<OperationsPanel section="sessions" scope={scope} members={[]} request={request as ApiRequest} revision={0} />);
  expect(await screen.findByText("0%")).toBeVisible();
  expect(screen.getByText("估算")).toBeVisible();
  expect(screen.queryByRole("button", { name: /切换会话/ })).toBeNull();
  expect(screen.getByText("本轮峰值 暂不可用")).toBeVisible();
  expect(screen.queryByText("查看技术标识")).toBeNull();
  expect(screen.getByRole("region", { name: "上下文占用" }).querySelector("time")).toHaveAttribute("datetime", sample.observed_at);
  expect(screen.queryByText(/会话 ID|成员 ID|上下文版本|压缩覆盖序号/)).toBeNull();
  const history = within(screen.getByRole("region", { name: "压缩历史" }));
  expect(history.getByText("终态未知")).toBeVisible();
  expect(history.getByText("触发方式未知 原生压缩")).toBeVisible();
  expect(history.getByText("42K")).toHaveAccessibleDescription("42,000 Token");
  expect(screen.queryByRole("button", { name: "请求压缩会话" })).toBeNull();
  fireEvent.click(history.getByRole("button", { name: "下一页历史" }));
  expect(await history.findByText("已建立替代会话")).toBeVisible();
  expect(history.getByText("自动 结构化摘要")).toBeVisible();
  expect(history.getByText(/原生压缩失败/)).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "建立替代会话并继续" }));
  await waitFor(() => expect(request).toHaveBeenCalledWith(path + "/first/recover-compaction", { method: "POST", body: null }));
});

it("用量含压缩，日志仅列会话，按需查看轮次并跳转消息和回复", async () => {
  const rounds = logs + "first&anchor_run_id=old&limit=10";
  const request = vi.fn(async (url: string) => {
    if (url === path) return { items: [base] };
    if (url === path + "/first/context?limit=10") return { session_id: base.id, items: [], window: sample };
    if (url === firstUsage) return report;
    if (url === firstLogs) return { items: [log], next_cursor: "page+2?" };
    if (url === rounds) return { items: [{ ...log, rounds: 1, preview: "确认格式" }] };
    if (url === firstLogs + "&before=page%2B2%3F") return { items: [{ ...log, first_run_id: "prior", preview: "更早的记录" }] };
    throw new Error(url);
  });
  const jump = vi.fn();
  render(<OperationsPanel section="sessions" scope={scope} members={[]} request={request as ApiRequest} revision={0} onMessageJump={jump} />);
  const section = within(await screen.findByRole("region", { name: "累计消耗" }));
  expect(await section.findByText("70")).toBeVisible();
  expect(section.getByText("$0.00")).not.toBeVisible();
  fireEvent.click(section.getByText("用量构成与费用"));
  expect(section.getByText("1 次调用 1 条汇总")).toBeVisible();
  expect(section.getByText("$0.00")).toBeVisible();
  expect(section.queryByText("估算费用、订阅等价")).toBeNull();
  expect(section.getByText("实际费用").nextElementSibling).toHaveTextContent(/^\$0\.00$/);
  expect(section.getByText("1 条")).toBeVisible();
  const history = within(screen.getByRole("region", { name: "会话日志" }));
  expect(await history.findByText(/2 轮 70 Token/)).toBeVisible();
  expect(history.queryByRole("button", { name: "定位消息" })).toBeNull();
  expect(request.mock.calls.some(([url]) => url === rounds)).toBe(false);
  fireEvent.click(history.getByText("导出表格"));
  fireEvent.click(await history.findByRole("button", { name: "定位消息" }));
  fireEvent.click(history.getByRole("button", { name: "查看答复" }));
  expect(jump.mock.calls).toEqual([[{ ...scope, message_id: "request" }], [{ ...scope, message_id: "reply" }]]);
  fireEvent.click(history.getByRole("button", { name: "更早的会话" }));
  expect(await history.findByText("更早的记录")).toBeVisible();
  expect(section.getByText("70")).toBeVisible();
  expect(screen.getByText("42%")).toBeVisible();
  expect(request.mock.calls.filter(([url]) => url.includes("/context"))).toHaveLength(1);
  fireEvent.click(history.getByRole("button", { name: "回到第一页" }));
  expect(await history.findByText("导出表格")).toBeVisible();
});

it("展开本代用量才分页，明细、会话日志和压缩历史互不换页", async () => {
  const details = usage + "first&limit=5";
  const request = vi.fn(async (url: string) => {
    if (url === path) return { items: [base] };
    if (url === path + "/first/context?limit=10") return { session_id: base.id, items: [], window: sample };
    if (url === firstUsage || url === details) return report;
    if (url === firstLogs) return { items: [log] };
    if (url === details + "&before=page%2B2%3F") return { ...report, items: [] };
    throw new Error(url);
  });
  const jump = vi.fn();
  render(<OperationsPanel section="sessions" scope={scope} members={[]} request={request as ApiRequest} revision={0} onMessageJump={jump} />);
  const section = within(await screen.findByRole("region", { name: "累计消耗" }));
  const trigger = await section.findByText("用量明细 2 条");
  expect(request.mock.calls.some(([url]) => url === details)).toBe(false);
  fireEvent.click(trigger);
  fireEvent.click(await section.findByText("小雨 A"));
  expect(section.queryByText(/会话 ID|运行 ID|查看技术标识/)).toBeNull();
  expect(section.queryByText(/^(?:first|run|worker|receipt)$/)).toBeNull();
  expect(jump).not.toHaveBeenCalled();
  fireEvent.click(section.getByRole("button", { name: "定位消息" }));
  fireEvent.click(section.getByRole("button", { name: "查看答复" }));
  expect(jump.mock.calls).toEqual([[{ ...scope, message_id: "request" }], [{ ...scope, message_id: "reply" }]]);
  fireEvent.click(section.getByRole("button", { name: "下一页用量" }));
  expect(await section.findByText("此页已无记录。")).toBeVisible();
  expect(section.getByText("70")).toBeVisible();
  expect(section.queryByText("下一页用量")).toBeNull();
  fireEvent.click(section.getByRole("button", { name: "回到用量首页" }));
  expect(await section.findByText("小雨 A")).toBeVisible();
  expect(request.mock.calls.filter(([url]) => url === firstUsage || url === firstLogs || url.includes("/context?"))).toHaveLength(3);
});

it("本代的金额冲突和部分覆盖在展开前可见，展开后各自核对轮数和未知写入", async () => {
  const turn_costs = { applied: 0, actual_usd: 0, estimated_usd: 0, subscription_usd: 0, partial: 1, conflicts: 2 };
  const request = vi.fn(async (url: string) => {
    if (url === path) return { items: [base] };
    if (url === firstUsage) return { ...report, totals: { ...report.totals, turn_costs, cache_write: 0 } };
    return { session_id: base.id, items: [] };
  });
  render(<OperationsPanel section="sessions" scope={scope} members={[]} request={request as ApiRequest} revision={0} />);
  const usage = within(await screen.findByRole("region", { name: "累计消耗" }));
  const limits = await usage.findByText("费用冲突 部分覆盖");
  expect(limits).toBeVisible();
  fireEvent.click(limits.closest("summary")!);
  expect(usage.getByText("1 轮仅部分覆盖，未补入差额。")).toBeVisible();
  expect(usage.getByText("2 轮费用冲突，未补入差额。")).toBeVisible();
  expect(usage.getByText("缓存写入").nextElementSibling).toHaveTextContent("暂不可用");
  expect(usage.getByText("1 条记录未拆分缓存写入，已计入输入。")).toBeVisible();
  expect(usage.getAllByText("68")).toHaveLength(1);
});

it.each([{ session_id: "another" }, { direct_chat_id: "private", bot_id: "bot" }])("频道会话拒绝定位其他会话或私聊的明细 %o", async mismatch => {
  const request = vi.fn(async (url: string) => {
    if (url === path) return { items: [base] };
    if (url === firstUsage) return { ...report, totals: { ...report.totals, aggregates: 0 },
      items: [{ ...row, ...mismatch }], next_cursor: "" };
    return { session_id: base.id, items: [] };
  });
  render(<OperationsPanel section="sessions" scope={scope} members={[]} request={request as ApiRequest} revision={0} onMessageJump={vi.fn()} />);
  fireEvent.click(await screen.findByText("用量明细 1 条"));
  expect(await screen.findByRole("alert")).toHaveTextContent("用量明细与当前会话不符");
  expect(screen.queryByText("70")).toBeNull();
  expect(screen.queryByText("用量构成与费用")).toBeNull();
  expect(screen.getByRole("button", { name: "重试读取用量" })).toBeEnabled();
  expect(screen.queryByText("定位消息")).toBeNull();
  expect(request.mock.calls.filter(([url]) => url.startsWith(usage))).toHaveLength(1);
});

it("迟到的上一代账本与权限变更前的回执不能覆盖当前会话", async () => {
  let release!: (result: UsageReport) => void;
  const delayed = new Promise<UsageReport>(resolve => { release = resolve; });
  const other = { ...base, id: "second", generation: 2, resumed_from_session_id: base.id };
  let archived = false;
  const request = vi.fn(async (url: string) => {
    if (url === path) return { items: [base, other] };
    if (url === firstUsage) return delayed;
    if (url === logs + "second&limit=5") return { items: [{ ...log, session_id: other.id, model: "本代模型" }] };
    if (url === usage + "second&limit=1") return { ...report, items: [{ ...row, session_id: other.id, model: "本代模型" }] };
    if (archived) throw { status: 409, problem: { message: "频道已归档" } };
    return { session_id: url.includes("/first/") ? base.id : other.id, items: [] };
  });
  const props = { section: "sessions" as const, scope, members: [], request: request as ApiRequest };
  const { rerender } = render(<OperationsPanel {...props} revision={0} />);
  await waitFor(() => expect(request.mock.calls.map(([url]) => url)).toContain(firstUsage));
  fireEvent.click(screen.getByRole("button", { name: /切换会话/ }));
  fireEvent.click(screen.getByRole("button", { name: /第 2 代/, pressed: false }));
  expect(await screen.findByText("70")).toBeVisible();
  await act(async () => release({ ...report, totals: { ...report.totals, input: 9000 } }));
  expect(screen.queryByText("9.02K")).toBeNull();
  expect(await screen.findByText(/本代模型/)).toBeVisible();
  archived = true;
  rerender(<OperationsPanel {...props} revision={1} />);
  expect(screen.queryByText("70")).toBeNull();
  expect(await screen.findByText("频道已归档")).toBeVisible();
  expect(screen.queryByText(/本代模型/)).toBeNull();
  expect(request.mock.calls.filter(([url]) => url.startsWith(usage))).toHaveLength(2);
});

it("用量读失败时仍可查看压缩记录并单独重试账本", async () => {
  const ledger = vi.fn().mockRejectedValueOnce(new Error("offline")).mockResolvedValueOnce(report);
  const request = vi.fn(async (url: string) => {
    if (url === path) return { items: [base] };
    if (url === firstUsage) return ledger();
    return { session_id: base.id, items: [], window: sample };
  });
  render(<OperationsPanel section="sessions" scope={scope} members={[]} request={request as ApiRequest} revision={0} />);
  const retry = await screen.findByRole("button", { name: "重试读取用量" });
  expect(screen.getByText("42%")).toBeVisible();
  expect(screen.queryByText("暂无压缩记录")).toBeNull();
  fireEvent.click(retry);
  expect(await screen.findByText("70")).toBeVisible();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(request.mock.calls.filter(([url]) => url.includes("/context"))).toHaveLength(1);
});

it("用任务标题和成员区分会话，历史默认收起，归档会话只读", async () => {
  const task = { ...scope, id: "task-private", title: "核对订单", status: "completed" as const, revision: 1, created_at: at };
  const request = async (url: string) => {
    if (url === path) return { items: [{ ...base, archived_at: at, task_id: task.id }, { ...base, id: "other" }] };
    if (url === firstUsage) return report;
    return { session_id: base.id, items: [{ request_id: "1", state: "completed", trigger: "manual", requested_at: at }] };
  };
  render(<OperationsPanel section="sessions" scope={scope} members={[]} request={request as ApiRequest}
    sessionTasks={new Map([[task.id, task]])} revision={0} />);
  const current = await screen.findByRole("button", { name: /切换会话.*核对订单/ });
  expect(current).toHaveTextContent("已归档");
  expect(screen.queryByRole("button", { name: "请求压缩会话" })).toBeNull();
  expect(await screen.findByText("手动压缩")).not.toBeVisible();
  fireEvent.click(screen.getByText("压缩历史"));
  expect(screen.getByText("手动压缩")).toBeVisible();
  fireEvent.click(current);
  const group = screen.getByRole("group", { name: "选择会话" });
  expect(group).toHaveTextContent("频道聊天");
  expect(group).toHaveTextContent("核对订单");
  expect(group).not.toHaveTextContent(task.id);
});

it("压缩状态变化时保持用户已展开的历史", async () => {
  let state = "completed";
  const request = async (url: string) => {
    if (url === path) return { items: [{ ...base, compaction_state: state }] };
    if (url === firstUsage) return report;
    return { session_id: base.id, items: [{ request_id: "1", state, trigger: "manual", requested_at: at }] };
  };
  const panel = (revision: number) => <OperationsPanel section="sessions" scope={scope} members={[]} request={request as ApiRequest} revision={revision} />;
  const { rerender } = render(panel(0));
  const summary = await screen.findByText("压缩历史");
  fireEvent.click(summary);
  expect(await screen.findByText("手动压缩")).toBeVisible();
  state = "requested";
  rerender(panel(1));
  await screen.findAllByText("已请求，等待回执");
  state = "completed";
  rerender(panel(2));
  await screen.findAllByText("已完成");
  expect(await screen.findByText("手动压缩")).toBeVisible();
});
