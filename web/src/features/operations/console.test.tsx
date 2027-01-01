import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import OperationsPanel from ".";
import { formatDateTime } from "../../ui/format";
import type { ApiRequest } from "./shared";

const root = "/api/v1";
const scope = { project_id: "project", channel_id: "channel" };
const logs = root + "/me/session-logs";
const runPath = root + "/me/agent-runs";
const at = (seconds: number) => `2026-12-02T00:00:${String(seconds).padStart(2, "0")}Z`;
const page = (...items: unknown[]) => ({ items, next_cursor: "" });
const run = { ...scope, id: "turn", rounds: 1, member_id: "worker", member_name: "数据成员", state: "running", created_at: at(2), trust: "trusted_local", skills: [] };

function api(routes: Record<string, unknown>) {
  return vi.fn(async (path: string, options?: Parameters<ApiRequest>[1]) =>
    routes[(options?.method ?? "GET") + " " + path.replace(/\?limit=100$/, "")] ?? page());
}

it("会话列表显示成员名称并通过稳定 ID 筛选", async () => {
  const team = { ...run, id: "other", member_id: "other", member_name: "规划成员" };
  const request = api({ ["GET " + logs]: page(run, team), ["GET " + logs + "?member_id=worker"]: page(run) });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest} />);
  const list = within(screen.getByRole("region", { name: "运行列表" }));
  await list.findAllByRole("button", { name: /运行中/ });
  expect(list.queryByRole("button", { name: /数据成员/ })).not.toBeNull();
  expect(list.queryByRole("button", { name: /规划成员/ })).not.toBeNull();
  fireEvent.change(list.getByLabelText("按成员筛选"), { target: { value: "worker" } });
  await list.findByRole("button", { name: /数据成员/ });
  expect(request.mock.calls.some(([path]) => path === logs + "?member_id=worker")).toBe(true);
  expect(list.queryByRole("button", { name: /规划成员/ })).toBeNull();
});

it("运行时间线按服务端时间交错展示触发、Agent 发言、动作和回执", async () => {
  const detail = {
    ...run, state: "unknown", updated_at: at(9),
    trigger: { id: "trigger", content: "开始核对", created_at: at(1) },
    reply: { id: "reply", content: "已回复结果", created_at: at(8) },
    messages: [{ id: "progress", content: "发现新资料", created_at: at(4) }],
    active_tools: [
      { index: 1, kind: "read", source: "native", state: "succeeded", summary: "sample.txt", started_at: at(3) },
      { index: 2, kind: "edit", source: "native", state: "running", uncertain: true, summary: "update.txt", started_at: at(5) },
    ],
    public_explanation: "依据已公开", public_explanation_at: at(7),
    receipt: { state: "unknown", text: "等待核对回执", finished_at: at(9) },
  };
  const request = api({ ["GET " + logs]: page(run), ["GET " + runPath + "/turn"]: detail });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: /运行中/ }));
  expect(await screen.findByText("依据已公开")).toBeInTheDocument();
  const timeline = screen.queryByRole("list", { name: "运行时间线" });
  expect(timeline).not.toBeNull();
  const entries = within(timeline!).getAllByRole("listitem");
  expect(entries.map(entry => entry.querySelector("time")?.dateTime)).toEqual([1, 2, 3, 4, 5, 7, 8, 9].map(at));
  expect(entries.map(entry => entry.textContent)).toEqual(expect.arrayContaining([
    expect.stringContaining("开始核对"), expect.stringContaining("读取文件"), expect.stringContaining("发现新资料"),
    expect.stringContaining("编辑文件"), expect.stringContaining("结果待核对"), expect.stringContaining("等待核对回执"),
  ]));
  fireEvent.click(within(entries[4]).getByText("编辑文件"));
  expect(within(entries[4]).getByText("原生工具")).toBeVisible();
  expect(within(entries[4]).getByText("update.txt")).toBeVisible();
});

