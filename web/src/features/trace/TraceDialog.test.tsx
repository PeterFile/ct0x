import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { stubDialogMethods } from "../../test/dialog";
import OperationsPanel from "../operations";
import type { ApiRequest } from "../operations/shared";

stubDialogMethods();

const at = (seconds: number) => new Date(Date.UTC(2026, 10, 21, 9, 0, seconds)).toISOString();

async function open(detail: object) {
  const run = { id: "current", member_id: "worker", member_name: "数据成员", trust: "trusted_local", state: "succeeded", created_at: at(0), ...detail };
  const request = vi.fn(async (path: string) => path.endsWith("/current") ? run : { items: [run], next_cursor: "" });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest} />);
  const list = within(await screen.findByRole("region", { name: "运行列表" }));
  const state = run.state === "failed" ? /^失败 ·/ : run.state === "running" ? /^运行中 ·/ : /^已完成 ·/;
  fireEvent.click(await list.findByRole("button", { name: state }));
  return within(await screen.findByRole("region", { name: "运行详情" }));
}

async function showTrace(detail: ReturnType<typeof within>) {
  fireEvent.click(await detail.findByRole("button", { name: "查看追踪" }));
  await act(() => vi.dynamicImportSettled());
}

const receipt = {
  state: "succeeded", text: "答复未用作步骤", finished_at: at(10),
  phases: [
    { phase: "thinking", sequence: 1, started_at: at(0), finished_at: at(2), text: "未公开的思考" },
    { phase: "responding", sequence: 8, started_at: at(9), finished_at: at(10) },
  ],
  tools: [
    { index: 1, kind: "read", state: "succeeded", summary: "销售.csv", pending_at: at(2), started_at: at(3), finished_at: at(7) },
    { index: 2, kind: "command", state: "failed", summary: "禁止显示 && secret", name: "commandExecution", finished_at: at(9) },
    { index: 3, kind: "connector", state: "running", uncertain: true, started_at: at(4) },
  ],
  usage: { input_tokens: 860, output_tokens: 83, cache_read_tokens: 49 },
  first_call_usage: { input_tokens: 123, output_tokens: 25, cache_read_tokens: 21 },
  accounting: { complete: true, response_ids: ["private-id"], cache_write_tokens: 17,
    cost: { amount: "0.003", currency: "USD", basis: "cli_estimate" } },
};

it("只按实际回执定位步骤、搜索和查看详情，保留并行和缺少时间的记录", async () => {
  const detail = await open({
    receipt: { ...receipt, tools: [...receipt.tools,
      { index: 4, kind: "edit", source: "native", state: "succeeded", summary: "新表.txt", started_at: at(4), finished_at: at(6) },
    ] },
    public_explanation: "计划查询所有余额",
  });
  await showTrace(detail);
  const dialog = await screen.findByRole("dialog", { name: "追踪" });
  const trace = within(dialog);
  expect(dialog).not.toHaveTextContent(/未公开|private-id|secret|计划查询|答复未用作步骤|commandExecution/);
  expect(trace.queryByRole("button", { name: "用量构成" })).toBeNull();
  const usage = within(trace.getByLabelText("本轮用量"));
  expect(usage.getByText("本轮耗时").nextElementSibling).toHaveTextContent("10 秒");
  expect(usage.getByText("费用").nextElementSibling).toHaveTextContent("估算 $0.003");
  expect(usage.getByText("Token").nextElementSibling).toHaveTextContent("943");
  expect(usage.getByText("缓存读取")).toBeVisible();
  expect(usage.getByText("缓存读取").nextElementSibling).toHaveTextContent("49");
  expect(usage.getByText("模型调用").nextElementSibling).toHaveTextContent("≥ 1");
  expect(usage.getByText("工具调用").nextElementSibling).toHaveTextContent("4");
  expect(usage.getByText("失败").nextElementSibling).toHaveTextContent("1");
  expect(usage.getByText("失败").nextElementSibling).toHaveAttribute("data-tone", "danger");
  expect(trace.queryByRole("button", { name: /等待执行.*读取文件/ })).toBeNull();
  expect(trace.getByRole("button", { name: /调用连接器/ })).toHaveTextContent("待核对");
  const search = trace.getByRole("searchbox", { name: "搜索步骤" });
  fireEvent.change(search, { target: { value: "等待执行" } });
  expect(trace.getByRole("button", { name: /等待执行.*读取文件/ })).toHaveTextContent("1 秒");
  fireEvent.change(search, { target: { value: "新表" } });
  expect(trace.queryByText("模型思考")).toBeNull();
  expect(trace.getByRole("button", { name: /编辑文件/ })).toHaveTextContent("2 秒");
  fireEvent.click(trace.getByRole("button", { name: "最慢步骤" }));
  expect(search).toHaveValue("");
  const slowest = trace.getByRole("button", { name: /^读取文件.*销售/ });
  expect(slowest).toHaveFocus();
  expect(slowest).toHaveTextContent("4 秒");
  expect(slowest).toHaveAttribute("aria-expanded", "true");
  fireEvent.click(trace.getByRole("button", { name: "定位错误" }));
  const failed = trace.getByRole("button", { name: /运行命令/ });
  expect(failed).toHaveFocus();
  expect(failed).toHaveTextContent("耗时未知");
  expect(trace.getByText("结束时间")).toBeVisible();
  fireEvent.click(trace.getByRole("button", { name: "关闭追踪" }));
  expect(screen.queryByRole("dialog")).toBeNull();
});

