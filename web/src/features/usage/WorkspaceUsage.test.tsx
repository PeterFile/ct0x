import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { UsageSummaryReport, UsageShare, UsageTotals } from "../../api/usage";
import { setLocale } from "../../i18n";
import { stubDialogMethods } from "../../test/dialog";
import { localDay } from "../../ui/DateRangePicker";
import type { ApiRequest } from "../operations/shared";
import WorkspaceUsage from "./WorkspaceUsage";

stubDialogMethods();

const totals: UsageSummaryReport["totals"] = {
  calls: 8, aggregates: 2, input: 1220, output: 304, cache_read: 400, cache_write: 76, unknown_cache_writes: 2,
  actual_costs: 1, actual_usd: 0.08, estimated_costs: 4, estimated_usd: 0.03, subscription_costs: 2, subscription_usd: 0.0011,
  unknown_costs: 3, completed_tasks: 1234,
};
const share = (id: string, name: string, input: number, patch?: Partial<UsageShare>) =>
  ({ ...totals, id, name, input, output: 0, cache_read: 0, cache_write: 0, ...patch });
const model = "local/模型 A+B";
const models = [share(model, model, 1250), share("", "", 750)];
const account = [share("host:dev", "开发组", 2000)];
const agents = [
  share("bot:private", "小雨", 1100, { project_name: "设计" }),
  share("member:team", "小雨", 700, { project_name: "结算", channel_name: "项目组" }),
  share("unassigned", "", 200),
];
const report: UsageSummaryReport = {
  totals, days: [{ ...totals, date: "2026-12-03" }], rankings: { account, model: models },
};

afterEach(() => {
  history.replaceState(null, "", "/");
  vi.useRealTimers();
});

function openUsage(load: (query: URLSearchParams) => Promise<UsageSummaryReport> = async () => report) {
  const queries: URLSearchParams[] = [];
  const request = vi.fn((path: string) => {
    if (path === "/api/v1/me/budgets") return Promise.resolve({ revision: 0, limits: [], rates: [], pending: [] });
    const query = new URL(path, "http://localhost").searchParams;
    queries.push(query);
    return load(query);
  });
  const page = (revision: number) => <WorkspaceUsage context={{ members: [], revision, request: request as ApiRequest }} />;
  const view = render(page(0));
  return { queries, request, refresh: (revision = 1) => view.rerender(page(revision)), ...view };
}

const press = (name: string | RegExp) => fireEvent.click(screen.getByRole("button", { name }));
const chart = () => within(screen.getByRole("region", { name: "用量分布" }));
const tile = (name: string | RegExp) => chart().getByRole("option", { name });
const summary = async () => within(await screen.findByRole("group", { name: "累计用量" }));
const setLink = (link: string) => history.replaceState(null, "", "/#aw?page=usage" + link);
const restore = (link: string) => act(() => {
  setLink(link);
  window.dispatchEvent(new PopStateEvent("popstate"));
});

