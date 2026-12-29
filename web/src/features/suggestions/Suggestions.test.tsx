import { setLocale } from "../../i18n";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { pendingWrites, request } from "../../api/client";
import { grantsPath, inspectionsPath, suggestionsPath, type InspectionGrant, type Suggestion } from "../../api/suggestions";
import type { Project } from "../../api/types";
import { stubDialogMethods } from "../../test/dialog";
import { writeDetails } from "../workspace/writeDetails";
import { Suggestions } from "./Suggestions";

stubDialogMethods();

const date = "2026-12-27T06:00:00Z";
const target = { project_id: "p", channel_id: "c", bot_id: "b", member_id: "m", provider_id: "test", model: "review" };
const grant: InspectionGrant = { ...target, id: "g", created_at: date };
const project: Project = { id: "p", name: "清单", created_at: date, node_id: "node", workspace_id: "workspace" };
const item: Suggestion = {
  ...target, id: "a", grant_id: grant.id, inspection_id: "run", title: "补齐库存校验",
  reason: "请查看 [说明](https://example.org/) <script>code</script>", status: "pending",
  created_at: date, last_seen_at: date, seen_count: 2, version: 4,
  evidence: { kind: "code", path: "src/stock.go", line: 3, text: "TODO: 检查负库存" },
};
const accepted: Suggestion = { ...item, status: "accepted", task_id: "created" };
const run = {
  ...target, id: "run", grant_id: grant.id, started_at: date, state: "succeeded", found: 1,
  added: 0, files_read: 1, source_count: 1, reserved_usd: 0.2, actual_usd: 0.01,
};
const requestPath = suggestionsPath + "/a/actions";
const button = (name: string | RegExp) => screen.getByRole("button", { name });
const tab = (name: string) => screen.getByRole("tab", { name });
const choose = (name: string, value: string) => fireEvent.change(screen.getByRole("combobox", { name }), { target: { value } });
const page = (items: unknown[]) => Response.json({ items });
const denied = (message: string) => Response.json({ error: { message } }, { status: 409 });

type Call = { path: string; method: string; body?: unknown; params: URLSearchParams; key: string | null };

function mount(handle?: (call: Call) => Response | undefined, projectError?: string) {
  const writes: Call[] = [];
  const onLocate = vi.fn();
  const onAccepted = vi.fn();
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    const { pathname: path, searchParams: params } = new URL(url, "http://localhost");
    const call: Call = {
      path, params, method: init.method!, body: init.body && JSON.parse(String(init.body)),
      key: new Headers(init.headers).get("Idempotency-Key"),
    };
    if (init.method !== "GET") writes.push(call);
    const response = handle?.(call);
    if (response) return response;
    if (init.method !== "GET") throw Error(path);
    if (path === "/api/v1/bots") return page([{ id: "b", name: "核对员" }]);
    if (path === "/api/v1/projects/p/channels") return page([{ project_id: "p", id: "c", name: "库存" }]);
    if (path === "/api/v1/projects/q/channels") return page([]);
    if (path === "/api/v1/projects/p/channels/c/members") {
      const member = { ...target, id: "m", name: "核对员", status: "active" };
      return page([member, { ...member, id: "left", status: "left", name: "已离开" },
        { ...member, id: "local", name: "临时成员", task_id: "task" }, { ...member, id: "none", name: "未配置", model: "" }]);
    }
    if (path === "/api/v1/me/budgets") return Response.json({
      rates: [{ provider_id: "test", model: "review", input_usd_per_million: 10, output_usd_per_million: 20 }],
      limits: [{ scope: "workspace", remaining_usd: 4.2, limit_usd: 6 },
        { scope: "member", target_id: "m", remaining_usd: 2, limit_usd: 3 },
        { scope: "project", target_id: "q", remaining_usd: 77, limit_usd: 99 }],
    });
    if (path === grantsPath) return Response.json([]);
    if (path === inspectionsPath || path === suggestionsPath) return page([]);
    throw Error(path);
  });
  const trigger = document.createElement("button");
  const view = render(<Suggestions projects={[project, { ...project, id: "q", name: "对账" }]} projectError={projectError} trigger={trigger}
    revision={0} onRefresh={vi.fn()} onClose={vi.fn()} onLocate={onLocate} onAccepted={onAccepted} />);
  return { writes, onLocate, onAccepted, ...view };
}