it("排队只用等待和执行时刻，搜索时区分原图例和命中内容", async () => {
  const detail = await open({ receipt });
  await showTrace(detail);
  const trace = within(await screen.findByRole("dialog", { name: "追踪" }));
  const search = trace.getByRole("searchbox", { name: "搜索步骤" });
  fireEvent.change(search, { target: { value: "已开始执行" } });
  const legend = trace.getByRole("group", { name: "原时间线图例" });
  for (const text of ["公开阶段", "工具", "等待", "失败"]) expect(within(legend).getByText(text)).toBeVisible();
  const wait = trace.getByRole("button", { name: /等待执行.*销售.csv/ });
  fireEvent.click(wait);
  const info = trace.getByLabelText("步骤详情");
  expect(info).toHaveAccessibleDescription(/等待执行.*销售.csv/);
  expect(within(info).getByText("进入等待").nextElementSibling).toHaveTextContent(/:02\.000/);
  expect(within(info).getByText("开始执行").nextElementSibling).toHaveTextContent(/:03\.000/);
  expect(info).toHaveTextContent("已开始执行");
  expect(info).not.toHaveTextContent(/开始时间|结束时间|记录时间/);
  fireEvent.click(trace.getByRole("button", { name: "定位错误" }));
  expect(search).toHaveValue("");
  expect(trace.getByRole("group", { name: "时间线图例" })).toBeVisible();
  expect(trace.getByLabelText("步骤详情")).toHaveTextContent("操作失败");
});

it("只有排队记录时不画已执行工具图例，不补开始或结束时刻", async () => {
  const detail = await open({ state: "running", active_tools: [
    { index: 1, kind: "read", state: "pending", pending_at: at(3), summary: "表头.md" },
  ] });
  await showTrace(detail);
  const trace = within(await screen.findByRole("dialog", { name: "追踪" }));
  const legend = within(trace.getByRole("group", { name: "时间线图例" }));
  expect(legend.getByText("等待")).toBeVisible();
  expect(legend.getByText("工具")).not.toBeVisible();
  fireEvent.click(trace.getByRole("button", { name: /读取文件.*等待执行/ }));
  const info = trace.getByLabelText("步骤详情");
  expect(info).toHaveTextContent("进入等待");
  expect(info).not.toHaveTextContent(/开始时间|开始执行|结束时间|记录时间/);
});

