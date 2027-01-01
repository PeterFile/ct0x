import { Profiler, useState } from "react";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { budgetsPath } from "../../api/budgets";
import { pendingWrites } from "../../api/client";
import { failuresPath, schedulesPath, type Schedule, type ScheduleRun } from "../../api/schedules";
import {
  grantsPath, inspectionsPath, suggestionsPath, type InspectionGrant, type Suggestion,
} from "../../api/suggestions";
import type { Project } from "../../api/types";
import { stubDialogMethods } from "../../test/dialog";
import { Suggestions } from "../suggestions/Suggestions";
import { Schedules } from "./Schedules";

stubDialogMethods();
const stamp = "2039-07-08T04:05:06Z";
const project: Project = { id: "stock", name: "库存", created_at: stamp, workspace_id: "workspace", node_id: "local" };
const bots = [
  { id: "first", name: "林星", workspace_id: "workspace" },
  { id: "second", name: "夏荷", workspace_id: "workspace" },
];
const grant: InspectionGrant = {
  id: "grant", project_id: project.id, bot_id: "second", channel_id: "channel", member_id: "member",
  provider_id: "test", model: "review", created_at: stamp,
};
const plan: Schedule = {
  id: "plan", title: "核对库存", state: "active", version: 1, consecutive_failures: 0,
  rule: { kind: "daily", time: "09:00", timezone: "UTC" },
  target: { kind: "inspection", project_id: project.id, bot_id: "second", grant_id: grant.id },
};
const run: ScheduleRun = {
  id: "run", inspection_id: "inspection", schedule_id: plan.id, version: 1, state: "succeeded", trigger: "manual",
  started_at: stamp, scheduled_at: stamp, missed: 0, removed_count: 0,
};
const inspection = {
  ...grant, id: run.inspection_id, grant_id: grant.id, started_at: stamp, state: "succeeded",
  found: 1, added: 0, files_read: 1, source_count: 2, actual_usd: 0.01,
};
const original: Suggestion = {
  ...grant, id: "suggestion", bot_id: "first", member_id: "first-member", grant_id: "first-grant", inspection_id: "earlier",
  title: "补齐库存校验", reason: "发现负库存", status: "pending", last_seen_at: stamp, seen_count: 2, version: 2,
  evidence: { kind: "code", path: "stock.go", line: 4, text: "TODO 检查负库存" },
};
const reportPath = inspectionsPath + "/inspection";
const page = (items: unknown[]) => Response.json({ items });
const button = (name: string | RegExp) => screen.getByRole("button", { name });
const click = (name: string) => fireEvent.click(button(name));
const fill = (name: string, value: string) => fireEvent.change(screen.getByLabelText(name), { target: { value } });
const openReport = async () => fireEvent.click(await screen.findByRole("button", { name: "查看巡检结果" }));

function mount(handle?: (path: string, init: RequestInit) => Response | undefined, initial?: InspectionGrant | string,
  onRender?: () => void) {
  const writes: { path: string; body: unknown; key: string | null }[] = [];
  const reads: string[] = [];
  const onLocate = vi.fn();
  const onAccepted = vi.fn();
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    const path = new URL(url, "http://localhost").pathname;
    if (init.method === "GET") reads.push(url);
    else if (!path.endsWith("/preview")) writes.push({
      path, body: JSON.parse(String(init.body)), key: new Headers(init.headers).get("Idempotency-Key"),
    });
    const response = handle?.(path, init);
    if (response) return response;
    if (path.endsWith("/preview")) return Response.json({ times: [stamp] });
    if (init.method !== "GET") throw Error(path);
    if (path === "/api/v1/bots") return page(bots);
    if (path === "/api/v1/projects/stock/channels") return page([{ project_id: project.id, id: "channel", name: "出库" }]);
    if (path === schedulesPath) return page([plan]);
    if (path === suggestionsPath || path === inspectionsPath || path === failuresPath) return page([]);
    if (path.endsWith("/runs")) return page([run]);
    if (path === grantsPath) return Response.json([grant]);
    if (path === budgetsPath) return Response.json({
      rates: [{ provider_id: "test", model: "review", input_usd_per_million: 10, output_usd_per_million: 20 }],
      limits: [{ scope: "workspace", remaining_usd: 4, limit_usd: 6 }],
    });
    if (path === reportPath) return Response.json({ inspection, suggestions: [original] });
    if (path === suggestionsPath + "/suggestion/source") return Response.json({
      path: original.evidence.path, line: original.evidence.line, start_line: 3, lines: ["func check() {", "TODO 检查负库存", "}"],
    });
    throw Error(path);
  });
  function View() {
    const [entry, setEntry] = useState(initial);
    const [trigger, open] = useState<HTMLButtonElement>();
    return <>
      <Schedules entry={entry} onEntryHandled={() => setEntry(undefined)} openSource={vi.fn()} openMemory={vi.fn()}
        projects={[project]} botRevision={0} refresh={vi.fn()} openSuggestions={open}
        onLocate={onLocate} onAccepted={onAccepted} />
      {trigger && <Suggestions trigger={trigger} projects={[{ ...project, id: "other", name: "对账" }, project]} projectId={project.id}
        onSchedule={grant => { open(undefined); setEntry(grant); }}
        revision={0} onRefresh={vi.fn()} onClose={() => open(undefined)} onLocate={onLocate} onAccepted={onAccepted} />}
    </>;
  }
  render(onRender ? <Profiler id="schedule" onRender={onRender}><View /></Profiler> : <View />);
  return { writes, reads, onLocate, onAccepted };
}

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
  history.replaceState(null, "", "/");
});

