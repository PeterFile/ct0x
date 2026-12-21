import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type { UsageReport, UsageRow, UsageShare, UsageTotals } from "../../api/usage";
import type { ApiRequest } from "../operations/shared";
import WorkspaceUsage from "./WorkspaceUsage";

const totals: UsageTotals = {
  calls: 8, aggregates: 2, input: 1220, output: 304, cache_read: 400, cache_write: 76, unknown_cache_writes: 2,
  actual_costs: 1, actual_usd: 0, estimated_costs: 4, estimated_usd: 0.03, subscription_costs: 2, subscription_usd: 0.0011,
  unknown_costs: 3,
};
const call: UsageRow = {
  id: "r:1", project_id: "p2", channel_id: "c7", project_name: "结算", channel_name: "日常", task_id: "t8",
  task_title: "导出年报", member_id: "m3", member_name: "小雨", session_id: "s5", provider_id: "pi", account_id: "account-1", account_name: "开发组", model: "local/模型 A+B",
  time: "2026-12-03T18:40:00Z", message_id: "original", reply_message_id: "answer", run_id: "r",
  kind: "call", input: 8, output: 4, cache_read: 3, cache_write: 1, cost_basis: "subscription", cost_usd: 0.0011,
};
const share = (id: string, name: string, source?: Partial<UsageShare>) => ({ ...totals, id, name, ...source });
const report: UsageReport = {
  items: [call], totals, next_cursor: "",
  days: [{ ...totals, date: "2026-12-03" }],
  rankings: {
    project: [share("p2", "结算")],
    channel: [share("c4", "日常", { project_id: "p1", project_name: "支付" }), share("c7", "日常", { project_id: "p2", project_name: "结算" })],
    task: [share("t8", "导出年报")], member: [share("m3", "小雨")],
    account: [share("account-1", "pi · 开发组")],
    model: [share(call.model, call.model), share("", "")], session: [share("s5", "s5", { member_name: "小雨" })],
  },
};

function openUsage(load: (query: URLSearchParams) => Promise<UsageReport>) {
  const jump = vi.fn();
  const request = vi.fn((path: string) => path === "/api/v1/me/budgets"
    ? Promise.resolve({ revision: 0, limits: [], rates: [], pending: [] }) : load(new URL(path, "http://localhost").searchParams));
  render(<WorkspaceUsage context={{ members: [], revision: 0, request: request as ApiRequest, onMessageJump: jump }} />);
  return jump;
}

const press = (name: string | RegExp) => fireEvent.click(screen.getByRole("button", { name }));

it("工作区金额按来源列出，缺少金额和实际为零分别展示，逐条定位原话和答复", async () => {
  const jump = openUsage(async () => ({ ...report, totals: { ...totals, estimated_costs: 0, estimated_usd: 0 } }));
  const summary = within(await screen.findByRole("group", { name: "累计用量" }));
  expect(summary.getByText("2,000")).toBeVisible();
  expect(screen.getByText("8 次调用 · 2 条汇总")).toBeVisible();
  expect(screen.getByText("$0.00")).toBeVisible();
  expect(screen.getByText("未提供")).toBeVisible();
  expect(screen.queryByText(/轮差额/)).toBeNull();
  expect(screen.getByText("$0.0011")).toBeVisible();
  expect(screen.getByText("3 条")).toBeVisible();
  expect(screen.getByText("16 Token")).toBeVisible();
  fireEvent.click(screen.getByText("小雨 · local/模型 A+B"));
  expect(screen.getByText("账号 · 开发组")).toBeVisible();
  expect(screen.getByText("任务 · 导出年报")).toBeVisible();
  expect(screen.getByText((_, node) => node?.tagName === "P" && node.textContent === "会话 · s5")).toBeVisible();
  press("查看答复");
  press("定位消息");
  expect(jump.mock.calls).toEqual(["answer", "original"].map(message_id => [{ project_id: "p2", channel_id: "c7", message_id }]));
});

it("合计已含整轮差额，部分覆盖和费用冲突各自说明，单次价格仍可未知", async () => {
  const turn_costs = { applied: 2, actual_usd: 0, estimated_usd: 0.005, subscription_usd: 0.001, partial: 3, conflicts: 1 };
  openUsage(async () => ({ ...report, totals: { ...totals, turn_costs } }));
  const summary = within(await screen.findByRole("group", { name: "累计用量" }));
  expect(summary.getByText("估算费用").nextElementSibling).toHaveTextContent(/^\$0\.03$/);
  expect(summary.getByText("订阅等价").nextElementSibling).toHaveTextContent(/^\$0\.0011$/);
  expect(summary.getByText("费用未知").nextElementSibling).toHaveTextContent("3 条");
  expect(summary.getByText("已计入 2 轮差额（估算 $0.005、订阅等价 $0.001），未拆分到单次调用。")).toBeVisible();
  expect(summary.getByText("3 轮仅部分覆盖，未补入差额。")).toBeVisible();
  expect(summary.getByText("1 轮费用冲突，未补入差额。")).toBeVisible();
});

it("明确的整轮零差额与没有整轮费用分开", async () => {
  const turn_costs = { applied: 1, actual_usd: 0, estimated_usd: 0, subscription_usd: 0, partial: 0, conflicts: 0 };
  openUsage(async () => ({ ...report, totals: { ...totals, turn_costs } }));
  expect(await screen.findByText("已计入 1 轮差额（$0.00），未拆分到单次调用。")).toBeVisible();
});