it("只读七天模型摘要，按日历请求时区，汇总包括缓存且任务数保留完整整数", async () => {
  setLink("");
  const { queries } = openUsage(async () => ({
    ...report, items: [{ id: "internal", member_name: "不能显示" }], next_cursor: "next",
  }));
  const info = await summary();
  expect(queries).toHaveLength(1);
  expect(Object.fromEntries(queries[0])).toEqual({
    summary: "model", timezone: Intl.DateTimeFormat().resolvedOptions().timeZone, from: localDay(-6), to: localDay(),
  });
  expect(screen.getByRole("button", { name: "近 7 天" })).toHaveAttribute("aria-pressed", "true");
  expect(screen.getByRole("button", { name: "按模型" })).toHaveAttribute("aria-pressed", "true");
  expect(info.getByText("2K")).toHaveAccessibleDescription("2,000 Token");
  expect(info.getByText("1,234")).toBeVisible();
  expect(info.getByText("$0.08")).toBeVisible();
  expect(info.getByText("部分费用待确认")).toBeVisible();
  expect(info.getAllByRole("term").map(node => node.textContent)).toEqual(["总 Token", "完成任务", "费用"]);
  expect(screen.queryByText(/不能显示|用量明细|估算费用|订阅等价|现金|次调用|已计入|缓存写入/)).toBeNull();
  expect(screen.queryByRole("tab")).toBeNull();
  expect(screen.queryByRole("navigation")).toBeNull();
  expect(screen.queryByRole("button", { name: /查看答复|定位消息|下一页/ })).toBeNull();
  const trend = screen.getByRole("region", { name: "每日用量" });
  expect(trend.compareDocumentPosition(screen.getByRole("region", { name: "用量分布" })) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
});

it("历史预算链接规范化为弹窗，按需读取预算，关闭还焦，不切换用量页签", async () => {
  setLink("");
  const { request } = openUsage();
  await summary();
  expect(request).toHaveBeenCalledTimes(1);
  press("设置消费上限");
  await screen.findByRole("region", { name: "当前预算" });
  expect(screen.getByRole("dialog", { name: "设置消费上限" })).toBeVisible();
  expect(location.hash).toContain("dialog=budget");
  expect(request).toHaveBeenCalledWith("/api/v1/me/budgets", expect.anything());
  fireEvent(screen.getByRole("dialog"), new Event("cancel", { cancelable: true }));
  expect(location.hash).not.toContain("dialog=");
  expect(screen.getByRole("button", { name: "设置消费上限" })).toHaveFocus();
  restore("&tab=budgets");
  expect(await screen.findByRole("region", { name: "当前预算" })).toBeVisible();
  expect(location.hash).not.toContain("tab=");
  expect(location.hash).toContain("dialog=budget");
});

it.each(["已连接", "离线", "连接停滞"])("从链接进入只读一次，后续更新重新读取，%s", async state => {
  vi.useFakeTimers();
  setLink("&rank=model&range=all");
  const request = vi.fn().mockResolvedValue(report);
  const context = { revision: 0, members: [], request };
  const view = render(<WorkspaceUsage context={{ ...context, usageConnecting: true }} />);
  expect(request).not.toHaveBeenCalled();
  expect(screen.getByText("正在读取用量…")).toBeInTheDocument();
  const revision = state === "已连接" ? 1 : 0;
  if (state === "连接停滞") await act(async () => { await vi.advanceTimersByTimeAsync(1000); });
  else view.rerender(<WorkspaceUsage context={{ ...context, revision, usageConnecting: false }} />);
  await act(async () => { await vi.advanceTimersByTimeAsync(1000); });
  expect(request).toHaveBeenCalledTimes(1);
  const url = new URL(request.mock.calls[0][0], "http://localhost");
  expect(url.searchParams.has("from")).toBe(false);
  expect(url.searchParams.get("summary")).toBe("model");
  expect(screen.getByText("全部日期")).toBeVisible();
  await act(async () => {
    view.rerender(<WorkspaceUsage context={{ ...context, revision: revision + 1, usageConnecting: false }} />);
  });
  expect(request).toHaveBeenCalledTimes(2);
});

it("初次加载有骨架，缺失任务数和只有订阅等价或未知费用时不伪造零", async () => {
  let release!: (value: UsageSummaryReport) => void;
  const { container } = openUsage(() => new Promise(resolve => { release = resolve; }));
  expect(container.querySelector('.read-skeleton[data-kind="usage"]')).not.toBeNull();
  await act(async () => release({
    ...report, totals: { ...totals, actual_costs: 0, estimated_costs: 0, completed_tasks: undefined },
  }));
  const info = await summary();
  expect(info.getAllByText("暂不可用")).toHaveLength(2);
  expect(info.queryByText(/\$|1,234|部分费用/)).toBeNull();
});

const adjustment = { applied: 2, actual_usd: 0, estimated_usd: 0, subscription_usd: 0, partial: 0, conflicts: 0 };
it.each<[string, Partial<UsageTotals>, string, boolean]>([
  ["估算费用", { actual_costs: 0 }, "$0.03", true],
  ["费用", { actual_usd: 0, estimated_costs: 0, unknown_costs: 0 }, "$0.00", false],
  ["费用", { actual_usd: 0, estimated_costs: 0 }, "暂不可用", true],
  ["费用", { actual_usd: 0.0000000003, estimated_costs: 0, unknown_costs: 0 }, "< $0.00000001", false],
  ["费用", { estimated_costs: 0, turn_costs: { ...adjustment, covered_calls: 3 } }, "$0.08", false],
  ["费用", { estimated_costs: 0, unknown_costs: 0, turn_costs: { ...adjustment, conflicts: 1 } }, "$0.08", true],
  ["费用", { estimated_costs: 0, unknown_costs: 0, turn_costs: { ...adjustment, partial: 1 } }, "$0.08", true],
])("区分%s、已确认零额、微小金额和部分覆盖 %#", async (label, patch, amount, partial) => {
  openUsage(async () => ({ ...report, totals: { ...totals, ...patch, completed_tasks: 0 } }));
  const info = await summary();
  expect(info.getByText(label).nextElementSibling?.textContent).toBe(amount);
  expect(!!info.queryByText("部分费用待确认")).toBe(partial);
  expect(info.getByText("完成任务").nextElementSibling?.textContent).toBe("0");
});

it("点选分类更新汇总和趋势，树图保留全部分类、原面积、选中与焦点，空模型也能取消", async () => {
  setLink("");
  const { queries } = openUsage(async query => {
    const selected = models.find(row => row.id === query.get("model"));
    return selected ? { ...report, totals: selected, days: [{ ...selected, date: "2026-12-03" }] } : report;
  });
  await summary();
  const first = tile(/local/);
  expect(first.textContent).toBe(model + "63%");
  act(() => first.focus());
  expect(screen.getByRole("tooltip")).toHaveTextContent("1,250");
  expect(queries).toHaveLength(1);
  fireEvent.keyDown(first, { key: "Enter" });
  expect((await summary()).getByText("1.25K")).toBeVisible();
  expect(screen.getByRole("button", { name: /1,250 Token/ })).toBeVisible();
  expect(tile(/local/)).toBe(first);
  expect(first).toHaveFocus();
  expect(first).toHaveAttribute("aria-selected", "true");
  expect(chart().getAllByRole("option")).toHaveLength(2);
  expect(first.textContent).toContain("63%");
  expect(queries[1].get("model")).toBe(model);
  fireEvent.keyDown(first, { key: "End" });
  fireEvent.keyDown(tile(/未报告模型/), { key: " " });
  expect((await summary()).getByText("750")).toBeVisible();
  expect(queries[2].get("model")).toBe("");
  expect(location.hash).toContain("model=");
  fireEvent.click(tile(/未报告模型/));
  await summary();
  expect(queries[3].has("model")).toBe(false);
  expect(location.hash).not.toContain("model=");
});

it("Agent 分组按稳定身份消歧，未归属不丢失，切换账号和分组清除选择", async () => {
  setLink("&account=host%3Adev&model=" + encodeURIComponent(model));
  const { queries } = openUsage(async query => query.get("summary") === "agent" ? { ...report, rankings: { account, agent: agents } } : report);
  await summary();
  expect(screen.getByRole("combobox", { name: "账号" })).toHaveDisplayValue("开发组");
  press("按 Agent");
  await summary();
  expect(queries[1].get("account_id")).toBe("host:dev");
  expect(queries[1].has("model")).toBe(false);
  expect(tile(/小雨 · 设计/)).toHaveAccessibleName(/55%/);
  expect(tile(/小雨 · 结算 · 项目组/)).toHaveAccessibleName(/35%/);
  expect(tile(/未归属/)).toHaveAccessibleName(/10%/);
  expect(chart().queryByText(/bot:|member:/)).toBeNull();
  fireEvent.click(tile(/小雨 · 设计/));
  await summary();
  expect(queries[2].get("agent_id")).toBe("bot:private");
  expect(location.hash).toContain("agent=bot%3Aprivate");
  fireEvent.change(screen.getByLabelText("账号"), { target: { value: "" } });
  await summary();
  expect(queries[3].has("account_id")).toBe(false);
  expect(queries[3].has("agent_id")).toBe(false);
});

it("日期、账号、成员、含特殊字符的模型在历史链接和 popstate 中还原", async () => {
  const initial = "&from=2024-02-28&to=2024-03-01&account_id=host%3Adev&member_id=m7&model=" + encodeURIComponent(model);
  setLink(initial);
  const { queries } = openUsage(async () => ({ ...report, rankings: { ...report.rankings, member: [share("m7", "小月", 2000)] } }));
  await summary();
  expect(screen.getByText("2024-02-28 至 2024-03-01")).toBeVisible();
  expect(screen.getByRole("button", { name: "清除成员筛选 小月" })).toBeVisible();
  expect(Object.fromEntries(queries[0])).toMatchObject({ from: "2024-02-28", to: "2024-03-01", account_id: "host:dev", member_id: "m7", model });
  press("近 30 天");
  await summary();
  expect(queries[1].get("from")).toBe(localDay(-29));
  expect(queries[1].get("model")).toBe(model);
  press("本月");
  await summary();
  expect(queries.at(-1)?.get("from")).toBe(localDay().slice(0, 8) + "01");
  restore(initial);
  await summary();
  expect(Object.fromEntries(queries.at(-1)!)).toEqual(Object.fromEntries(queries[0]));
  press("清除筛选");
  await summary();
  expect(screen.getByRole("button", { name: "按模型" })).toHaveFocus();
  expect(queries.at(-1)?.has("model")).toBe(false);
});

it.each(["&from=2026-02-30&to=2026-12-03", "&project=hidden&channel=hidden", "&session=hidden&task=hidden", "&account=a&account=b", "&rank=channel"])(
  "失效链接 %s 在用户清除前不扩大统计范围，也不展示内部标识", async link => {
    setLink(link);
    const { queries } = openUsage();
    expect(screen.getByRole("alert")).toHaveTextContent("已失效");
    expect(screen.queryByText(/hidden/)).toBeNull();
    expect(queries).toHaveLength(0);
    press("清除失效条件");
    await summary();
    expect(queries).toHaveLength(1);
    expect(location.hash).not.toContain("hidden");
  },
);

it("极小项可读，零值不占面积，空态保留分组切换", async () => {
  openUsage(async query => ({ ...report, rankings: {
    account, model: [share("a", "大项", 1000000000), share("b", "微量", 1), share("c", "无消耗", 0)], agent: query.has("summary") ? [] : agents,
  } }));
  await summary();
  expect(chart().getAllByRole("option")).toHaveLength(2);
  expect(chart().getByText("另有 1 项无消耗")).toBeVisible();
  act(() => tile(/大项/).focus());
  fireEvent.keyDown(tile(/大项/), { key: "ArrowRight" });
  expect(screen.getByRole("tooltip")).toHaveTextContent("微量Token1占比<1%");
  press("按 Agent");
  await summary();
  expect(chart().queryByRole("listbox")).toBeNull();
  expect(chart().getByText("当前范围没有 Token 消耗。")).toBeVisible();
  expect(chart().getByRole("button", { name: "按模型" })).toBeVisible();
});

it("快速切换忽略迟到请求，刷新失败保留同范围结果，拒绝访问后立即撤去结果", async () => {
  let release!: (report: UsageSummaryReport) => void;
  const load = vi.fn().mockReturnValueOnce(new Promise(resolve => { release = resolve; })).mockResolvedValueOnce(report)
    .mockRejectedValueOnce({ status: 503 }).mockRejectedValueOnce({ status: 403, problem: { message: "sensitive" } });
  const { refresh } = openUsage(load);
  press("近 30 天");
  await summary();
  await act(async () => release({ ...report, totals: { ...totals, input: 1000000 } }));
  expect((await summary()).getByText("2K")).toBeVisible();
  refresh();
  await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent("显示上次结果"));
  expect((await summary()).getByText("2K")).toBeVisible();
  refresh(2);
  await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent("没有权限查看用量"));
  expect(screen.queryByText("2K")).toBeNull();
  expect(screen.queryByText(/开发组|sensitive|local/)).toBeNull();
  expect(screen.queryByRole("listbox")).toBeNull();
});