it("首条公开记录前单列耗时，分段只看接收回执，不计入步骤和最慢排名", async () => {
  const detail = await open({ accepted_at: at(2), receipt: {
    finished_at: at(10), phases: [receipt.phases[1]],
    tools: [{ index: 1, kind: "read", state: "succeeded", started_at: at(7), finished_at: at(9) }],
  } });
  await showTrace(detail);
  const trace = within(await screen.findByRole("dialog"));
  expect(trace.getByText("实际步骤 · 2")).toBeVisible();
  const lead = trace.getByRole("button", { name: /首条记录前/ });
  expect(lead).toHaveTextContent("7 秒");
  expect(lead).toHaveTextContent("准备 2 秒");
  expect(lead).not.toHaveTextContent("全部用于准备");
  fireEvent.click(lead);
  expect(trace.getByText("运行开始至执行端接收").nextElementSibling).toHaveTextContent("2 秒");
  expect(trace.getByText("接收至首条记录").nextElementSibling).toHaveTextContent("5 秒");
  fireEvent.click(trace.getByRole("button", { name: "最慢步骤" }));
  expect(trace.getByRole("button", { name: /读取文件/ })).toHaveFocus();
  expect(lead).toHaveAttribute("aria-expanded", "false");
  fireEvent.change(trace.getByRole("searchbox"), { target: { value: "读取" } });
  expect(trace.queryByText("首条记录前")).toBeNull();
});

it("准备占满首段时只写一次总时长，展开仍能核对零秒和首尾时刻", async () => {
  const detail = await open({ accepted_at: at(7), receipt: {
    finished_at: at(10), tools: [{ index: 1, kind: "read", state: "succeeded", started_at: at(7), finished_at: at(9) }],
  } });
  await showTrace(detail);
  const trace = within(await screen.findByRole("dialog"));
  const lead = trace.getByRole("button", { name: /首条记录前.*全部用于准备/ });
  expect(lead.textContent?.match(/7 秒/g)).toHaveLength(1);
  expect(trace.getByText("实际步骤 · 1")).toBeVisible();
  fireEvent.click(lead);
  const group = within(trace.getByLabelText("首条记录前的耗时"));
  expect(group.getByText("运行开始").nextElementSibling).toHaveTextContent(/:00\.000/);
  expect(group.getByText("运行开始至执行端接收").nextElementSibling).toHaveTextContent("7 秒");
  expect(group.getByText("接收至首条记录").nextElementSibling).toHaveTextContent("0 秒");
  expect(group.getByText("首条可见记录").nextElementSibling).toHaveTextContent(/:07\.000/);
  fireEvent.click(trace.getByRole("button", { name: "最慢步骤" }));
  expect(trace.getByRole("button", { name: /读取文件.*2 秒/ })).toHaveFocus();
});

it("首段接收只差一毫秒仍按部分准备展示", async () => {
  const detail = await open({ accepted_at: new Date(Date.parse(at(7)) - 1).toISOString(), receipt: {
    finished_at: at(10), tools: [{ index: 1, kind: "read", state: "succeeded", started_at: at(7), finished_at: at(9) }],
  } });
  await showTrace(detail);
  const trace = within(await screen.findByRole("dialog"));
  const lead = trace.getByRole("button", { name: /首条记录前/ });
  expect(lead).not.toHaveTextContent("全部用于准备");
  expect(lead).toHaveTextContent("准备 6,999 毫秒");
  fireEvent.click(lead);
  expect(trace.getByText("接收至首条记录").nextElementSibling).toHaveTextContent("1 毫秒");
});

it("零值时间不占用时间范围，不能以空时间推出准备耗时", async () => {
  const empty = "0001-01-01T00:00:00Z";
  const detail = await open({ created_at: empty, receipt: {
    finished_at: empty, tools: [{ index: 1, kind: "read", state: "succeeded", started_at: at(7), finished_at: at(9) }],
  } });
  await showTrace(detail);
  const trace = within(await screen.findByRole("dialog"));
  expect(trace.queryByText("首条记录前")).toBeNull();
  expect(trace.getByText("按已记录的时间范围")).toBeVisible();
  expect(trace.getByRole("slider")).toHaveAttribute("max", "2000");
});

it("首条记录与运行同时开始时不添加耗时条", async () => {
  const detail = await open({ receipt });
  await showTrace(detail);
  expect(within(await screen.findByRole("dialog")).queryByText("首条记录前")).toBeNull();
});

