import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type { AgentRun } from "../../api/types";
import { TraceDialog } from "./TraceDialog";
import type { TraceStats } from "./models";
import { stubDialogMethods } from "../../test/dialog";
import OperationsPanel from "../operations";
import type { ApiRequest } from "../operations/shared";

stubDialogMethods();

const at = (second: number) => new Date(Date.UTC(2026, 1, 7, 6, 0, second)).toISOString();
const path = "/api/v1/me/agent-runs";
const scope = { project_id: "p", channel_id: "c", task_id: "t" };
const totals: TraceStats = {
  tool_calls: 0, failed_tools: 0, failed_runs: 0, incomplete_tool_runs: 0, incomplete_usage_runs: 0,
  usage: { input: 12, output: 6, cache_read: 8, cache_write: 3, calls: 0, aggregates: 1,
    actual_costs: 0, estimated_costs: 0, subscription_costs: 0, actual_usd: 0, estimated_usd: 0, subscription_usd: 0,
    unknown_costs: 1, unknown_cache_writes: 0 },
};
const anchor = {
  ...scope, id: "root", member_id: "m1", member_name: "小林", state: "succeeded", trust: "trusted_local",
  created_at: at(0), finished_at: at(6), stats: { ...totals, elapsed_ms: 6000, failed_runs: 0 },
};
const peer = { ...anchor, id: "peer", member_id: "m2", member_name: "复核", state: "failed", created_at: at(1), finished_at: at(5), stats: { ...totals, elapsed_ms: 4000, failed_runs: 1 } };
const continuation = { ...anchor, id: "back", created_at: at(7), finished_at: at(10), stats: { ...totals, elapsed_ms: 3000, failed_runs: 0 } };
const graph = {
  ...scope, run_id: anchor.id, runs: [anchor, peer, continuation], stats: { ...totals, elapsed_ms: 10000, failed_runs: 1 },
  links: [
    { kind: "delegation", source_id: "internal-task", from_run_id: "root", to_run_id: "peer", created_at: at(1), finished_at: at(4), state: "reported" },
    { kind: "report", source_id: "internal-report", from_run_id: "peer", to_run_id: "back", created_at: at(4), finished_at: at(7), state: "delivered" },
    { kind: "resume", source_id: "internal-back", from_run_id: "root", to_run_id: "back", created_at: at(6), finished_at: at(7), state: "claimed" },
  ],
};

function panel(trace: unknown, read: (id: string) => unknown = () => peer) {
  const request = vi.fn(async (url: string, options?: Parameters<ApiRequest>[1]) => {
    if (options?.method && options.method !== "GET") throw Error("回放只读");
    if (url === "/api/v1/me/session-logs") return { items: [anchor], next_cursor: "" };
    if (url === path + "/root") return anchor;
    if (url === path + "/root/trace") return trace;
    return read(url.slice(path.length + 1));
  });
  const props = { section: "runs" as const, members: [], request: request as ApiRequest };
  const view = render(<OperationsPanel {...props} revision={0} />);
  return { request, refresh: () => view.rerender(<OperationsPanel {...props} revision={1} />) };
}

async function openTrace() {
  fireEvent.click(await screen.findByRole("button", { name: /已完成/ }));
  fireEvent.click(await screen.findByRole("button", { name: "查看追踪" }));
  return within(await screen.findByRole("dialog", { name: "追踪" }));
}

