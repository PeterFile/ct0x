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
  const view = render(<WorkspaceUsage context={{ members: [], revision: 0, request: request as ApiRequest, onMessageJump: jump }} />);
  return { jump, request, ...view };
}

const press = (name: string | RegExp) => fireEvent.click(screen.getByRole("button", { name }));
const pickTile = (name: string | RegExp) => {
  const region = screen.getByRole("region", { name: "Token 分布" });
  fireEvent.click(within(region).getByRole("option", { name }));
};

it("工作区用量以无框摘要带展示实报费用、隐藏缺报项，展开明细可定位原话与查看技术标识", async () => {
  const { jump } = openUsage(async () => ({ ...report, totals: { ...totals, estimated_costs: 0, estimated_usd: 0 } }));
  const summary = within(await screen.findByRole("group", { name: "累计用量" }));
  expect(summary.getByText("2K")).toHaveAccessibleDescription("2,000 Token");
  expect(screen.getByText("8 次调用 2 条汇总")).toBeVisible();
  expect(summary.getByText("实际费用").nextElementSibling).toHaveTextContent(/^\$0\.00$/);
  expect(summary.getByText("订阅等价").nextElementSibling).toHaveTextContent(/^\$0\.0011$/);
  expect(summary.getByText("费用未知").nextElementSibling).toHaveTextContent("3 条");
  expect(summary.queryByText("估算费用")).toBeNull();
  expect(summary.queryByText("未提供")).toBeNull();
  expect(screen.queryByText(/轮差额/)).toBeNull();
  expect(screen.getByText("16 Token")).toBeVisible();
  expect(screen.getByRole("button", { name: "定位消息" })).not.toBeVisible();
  expect(screen.queryByText(/模型调用/)).toBeNull();
  fireEvent.click(screen.getByText("小雨 local/模型 A+B"));
  expect(screen.getByRole("button", { name: "定位消息" })).toBeVisible();
  expect(screen.getByText("账号 开发组")).toBeVisible();
  expect(screen.getByText("任务 导出年报")).toBeVisible();
  fireEvent.click(screen.getByText("查看技术标识"));
  expect(screen.getByText("s5")).toBeVisible();
  expect(screen.getByText("r")).toBeVisible();
  press("查看答复");
  press("定位消息");
  expect(jump.mock.calls).toEqual(["answer", "original"].map(message_id => [{ project_id: "p2", channel_id: "c7", message_id }]));
});

