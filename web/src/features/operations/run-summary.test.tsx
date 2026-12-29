import { fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import OperationsPanel from ".";
import { setLocale } from "../../i18n";
import { RunSummary } from "./RunSummary";
import type { ApiRequest } from "./shared";

const at = "2026-12-02T00:00:00Z";
const finish = "2026-12-02T00:01:00Z";
const run = { id: "one", first_run_id: "one", member_id: "writer", member_name: "小林", session_id: "s",
  state: "succeeded", started_at: at, created_at: at, project_id: "p", channel_id: "c", rounds: 1, trust: "trusted_local" };

async function open(changes: object = {}, summary: object = {}) {
  const api = vi.fn(async (url: string) => {
    if (url === "/api/v1/me/agent-runs/one") return { ...run, ...changes };
    if (url.startsWith("/api/v1/me/session-logs")) return { items: [{ ...run, ...summary }] };
    return { items: [] };
  });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={api as ApiRequest} />);
  const list = within(await screen.findByRole("region", { name: "运行列表" }));
  fireEvent.click(await list.findByRole("button", { name: /已完成/ }));
  const detail = within(await screen.findByRole("region", { name: "运行详情" }));
  await detail.findByText("本轮状态");
  return { list, detail, api };
}

it.each([["trusted_local", "受信本地执行"], ["provider_sandbox", "Agent 沙箱"], ["os_kernel_sandbox", "操作系统沙箱"]])(
  "保留信任边界 %s，不从边界推断工作位置，匹配的单轮时间和状态不在会话内重复", async (trust, label) => {
    const { list, detail } = await open({ trust });
    expect(list.getByText("已完成")).toBeVisible();
    expect(detail.getByRole("heading", { name: "小林" })).toBeVisible();
    expect(detail.getByText("本轮状态").nextElementSibling).toHaveTextContent("已完成");
    expect(detail.getAllByText("已完成")).toHaveLength(1);
    expect(detail.queryByText("开始于")).toBeNull();
    expect(detail.getByText("开始时间").nextElementSibling?.querySelector("time")).toHaveAttribute("datetime", at);
    expect(detail.getByText("工作位置").nextElementSibling).toHaveTextContent("未确认");
    expect(detail.getByText("信任边界").nextElementSibling).toHaveTextContent(label);
    expect(detail.queryByText("回执状态")).toBeNull();
    expect(detail.queryByText("本轮模型")).toBeNull();
  },
);

it("早期发言读取失败只重试当前游标，空页保留运行事件和返回入口", async () => {
  const activity = vi.fn()
    .mockRejectedValueOnce({ status: 503, problem: { message: "暂时离线" } })
    .mockResolvedValueOnce({ messages: [] });
  const api = vi.fn(async (url: string) => {
    if (url.startsWith("/api/v1/me/session-logs")) return { items: [run] };
    if (url === "/api/v1/me/agent-runs/one") return { ...run, activity_next_cursor: "earlier/2",
      messages: [{ id: "latest", content: "本轮发言", created_at: at }] };
    if (url === "/api/v1/me/agent-runs/one/activity?before=earlier%2F2&limit=200") return activity();
    return { items: [] };
  });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={api as ApiRequest} />);
  const list = within(await screen.findByRole("region", { name: "运行列表" }));
  fireEvent.click(await list.findByRole("button", { name: /已完成/ }));
  const detail = within(await screen.findByRole("region", { name: "运行详情" }));
  fireEvent.click(await detail.findByRole("button", { name: "更早的成员发言" }));
  const error = await detail.findByRole("alert");
  expect(error).toHaveTextContent("成员发言读取失败：暂时离线");
  expect(detail.queryByText("这一页没有成员发言。")).toBeNull();
  expect(detail.getByRole("heading", { name: "运行时间线" })).toHaveFocus();
  fireEvent.click(within(error).getByRole("button", { name: "重新读取成员发言" }));
  expect((await detail.findByText("这一页没有成员发言。")).closest('[role="status"]')).toBeVisible();
  expect(detail.getByText("运行已登记")).toBeVisible();
  expect(detail.queryByRole("alert")).toBeNull();
  fireEvent.click(detail.getByRole("button", { name: "较新的成员发言" }));
  expect(detail.getByText("本轮发言")).toBeVisible();
  expect(activity).toHaveBeenCalledTimes(2);
});

