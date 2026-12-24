import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { stubDialogMethods } from "../../test/dialog";
import OperationsPanel from "../operations";
import type { ApiRequest } from "../operations/shared";
import type { TraceRun, RunTrace, TraceStats } from "./models";

stubDialogMethods();

const root = "/api/v1/me/agent-runs";
const at = (second: number) => new Date(Date.UTC(2026, 11, 13, 9, 0, second)).toISOString();
const scope = { project_id: "project", channel_id: "channel", task_id: "task" };
const receipt = {
  state: "succeeded", finished_at: at(10),
  first_call_usage: { input_tokens: 500, output_tokens: 20, cache_read_tokens: 7 },
  usage_calls: [{ model: "私有回执", time: at(3) }],
  accounting: { cost: { basis: "provider_reported", amount: "127", currency: "USD" } },
  phases: [{ sequence: 1, phase: "thinking", started_at: at(1), finished_at: at(4) }],
};
const item = { ...scope, id: "turn", member_id: "worker", member_name: "分析成员", trust: "trusted_local", state: "succeeded" as const, created_at: at(0) };
const stats: TraceStats = {
  usage: { input: 10, output: 6, cache_read: 20, cache_write: 2, calls: 2, aggregates: 0, unknown_costs: 1, unknown_cache_writes: 0,
    actual_costs: 1, estimated_costs: 0, subscription_costs: 0, actual_usd: 0, estimated_usd: 0, subscription_usd: 0 },
  tool_calls: 0, failed_tools: 0, failed_runs: 0, elapsed_ms: 10000, incomplete_usage_runs: 0, incomplete_tool_runs: 0,
};
const sample: TraceRun = {
  ...item, stats, finished_at: at(10),
  usage_calls: [
    { time: at(2), model: "provider/atlas", input: 1, output: 4, cache_read: 2, cache_write: 1, cost_basis: "actual", cost_usd: 0 },
    { time: at(4), model: "https://invalid.test/内部", input: 9, output: 2, cache_read: 18, cache_write: 1, cost_basis: "unknown" },
  ],
};
const graph: RunTrace = { ...scope, run_id: "turn", runs: [sample], links: [], stats };

async function open(read: () => Promise<RunTrace>, detail: object = receipt) {
  const request = vi.fn(async (path: string) => {
    if (path === root + "/turn/trace") return read();
    if (path === root + "/turn") return { ...item, receipt: detail, public_explanation: "拟调查预算" };
    return { items: [item] };
  });
  const view = (revision: number) => <OperationsPanel section="runs" revision={revision} members={[]} request={request as ApiRequest} />;
  const { rerender } = render(view(0));
  fireEvent.click(await screen.findByRole("button", { name: /已完成/ }));
  const section = within(await screen.findByRole("region", { name: "运行详情" }));
  await section.findByText("拟调查预算");
  return { section, refresh: (revision: number) => rerender(view(revision)), request };
}

it.each([true, false])("成员直达只有模型点的运行，按所选轮次核实可用时刻 %s", async valid => {
  const request = vi.fn(async (path: string) => {
    if (path === root + "/turn/trace") return { ...graph, runs: [{ ...sample,
      usage_calls: sample.usage_calls!.map(call => valid ? call : { ...call, time: "invalid" }) }] };
    if (path === root + "/turn") return { ...item, receipt: { ...receipt, phases: [], tools: [] } };
    return { items: [item] };
  });
  await act(async () => render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest}
    focusedRun={{ id: item.id, member: item.member_id, name: item.member_name, target: "timeline" }} />));
  const timeline = await screen.findByRole("heading", { name: "运行时间线" });
  if (valid) {
    await act(() => vi.dynamicImportSettled());
    const dialog = await screen.findByRole("dialog", { name: "追踪" });
    expect(within(dialog).getByText("模型调用").nextElementSibling).toHaveTextContent("2");
    fireEvent.click(within(dialog).getByRole("button", { name: "关闭追踪" }));
  } else {
    expect(await screen.findByRole("button", { name: "查看追踪" })).toBeVisible();
  }
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(timeline).toHaveFocus();
  expect(request.mock.calls.filter(([path]) => path.endsWith("/trace"))).toHaveLength(1);
});