it("顶层在用量统计与预算与价格两个页签间切换，并将 tab 持久化到 URL", async () => {
  history.replaceState(null, "", "/#aw?page=usage");
  try {
    const { request } = openUsage(async () => report);
    await screen.findByRole("group", { name: "累计用量" });
    expect(location.hash).not.toContain("tab=");
    expect(request).not.toHaveBeenCalledWith("/api/v1/me/budgets", expect.anything());
    fireEvent.click(screen.getByRole("tab", { name: "预算与价格" }));
    await screen.findByRole("region", { name: "当前预算" });
    expect(location.hash).toContain("tab=budgets");
    expect(request).toHaveBeenCalledWith("/api/v1/me/budgets", expect.anything());
    fireEvent.click(screen.getByRole("tab", { name: "用量统计" }));
    await screen.findByRole("group", { name: "累计用量" });
    expect(location.hash).not.toContain("tab=");
    act(() => {
      history.replaceState(null, "", "/#aw?page=usage&tab=budgets");
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    await screen.findByRole("region", { name: "当前预算" });
  } finally {
    history.replaceState(null, "", "/");
  }
});

it.each(["已连接", "离线", "连接停滞"])("从链接进入用量时只读一次，后续更新仍会刷新，%s", async state => {
  vi.useFakeTimers();
  history.replaceState(null, "", "/#aw?page=usage&rank=channel&range=all");
  try {
    const request = vi.fn().mockResolvedValue(report);
    const context = { revision: 0, members: [], request };
    const view = render(<WorkspaceUsage context={{ ...context, usageConnecting: true }} />);
    expect(request).not.toHaveBeenCalled();
    expect(screen.getByText("正在读取用量…")).toBeInTheDocument();
    expect(screen.queryByText("当前范围没有用量记录。")).toBeNull();
    const revision = state === "已连接" ? 1 : 0;
    if (state === "连接停滞") {
      await act(async () => { await vi.advanceTimersByTimeAsync(1000); });
    } else {
      view.rerender(<WorkspaceUsage context={{ ...context, revision, usageConnecting: false }} />);
    }
    await act(async () => { await vi.advanceTimersByTimeAsync(1000); });
    expect(request).toHaveBeenCalledTimes(1);
    expect(request).toHaveBeenCalledWith("/api/v1/me/usage?limit=20", expect.anything());
    expect(screen.getByLabelText("排行维度")).toHaveValue("channel");
    await act(async () => {
      view.rerender(<WorkspaceUsage context={{ ...context, revision: revision + 1, usageConnecting: false }} />);
    });
    expect(request).toHaveBeenCalledTimes(2);
  } finally {
    history.replaceState(null, "", "/");
    vi.useRealTimers();
  }
});

it("初次加载渲染 usage 骨架屏而非纯文本，无费用数据时整块隐藏费用区", async () => {
  let release!: (value: UsageReport) => void;
  const { container } = openUsage(() => new Promise<UsageReport>(resolve => { release = resolve; }));
  expect(container.querySelector('.read-skeleton[data-kind="usage"]')).not.toBeNull();
  expect(screen.queryByLabelText("开始日期")).toBeNull();
  expect(screen.queryByRole("button", { name: "查询" })).toBeNull();
  await act(async () => release({
    ...report,
    totals: { ...totals, actual_costs: 0, estimated_costs: 0, subscription_costs: 0, unknown_costs: 10 },
  }));
  const group = await screen.findByRole("group", { name: "累计用量" });
  const summary = within(group);
  expect(group.querySelector(".usage-costs")).toBeNull();
  expect(group.querySelector(".usage-bar")).toBeNull();
  expect(summary.queryByText(/未提供|费用未知|\$/)).toBeNull();
  expect(summary.getByText("输出").nextElementSibling).toHaveTextContent("304");
});

const privateCall: UsageRow = {
  ...call, direct_chat_id: "personal", bot_id: "bot", channel_id: undefined, channel_name: "访谈笔记",
  member_id: "", member_name: "林青", project_id: "", project_name: "", task_id: undefined, task_title: undefined,
};

it("无项目与关联项目的私聊不使用斜杠拼接与重复模型调用，展开后按会话定位原消息和答复", async () => {
  const bound = { ...privateCall, id: "r:2", direct_chat_id: "bound", project_id: "p2", project_name: "结算" };
  const { jump } = openUsage(async () => ({ ...report, items: [privateCall, bound] }));
  const list = within(await screen.findByRole("region", { name: "用量明细" }));
  expect(list.getAllByText("私聊 访谈笔记")).toHaveLength(2);
  expect(list.getByText("结算")).toBeVisible();
  expect(list.queryByText(/ \/ /)).toBeNull();
  expect(list.queryByText(/模型调用/)).toBeNull();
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
  pickTile(name);
  expect(await screen.findByRole("alert")).toHaveTextContent("用量明细与当前筛选范围不符");
  expect(screen.queryByText(/访谈笔记/)).toBeNull();
  expect(screen.queryByRole("button", { name: "定位消息" })).toBeNull();
});

it("项目筛选保留本项目关联的私聊并可在展开后按私聊定位", async () => {
  const { jump } = openUsage(async () => ({ ...report, items: [{ ...privateCall, project_id: "p2", project_name: "结算" }] }));
  fireEvent.change(await screen.findByLabelText("排行维度"), { target: { value: "project" } });
  pickTile(/结算/);
  fireEvent.click(await screen.findByText("林青 local/模型 A+B"));
  press("定位消息");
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

it("正数小于显示精度时写上界，费用未知为零时不展示噪音项，展开保留原记录时间", async () => {
  openUsage(async () => ({ ...report, totals: { ...totals, actual_usd: 0.0000000003, unknown_costs: 0 } }));
  const group = await screen.findByRole("group", { name: "累计用量" });
  const summary = within(group);
  expect(summary.getByText("实际费用").nextElementSibling).toHaveTextContent("< $0.00000001");
  expect(summary.queryByText("费用未知")).toBeNull();
  expect(summary.getByText("缓存写入").nextElementSibling).toHaveTextContent("≥ 76");
  expect(summary.getByText(/2 条记录未拆分缓存写入/)).toBeVisible();
  fireEvent.click(screen.getByText("小雨 local/模型 A+B"));
  const time = screen.getByRole("region", { name: "用量明细" }).querySelector("time[datetime]")!;
  expect(time).toHaveAttribute("datetime", call.time);
  expect(time.closest("button")).toHaveAccessibleDescription(call.time);
});

it("从七维矩形图组合筛选，同名频道带正确项目，空模型单独查询，再次点击同一色块取消筛选", async () => {
  const queries: URLSearchParams[] = [];
  openUsage(async params => { queries.push(params); return report; });
  for (const [dimension, name, field, value] of [
    ["channel", /结算/, "channel_id", "c7"], ["member", /小雨/, "member_id", "m3"],
    ["task", /年报/, "task_id", "t8"], ["model", /local/, "model", call.model],
    ["account", /开发组/, "account_id", "account-1"],
    ["session", /s5/, "session_id", "s5"], ["project", /结算/, "project_id", "p2"],
  ] as const) {
    fireEvent.change(await screen.findByLabelText("排行维度"), { target: { value: dimension } });
    pickTile(name);
    expect(queries.at(-1)?.get(field)).toBe(value);
    expect(queries.at(-1)?.get("project_id")).toBe("p2");
  }
  await screen.findByRole("region", { name: "Token 分布" });
  pickTile(/结算/);
  expect(screen.queryByRole("button", { name: /移除项目 结算/ })).toBeNull();
  expect(queries.at(-1)?.get("project_id")).toBe("p2");
  press("清除维度筛选");
  fireEvent.change(await screen.findByLabelText("排行维度"), { target: { value: "model" } });
  pickTile(/未报告模型/);
  expect(queries.at(-1)?.get("model")).toBe("");
  expect(queries.at(-1)?.has("project_id")).toBe(false);
  await screen.findByRole("region", { name: "Token 分布" });
  pickTile(/未报告模型/);
  expect(queries.at(-1)?.has("model")).toBe(false);
});

it("单项分布也绘制全宽矩形图，不显示重复列表、ID 按钮或序号前缀，维度为空时保留选择器", async () => {
  const load = vi.fn(async () => ({ ...report, rankings: { member: [share("abcdef012345", "小雨")], task: [] } }));
  openUsage(load);
  const region = await screen.findByRole("region", { name: "Token 分布" });
  const view = within(region);
  const tile = view.getByRole("option", { name: "小雨，Token 2,000，占比 100%" });
  expect(tile).toBeVisible();
  expect(region.querySelector("ol, figcaption, code, .ranking-identifiers")).toBeNull();
  expect(view.queryByRole("button", { name: "显示完整标识" })).toBeNull();
  expect(view.queryByText(/abcdef012345/)).toBeNull();
  const dimension = view.getByLabelText("排行维度");
  dimension.focus();
  fireEvent.change(dimension, { target: { value: "task" } });
  await waitFor(() => expect(view.getByText("当前范围没有关联任务。")).toBeVisible());
  expect(dimension).toHaveValue("task");
  expect(dimension).toHaveFocus();
  expect(view.queryByRole("listbox")).toBeNull();
  expect(screen.getByRole("region", { name: "用量明细" })).toBeVisible();
  fireEvent.change(dimension, { target: { value: "member" } });
  expect(view.getByRole("option", { name: "小雨，Token 2,000，占比 100%" })).toBeVisible();
  expect(load).toHaveBeenCalledTimes(1);
});

it("重名矩形图保留项目路径与前缀区分、不含序号前缀，点选后可切换筛选", async () => {
  const queries: URLSearchParams[] = [];
  const source = { project_id: "p1", channel_name: "读书" };
  const first = share("abcde1239m/1", "小雨", source);
  const second = share("abcde1238m/2", "小雨", { ...source, input: 220 });
  openUsage(async params => {
    queries.push(params);
    return { ...report, rankings: { member: [first, second] } };
  });
  const chart = within(await screen.findByRole("listbox", { name: "成员 Token 占比" }));
  const tiles = chart.getAllByRole("option");
  expect(tiles).toHaveLength(2);
  expect(tiles[0]).toHaveAccessibleName("小雨，p1 读书 abcde1239，Token 2,000，占比 67%");
  expect(tiles[1]).toHaveAccessibleName("小雨，p1 读书 abcde1238，Token 1,000，占比 33%");
  const area = (tile: HTMLElement) => parseFloat(tile.style.width) * parseFloat(tile.style.height);
  expect(area(tiles[1]) / area(tiles[0])).toBeCloseTo(0.5, 2);
  fireEvent.click(tiles[1]);
  expect(queries.at(-1)?.get("member_id")).toBe(second.id);
  expect(await screen.findByRole("button", { name: /移除.*小雨 abcde1238/ })).toBeVisible();
  const refreshed = within(await screen.findByRole("listbox", { name: "成员 Token 占比" })).getAllByRole("option");
  expect(refreshed[1]).toHaveAttribute("aria-selected", "true");
  fireEvent.click(refreshed[0]);
  expect(queries.at(-1)?.getAll("member_id")).toEqual([first.id]);
  expect(queries).toHaveLength(3);
});

it("存在零消耗条目时在矩形图下方静默提示，全零维度显示空态", async () => {
  const zero = { input: 0, output: 0, cache_read: 0, cache_write: 0 };
  const rows = ["abcdef12123", "abcdef12234"].map(id => share(id, id, { ...zero, member_name: "小雨" }));
  openUsage(async () => ({
    ...report,
    rankings: {
      member: [share("one", "一组", { input: 16537433203783 }), share("two", "二组", { ...zero, cache_read: 1 }), share("empty", "无用量", zero)],
      session: rows,
    },
  }));
  const region = await screen.findByRole("region", { name: "Token 分布" });
  const chart = within(region).getByRole("listbox", { name: "成员 Token 占比" });
  const tiles = within(chart).getAllByRole("option");
  expect(tiles).toHaveLength(2);
  expect(within(region).getByText("另有 1 项无消耗")).toBeVisible();
  act(() => tiles[0].focus());
  fireEvent.keyDown(tiles[0], { key: "ArrowRight" });
  expect(tiles[1]).toHaveFocus();
  expect(screen.getByRole("tooltip")).toHaveTextContent("二组Token1占比<1%");
  fireEvent.change(within(region).getByLabelText("排行维度"), { target: { value: "session" } });
  expect(within(region).queryByRole("listbox")).toBeNull();
  expect(within(region).getByText("当前范围的会话均无 Token 消耗。")).toBeVisible();
});

it("用量明细默认显示前 10 条并提供显示更多，翻页保留旧行不闪白，压缩记录不显示费用未知噪音", async () => {
  const twenty = Array.from({ length: 20 }, (_, i) => ({
    ...call, id: `r:${i + 1}`, member_name: `成员${i + 1}`, cost_basis: "unknown" as const, cost_usd: undefined,
  }));
  let releasePage2!: (value: UsageReport) => void;
  const page2 = new Promise<UsageReport>(resolve => { releasePage2 = resolve; });
  const queries: URLSearchParams[] = [];
  openUsage(async params => {
    queries.push(params);
    return params.has("before") ? page2 : { ...report, items: twenty, totals: { ...totals, calls: 25, aggregates: 0 }, next_cursor: "page+2?" };
  });
  const list = within(await screen.findByRole("region", { name: "用量明细" }));
  expect(list.getAllByText(/成员\d+ local\/模型 A\+B/)).toHaveLength(10);
  expect(list.queryByText("费用未知")).toBeNull();
  fireEvent.click(list.getByRole("button", { name: "显示更多" }));
  expect(list.getAllByText(/成员\d+ local\/模型 A\+B/)).toHaveLength(20);
  expect(list.queryByRole("button", { name: "显示更多" })).toBeNull();
  press("下一页");
  expect(screen.getByRole("region", { name: "用量明细" })).toHaveAttribute("aria-busy", "true");
  expect(list.getAllByText(/成员\d+ local\/模型 A\+B/)).toHaveLength(20);
  expect(list.getByText("正在读取用量明细…")).toBeVisible();
  await act(async () => releasePage2({
    ...report,
    totals: { ...totals, calls: 25, aggregates: 0 },
    items: [{
      ...call, id: "old", kind: "compaction", run_id: undefined, task_id: undefined, message_id: undefined, reply_message_id: undefined,
      cache_write_unknown: true, cache_write: 0, cost_basis: "unknown", cost_usd: undefined,
    }],
  }));
  expect(await screen.findByText("会话压缩")).toBeVisible();
  expect(queries.at(-1)?.get("before")).toBe("page+2?");
  fireEvent.click(screen.getByText("小雨 local/模型 A+B"));
  expect(screen.getByText("暂不可用")).toBeVisible();
  expect(screen.queryByRole("button", { name: "定位消息" })).toBeNull();
  press("近 30 天");
  expect(await screen.findByText("成员1 local/模型 A+B")).toBeVisible();
  expect(queries.at(-1)?.has("before")).toBe(false);
  expect(screen.queryByText("上一页")).toBeNull();
});

it("空态在非全部日期时提供查看全部日期按钮，存在筛选时提供清除筛选按钮", async () => {
  const queries: URLSearchParams[] = [];
  openUsage(async params => {
    queries.push(params);
    if (params.has("member_id") || params.has("from")) {
      return { ...report, totals: { ...totals, calls: 0, aggregates: 0 }, items: [] };
    }
    return report;
  });
  await screen.findByText("当前范围没有用量记录。");
  press("查看全部日期");
  await screen.findByText("共 10 条");
  expect(queries.at(-1)?.has("from")).toBe(false);
  pickTile(/小雨/);
  await screen.findByText("当前范围没有用量记录。");
  press("清除筛选");
  await screen.findByText("共 10 条");
  expect(queries.at(-1)?.has("member_id")).toBe(false);
});

it("下滚时保留生效日期与成员路径且不使用斜杠，点击返回日期控件", async () => {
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
    await screen.findByRole("listbox", { name: "成员 Token 占比" });
    pickTile(/小雨/);
    await screen.findByRole("group", { name: "累计用量" });
    expect(screen.queryByRole("button", { name: /返回用量筛选/ })).toBeNull();
    act(() => scrolled(true));
    const current = screen.getByRole("button", { name: /返回用量筛选.*结算 日常 小雨.*2,000 Token/ });
    expect(current).not.toHaveTextContent("/");
    fireEvent.click(current);
    expect(screen.getByRole("button", { name: "日历选取" })).toHaveFocus();
    act(() => scrolled(false));
    expect(screen.queryByRole("button", { name: /返回用量筛选/ })).toBeNull();
    expect(load).toHaveBeenCalledTimes(2);
    unmount();
    expect(disconnect).toHaveBeenCalled();
  } finally {
    vi.unstubAllGlobals();
  }
});

it("大额 Token 保留精确提示，宽金额按原精度和字段标记 data-long", async () => {
  openUsage(async () => ({ ...report, totals: { ...totals, input: 16537433203783, actual_usd: 30579840644.00306 } }));
  const group = within(await screen.findByRole("group", { name: "累计用量" }));
  expect(group.getByText("输入").nextElementSibling).toHaveTextContent("16537.43B");
  expect(group.getByText("输入").nextElementSibling).toHaveAccessibleDescription("16,537,433,203,783 Token");
  expect(group.getByText("实际费用").parentElement).toHaveAttribute("data-long", "true");
  expect(group.getByText("输出").parentElement).not.toHaveAttribute("data-long");
});

it("过期响应不覆盖新筛选，失败后可重试或点击当前预设重试", async () => {
  let release!: (value: UsageReport) => void;
  const delayed = new Promise<UsageReport>(resolve => { release = resolve; });
  const load = vi.fn()
    .mockReturnValueOnce(delayed)
    .mockRejectedValueOnce(new Error("offline"))
    .mockResolvedValueOnce({ ...report, totals: { ...totals, calls: 0, aggregates: 0 }, items: [] });
  openUsage(load);
  press("全部日期");
  await screen.findByRole("button", { name: "重新读取用量" });
  press("重新读取用量");
  await screen.findByText("当前范围没有用量记录。");
  await act(async () => release(report));
  expect(screen.queryByText("共 10 条")).toBeNull();
  expect(screen.getByText("当前范围没有用量记录。")).toBeVisible();
});

it("日历选完区间后立即应用并写入链接，后退恢复原范围", async () => {
  history.replaceState(null, "", "/#aw?page=usage&from=2026-11-23&to=2026-11-30");
  const reads: URLSearchParams[] = [];
  try {
    openUsage(async query => { reads.push(query); return report; });
    await screen.findByText("共 10 条");
    const initial = location.hash;
    press("日历选取");
    press("2026-11-16");
    expect(reads).toHaveLength(1);
    expect(location.hash).toBe(initial);
    press("下个月");
    press("2026-12-23");
    await waitFor(() => expect(reads).toHaveLength(2));
    expect(Object.fromEntries(reads[1])).toMatchObject({ from: "2026-11-16", to: "2026-12-23" });
    expect(location.hash).toContain("from=2026-11-16&to=2026-12-23");
    press("日历选取");
    press("2026-11-10");
    act(() => {
      history.replaceState(null, "", "/" + initial);
      window.dispatchEvent(new PopStateEvent("popstate"));
    });
    await waitFor(() => expect(reads).toHaveLength(3));
    expect(screen.queryByRole("dialog", { name: "日历选取" })).toBeNull();
    expect(Object.fromEntries(reads[2])).toEqual(Object.fromEntries(reads[0]));
  } finally {
    history.replaceState(null, "", "/");
  }
});

it("全部七个维度筛选、模型名称与非 32 位标识均写入 URL 并支持恢复与 popstate", async () => {
  const id = "a".repeat(32);
  history.replaceState(null, "", "/#aw?page=usage&from=2026-12-01&to=2026-12-03&rank=channel&project=" + id + "&account=host%3Adev&model=local%2F%E6%A8%A1%E5%9E%8B+A%2BB&session=sess-9");
  const reads: URLSearchParams[] = [];
  try {
    openUsage(async query => { reads.push(query); return report; });
    const rank = await screen.findByLabelText("排行维度");
    expect(rank).toHaveValue("channel");
    expect(reads).toHaveLength(1);
    expect(Object.fromEntries(reads[0])).toEqual({
      limit: "20", from: "2026-12-01", to: "2026-12-03",
      project_id: id, account_id: "host:dev", model: "local/模型 A+B", session_id: "sess-9",
    });
    expect(location.hash).toContain("account=host%3Adev");
    expect(location.hash).toContain("session=sess-9");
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
    expect(reads[1].has("account_id")).toBe(false);
    expect(reads[1].has("model")).toBe(false);
    expect(reads[1].has("session_id")).toBe(false);
    expect(await screen.findByLabelText("排行维度")).toHaveValue("member");
  } finally {
    history.replaceState(null, "", "/");
  }
});

it("删除条件回到相邻项，最后一项移除后焦点和原排行维度一起恢复", async () => {
  const queries: URLSearchParams[] = [];
  openUsage(async params => { queries.push(params); return report; });
  async function pick(dimension: string, name: RegExp) {
    fireEvent.change(await screen.findByLabelText("排行维度"), { target: { value: dimension } });
    pickTile(name);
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

it("在后页激活趋势日期段只替换日期，保留成员并回到日期控件与首页，无趋势时仍保留分布", async () => {
  const queries: URLSearchParams[] = [];
  openUsage(async params => {
    queries.push(params);
    const filtered = params.get("from") === "2026-06-14" && params.get("to") === "2026-06-14";
    return { ...report, days: filtered ? null : [{ ...totals, date: "2026-06-14" }], next_cursor: params.has("before") ? "" : "details" };
  });
  await screen.findByRole("listbox", { name: "成员 Token 占比" });
  pickTile(/小雨/);
  fireEvent.click(await screen.findByRole("button", { name: "下一页" }));
  await screen.findByRole("button", { name: "上一页" });
  press("2026-06-14，2,000 Token");
  expect(screen.getByRole("button", { name: "日历选取" })).toHaveFocus();
  expect(await screen.findByRole("region", { name: "Token 分布" })).toBeVisible();
  expect(screen.queryByRole("region", { name: "用量趋势" })).toBeNull();
  expect(queries).toHaveLength(4);
  expect(queries[2].get("before")).toBe("details");
  expect(Object.fromEntries(queries[3])).toEqual({ member_id: "m3", limit: "20", from: "2026-06-14", to: "2026-06-14" });
});

it("点击已选预设重试失败的请求", async () => {
  const load = vi.fn().mockRejectedValueOnce(new Error("offline")).mockResolvedValueOnce(report);
  openUsage(load);
  await screen.findByRole("button", { name: "重新读取用量" });
  press("近 7 天");
  await screen.findByText("共 10 条");
  expect(load).toHaveBeenCalledTimes(2);
});