it("变更跟随终态和选中轮次，日志与追踪复用摘要，忽略其他成员和迟到的变更", async () => {
  let finish!: (result: unknown) => void;
  const delayed = new Promise(resolve => { finish = resolve; });
  const file = { key: "note", path: "原稿.md", type: "add", additions: 1, deletions: 0 };
  const record = { ...scope, run_id: anchor.id, member_id: anchor.member_id, member_name: anchor.member_name, attempt_id: "",
    created_at: at(6), source: "native", run_state: anchor.state, files: [file] };
  const summary = /个文件有变更/;
  const reads: string[] = [];
  const request = async (url: string) => {
    if (url === "/api/v1/me/session-logs") return { items: [anchor] };
    if (url === path + "/root") return { ...anchor, has_changes: completed };
    if (url === path + "/root/trace") return graph;
    if (url === path + "/peer") return { ...peer, has_changes: true };
    if (url === path + "/back") return { ...continuation, has_changes: true };
    reads.push(url);
    const id = new URL(url, "http://localhost").searchParams.get("run_id");
    if (id === peer.id) return delayed;
    if (id === continuation.id) return { items: [
      { ...record, run_id: id, member_id: peer.member_id }, { ...record, run_id: id, channel_id: "other" },
      { ...record, run_id: id, task_id: "another" }, { ...record, run_id: id, attempt_id: "unknown" }, record,
      { ...record, run_id: id, files: [file, { ...file, key: "appendix", path: "附录.md" }] },
    ] };
    return { items: [record] };
  };
  let completed = false;
  const show = (revision: number) => <OperationsPanel section="runs" members={[]} revision={revision} request={request as ApiRequest} />;
  const view = render(show(0));
  fireEvent.click(await screen.findByRole("button", { name: /已完成/ }));
  await screen.findByRole("button", { name: "查看追踪" });
  expect(screen.queryByRole("button", { name: summary })).toBeNull();
  expect(reads).toEqual([]);
  completed = true;
  view.rerender(show(1));
  expect(await screen.findByRole("button", { name: summary })).toHaveTextContent("1 个文件");
  fireEvent.click(await screen.findByRole("button", { name: "查看追踪" }));
  const trace = within(await screen.findByRole("dialog", { name: "追踪" }));
  expect(trace.queryByRole("button", { name: summary })).toBeNull();
  const choice = trace.getByLabelText("切换追踪轮次");
  fireEvent.change(choice, { target: { value: anchor.id } });
  expect(trace.getByRole("button", { name: summary })).toHaveTextContent("1 个文件");
  fireEvent.change(choice, { target: { value: peer.id } });
  expect(await trace.findByLabelText("本轮用量")).toBeVisible();
  expect(choice).toHaveDisplayValue("复核 第 2 轮");
  expect(trace.getByText("本轮耗时").nextElementSibling).toHaveTextContent("4 秒");
  expect(trace.queryByRole("button", { name: summary })).toBeNull();
  fireEvent.change(choice, { target: { value: continuation.id } });
  expect(await trace.findByRole("button", { name: summary })).toHaveTextContent("2 个文件");
  await act(async () => finish({ items: [{ ...record, run_id: peer.id, member_id: peer.member_id }] }));
  expect(trace.getByRole("button", { name: summary })).toHaveTextContent("2 个文件");
  expect(reads).toEqual(["root", "peer", "back"].map(id => "/api/v1/projects/p/changes?channel_id=c&run_id=" + id));
  view.rerender(show(2));
  expect(screen.queryByRole("button", { name: summary })).toBeNull();
});

it("追踪进入本轮变更后暂停搜索快捷键，关闭子层回到原轮次", async () => {
  panel(graph, id => id === peer.id ? { ...peer, has_changes: true } : { items: [{
    ...scope, run_id: peer.id, member_id: peer.member_id, attempt_id: "", created_at: at(5), source: "native",
    files: [{ key: "image", path: "图片.png", type: "add", binary: true }],
  }] });
  const trace = await openTrace();
  const choice = trace.getByLabelText("切换追踪轮次");
  fireEvent.change(choice, { target: { value: peer.id } });
  const summary = await trace.findByRole("button", { name: /个文件有变更/ });
  fireEvent.click(summary);
  await act(() => vi.dynamicImportSettled());
  const changes = screen.getByRole("dialog", { name: "本次变更" });
  expect(screen.queryByRole("dialog", { name: "追踪" })).toBeNull();
  const close = within(changes).getByRole("button", { name: "关闭变更" });
  close.focus();
  expect(fireEvent.keyDown(close, { key: "f", ctrlKey: true })).toBe(true);
  expect(close).toHaveFocus();
  fireEvent(changes, new Event("cancel", { cancelable: true }));
  expect(screen.getByRole("dialog", { name: "追踪" })).toBeVisible();
  expect(summary).toHaveFocus();
  expect(choice).toHaveDisplayValue("复核 第 2 轮");
});