it("运行时间线显示失败回执和更早的进度", async () => {
  const detail = {
    ...run, state: "failed", activity_next_cursor: "earlier",
    receipt: { state: "failed", finished_at: at(5) },
  };
  const request = api({
    ["GET " + logs]: page(detail),
    ["GET " + runPath + "/turn"]: detail,
    ["GET " + runPath + "/turn/activity?before=earlier&limit=200"]: {
      messages: [{ id: "progress", content: "核对样本文件", created_at: at(3) }],
    },
  });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: /^失败/ }));
  const timeline = within(await screen.findByRole("list", { name: "运行时间线" }));
  const receipt = within(timeline.getByText("执行回执").closest("li")!);
  expect(receipt.getByText("失败")).toBeVisible();
  expect(timeline.getAllByRole("listitem").map(item => item.querySelector("time")?.dateTime)).toEqual([2, 5].map(at));
  fireEvent.click(screen.getByRole("button", { name: "更早的成员发言" }));
  expect(await screen.findByText("核对样本文件")).toBeVisible();
  const earlier = within(screen.getByRole("list", { name: "运行时间线" }));
  expect(earlier.getAllByRole("listitem").map(item => item.querySelector("time")?.dateTime)).toEqual([2, 3, 5].map(at));
});

it("历史发言读取和恢复仅影响发言，固定节点、公开证据和焦点保留", async () => {
  const detail = { ...run, activity_next_cursor: "last", active_tools_cropped: true, active_tools: [
    { index: 7, kind: "command", source: "native", name: "bash", summary: "go test", started_at: at(3), state: "succeeded" },
  ] };
  const path = runPath + "/turn/activity?before=last&limit=200";
  let deny!: (reason: unknown) => void;
  const first = new Promise((_, reject) => { deny = reject; });
  const routes: Record<string, unknown> = {
    ["GET " + logs]: page(run), ["GET " + runPath + "/turn"]: detail, ["GET " + path]: first,
  };
  const request = api(routes);
  render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: /运行中/ }));
  const inspect = await screen.findByRole("button", { name: "运行测试" });
  fireEvent.click(inspect);
  fireEvent.click(screen.getByRole("button", { name: "更早的成员发言" }));
  expect(screen.getByRole("heading", { name: "运行时间线" })).toHaveFocus();
  expect(screen.getByText("正在读取较早的成员发言…")).toBeVisible();
  expect(screen.getByText("操作记录仅保留前 1 项。")).toBeVisible();
  expect(screen.getByText("操作状态截至上次读取。")).toBeVisible();
  expect(screen.getByText("bash")).toBeVisible();
  await act(async () => deny({ status: 503, problem: { message: "暂时不可读取" } }));
  expect(await screen.findByRole("alert")).toHaveTextContent("成员发言读取失败：暂时不可读取");
  expect(screen.getByText("运行已登记")).toBeVisible();
  routes["GET " + path] = { messages: [{ id: "old", content: "早期记录", created_at: at(1) }] };
  fireEvent.click(screen.getByRole("button", { name: "重新读取成员发言" }));
  expect(await screen.findByText("早期记录")).toBeVisible();
  expect(inspect).toHaveAttribute("aria-expanded", "true");
  expect(screen.getByText("bash")).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "较新的成员发言" }));
  expect(screen.queryByText("早期记录")).toBeNull();
  expect(request.mock.calls.filter(([url]) => url === path)).toHaveLength(2);
  expect(request.mock.calls.filter(([url]) => url === runPath + "/turn")).toHaveLength(1);
});

it("同日同秒按时区和小数精度排序，换日重示日期，缺时刻不补造", async () => {
  const early = "2026-12-02T08:00:02.000100+08:00";
  const late = "2026-12-02T00:00:02.000900Z";
  const tomorrow = "2026-12-03T00:00:02Z";
  const detail = { ...run, created_at: late, trigger: { content: "相同文字", created_at: early },
    messages: [{ id: "created", content: "相同文字", created_at: tomorrow }],
    public_explanation: "说明没有时间", public_explanation_at: "0001-01-01T00:00:00Z" };
  const request = api({ ["GET " + logs]: page(run), ["GET " + runPath + "/turn"]: detail });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: /运行中/ }));
  const timeline = within(await screen.findByRole("list", { name: "运行时间线" }));
  const events = timeline.getAllByRole("listitem");
  expect(events.map(node => node.querySelector("time")?.dateTime)).toEqual([early, late, tomorrow, undefined]);
  expect(events[0].querySelector("time")).toHaveTextContent(formatDateTime(early));
  expect(events[1].querySelector("time")).toHaveTextContent(/^\d\d:\d\d:\d\d$/);
  expect(events[1].querySelector("button")).toHaveAccessibleName("发生于 " + formatDateTime(late));
  expect(events[1].querySelector("button")).toHaveAttribute("data-tip", late);
  expect(events[2].querySelector("time")).toHaveTextContent(formatDateTime(tomorrow));
  expect(events[3]).toHaveTextContent("未记录时间");
  expect(timeline.getAllByText("相同文字")).toHaveLength(2);
});

