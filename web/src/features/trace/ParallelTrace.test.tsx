import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type { AgentRun } from "../../api/types";
import { TraceDialog } from "./TraceDialog";
import { stubDialogMethods } from "../../test/dialog";
import OperationsPanel from "../operations";
import type { ApiRequest } from "../operations/shared";

stubDialogMethods();

const at = (second: number) => new Date(Date.UTC(2026, 1, 7, 6, 0, second)).toISOString();
const path = "/api/v1/me/agent-runs";
const scope = { project_id: "p", channel_id: "c", task_id: "t" };
const anchor = {
  ...scope, id: "root", member_id: "m1", member_name: "小林", state: "succeeded", trust: "trusted_local",
  created_at: at(0), finished_at: at(6), stats: { elapsed_ms: 6000, failed_runs: 0 },
};
const peer = { ...anchor, id: "peer", member_id: "m2", member_name: "复核", state: "failed", created_at: at(1), finished_at: at(5), stats: { elapsed_ms: 4000, failed_runs: 1 } };
const continuation = { ...anchor, id: "back", created_at: at(7), finished_at: at(10), stats: { elapsed_ms: 3000, failed_runs: 0 } };
const graph = {
  ...scope, run_id: anchor.id, runs: [anchor, peer, continuation], stats: { elapsed_ms: 10000, failed_runs: 1 },
  links: [
    { kind: "delegation", source_id: "internal-task", from_run_id: "root", to_run_id: "peer", created_at: at(1), finished_at: at(4), state: "reported" },
    { kind: "report", source_id: "internal-report", from_run_id: "peer", to_run_id: "back", created_at: at(4), finished_at: at(7), state: "delivered" },
    { kind: "resume", source_id: "internal-back", from_run_id: "root", to_run_id: "back", created_at: at(6), finished_at: at(7), state: "claimed" },
  ],
};