it("点击已选预设重试失败请求", async () => {
  const load = vi.fn().mockRejectedValueOnce(new Error("offline")).mockResolvedValueOnce(report);
  openUsage(load);
  await screen.findByRole("button", { name: "重新读取用量" });
  press("近 7 天");
  await summary();
  expect(load).toHaveBeenCalledTimes(2);
});

it("英文统计使用统一 Token 格式，保留费用精度", async () => {
  await setLocale("en-US");
  try {
    openUsage();
    const info = within(await screen.findByRole("group", { name: "Total usage" }));
    expect(info.getByText("2K")).toHaveAccessibleDescription("2,000 Token");
    expect(info.getByText("$0.08")).toBeVisible();
    expect(screen.getByRole("button", { name: "By agent" })).toBeVisible();
  } finally {
    await setLocale("zh-CN");
  }
});

it("同名模型按服务商分别筛选，旧链接保留同名模型合计，切换日期清除失效分类", async () => {
  setLink("&from=2026-12-01&to=2026-12-07&model=atlas");
  const rows = [
    share("origin/atlas", "atlas", 1200, { model: "atlas", provider_id: "origin", provider_name: "北方" }),
    share("vendor/atlas", "atlas", 800, { model: "atlas", provider_id: "vendor", provider_name: "南方" }),
  ];
  const { queries } = openUsage(async params => ({
    ...report, rankings: { account, model: params.get("from") === localDay(-29) ? [rows[0]] : rows },
  }));
  await summary();
  expect(queries[0].has("provider_id")).toBe(false);
  expect(screen.getByText("已筛选 atlas")).toBeVisible();
  fireEvent.click(tile(/南方/));
  await summary();
  expect(Object.fromEntries(queries[1])).toMatchObject({ model: "atlas", provider_id: "vendor" });
  expect(location.hash).toContain("provider=vendor");
  expect(tile(/南方/)).toHaveAttribute("aria-selected", "true");
  expect(tile(/北方/)).toHaveAttribute("aria-selected", "false");
  press("近 30 天");
  await screen.findByText(/已清除该分类筛选/);
  await summary();
  expect(queries.at(-1)?.has("provider_id")).toBe(false);
  expect(queries.at(-1)?.has("model")).toBe(false);
  expect(location.hash).not.toContain("model=");
  expect(tile(/北方/)).toHaveAccessibleName(/100%/);
});