it("独立成功回执可展开，异常内容仍直接可见", async () => {
  const detail = { ...run, reply: { content: "原答复", created_at: at(4) },
    receipt: { state: "succeeded", text: "另有一行\n核验记录", finished_at: at(5) } };
  const request = api({ ["GET " + logs]: page(run), ["GET " + runPath + "/turn"]: detail });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: /运行中/ }));
  const timeline = within(await screen.findByRole("list", { name: "运行时间线" }));
  const control = timeline.getByRole("button", { name: "执行回执" });
  expect(timeline.getByText("原答复")).toBeVisible();
  expect(timeline.getByText(/另有一行/)).not.toBeVisible();
  fireEvent.click(control);
  expect(timeline.getByText(/另有一行/)).toBeVisible();
  expect(timeline.getByText(/另有一行/).textContent).toBe(detail.receipt.text);
});

it("第 201 条成员发言可沿同一运行时间线回看", async () => {
  const messages = Array.from({ length: 201 }, (_, i) => ({
    id: `message-${201 - i}`, content: `本轮记录 ${201 - i}`, created_at: at(4),
  }));
  const request = api({
    ["GET " + logs]: page(run),
    ["GET " + runPath + "/turn"]: { ...run, messages: messages.slice(0, 200), activity_next_cursor: "earlier" },
    ["GET " + runPath + "/turn/activity?before=earlier&limit=200"]: { messages: messages.slice(200) },
  });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: /运行中/ }));
  const current = within(await screen.findByRole("list", { name: "运行时间线" }));
  expect(current.getAllByText("成员发言")).toHaveLength(200);
  const older = screen.getByRole("button", { name: "更早的成员发言" });
  expect(current.getAllByRole("listitem").map(entry => entry.querySelector("p")?.textContent).slice(1))
    .toEqual(messages.slice(0, 200).reverse().map(message => message.content));
  fireEvent.click(older);
  expect(await screen.findByText("本轮记录 1")).toBeVisible();
  expect(screen.queryByRole("button", { name: "更早的成员发言" })).toBeNull();
  expect(within(screen.getByRole("list", { name: "运行时间线" })).getAllByText("成员发言")).toHaveLength(1);
  fireEvent.click(screen.getByRole("button", { name: "较新的成员发言" }));
  expect(await screen.findByText("本轮记录 201")).toBeVisible();
});

it("已请求取消的运行可以直接提交核验", async () => {
  const process = { pid: 18, pgid: 18, started_at: at(2), boot_id: "boot" };
  const cancelling = { ...run, state: "cancel_requested", cancel_requested_at: at(3), process };
  const resolve = root + "/projects/project/attempts/turn/reconcile";
  const request = api({
    ["GET " + logs]: page(cancelling), ["GET " + runPath + "/turn"]: cancelling,
    ["POST " + resolve]: { audit_id: "receipt", mode: "one_click_no_write_ops", attempt: { ...scope, id: "turn", state: "aborted_after_crash" } },
  });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: /已请求取消/ }));
  const cancelled = (await screen.findByText("取消请求时间")).nextElementSibling!;
  expect(cancelled).toHaveTextContent(formatDateTime(at(3)));
  expect(cancelled.querySelector("time")).toHaveAttribute("datetime", at(3));
  const reconcile = screen.queryByText("核对取消请求");
  expect(reconcile).not.toBeNull();
  fireEvent.click(reconcile!);
  expect(screen.getByText(/一级核验通过将结算本次运行并释放执行锁/)).toBeVisible();
  expect(screen.getByText("服务端确认进程已停止前会保留执行锁。")).toBeVisible();
  fireEvent.click(screen.getByRole("button", { name: "一级对账 核验进程" }));
  const audit = await screen.findByText("receipt");
  expect(audit).not.toBeVisible();
  fireEvent.click(within(audit.closest("details")!).getByText("查看对账审计标识"));
  expect(audit).toBeVisible();
  expect(screen.getAllByText("执行 turn 崩溃后确认终止")).toHaveLength(1);
  expect(screen.getByText("查看技术标识")).toBeVisible();
  expect(screen.queryByText("核对取消请求")).toBeNull();
  expect(request).toHaveBeenCalledWith(resolve, { method: "POST", body: { process, mode: "one_click_no_write_ops" } });
});

