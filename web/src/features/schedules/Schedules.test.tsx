import { useState } from "react";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { pendingWrites } from "../../api/client";
import type { Schedule, ScheduleRun } from "../../api/schedules";
import type { DirectChat } from "../../api/types";
import { stubDialogMethods } from "../../test/dialog";
import { DeadLetters } from "../chat/DeadLetters";
import { Journal } from "../workspace/Journal";
import { Schedules } from "./Schedules";

stubDialogMethods();
const base = "/api/v1/schedules";
const failures = "/api/v1/schedule-failures";
const stamp = "2039-07-08T04:05:06Z";
const bots = [{ id: "lin", name: "林星", role: "校对" }, { id: "xia", name: "夏荷", role: "美术" }];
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

function mount(handle: (path: string, init: RequestInit, params: URLSearchParams) => Response | Promise<Response>) {
  const openChat = vi.fn();
  const openMemory = vi.fn();
  const attempts: { path: string; body: unknown; key: string | null }[] = [];
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    const { pathname, searchParams } = new URL(url, "http://localhost");
    if (pathname === "/api/v1/bots") return page(bots);
    if (init.method === "POST") {
      attempts.push({ path: pathname, body: JSON.parse(String(init.body)), key: new Headers(init.headers).get("Idempotency-Key") });
    }
    return handle(pathname, init, searchParams);
  });
  function View() {
    const [selected, onSelect] = useState<string>();
    return <Schedules selected={selected} onSelect={onSelect} openChat={openChat} openMemory={openMemory}
      chats={[original, { ...original, id: "retired", title: "只读讨论", read_only: true },
        { ...original, id: "other", bot_id: "xia", title: "另一个 Bot 的讨论" }]}
      projects={[]} botRevision={0} refresh={vi.fn()} />;
  }
  return { ...render(<View />), openChat, openMemory, attempts };
}

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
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
  await findButton("重新预览");
  expect(pendingWrites()).toHaveLength(0);
  click("重新预览");
  await screen.findByText(/预计执行时间/);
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
  const { openChat } = mount((path, _init, params) => {
    if (offline) return failure("临时不可用");
    if (path === base) return page([plan]);
    return params.has("before") ? page([{ ...run, schedule_id: "other" }]) : page([run], "next");
  });
  fireEvent.click(await findButton(plan.title));
  fireEvent.click(await findButton("查看回复"));
  expect(openChat).toHaveBeenCalledWith("weekly", "reply");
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
  const { openChat, attempts } = mount(path => path === base ? page([plan]) : page([{ ...run, state }]));
  fireEvent.click(await findButton(plan.title));
  fireEvent.click(await findButton("查看私聊"));
  expect(openChat).toHaveBeenCalledWith("weekly", "reply");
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