it("仅凭真实关联打开全程，耗时不叠加并行轮次，单击成员行直达该轮步骤", async () => {
  const { request } = panel(graph, () => ({ ...peer, receipt: {
    state: "failed", finished_at: at(5), text: "内部正文",
    tools: [{ index: 1, kind: "read", state: "failed", summary: "名单.csv", started_at: at(3), finished_at: at(5) }],
  } }));
  const trace = await openTrace();
  expect(trace.queryByRole("button", { name: "用量构成" })).toBeNull();
  for (const removed of ["阶段概览", "主要步骤", "全部记录", "最慢步骤", "定位错误", "下一处错误"]) {
    expect(trace.queryByText(removed)).toBeNull();
  }
  const usage = within(trace.getByLabelText("协作全程用量"));
  expect(usage.getByText("全程耗时").nextElementSibling).toHaveTextContent("10 秒");
  expect(usage.getByText("缓存读取").nextElementSibling).toHaveTextContent("8");
  expect(usage.getByText("失败").nextElementSibling).toHaveTextContent("1");
  expect(usage.getByText("失败").nextElementSibling).toHaveAttribute("data-tone", "danger");
  expect(usage.getByText("成员").nextElementSibling).toHaveTextContent("2");
  expect(trace.getByLabelText("切换追踪轮次")).toHaveDisplayValue("协作全程 已认领 3 轮");
  expect(trace.queryByText("已认领轮次")).toBeNull();
  expect(trace.getByRole("button", { name: /委派.*复核/ })).toHaveTextContent("3 秒");
  expect(trace.getByRole("button", { name: /交回.*小林/ })).toHaveTextContent("3 秒");
  expect(trace.getByRole("button", { name: /汇总续办/ })).toHaveTextContent("1 秒");
  expect(request.mock.calls.map(([url]) => url)).toEqual(["/api/v1/me/session-logs", path + "/root", path + "/root/trace"]);
  const search = trace.getByRole("searchbox");
  fireEvent.change(search, { target: { value: "复核" } });
  expect(trace.queryByText(/汇总续办/)).toBeNull();
  fireEvent.click(trace.getByRole("button", { name: /^复核.*失败/ }));
  expect(search).toHaveValue("");
  const step = await trace.findByText(/读取文件 名单\.csv/);
  expect(step.closest("li")).toHaveTextContent("2 秒");
  expect(screen.getByRole("dialog")).not.toHaveTextContent(/内部正文|internal-/);
  expect(trace.queryByLabelText("步骤详情")).toBeNull();
  expect(request.mock.calls.at(-1)?.[0]).toBe(path + "/peer");
  fireEvent.click(trace.getByRole("button", { name: "协作全程" }));
  const slider = trace.getByRole("slider");
  fireEvent.change(slider, { target: { value: "800" } });
  expect(slider).toHaveValue("800");
  expect(request.mock.calls).toHaveLength(4);
});

it("委派两端即使同名也能按完整姓名和轮次选择对应记录，且不显示冗余元数据", async () => {
  const name = "校对手册中的同名成员及项目交接记录".repeat(4);
  const { request } = panel({ ...graph, runs: graph.runs.map(run => ({ ...run, member_name: name })) });
  const trace = await openTrace();
  fireEvent.click(trace.getByRole("button", { name: /^委派/ }));
  const targets = within(trace.getByRole("group", { name: "查看本轮步骤" }));
  expect(trace.queryByText("来源")).toBeNull();
  expect(trace.queryByText("开始时间")).toBeNull();
  expect(trace.queryByText("结束时间")).toBeNull();
  expect(targets.getByRole("button", { name: name + " 第 1 轮" })).toBeVisible();
  fireEvent.click(targets.getByRole("button", { name: name + " 第 2 轮" }));
  await trace.findByLabelText("本轮用量");
  expect(trace.getByLabelText("切换追踪轮次")).toHaveValue(peer.id);
  expect(request.mock.calls.at(-1)?.[0]).toBe(path + "/peer");
});