it("未启动取消恢复不显示执行对账，仅正式对账展示审计证据", async () => {
  const unstarted = {
    ...run, id: "unstarted-turn", state: "aborted_after_crash", updated_at: at(5),
    cancel_requested_at: at(3), reason: "已取消，提供方未启动",
  };
  const process = { pid: 18, pgid: 18, started_at: at(2), boot_id: "boot-evidence" };
  const reconciled = {
    ...run, id: "reconciled-turn", state: "aborted_after_crash", updated_at: at(6),
    cancel_requested_at: at(3), reason: "已核对进程与文件证据",
    reconciliation: { audit_id: "audit-rec-1", mode: "one_click_no_write_ops", process, created_at: at(6) },
  };
  const request = api({
    ["GET " + logs]: page(unstarted, reconciled),
    ["GET " + runPath + "/unstarted-turn"]: unstarted,
    ["GET " + runPath + "/reconciled-turn"]: reconciled,
  });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest} />);
  const buttons = await screen.findAllByRole("button", { name: /崩溃后确认终止/ });
  fireEvent.click(buttons[0]);
  const unstartedTimeline = within(await screen.findByRole("list", { name: "运行时间线" }));
  expect(unstartedTimeline.queryByText("执行对账")).toBeNull();
  expect(unstartedTimeline.getByText("重启恢复（未启动）")).toBeVisible();
  expect(unstartedTimeline.getByText("已取消，提供方未启动")).toBeVisible();

  fireEvent.click(buttons[1]);
  const reconciledTimeline = within(await screen.findByRole("list", { name: "运行时间线" }));
  const entry = await reconciledTimeline.findByText("执行对账");
  fireEvent.click(entry);
  const evidence = within(entry.closest("li")!);
  expect(evidence.getByText("audit-rec-1")).toBeVisible();
  expect(evidence.getByText("boot-evidence")).toBeVisible();
});

it("运行正常结束仍能核对失败和未决操作，日志只展示一次已发送的答复", async () => {
  const text = "尚未联系上队友。";
  const detail = { ...run, state: "succeeded", reply: { id: "answer", content: text, created_at: at(7) },
    receipt: { state: "succeeded", text, finished_at: at(6), tools: [
      { index: 1, kind: "read", state: "succeeded", source: "native", name: "read", summary: "notes.md", started_at: at(3) },
      { index: 2, kind: "connector", operation: "send_message", source: "platform", state: "failed", started_at: at(4) },
      { index: 3, kind: "command", source: "native", state: "running", uncertain: true, started_at: at(5) },
    ] },
  };
  const request = api({ ["GET " + logs]: page({ ...detail, failed_tools: true }), ["GET " + runPath + "/turn"]: detail });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: /已完成.*有操作失败/ }));
  const timeline = await screen.findByRole("list", { name: "运行时间线" });
  expect(within(timeline).getAllByText(text)).toHaveLength(1);
  expect(timeline).toHaveTextContent(/读取文件.*notes.md.*操作失败.*发送消息.*未能确认送达.*结果待核对.*运行命令/);
  expect(within(timeline).getByText("send_message")).not.toBeVisible();
  fireEvent.click(within(timeline).getByText("发送消息"));
  expect(within(timeline).getByText("send_message")).toBeVisible();
  expect(timeline).not.toHaveTextContent(/已收到|已验收/);
  expect(screen.queryByRole("heading", { name: "本次交付" })).toBeNull();
  expect(screen.queryByText("用户验收")).toBeNull();
});