it("只有一轮且详情没有成员名时，仍显示清单与追踪中一致的姓名", async () => {
  const request = vi.fn(async (path: string) => {
    if (path === root + "/turn/trace") return graph;
    if (path === root + "/turn") return { ...item, member_name: undefined, receipt };
    return { items: [item] };
  });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: /已完成/ }));
  const trigger = await screen.findByRole("button", { name: "查看追踪" });
  await act(async () => { fireEvent.click(trigger); });
  await act(() => vi.dynamicImportSettled());
  const dialog = within(await screen.findByRole("dialog", { name: "追踪" }));
  expect(dialog.queryByLabelText("切换追踪轮次")).toBeNull();
  expect(dialog.getByText(item.member_name)).toBeVisible();
  expect(dialog.queryByText("成员不可见")).toBeNull();
});

it("只在核对当前轮后显示模型点，零费用与未知分列，搜索和回放不重读", async () => {
  const other = { ...sample, id: "other", member_id: "peer", stats: { ...stats, usage: { ...stats.usage, input: 777 } } };
  const { request, section } = await open(async () => ({ ...graph, runs: [other, sample] }), { ...receipt, accepted_at: at(3), phases: [] });
  fireEvent.click(await section.findByRole("button", { name: "查看追踪" }));
  const dialog = await screen.findByRole("dialog", { name: "追踪" });
  const trace = within(dialog);
  expect(dialog).not.toHaveTextContent(/内部|invalid|私有回执|127|拟调查预算|777/);
  expect(trace.getByText("Token").nextElementSibling).toHaveTextContent("38");
  expect(trace.getByText("费用").nextElementSibling).toHaveTextContent("实报 $0.00");
  expect(trace.getByText("未知 1 条")).toBeVisible();
  expect(trace.getByText("模型调用").nextElementSibling).toHaveTextContent("2");
  expect(trace.getByRole("button", { name: /模型调用.*provider\/atlas、未知模型.*2 次/ })).toBeVisible();
  expect(trace.getByRole("button", { name: "最慢步骤" })).toBeDisabled();
  const lead = trace.getByRole("button", { name: /首条记录前/ });
  expect(lead).toHaveTextContent("2 秒");
  fireEvent.click(lead);
  expect(trace.queryByText("接收至首条记录")).toBeNull();
  fireEvent.change(trace.getByRole("searchbox"), { target: { value: "ATLAS" } });
  expect(trace.getAllByRole("listitem")).toHaveLength(1);
  fireEvent.click(trace.getByRole("button", { name: /atlas/ }));
  const info = within(trace.getByLabelText("步骤详情"));
  expect(info.getByText("记录时间")).toBeVisible();
  expect(info.queryByText("开始时间")).toBeNull();
  expect(info.getByText("缓存写入").nextElementSibling).toHaveTextContent("1");
  expect(info.getByText("实报 $0.00")).toBeVisible();
  fireEvent.change(trace.getByRole("slider"), { target: { value: "2000" } });
  expect(request.mock.calls.filter(([url]) => url.endsWith("/trace"))).toHaveLength(1);
});

it("单点缺少时刻仍保留可核实的用量，未拆分的缓存写入与零分开", async () => {
  const usage_calls = [{ ...sample.usage_calls![0], time: "", input: 11, output: 0, cache_read: -1, cache_write: 0, cache_write_unknown: true }];
  const { section } = await open(async () => ({ ...graph, runs: [{ ...sample, usage_calls }] }));
  const trigger = await section.findByRole("button", { name: "查看追踪" });
  await act(async () => { fireEvent.click(trigger); });
  await act(() => vi.dynamicImportSettled());
  const trace = within(await screen.findByRole("dialog", { name: "追踪" }));
  fireEvent.click(trace.getByRole("button", { name: /模型调用 1.*atlas/ }));
  const detail = trace.getByLabelText("步骤详情");
  expect(detail).toHaveAccessibleDescription(/模型调用 1.*provider\/atlas/);
  expect(detail).not.toHaveTextContent(/开始时间|结束时间|记录时间/);
  const point = within(detail);
  expect(point.getByText("输入").nextElementSibling).toHaveTextContent("11");
  expect(point.getByText("输出").nextElementSibling).toHaveTextContent(/^0$/);
  expect(point.getByText("缓存读取").nextElementSibling).toHaveTextContent("未知");
  expect(point.getByText("缓存写入").nextElementSibling).toHaveTextContent("未知（已计入输入）");
  expect(point.getByText("费用").nextElementSibling).toHaveTextContent("实报 $0.00");
});

