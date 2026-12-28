import { useState } from "react";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { pendingWrites } from "../../api/client";
import { confirmedSchedule, scheduleSource, type Schedule, type ScheduleRun } from "../../api/schedules";
import type { DirectChat } from "../../api/types";
import { stubDialogMethods } from "../../test/dialog";
import { DeadLetters } from "../chat/DeadLetters";
import { Journal } from "../workspace/Journal";
import { Schedules } from "./Schedules";

stubDialogMethods();
const base = "/api/v1/schedules";
const failures = "/api/v1/schedule-failures";
const stamp = "2039-07-08T04:05:06Z";
const bots = [{ id: "lin", name: "林星", role: "校对", workspace_id: "aw" }, { id: "xia", name: "夏荷", role: "美术", workspace_id: "aw" }];
const project = { id: "p", name: "星河项目", workspace_id: "aw", node_id: "local", created_at: stamp };
const original: DirectChat = {
  id: "weekly", title: "周报讨论", bot_id: "lin", bot_name: "林星", unread: 0, bot_avatar: { shape: "star", tint: "blue" },
  created_at: stamp, updated_at: stamp,
};
const plan: Schedule = {
  id: "monthly", title: "月度复核", state: "active", version: 1, next_at: stamp, consecutive_failures: 0,
  target: { kind: "direct_chat", bot_id: "lin", direct_chat_id: "weekly", content: "核对星河项目的每列总数" },
  rule: { kind: "monthly", time: "12:00", day: 31, timezone: "Asia/Shanghai" },
};
const run: ScheduleRun = {
  id: "run-1", schedule_id: plan.id, version: 1, state: "succeeded", trigger: "manual", started_at: stamp,
  scheduled_at: stamp, direct_chat_id: "weekly", message_id: "reply", missed: 0, removed_count: 0,
};
const page = (items: unknown[], next_cursor = "") => Response.json({ items, next_cursor });
const failure = (message: string) => Response.json({ error: { code: "unavailable", message } }, { status: 503 });
const field = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });
const button = (name: string) => screen.getByRole("button", { name });
const click = (name: string) => fireEvent.click(button(name));
const findButton = (name: string) => screen.findByRole("button", { name });

function mount(handle: (path: string, init: RequestInit, params: URLSearchParams) => Response | Promise<Response>,
  readBots = () => page(bots)) {
  const openSource = vi.fn();
  const openMemory = vi.fn();
  const attempts: { path: string; body: unknown; key: string | null }[] = [];
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    const { pathname, searchParams } = new URL(url, "http://localhost");
    if (pathname === "/api/v1/bots") return readBots();
    if (init.method === "POST") {
      attempts.push({ path: pathname, body: JSON.parse(String(init.body)), key: new Headers(init.headers).get("Idempotency-Key") });
    }
    return handle(pathname, init, searchParams);
  });
  function View() {
    const [selected, onSelect] = useState<string>();
    return <Schedules selected={selected} onSelect={onSelect} openSource={openSource} openMemory={openMemory}
      chats={[original, { ...original, id: "retired", title: "只读讨论", read_only: true },
        { ...original, id: "other", bot_id: "xia", title: "另一个 Bot 的讨论" }]}
      projects={[project, { ...project, id: "archived", name: "已归档项目", archived_at: stamp },
        { ...project, id: "blank", name: "未归属项目", unassigned: true }]} botRevision={0} refresh={vi.fn()} />;
  }
  return { ...render(<View />), openSource, openMemory, attempts };
}

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
});

it("计划为空时单独重读 Bot，保留静默提示和列表焦点", async () => {
  const plans = vi.fn(() => page([]));
  let reads = 0;
  const { attempts } = mount(plans, () => ++reads === 1 ? failure("目录离线") : page(bots));
  await screen.findByText("暂无计划。可安排私聊、频道消息、任务子区、记忆整理或只读巡检。");
  const retry = await findButton("重新读取 Bot");
  expect(retry).toHaveAccessibleDescription("Bot 列表读取失败，目录离线");
  expect(screen.queryByRole("status")).toBeNull();
  retry.focus();
  fireEvent.click(retry);
  await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
  expect(screen.getByRole("group", { name: "计划与执行历史" })).toHaveFocus();
  expect(reads).toBe(2);
  expect(plans).toHaveBeenCalledOnce();
  expect(attempts).toEqual([]);
});