it("按观测时间回放，支持暂停、拖动、重播和调速", async () => {
  const detail = await open({ receipt });
  await showTrace(detail);
  const trace = within(await screen.findByRole("dialog"));
  const slider = trace.getByRole("slider", { name: "回放位置" });
  const rows = screen.getByRole("dialog").querySelector<HTMLOListElement>(".trace-rows")!;
  const speed = trace.getByRole("combobox", { name: "回放速度" });
  expect(rows).not.toHaveAttribute("data-replaying");
  expect(trace.getByRole("group", { name: "时间轴回放" })).not.toHaveAttribute("aria-describedby");
  expect(within(speed).getAllByRole("option").map(item => item.textContent)).toEqual(["0.5×", "1×", "2×", "4×"]);
  vi.useFakeTimers();
  try {
    fireEvent.change(trace.getByRole("combobox", { name: "回放速度" }), { target: { value: "2" } });
    fireEvent.click(trace.getByRole("button", { name: "回放" }));
    act(() => vi.advanceTimersByTime(1000));
    expect(slider).toHaveValue("2000");
    expect(rows.style.getPropertyValue("--playhead")).toBe("20%");
    expect(rows).toHaveAttribute("data-playing");
    expect(slider).toHaveAttribute("aria-valuetext", "2 秒");
    fireEvent.click(trace.getByRole("button", { name: "暂停" }));
    act(() => vi.advanceTimersByTime(1000));
    expect(slider).toHaveValue("2000");
    expect(rows).not.toHaveAttribute("data-playing");
    expect(rows).toHaveAttribute("data-replaying");
    fireEvent.click(trace.getByRole("button", { name: "回放" }));
    act(() => vi.advanceTimersByTime(500));
    expect(slider).toHaveValue("3000");
    fireEvent.pointerDown(slider);
    act(() => vi.advanceTimersByTime(500));
    expect(slider).toHaveValue("3000");
    expect(rows).not.toHaveAttribute("data-playing");
    fireEvent.click(trace.getByRole("button", { name: "回放" }));
    fireEvent.change(slider, { target: { value: "9000" } });
    expect(rows.style.getPropertyValue("--playhead")).toBe("90%");
    expect(rows).not.toHaveAttribute("data-playing");
    fireEvent.click(trace.getByRole("button", { name: "回放" }));
    act(() => vi.advanceTimersByTime(600));
    expect(slider).toHaveValue("10000");
    expect(rows).not.toHaveAttribute("data-replaying");
    expect(rows).not.toHaveAttribute("data-playing");
    fireEvent.change(speed, { target: { value: "0.5" } });
    fireEvent.click(trace.getByRole("button", { name: "回放" }));
    act(() => vi.advanceTimersByTime(400));
    expect(slider).toHaveAttribute("aria-valuetext", "200 毫秒");
    fireEvent.click(trace.getByRole("button", { name: "回到起点" }));
    act(() => vi.advanceTimersByTime(400));
    expect(slider).toHaveValue("0");
    expect(rows.style.getPropertyValue("--playhead")).toBe("0%");
    expect(rows).not.toHaveAttribute("data-playing");
  } finally {
    vi.useRealTimers();
  }
});

it("没有步骤不显示空追踪，计划文字不会成为实际记录", async () => {
  const detail = await open({ public_explanation: "计划核对", receipt: { finished_at: at(1) } });
  expect(await detail.findByText("计划核对")).toBeVisible();
  expect(detail.queryByRole("button", { name: "查看追踪" })).toBeNull();
});

it("不从阶段、更新时间或不可信回执推算调用次数、时长和成本", async () => {
  const detail = await open({ state: "running", updated_at: at(10), active_tools_cropped: true,
    active_phases: [{ phase: "thinking", started_at: at(2), sequence: 2 }],
    active_tools: [{ index: 1, kind: "read", state: "running", started_at: "invalid" }],
  });
  await showTrace(detail);
  const trace = within(await screen.findByRole("dialog"));
  const usage = within(trace.getByLabelText("本轮用量"));
  for (const label of ["模型调用", "费用", "Token", "缓存读取", "本轮耗时"]) expect(usage.getByText(label).nextElementSibling).toHaveTextContent("未知");
  expect(usage.getByText("工具调用").nextElementSibling).toHaveTextContent("≥ 1");
  expect(usage.getByText("失败").nextElementSibling).toHaveTextContent("0");
  expect(usage.getByText("失败").nextElementSibling).not.toHaveAttribute("data-tone");
  expect(trace.getByText(/记录不完整/)).toBeVisible();
  expect(trace.getByRole("button", { name: "最慢步骤" })).toBeDisabled();
  expect(trace.getByRole("button", { name: "回放" })).toBeDisabled();
  expect(trace.getByRole("button", { name: "回到起点" })).toBeDisabled();
  expect(trace.getByRole("combobox", { name: "回放速度" })).toBeDisabled();
  expect(trace.getByRole("slider", { name: "回放位置" })).toBeDisabled();
  expect(trace.getByRole("slider", { name: "回放位置" })).toHaveAttribute("aria-valuetext", "时间不足");
  expect(trace.getByRole("group", { name: "时间轴回放" })).toHaveAccessibleDescription("时间不足");
});