afterEach(() => { vi.unstubAllGlobals(); localStorage.clear(); });

it("英文界面的建议筛选仍按原有状态查询并保留项目名称", async () => {
  await setLocale("en-US");
  try {
    const statuses: string[] = [];
    const { writes } = mount(({ path, params }) => {
      if (path === suggestionsPath) statuses.push(params.get("status")!);
    });
    await screen.findByText("No suggestions pending review");
    expect(screen.getByRole("option", { name: "清单" })).toBeInTheDocument();
    fireEvent.click(tab("Deferred"));
    await screen.findByText("No deferred suggestions");
    expect(statuses).toEqual(["pending", "deferred"]);
    expect(writes).toHaveLength(0);
  } finally {
    await setLocale("zh-CN");
  }
});

it("项目、Bot 和频道错误分别播报，切换建议状态保留项目和静默空结果", async () => {
  const { writes } = mount(({ path }) => {
    if (path === "/api/v1/bots") return denied("目录不可读");
    if (path === "/api/v1/projects/p/channels") return denied("频道已离线");
  }, "项目列表已过期");
  await screen.findByText("暂无待审阅的建议");
  expect(screen.getAllByRole("alert").map(node => node.textContent)).toEqual([
    "项目读取失败。项目列表已过期", "Bot 名称读取失败。目录不可读", "频道读取失败。频道已离线",
  ]);
  expect(screen.queryByRole("button", { name: /重新读取|重试/ })).toBeNull();
  expect(button("刷新主动建议")).toBeEnabled();
  fireEvent.click(tab("已延后"));
  await screen.findByText("暂无已延后的建议");
  expect(screen.queryByText("暂无待审阅的建议")).toBeNull();
  expect(screen.queryByRole("status")).toBeNull();
  expect(screen.getByRole("combobox", { name: "巡检项目" })).toHaveValue("p");
  expect(writes).toHaveLength(0);
});

it("成员和预算刷新失败保留选择及上次费用，不能新授权或巡检，仍能撤销", async () => {
  let offline = false;
  const { writes } = mount(({ path }) => {
    if (path === grantsPath) return Response.json([{ ...grant, bot_id: "other", member_id: "other" }]);
    if (offline && (path.endsWith("/members") || path === "/api/v1/me/budgets")) {
      return Response.json({ error: { message: "暂时离线" } }, { status: 503 });
    }
  });
  fireEvent.click(button("巡检与授权"));
  fireEvent.click(await screen.findByText("授权其他 Bot"));
  await screen.findByRole("option", { name: "#库存" });
  choose("接收任务的频道", "c");
  await screen.findByRole("option", { name: "核对员" });
  choose("提出并执行建议的 Bot", "m");
  expect(button("授权此项目只读巡检")).toBeEnabled();
  expect(button("立即巡检")).toBeEnabled();
  offline = true;
  fireEvent.click(button("刷新主动建议"));
  await screen.findByText("成员读取失败。暂时离线");
  await screen.findByText("预算读取失败。暂时离线");
  expect(screen.getAllByRole("alert")).toHaveLength(2);
  expect(screen.getByRole("combobox", { name: "提出并执行建议的 Bot" })).toHaveValue("m");
  expect(screen.getByText(/成员日预算/)).toHaveTextContent("$2.00 / $3.00");
  expect(button("授权此项目只读巡检")).toBeDisabled();
  expect(button("立即巡检")).toBeDisabled();
  expect(button("撤销授权")).toBeEnabled();
  expect(screen.queryByRole("button", { name: /重新读取|重试/ })).toBeNull();
  offline = false;
  fireEvent.click(button("刷新主动建议"));
  await waitFor(() => expect(button("授权此项目只读巡检")).toBeEnabled());
  expect(button("立即巡检")).toBeEnabled();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(writes).toHaveLength(0);
});