it("新建计划重读执行目标只刷新选项，保留名称和私聊消息", async () => {
  let offline = true;
  const { attempts } = mount(path => path.endsWith("/preview") ? Response.json({ times: [stamp] }) : page([]),
    () => offline ? failure("目录暂不可用") : page(bots));
  await findButton("重新读取 Bot");
  click("新建计划");
  field("计划名称", plan.title);
  field("私聊消息", "待核对的草稿");
  expect(button("创建计划")).toBeDisabled();
  const retry = button("重新读取");
  expect(retry).toHaveAccessibleDescription("执行目标读取失败，目录暂不可用");
  offline = false;
  retry.focus();
  fireEvent.click(retry);
  await screen.findByRole("option", { name: /林星/ });
  expect(screen.getByRole("region", { name: "新建计划" })).toHaveFocus();
  expect(screen.getByLabelText("计划名称")).toHaveValue(plan.title);
  expect(screen.getByLabelText("私聊消息")).toHaveValue("待核对的草稿");
  expect(screen.getByLabelText("执行 Bot")).toHaveValue("");
  expect(button("创建计划")).toBeDisabled();
  expect(attempts.filter(entry => entry.path !== base + "/preview")).toEqual([]);
});

it("整理记忆按 Bot 单独授权，丢失回执只重试原请求，历史直达对应 Bot 的记忆", async () => {
  let saved: Schedule | undefined;
  const { attempts, openMemory } = mount((path, init) => {
    if (path.endsWith("/preview")) return Response.json({ times: [stamp] });
    if (path.endsWith("/runs")) return page([{ ...run, direct_chat_id: undefined, message_id: undefined, removed_count: 2 }]);
    if (init.method === "GET") return page(saved ? [saved] : []);
    if (saved) return Response.json(saved);
    saved = { ...plan, ...JSON.parse(String(init.body)) };
    throw Error("模拟服务器已创建但未收到回执");
  });
  await screen.findByText(/暂无计划/);
  click("新建计划");
  expect(screen.getByLabelText("计划名称")).toHaveFocus();
  field("计划名称", plan.title);
  field("执行 Bot", "lin");
  field("私聊消息", "未提交的草稿内容");
  field("执行内容", "memory");
  expect(button("创建计划")).toBeDisabled();
  fireEvent.click(screen.getByRole("checkbox", { name: /授权.*林星/ }));
  field("执行 Bot", "xia");
  expect(screen.getByRole("checkbox", { name: /授权.*夏荷/ })).not.toBeChecked();
  expect(button("创建计划")).toBeDisabled();
  fireEvent.click(screen.getByRole("checkbox", { name: /授权.*夏荷/ }));
  field("重复方式", "monthly");
  field("每月几日", "31");
  field("时区", "Asia/Shanghai");
  await screen.findByText(/预计执行时间/);
  expect(attempts.at(-1)?.body).toEqual({ kind: "monthly", time: "09:00", timezone: "Asia/Shanghai", day: 31 });
  expect(pendingWrites()).toHaveLength(0);
  click("创建计划");
  await findButton("重试原请求");
  expect(screen.getByLabelText("计划名称")).toBeDisabled();
  expect(JSON.stringify(localStorage)).not.toMatch(/allow_duplicate_removal|未提交的草稿内容/);
  click("重试原请求");
  await screen.findByText("移出 2 条完全重复的记忆");
  const writes = attempts.filter(item => item.path === base);
  expect(writes).toHaveLength(2);
  expect(writes[0]).toEqual(writes[1]);
  expect(writes[0].key).toBeTruthy();
  expect(writes[0].body).toEqual({ title: plan.title, rule: { kind: "monthly", time: "09:00", timezone: "Asia/Shanghai", day: 31 },
    target: { kind: "memory", bot_id: "xia", allow_duplicate_removal: true } });
  expect(button(plan.title)).toHaveFocus();
  click("管理记忆");
  expect(openMemory).toHaveBeenCalledWith(bots[1]);
});