it("按顺序定位多处错误，不用无效的时间或用量证明完成", async () => {
  const detail = await open({ receipt: {
    ...receipt, state: "unknown", first_call_usage: undefined,
    tools: [
      { index: 1, kind: "command", state: "failed", started_at: at(3), finished_at: at(1) },
      { index: 2, kind: "read", state: "failed", finished_at: at(6) },
    ],
    accounting: { cost: { amount: "-1", currency: "USD", basis: "cli_estimate" }, cache_write_tokens: 900 },
  } });
  await showTrace(detail);
  const trace = within(await screen.findByRole("dialog"));
  const usage = within(trace.getByLabelText("本轮用量"));
  expect(trace.queryByRole("button", { name: "用量构成" })).toBeNull();
  for (const label of ["本轮耗时", "费用", "模型调用"]) expect(usage.getByText(label).nextElementSibling).toHaveTextContent("未知");
  expect(usage.getByText("缓存读取").nextElementSibling).toHaveTextContent("49");
  expect(usage.getByText("失败").nextElementSibling).toHaveTextContent("2");
  expect(usage.getByText("失败").nextElementSibling).toHaveAttribute("data-tone", "danger");
  const next = trace.getByRole("button", { name: "下一处错误" });
  fireEvent.click(next);
  expect(trace.getByRole("button", { name: /运行命令/ })).toHaveFocus();
  expect(trace.getByRole("button", { name: /运行命令/ })).toHaveTextContent("耗时未知");
  fireEvent.click(next);
  expect(trace.getByRole("button", { name: /读取文件/ })).toHaveFocus();
  fireEvent.click(next);
  expect(trace.getByRole("button", { name: /运行命令/ })).toHaveFocus();
});

it("连续命令在一行保留各自时间，搜索和定位直达原操作", async () => {
  const command = { kind: "command", source: "native", name: "bash", state: "succeeded" };
  const detail = await open({ receipt: { ...receipt, phases: [], tools: [
    { ...command, index: 1, started_at: at(1), finished_at: at(2) },
    { ...command, index: 2, started_at: at(3), finished_at: at(6) },
    { ...command, index: 3, state: "failed", summary: "go test", started_at: at(6), finished_at: at(7) },
    { ...command, index: 4, summary: "git diff", started_at: at(7), finished_at: at(8) },
    { ...command, index: 5, summary: "rg", finished_at: at(9) },
    { ...command, index: 6, uncertain: true, started_at: at(9), finished_at: at(10) },
  ] } });
  await showTrace(detail);
  const trace = within(await screen.findByRole("dialog"));
  const group = trace.getByRole("button", { name: /运行命令.*bash.*2 次/ });
  expect(group).toHaveAttribute("aria-expanded", "false");
  expect(trace.getByText("工具调用").nextElementSibling).toHaveTextContent("6");
  expect(trace.getByRole("button", { name: /查看改动.*git diff/ })).toBeVisible();
  expect(trace.getByRole("button", { name: /搜索文本.*rg/ })).toHaveTextContent("耗时未知");
  expect(trace.getByRole("button", { name: /运行命令.*待核对/ })).toBeVisible();
  fireEvent.click(group);
  expect(trace.getByRole("button", { name: /运行命令.*bash\s*1 秒/ })).toBeVisible();
  fireEvent.click(group);
  const search = trace.getByRole("searchbox");
  fireEvent.change(search, { target: { value: "第 2 次" } });
  expect(trace.getAllByRole("listitem")).toHaveLength(1);
  expect(trace.getByRole("button", { name: /运行命令.*3 秒/ })).toBeVisible();
  fireEvent.click(trace.getByRole("button", { name: "最慢步骤" }));
  expect(trace.getByRole("button", { name: /运行命令.*3 秒/ })).toHaveFocus();
  expect(trace.getByLabelText("步骤详情")).toHaveTextContent("第 2 次");
  fireEvent.click(trace.getByRole("button", { name: "定位错误" }));
  expect(trace.getByRole("button", { name: /运行测试.*go test.*失败/ })).toHaveFocus();
});