it("区分未认领的重试、委派和已恢复轮次，不推算等待终点", async () => {
  panel({ ...graph, partial: true, links: [
    { kind: "retry", from_run_id: "root", source_id: "try", state: "pending", created_at: at(7) },
    { kind: "retry", from_run_id: "peer", to_run_id: "back", source_id: "try2", state: "claimed", created_at: at(5), finished_at: at(7) },
    { kind: "delegation", from_run_id: "root", source_id: "child", state: "active", created_at: at(2) },
    { kind: "question", from_run_id: "peer", source_id: "q", state: "open", created_at: at(3) },
    { kind: "discussion", from_run_id: "root", to_run_id: "back", source_id: "pass", state: "claimed", created_at: at(6), finished_at: at(7) },
  ] });
  const trace = await openTrace();
  expect(trace.getByText(/记录不完整/)).toBeVisible();
  expect(trace.getByText("全程耗时").nextElementSibling).toHaveTextContent("未知");
  expect(trace.getByLabelText("切换追踪轮次")).toHaveDisplayValue("协作全程 已认领 3 轮");
  expect(trace.queryByText("已认领轮次")).toBeNull();
  expect(trace.getByRole("button", { name: /等待回答.*待回答/ })).toHaveTextContent("耗时未知");
  expect(trace.getByRole("button", { name: /等待重试/ })).toHaveTextContent("耗时未知");
  expect(trace.getByRole("button", { name: /重试.*已认领/ })).toHaveTextContent("2 秒");
  expect(trace.getByRole("button", { name: /讨论接力/ })).toHaveTextContent("1 秒");
  expect(trace.getByRole("button", { name: /委派.*未见认领/ })).toHaveTextContent("耗时未知");
});

it("选择器承接范围和成员，搜索只筛步骤，无记录与无匹配分别提示", async () => {
  const { request } = panel(graph);
  const trace = await openTrace();
  const dialog = screen.getByRole("dialog", { name: "追踪" });
  const choice = trace.getByLabelText("切换追踪轮次");
  const input = trace.getByRole<HTMLInputElement>("searchbox", { name: "搜索步骤" });
  expect(trace.getAllByRole("listitem")).toHaveLength(6);
  expect(dialog.querySelector(".trace-toolbar")).toBeNull();
  expect(trace.getByRole("button", { name: "关闭追踪" })).not.toHaveAttribute("data-tip");
  fireEvent.change(input, { target: { value: "记录之外的步骤" } });
  expect(trace.getByText("匹配 0 / 6")).toBeVisible();
  await waitFor(() => expect(trace.getByText("没有匹配的步骤")).toBeVisible());
  expect(dialog).toHaveTextContent("没有匹配的步骤，清空搜索可查看全部。");
  expect(trace.queryByRole("alert")).toBeNull();
  expect(trace.getByText("全程耗时").nextElementSibling).toHaveTextContent("10 秒");
  choice.focus();
  fireEvent.keyDown(choice, { key: "f", ctrlKey: true, isComposing: true });
  expect(choice).toHaveFocus();
  fireEvent.keyDown(choice, { key: "f", metaKey: true });
  expect(input).toHaveFocus();
  expect(input.selectionEnd).toBe(input.value.length);
  fireEvent.keyDown(input, { key: "Escape", isComposing: true });
  expect(input).toHaveValue("记录之外的步骤");
  fireEvent.keyDown(input, { key: "Escape" });
  expect(input).toHaveValue("");
  expect(trace.getAllByRole("listitem")).toHaveLength(6);
  fireEvent.change(input, { target: { value: "委派" } });
  fireEvent.click(trace.getByRole("button", { name: "清空步骤搜索" }));
  expect(input).toHaveFocus();
  expect(input).toHaveValue("");
  fireEvent.change(input, { target: { value: "范围外" } });
  fireEvent.change(choice, { target: { value: "root" } });
  expect(input).toHaveValue("");
  await waitFor(() => expect(trace.getByText("本轮没有公开步骤")).toBeVisible());
  expect(choice).toHaveFocus();
  expect(trace.queryByText("没有匹配的步骤")).toBeNull();
  expect(dialog.querySelector(".trace-switch .avatar-art")).toBeInTheDocument();
  expect(request.mock.calls.map(([url]) => url)).toEqual(["/api/v1/me/session-logs", path + "/root", path + "/root/trace"]);
});