it("从回执进入对账时展开原轮核验，不自动提交或打开追踪", async () => {
  const process = { pid: 18, pgid: 18, started_at: at(2), boot_id: "boot" };
  const detail = { ...run, process, state: "unknown", attempt: { ...scope, id: "attempt", state: "unknown" } };
  const request = api({ ["GET " + logs + "?member_id=worker"]: page(detail), ["GET " + runPath + "/turn"]: detail });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest}
    focusedRun={{ id: "turn", member: "worker", name: "数据成员", target: "reconcile" }} />);
  const trigger = await screen.findByText("核对原运行");
  expect(trigger).toHaveFocus();
  const verify = screen.getByRole("button", { name: "一级对账 核验进程" });
  expect(verify).toBeVisible();
  fireEvent.click(screen.getByText("进程诊断"));
  expect(screen.getByText("进程号 PID")).toBeVisible();
  fireEvent.click(trigger);
  expect(verify).not.toBeVisible();
  expect(screen.getByText("进程号 PID")).not.toBeVisible();
  fireEvent.click(trigger);
  expect(verify).toBeVisible();
  expect(screen.getByText("进程号 PID")).toBeVisible();
  expect(screen.queryByRole("dialog", { name: "追踪" })).toBeNull();
  expect(request.mock.calls.every(([, options]) => !options?.method || options.method === "GET")).toBe(true);
});

it("同一会话只显示一个摘要，按需切换历史轮次并保留会话总量", async () => {
  const log = { ...run, first_run_id: "old", session_id: "s", rounds: 2, preview: "核对导出范围", native: true,
    usage: { input: 1234, output: 5, cache_read: 0, cache_write: 0, calls: 3, aggregates: 0 } };
  const earlier = { ...log, id: "old", rounds: 1, state: "failed", preview: "第一次导出" };
  const list = logs + "?project_id=project&channel_id=channel&session_id=s&anchor_run_id=old&limit=10";
  const request = api({
    ["GET " + logs]: page(log),
    ["GET " + list]: { ...page({ ...log, rounds: 1 }), next_cursor: "more" },
    ["GET " + list + "&before=more"]: page(earlier),
    ["GET " + runPath + "/turn"]: { ...log, reason: "最新进度" },
    ["GET " + runPath + "/old"]: { ...earlier, reason: "历史进度" },
  });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest} />);
  const index = within(screen.getByRole("region", { name: "运行列表" }));
  fireEvent.click(await index.findByRole("button", { name: /核对导出范围.*2 轮/ }));
  const detail = within(screen.getByRole("region", { name: "运行详情" }));
  expect(await detail.findByText("最新进度")).toBeVisible();
  expect(request.mock.calls.some(([url]) => url === list)).toBe(false);
  fireEvent.click(detail.getByText(/切换轮次/));
  fireEvent.click(await detail.findByRole("button", { name: "更早的轮次" }));
  fireEvent.click(await detail.findByRole("button", { name: /第一次导出/ }));
  expect(await detail.findByText("历史进度")).toBeVisible();
  expect(detail.getByText(/切换轮次.*正在查看历史轮次/)).toHaveFocus();
  expect(detail.queryByText("第一次导出")).toBeNull();
  expect(detail.getByText("最近一轮")).toBeVisible();
  expect(detail.getByText("1.24K Token")).toHaveAccessibleDescription("1,239 Token");
  expect(index.getAllByRole("button")).toHaveLength(1);
  expect(index.getByRole("button", { pressed: true })).toBeVisible();
});

it("全局日志按成员标识归组，同名序号跟随筛选，切换成员清除旧详情并保留键盘位置", async () => {
  const first = { ...run, member_name: "小林", preview: "年报", failed_tools: true, state: "succeeded" };
  const other = { ...first, id: "second", member_id: "two", preview: "日报", state: "cancel_requested" };
  const old = { ...first, id: "earlier", preview: "周报", state: "unknown" };
  const request = api({
    ["GET " + logs]: page(first, other, old),
    ["GET " + logs + "?member_id=two"]: page(other),
    ["GET " + runPath + "/turn"]: first,
  });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest} />);
  const list = within(screen.getByRole("region", { name: "运行列表" }));
  const row = await list.findByRole("button", { name: /^已完成.*年报.*小林 1.*有操作失败/ });
  expect(list.getAllByRole("heading").map(heading => heading.textContent)).toEqual(["运行列表", "小林 1", "小林 2"]);
  expect(list.getAllByRole("list").map(group => within(group).getAllByRole("button").length)).toEqual([2, 1]);
  expect(list.getByRole("button", { name: /^结果未知.*周报/ })).toBeVisible();
  expect(row.querySelector("time")).toHaveTextContent(formatDateTime(first.created_at));
  expect(row.querySelector("time")).toHaveAttribute("datetime", first.created_at);
  expect(list.getByRole("option", { name: "小林 2" })).toHaveValue("two");
  fireEvent.click(row);
  expect(await screen.findByRole("heading", { name: "运行时间线" })).toBeVisible();
  expect(row).toHaveAttribute("aria-pressed", "true");
  const control = list.getByRole("combobox", { name: "按成员筛选" });
  expect(control).toHaveAccessibleDescription("跨频道");
  fireEvent.change(control, { target: { value: "two" } });
  expect(await list.findByRole("button", { name: /^已请求取消.*日报.*小林 2/ })).toHaveAttribute("aria-pressed", "false");
  expect(screen.queryByRole("region", { name: "运行详情" })).toBeNull();
  expect(control).toHaveFocus();
  expect(list.getAllByRole("list")).toHaveLength(1);
  expect(request.mock.calls.filter(([url]) => url.startsWith(logs)).map(([url]) => url)).toEqual([logs, logs + "?member_id=two"]);
});