it("已有私聊只列所选 Bot 可写的会话，试算失败保留草稿，离开时可继续编辑", async () => {
  let preview = 0;
  const { attempts } = mount((path, init) => {
    if (path.endsWith("/preview")) return ++preview === 1 ? failure("试算暂不可用") : Response.json({ times: [stamp] });
    if (init.method === "GET") return page([]);
    return Response.json({ error: { message: "私聊已经只读" } }, { status: 409 });
  });
  await screen.findByText(/暂无计划/);
  click("新建计划");
  field("计划名称", plan.title);
  field("执行内容", "direct_chat");
  field("执行 Bot", "lin");
  expect(screen.queryByRole("option", { name: "只读讨论" })).toBeNull();
  expect(screen.queryByRole("option", { name: "另一个 Bot 的讨论" })).toBeNull();
  field("已有私聊", "weekly");
  field("私聊消息", " 周报 ");
  field("重复方式", "weekly");
  field("时区", "UTC");
  fireEvent.click(screen.getByRole("checkbox", { name: "周一" }));
  expect(button("创建计划")).toBeDisabled();
  fireEvent.click(screen.getByRole("checkbox", { name: "周日" }));
  const retry = await findButton("重新预览");
  expect(retry).toHaveAccessibleDescription("无法预览，试算暂不可用");
  expect(pendingWrites()).toHaveLength(0);
  retry.focus();
  click("重新预览");
  await screen.findByText(/预计执行时间/);
  expect(screen.getByRole("group", { name: "执行时间预览" })).toHaveFocus();
  expect(attempts.map(entry => entry.path)).toEqual([base + "/preview", base + "/preview"]);
  expect(attempts[1].body).toEqual(attempts[0].body);
  expect(screen.getByLabelText("私聊消息")).toHaveValue(" 周报 ");
  click("创建计划");
  await screen.findByText("私聊已经只读");
  expect(attempts.at(-1)?.body).toEqual({ title: plan.title, rule: { kind: "weekly", time: "09:00", timezone: "UTC", weekdays: [0] },
    target: { kind: "direct_chat", bot_id: "lin", direct_chat_id: "weekly", content: "周报" } });
  fireEvent.keyDown(screen.getByLabelText("私聊消息"), { key: "Escape" });
  expect(button("继续编辑")).toHaveFocus();
  click("继续编辑");
  expect(screen.getByLabelText("私聊消息")).toHaveValue(" 周报 ");
  click("返回计划列表");
  click("放弃草稿");
  expect(button("新建计划")).toHaveFocus();
});

it("单次与固定间隔只提交所选规则，拒绝错配的创建回执", async () => {
  const { attempts } = mount((path, init) => {
    if (path.endsWith("/preview")) return Response.json({ times: [stamp] });
    if (init.method === "GET") return page([]);
    return Response.json(plan);
  });
  await screen.findByText(/暂无计划/);
  click("新建计划");
  field("执行 Bot", "lin");
  field("计划名称", "追踪待办");
  field("私聊消息", "核对待办");
  field("重复方式", "once");
  field("执行时间", "2000-04-02T12:00");
  expect(button("创建计划")).toBeDisabled();
  const at = "2045-04-02T12:00";
  field("执行时间", at);
  await screen.findByText(/预计执行时间/);
  expect(attempts.at(-1)?.body).toEqual({ kind: "once", at: new Date(at).toISOString() });
  field("重复方式", "interval");
  field("间隔分钟数", "0");
  expect(button("创建计划")).toBeDisabled();
  field("间隔分钟数", "90");
  field("首次执行时间（可选）", "");
  click("创建计划");
  await findButton("重试原请求");
  expect(attempts.filter(item => item.path === base)[0].body).toEqual({
    title: "追踪待办", target: { kind: "new_direct_chat", bot_id: "lin", content: "核对待办" },
    rule: { kind: "interval", interval_minutes: 90 },
  });
  expect(pendingWrites()).toHaveLength(0);
});

it("手动执行遇到丢失回执，阻止重新发起，待确认列表沿用原键", async () => {
  let sent = 0;
  const { attempts, unmount } = mount((path, init) => {
    if (path === base) return page([plan]);
    if (init.method === "GET") return page([]);
    if (++sent === 1) throw Error("连接中断");
    return Response.json(run);
  });
  fireEvent.click(await findButton(plan.title));
  await screen.findByText("暂无执行记录");
  click("立即执行");
  await screen.findByText(/操作尚未确认/);
  expect(button("立即执行")).toBeDisabled();
  expect(attempts).toHaveLength(1);
  expect(pendingWrites()).toHaveLength(1);
  unmount();
  render(<Journal onRetry={vi.fn()} />);
  expect(screen.getByText(/定时工作 立即执行/)).toBeVisible();
  click("重试原请求");
  await screen.findByText(/已收到定时工作请求的回执/);
  expect(attempts[0]).toEqual({ path: base + "/" + plan.id + "/runs", body: { version: 1 }, key: expect.any(String) });
  expect(attempts[0]).toEqual(attempts[1]);
  expect(pendingWrites()).toHaveLength(0);
});