it("巡检记录不可读时不显示空态，重新读取只查询记录，不发起巡检", async () => {
  const reads: string[] = [];
  const { writes } = mount(({ path }) => {
    reads.push(path);
    if (path === inspectionsPath && reads.filter(value => value === inspectionsPath).length === 1) return denied("记录不可读");
  });
  fireEvent.click(button("巡检与授权"));
  await screen.findByText("记录不可读");
  expect(screen.queryByText("暂无巡检记录")).toBeNull();
  const before = reads.length;
  fireEvent.click(button("重新读取巡检记录"));
  await screen.findByText("暂无巡检记录");
  expect(reads.slice(before)).toEqual([inspectionsPath]);
  expect(within(screen.getByRole("region", { name: "巡检记录" })).queryByRole("status")).toBeNull();
  expect(writes).toHaveLength(0);
});

it("只给所选项目和频道的 Bot 授权，核对模型和预算，手动巡检后可撤权", async () => {
  let granted = false;
  let inspected = false;
  const { writes } = mount(({ path, method }) => {
    if (path === grantsPath && method === "POST") { granted = true; return Response.json(grant); }
    if (path === grantsPath) return Response.json(granted ? [grant] : []);
    if (path === grantsPath + "/g/inspect") { inspected = true; return Response.json(run); }
    if (path === inspectionsPath && inspected) return page([run]);
    if (path === grantsPath + "/g" && method === "DELETE") {
      granted = false;
      return Response.json({ ...grant, revoked_at: date });
    }
  });
  await screen.findByText("暂无待审阅的建议");
  fireEvent.click(button("巡检与授权"));
  const grantButton = () => button("授权此项目只读巡检");
  await screen.findByRole("option", { name: "#库存" });
  expect(grantButton()).toBeDisabled();
  choose("接收任务的频道", "c");
  await screen.findByRole("option", { name: "核对员" });
  expect(screen.queryByRole("option", { name: /临时成员|已离开/ })).toBeNull();
  choose("提出并执行建议的 Bot", "none");
  expect(grantButton()).toBeDisabled();
  expect(screen.getByText(/指定具体模型/)).toBeVisible();
  choose("提出并执行建议的 Bot", "m");
  expect(screen.getByText("test")).toBeVisible();
  expect(screen.getByText("review")).toBeVisible();
  expect(screen.getByText(/工作区月预算/)).toHaveTextContent("$4.20 / $6.00");
  expect(screen.getByText(/成员日预算/)).toHaveTextContent("$2.00 / $3.00");
  expect(screen.queryByText(/项目月预算/)).toBeNull();
  fireEvent.click(button("返回建议"));
  fireEvent.click(button("巡检与授权"));
  expect(screen.getByRole("combobox", { name: "提出并执行建议的 Bot" })).toHaveValue("m");
  expect(writes).toHaveLength(0);
  fireEvent.click(grantButton());
  await screen.findByRole("button", { name: "立即巡检" });
  expect(writes).toHaveLength(1);
  expect(writes[0]).toMatchObject({ path: grantsPath, body: target, method: "POST", key: expect.any(String) });
  await waitFor(() => expect(button("立即巡检")).toBeEnabled());
  fireEvent.click(button("立即巡检"));
  expect(await screen.findByText(/实际费用/)).toHaveTextContent("$0.01");
  expect(writes[1]).toMatchObject({ path: grantsPath + "/g/inspect", body: {}, method: "POST" });
  choose("巡检项目", "q");
  await screen.findByText(/此项目没有可用频道/);
  expect(screen.queryByRole("button", { name: "立即巡检" })).toBeNull();
  await act(async () => { choose("巡检项目", "p"); });
  await waitFor(() => expect(button("撤销授权")).toBeEnabled());
  await act(async () => { fireEvent.click(button("撤销授权")); });
  await waitFor(() => expect(screen.queryByRole("button", { name: "撤销授权" })).toBeNull());
  expect(writes[2]).toMatchObject({ path: grantsPath + "/g", method: "DELETE", body: undefined });
  expect(pendingWrites()).toEqual([]);
});