it.each(["plans", "failures"])("定时工作 %s 页签从主动建议安排巡检，沿用选定授权且不自动执行", async tab => {
  history.replaceState(null, "", "/#aw?page=automation&tab=" + tab);
  const { writes } = mount();
  await screen.findByText(tab === "plans" ? plan.title : "暂无待处理的失败记录");
  click("主动建议");
  click("巡检与授权");
  await waitFor(() => expect(button("安排巡检")).toBeEnabled());
  click("安排巡检");
  expect(screen.queryByRole("dialog", { name: "主动建议" })).toBeNull();
  expect(location.hash).toBe("#aw?page=automation&schedule=new");
  expect(screen.getByLabelText("计划名称")).toHaveFocus();
  expect(screen.getByLabelText("执行内容")).toHaveValue("inspection");
  await waitFor(() => expect(screen.getByLabelText("巡检授权")).toHaveValue(grant.id));
  expect(writes).toEqual([]);
});

it("巡检排队时标记等待和最新合并时点，尚未开始时不显示结果链接", async () => {
  mount(path => path.endsWith("/runs") ? page([{ ...run, state: "running", trigger: "scheduled",
    inspection_id: undefined, scheduled_at: "2039-07-08T04:07:06Z", missed: 2 }]) : undefined, plan.id);
  expect(await screen.findByText("等待巡检")).toBeVisible();
  expect(screen.getByText("定时")).toBeVisible();
  expect(screen.getByText(/排队期间合并至/)).toBeVisible();
  expect(screen.getByText("错过 2 次")).toBeVisible();
  expect(screen.queryByRole("button", { name: "查看巡检结果" })).toBeNull();
});

it("从定时工作选择可用的项目和 Bot，提交时排除私聊草稿与记忆授权", async () => {
  const { writes } = mount((path, init) => {
    if (path === grantsPath) return Response.json([grant, { ...grant, id: "other", project_id: "gone" },
      { ...grant, id: "retired", revoked_at: stamp }, { ...grant, id: "blocked", bot_id: "first", unavailable: "预算不足" }]);
    if (path === schedulesPath && init.method === "POST") return Response.json(plan);
  });
  await screen.findByText(plan.title);
  click("新建计划");
  fill("计划名称", plan.title);
  fill("执行 Bot", "first");
  fill("私聊消息", "不应发送的私聊");
  fill("执行内容", "memory");
  fireEvent.click(screen.getByRole("switch", { name: /授权.*林星/ }));
  fill("执行内容", "inspection");
  fill("时区", "UTC");
  const options = within(screen.getByLabelText("巡检授权"));
  await options.findByRole("option", { name: "库存（夏荷）" });
  expect(options.getAllByRole("option")).toHaveLength(3);
  expect(options.getByRole("option", { name: /预算不足/ })).toBeDisabled();
  expect(button("创建计划")).toBeDisabled();
  expect(screen.queryByLabelText("私聊消息")).toBeNull();
  expect(screen.queryByRole("switch")).toBeNull();
  fill("巡检授权", grant.id);
  expect(screen.getByText(/每百万 Token/)).toBeVisible();
  expect(screen.getByText(/工作区月预算.*4.00/)).toBeVisible();
  expect(screen.getByText(/只读检查项目任务.*可能产生模型费用/)).toBeVisible();
  click("创建计划");
  await screen.findByRole("button", { name: "查看巡检结果" });
  expect(button(plan.title)).toHaveFocus();
  expect(writes).toEqual([{ path: schedulesPath, key: expect.any(String), body: {
    title: plan.title, rule: plan.rule, target: plan.target,
  } }]);
});