it("计划刷新失败保留选择和历史，分页校验所属计划及回复，不显示私聊正文", async () => {
  let offline = false;
  const { openSource } = mount((path, _init, params) => {
    if (offline) return failure("临时不可用");
    if (path === base) return page([plan]);
    return params.has("before") ? page([{ ...run, schedule_id: "other" }]) : page([run], "next");
  });
  fireEvent.click(await findButton(plan.title));
  fireEvent.click(await findButton("查看回复"));
  expect(openSource).toHaveBeenCalledWith({ direct_chat_id: "weekly", message_id: "reply" });
  expect(screen.queryByText(/核对星河项目/)).toBeNull();
  fireEvent.click(screen.getByText("查看计划消息"));
  expect(screen.getByText("核对星河项目的每列总数")).toBeInTheDocument();
  fireEvent.click(screen.getByText("查看计划消息"));
  expect(screen.queryByText(/核对星河项目/)).toBeNull();
  offline = true;
  click("刷新计划");
  await screen.findByText(/计划更新失败/);
  expect(button("暂停")).toBeDisabled();
  expect(button("查看回复")).toBeVisible();
  offline = false;
  click("刷新计划");
  await waitFor(() => expect(button("暂停")).toBeEnabled());
  click("下一页");
  await screen.findByText("记录与当前计划不符。");
  expect(screen.queryByRole("button", { name: "查看回复" })).toBeNull();
  click("上一页");
  await findButton("查看回复");
});

it("未确认运行只允许定位原私聊，切换状态后才能再次执行", async () => {
  let state = "unknown";
  const { openSource, attempts } = mount(path => path === base ? page([plan]) : page([{ ...run, state }]));
  fireEvent.click(await findButton(plan.title));
  fireEvent.click(await findButton("查看私聊"));
  expect(openSource).toHaveBeenCalledWith({ direct_chat_id: "weekly", message_id: "reply" });
  expect(button("立即执行")).toBeDisabled();
  click("立即执行");
  expect(attempts).toHaveLength(0);
  state = "succeeded";
  click("刷新计划");
  await findButton("查看回复");
  await waitFor(() => expect(button("立即执行")).toBeEnabled());
});

it("自动暂停的周期计划需先恢复，暂停与停用按最新版本确认", async () => {
  let saved: Schedule = { ...plan, state: "auto_paused", next_at: undefined, consecutive_failures: 3 };
  const { attempts } = mount((path, init) => {
    if (path === base) return page([saved]);
    if (init.method === "GET") return page([]);
    const { action } = JSON.parse(String(init.body));
    saved = { ...saved, version: saved.version + 1, state: action === "resume" ? "active" : action === "pause" ? "paused" : "disabled" };
    return Response.json(saved);
  });
  fireEvent.click(await findButton(plan.title));
  expect(screen.queryByRole("button", { name: "立即执行" })).toBeNull();
  click("恢复");
  fireEvent.click(await findButton("暂停"));
  await findButton("恢复");
  await waitFor(() => expect(button("立即执行")).toBeEnabled());
  click("停用");
  expect(button("取消")).toHaveFocus();
  click("取消");
  click("停用");
  click("确认停用");
  await screen.findByText("已停用", { selector: ".schedule-state > span" });
  expect(screen.queryByRole("button", { name: "立即执行" })).toBeNull();
  expect(attempts.map(item => item.body)).toEqual([
    { action: "resume", version: 1 }, { action: "pause", version: 2 }, { action: "disable", version: 3 },
  ]);
});

it("定时工作死信读失败不冒充空列表，重读保持筛选且不会归档或执行", async () => {
  let offline = true;
  const { attempts } = mount(path => path === failures && offline ? failure("无法读取死信") : page([]));
  click("死信中心");
  const panel = within(screen.getByRole("dialog", { name: "死信中心" }));
  await panel.findByText("无法读取死信");
  expect(panel.queryByText(/暂无待处理/)).toBeNull();
  offline = false;
  click("重新读取定时工作死信");
  await panel.findByText("暂无待处理的定时工作死信");
  expect(panel.queryByRole("status")).toBeNull();
  const filter = panel.getByLabelText("状态");
  filter.focus();
  field("状态", "archived");
  await panel.findByText("暂无已归档的定时工作死信");
  expect(filter).toHaveFocus();
  expect(panel.queryByText(/暂无待处理/)).toBeNull();
  expect(panel.queryByRole("status")).toBeNull();
  expect(attempts).toEqual([]);
});