it("失效授权保留撤权入口，失败、待核对、估算和零费用分别显示", async () => {
  mount(({ path }) => {
    if (path === grantsPath) return Response.json([{ ...grant, unavailable: "原模型预算不足" }]);
    if (path === inspectionsPath) return page([
      { ...run, state: "failed", pending_charge: true, error: "巡检响应中断", actual_usd: undefined },
      { ...run, id: "estimated", estimated_usd: 0.05, actual_usd: undefined, partial: true },
      { ...run, id: "zero", actual_usd: 0 },
    ]);
  });
  fireEvent.click(button("巡检与授权"));
  await screen.findByText("原模型预算不足");
  expect(button("立即巡检")).toBeDisabled();
  expect(button("撤销授权")).toBeEnabled();
  await screen.findByText("巡检响应中断");
  expect(screen.getByText(/费用待核对/)).toHaveTextContent("$0.20");
  expect(screen.getByText(/估算费用/)).toHaveTextContent("$0.05");
  expect(screen.getByText(/实际费用/)).toHaveTextContent("$0.00");
  expect(screen.getByText("仅检查了部分内容。")).toBeVisible();
});

it("按建议编号读取待办源码并核对位置，关闭后回到定位按钮", async () => {
  let moved = false;
  const { writes } = mount(({ path, params }) => {
    if (path === suggestionsPath && params.get("project_id") === "p") return page([item]);
    if (path === suggestionsPath + "/a/source") return Response.json({
      path: item.evidence.path, line: moved ? 4 : 3, start_line: 2, lines: ["库存", "TODO: 检查负库存", "返回"],
    });
  });
  await screen.findByRole("article", { name: item.title });
  expect(screen.getByText(item.reason)).toBeVisible();
  expect(screen.queryByRole("link")).toBeNull();
  const trigger = button("定位代码待办");
  fireEvent.click(trigger);
  const code = await screen.findByRole("region", { name: "待办源码" });
  const location = within(screen.getByRole("dialog", { name: "代码待办" })).getByText("src/stock.go:3");
  expect(location).toHaveFocus();
  expect(code.querySelector('[aria-current="location"]')).toHaveTextContent("3TODO: 检查负库存");
  fireEvent.click(button("关闭代码待办"));
  expect(trigger).toHaveFocus();
  moved = true;
  fireEvent.click(trigger);
  await screen.findByText("文件位置与巡检记录不符，请重新巡检。");
  expect(screen.queryByRole("region", { name: "待办源码" })).toBeNull();
  expect(writes).toHaveLength(0);
});

it("原任务和失败消息使用证据中的频道与子区，失权后不再提供操作", async () => {
  const { onLocate } = mount(({ path }) => path === suggestionsPath ? page([
    { ...item, evidence: { kind: "task", channel_id: "other", task_id: "task", text: "处理退货" } },
    { ...item, id: "f", title: "检查请求", evidence: { kind: "failure", channel_id: "older", message_id: "msg", task_id: "sub", text: "传输失败" } },
    { ...item, id: "x", title: "已停用", unavailable: "原授权已撤销" },
  ]) : undefined);
  fireEvent.click(await screen.findByRole("button", { name: "查看原任务" }));
  fireEvent.click(button("定位失败消息"));
  expect(onLocate.mock.calls).toEqual([
    [{ project_id: "p", channel_id: "other", task_id: "task" }],
    [{ project_id: "p", channel_id: "older", task_id: "sub", message_id: "msg" }],
  ]);
  const disabled = within(screen.getByRole("article", { name: "已停用" }));
  expect(disabled.queryByRole("button", { name: /采纳|忽略|延后|定位/ })).toBeNull();
  expect(disabled.queryByText("发现记录")).toBeNull();
  expect(disabled.getByRole("button", { name: "重新确认原 Bot" })).toBeEnabled();
});