it("不完整回执保留下限，缺报日期不绘成已知为零的柱", async () => {
  const incomplete = { ...totals, incomplete: true, estimated_costs: 0, unknown_costs: 0 };
  const missing = { ...incomplete, input: 0, output: 0, cache_read: 0, cache_write: 0 };
  openUsage(async () => ({
    ...report, totals: incomplete, days: [{ ...missing, date: "2026-12-02" }, { ...incomplete, date: "2026-12-03" }],
  }));
  const info = await summary();
  expect(info.getByText("≥ 2K")).toHaveAccessibleDescription("至少 2,000 Token");
  expect(info.getByText("部分费用待确认")).toBeVisible();
  const gap = screen.getByRole("button", { name: "2026-12-02，暂不可用" });
  expect(gap.querySelector(".ui-chart-bar")).toBeNull();
  fireEvent.focus(gap);
  expect(screen.getByRole("region", { name: "每日用量" })).toHaveTextContent("暂不可用");
  expect(screen.queryByText("0 Token")).toBeNull();
  expect(screen.getByRole("button", { name: "2026-12-03，≥ 2,000 Token" })).toBeVisible();
  expect(screen.getByText("仅含 1 天记录")).toBeVisible();
});

it("切换日期、账号和分组时保留整份结果与对应筛选，迟到回包不能覆盖最后一次选择", async () => {
  setLink("");
  const pending: Array<(value: UsageSummaryReport) => void> = [];
  const { container, queries } = openUsage(() => new Promise(resolve => pending.push(resolve)));
  await act(async () => pending.shift()!(report));
  const metrics = screen.getByRole("group", { name: "累计用量" });
  const trend = screen.getByRole("region", { name: "每日用量" });
  const tree = chart().getByRole("listbox");
  const accountField = screen.getByRole("combobox", { name: "账号" });
  press("近 30 天");
  fireEvent.change(accountField, { target: { value: "host:dev" } });
  press("按 Agent");
  expect(queries).toHaveLength(4);
  expect(Object.fromEntries(queries[3])).toMatchObject({ from: localDay(-29), account_id: "host:dev", summary: "agent" });
  expect(container.querySelector(".read-skeleton")).toBeNull();
  expect(screen.getByRole("button", { name: "近 7 天" })).toHaveAttribute("aria-pressed", "true");
  expect(accountField).toHaveDisplayValue("开发组");
  expect(screen.getByRole("button", { name: "按模型" })).toHaveAttribute("aria-pressed", "true");
  expect(screen.getByRole("status")).toHaveTextContent("当前显示 全部账号，正在刷新");
  expect(metrics).toHaveTextContent("2K");
  expect(trend).toBeVisible();
  expect(tree).toHaveAccessibleName("模型 Token 占比");
  expect(tile(/local/)).toBeVisible();
  await act(async () => pending[2]({ ...report, totals: agents[0], rankings: { account, agent: agents } }));
  await act(async () => { pending[0](report); pending[1](report); });
  expect(metrics).toHaveTextContent("1.1K");
  expect(trend).toBeVisible();
  expect(tree).toHaveAccessibleName("Agent Token 占比");
  expect(screen.getByRole("button", { name: "近 30 天" })).toHaveAttribute("aria-pressed", "true");
  expect(accountField).toHaveDisplayValue("开发组");
  expect(screen.queryByText("正在刷新用量…")).toBeNull();
});