it("切换轮次丢弃迟到的成功响应，跨频道详情不可用，权限变化后撤下关联", async () => {
  let deliver!: (result: unknown) => void;
  const waiting = new Promise(resolve => { deliver = resolve; });
  const snapshot = { ...graph };
  const { refresh } = panel(snapshot, id => id === peer.id ? waiting : { ...continuation, channel_id: "other", active_tools: [{ index: 1, kind: "read", source: "native", state: "succeeded", summary: "异域.txt", finished_at: at(1) }] });
  const trace = await openTrace();
  const choice = trace.getByLabelText("切换追踪轮次");
  fireEvent.change(choice, { target: { value: peer.id } });
  expect(trace.getByRole("status")).toHaveTextContent("正在读取本轮步骤");
  expect(trace.getByRole("searchbox")).toBeDisabled();
  expect(trace.queryByRole("slider")).toBeNull();
  expect(trace.queryByLabelText("协作全程用量")).toBeNull();
  fireEvent.change(choice, { target: { value: continuation.id } });
  expect(await trace.findByRole("alert")).toHaveTextContent("无法查看该轮步骤，请返回协作全程。");
  expect(choice).toHaveValue(continuation.id);
  expect(choice).toHaveFocus();
  await act(async () => deliver({ ...peer, active_tools: [{ index: 1, kind: "read", source: "native", state: "succeeded", summary: "迟到.txt", finished_at: at(1) }] }));
  expect(screen.getByRole("dialog")).not.toHaveTextContent(/迟到.txt|异域.txt/);
  fireEvent.click(trace.getByRole("button", { name: "协作全程" }));
  snapshot.channel_id = "foreign";
  refresh();
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(await screen.findByRole("alert")).toHaveTextContent("不可用");
  expect(screen.queryByLabelText("切换追踪轮次")).toBeNull();
  expect(screen.queryByRole("button", { name: "查看追踪" })).toBeNull();
});

it("未取得可信终点时，不把更新时间或整轮汇总当作时长和模型调用", async () => {
  panel({ ...graph, stats: { ...totals, failed_runs: 1, usage: { ...totals.usage, aggregates: 3 } },
    runs: [{ ...anchor, stats: totals }, peer, continuation] });
  const trace = await openTrace();
  expect(trace.getByText("全程耗时").nextElementSibling).toHaveTextContent("未知");
  expect(trace.getByText("按已记录的时间范围")).toBeVisible();
  expect(trace.getByRole("slider")).toHaveAttribute("max", "10000");
  expect(trace.getByRole("button", { name: /^小林.*第 1 轮/ })).toHaveTextContent("耗时未知");
  fireEvent.change(trace.getByLabelText("切换追踪轮次"), { target: { value: "root" } });
  expect(trace.getByText("模型调用").nextElementSibling).toHaveTextContent("未知");
});

it("独立消息追踪无法核对来源时只报告权限错误，不展示空轮次或筛选结果", async () => {
  const fetchGraph = vi.fn().mockResolvedValue(Response.json({ ...graph, channel_id: "other" }));
  vi.stubGlobal("fetch", fetchGraph);
  try {
    render(<TraceDialog run={anchor as unknown as AgentRun} onClose={vi.fn()} />);
    const trace = within(await screen.findByRole("dialog"));
    expect(await trace.findByRole("alert")).toHaveTextContent("本轮追踪不可用，无法核对来源或查看权限。");
    expect(trace.getByRole("searchbox")).toBeDisabled();
    expect(trace.queryByText(/本轮没有公开步骤|没有匹配的步骤/)).toBeNull();
    expect(trace.queryByLabelText("切换追踪轮次")).toBeNull();
    expect(fetchGraph).toHaveBeenCalledOnce();
  } finally {
    vi.unstubAllGlobals();
  }
});