it("延后有明确期限，忽略后只保留历史，刷新失败与空结果有区别", async () => {
  let visible: Suggestion = item;
  let failed = true;
  const { writes } = mount(({ path, params, body }) => {
    if (path === suggestionsPath) {
      if (failed) return denied("无法读取建议");
      return page(params.get("status") === visible.status ? [visible] : []);
    }
    if (path === requestPath) {
      const input = body as { action: "defer" | "ignore"; until?: string };
      visible = { ...item, status: input.action === "defer" ? "deferred" : "ignored", until: input.until,
        version: visible.version + 1, history: [{ action: input.action, at: date }] };
      return Response.json(visible);
    }
  });
  await screen.findByText("无法读取建议");
  expect(screen.queryByText("暂无待审阅的建议")).toBeNull();
  failed = false;
  fireEvent.click(button("重新读取主动建议"));
  const defer = await screen.findByRole("button", { name: "延后 24 小时" });
  const start = Date.now();
  fireEvent.click(defer);
  await screen.findByText("暂无待审阅的建议");
  expect(writes[0].body).toMatchObject({ action: "defer", version: 4 });
  expect(Date.parse(visible.until!)).toBeGreaterThanOrEqual(start + 86400000);
  fireEvent.click(tab("已延后"));
  fireEvent.click(await screen.findByRole("button", { name: "忽略" }));
  await screen.findByText("暂无已延后的建议");
  expect(writes[1].body).toEqual({ action: "ignore", version: 5 });
  fireEvent.click(tab("已忽略"));
  await screen.findByText("处理记录");
  expect(screen.queryByRole("button", { name: /采纳并/ })).toBeNull();
});

it("采纳只提交明确点击的建议，回执和已采纳列表均可定位新任务", async () => {
  let decided = false;
  const { writes, onLocate, onAccepted } = mount(({ path, params }) => {
    if (path === suggestionsPath) {
      const current = decided ? accepted : item;
      return page(params.get("status") === current.status ? [current] : []);
    }
    if (path === requestPath) { decided = true; return Response.json(accepted); }
  });
  const start = await screen.findByRole("button", { name: "采纳并创建任务，指派「核对员」开工" });
  expect(writes).toHaveLength(0);
  fireEvent.click(start);
  fireEvent.click(await screen.findByRole("button", { name: "查看已创建的任务" }));
  expect(writes).toHaveLength(1);
  expect(writes[0]).toMatchObject({ path: requestPath, body: { action: "accept", version: 4 } });
  expect(onAccepted).toHaveBeenCalledOnce();
  fireEvent.click(tab("已采纳"));
  fireEvent.click(await screen.findByRole("button", { name: "查看已创建的任务" }));
  expect(onLocate).toHaveBeenCalledTimes(2);
  expect(onLocate).toHaveBeenCalledWith({ project_id: "p", channel_id: "c", task_id: "created" });
});

it.each([{ bot_id: "other" }, { id: "wrong" }, { task_id: "" }, { status: "ignored" }])("拒绝错配的采纳回执 %o，保留原请求", async patch => {
  const { onAccepted, writes } = mount(({ path }) => {
    if (path === suggestionsPath) return page([item]);
    if (path === requestPath) return Response.json({ ...accepted, ...patch });
  });
  fireEvent.click(await screen.findByRole("button", { name: /采纳并/ }));
  await screen.findByText(/回执与原请求不符/);
  expect(onAccepted).not.toHaveBeenCalled();
  expect(screen.queryByRole("button", { name: "查看已创建的任务" })).toBeNull();
  const pending = pendingWrites();
  expect(pending).toHaveLength(1);
  expect(writeDetails(pending[0], {})).toMatchObject({ resource: "主动建议", warning: expect.stringContaining("创建任务") });
  fireEvent.click(button("忽略"));
  expect(writes).toHaveLength(1);
  expect(pendingWrites()[0].key).toEqual(writes[0].key);
});