it.each([401, 403])("重新读取和还原历史时保持页面，权限响应 %i 立即清除旧结果和账号", async status => {
  setLink("");
  const load = vi.fn().mockResolvedValueOnce(report).mockReturnValueOnce(new Promise(() => {}))
    .mockRejectedValueOnce({ status, problem: { message: "sensitive" } }).mockReturnValueOnce(new Promise(() => {}));
  const { refresh } = openUsage(load);
  const metrics = await screen.findByRole("group", { name: "累计用量" });
  const target = tile(/local/);
  refresh();
  expect(screen.getByRole("status")).toHaveTextContent("正在刷新用量");
  expect(metrics).toBeVisible();
  expect(target).toBeVisible();
  restore("&rank=agent");
  expect(metrics).toBeVisible();
  expect(target).toBeVisible();
  await screen.findByText("没有权限查看用量。");
  expect(screen.queryByText(/开发组|sensitive|local|2K/)).toBeNull();
  expect(metrics).not.toBeInTheDocument();
  expect(target).not.toBeInTheDocument();
  press("近 30 天");
  expect(screen.queryByText(/开发组|sensitive|local|2K/)).toBeNull();
});

it("跨范围刷新失败显示对应旧条件，重试仍请求目标范围，失效链接清除原结果", async () => {
  setLink("");
  const load = vi.fn().mockResolvedValueOnce(report).mockRejectedValueOnce({ status: 503 })
    .mockResolvedValueOnce({ ...report, rankings: { account, agent: agents } }).mockReturnValueOnce(new Promise(() => {}));
  const { queries } = openUsage(load);
  const tree = await screen.findByRole("listbox");
  press("按 Agent");
  expect(await screen.findByRole("alert")).toHaveTextContent("显示上次结果");
  expect(tree).toHaveAccessibleName("模型 Token 占比");
  expect(screen.getByRole("button", { name: "按模型" })).toHaveAttribute("aria-pressed", "true");
  press("重新读取用量");
  await screen.findByRole("option", { name: /小雨 · 设计/ });
  expect(queries.map(query => query.get("summary"))).toEqual(["model", "agent", "agent"]);
  expect(tree).toHaveAccessibleName("Agent Token 占比");
  restore("&rank=invalid");
  expect(tree).not.toBeInTheDocument();
  press("清除失效条件");
  expect(screen.queryByText(/开发组|小雨|2K/)).toBeNull();
});