it("无需频道即可查看定时工作死信，归档保留历史与单次手动重试入口", async () => {
  const scheduled: Schedule = { ...plan, state: "auto_paused", rule: { kind: "once", at: stamp }, consecutive_failures: 1 };
  const failed = { ...run, trigger: "scheduled", state: "failed", reason: "私聊无法执行" };
  let archived_at: string | undefined;
  const { attempts } = mount((path, init, params) => {
    if (path === base) return page([scheduled]);
    if (path.endsWith("/runs")) return page([failed]);
    if (init.method === "POST") {
      archived_at = stamp;
      return Response.json({ schedule: scheduled, run: failed, archived_at });
    }
    return page((params.get("state") === "archived") === !!archived_at ? [{ schedule: scheduled, run: failed, archived_at }] : []);
  });
  click("死信中心");
  await screen.findByText("私聊无法执行");
  expect(screen.getByLabelText("状态")).toHaveFocus();
  fireEvent(screen.getByRole("dialog", { name: "死信中心" }), new Event("cancel", { cancelable: true }));
  expect(button("死信中心")).toHaveFocus();
  click("死信中心");
  await screen.findByText("私聊无法执行");
  expect(screen.queryByRole("button", { name: "重放" })).toBeNull();
  click("归档");
  await screen.findByText("暂无待处理的定时工作死信");
  field("状态", "archived");
  fireEvent.click(await findButton("查看计划"));
  await screen.findByText("私聊无法执行");
  expect(button(plan.title)).toHaveFocus();
  await waitFor(() => expect(button("立即执行")).toBeEnabled());
  expect(screen.queryByRole("button", { name: "恢复" })).toBeNull();
  expect(attempts).toEqual([{ path: failures + "/run-1/archive", body: {}, key: expect.any(String) }]);
});

it("死信中心切换工作区定时工作与频道消息，保留同一个弹窗和频道筛选", async () => {
  const onPlan = vi.fn();
  vi.stubGlobal("fetch", async (path: string) => path.startsWith(failures) ? page([{ schedule: plan, run }]) : page([]));
  render(<DeadLetters path="/api/v1/projects/p/channels/c" members={[]} revision={0} readOnly={false} channelName="汇总"
    trigger={document.createElement("button")} onChange={vi.fn()} onPlan={onPlan} onClose={vi.fn()} onLocate={vi.fn()} />);
  await screen.findByText("暂无待处理的死信");
  const node = screen.getByRole("dialog", { name: "死信中心" });
  field("搜索死信", "汇总");
  click("定时工作");
  await within(node).findByText(plan.title);
  expect(document.querySelectorAll("dialog")).toHaveLength(1);
  click("频道消息");
  expect(screen.getByLabelText("搜索死信")).toHaveValue("汇总");
  expect(screen.getByRole("dialog", { name: "死信中心" })).toBe(node);
  click("定时工作");
  fireEvent.click(await findButton("查看计划"));
  expect(onPlan).toHaveBeenCalledWith(plan.id);
});

const scope = { project_id: "p", channel_id: "c" };
const channel = { id: "c", project_id: "p", name: "汇总", default_chat_member_id: "summer" };
const member = { ...scope, id: "summer", name: "夏青", role: "协作", status: "active" };
const reviewer = { ...member, id: "reviewer", name: "白露" };
const area = { ...scope, id: "task", revision: 1, title: "核查订单", assignee_member_id: reviewer.id, status: "waiting_dependencies" };
const mandate = { ...scope, id: "mandate", task_id: area.id, task_revision: 1, assignee_member_id: reviewer.id, status: "active" };
const assignment = { ...scope, id: "assignment", task_id: area.id, mandate_id: mandate.id, member_id: reviewer.id, status: "active" };
const channelPlan: Schedule = { ...plan, target: { kind: "channel", ...scope, member_id: reviewer.id, content: "核查总数" } };
const result = { ...scope, member_id: reviewer.id, message_id: "sent", delivery_id: "delivery" };
const delivered: ScheduleRun = {
  ...run, direct_chat_id: undefined, message_id: undefined, channel_result: { ...result, turn_id: "turn", reply_message_id: "reply" },
};

