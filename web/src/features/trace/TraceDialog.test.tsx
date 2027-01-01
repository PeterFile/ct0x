import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { holdDialogExit, stubDialogMethods } from "../../test/dialog";
import OperationsPanel from "../operations";
import type { ApiRequest } from "../operations/shared";

stubDialogMethods();

const at = (seconds: number) => new Date(Date.UTC(2026, 10, 21, 9, 0, seconds)).toISOString();

async function open(detail: object) {
  const run = { id: "current", member_id: "worker", member_name: "数据成员", trust: "trusted_local", state: "succeeded", created_at: at(0), ...detail };
  const request = vi.fn(async (path: string) => path.endsWith("/current") ? run : { items: [run], next_cursor: "" });
  render(<OperationsPanel section="runs" revision={0} members={[]} request={request as ApiRequest} />);
  const list = within(await screen.findByRole("region", { name: "运行列表" }));
  const state = run.state === "failed" ? /^失败 / : run.state === "running" ? /^运行中 / : /^已完成 /;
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
    { phase: "working", sequence: 2, started_at: at(2), finished_at: at(9) },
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

it("只按实际回执展示精简步骤、搜索和最慢标记，移除工具栏与详情抽屉并隐藏私有内容", async () => {
  const detail = await open({
    accepted_at: at(1),
    receipt: { ...receipt, tools: [...receipt.tools,
      { index: 4, kind: "edit", source: "native", state: "succeeded", summary: "新表.txt", started_at: at(4), finished_at: at(6) },
    ] },
    public_explanation: "计划查询所有余额",
  });
  await showTrace(detail);
  const dialog = await screen.findByRole("dialog", { name: "追踪" });
  const trace = within(dialog);
  expect(dialog).not.toHaveTextContent(/未公开|private-id|secret|计划查询|答复未用作步骤|commandExecution/);
  for (const removed of ["用量构成", "阶段概览", "主要步骤", "全部记录", "最慢步骤", "下一处错误", "定位错误", "首条记录前", "执行工作"]) {
    expect(trace.queryByText(removed)).toBeNull();
  }
  expect(dialog.querySelector(".trace-toolbar")).toBeNull();
  expect(dialog.querySelector(".trace-actions")).toBeNull();
  const usage = within(trace.getByLabelText("本轮用量"));
  expect(usage.getByText("本轮耗时").nextElementSibling).toHaveTextContent("10 秒");
  expect(usage.getByText("费用").nextElementSibling).toHaveTextContent("估算 $0.003");
  expect(usage.getByText("Token").nextElementSibling).toHaveTextContent("943");
  expect(usage.getByText("缓存读取").nextElementSibling).toHaveTextContent("49");
  expect(usage.getByText("模型调用").nextElementSibling).toHaveTextContent("≥ 1");
  expect(usage.getByText("工具调用").nextElementSibling).toHaveTextContent("4");
  expect(usage.getByText("失败").nextElementSibling).toHaveTextContent("1");
  expect(usage.getByText("失败").nextElementSibling).toHaveAttribute("data-tone", "danger");

  const items = trace.getAllByRole("listitem");
  expect(items).toHaveLength(6);
  expect(trace.queryByText(/等待执行.*读取文件/)).toBeNull();
  expect(items[0]).toHaveTextContent(/思考.*2 秒/);
  const slowest = items.find(item => item.textContent?.includes("读取文件 销售.csv"))!;
  expect(slowest).toHaveTextContent("4 秒");
  expect(slowest.querySelector(".trace-slowest")).toHaveTextContent("最慢");
  const connector = items.find(item => item.textContent?.includes("调用连接器"))!;
  expect(connector).toHaveTextContent("待核对");
  const failed = items.find(item => item.getAttribute("data-failed") === "true")!;
  expect(failed).toHaveTextContent(/运行命令.*失败.*耗时未知/);
  expect(failed.querySelector(".trace-track i svg")).not.toBeNull();
  const responding = items.find(item => item.textContent?.includes("回答"))!;
  expect(responding).toHaveTextContent("1 秒");

  expect(trace.queryByRole("button", { name: /读取文件.*销售/ })).toBeNull();
  fireEvent.click(slowest.querySelector(".trace-row")!);
  expect(trace.queryByLabelText("步骤详情")).toBeNull();
  expect(trace.queryByText("来源")).toBeNull();
  expect(trace.queryByText("开始时间")).toBeNull();
  expect(trace.queryByText("结束时间")).toBeNull();

  const search = trace.getByRole("searchbox", { name: "搜索步骤" });
  fireEvent.change(search, { target: { value: "新表" } });
  expect(trace.getByText("匹配 1 / 6")).toBeVisible();
  expect(trace.getAllByRole("listitem")).toHaveLength(1);
  expect(trace.getByRole("listitem")).toHaveTextContent(/编辑文件 新表\.txt.*2 秒/);
  expect(trace.queryByText("思考")).toBeNull();
  const legend = within(trace.getByRole("group", { name: "原时间线图例" }));
  for (const text of ["调用模型", "调用工具", "失败"]) expect(legend.getByText(text)).toBeVisible();
  expect(legend.queryByText("模型记录点")).toBeNull();
  fireEvent.click(trace.getByRole("button", { name: "清空步骤搜索" }));
  expect(trace.getAllByRole("listitem")).toHaveLength(6);
  fireEvent.click(trace.getByRole("button", { name: "关闭追踪" }));
  expect(screen.queryByRole("dialog")).toBeNull();
});

it("追踪先保护组合输入再清空搜索，关闭后不抢回用户移走的焦点", async () => {
  const detail = await open({ receipt });
  const entry = detail.getByRole("button", { name: "查看追踪" });
  await showTrace(detail);
  const dialog = screen.getByRole<HTMLDialogElement>("dialog", { name: "追踪" });
  const input = within(dialog).getByRole("searchbox", { name: "搜索步骤" });
  fireEvent.keyDown(dialog, { key: "f", ctrlKey: true });
  expect(input).toHaveFocus();
  fireEvent.change(input, { target: { value: "读取" } });
  fireEvent.compositionStart(input);
  expect(fireEvent.keyDown(input, { key: "Escape" })).toBe(false);
  expect(fireEvent(dialog, new Event("cancel", { cancelable: true }))).toBe(false);
  expect(input).toHaveValue("读取");
  fireEvent.compositionEnd(input);
  expect(fireEvent.keyDown(input, { key: "Escape" })).toBe(false);
  expect(input).toHaveValue("");
  expect(dialog).toBeVisible();
  const finish = holdDialogExit(dialog);
  expect(fireEvent(dialog, new Event("cancel", { cancelable: true }))).toBe(true);
  expect(dialog).toBeVisible();
  act(() => dialog.close());
  expect(entry).toHaveFocus();
  expect(dialog).toBeInTheDocument();
  const filter = screen.getByLabelText("按成员筛选");
  filter.focus();
  await act(async () => finish());
  expect(dialog).not.toBeInTheDocument();
  expect(filter).toHaveFocus();
});

it("按语义展示思考摘要、命令详情、外部连接器与平台工具，平铺呈现不折叠重复命令", async () => {
  const detail = await open({ receipt: {
    ...receipt,
    phases: [
      { phase: "thinking", sequence: 1, summary: "检查数据库迁移脚本", text: "内部思维链不应显示", started_at: at(0), finished_at: at(2) },
      { phase: "thinking", sequence: 2, summary: " \n\t ", started_at: at(2), finished_at: at(3) },
      { phase: "awaiting_receipt", sequence: 3, started_at: at(8), finished_at: at(9) },
      { phase: "checking_receipt", sequence: 4, started_at: at(9), finished_at: at(10) },
    ],
    tools: [
      { index: 1, kind: "command", source: "native", state: "succeeded", name: "bash", detail: "go test ./internal/platform -run TestTrace", started_at: at(3), finished_at: at(5) },
      { index: 2, kind: "command", source: "native", state: "succeeded", name: "bash", detail: "go test ./internal/platform -run TestTrace", started_at: at(5), finished_at: at(6) },
      { index: 3, kind: "connector", state: "succeeded", detail: "github/list_issues", started_at: at(6), finished_at: at(7) },
      { index: 4, kind: "connector", source: "platform", operation: "read_history", state: "succeeded", detail: "搜索「部署」", started_at: at(7), finished_at: at(8) },
      { index: 5, kind: "read", state: "succeeded", summary: "读取文件", started_at: at(8), finished_at: at(8) },
    ],
  } });
  await showTrace(detail);
  const dialog = await screen.findByRole("dialog", { name: "追踪" });
  const trace = within(dialog);
  expect(dialog).not.toHaveTextContent(/内部思维链/);
  expect(trace.getByText("检查数据库迁移脚本")).toBeVisible();
  expect(trace.getByText("思考")).toBeVisible();
  expect(trace.getAllByText("go test ./internal/platform -run TestTrace")).toHaveLength(2);
  expect(trace.getByText("github/list_issues")).toBeVisible();
  expect(trace.getByText("检索与回读历史 搜索「部署」")).toBeVisible();
  expect(trace.getByText("读取文件")).toBeVisible();
  expect(trace.queryByText("读取文件 读取文件")).toBeNull();
  expect(trace.getByText("等待回执")).toBeVisible();
  expect(trace.getByText("核对回执")).toBeVisible();
  expect(trace.queryByText(/2 次/)).toBeNull();
});

it("失败步骤仅在有错误信息时展开纯错误内容，无错误信息或成功步骤不可展开", async () => {
  const detail = await open({ receipt: {
    ...receipt,
    phases: [],
    tools: [
      { index: 1, kind: "command", source: "native", state: "failed", detail: "go test ./...", error: "FAIL\tpkg/trace\r\nexit status 1\u0007", started_at: at(1), finished_at: at(4) },
      { index: 2, kind: "read", source: "native", state: "failed", summary: "missing.csv", started_at: at(4), finished_at: at(5) },
      { index: 3, kind: "read", source: "native", state: "succeeded", summary: "ok.csv", error: "不应显示的成功错误", started_at: at(5), finished_at: at(6) },
    ],
  } });
  await showTrace(detail);
  const dialog = await screen.findByRole("dialog", { name: "追踪" });
  const trace = within(dialog);
  expect(dialog).not.toHaveTextContent("不应显示的成功错误");
  const errorButton = trace.getByRole("button", { name: /go test \.\// });
  expect(errorButton).toHaveAttribute("aria-expanded", "false");
  expect(trace.queryByRole("button", { name: /missing\.csv/ })).toBeNull();
  expect(trace.queryByRole("button", { name: /ok\.csv/ })).toBeNull();

  fireEvent.click(errorButton);
  expect(errorButton).toHaveAttribute("aria-expanded", "true");
  const errorBox = trace.getByLabelText("错误详情");
  expect(errorBox.tagName).toBe("PRE");
  expect(errorBox.textContent).toBe("FAIL pkg/trace\nexit status 1");
  expect(trace.queryByText("来源")).toBeNull();
  expect(trace.queryByText("开始时间")).toBeNull();
  expect(trace.queryByText("结束时间")).toBeNull();

  fireEvent.click(errorButton);
  expect(errorButton).toHaveAttribute("aria-expanded", "false");
  expect(trace.queryByLabelText("错误详情")).toBeNull();
});

it("单轮成员汇总行可折叠展开子步骤，搜索时自动展开并保持可见", async () => {
  const detail = await open({ receipt });
  await showTrace(detail);
  const dialog = await screen.findByRole("dialog", { name: "追踪" });
  const trace = within(dialog);
  const root = trace.getByRole("button", { name: /数据成员.*10 秒/ });
  expect(root).toHaveAttribute("aria-expanded", "true");
  expect(root.querySelector(".trace-parent-rail")).not.toBeNull();
  expect(root.querySelectorAll(".trace-track i")).toHaveLength(5);
  expect(trace.getAllByRole("listitem")).toHaveLength(5);
  for (const item of trace.getAllByRole("listitem")) {
    expect(item).toHaveAttribute("data-child", "true");
  }

  fireEvent.click(root);
  expect(root).toHaveAttribute("aria-expanded", "false");
  expect(trace.queryAllByRole("listitem")).toHaveLength(0);
  expect(trace.queryByText("没有匹配的步骤")).toBeNull();
  expect(trace.queryByText("本轮没有公开步骤")).toBeNull();

  const search = trace.getByRole("searchbox", { name: "搜索步骤" });
  fireEvent.change(search, { target: { value: "销售.csv" } });
  expect(root).toHaveAttribute("aria-expanded", "true");
  expect(trace.getAllByRole("listitem")).toHaveLength(1);
  expect(trace.getByRole("listitem")).toHaveTextContent("读取文件 销售.csv");
  fireEvent.click(root);
  expect(root).toHaveAttribute("aria-expanded", "true");
  expect(trace.getAllByRole("listitem")).toHaveLength(1);

  fireEvent.click(trace.getByRole("button", { name: "清空步骤搜索" }));
  expect(root).toHaveAttribute("aria-expanded", "false");
  expect(trace.queryAllByRole("listitem")).toHaveLength(0);
  fireEvent.click(root);
  expect(root).toHaveAttribute("aria-expanded", "true");
  expect(trace.getAllByRole("listitem")).toHaveLength(5);
});

it("只有排队记录时不画已执行工具图例，不补开始或结束时刻", async () => {
  const detail = await open({ state: "running", active_tools: [
    { index: 1, kind: "read", state: "pending", pending_at: at(3), summary: "表头.md" },
  ] });
  await showTrace(detail);
  const trace = within(await screen.findByRole("dialog", { name: "追踪" }));
  const legend = within(trace.getByRole("group", { name: "时间线图例" }));
  expect(legend.getByText("等待")).toBeVisible();
  expect(legend.getByText("调用工具")).not.toBeVisible();
  const row = trace.getByRole("listitem");
  expect(row).toHaveTextContent(/读取文件 表头\.md.*等待执行.*耗时未知/);
  fireEvent.click(row.querySelector(".trace-row")!);
  expect(trace.queryByLabelText("步骤详情")).toBeNull();
});

it("零值时间不占用时间范围，且不显示首条记录前", async () => {
  const empty = "0001-01-01T00:00:00Z";
  const detail = await open({ created_at: empty, accepted_at: at(7), receipt: {
    finished_at: empty, tools: [{ index: 1, kind: "read", state: "succeeded", started_at: at(7), finished_at: at(9) }],
  } });
  await showTrace(detail);
  const trace = within(await screen.findByRole("dialog"));
  expect(trace.queryByText("首条记录前")).toBeNull();
  expect(trace.getByText("按已记录的时间范围")).toBeVisible();
  expect(trace.getByRole("slider")).toHaveAttribute("max", "2000");
});

it("重放从空时间线按真实时刻逐步显现步骤，支持暂停、继续、重播、结束、拖动和调速", async () => {
  const detail = await open({ receipt });
  await showTrace(detail);
  const dialog = await screen.findByRole("dialog", { name: "追踪" });
  const trace = within(dialog);
  const usage = within(trace.getByLabelText("本轮用量"));
  const slider = trace.getByRole("slider", { name: "回放位置" });
  const rows = dialog.querySelector<HTMLOListElement>(".trace-rows")!;
  const speed = trace.getByRole("combobox", { name: "回放速度" });

  expect(trace.getAllByRole("listitem")).toHaveLength(5);
  expect(rows).not.toHaveAttribute("data-replaying");
  expect(trace.queryByRole("button", { name: "结束重放" })).toBeNull();
  expect(trace.getByRole("group", { name: "时间轴回放" })).not.toHaveAttribute("aria-describedby");
  expect(within(speed).getAllByRole("option").map(item => item.textContent)).toEqual(["1×", "2×", "5×", "10×"]);

  vi.useFakeTimers();
  try {
    const play = trace.getByRole("button", { name: "回放" });
    play.focus();
    fireEvent.click(play);
    expect(trace.queryAllByRole("listitem")).toHaveLength(0);
    expect(trace.queryByText("没有匹配的步骤")).toBeNull();
    expect(usage.getByText("本轮耗时").nextElementSibling).toHaveTextContent("0 秒");
    expect(usage.getByText("工具调用").nextElementSibling).toHaveTextContent("0");
    expect(usage.getByText("失败").nextElementSibling).toHaveTextContent("0");
    expect(usage.getByText("失败").nextElementSibling).not.toHaveAttribute("data-tone");
    expect(trace.getByRole("button", { name: "暂停" })).toBeVisible();
    expect(trace.getByRole("button", { name: "暂停" })).toHaveFocus();
    expect(trace.getByRole("button", { name: "结束重放" })).toBeVisible();
    expect(rows).toHaveAttribute("data-replaying", "true");
    expect(rows.style.getPropertyValue("--playhead")).toBe("0%");
    expect(slider).toHaveValue("0");
    expect(slider).toHaveAttribute("aria-valuetext", "0 秒");
    const root = trace.getByRole("button", { name: /数据成员/ });
    expect(root).toHaveTextContent("0 秒");
    expect(root.querySelectorAll(".trace-track i")).toHaveLength(0);

    act(() => vi.advanceTimersByTime(4000));
    expect(slider).toHaveValue("4000");
    expect(slider).toHaveAttribute("aria-valuetext", "4 秒");
    expect(rows.style.getPropertyValue("--playhead")).toBe("40%");
    expect(usage.getByText("本轮耗时").nextElementSibling).toHaveTextContent("4 秒");
    expect(usage.getByText("工具调用").nextElementSibling).toHaveTextContent("2");
    expect(usage.getByText("失败").nextElementSibling).toHaveTextContent("0");
    expect(root).toHaveTextContent("4 秒");
    expect(root.querySelectorAll(".trace-track i")).toHaveLength(3);

    const midItems = trace.getAllByRole("listitem");
    expect(midItems).toHaveLength(3);
    const thinking = midItems.find(item => item.textContent?.includes("思考"))!;
    expect(thinking).toHaveTextContent(/思考.*2 秒/);
    expect(thinking).not.toHaveAttribute("data-running");
    expect(thinking.querySelector<HTMLElement>(".trace-track i")!.style.width).toBe("20%");

    const reading = midItems.find(item => item.textContent?.includes("读取文件 销售.csv"))!;
    expect(reading).toHaveAttribute("data-running", "true");
    expect(reading).toHaveTextContent("1 秒");
    expect(reading.querySelector(".trace-slowest")).toBeNull();
    const readingBar = reading.querySelector<HTMLElement>(".trace-track i")!;
    expect(readingBar).toHaveAttribute("data-running", "true");
    expect(readingBar.style.left).toBe("30%");
    expect(readingBar.style.width).toBe("10%");

    expect(trace.queryByText("回答")).toBeNull();
    expect(trace.queryByText("运行命令")).toBeNull();

    fireEvent.click(trace.getByRole("button", { name: "暂停" }));
    expect(trace.getByRole("button", { name: "继续" })).toBeVisible();
    expect(trace.getByRole("button", { name: "继续" })).toHaveFocus();
    act(() => vi.advanceTimersByTime(2000));
    expect(slider).toHaveValue("4000");
    expect(trace.getAllByRole("listitem")).toHaveLength(3);
    expect(trace.queryByText("回答")).toBeNull();

    fireEvent.click(trace.getByRole("button", { name: "继续" }));
    act(() => vi.advanceTimersByTime(5200));
    const failed = trace.getAllByRole("listitem").find(item => item.getAttribute("data-failed") === "true")!;
    expect(failed).toHaveTextContent(/运行命令.*失败/);
    expect(usage.getByText("失败").nextElementSibling).toHaveTextContent("1");
    expect(usage.getByText("失败").nextElementSibling).toHaveAttribute("data-tone", "danger");
    expect(usage.getByText("工具调用").nextElementSibling).toHaveTextContent("3");
    const doneRead = trace.getAllByRole("listitem").find(item => item.textContent?.includes("读取文件 销售.csv"))!;
    expect(doneRead).not.toHaveAttribute("data-running");
    expect(doneRead.querySelector(".trace-slowest")).toHaveTextContent("最慢");

    act(() => vi.advanceTimersByTime(1200));
    expect(rows).not.toHaveAttribute("data-replaying");
    expect(rows.style.getPropertyValue("--playhead")).toBe("");
    expect(trace.queryByRole("button", { name: "结束重放" })).toBeNull();
    expect(trace.getByRole("button", { name: "回放" })).toBeVisible();
    expect(trace.getAllByRole("listitem")).toHaveLength(5);
    expect(slider).toHaveValue("10000");
    expect(usage.getByText("本轮耗时").nextElementSibling).toHaveTextContent("10 秒");

    fireEvent.change(speed, { target: { value: "2" } });
    fireEvent.click(trace.getByRole("button", { name: "从头重放" }));
    expect(trace.queryAllByRole("listitem")).toHaveLength(0);
    expect(trace.getByRole("button", { name: "暂停" })).toBeVisible();
    expect(usage.getByText("本轮耗时").nextElementSibling).toHaveTextContent("0 秒");
    act(() => vi.advanceTimersByTime(1600));
    expect(slider).toHaveValue("3200");
    expect(usage.getByText("本轮耗时").nextElementSibling).toHaveTextContent("3.2 秒");
    expect(trace.getAllByRole("listitem").some(item => item.textContent?.includes("读取文件 销售.csv"))).toBe(true);

    fireEvent.click(trace.getByRole("button", { name: "从头重放" }));
    expect(trace.queryAllByRole("listitem")).toHaveLength(0);
    expect(slider).toHaveValue("0");
    act(() => vi.advanceTimersByTime(800));
    expect(slider).toHaveValue("1600");
    expect(trace.getAllByRole("listitem")).toHaveLength(1);

    fireEvent.click(trace.getByRole("button", { name: "结束重放" }));
    expect(rows).not.toHaveAttribute("data-replaying");
    expect(trace.queryByRole("button", { name: "结束重放" })).toBeNull();
    expect(trace.getByRole("button", { name: "回放" })).toBeVisible();
    expect(trace.getAllByRole("listitem")).toHaveLength(5);
    expect(usage.getByText("本轮耗时").nextElementSibling).toHaveTextContent("10 秒");

    fireEvent.click(trace.getByRole("button", { name: "回放" }));
    act(() => vi.advanceTimersByTime(1600));
    fireEvent.pointerDown(slider);
    act(() => vi.advanceTimersByTime(1600));
    expect(slider).toHaveValue("3200");
    expect(trace.getByRole("button", { name: "继续" })).toBeVisible();

    fireEvent.change(slider, { target: { value: "5000" } });
    expect(rows).toHaveAttribute("data-replaying", "true");
    expect(rows.style.getPropertyValue("--playhead")).toBe("50%");
    expect(trace.getAllByRole("listitem")).toHaveLength(3);
    expect(trace.queryByText("回答")).toBeNull();
    expect(usage.getByText("本轮耗时").nextElementSibling).toHaveTextContent("5 秒");
    expect(usage.getByText("失败").nextElementSibling).toHaveTextContent("0");
    expect(trace.getByRole("button", { name: "继续" })).toBeVisible();

    fireEvent.change(slider, { target: { value: "10000" } });
    expect(rows).not.toHaveAttribute("data-replaying");
    expect(trace.queryByRole("button", { name: "结束重放" })).toBeNull();
    expect(trace.getByRole("button", { name: "回放" })).toBeVisible();
    expect(trace.getAllByRole("listitem")).toHaveLength(5);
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
  for (const label of ["Token", "缓存读取"]) expect(usage.getByText(label).nextElementSibling).toHaveTextContent("暂不可用");
  for (const label of ["模型调用", "费用", "本轮耗时"]) expect(usage.getByText(label).nextElementSibling).toHaveTextContent("未知");
  expect(usage.getByText("工具调用").nextElementSibling).toHaveTextContent("≥ 1");
  expect(usage.getByText("失败").nextElementSibling).toHaveTextContent("0");
  expect(usage.getByText("失败").nextElementSibling).not.toHaveAttribute("data-tone");
  expect(trace.getByText(/记录不完整/)).toBeVisible();
  expect(trace.queryByText("最慢")).toBeNull();
  expect(trace.getByRole("button", { name: "回放" })).toBeDisabled();
  expect(trace.getByRole("button", { name: "从头重放" })).toBeDisabled();
  expect(trace.queryByRole("button", { name: "结束重放" })).toBeNull();
  expect(trace.getByRole("combobox", { name: "回放速度" })).toBeDisabled();
  expect(trace.getByRole("slider", { name: "回放位置" })).toBeDisabled();
  expect(trace.getByRole("slider", { name: "回放位置" })).toHaveAttribute("aria-valuetext", "时间不足");
  expect(trace.getByRole("group", { name: "时间轴回放" })).toHaveAccessibleDescription("时间不足");
});

it("不用无效的时间或用量证明完成，多处失败各自标红且不推算耗时", async () => {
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
  const failed = trace.getAllByRole("listitem").filter(item => item.getAttribute("data-failed") === "true");
  expect(failed).toHaveLength(2);
  expect(failed[0]).toHaveTextContent(/运行命令.*失败.*耗时未知/);
  expect(failed[1]).toHaveTextContent(/读取文件.*失败.*耗时未知/);
});

it("执行失败点只标一次失败，搜索仍指向该条执行回执且不展开详情表", async () => {
  const detail = await open({ state: "failed", receipt: { ...receipt, tools: [], state: "failed" } });
  await showTrace(detail);
  const trace = within(await screen.findByRole("dialog"));
  const row = trace.getAllByRole("listitem").find(item => item.textContent?.includes("运行失败"))!;
  expect(row.textContent?.match(/失败/g)).toHaveLength(1);
  expect(row).toHaveTextContent("仅记录时刻");
  expect(row.querySelector(".trace-track i svg")).not.toBeNull();
  fireEvent.change(trace.getByRole("searchbox"), { target: { value: "失败" } });
  expect(trace.getAllByRole("listitem")).toHaveLength(1);
  expect(trace.queryByRole("button", { name: /运行失败/ })).toBeNull();
  expect(trace.queryByLabelText("步骤详情")).toBeNull();
});

it("重放时同步更新各项指标与状态文字，结束后恢复终值", async () => {
  const detail = await open({ receipt });
  await showTrace(detail);
  const dialog = await screen.findByRole("dialog", { name: "追踪" });
  const trace = within(dialog);
  const usage = within(trace.getByLabelText("本轮用量"));
  const status = () => dialog.querySelector(".trace-status")!;

  expect(status()).toHaveTextContent("已完成");
  expect(status()).toHaveAttribute("data-tone", "done");

  vi.useFakeTimers();
  try {
    fireEvent.click(trace.getByRole("button", { name: "回放" }));
    expect(status()).toHaveTextContent("回放中");
    expect(status()).toHaveAttribute("data-tone", "running");
    expect(usage.getByText("费用").nextElementSibling).toHaveTextContent("估算 $0.00");
    expect(usage.getByText("Token").nextElementSibling).toHaveTextContent("0");
    expect(usage.getByText("缓存读取").nextElementSibling).toHaveTextContent("0");
    expect(usage.getByText("模型调用").nextElementSibling).toHaveTextContent("0");
    expect(dialog.querySelector(".trace-running-legend")).toHaveTextContent("进行中");

    act(() => vi.advanceTimersByTime(4000));
    expect(usage.getByText("费用").nextElementSibling).toHaveTextContent("估算 $0.002");
    expect(usage.getByText("Token").nextElementSibling).toHaveTextContent("629");
    expect(usage.getByText("缓存读取").nextElementSibling).toHaveTextContent("33");
    expect(usage.getByText("模型调用").nextElementSibling).toHaveTextContent("≥ 1");

    act(() => vi.advanceTimersByTime(6500));
    expect(status()).toHaveTextContent("已完成");
    expect(status()).toHaveAttribute("data-tone", "done");
    expect(dialog.querySelector(".trace-running-legend")).toBeNull();
    expect(usage.getByText("费用").nextElementSibling).toHaveTextContent("估算 $0.003");
    expect(usage.getByText("Token").nextElementSibling).toHaveTextContent("943");
    expect(usage.getByText("缓存读取").nextElementSibling).toHaveTextContent("49");
    expect(usage.getByText("模型调用").nextElementSibling).toHaveTextContent("≥ 1");
  } finally {
    vi.useRealTimers();
  }
});

it("重放长步骤列表时顶部区域固定在滚动容器外，底部自动跟随最新步骤并在上滚后让出控制权", async () => {
  const longTools = Array.from({ length: 20 }, (_, index) => ({
    index: index + 1,
    kind: "read",
    state: "succeeded",
    summary: `文件-${index + 1}.ts`,
    started_at: at(index),
    finished_at: at(index + 1),
  }));
  const detail = await open({
    receipt: { ...receipt, finished_at: at(20), phases: [], tools: longTools },
  });
  await showTrace(detail);
  const dialog = await screen.findByRole("dialog", { name: "追踪" });
  const trace = within(dialog);
  const pinned = dialog.querySelector(".trace-pinned-top")!;
  const scroller = dialog.querySelector<HTMLDivElement>(".trace-scroll")!;

  expect(pinned.contains(trace.getByLabelText("本轮用量"))).toBe(true);
  expect(scroller.contains(trace.getByLabelText("本轮用量"))).toBe(false);
  expect(scroller.querySelector(".trace-axis")).not.toBeNull();
  expect(scroller.querySelector(".trace-parent-item")).not.toBeNull();

  Object.defineProperty(scroller, "clientHeight", { configurable: true, get: () => 200 });
  Object.defineProperty(scroller, "scrollHeight", {
    configurable: true,
    get: () => 80 + scroller.querySelectorAll("li[data-child='true']").length * 40,
  });

  vi.useFakeTimers();
  try {
    scroller.scrollTop = 300;
    fireEvent.click(trace.getByRole("button", { name: "回放" }));
    expect(scroller.scrollTop).toBe(0);

    act(() => vi.advanceTimersByTime(10500));
    const expectedMid = scroller.scrollHeight - scroller.clientHeight;
    expect(expectedMid).toBeGreaterThan(200);
    expect(scroller.scrollTop).toBe(expectedMid);

    fireEvent.wheel(scroller, { deltaY: -120 });
    scroller.scrollTop = expectedMid - 10;
    fireEvent.scroll(scroller);
    act(() => vi.advanceTimersByTime(3000));
    expect(scroller.scrollTop).toBe(expectedMid - 10);

    fireEvent.change(trace.getByRole("slider", { name: "回放位置" }), { target: { value: "16000" } });
    expect(scroller.scrollTop).toBe(scroller.scrollHeight - scroller.clientHeight);
  } finally {
    vi.useRealTimers();
  }
});