it("成员日志的错误、错配和空页分开，后页回到原筛选并允许再次选择全部", async () => {
  let state = "wrong";
  const path = logs + "?member_id=worker";
  const request = vi.fn(async (url: string) => {
    if (url === logs) return page({ ...run, member_id: "hidden", member_name: "" });
    if (url === path + "&before=empty") return page();
    if (state === "wrong") return page({ ...run, member_id: "wrong", member_name: "错位成员" });
    if (state === "error") throw new Error("读取中断");
    return { ...page(), next_cursor: "empty" };
  });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest}
    focusedRun={{ member: "worker", name: run.member_name, target: "timeline" }} />);
  const list = within(screen.getByRole("region", { name: "运行列表" }));
  expect(list.getByRole("status")).toHaveTextContent("正在读取运行列表");
  expect(await list.findByRole("alert")).toHaveTextContent("记录与当前筛选范围不符");
  expect(list.queryByText("错位成员")).toBeNull();
  expect(list.queryByText(/暂无运行记录/)).toBeNull();
  state = "error";
  fireEvent.click(list.getByRole("button", { name: "重新读取运行列表" }));
  await list.findByText("请求未取得确认，请重试。");
  expect(list.queryByText(/暂无运行记录/)).toBeNull();
  state = "ok";
  fireEvent.click(list.getByRole("button", { name: "重新读取运行列表" }));
  expect(await list.findByText("数据成员 暂无运行记录。")).toBeVisible();
  fireEvent.click(list.getByRole("button", { name: "下一页" }));
  expect(await list.findByText("本页没有运行记录。")).toBeVisible();
  fireEvent.click(list.getByRole("button", { name: "回到第一页" }));
  await list.findByText("数据成员 暂无运行记录。");
  fireEvent.change(list.getByLabelText("按成员筛选"), { target: { value: "" } });
  expect(await list.findByRole("heading", { name: "成员不可见" })).toBeVisible();
  expect(request.mock.calls.map(([url]) => url)).toEqual([path, path, path, path + "&before=empty", path, logs]);
});

it("运行日志按成员筛选写入链接并支持回退恢复与非法值忽略", async () => {
  const memberA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa";
  const memberB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb";
  const members = [
    { ...scope, id: memberA, name: "小甲", status: "active" as const, join_kind: "manual" as const, created_at: at(0) },
    { ...scope, id: memberB, name: "小乙", status: "active" as const, join_kind: "manual" as const, created_at: at(0) },
  ];
  const calls: string[] = [];
  const request = vi.fn(async (url: string, options?: { method?: string }) => {
    if (options?.method && options.method !== "GET") throw new Error("unexpected write");
    calls.push(url);
    return page();
  });
  history.replaceState(null, "", "/#aw?page=runs&member=" + memberA);
  const first = render(<OperationsPanel section="runs" revision={0} members={members} request={request as ApiRequest} />);
  const select = screen.getByRole("combobox", { name: "按成员筛选" });
  expect(select).toHaveValue(memberA);
  expect(calls[0]).toContain("member_id=" + memberA);
  fireEvent.change(select, { target: { value: memberB } });
  expect(location.hash).toBe("#aw?page=runs&member=" + memberB);
  history.replaceState(null, "", "/#aw?page=runs&member=" + memberA);
  act(() => { window.dispatchEvent(new PopStateEvent("popstate")); });
  expect(select).toHaveValue(memberA);
  first.unmount();

  history.replaceState(null, "", "/#aw?page=runs&member=not-valid");
  const invalid = render(<OperationsPanel section="runs" revision={0} members={members} request={request as ApiRequest} />);
  expect(screen.getByRole("combobox", { name: "按成员筛选" })).toHaveValue("");
  invalid.unmount();
  history.replaceState(null, "", "/");
});