it("零用量仍可逐项核对，三类缺报金额共享说明且不影响未知费用条数", async () => {
  openUsage(async () => ({ ...report, totals: { ...totals, input: 0, output: 0, cache_read: 0, cache_write: 0,
    actual_costs: 0, estimated_costs: 0, subscription_costs: 0, unknown_costs: 10 } }));
  const group = await screen.findByRole("group", { name: "累计用量" });
  const summary = within(group);
  expect(summary.getByText("实际费用、估算费用、订阅等价").nextElementSibling).toHaveTextContent(/^未提供$/);
  expect(summary.getByText("费用未知").nextElementSibling).toHaveTextContent("10 条");
  expect(summary.getByText("缓存写入").nextElementSibling).toHaveTextContent("未知");
  expect(summary.getByText("输出").nextElementSibling).toHaveTextContent("0");
  expect(summary.queryByText(/\$/)).toBeNull();
  expect(group.querySelector(".usage-bar")).toBeNull();
});

it("正数小于显示精度时写上界，保留明确的部分缓存写入及记录原始时间", async () => {
  openUsage(async () => ({ ...report, totals: { ...totals, actual_usd: 0.0000000003, unknown_costs: 0 } }));
  const group = await screen.findByRole("group", { name: "累计用量" });
  const summary = within(group);
  expect(summary.getByText("实际费用").nextElementSibling).toHaveTextContent("< $0.00000001");
  expect(summary.getByText("费用未知").nextElementSibling).toHaveTextContent("0 条");
  expect(summary.getByText("缓存写入").nextElementSibling).toHaveTextContent("76");
  expect(summary.getByText(/2 条记录未拆分缓存写入/)).toBeVisible();
  fireEvent.click(screen.getByText("小雨 · local/模型 A+B"));
  const time = document.querySelector("time[datetime]")!;
  expect(time).toHaveAttribute("datetime", call.time);
  expect(time.closest("button")).toHaveAccessibleDescription(call.time);
});

it("从七维排名按标识组合筛选，同名频道带正确项目，空模型单独查询", async () => {
  const queries: URLSearchParams[] = [];
  openUsage(async params => { queries.push(params); return report; });
  for (const [dimension, name, field, value] of [
    ["channel", /结算/, "channel_id", "c7"], ["member", /小雨/, "member_id", "m3"],
    ["task", /年报/, "task_id", "t8"], ["model", /local/, "model", call.model],
    ["account", /开发组/, "account_id", "account-1"],
    ["session", /s5/, "session_id", "s5"], ["project", /结算/, "project_id", "p2"],
  ] as const) {
    fireEvent.change(await screen.findByLabelText("排行维度"), { target: { value: dimension } });
    fireEvent.click(within(screen.getByRole("region", { name: "用量排行" })).getByRole("button", { name }));
    expect(queries.at(-1)?.get(field)).toBe(value);
    expect(queries.at(-1)?.get("project_id")).toBe("p2");
  }
  press("清除筛选");
  fireEvent.change(await screen.findByLabelText("排行维度"), { target: { value: "model" } });
  press(/未报告模型/);
  expect(queries.at(-1)?.get("model")).toBe("");
  expect(queries.at(-1)?.has("project_id")).toBe(false);
});

it("明细按游标翻页保持服务端总数，不给压缩汇总伪造调用或消息，切换日期回到第一页", async () => {
  const queries: URLSearchParams[] = [];
  openUsage(async params => {
    queries.push(params);
    return params.has("before") ? { ...report, items: [{
      ...call, id: "old", kind: "compaction", run_id: undefined, task_id: undefined, message_id: undefined, reply_message_id: undefined,
      cache_write_unknown: true, cache_write: 0, cost_basis: "unknown", cost_usd: undefined,
    }] } : { ...report, next_cursor: "page+2?" };
  });
  await screen.findByText("共 10 条");
  press("下一页");
  expect(await screen.findByText(/会话压缩/)).toBeVisible();
  expect(queries.at(-1)?.get("before")).toBe("page+2?");
  expect(screen.getByText("8 次调用 · 2 条汇总")).toBeVisible();
  expect(screen.queryByText("定位消息")).toBeNull();
  fireEvent.click(screen.getByText(/会话压缩/));
  expect(screen.getByText("未知")).toBeVisible();
  press("近 30 天");
  expect(await screen.findByText(/模型调用/)).toBeVisible();
  expect(queries.at(-1)?.has("before")).toBe(false);
  expect(screen.queryByText("上一页")).toBeNull();
});

it("过期响应不覆盖新筛选，日期范围错误阻止请求，失败后可重试", async () => {
  let release!: (value: UsageReport) => void;
  const delayed = new Promise<UsageReport>(resolve => { release = resolve; });
  const load = vi.fn()
    .mockReturnValueOnce(delayed)
    .mockRejectedValueOnce(new Error("offline"))
    .mockResolvedValueOnce({ ...report, totals: { ...totals, calls: 0, aggregates: 0 }, items: [] });
  openUsage(load);
  fireEvent.change(screen.getByLabelText("开始日期"), { target: { value: "2026-12-02" } });
  fireEvent.change(screen.getByLabelText("结束日期"), { target: { value: "2026-12-01" } });
  press("查询");
  expect(screen.getByRole("alert")).toHaveTextContent("开始日期不能晚于结束日期");
  expect(load).toHaveBeenCalledTimes(1);
  press("全部");
  await screen.findByText("重试");
  press("重试");
  await screen.findByText("当前范围没有用量记录。");
  await act(async () => release(report));
  expect(screen.queryByText("共 10 条")).toBeNull();
  expect(screen.getByText("当前范围没有用量记录。")).toBeVisible();
});
