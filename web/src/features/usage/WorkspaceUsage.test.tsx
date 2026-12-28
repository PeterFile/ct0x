import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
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
    account: [share("account-1", "pi 开发组")],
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
  expect(screen.getByText("8 次调用 2 条汇总")).toBeVisible();
  expect(screen.getByText("$0.00")).toBeVisible();
  expect(screen.getByText("未提供")).toBeVisible();
  expect(screen.queryByText(/轮差额/)).toBeNull();
  expect(screen.getByText("$0.0011")).toBeVisible();
  expect(screen.getByText("3 条")).toBeVisible();
  expect(screen.getByText("16 Token")).toBeVisible();
  fireEvent.click(screen.getByText("小雨 local/模型 A+B"));
  expect(screen.getByText("账号 开发组")).toBeVisible();
  expect(screen.getByText("任务 导出年报")).toBeVisible();
  expect(screen.getByText((_, node) => node?.tagName === "P" && node.textContent === "会话 s5")).toBeVisible();
  press("查看答复");
  press("定位消息");
  expect(jump.mock.calls).toEqual(["answer", "original"].map(message_id => [{ project_id: "p2", channel_id: "c7", message_id }]));
});

const privateCall: UsageRow = {
  ...call, direct_chat_id: "personal", bot_id: "bot", channel_id: undefined, channel_name: "访谈笔记",
  member_id: "", member_name: "林青", project_id: "", project_name: "", task_id: undefined, task_title: undefined,
};