it("本轮状态、回执和模型观察保留各自时间，优先显示原回执原因", async () => {
  const observed = "2026-12-02T00:00:30.000024Z";
  const { detail, api } = await open({ workspace_access: "项目 / 已隔离", reason: "旧记录",
    task_id: "task", attempt: { id: "attempt" }, receipt: { state: "failed", reason: "原回执\n读取失败", finished_at: finish,
      provider: { connection: {
        resolved_model: { provider: "sample", model: "family/model" }, account_provider: "vendor", config_revision: "v33",
      }, observed_at: observed } } }, { task_id: "task" });
  expect(detail.getByText("本轮状态").nextElementSibling).toHaveTextContent("已完成");
  expect(detail.getByText("回执状态").nextElementSibling).toHaveTextContent("失败");
  expect(detail.getByText("与本轮状态不一致")).toBeVisible();
  expect(detail.getByText("回执说明").nextElementSibling?.textContent).toBe("原回执\n读取失败");
  expect(detail.queryByText("运行说明")).toBeNull();
  expect(detail.getByText("工作位置").nextElementSibling).toHaveTextContent("项目 / 已隔离");
  expect(detail.getByText("本轮模型").nextElementSibling).toHaveTextContent("sample/family/model");
  expect(detail.getByText("本轮账户厂商").nextElementSibling).toHaveTextContent("vendor");
  expect(detail.getByText("本轮配置版本").nextElementSibling).toHaveTextContent("v33");
  for (const [label, value] of [["终态回执时间", finish], ["模型回执时间", observed]]) {
    const button = detail.getByText(label).nextElementSibling?.querySelector("button");
    expect(button).toHaveAccessibleDescription(value);
    expect(button).toHaveAttribute("data-tip", value);
  }
  fireEvent.click(detail.getByText("查看技术标识"));
  for (const [label, value] of [["运行 ID", "one"], ["项目 ID", "p"], ["频道 ID", "c"], ["成员 ID", "writer"],
    ["会话 ID", "s"], ["任务 ID", "task"], ["任务执行 ID", "attempt"]]) {
    expect(detail.getByText(label).nextElementSibling?.textContent).toBe(value);
  }
  expect(api.mock.calls.every(([url]) => url.startsWith("/api/v1/me/"))).toBe(true);
});

it("状态或起点不同保留会话值，缺少回执状态不补写，已有终态时刻和运行原因可查", async () => {
  const { detail } = await open({ state: "failed", reason: "运行中断", receipt: { finished_at: finish } },
    { started_at: "2026-12-01T23:59:58Z", failed_tools: true });
  expect(detail.getByText("会话开始于")).toBeVisible();
  expect(detail.getByText("列表记录").nextElementSibling).toHaveTextContent("已完成");
  expect(detail.getByText("有操作失败")).toBeVisible();
  expect(detail.getByText("本轮状态").nextElementSibling).toHaveTextContent("失败");
  expect(detail.queryByText("回执状态")).toBeNull();
  expect(detail.getByText("终态回执时间")).toBeVisible();
  expect(detail.getByText("运行说明").nextElementSibling).toHaveTextContent("运行中断");
});

it("收起后重开同一轮，等新回执再显示原因和核验操作", async () => {
  let reads = 0;
  const api = vi.fn(async (url: string) => {
    if (url.startsWith("/api/v1/me/session-logs")) return { items: [run] };
    if (url !== "/api/v1/me/agent-runs/one") return { items: [] };
    if (++reads === 1) return { ...run, state: "unknown", reason: "原执行方式已停用，无法确认进程退出" };
    return new Promise(() => {});
  });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={api as ApiRequest} />);
  const list = within(await screen.findByRole("region", { name: "运行列表" }));
  const pick = await list.findByRole("button", { name: /已完成/ });
  fireEvent.click(pick);
  await screen.findByText("原执行方式已停用，无法确认原进程已退出。");
  fireEvent.click(screen.getByRole("button", { name: "收起详情" }));
  fireEvent.click(pick);
  expect(screen.getByText("正在读取运行详情…")).toBeVisible();
  expect(screen.queryByText(/原执行方式/)).toBeNull();
  expect(screen.queryByRole("button", { name: /核验进程/ })).toBeNull();
  expect(reads).toBe(2);
});

const process = { pid: 11, pgid: 11, started_at: at, boot_id: "boot" };
const execution = { ...run, trust: "trusted_local" as const, process, delivery_id: "d", wakeup_id: "w", updated_at: finish, skills: [] };