it("重试原采纳请求继续核对原 Bot 和频道，只保存目标标识，不保存模型建议正文", async () => {
  let confirmed = false;
  const { writes } = mount(({ path }) => {
    if (path === suggestionsPath) return page([item]);
    if (path === requestPath) return Response.json(confirmed ? accepted : { ...accepted, channel_id: "elsewhere" });
  });
  fireEvent.click(await screen.findByRole("button", { name: /采纳并/ }));
  await screen.findByText(/回执与原请求不符/);
  const [original] = pendingWrites();
  expect(original.inspectionTarget).toEqual(target);
  expect(JSON.stringify(original)).not.toContain(item.title);
  await expect(request(original.path, original)).rejects.toThrow(/回执与原请求不符/);
  expect(pendingWrites()).toEqual([original]);
  confirmed = true;
  await expect(request(original.path, original)).resolves.toEqual(accepted);
  expect(pendingWrites()).toEqual([]);
  expect(writes.map(write => write.key)).toEqual([original.key, original.key, original.key]);
});

it("刷新授权暂时失败时保留选择，重新读到授权前禁止提交", async () => {
  let offline = false;
  const { writes } = mount(({ path }) => {
    if (offline && path === grantsPath) return Response.json({ error: { message: "暂时离线" } }, { status: 503 });
  });
  fireEvent.click(button("巡检与授权"));
  await screen.findByRole("option", { name: "#库存" });
  choose("接收任务的频道", "c");
  await screen.findByRole("option", { name: "核对员" });
  choose("提出并执行建议的 Bot", "m");
  offline = true;
  fireEvent.click(button("刷新主动建议"));
  await screen.findByText("暂时离线");
  expect(button("授权此项目只读巡检")).toBeDisabled();
  expect(screen.getByRole("combobox", { name: "提出并执行建议的 Bot" })).toHaveValue("m");
  offline = false;
  fireEvent.click(button("重新读取巡检授权"));
  await waitFor(() => expect(button("授权此项目只读巡检")).toBeEnabled());
  expect(writes).toHaveLength(0);
});

it("拒绝显示其他项目的建议及操作", async () => {
  const { writes } = mount(({ path }) => path === suggestionsPath ? page([{ ...item, project_id: "q" }]) : undefined);
  await screen.findByText("收到其他项目或状态的建议，请刷新后再试。");
  expect(screen.queryByText(item.title)).toBeNull();
  expect(screen.queryByRole("button", { name: /采纳并/ })).toBeNull();
  expect(writes).toHaveLength(0);
});

it("只在展开时读取各 Bot 的发现时间，后续发现不改变建议和开工人选", async () => {
  const reads: string[] = [];
  const { writes } = mount(({ path, params }) => {
    if (path === "/api/v1/bots") return page([{ id: "b", name: "核对员" }, { id: "b2", name: "仓储员" }]);
    if (path === suggestionsPath) return page([{ ...item, first_inspection_id: "run1" }]);
    if (path === suggestionsPath + "/a/discoveries") {
      reads.push(params.get("before") || "first");
      if (params.get("before") === "next") return page([
        { inspection_id: "run1", bot_id: "b", member_id: "m", channel_id: "c", seen_at: date },
      ]);
      return Response.json({ items: [
        { inspection_id: "run2", bot_id: "b2", member_id: "m2", channel_id: "c", seen_at: "2026-12-28T08:00:00Z" },
      ], next_cursor: "next" });
    }
  });
  await screen.findByText(/由「核对员」提出/);
  expect(reads).toEqual([]);
  fireEvent.click(screen.getByText("发现记录"));
  const second = await screen.findByText("仓储员");
  expect(second.closest("li")?.querySelector("time")).toHaveAttribute("datetime", "2026-12-28T08:00:00Z");
  fireEvent.click(within(screen.getByRole("navigation", { name: "发现记录分页" })).getByRole("button", { name: "下一页" }));
  const first = await screen.findByText("首次提出");
  expect(first.closest("li")).toHaveTextContent("核对员");
  expect(first.closest("li")?.querySelector("time")).toHaveAttribute("datetime", date);
  expect(reads).toEqual(["first", "next"]);
  expect(button("采纳并创建任务，指派「核对员」开工")).toBeEnabled();
  expect(screen.queryByRole("button", { name: /仓储员.*开工/ })).toBeNull();
  expect(writes).toHaveLength(0);
});