it("无项目与关联项目的私聊按会话定位原消息和答复，不显示频道前缀", async () => {
  const bound = { ...privateCall, id: "r:2", direct_chat_id: "bound", project_id: "p2", project_name: "结算" };
  const jump = openUsage(async () => ({ ...report, items: [privateCall, bound] }));
  const list = within(await screen.findByRole("region", { name: "用量明细" }));
  expect(list.getByText("私聊 访谈笔记 模型调用")).toBeVisible();
  expect(list.getByText("结算 / 私聊 访谈笔记 模型调用")).toBeVisible();
  expect(list.queryByText(/#/)).toBeNull();
  for (const label of list.getAllByText("林青 local/模型 A+B")) {
    fireEvent.click(label);
    const item = within(label.closest<HTMLElement>(".usage-record")!);
    fireEvent.click(item.getByRole("button", { name: "定位消息" }));
    fireEvent.click(item.getByRole("button", { name: "查看答复" }));
  }
  expect(jump.mock.calls).toEqual(["personal", "bound"].flatMap(direct_chat_id =>
    ["original", "answer"].map(message_id => [{ direct_chat_id, message_id }])));
});

it.each([
  ["project", "", /结算/],
  ["project", "p1", /结算/],
  ["channel", "p2", /结算/],
  ["member", "p2", /小雨/],
  ["task", "p2", /导出年报/],
] as const)("筛选 %s 后拒绝项目标识为「%s」的越界私聊用量", async (dimension, project_id, name) => {
  openUsage(async params => params.has(dimension + "_id") ?
    { ...report, items: [{ ...privateCall, project_id }] } : report);
  fireEvent.change(await screen.findByLabelText("排行维度"), { target: { value: dimension } });
  fireEvent.click(within(screen.getByRole("region", { name: "用量排行" })).getByRole("button", { name }));
  expect(await screen.findByRole("alert")).toHaveTextContent("用量明细与当前筛选范围不符");
  expect(screen.queryByText(/访谈笔记/)).toBeNull();
  expect(screen.queryByRole("button", { name: "定位消息" })).toBeNull();
});

it("项目筛选保留本项目关联的私聊并按私聊定位", async () => {
  const jump = openUsage(async () => ({ ...report, items: [{ ...privateCall, project_id: "p2", project_name: "结算" }] }));
  fireEvent.change(await screen.findByLabelText("排行维度"), { target: { value: "project" } });
  fireEvent.click(within(screen.getByRole("region", { name: "用量排行" })).getByRole("button", { name: /结算/ }));
  fireEvent.click(await screen.findByRole("button", { name: "定位消息" }));
  expect(jump).toHaveBeenCalledWith({ direct_chat_id: "personal", message_id: "original" });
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
  fireEvent.click(screen.getByText("小雨 local/模型 A+B"));
  const time = screen.getByRole("region", { name: "用量明细" }).querySelector("time[datetime]")!;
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
  press("清除维度筛选");
  fireEvent.change(await screen.findByLabelText("排行维度"), { target: { value: "model" } });
  press(/未报告模型/);
  expect(queries.at(-1)?.get("model")).toBe("");
  expect(queries.at(-1)?.has("project_id")).toBe(false);
});

it("单项排行仅保留对象和数值，核对标识不查询，维度为空时保留选择器与明细", async () => {
  const load = vi.fn(async () => ({ ...report, rankings: { member: [share("abcdef012345", "小雨")], task: [] } }));
  openUsage(load);
  const region = await screen.findByRole("region", { name: "用量排行" });
  const list = within(region);
  expect(list.getByRole("button", { name: "小雨，2,000 Token" })).toBeVisible();
  expect(region.querySelector(".ranking-place, code")).toBeNull();
  expect(list.queryByRole("listbox")).toBeNull();
  const ids = list.getByRole("button", { name: "显示完整标识" });
  fireEvent.click(ids);
  expect(ids).toHaveAttribute("aria-pressed", "true");
  const fullID = list.getByText("abcdef012345");
  expect(fullID).toBeVisible();
  fullID.focus();
  expect(fullID).toHaveFocus();
  fireEvent.click(ids);
  expect(list.queryByText("abcdef012345")).toBeNull();
  const dimension = list.getByLabelText("排行维度");
  dimension.focus();
  fireEvent.change(dimension, { target: { value: "task" } });
  await waitFor(() => expect(list.getByText("当前范围没有关联任务。")).toBeVisible());
  expect(dimension).toHaveValue("task");
  expect(dimension).toHaveFocus();
  expect(list.queryByRole("status")).toBeNull();
  expect(list.queryByRole("alert")).toBeNull();
  expect(list.queryByRole("button", { name: "显示完整标识" })).toBeNull();
  expect(screen.getByRole("region", { name: "用量明细" })).toBeVisible();
  fireEvent.change(dimension, { target: { value: "member" } });
  expect(list.queryByText("当前范围没有关联任务。")).toBeNull();
  expect(list.getByRole("button", { name: "小雨，2,000 Token" })).toBeVisible();
  expect(load).toHaveBeenCalledTimes(1);
});

it("重名排行保留原序与项目路径，前缀冲突时继续区分，按原标识替换筛选", async () => {
  const queries: URLSearchParams[] = [];
  const source = { project_id: "p1", channel_name: "读书" };
  const first = share("abcde1239m/1", "小雨", source);
  const second = share("abcde1238m/2", "小雨", { ...source, input: 220 });
  openUsage(async params => {
    queries.push(params);
    return { ...report, rankings: { member: [first, second] } };
  });
  const region = await screen.findByRole("region", { name: "用量排行" });
  const list = within(region);
  const rows = list.getAllByRole("button", { name: /小雨/ });
  expect(rows).toHaveLength(2);
  expect(rows[0]).toHaveAccessibleName("第 1 名，小雨，p1 读书 abcde1239，2,000 Token");
  expect(rows[1]).toHaveAccessibleDescription(second.id);
  const chart = within(list.getByRole("listbox", { name: "成员 Token 占比" }));
  const tiles = chart.getAllByRole("option");
  expect(tiles).toHaveLength(2);
  expect(tiles[0]).toHaveAccessibleName("1. 小雨，p1 读书 abcde1239，Token 2,000，榜内占比 67%");
  expect(tiles[1]).toHaveAccessibleName("2. 小雨，p1 读书 abcde1238，Token 1,000，榜内占比 33%");
  const area = (tile: HTMLElement) => parseFloat(tile.style.width) * parseFloat(tile.style.height);
  expect(area(tiles[1]) / area(tiles[0])).toBeCloseTo(0.5, 2);
  expect(list.getByText("占比按本榜的 3,000 Token 计算")).toBeVisible();
  fireEvent.click(rows[1]);
  expect(queries.at(-1)?.get("member_id")).toBe(second.id);
  expect(await screen.findByRole("button", { name: /移除.*小雨 abcde1238/ })).toBeVisible();
  const current = await screen.findByRole("button", { name: /第 2 名.*小雨/ });
  expect(current).toHaveAttribute("aria-current", "true");
  press(/第 1 名.*小雨/);
  expect(queries.at(-1)?.getAll("member_id")).toEqual([first.id]);
  expect(queries).toHaveLength(3);
  expect(await screen.findByRole("button", { name: /第 1 名.*小雨/ })).toHaveAttribute("aria-current", "true");
});

it("同成员会话不重复短标识，全零排行不绘制用量", async () => {
  const zero = { input: 0, output: 0, cache_read: 0, cache_write: 0, member_name: "小雨" };
  const rows = ["abcdef12123", "abcdef12234"].map(id => share(id, id, zero));
  openUsage(async () => ({ ...report, rankings: { session: rows } }));
  const region = await screen.findByRole("region", { name: "用量排行" });
  fireEvent.change(within(region).getByLabelText("排行维度"), { target: { value: "session" } });
  expect(within(region).getByRole("button", { name: "第 2 名，小雨 abcdef122，0 Token" })).toBeVisible();
  expect(within(region).getByRole("button", { name: "第 1 名，小雨 abcdef121，0 Token" })).toBeEnabled();
  expect(within(region).queryByRole("listbox")).toBeNull();
});

it("矩形图只按当前维度计量，预览不查询，选取和移除筛选恢复焦点，零值仍可选择", async () => {
  const queries: URLSearchParams[] = [];
  const empty = share("empty", "无用量", { input: 0, output: 0, cache_read: 0, cache_write: 0 });
  const first = share("one", "一组", { input: 16537433203783 });
  const tiny = share("two", "二组", { input: 0, output: 0, cache_read: 1, cache_write: 0 });
  openUsage(async params => {
    queries.push(params);
    return { ...report, rankings: { ...report.rankings, member: [first, tiny, empty] } };
  });
  const chart = await screen.findByRole("listbox", { name: "成员 Token 占比" });
  const tiles = within(chart).getAllByRole("option");
  expect(tiles).toHaveLength(2);
  expect(tiles[0]).toHaveAccessibleName(/Token 16,537,433,204,563/);
  expect(tiles[1]).toHaveAccessibleName(/Token 1，榜内占比 <1%/);
  act(() => tiles[0].focus());
  fireEvent.keyDown(tiles[0], { key: "ArrowRight" });
  expect(tiles[1]).toHaveFocus();
  expect(screen.getByRole("tooltip")).toHaveTextContent("二组Token1榜内占比<1%");
  expect(queries).toHaveLength(1);
  fireEvent.keyDown(tiles[1], { key: "Enter" });
  expect(queries.at(-1)?.get("member_id")).toBe("two");
  const remove = await screen.findByRole("button", { name: /移除成员 二组/ });
  expect(remove).toHaveFocus();
  fireEvent.click(remove);
  const rank = await screen.findByLabelText("排行维度");
  expect(rank).toHaveFocus();
  press(/第 3 名，无用量，0 Token/);
  expect(queries.at(-1)?.get("member_id")).toBe("empty");
  fireEvent.change(await screen.findByLabelText("排行维度"), { target: { value: "channel" } });
  const channels = await screen.findByRole("listbox", { name: "频道 Token 占比" });
  expect(within(channels).getAllByRole("option", { name: /榜内占比 50%/ })).toHaveLength(2);
  fireEvent.click(within(channels).getByRole("option", { name: /结算/ }));
  expect(queries.at(-1)?.get("channel_id")).toBe("c7");
  expect(queries.at(-1)?.get("project_id")).toBe("p2");
  expect(queries.at(-1)?.get("member_id")).toBe("empty");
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
  expect(screen.getByText("8 次调用 2 条汇总")).toBeVisible();
  expect(screen.queryByText("定位消息")).toBeNull();
  fireEvent.click(screen.getByText(/会话压缩/));
  expect(screen.getByText("未知")).toBeVisible();
  press("近 30 天");
  expect(await screen.findByText(/模型调用/)).toBeVisible();
  expect(queries.at(-1)?.has("before")).toBe(false);
  expect(screen.queryByText("上一页")).toBeNull();
});

it("下滚时保留生效日期、成员路径与总量，原条件可见就收起，未应用草稿不替换范围", async () => {
  let scrolled!: (value: boolean) => void;
  const disconnect = vi.fn();
  vi.stubGlobal("IntersectionObserver", class {
    constructor(listener: (entries: Partial<IntersectionObserverEntry>[]) => void) {
      scrolled = value => listener([{ isIntersecting: !value, boundingClientRect: new DOMRect(0, value ? -10 : 0, 10, 10) }]);
    }
    observe() {}
    disconnect = disconnect;
  });
  try {
    const load = vi.fn(async () => ({ ...report, rankings: { member: [share("m3", "小雨", { project_name: "结算", channel_name: "日常" })] } }));
    const request = vi.fn((url: string) => url.endsWith("/budgets") ? Promise.resolve({ limits: [], rates: [], pending: [] }) : load());
    const { unmount } = render(<div className="ws-global">
      <WorkspaceUsage context={{ revision: 0, members: [], request: request as ApiRequest }} />
    </div>);
    fireEvent.click(await screen.findByRole("button", { name: /小雨/ }));
    await screen.findByRole("group", { name: "累计用量" });
    const start = screen.getByLabelText("开始日期") as HTMLInputElement;
    const from = start.value;
    fireEvent.change(start, { target: { value: "2001-01-01" } });
    expect(screen.queryByRole("button", { name: /返回用量筛选/ })).toBeNull();
    act(() => scrolled(true));
    const current = screen.getByRole("button", { name: /返回用量筛选.*结算 \/ 日常 \/ 小雨.*2,000 Token/ });
    expect(current).toHaveTextContent(from);
    expect(current).not.toHaveTextContent("2001-01-01");
    fireEvent.click(current);
    expect(start).toHaveFocus();
    expect(start).toHaveValue("2001-01-01");
    act(() => scrolled(false));
    expect(screen.queryByRole("button", { name: /返回用量筛选/ })).toBeNull();
    expect(load).toHaveBeenCalledTimes(2);
    unmount();
    expect(disconnect).toHaveBeenCalled();
  } finally {
    vi.unstubAllGlobals();
  }
});

it("宽数字按原精度和字段保留，可在窄栏占一整行", async () => {
  openUsage(async () => ({ ...report, totals: { ...totals, input: 16537433203783, actual_usd: 30579840644.00306 } }));
  const group = within(await screen.findByRole("group", { name: "累计用量" }));
  expect(group.getByText("16,537,433,203,783").parentElement).toHaveAttribute("data-long", "true");
  expect(group.getByText("实际费用").parentElement).toHaveAttribute("data-long", "true");
  expect(group.getByText("输出").parentElement).not.toHaveAttribute("data-long");
});

it("过期响应不覆盖新筛选，日期范围错误阻止请求，失败后可重试", async () => {
  let release!: (value: UsageReport) => void;
  const delayed = new Promise<UsageReport>(resolve => { release = resolve; });
  const load = vi.fn()
    .mockReturnValueOnce(delayed)
    .mockRejectedValueOnce(new Error("offline"))
    .mockResolvedValueOnce({ ...report, totals: { ...totals, calls: 0, aggregates: 0 }, items: [] });
  openUsage(load);
  const from = screen.getByLabelText("开始日期");
  const to = screen.getByLabelText("结束日期");
  expect(from).toHaveAttribute("type", "date");
  expect(to).toHaveAttribute("type", "date");
  fireEvent.change(from, { target: { value: "2026-12-02" } });
  fireEvent.change(to, { target: { value: "2026-12-01" } });
  const form = screen.getByRole("form", { name: "自选日期" }) as HTMLFormElement;
  expect(Object.fromEntries(new FormData(form))).toEqual({ from: "2026-12-02", to: "2026-12-01" });
  press("查询");
  expect(screen.getByRole("alert")).toHaveTextContent("开始日期不能晚于结束日期");
  expect(from).toBeInvalid();
  expect(to).toBeInvalid();
  fireEvent.change(to, { target: { value: "2026-12-02" } });
  expect(from).toBeValid();
  expect(to).toBeValid();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(load).toHaveBeenCalledTimes(1);
  press("全部日期");
  await screen.findByText("重试");
  press("重试");
  await screen.findByText("当前范围没有用量记录。");
  await act(async () => release(report));
  expect(screen.queryByText("共 10 条")).toBeNull();
  expect(screen.getByText("当前范围没有用量记录。")).toBeVisible();
});

it("日期输入不替换生效的近七天，确认后保留筛选，全部日期允许两个空值", async () => {
  const queries: URLSearchParams[] = [];
  openUsage(async params => { queries.push(params); return report; });
  const member = within(await screen.findByRole("region", { name: "用量排行" })).getByRole("button", { name: /小雨/ });
  fireEvent.click(member);
  await screen.findByText("共 10 条");
  const from = screen.getByLabelText("开始日期");
  const to = screen.getByLabelText("结束日期");
  const update = (input: HTMLElement, value: string) => fireEvent.change(input, { target: { value } });
  const applied = [queries[0].get("from"), queries[0].get("to")].join(" 至 ");
  update(from, "2026-08-15");
  update(to, "2026-08-18");
  expect(screen.getByText(/尚未应用/)).toHaveTextContent(applied);
  expect(screen.getByRole("button", { name: "近 7 天" })).toHaveAttribute("aria-pressed", "true");
  fireEvent.blur(to);
  expect(queries).toHaveLength(2);
  to.focus();
  press("查询");
  expect(to).toHaveFocus();
  expect(Object.fromEntries(queries.at(-1)!)).toMatchObject({ from: "2026-08-15", to: "2026-08-18", member_id: "m3" });
  expect(screen.queryByText(/尚未应用/)).toBeNull();
  await screen.findByText("共 10 条");
  press("全部日期");
  expect(queries.at(-1)?.has("from")).toBe(false);
  expect(queries.at(-1)?.has("to")).toBe(false);
  expect(from).toHaveValue("");
  expect(to).toHaveValue("");
  expect(from).not.toBeRequired();
  expect(to).not.toBeRequired();
  update(from, "2026-09-07");
  expect(to).toBeRequired();
  press("查询");
  expect(queries).toHaveLength(4);
  await screen.findByText("共 10 条");
});

it("删除条件回到相邻项，最后一项移除后焦点和原排行维度一起恢复", async () => {
  const queries: URLSearchParams[] = [];
  openUsage(async params => { queries.push(params); return report; });
  async function pick(dimension: string, name: RegExp) {
    fireEvent.change(await screen.findByLabelText("排行维度"), { target: { value: dimension } });
    fireEvent.click(within(screen.getByRole("region", { name: "用量排行" })).getByRole("button", { name }));
    await screen.findByText("共 10 条");
  }
  await pick("channel", /结算/);
  await pick("model", /local/);
  const remove = screen.getByRole("button", { name: /移除.*模型.*local/ });
  expect(remove).toHaveFocus();
  fireEvent.click(remove);
  const remaining = screen.getByRole("button", { name: /移除.*频道.*结算.*日常/ });
  expect(remaining).toHaveFocus();
  expect(queries.at(-1)?.get("project_id")).toBe("p2");
  expect(queries.at(-1)?.get("channel_id")).toBe("c7");
  expect(queries.at(-1)?.has("model")).toBe(false);
  expect(screen.queryByRole("button", { name: "清除维度筛选" })).toBeNull();
  fireEvent.click(remaining);
  const rank = await screen.findByLabelText("排行维度");
  expect(rank).toHaveFocus();
  expect(rank).toHaveValue("model");
  expect(queries.at(-1)?.has("project_id")).toBe(false);
});

it("后页加载或失败仍可返回，重试保留原游标，回到首页时忽略迟到的后页", async () => {
  let finish!: (page: UsageReport) => void;
  const late = new Promise<UsageReport>(resolve => { finish = resolve; });
  const calls: URLSearchParams[] = [];
  const load = vi.fn(async (params: URLSearchParams) => {
    calls.push(params);
    if (!params.has("before")) return { ...report, next_cursor: "q+2?" };
    if (calls.length === 2) throw new Error("读取中断");
    return late;
  });
  openUsage(load);
  fireEvent.click(await screen.findByRole("button", { name: "下一页" }));
  await screen.findByRole("alert");
  const controls = within(screen.getByRole("navigation", { name: "用量明细分页" }));
  expect(controls.queryByRole("button", { name: "下一页" })).toBeNull();
  expect(screen.getByRole("button", { name: "上一页" })).toBeEnabled();
  expect(screen.getByText("共 10 条")).toBeVisible();
  expect(screen.queryByText("此页已无记录。")).toBeNull();
  press("重试");
  expect(screen.getByText("正在读取用量明细…")).toBeVisible();
  expect(calls[2].toString()).toBe(calls[1].toString());
  expect(calls[2].get("before")).toBe("q+2?");
  press("上一页");
  await screen.findByText("小雨 local/模型 A+B");
  await act(async () => finish({ ...report, items: [] }));
  expect(screen.queryByText("此页已无记录。")).toBeNull();
  await waitFor(() => expect(load).toHaveBeenCalledTimes(4));
});

it("在后页激活日期段只替换日期，保留成员并回到日期与首页，无日期时仍能比较排行", async () => {
  const queries: URLSearchParams[] = [];
  openUsage(async params => {
    queries.push(params);
    const filtered = params.get("from") === "2026-06-14" && params.get("to") === "2026-06-14";
    return { ...report, days: filtered ? null : [{ ...totals, date: "2026-06-14" }], next_cursor: params.has("before") ? "" : "details" };
  });
  fireEvent.click(await screen.findByRole("button", { name: /小雨/ }));
  fireEvent.click(await screen.findByRole("button", { name: "下一页" }));
  await screen.findByRole("button", { name: "上一页" });
  press("2026-06-14，2,000 Token");
  expect(screen.getByLabelText("开始日期")).toHaveFocus();
  expect(await screen.findByRole("region", { name: "用量排行" })).toBeVisible();
  expect(screen.queryByRole("region", { name: "用量趋势" })).toBeNull();
  expect(queries).toHaveLength(4);
  expect(queries[2].get("before")).toBe("details");
  expect(Object.fromEntries(queries[3])).toEqual({ member_id: "m3", limit: "20", from: "2026-06-14", to: "2026-06-14" });
});

it("恢复链接只读取已应用的日期和可分享的对象，不发送敏感筛选或草稿", async () => {
  const id = "a".repeat(32);
  history.replaceState(null, "", "/#aw?page=usage&from=2026-12-01&to=2026-12-03&rank=channel&project=" + id + "&account=private&model=local&session=secret");
  const reads: URLSearchParams[] = [];
  try {
    openUsage(async query => { reads.push(query); return report; });
    const rank = await screen.findByLabelText("排行维度");
    expect(rank).toHaveValue("channel");
    expect(reads).toHaveLength(1);
    expect(Object.fromEntries(reads[0])).toEqual({ limit: "20", from: "2026-12-01", to: "2026-12-03", project_id: id });
    const applied = location.hash;
    expect(applied).not.toMatch(/private|local|secret/);
    fireEvent.change(screen.getByLabelText("开始日期"), { target: { value: "2026-11-29" } });
    expect(location.hash).toBe(applied);
    expect(reads).toHaveLength(1);
    fireEvent.change(rank, { target: { value: "model" } });
    expect(location.hash).toContain("rank=model");
    expect(reads).toHaveLength(1);
    act(() => {
      history.replaceState(null, "", "/#aw?page=usage&from=2026-02-30&to=2026-12-03&rank=unknown");
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    await waitFor(() => expect(reads).toHaveLength(2));
    expect(reads[1].get("from")).not.toBe("2026-02-30");
    expect(reads[1].has("project_id")).toBe(false);
    expect(await screen.findByLabelText("排行维度")).toHaveValue("member");
  } finally {
    history.replaceState(null, "", "/");
  }
});

it("日历只填写草稿，查询后才写链接，返回时丢弃未选完的范围", async () => {
  history.replaceState(null, "", "/#aw?page=usage&from=2026-11-23&to=2026-11-30");
  const reads: URLSearchParams[] = [];
  try {
    openUsage(async query => { reads.push(query); return report; });
    await screen.findByText("共 10 条");
    const initial = location.hash;
    press("日历选取");
    press("2026-11-16");
    expect(screen.getByLabelText("开始日期")).toHaveValue("2026-11-23");
    press("下个月");
    press("2026-12-23");
    expect(screen.getByLabelText("开始日期")).toHaveValue("2026-11-16");
    expect(screen.getByLabelText("结束日期")).toHaveValue("2026-12-23");
    expect(screen.getByText(/尚未应用/)).toHaveTextContent("2026-11-23 至 2026-11-30");
    expect(reads).toHaveLength(1);
    expect(location.hash).toBe(initial);
    press("查询");
    await screen.findByText("共 10 条");
    expect(reads).toHaveLength(2);
    expect(Object.fromEntries(reads[1])).toMatchObject({ from: "2026-11-16", to: "2026-12-23" });
    expect(location.hash).toContain("from=2026-11-16&to=2026-12-23");
    press("日历选取");
    press("2026-11-10");
    act(() => {
      history.replaceState(null, "", "/" + initial);
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    await screen.findByText("共 10 条");
    expect(screen.queryByRole("dialog", { name: "日历选取" })).toBeNull();
    expect(screen.getByLabelText("开始日期")).toHaveValue("2026-11-23");
    expect(screen.getByLabelText("结束日期")).toHaveValue("2026-11-30");
    expect(reads).toHaveLength(3);
    expect(Object.fromEntries(reads[2])).toEqual(Object.fromEntries(reads[0]));
  } finally {
    history.replaceState(null, "", "/");
  }
});

it("点击已选预设重试失败的请求，并丢弃日期草稿", async () => {
  const load = vi.fn().mockRejectedValueOnce(new Error("offline")).mockResolvedValueOnce(report);
  openUsage(load);
  await screen.findByText("重试");
  fireEvent.change(screen.getByLabelText("开始日期"), { target: { value: "2020-02-28" } });
  press("近 7 天");
  await screen.findByText("共 10 条");
  expect(load).toHaveBeenCalledTimes(2);
  expect(screen.queryByText(/尚未应用/)).toBeNull();
  expect(screen.getByLabelText("开始日期")).toHaveValue(load.mock.calls[0][0].get("from"));
});