it("在日期和账号尚未返回时点选色块沿用新条件，切换分组时旧色块不能写入新维度", async () => {
  setLink("");
  const load = vi.fn().mockResolvedValueOnce(report).mockReturnValue(new Promise(() => {}));
  const { queries } = openUsage(load);
  await summary();
  const target = tile(/local/);
  press("近 30 天");
  fireEvent.change(screen.getByLabelText("账号"), { target: { value: "host:dev" } });
  fireEvent.click(target);
  expect(Object.fromEntries(queries.at(-1)!)).toMatchObject({ from: localDay(-29), account_id: "host:dev", model });
  fireEvent.click(target);
  expect(queries.at(-1)?.has("model")).toBe(false);
  expect(location.hash).not.toContain("model=");
  const groupButton = screen.getByRole("button", { name: "按 Agent" });
  act(() => groupButton.focus());
  fireEvent.click(groupButton);
  const pending = queries.at(-1)!;
  expect(target.closest("[inert]")).not.toBeNull();
  fireEvent.keyDown(target, { key: "Enter" });
  expect(groupButton).toHaveFocus();
  expect(queries.at(-1)).toBe(pending);
  expect(Object.fromEntries(pending)).toMatchObject({ from: localDay(-29), account_id: "host:dev", summary: "agent" });
  expect(pending.has("model") || pending.has("agent_id")).toBe(false);
  fireEvent.change(screen.getByLabelText("账号"), { target: { value: "" } });
  expect(queries.at(-1)?.has("account_id")).toBe(false);
  expect(queries.at(-1)?.get("summary")).toBe("agent");
});

it("日期切换时等待清除分类后的结果再提示，二次读取失败期间保留旧筛选", async () => {
  setLink("&model=" + encodeURIComponent(model));
  const load = vi.fn().mockResolvedValueOnce(report).mockResolvedValueOnce({ ...report, rankings: { account, model: [] } })
    .mockRejectedValueOnce({ status: 503 }).mockResolvedValueOnce({ ...report, rankings: { account, model: [] } });
  openUsage(load);
  await summary();
  press("近 30 天");
  await screen.findByRole("alert");
  expect(screen.queryByText(/已清除该分类筛选/)).toBeNull();
  expect(tile(/local/)).toHaveAttribute("aria-selected", "true");
  press("重新读取用量");
  expect(await screen.findByText(/已清除该分类筛选/)).toBeVisible();
  expect(chart().queryByRole("option")).toBeNull();
});