it("相邻文件和同一平台操作分组，保留每个文件名和独立发言", async () => {
  const read = { kind: "read", state: "succeeded", name: "Read", source: "native" };
  const tool = { kind: "connector", state: "succeeded", source: "platform", operation: "read_history" };
  const detail = await open({ receipt: { ...receipt, phases: [], tools: [
    { ...read, index: 1, summary: "README.md", started_at: at(1), finished_at: at(3) },
    { ...read, index: 2, summary: "main.go", started_at: at(2), finished_at: at(4) },
    { ...tool, index: 3, started_at: at(4), finished_at: at(5) },
    { ...tool, index: 4, started_at: at(5), finished_at: at(6) },
    { ...tool, index: 5, operation: "send_message", started_at: at(6), finished_at: at(7) },
  ] } });
  await showTrace(detail);
  const trace = within(await screen.findByRole("dialog"));
  expect(trace.getByRole("button", { name: /读取文件.*2 次/ })).toBeVisible();
  expect(trace.getByRole("button", { name: /检索与回读历史.*2 次/ })).toBeVisible();
  expect(trace.getByRole("button", { name: /发送消息/ })).toHaveTextContent("1 秒");
  fireEvent.change(trace.getByRole("searchbox"), { target: { value: "main.go" } });
  expect(trace.getByRole("button", { name: /读取文件.*main.go/ })).toHaveTextContent("2 秒");
  expect(trace.queryByText(/README/)).toBeNull();
});

it("按公开摘要区分同一 shell 的不同命令，只归纳完整且单一的工作阶段", async () => {
  const tools = ["ls", "ls", "head", "sed", "grep", "sleep", "go test", "npm test", "node", "python"].map((summary, i) => ({
    index: i + 1, kind: "command", name: "bash", summary, state: "succeeded", started_at: at(i), finished_at: at(i + 1),
  }));
  const detail = await open({ receipt: { ...receipt, tools, phases: [
    { phase: "working", sequence: 1, started_at: at(0), finished_at: at(2) },
    { phase: "working", sequence: 4, started_at: at(2), finished_at: at(10) },
  ] } });
  await showTrace(detail);
  const trace = within(await screen.findByRole("dialog"));
  expect(trace.queryByText(/执行工作/)).toBeNull();
  expect(trace.getByRole("button", { name: /^查看目录.*ls.*2 次/ })).toBeVisible();
  for (const title of [/读取开头.*head/, /处理文本.*sed/, /搜索文本.*grep/, /暂停执行.*sleep/,
    /运行测试.*go test/, /运行测试.*npm test/, /运行命令.*node/, /运行命令.*python/]) {
    expect(trace.getByRole("button", { name: title })).toHaveTextContent("1 秒");
  }
  expect(trace.getByText("工具调用").nextElementSibling).toHaveTextContent("10");
  fireEvent.click(trace.getByRole("button", { name: "最慢步骤" }));
  expect(trace.getByRole("button", { name: /^执行工作\s*8 秒/ })).toHaveFocus();
  expect(trace.getByRole("button", { name: /执行工作.*含查看目录/ })).toHaveTextContent("2 秒");
  expect(trace.getAllByRole("button", { name: /^查看目录.*ls/ })).toHaveLength(2);
});