it("费用合计不显示浮点尾数，极小的订阅等价费用与零可区分", async () => {
  const usage = { ...stats.usage, actual_costs: 0, estimated_costs: 2, estimated_usd: 0.004 + 0.005,
    subscription_costs: 1, subscription_usd: 0.000000001, unknown_costs: 0, calls: 3 };
  const { section } = await open(async () => ({ ...graph, runs: [{ ...sample, stats: { ...stats, usage } }] }));
  fireEvent.click(section.getByRole("button", { name: "查看追踪" }));
  const trace = within(await screen.findByRole("dialog"));
  expect(trace.getByText("估算 $0.009")).toBeVisible();
  expect(trace.getByText("订阅等价 < $0.00000001")).toBeVisible();
});

it("追踪展示整轮差额的来源，保留总额与未计价的模型点", async () => {
  const turn_costs = { applied: 1, actual_usd: 0.375, estimated_usd: 0, subscription_usd: 0, partial: 0, conflicts: 0 };
  const usage = { ...stats.usage, actual_usd: 0.375, turn_costs };
  const { section } = await open(async () => ({ ...graph, runs: [{ ...sample, stats: { ...stats, usage } }] }));
  fireEvent.click(section.getByRole("button", { name: "查看追踪" }));
  const trace = within(await screen.findByRole("dialog"));
  expect(trace.getByText("实报 $0.375")).toBeVisible();
  expect(trace.getByText("已计入 1 轮差额（实际 $0.375），未拆分到单次调用。")).toBeVisible();
  fireEvent.click(trace.getByRole("button", { name: /模型调用.*2 次/ }));
  fireEvent.click(trace.getByRole("button", { name: /模型调用 2.*未知模型/ }));
  expect(within(trace.getByLabelText("步骤详情")).getByText("费用").nextElementSibling).toHaveTextContent("未知");
});

it("整轮用量不生成调用点或推断模型调用，读写未知时保留真实输入", async () => {
  const usage = { ...stats.usage, calls: 0, aggregates: 1, unknown_costs: 0, actual_costs: 0, estimated_costs: 1, estimated_usd: 0.0007, cache_write: 0, unknown_cache_writes: 1 };
  const { section, request } = await open(async () => ({ ...graph, runs: [{ ...sample, model: "vendor/model", usage_calls: undefined,
    stats: { ...stats, usage } }] }));
  expect(request.mock.calls.some(([url]) => url.endsWith("/trace"))).toBe(false);
  fireEvent.click(section.getByRole("button", { name: "查看追踪" }));
  const trace = within(await screen.findByRole("dialog"));
  expect(trace.getByText(/vendor\/model.*整轮/)).toBeVisible();
  expect(trace.queryByRole("button", { name: "用量构成" })).toBeNull();
  expect(trace.queryByText(/未拆分的缓存写入/)).toBeNull();
  const metrics = within(trace.getByLabelText("本轮用量"));
  expect(metrics.getByText("模型调用").nextElementSibling).toHaveTextContent("未知");
  expect(metrics.getByText("Token").nextElementSibling).toHaveTextContent("36");
  expect(metrics.getByText("缓存读取").nextElementSibling).toHaveTextContent("20");
  expect(metrics.getByText("费用").nextElementSibling).toHaveTextContent("估算 $0.0007");
  expect(trace.getAllByRole("listitem")).toHaveLength(1);
  fireEvent.click(trace.getByRole("button", { name: "最慢步骤" }));
  expect(trace.getByRole("button", { name: /模型思考/ })).toHaveFocus();
});