it("从独立消息的追踪按钮进入时保留单轮步骤，并能用键盘切换全程", async () => {
  const fetchGraph = vi.fn(async () => new Response(JSON.stringify(graph), { status: 200 }));
  vi.stubGlobal("fetch", fetchGraph);
  try {
    const detail = { ...anchor, active_tools: [{ index: 1, kind: "read", source: "native", state: "succeeded", summary: "周末.csv", finished_at: at(1) }] };
    render(<TraceDialog run={detail as unknown as AgentRun} memberLabel="范围核对" onClose={() => {}} />);
    const trace = within(await screen.findByRole("dialog"));
    expect(await trace.findByText(/周末\.csv/)).toBeVisible();
    expect(trace.getByRole("button", { name: /范围核对/ })).toBeVisible();
    const choice = await trace.findByLabelText("切换追踪轮次");
    expect(choice).toHaveValue("root");
    fireEvent.click(trace.getByRole("button", { name: "协作全程" }));
    expect(choice).toHaveFocus();
    expect(trace.getByText("全程耗时").nextElementSibling).toHaveTextContent("10 秒");
    expect(fetchGraph).toHaveBeenCalledTimes(1);
  } finally {
    vi.unstubAllGlobals();
  }
});

it("服务端对整段取整后，摘要、时间轴和回放终点使用同一毫秒数", async () => {
  const first = { ...anchor, created_at: "2026-02-07T06:00:00.000900Z", finished_at: "2026-02-07T06:00:00.100100Z",
    stats: { ...totals, elapsed_ms: 99, failed_runs: 0 } };
  panel({ ...graph, runs: [first, { ...peer, created_at: first.created_at, finished_at: first.finished_at,
    stats: { ...totals, elapsed_ms: 99, failed_runs: 1 } }], links: [], stats: { ...totals, failed_runs: 1, elapsed_ms: 99 } });
  const trace = await openTrace();
  expect(trace.getByText("全程耗时").nextElementSibling).toHaveTextContent("99 毫秒");
  expect(trace.getByRole("slider")).toHaveAttribute("max", "99");
  expect(trace.queryByText("按已记录的时间范围")).toBeNull();
  expect(trace.queryByText("100 毫秒")).toBeNull();
});

it("全程与成员复用一份授权追踪，分别核对整轮、失败和费用", async () => {
  const measured = { ...peer, state: "succeeded", stats: {
    ...totals, elapsed_ms: 4000, tool_calls: 2, failed_tools: 1,
    usage: { ...totals.usage, calls: 1, aggregates: 0, unknown_costs: 0, subscription_costs: 1, subscription_usd: 0.006 },
  }, usage_calls: [{ time: at(2), model: "provider/atlas", input: 12, output: 6, cache_read: 8,
    cache_write: 3, cost_basis: "subscription", cost_usd: 0.006 }] };
  const { request } = panel({ ...graph, runs: [anchor, measured, continuation],
    stats: { ...totals, tool_calls: 2, failed_tools: 1, elapsed_ms: 10000, usage: {
      ...totals.usage, input: 36, output: 18, cache_read: 24, cache_write: 9, calls: 1,
      aggregates: 2, subscription_costs: 1, subscription_usd: 0.006, unknown_costs: 2,
    } } }, () => ({ ...measured, receipt: { state: "succeeded", finished_at: at(5) } }));
  const trace = await openTrace();
  const usage = within(trace.getByLabelText("协作全程用量"));
  expect(usage.getByText("Token").nextElementSibling).toHaveTextContent("87");
  expect(usage.getByText("缓存读取").nextElementSibling).toHaveTextContent("24");
  expect(usage.getByText("模型调用").nextElementSibling).toHaveTextContent("≥ 1");
  expect(usage.getByText("工具调用").nextElementSibling).toHaveTextContent("2");
  expect(usage.getByText("失败").nextElementSibling).toHaveTextContent("1");
  expect(usage.getByText("失败").nextElementSibling).toHaveAttribute("data-tone", "danger");
  expect(usage.getByText("成员").nextElementSibling).toHaveTextContent("2");
  expect(usage.getByText("未知 2 条")).toBeVisible();
  expect(usage.getByText("订阅等价 $0.006")).toBeVisible();
  expect(trace.queryByText(/provider\/atlas/)).toBeNull();
  fireEvent.click(trace.getByRole("button", { name: /复核.*有工具失败/ }));
  await trace.findByLabelText("本轮用量");
  expect(trace.getByText("Token").nextElementSibling).toHaveTextContent("29");
  expect(trace.getByText("订阅等价 $0.006")).toBeVisible();
  expect(trace.queryByText("未知 2 条")).toBeNull();
  expect(trace.queryByText(/provider\/atlas/)).toBeNull();
  fireEvent.click(trace.getByRole("button", { name: "协作全程" }));
  expect(trace.getByText("Token").nextElementSibling).toHaveTextContent("87");
  expect(request.mock.calls.filter(([url]) => url.endsWith("/trace"))).toHaveLength(1);
});