function directory(path: string) {
  if (path.endsWith("/preview")) return Response.json({ times: [stamp] });
  if (path.endsWith("/channels")) return page([
    channel, { ...channel, id: "archived", name: "归档频道", archived_at: stamp },
    { ...channel, id: "foreign", name: "其他项目的频道", project_id: "foreign" },
  ]);
  if (path.endsWith("/channels/c")) return Response.json(channel);
  if (path.endsWith("/members")) return page([
    member, reviewer, { ...member, id: "past", name: "前任", status: "left" },
    { ...member, id: "other", name: "其他频道成员", channel_id: "other" },
    { ...member, id: "limited", name: "指定任务成员", task_id: "other" },
  ]);
  if (path.endsWith("/tasks")) return page([
    area, { ...area, id: "paused", title: "暂停任务", pause_state: "paused" },
    { ...area, id: "completed", title: "已结束任务", status: "completed" },
    { ...area, id: "other", title: "其他项目的任务", project_id: "other" },
    { ...area, id: "left", title: "负责人已退出", assignee_member_id: "past" },
  ]);
  if (path.endsWith("/tasks/task")) return Response.json({ ...area, mandate, assignment });
  return page([]);
}

async function chooseChannel(kind: string) {
  field("执行内容", kind);
  field("执行项目", project.id);
  if (kind === "new_channel") return;
  await screen.findByRole("option", { name: channel.name });
  field("频道", channel.id);
}