it("截断时仍使用本轮全部统计，未执行的工具不纳入实际调用", async () => {
  const entry = { ...sample, usage_calls_cropped: true, usage_calls: sample.usage_calls!.slice(0, 1),
    stats: { ...stats, tool_calls: 1, failed_tools: 1, incomplete_tool_runs: 1, usage: { ...stats.usage, calls: 531, estimated_costs: 529 } } };
  const { section } = await open(async () => ({ ...graph, runs: [entry] }),
    { ...receipt, tools: [{ index: 1, kind: "read", state: "failed" }, { index: 2, kind: "read", state: "pending" }] });
  fireEvent.click(section.getByRole("button", { name: "查看追踪" }));
  const trace = within(await screen.findByRole("dialog"));
  expect(trace.getByText(/逐次明细已截断/)).toBeVisible();
  expect(trace.getByText(/记录不完整/)).toBeVisible();
  const usage = within(trace.getByLabelText("本轮用量"));
  expect(usage.getByText("模型调用").nextElementSibling).toHaveTextContent("531");
  expect(usage.getByText("费用").nextElementSibling).toHaveTextContent("估算 $0.00");
  expect(usage.getByText("工具调用").nextElementSibling).toHaveTextContent("≥ 1");
  expect(usage.getByText("失败").nextElementSibling).toHaveTextContent("≥ 1");
  expect(usage.getByText("失败").nextElementSibling).toHaveAccessibleName("至少 1 项");
  expect(usage.getByText("失败").nextElementSibling).toHaveAttribute("data-tone", "danger");
});

it("未提供任何用量时不把首调和计划当成调用明细", async () => {
  const usage = { ...stats.usage, calls: 0, actual_costs: 0, unknown_costs: 0 };
  const { section } = await open(async () => ({ ...graph, runs: [{ ...sample, usage_calls: undefined,
    stats: { ...stats, usage, incomplete_usage_runs: 1 } }] }));
  fireEvent.click(section.getByRole("button", { name: "查看追踪" }));
  const trace = within(await screen.findByRole("dialog"));
  expect(trace.queryByRole("button", { name: "用量构成" })).toBeNull();
  const metrics = within(trace.getByLabelText("本轮用量"));
  for (const label of ["费用", "Token", "缓存读取", "模型调用"]) {
    expect(metrics.getByText(label).nextElementSibling).toHaveTextContent("未知");
  }
  expect(trace.queryByText(/拟调查预算/)).toBeNull();
});

it.each([
  { project_id: "other" }, { channel_id: "other" }, { task_id: "other" }, { run_id: "other" },
  { runs: [{ ...sample, member_id: "other" }] }, { runs: [{ ...sample, task_id: "other" }] },
])("不展示与原运行不匹配的追踪 %j", async mismatch => {
  const { section } = await open(async () => ({ ...graph, ...mismatch }));
  fireEvent.click(section.getByRole("button", { name: "查看追踪" }));
  expect(await section.findByRole("alert")).toHaveTextContent("无法核对");
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(screen.queryByText(/atlas/)).toBeNull();
});

it("撤权刷新时立即隐去旧记录，并忽略上轮迟到的成功响应", async () => {
  let finish!: (result: RunTrace) => void;
  const pending = new Promise<RunTrace>(resolve => { finish = resolve; });
  const read = vi.fn().mockResolvedValueOnce(graph).mockReturnValueOnce(pending).mockRejectedValueOnce({ status: 404 });
  const { section, refresh } = await open(read);
  fireEvent.click(section.getByRole("button", { name: "查看追踪" }));
  expect(await screen.findByRole("dialog")).toHaveTextContent("provider/atlas");
  refresh(1);
  expect(screen.queryByRole("dialog")).toBeNull();
  await waitFor(() => expect(read).toHaveBeenCalledTimes(2));
  refresh(2);
  expect(await section.findByRole("alert")).toHaveTextContent("不可用");
  await act(async () => finish(graph));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(screen.queryByText(/atlas/)).toBeNull();
});