it("全程按账本条数区分真实零金额与未知费用，不依靠已截断的调用点", async () => {
  const priced = { ...peer, usage_calls_cropped: true, stats: { ...peer.stats,
    usage: { ...totals.usage, calls: 1, aggregates: 0, unknown_costs: 0, actual_costs: 1 } } };
  panel({ ...graph, runs: [anchor, priced, continuation], stats: { ...graph.stats,
    usage: { ...totals.usage, calls: 1, aggregates: 2, unknown_costs: 2, actual_costs: 1 } } });
  const trace = await openTrace();
  expect(trace.getByText("实报 $0.00")).toBeVisible();
  expect(trace.getByText("未知 2 条")).toBeVisible();
  expect(trace.queryByText("估算 $0.00")).toBeNull();
  fireEvent.change(trace.getByLabelText("切换追踪轮次"), { target: { value: peer.id } });
  expect(await trace.findByText("实报 $0.00")).toBeVisible();
  expect(trace.getByText(/逐次明细已截断/)).toBeVisible();
  expect(trace.queryByText("未知 2 条")).toBeNull();
});

it("协作全程合并运行与工具失败，记录缺失时展示失败下限或未知", async () => {
  panel({ ...graph, stats: { ...graph.stats, failed_runs: 1, failed_tools: 2, incomplete_tool_runs: 1 } });
  const trace = await openTrace();
  const usage = within(trace.getByLabelText("协作全程用量"));
  expect(usage.getByText("失败").nextElementSibling).toHaveTextContent("≥ 3");
  expect(usage.getByText("失败").nextElementSibling).toHaveAccessibleName("至少 3 项");
  expect(usage.getByText("失败").nextElementSibling).toHaveAttribute("data-tone", "danger");
});

it("协作全程回放时成员数、Token 与缓存读取随运行进度同步递增", async () => {
  panel(graph);
  const trace = await openTrace();
  const usage = within(trace.getByLabelText("协作全程用量"));
  const slider = trace.getByRole("slider", { name: "回放位置" });

  fireEvent.change(slider, { target: { value: "0" } });
  expect(usage.getByText("成员").nextElementSibling).toHaveTextContent("0");
  expect(usage.getByText("Token").nextElementSibling).toHaveTextContent("0");
  expect(usage.getByText("缓存读取").nextElementSibling).toHaveTextContent("0");

  fireEvent.change(slider, { target: { value: "500" } });
  expect(usage.getByText("成员").nextElementSibling).toHaveTextContent("1");

  fireEvent.change(slider, { target: { value: "3000" } });
  expect(usage.getByText("成员").nextElementSibling).toHaveTextContent("2");
  expect(Number(usage.getByText("Token").nextElementSibling!.textContent)).toBeGreaterThan(0);

  fireEvent.click(trace.getByRole("button", { name: "结束重放" }));
  expect(usage.getByText("成员").nextElementSibling).toHaveTextContent("2");
  expect(usage.getByText("Token").nextElementSibling).toHaveTextContent("29");
  expect(usage.getByText("缓存读取").nextElementSibling).toHaveTextContent("8");
});

it("协作全程存在已终止轮次时状态徽章不误标为已完成", async () => {
  panel({
    ...graph,
    runs: [anchor, { ...peer, state: "aborted", stats: { ...peer.stats, failed_runs: 0 } }, continuation],
    stats: { ...graph.stats, failed_runs: 0 },
  });
  await openTrace();
  const dialog = screen.getByRole("dialog", { name: "追踪" });
  expect(dialog.querySelector(".trace-status")).toHaveTextContent("已终止");
});