it.each([
  ["执行回执落盘失败，等待对账", "执行回执保存失败，结果待核对。"],
  ["进程回执与原执行不符，等待核对", "进程回执与原执行不符，等待核对。"],
  ["未核实本轮输入接收回执，等待对账", "未确认本轮输入已接收，等待对账。"],
  ["执行终态未确认，等待对账", "执行结果尚未确认，等待对账。"],
  ["普通会话未取得匹配的内核停止回执，需对账", "普通会话未取得匹配的内核停止回执，需对账。"],
  ["执行端未取得内核停止回执，保留写入锁等待对账", "原生执行端未取得内核停止回执，写入锁仍保留，等待对账。"],
  ["工作树卷写入能力或执行端终态未确认，保留写入锁等待对账", "工作树写入能力或执行端终态尚未确认，写入锁仍保留，等待对账。"],
  ["服务重启，等待执行对账", "服务重启，执行结果待核对。"],
  ["原执行方式已停用，无法确认进程退出", "原执行方式已停用，无法确认原进程已退出。"],
  ["执行未完成，查看运行状态或对账", "执行未完成，请查看运行状态或对账。"],
  ["运行结果\n执行端未取得内核停止回执，保留写入锁等待对账", "运行结果\n执行端未取得内核停止回执，保留写入锁等待对账"],
])("仅归并同一条运行和回执说明，精确核对 %s", (reason, expected) => {
  render(<RunSummary run={{ ...execution, state: "unknown", reason, receipt: { state: "succeeded", reason, process } }} />);
  expect(screen.getByText("本轮状态").nextElementSibling).toHaveTextContent("结果未知");
  expect(screen.getByText("回执状态").nextElementSibling).toHaveTextContent("已完成");
  expect(screen.getByText("回执说明").nextElementSibling?.textContent).toBe(expected);
  expect(screen.queryByText("运行说明")).toBeNull();
  if (!reason.includes("保留写入锁")) expect(screen.queryByText(/写入锁/)).toBeNull();
});

it.each([
  ["unknown", "服务重启，等待执行对账", "服务重启，执行结果待核对。"],
  ["failed", "成员资格已变更，本轮未向项目写入文件", "成员资格已变更，本轮未向项目写入文件"],
  ["not_started", "重启前未启动，已重新排队", "重启前未启动，已重新排队"],
  ["aborted_after_crash", "已取消，提供方未启动", "提供方未启动，已取消。"],
  ["failed_reconciled", "已核对执行记录", "已核对执行记录"],
] as const)("保留 %s 的新结论和原回执，原记录不改写", (state, reason, expected) => {
  const receipt = { state: "failed" as const, reason: "原回执\n终态未确定", process };
  render(<RunSummary run={{ ...execution, state, reason, receipt }} />);
  expect(screen.getByText("运行说明").nextElementSibling?.textContent).toBe(expected);
  expect(screen.getByText("回执说明").nextElementSibling?.textContent).toBe(receipt.reason);
});

it("重试时撤下旧错误，播报详情读取进度，重读不匹配不显示本轮操作", async () => {
  let release!: (result: unknown) => void;
  let reads = 0;
  const api = vi.fn(async (url: string) => {
    if (url === "/api/v1/me/agent-runs/one") {
      if (++reads === 1) throw { status: 403, problem: { message: "未能核实本次运行。" } };
      return new Promise(resolve => { release = resolve; });
    }
    return { items: [run] };
  });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={api as ApiRequest} />);
  const list = within(await screen.findByRole("region", { name: "运行列表" }));
  fireEvent.click(await list.findByRole("button", { name: /已完成/ }));
  const detail = within(await screen.findByRole("region", { name: "运行详情" }));
  fireEvent.click(await detail.findByRole("button", { name: "重新读取运行详情" }));
  expect(await detail.findByText("正在读取运行详情…")).toHaveAttribute("role", "status");
  expect(detail.queryByRole("alert")).toBeNull();
  release({ ...run, member_id: "other" });
  expect(await detail.findByRole("alert")).toHaveTextContent("无法核对所选运行");
  expect(detail.queryByText("本轮状态")).toBeNull();
  expect(detail.queryByRole("button", { name: "查看追踪" })).toBeNull();
  expect(reads).toBe(2);
});

it("切换语言会更新执行说明和信任边界，保留成员名称与原始回执", async () => {
  const receipt = { state: "failed" as const, reason: "原回执\n终态未确定", process };
  const record = { ...execution, state: "unknown" as const, reason: "服务重启，等待执行对账", receipt };
  const view = render(<RunSummary run={record} />);
  expect(screen.getByText("服务重启，执行结果待核对。")).toBeVisible();
  try {
    await setLocale("en-US");
    view.rerender(<RunSummary run={record} />);
    expect(screen.getByText("Trusted local execution")).toBeVisible();
    expect(screen.getByText("The service restarted. Verify the result.")).toBeVisible();
    expect(screen.getByRole("heading", { name: "小林" })).toBeVisible();
    expect(screen.getByText("Receipt notes").nextElementSibling?.textContent).toBe(receipt.reason);
  } finally {
    await setLocale("zh-CN");
  }
});