it("巡检授权可选时立即切回窗口也会复核预算", async () => {
  let offline = false;
  const { reads } = mount(path => {
    if (path === grantsPath) return Response.json([grant]);
    if (path === budgetsPath && offline) return Response.json({ error: { message: "暂时离线" } }, { status: 503 });
  }, grant, () => {
    const selector = screen.queryByLabelText<HTMLSelectElement>("巡检授权");
    if (offline || !selector || selector.disabled || !screen.queryByText("review")) return;
    offline = true;
    window.dispatchEvent(new Event("focus"));
  });
  await waitFor(() => expect(offline).toBe(true));
  await screen.findByText(/预算读取失败.*暂时离线/);
  expect(reads.filter(p => p === budgetsPath)).toHaveLength(2);
});

it("预选授权在创建前失效，刷新不自动切换到同一 Bot 的新授权，回执错配仅核对原请求", async () => {
  let current = grant;
  let offline = false;
  const { writes } = mount((path, init) => {
    if (path === grantsPath) return Response.json([current]);
    if (path === budgetsPath && offline) return Response.json({ error: { message: "暂时离线" } }, { status: 503 });
    if (path === schedulesPath && init.method === "POST") return Response.json(plan);
  }, grant);
  expect(screen.getByLabelText("计划名称")).toHaveFocus();
  fill("计划名称", plan.title);
  fill("时区", "UTC");
  await screen.findByText("review");
  expect(screen.getByText("test")).toBeVisible();
  expect(screen.getByLabelText("巡检授权")).toHaveValue(grant.id);
  expect(button("创建计划")).toBeEnabled();
  offline = true;
  fireEvent(window, new Event("focus"));
  await screen.findByText(/预算读取失败.*暂时离线/);
  expect(button("创建计划")).toBeDisabled();
  offline = false;
  current = { ...grant, id: "renewed" };
  click("重新读取");
  await screen.findByText(/原巡检授权已失效/);
  expect(screen.getByLabelText("巡检授权")).toHaveValue("");
  expect(button("创建计划")).toBeDisabled();
  fill("巡检授权", current.id);
  click("创建计划");
  fireEvent.click(await screen.findByRole("button", { name: "重新核对提交" }));
  await waitFor(() => expect(writes).toHaveLength(2));
  expect(writes[0].body).toEqual({ title: plan.title, rule: plan.rule, target: { ...plan.target, grant_id: "renewed" } });
  expect(writes[1]).toEqual(writes[0]);
  expect(pendingWrites()).toHaveLength(0);
});

it("撤权后保留计划历史和停用入口，显示未登记巡检的失败原因，不能用新授权恢复", async () => {
  const { writes } = mount(path => {
    if (path === schedulesPath) return page([{ ...plan, state: "paused" }]);
    if (path === grantsPath) return Response.json([{ ...grant, id: "renewed" }]);
    if (path.endsWith("/runs")) return page([run, {
      ...run, id: "failed", inspection_id: undefined, state: "failed", reason: "巡检前预算不足",
    }]);
  }, plan.id);
  await screen.findByText(/原巡检授权已失效/);
  await screen.findByText("巡检前预算不足");
  expect(screen.queryByRole("button", { name: /恢复|立即执行/ })).toBeNull();
  expect(screen.queryByText("查看计划消息")).toBeNull();
  expect(screen.queryByText(/原私聊/)).toBeNull();
  expect(button("停用")).toBeEnabled();
  await openReport();
  await screen.findByText(/发现 1 项，新增 0 项/);
  expect(writes).toEqual([]);
});