it("归并时只略过有对应工具的工作和排队，保留独立等待、异常和未完成的操作", async () => {
  const read = { kind: "read", state: "succeeded", source: "native" };
  const detail = await open({ receipt: { ...receipt, phases: [
    { phase: "working", sequence: 1, started_at: at(0), finished_at: at(1) },
    { phase: "thinking", sequence: 2, started_at: at(1), finished_at: at(2) },
    { phase: "working", sequence: 3, started_at: at(2), finished_at: at(9) },
    { phase: "awaiting_receipt", sequence: 4, started_at: at(9), finished_at: at(10) },
  ], tools: [
    { ...read, index: 1, summary: "go.mod", pending_at: at(2), started_at: at(3), finished_at: at(4) },
    { ...read, index: 2, summary: "package.json", pending_at: at(4), started_at: at(5), finished_at: at(6) },
    { ...read, index: 3, summary: "todo.md", state: "failed", pending_at: at(6), finished_at: at(7) },
    { ...read, index: 4, summary: "spec.md", state: "pending", pending_at: at(8) },
  ] } });
  await showTrace(detail);
  const trace = within(await screen.findByRole("dialog"));
  expect(trace.getByRole("button", { name: /执行工作/ })).toHaveTextContent("1 秒");
  expect(trace.getByRole("button", { name: /读取文件.*go.mod、package.json.*2 次/ })).toBeVisible();
  expect(trace.getByRole("button", { name: /等待执行.*读取文件/ })).toHaveTextContent("耗时未知");
  expect(trace.getByRole("button", { name: /todo.md.*失败/ })).toBeVisible();
  expect(trace.getByRole("button", { name: /spec.md.*等待执行/ })).toBeVisible();
  expect(trace.getByRole("button", { name: /等待回执/ })).toBeVisible();
  const overview = trace.getByRole("button", { name: /阶段概览.*7 秒.*最慢/ });
  expect(overview).toHaveAccessibleName(/查看阶段和排队明细/);
  expect(overview.querySelectorAll(".trace-track i[data-kind=wait]")).toHaveLength(2);
  fireEvent.click(overview);
  expect(trace.getByRole("button", { name: /执行工作.*7 秒/ })).toHaveFocus();
  expect(trace.getAllByRole("button", { name: /等待执行.*读取文件/ })).toHaveLength(3);
  expect(trace.getAllByRole("button", { name: /执行工作/ })).toHaveLength(2);
  fireEvent.click(trace.getByRole("button", { name: "主要步骤" }));
  expect(trace.getByRole("button", { name: /读取文件.*2 次/ })).toBeVisible();
});

it("只有可识别的公开动作才合并，相同摘要不复述，隐藏命令和缺少开始的等待各自可查", async () => {
  const command = { kind: "command", state: "succeeded", started_at: at(1), finished_at: at(2) };
  const detail = await open({ receipt: { ...receipt, phases: [], tools: [
    { ...command, index: 1 }, { ...command, index: 2 },
    { ...command, index: 3, name: "bash", summary: "private && one" },
    { ...command, index: 4, name: "bash", summary: "private && two" },
    { ...command, index: 5, kind: "read", summary: "读取文件", pending_at: at(0), started_at: undefined },
  ] } });
  await showTrace(detail);
  const trace = within(await screen.findByRole("dialog"));
  expect(trace.getAllByRole("button", { name: /^运行命令/ })).toHaveLength(4);
  expect(trace.queryByText(/private/)).toBeNull();
  expect(trace.queryByText(/读取文件 · 读取文件/)).toBeNull();
  const pending = trace.getByRole("button", { name: /等待执行.*读取文件.*未见开始/ });
  fireEvent.click(pending);
  expect(trace.getByLabelText("步骤详情")).toHaveTextContent("第 5 次");
  expect(trace.getByLabelText("步骤详情")).not.toHaveTextContent("结束时间");
});

it("执行失败点只标一次失败，定位与搜索仍指向该条执行回执", async () => {
  const detail = await open({ state: "failed", receipt: { ...receipt, tools: [], state: "failed" } });
  await showTrace(detail);
  const trace = within(await screen.findByRole("dialog"));
  const row = trace.getByRole("button", { name: /运行失败/ });
  expect(row.textContent?.match(/失败/g)).toHaveLength(1);
  expect(row).toHaveTextContent("仅记录时刻");
  fireEvent.change(trace.getByRole("searchbox"), { target: { value: "失败" } });
  expect(trace.getByRole("list", { name: "实际步骤" }).querySelectorAll("li")).toHaveLength(1);
  fireEvent.click(trace.getByRole("button", { name: "定位错误" }));
  expect(row).toHaveFocus();
  expect(trace.getByLabelText("步骤详情")).toHaveTextContent("执行回执");
  expect(trace.getByLabelText("步骤详情")).toHaveTextContent("记录时间");
});