const follow = "整体交付尚未确认。请对照用户原始需求和已有报告，补派或接手遗漏的工作，集成并验证。已完成的部分无需重做。交回完整结果或说明阻塞原因。";
const instruction = "请核对未交付部分，重新分派或直接接手，完成集成验证后交回整体结果。";
const missing = "有执行结束后缺少正式交回。";
const failed = "至少一项执行失败。";

async function logTrigger(content: string, wakeup_id: string, patch = {}) {
  const record = { ...run, task_id: "work", wakeup_id };
  const trigger = { ...scope, task_id: "work", subarea_id: "work", id: "notice", created_at: at(1),
    source_kind: "platform", sender_id: "platform", content, ...patch };
  const request = api({ ["GET " + logs]: page(record), ["GET " + runPath + "/turn"]: { ...record, trigger } });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest} />);
  fireEvent.click(await screen.findByRole("button", { name: /运行中/ }));
  const event = (await screen.findByText("触发消息")).closest("li")!;
  expect(event.querySelector("time")?.dateTime).toBe(trigger.created_at);
  return within(event);
}

it.each([
  ["delegation-batch-previous", "委派结果已汇总，已交回 2 项，共 2 项。", "本批委派已交回 2 项，共 2 项。"],
  ["delivery-followup:assignment:13", follow, "整体交付未确认，已发起首次核对。"],
])("只在对应通知的触发事件展示范围和原文 %s", async (id, content, summary) => {
  const entry = await logTrigger(content, id);
  const toggle = entry.getByRole("button", { name: "触发消息" });
  expect(entry.getByText(summary)).toBeVisible();
  expect(entry.getByText(content)).not.toBeVisible();
  expect(entry.queryByText(/任务已完成/)).toBeNull();
  fireEvent.click(toggle);
  expect(entry.getByText(content)).toBeVisible();
  expect(entry.queryByText(summary)).toBeNull();
  fireEvent.click(toggle);
  expect(entry.getByText(summary)).toBeVisible();
  expect(toggle).toHaveAttribute("aria-expanded", "false");
});

it.each([[failed], [missing], [failed + missing]])("按本批记录区分失败与缺交回 %s", async flags => {
  const raw = "委派结果已汇总，已交回 1 项，共 3 项。" + flags + instruction + "\n尚未交回：保留目录…\n尚未交回：核对原件";
  const entry = await logTrigger(raw, "delegation-batch-source");
  const preview = entry.getByText(/本批委派已交回/);
  expect(preview).toHaveTextContent("本批委派已交回 1 项，共 3 项。");
  expect(preview.textContent?.includes(failed)).toBe(flags.includes(failed));
  expect(preview.textContent?.includes("有分工已结束，尚未正式交回报告。")).toBe(flags.includes(missing));
  expect(preview.textContent).toContain("尚未交回 保留目录…\n尚未交回 核对原件");
  fireEvent.click(entry.getByRole("button", { name: "触发消息" }));
  expect(entry.getByText(/请核对未交付部分/).textContent).toBe(raw);
});

it("委派原话包含汇总分隔词且与未交回数不匹配时保留原文", async () => {
  const raw = "委派结果已汇总，已交回 1 项，共 2 项。" + failed + instruction + "\n尚未交回：按原格式核对：\n尚未交回：数量";
  const entry = await logTrigger(raw, "delegation-batch-source");
  expect(entry.getByText(/委派结果已汇总/).textContent).toBe(raw);
  expect(entry.queryByText(/本批委派已交回/)).toBeNull();
});

it.each([
  ["delivery-followup:assignment:13", { sender_id: "other" }], ["delivery-followup:assignment:13", { subarea_id: "other" }],
  ["delivery-followup:assignment:13", { channel_id: "other" }], ["unrelated", {}],
])("同文但来源不符的通知保持原话 %#", async (id, patch) => {
  const entry = await logTrigger(follow, id, patch);
  expect(entry.getByText(follow)).toBeVisible();
  expect(entry.queryByText(/首次核对/)).toBeNull();
});