it("原执行目标读取失败保留执行历史，刷新计划后仅恢复原收件人", async () => {
  let offline = true;
  const { attempts } = mount(path => {
    if (path === base) return page([channelPlan]);
    if (path.endsWith("/members") && offline) return failure("名单不可用");
    return directory(path);
  });
  fireEvent.click(await findButton(plan.title));
  const details = within(screen.getByRole("region", { name: "计划详情" }));
  await details.findByText("暂无执行记录");
  expect(await details.findByRole("alert")).toHaveTextContent("读取原执行目标失败，请刷新计划。名单不可用");
  expect(details.queryByRole("status")).toBeNull();
  offline = false;
  click("刷新计划");
  await details.findByText(/#汇总.*收件人「白露」/);
  expect(details.queryByRole("alert")).toBeNull();
  expect(button(plan.title)).toHaveAttribute("aria-expanded", "true");
  expect(attempts).toEqual([]);
});

it("频道收件人按选择保留草稿，刷新失败不改派，重读后只向选定成员创建计划", async () => {
  let offline = false;
  let saved: Schedule | undefined;
  const { attempts } = mount((path, init) => {
    if (path.endsWith("/members") && offline) return failure("成员读取中断");
    if (path === base && init.method === "POST") {
      const input = JSON.parse(String(init.body));
      saved = { ...plan, ...input, target: { ...input.target, bot_id: "" } };
      return Response.json(saved);
    }
    return path === base ? page(saved ? [saved] : []) : directory(path);
  });
  await screen.findByText(/暂无计划/);
  click("新建计划");
  field("计划名称", plan.title);
  field("执行 Bot", "lin");
  field("私聊消息", "私聊草稿");
  await chooseChannel("channel");
  await screen.findByText(/只发送给「夏青」/);
  expect(screen.queryByLabelText("执行 Bot")).toBeNull();
  expect(screen.queryByRole("option", { name: /已归档项目|归档频道|其他项目的频道|前任|其他频道成员|指定任务成员/ })).toBeNull();
  field("频道消息", "夏青的草稿");
  field("收件人", reviewer.id);
  expect(screen.getByLabelText("频道消息")).toHaveValue("");
  field("频道消息", "[清单](/api/v1/projects/p/channels/c/attachments/file/content)");
  expect(screen.getByRole("alert")).toHaveTextContent(/不能复用附件链接/);
  expect(button("创建计划")).toBeDisabled();
  field("频道消息", " 核查总数 ");
  field("执行内容", "new_direct_chat");
  expect(screen.queryByRole("option", { name: "未归属项目" })).toBeNull();
  expect(screen.getByLabelText("私聊消息")).toHaveValue("私聊草稿");
  field("执行内容", "channel");
  expect(screen.getByLabelText("收件人")).toHaveValue(reviewer.id);
  field("收件人", member.id);
  expect(screen.getByLabelText("频道消息")).toHaveValue("夏青的草稿");
  field("收件人", reviewer.id);
  offline = true;
  const refresh = button("刷新执行目标");
  refresh.focus();
  click("刷新执行目标");
  await screen.findByText(/成员读取中断/);
  expect(refresh).toHaveFocus();
  expect(refresh).toHaveAccessibleDescription("执行目标读取失败，成员读取中断");
  expect(button("创建计划")).toBeDisabled();
  expect(screen.getByLabelText("频道消息")).toHaveValue(" 核查总数 ");
  offline = false;
  click("重新读取");
  await waitFor(() => expect(button("创建计划")).toBeEnabled());
  expect(refresh).toHaveFocus();
  expect(refresh).toHaveAccessibleName("刷新执行目标");
  click("创建计划");
  await screen.findByText(/#汇总.*收件人「白露」/);
  expect(button(plan.title)).toHaveFocus();
  const sent = attempts.filter(item => item.path === base);
  expect(sent).toHaveLength(1);
  expect(sent[0].body).toMatchObject({ target: channelPlan.target });
  expect(Object.keys((sent[0].body as Schedule).target).sort()).toEqual(["channel_id", "content", "kind", "member_id", "project_id"]);
  expect(JSON.stringify(localStorage)).not.toMatch(/私聊草稿|夏青的草稿|核查总数/);
});

it("已有子区显示等待前置的真实状态，过滤不可追加的任务，拒绝替换原分派的回执", async () => {
  let saved: Schedule | undefined;
  let attempt = 0;
  const { attempts } = mount((path, init) => {
    if (path !== base) return directory(path);
    if (init.method === "GET") return page(saved ? [saved] : []);
    const input = JSON.parse(String(init.body));
    saved = { ...plan, ...input, target: { ...input.target, bot_id: "", assignment_id: assignment.id } };
    return Response.json(++attempt === 1 ? { ...saved, target: { ...input.target, assignment_id: "replaced" } } : saved);
  });
  await screen.findByText(/暂无计划/);
  click("新建计划");
  field("计划名称", plan.title);
  await chooseChannel("subarea");
  await screen.findByRole("option", { name: "核查订单 · 等待前置" });
  expect(screen.queryByRole("option", { name: /暂停任务|已结束任务|其他项目的任务|负责人已退出/ })).toBeNull();
  field("任务子区", area.id);
  await screen.findByText(/追加给当前负责人「白露」.*前置任务完成后才能执行/);
  expect(screen.queryByLabelText("任务负责人")).toBeNull();
  field("追加内容", "核对日期");
  click("创建计划");
  await findButton("重试原请求");
  expect(screen.getByLabelText("任务子区")).toBeDisabled();
  expect(pendingWrites()).toHaveLength(0);
  click("重试原请求");
  await screen.findByText(/核查订单.*负责人「白露」/);
  const sent = attempts.filter(item => item.path === base);
  expect(sent).toHaveLength(2);
  expect(sent[0]).toEqual(sent[1]);
  expect((sent[0].body as Schedule).target).toEqual({
    kind: "subarea", ...scope, task_id: area.id, member_id: reviewer.id, assignment_id: assignment.id, content: "核对日期",
  });
});

it("刷新发现原任务授权变更或待重试的执行器切换，必须重新选择", async () => {
  let detail = { ...area, assignment, mandate, retry_executor_switch: false };
  mount(path => path.endsWith("/tasks/task") ? Response.json(detail) : directory(path));
  await screen.findByText(/暂无计划/);
  click("新建计划");
  field("计划名称", plan.title);
  await chooseChannel("subarea");
  await screen.findByRole("option", { name: /核查订单/ });
  field("任务子区", area.id);
  await screen.findByText(/追加给当前负责人/);
  field("追加内容", "核查重复项");
  detail = { ...detail, assignment: { ...assignment, id: "replacement" } };
  click("刷新执行目标");
  await screen.findByText(/任务或负责人授权已变化/);
  expect(screen.getByLabelText("追加内容")).toHaveValue("核查重复项");
  expect(button("创建计划")).toBeDisabled();
  expect(screen.getByLabelText("任务子区")).toHaveValue("");
  field("任务子区", area.id);
  await waitFor(() => expect(button("创建计划")).toBeEnabled());
  detail = { ...detail, status: "failed", retry_executor_switch: true };
  click("刷新执行目标");
  await screen.findByText(/该任务有待重试的执行器切换/);
  expect(button("创建计划")).toBeDisabled();
});

it.each(["new_channel", "new_subarea"])("%s 新建位置明确告知执行后果，只传所选身份与项目", async kind => {
  const { attempts } = mount((path, init) => {
    if (path !== base || init.method !== "POST") return directory(path);
    return Response.json({ error: { message: "执行资格已变化" } }, { status: 412 });
  });
  await screen.findByText(/暂无计划/);
  click("新建计划");
  field("计划名称", plan.title);
  await chooseChannel(kind);
  if (kind === "new_channel") {
    expect(screen.queryByRole("option", { name: "未归属项目" })).toBeNull();
    expect(screen.getByText(/每次执行都会在所选项目新建频道/)).toBeVisible();
    field("执行 Bot", "lin");
    field("频道消息", "核对每月总数");
  } else {
    await screen.findByRole("option", { name: /白露/ });
    field("任务负责人", reviewer.id);
    expect(screen.getByText(/每次执行都会新建任务子区.*白露.*开始执行/)).toBeVisible();
    field("任务内容", "核对每月总数");
  }
  click("创建计划");
  await screen.findByText("执行资格已变化");
  const body = attempts.find(item => item.path === base)?.body as Schedule;
  expect(body.target).toEqual({ kind, project_id: project.id, content: "核对每月总数",
    ...(kind === "new_channel" ? { bot_id: "lin" } : { channel_id: channel.id, member_id: reviewer.id }) });
  expect(button("创建计划")).toBeEnabled();
});

it("提交提示不冒充执行状态，已完成的频道跳到回复，未确认的子区跳到原消息", async () => {
  const pending = { ...delivered, id: "pending", schedule_id: "subarea", state: "unknown", channel_result: { ...result, task_id: area.id } };
  const other = { ...channelPlan, id: "subarea", title: "子区", target: {
    ...channelPlan.target, kind: "subarea", task_id: area.id, assignment_id: assignment.id,
  } };
  let submitted = false;
  const { openSource } = mount((path, init) => {
    if (path === base) return page([channelPlan, other]);
    if (path.endsWith("/subarea/runs")) return page([pending]);
    if (path.endsWith("/runs")) {
      if (init.method === "GET") return page(submitted ? [delivered] : []);
      submitted = true;
      return Response.json({ ...delivered, state: "running", channel_result: result });
    }
    return directory(path);
  });
  fireEvent.click(await findButton(plan.title));
  await screen.findByText("暂无执行记录");
  click("立即执行");
  await findButton("查看回复");
  expect(screen.getByText(/已提交执行请求/)).toBeVisible();
  expect(screen.queryByText(/执行中/)).toBeNull();
  click("查看回复");
  expect(openSource).toHaveBeenCalledWith({ ...scope, message_id: "reply" });
  click("子区");
  fireEvent.click(await findButton("查看原消息"));
  expect(openSource).toHaveBeenLastCalledWith({ ...scope, subarea_id: area.id, message_id: "sent" });
  expect(button("立即执行")).toBeDisabled();
});

it("频道历史隐藏跨位置、缺少投递证据或混入私聊信息的回跳", async () => {
  const { openSource } = mount(path => {
    if (path === base) return page([channelPlan]);
    if (path.endsWith("/runs")) return page([
      { ...delivered, direct_chat_id: "dm" },
      ...[{ project_id: "elsewhere" }, { channel_id: "elsewhere" }, { member_id: "other" }, { task_id: area.id },
        { delivery_id: "" }, { reply_message_id: "invalid/id" }].map((fields, i) =>
        ({ ...delivered, id: "run-" + (i + 2), channel_result: { ...result, ...fields } })),
    ]);
    return directory(path);
  });
  fireEvent.click(await findButton(plan.title));
  await waitFor(() => expect(screen.getAllByText(/消息位置与计划不符/)).toHaveLength(7));
  expect(screen.queryByRole("button", { name: /查看回复|查看原消息/ })).toBeNull();
  expect(openSource).not.toHaveBeenCalled();
});

it("频道创建回执逐项核对权限，计划结果只允许匹配的子区或新位置", () => {
  for (const patch of [{ member_id: "other" }, { channel_id: "other" }, { project_id: "other" }, { task_id: area.id },
    { assignment_id: "assignment" }, { bot_id: "lin" }, { direct_chat_id: "weekly" }, { allow_duplicate_removal: true }, { grant_id: "grant" }]) {
    expect(confirmedSchedule(channelPlan, { ...channelPlan, target: { ...channelPlan.target, ...patch } } as Schedule)).toBe(false);
  }
  const subarea = { kind: "subarea", ...scope, member_id: reviewer.id, task_id: area.id, assignment_id: assignment.id, content: "检查" } as const;
  expect(scheduleSource(subarea, { ...delivered, channel_result: { ...result, task_id: "other" } })).toBeUndefined();
  const fresh = { kind: "new_subarea", ...scope, member_id: reviewer.id, content: "检查" } as const;
  expect(scheduleSource(fresh, delivered)).toBeUndefined();
  expect(scheduleSource(fresh, { ...delivered, channel_result: { ...result, task_id: "fresh" } })).toEqual({
    ...scope, subarea_id: "fresh", message_id: "sent",
  });
});