it("原授权失效时固定项目和首发 Bot，需要人重新授权、再次巡检命中才能采纳", async () => {
  const other = { ...grant, id: "g2", bot_id: "b2", member_id: "m2" };
  const renewed = { ...target, member_id: "m3", channel_id: "c2", model: "review-v2" };
  let current: InspectionGrant[] = [{ ...grant, unavailable: "原授权失效" }, other];
  let seenAgain = false;
  const { writes } = mount(({ path, method }) => {
    if (path === "/api/v1/bots") return page([{ id: "b", name: "核对员" }, { id: "b2", name: "仓储员" }]);
    if (path === "/api/v1/projects/p/channels") return page([{ project_id: "p", id: "c2", name: "复查" }]);
    if (path === "/api/v1/projects/p/channels/c2/members") return page([
      { ...renewed, status: "active", id: "m3", name: "核对员" },
      { ...renewed, status: "active", id: "m2", bot_id: "b2", name: "仓储员" },
    ]);
    if (path === suggestionsPath) return page([seenAgain ? { ...item, ...renewed, grant_id: "g3" } :
      { ...item, title: "原建议已不可访问", unavailable: "请重新授权原 Bot 并再次巡检" }]);
    if (path === grantsPath && method === "GET") return Response.json(current);
    if (path === grantsPath + "/g" && method === "DELETE") {
      current = [other];
      return Response.json({ ...grant, revoked_at: date });
    }
    if (path === grantsPath && method === "POST") {
      const result = { ...grant, ...renewed, id: "g3" };
      current = [other, result];
      return Response.json(result);
    }
    if (path === grantsPath + "/g3/inspect") {
      seenAgain = true;
      return Response.json({ ...run, ...renewed, grant_id: "g3" });
    }
  });
  fireEvent.click(await screen.findByRole("button", { name: "重新确认原 Bot" }));
  expect(screen.getByRole("combobox", { name: "巡检项目" })).toBeDisabled();
  await screen.findByText(/请先撤销旧授权/);
  expect(screen.queryByRole("article", { name: "仓储员" })).toBeNull();
  expect(button("立即巡检")).toBeDisabled();
  expect(writes).toHaveLength(0);
  fireEvent.click(button("撤销授权"));
  await screen.findByRole("option", { name: "#复查" });
  choose("接收任务的频道", "c2");
  await screen.findByRole("option", { name: "核对员" });
  expect(screen.queryByRole("option", { name: "仓储员" })).toBeNull();
  expect(button("授权此项目只读巡检")).toBeDisabled();
  choose("提出并执行建议的 Bot", "m3");
  fireEvent.click(button("授权此项目只读巡检"));
  await screen.findByRole("button", { name: "立即巡检" });
  await waitFor(() => expect(button("立即巡检")).toBeEnabled());
  expect(writes).toHaveLength(2);
  expect(writes[1].body).toEqual(renewed);
  fireEvent.click(button("返回建议"));
  expect(await screen.findByText("请重新授权原 Bot 并再次巡检")).toBeVisible();
  expect(screen.queryByRole("button", { name: /采纳并/ })).toBeNull();
  fireEvent.click(button("重新确认原 Bot"));
  await waitFor(() => expect(button("立即巡检")).toBeEnabled());
  fireEvent.click(button("立即巡检"));
  await waitFor(() => expect(button("返回建议")).toBeEnabled());
  fireEvent.click(button("返回建议"));
  await screen.findByRole("button", { name: "采纳并创建任务，指派「核对员」开工" });
  expect(writes.map(write => write.path)).toEqual([grantsPath + "/g", grantsPath, grantsPath + "/g3/inspect"]);
});