function panel(trace: unknown, read: (id: string) => unknown = () => peer) {
  const request = vi.fn(async (url: string, options?: Parameters<ApiRequest>[1]) => {
    if (options?.method && options.method !== "GET") throw Error("回放只读");
    if (url === path) return { items: [anchor], next_cursor: "" };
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

it("仅凭真实关联打开全程，耗时不叠加并行轮次，错误定位后才读所选步骤", async () => {
  const { request } = panel(graph, () => ({ ...peer, receipt: {
    state: "failed", finished_at: at(5), text: "内部正文",
    tools: [{ index: 1, kind: "read", state: "failed", summary: "名单.csv", started_at: at(3), finished_at: at(5) }],
  } }));
  const trace = await openTrace();
  expect(trace.getByText("全程耗时").nextElementSibling).toHaveTextContent("10 秒");
  expect(trace.getByText("失败轮次").nextElementSibling).toHaveTextContent("1");
  expect(trace.getByText("成员").nextElementSibling).toHaveTextContent("2");
  expect(trace.getByText("已认领轮次").nextElementSibling).toHaveTextContent("3");
  expect(trace.getByRole("button", { name: /委派.*复核/ })).toHaveTextContent("3 秒");
  expect(trace.getByRole("button", { name: /交回.*小林/ })).toHaveTextContent("3 秒");
  expect(trace.getByRole("button", { name: /汇总续办/ })).toHaveTextContent("1 秒");
  expect(request.mock.calls.map(([url]) => url)).toEqual([path, path + "/root", path + "/root/trace"]);
  const search = trace.getByRole("searchbox");
  fireEvent.change(search, { target: { value: "复核" } });
  expect(trace.queryByText(/汇总续办/)).toBeNull();
  fireEvent.click(trace.getByRole("button", { name: "定位错误" }));
  expect(trace.getByRole("button", { name: /^复核.*失败/ })).toHaveFocus();
  expect(search).toHaveValue("");
  fireEvent.click(within(trace.getByLabelText("步骤详情")).getByRole("button", { name: /复核/ }));
  expect(await trace.findByRole("button", { name: /名单.csv/ })).toHaveTextContent("2 秒");
  expect(screen.getByRole("dialog")).not.toHaveTextContent(/内部正文|internal-/);
  expect(request.mock.calls.at(-1)?.[0]).toBe(path + "/peer");
  fireEvent.click(trace.getByRole("button", { name: "协作全程" }));
  const slider = trace.getByRole("slider");
  fireEvent.change(slider, { target: { value: "800" } });
  expect(slider).toHaveValue("800");
  expect(request.mock.calls).toHaveLength(4);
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
  expect(trace.getByText("已认领轮次").nextElementSibling).toHaveTextContent("3");
  expect(trace.getByRole("button", { name: /等待回答.*待回答/ })).toHaveTextContent("耗时未知");
  expect(trace.getByRole("button", { name: /等待重试/ })).toHaveTextContent("耗时未知");
  expect(trace.getByRole("button", { name: /重试.*已认领/ })).toHaveTextContent("2 秒");
  expect(trace.getByRole("button", { name: /讨论接力/ })).toHaveTextContent("1 秒");
  expect(trace.getByRole("button", { name: /委派.*未见认领/ })).toHaveTextContent("耗时未知");
});

it("切换轮次丢弃迟到的成功响应，跨频道详情不可用，权限变化后撤下关联", async () => {
  let deliver!: (result: unknown) => void;
  const waiting = new Promise(resolve => { deliver = resolve; });
  const snapshot = { ...graph };
  const { refresh } = panel(snapshot, id => id === peer.id ? waiting : { ...continuation, channel_id: "other", reads: [{ path: "异域.txt" }] });
  const trace = await openTrace();
  const choice = trace.getByLabelText("切换追踪轮次");
  fireEvent.change(choice, { target: { value: peer.id } });
  expect(trace.getByRole("status")).toHaveTextContent("正在读取本轮步骤");
  fireEvent.change(choice, { target: { value: continuation.id } });
  expect(await trace.findByRole("alert")).toHaveTextContent("无法查看");
  await act(async () => deliver({ ...peer, reads: [{ path: "迟到.txt" }] }));
  expect(screen.getByRole("dialog")).not.toHaveTextContent(/迟到.txt|异域.txt/);
  fireEvent.click(trace.getByRole("button", { name: "协作全程" }));
  snapshot.channel_id = "foreign";
  refresh();
  expect(await screen.findByText("本轮没有公开步骤")).toBeVisible();
  expect(trace.queryByLabelText("切换追踪轮次")).toBeNull();
  expect(screen.queryByRole("button", { name: "查看追踪" })).toBeNull();
});

it("未取得可信终点时，不把更新时间或整轮汇总当作时长和模型调用", async () => {
  panel({ ...graph, stats: { failed_runs: 1, usage: { calls: 0, aggregates: 3 } },
    runs: [{ ...anchor, stats: { failed_runs: 0 } }, peer, continuation] });
  const trace = await openTrace();
  expect(trace.getByText("全程耗时").nextElementSibling).toHaveTextContent("未知");
  expect(trace.getByRole("button", { name: /^小林.*第 1 轮/ })).toHaveTextContent("耗时未知");
  fireEvent.change(trace.getByLabelText("切换追踪轮次"), { target: { value: "root" } });
  expect(trace.getByText("模型调用").nextElementSibling).toHaveTextContent("未知");
});

it("从独立消息的追踪按钮进入时保留单轮步骤，并能用键盘切换全程", async () => {
  const fetchGraph = vi.fn(async () => new Response(JSON.stringify(graph), { status: 200 }));
  vi.stubGlobal("fetch", fetchGraph);
  try {
    const detail = { ...anchor, reads: [{ id: "public", path: "周末.csv", created_at: at(1) }] };
    render(<TraceDialog run={detail as unknown as AgentRun} memberLabel="范围核对" onClose={() => {}} />);
    const trace = within(await screen.findByRole("dialog"));
    expect(trace.getByRole("button", { name: /周末.csv/ })).toBeVisible();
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
    stats: { elapsed_ms: 99, failed_runs: 0 } };
  panel({ ...graph, runs: [first, { ...peer, created_at: first.created_at, finished_at: first.finished_at,
    stats: { elapsed_ms: 99, failed_runs: 1 } }], links: [], stats: { failed_runs: 1, elapsed_ms: 99 } });
  const trace = await openTrace();
  expect(trace.getByText("全程耗时").nextElementSibling).toHaveTextContent("99 毫秒");
  expect(trace.getByRole("slider")).toHaveAttribute("max", "99");
  expect(trace.queryByText("100 毫秒")).toBeNull();
});