it("本轮概览单行直接展示核心指标与零失败，搜索不改统计", async () => {
  const { section, request } = await open(async () => graph);
  fireEvent.click(await section.findByRole("button", { name: "查看追踪" }));
  const trace = within(await screen.findByRole("dialog"));
  expect(trace.queryByRole("button", { name: "用量构成" })).toBeNull();
  expect(trace.queryByText("未记录失败")).toBeNull();
  expect(trace.queryByText("输入")).toBeNull();
  expect(trace.queryByText("输出")).toBeNull();
  expect(trace.queryByText("缓存写入")).toBeNull();
  const overview = within(trace.getByLabelText("本轮用量"));
  expect(overview.getByText("本轮耗时").nextElementSibling).toHaveTextContent("10 秒");
  expect(overview.getByText("费用").nextElementSibling).toHaveTextContent("实报 $0.00");
  expect(overview.getByText("Token").nextElementSibling).toHaveTextContent("38");
  expect(overview.getByText("缓存读取")).toBeVisible();
  expect(overview.getByText("缓存读取").nextElementSibling).toHaveTextContent("20");
  expect(overview.getByText("模型调用").nextElementSibling).toHaveTextContent("2");
  expect(overview.getByText("工具调用").nextElementSibling).toHaveTextContent("0");
  expect(overview.getByText("失败").nextElementSibling).toHaveTextContent("0");
  expect(overview.getByText("失败").nextElementSibling).not.toHaveAttribute("data-tone");
  fireEvent.change(trace.getByRole("searchbox"), { target: { value: "没有匹配的词" } });
  expect(overview.getByText("Token").nextElementSibling).toHaveTextContent("38");
  expect(overview.getByText("缓存读取").nextElementSibling).toHaveTextContent("20");
  expect(overview.getByText("失败").nextElementSibling).toHaveTextContent("0");
  expect(request.mock.calls.filter(([url]) => url.endsWith("/trace"))).toHaveLength(1);
});

it("缺报、调用下限、计价冲突和部分覆盖分别说明，未知失败不按零处理", async () => {
  const usage = { ...stats.usage, cache_write: 1, unknown_cache_writes: 1, subscription_costs: 1, subscription_usd: 0.000000001,
    turn_costs: { applied: 2, partial: 3, conflicts: 1, actual_usd: 0.01, estimated_usd: 0, subscription_usd: 0 } };
  const partial = { ...sample, stats: { ...stats, incomplete_usage_runs: 1, incomplete_tool_runs: 1, usage } };
  const { section } = await open(async () => ({ ...graph, runs: [partial] }));
  fireEvent.click(await section.findByRole("button", { name: "查看追踪" }));
  const trace = within(await screen.findByRole("dialog"));
  const metrics = within(trace.getByLabelText("本轮用量"));
  expect(trace.queryByRole("button", { name: "用量构成" })).toBeNull();
  expect(metrics.getByText("模型调用").nextElementSibling).toHaveAccessibleName("至少 2 次");
  expect(metrics.getByText("工具调用").nextElementSibling).toHaveTextContent("未知");
  expect(metrics.getByText("失败").nextElementSibling).toHaveTextContent("未知");
  expect(metrics.getByText("失败").nextElementSibling).not.toHaveAttribute("data-tone");
  expect(trace.queryByText("未记录失败")).toBeNull();
  expect(trace.queryByText(/未拆分的缓存写入/)).toBeNull();
  expect(trace.getByText(/用量缺报.*工具记录缺失/)).toBeVisible();
  expect(trace.getByText("实报 $0.00")).toBeVisible();
  expect(trace.getByText("订阅等价 < $0.00000001")).toBeVisible();
  expect(trace.getByText(/已计入 2 轮差额/)).toBeVisible();
  expect(trace.getByText(/3 轮仅部分覆盖/)).toBeVisible();
  expect(trace.getByText(/1 轮费用冲突/)).toBeVisible();
});

it("无效读数不计入总量，逐次截断或未知失败数不汇成零失败", async () => {
  const usage = { ...stats.usage, cache_read: -1, unknown_cache_writes: 1, cache_write: 0 };
  const part = { ...sample, stats: { ...stats, failed_tools: -1, usage }, usage_calls_cropped: true };
  const { section } = await open(async () => ({ ...graph, runs: [part] }));
  fireEvent.click(await section.findByRole("button", { name: "查看追踪" }));
  const trace = within(await screen.findByRole("dialog"));
  const metrics = within(trace.getByLabelText("本轮用量"));
  expect(trace.queryByRole("button", { name: "用量构成" })).toBeNull();
  expect(metrics.getByText("Token").nextElementSibling).toHaveTextContent("未知");
  expect(metrics.getByText("缓存读取").nextElementSibling).toHaveTextContent("未知");
  expect(metrics.getByText("失败").nextElementSibling).toHaveTextContent("未知");
  expect(metrics.getByText("失败").nextElementSibling).not.toHaveAttribute("data-tone");
  expect(metrics.getByText("模型调用").nextElementSibling).toHaveTextContent("2");
  expect(trace.getByText(/逐次明细已截断/)).toBeVisible();
  expect(trace.queryByText("未记录失败")).toBeNull();
});