it("按 inspection_id 内联打开巡检结果和代码片段，零嵌套弹窗，返回后聚焦原入口", async () => {
  let item = original;
  const { reads, writes, onLocate, onAccepted } = mount((path, init) => {
    if (path === reportPath) return Response.json({ inspection, suggestions: [item] });
    if (path === suggestionsPath + "/suggestion/actions") {
      const input = JSON.parse(String(init.body));
      item = input.action === "defer" ? { ...item, status: "deferred", version: 3, until: input.until } :
        { ...item, status: "accepted", version: 4, task_id: "started" };
      return Response.json(item);
    }
  }, plan.id);
  await openReport();
  expect(screen.queryByRole("dialog")).toBeNull();
  const result = within(screen.getByRole("region", { name: "巡检结果" }));
  expect(result.getByRole("heading", { name: "巡检结果" })).toHaveFocus();
  expect(await result.findByText("已完成")).toHaveTextContent("夏荷已完成");
  expect(result.getByText(/发现 1 项，新增 0 项。检查 2 条线索、1 个文件/)).toBeVisible();
  expect(result.getByText(/实际费用.*0.01/)).toBeVisible();
  expect(result.getByText(/由「林星」提出/)).toBeVisible();
  expect(result.getByText("库存")).toBeVisible();
  expect(result.queryByRole("combobox")).toBeNull();
  fireEvent.click(result.getByText("查看代码片段"));
  const code = await result.findByRole("region", { name: "待办源码" });
  expect(code.querySelector('[aria-current="location"]')).toHaveTextContent("4TODO 检查负库存");
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(reads.filter(path => path.includes(inspectionsPath))).toEqual([reportPath]);
  click("延后 24 小时");
  await result.findByText(/延后至/);
  click("采纳并创建任务，指派「林星」开工");
  fireEvent.click(await result.findByRole("button", { name: "查看已创建的任务" }));
  expect(onLocate).toHaveBeenCalledWith({ project_id: project.id, channel_id: "channel", task_id: "started" });
  expect(onAccepted).toHaveBeenCalledOnce();
  expect(writes.map(item => item.body)).toEqual([
    { action: "defer", version: 2, until: expect.any(String) }, { action: "accept", version: 3 },
  ]);
  click("返回计划");
  expect(await screen.findByRole("button", { name: "查看巡检结果" })).toHaveFocus();
});

it.each([{ id: "other" }, { project_id: "other" }, { grant_id: "renewed" }, { bot_id: "first" }, { unrelated: true }])(
  "拒绝不属于本计划、巡检或项目的结果 %o", async change => {
    const { writes } = mount(path => path === reportPath ? Response.json({
      inspection: { ...inspection, ...change },
      suggestions: ["unrelated" in change ? { ...original, project_id: "other" } : original],
    }) : undefined, plan.id);
    await openReport();
    await screen.findByText(/巡检结果与原计划或执行记录不符/);
    expect(screen.queryByText(original.title)).toBeNull();
    expect(screen.queryByRole("button", { name: /采纳|忽略|延后|定位/ })).toBeNull();
    expect(writes).toEqual([]);
  });

it("失去原提议者的授权时只能重新确认首发 Bot，返回后仍在同一次巡检", async () => {
  const { writes } = mount(path => path === reportPath ? Response.json({
    inspection, suggestions: [{ ...original, title: "原建议已不可访问", unavailable: "需要重新确认授权" }],
  }) : undefined, plan.id);
  await openReport();
  await screen.findByText("需要重新确认授权");
  expect(screen.queryByText(original.reason)).toBeNull();
  expect(screen.queryByRole("button", { name: /采纳|忽略|延后|定位/ })).toBeNull();
  click("重新确认原 Bot");
  await screen.findByText("重新确认「林星」");
  expect(screen.queryByRole("button", { name: "安排巡检" })).toBeNull();
  click("返回巡检结果");
  await screen.findByText("需要重新确认授权");
  expect(writes).toEqual([]);
});

it("巡检仍在进行时不展示空结果，完成后单独说明本轮没有发现建议", async () => {
  let state = "running";
  const { reads, writes } = mount(path => path === reportPath ? Response.json({
    inspection: { ...inspection, state, found: 0 }, suggestions: [],
  }) : undefined, plan.id);
  await openReport();
  await screen.findByText("巡检仍在进行，请稍后刷新。");
  expect(screen.queryByText("本次巡检未发现建议。")).toBeNull();
  state = "succeeded";
  click("刷新巡检结果");
  await screen.findByText("本次巡检未发现建议。");
  expect(screen.queryByText(/暂无待审阅的建议/)).toBeNull();
  expect(reads.filter(path => path.includes(suggestionsPath))).toEqual([]);
  expect(writes).toEqual([]);
});

it("失败巡检可核对错误和待核费用，读取失败可重试，只有成功空结果才显示未发现建议", async () => {
  let attempt = 0;
  mount(path => {
    if (path.endsWith("/runs")) return page([{ ...run, state: "failed", reason: "中断" }]);
    if (path === reportPath) {
      if (++attempt === 1) return Response.json({ error: { message: "结果暂不可用" } }, { status: 503 });
      return Response.json({ inspection: { ...inspection, state: "failed", found: 0, error: "模型未完成巡检",
        pending_charge: true, reserved_usd: 0.2 }, suggestions: [] });
    }
  }, plan.id);
  await openReport();
  fireEvent.click(await screen.findByRole("button", { name: "重新读取巡检结果" }));
  await screen.findByText("模型未完成巡检");
  expect(screen.getByText(/费用待核对.*0.20/)).toBeVisible();
  expect(screen.queryByText("本次巡检未发现建议。")).toBeNull();
});
