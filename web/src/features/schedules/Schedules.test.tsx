import { setLocale } from "../../i18n";
import { useRef, useState } from "react";
import { SettingsExit } from "../../shell/settingsExit";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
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
const field = (label: string, value: string) => {
  const control = screen.getByLabelText(label);
  fireEvent.change(control, { target: { value } });
  if (control.getAttribute("role") === "spinbutton") fireEvent.blur(control);
};
const button = (name: string) => screen.getByRole("button", { name });
const tab = (name: string) => screen.getByRole("tab", { name });
const click = (name: string) => fireEvent.click(button(name));
const findButton = (name: string) => screen.findByRole("button", { name });

function mount(handle: (path: string, init: RequestInit, params: URLSearchParams) => Response | Promise<Response>,
  readBots = () => page(bots), initial?: string) {
  const openSource = vi.fn();
  const openMemory = vi.fn();
  const attempts: { path: string; body: unknown; key: string | null }[] = [];
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    const { pathname, searchParams } = new URL(url, "http://localhost");
    if (pathname === "/api/v1/bots") return readBots();
    if (init.method === "POST" || init.method === "PUT") {
      attempts.push({ path: pathname, body: JSON.parse(String(init.body)), key: new Headers(init.headers).get("Idempotency-Key") });
    }
    return handle(pathname, init, searchParams);
  });
  function View({ visible }: { visible: boolean }) {
    const [entry, setEntry] = useState(initial);
    const exit = useRef<((leave: () => void) => void) | null>(null);
    if (!visible) return null;
    return <SettingsExit.Provider value={exit}><Schedules entry={entry} onEntryHandled={() => setEntry(undefined)} openSource={openSource} openMemory={openMemory}
      chats={[original, { ...original, id: "retired", title: "只读讨论", read_only: true },
        { ...original, id: "handoff", title: "校对交接", handoff: true },
        { ...original, id: "other", bot_id: "xia", title: "另一个 Bot 的讨论" }]}
      projects={[project, { ...project, id: "archived", name: "已归档项目", archived_at: stamp },
        { ...project, id: "blank", name: "未归属项目", unassigned: true }]} botRevision={0} refresh={vi.fn()} /></SettingsExit.Provider>;
  }
  const view = render(<View visible />);
  return { ...view, openSource, openMemory, attempts, show: (visible: boolean) => view.rerender(<View visible={visible} />) };
}

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
  history.replaceState(null, "", "/");
});

it("英文每周计划保留中文标题和消息，提交时仍使用原始时区及星期编号", async () => {
  await setLocale("en-US");
  try {
    const { attempts } = mount((path, init) => {
      if (path.endsWith("/preview")) return Response.json({ times: [stamp] });
      if (init.method === "GET") return page([]);
      return failure("离线");
    });
    await screen.findByText("No scheduled work");
    click("New schedule");
    field("Schedule name", plan.title);
    field("Action", "direct_chat");
    field("Bot", "lin");
    field("Existing direct chat", "weekly");
    field("Direct message", "核对周报");
    field("Repeat", "weekly");
    field("Time zone", "Asia/Shanghai");
    fireEvent.click(screen.getByRole("checkbox", { name: "Fri" }));
    click("Create schedule");
    await screen.findByRole("alert");
    expect(attempts.find(attempt => attempt.path === base)?.body).toEqual({
      title: plan.title,
      target: { kind: "direct_chat", bot_id: "lin", direct_chat_id: "weekly", content: "核对周报" },
      rule: { kind: "weekly", time: "09:00", timezone: "Asia/Shanghai", weekdays: [1, 5] },
    });
  } finally {
    await act(async () => { await setLocale("zh-CN"); });
  }
});

it("计划为空时单独重读 Bot，保留静默提示和列表焦点", async () => {
  const planReads = vi.fn();
  let reads = 0;
  const { attempts } = mount(path => {
    if (path === base) planReads();
    return page([]);
  }, () => ++reads === 1 ? failure("目录离线") : page(bots));
  await screen.findByText("暂无定时工作");
  expect(screen.getAllByRole("button", { name: "新建计划" })).toHaveLength(1);
  const retry = button("重新读取 Bot");
  expect(retry).toHaveAccessibleDescription("Bot 列表读取失败，目录离线");
  expect(screen.queryByRole("status")).toBeNull();
  retry.focus();
  await act(async () => { fireEvent.click(retry); });
  await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
  expect(screen.getByRole("group", { name: "计划与执行历史" })).toHaveFocus();
  expect(reads).toBe(2);
  expect(planReads).toHaveBeenCalledOnce();
  expect(attempts).toEqual([]);
});

it("没有可用 Bot 时，新建私聊和频道计划都提示先创建 Bot", async () => {
  mount(() => page([]), () => page([]));
  await screen.findByText("暂无定时工作");
  click("新建计划");
  expect(await screen.findByText("请先在侧栏的 Bot 页签新建。")).toBeVisible();
  expect(button("创建计划")).toBeDisabled();
  field("执行内容", "new_channel");
  expect(screen.getByText("请先在侧栏的 Bot 页签新建。")).toBeVisible();
  expect(button("创建计划")).toBeDisabled();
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
  await act(async () => { fireEvent.click(retry); });
  await within(screen.getByLabelText("执行 Bot")).findByRole("option", { name: "林星" });
  expect(screen.getByRole("region", { name: "新建计划" })).toHaveFocus();
  expect(screen.getByLabelText("计划名称")).toHaveValue(plan.title);
  expect(screen.getByLabelText("私聊消息")).toHaveValue("待核对的草稿");
  expect(screen.getByLabelText("执行 Bot")).toHaveValue("");
  expect(button("创建计划")).toBeDisabled();
  expect(attempts.filter(entry => entry.path !== base + "/preview")).toEqual([]);
});

it("整理记忆按 Bot 单独授权，丢失回执只重新核对本次提交，历史直达对应 Bot 的记忆", async () => {
  let saved: Schedule | undefined;
  const { attempts, openMemory } = mount((path, init) => {
    if (path.endsWith("/preview")) return Response.json({ times: [stamp] });
    if (path.endsWith("/runs")) return page([{ ...run, direct_chat_id: undefined, message_id: undefined, removed_count: 2 }]);
    if (init.method === "GET") return page(path === base && saved ? [saved] : []);
    if (saved) return Response.json(saved);
    saved = { ...plan, ...JSON.parse(String(init.body)) };
    throw Error("模拟服务器已创建但未收到回执");
  });
  await screen.findByText("暂无定时工作");
  click("新建计划");
  expect(screen.getByLabelText("计划名称")).toHaveFocus();
  field("计划名称", plan.title);
  field("执行 Bot", "lin");
  field("私聊消息", "未提交的草稿内容");
  field("执行内容", "memory");
  expect(button("创建计划")).toBeDisabled();
  fireEvent.click(screen.getByRole("switch", { name: /授权.*林星/ }));
  field("执行 Bot", "xia");
  expect(screen.getByRole("switch", { name: /授权.*夏荷/ })).not.toBeChecked();
  expect(button("创建计划")).toBeDisabled();
  fireEvent.click(screen.getByRole("switch", { name: /授权.*夏荷/ }));
  field("重复方式", "monthly");
  field("每月几日", "31");
  field("时区", "Asia/Shanghai");
  await screen.findByText(/预计执行时间/);
  expect(attempts.at(-1)?.body).toEqual({ kind: "monthly", time: "09:00", timezone: "Asia/Shanghai", day: 31 });
  expect(pendingWrites()).toHaveLength(0);
  click("创建计划");
  await findButton("重新核对提交");
  expect(screen.getByLabelText("计划名称")).toBeDisabled();
  expect(JSON.stringify(localStorage)).not.toMatch(/allow_duplicate_removal|未提交的草稿内容/);
  click("重新核对提交");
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
  await screen.findByText("暂无定时工作");
  click("新建计划");
  field("计划名称", plan.title);
  field("执行内容", "direct_chat");
  field("执行 Bot", "lin");
  expect(screen.queryByRole("option", { name: "只读讨论" })).toBeNull();
  expect(screen.queryByRole("option", { name: "校对交接" })).toBeNull();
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
  click("返回计划");
  click("放弃草稿");
  expect(button("新建计划")).toHaveFocus();
});

it("单次与固定间隔只提交所选规则，拒绝错配的创建回执", async () => {
  const { attempts } = mount((path, init) => {
    if (path.endsWith("/preview")) return Response.json({ times: [stamp] });
    if (init.method === "GET") return page([]);
    return Response.json(plan);
  });
  await screen.findByText("暂无定时工作");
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
  expect(screen.getByLabelText("间隔分钟数")).toHaveAttribute("aria-valuenow", "5");
  field("间隔分钟数", "90");
  field("首次执行时间", "");
  click("创建计划");
  await findButton("重新核对提交");
  expect(attempts.filter(item => item.path === base)[0].body).toEqual({
    title: "追踪待办", target: { kind: "new_direct_chat", bot_id: "lin", content: "核对待办" },
    rule: { kind: "interval", interval_minutes: 90 },
  });
  expect(pendingWrites()).toHaveLength(0);
});

it("事件触发器只展示接入计划，保留时间规则和待创建的消息", async () => {
  const { attempts } = mount(path => path.endsWith("/preview") ? Response.json({ times: [stamp] }) : page([]));
  await screen.findByText("暂无定时工作");
  click("新建计划");
  field("执行 Bot", "lin");
  field("计划名称", "整理项目");
  field("私聊消息", "核对今天的进度");
  fireEvent.click(screen.getByText("事件触发器"));
  const triggers = within(screen.getByRole("region", { name: "事件触发器" }));
  expect(triggers.getByText(/未接入.*8 个触发器/)).toBeVisible();
  expect(triggers.getByText(/Gmail.*Slack.*GitHub.*Linear/)).toBeVisible();
  expect(triggers.getByText(/发件人.*认证/)).toBeVisible();
  expect(triggers.getByText(/Bearer.*JSON/)).toBeVisible();
  expect(triggers.getByText(/15 分钟.*5 个网页/)).toBeVisible();
  expect(triggers.getByText(/只读轮询.*改回定时.*重新连接/)).toBeVisible();
  expect(triggers.getByText(/X Chat.*暂不支持.*团队 Bot.*Slack.*求助/)).toBeVisible();
  expect(triggers.queryByRole("textbox")).toBeNull();
  expect(triggers.queryByRole("button")).toBeNull();
  expect(triggers.queryByRole("link")).toBeNull();
  expect(screen.getByLabelText("私聊消息")).toHaveValue("核对今天的进度");
  expect(screen.getByLabelText("重复方式")).toHaveValue("daily");
  expect(attempts.filter(item => !item.path.endsWith("/preview"))).toEqual([]);
});

it("编辑已暂停的整点计划时，预览和保存沿用原始起点，允许明确改期", async () => {
  const anchor = "2026-12-01T09:00:00.000Z";
  const clock = vi.spyOn(Date, "now").mockReturnValue(Date.parse("2026-12-01T10:20:00.000Z"));
  try {
    const rule = { kind: "interval" as const, interval_minutes: 60, at: anchor };
    const paused: Schedule = { ...plan, state: "paused", next_at: undefined, rule };
    const { attempts } = mount((path, init) => {
      if (path.endsWith("/preview")) return Response.json({ times: ["2026-12-01T11:00:00.000Z"] });
      if (init.method === "GET") return page(path === base ? [paused] : []);
      return Response.json({ ...paused, title: "整点核对", version: paused.version + 1 });
    });
    fireEvent.click(await findButton(plan.title));
    await waitFor(() => expect(button("编辑计划")).toBeEnabled());
    click("编辑计划");
    field("计划名称", "整点核对");
    await screen.findByText("预计执行时间");
    expect(attempts.at(-1)?.body).toEqual({ ...rule, schedule_id: plan.id, version: plan.version });
    field("下次执行时间", "2026-12-02T11:50");
    await waitFor(() => expect(attempts.at(-1)?.body).toMatchObject({ at: new Date("2026-12-02T11:50").toISOString() }));
    field("下次执行时间", "");
    await waitFor(() => expect(attempts.at(-1)?.body).toMatchObject({ at: anchor }));
    click("保存修改");
    await waitFor(() => expect(attempts.at(-1)?.path).toBe(base + "/" + plan.id));
    expect(attempts.at(-1)?.body).toMatchObject({ version: plan.version, rule });
    expect(pendingWrites()).toEqual([]);
  } finally {
    clock.mockRestore();
  }
});

it("编辑暂停中的计划锁定目标，回执不符时只重试原始版本和幂等键，不在本地写入正文", async () => {
  const originalPlan: Schedule = { ...plan, state: "paused", next_at: undefined };
  let saved = originalPlan;
  let edits = 0;
  const { attempts } = mount((path, init) => {
    if (path.endsWith("/preview")) return Response.json({ times: [stamp] });
    if (init.method === "GET") return page(path === base ? [saved] : []);
    if (init.method !== "PUT") return failure("不能创建新计划");
    const input = JSON.parse(String(init.body));
    saved = { ...originalPlan, version: 2, title: input.title, rule: input.rule,
      target: { kind: "direct_chat", bot_id: "lin", direct_chat_id: "weekly", content: input.content } };
    if (++edits === 1) return Response.json({ ...saved, target: { ...saved.target, bot_id: "xia" } });
    return Response.json(saved);
  });
  fireEvent.click(await findButton(plan.title));
  await waitFor(() => expect(button("编辑计划")).toBeEnabled());
  click("编辑计划");
  expect(screen.getByLabelText("计划名称")).toHaveValue(plan.title);
  expect(screen.getByLabelText("私聊消息")).toHaveValue("核对星河项目的每列总数");
  expect(screen.getByLabelText("重复方式")).toHaveValue("monthly");
  expect(screen.getByLabelText("时区")).toHaveValue("Asia/Shanghai");
  expect(screen.getByLabelText("执行 Bot")).toBeDisabled();
  expect(screen.getByLabelText("已有私聊")).toBeDisabled();
  expect(screen.getByLabelText("执行内容")).toBeDisabled();
  field("计划名称", "每日复核");
  field("私聊消息", "调整后的私密消息");
  field("重复方式", "daily");
  click("保存修改");
  await findButton("重新核对提交");
  expect(screen.getByLabelText("私聊消息")).toBeDisabled();
  expect(pendingWrites()).toEqual([]);
  expect(localStorage.getItem("aw:v1:writes") ?? "").not.toContain("调整后的私密消息");
  click("重新核对提交");
  expect(await findButton("每日复核")).toHaveAttribute("aria-expanded", "true");
  await waitFor(() => expect(button("恢复")).toBeEnabled());
  const changes = attempts.filter(item => item.path === base + "/" + plan.id);
  expect(changes).toHaveLength(2);
  expect(changes[0]).toEqual(changes[1]);
  expect(changes[0].key).toBeTruthy();
  expect(changes[0].body).toEqual({
    title: "每日复核", version: 1, content: "调整后的私密消息",
    rule: { kind: "daily", time: "12:00", timezone: "Asia/Shanghai" },
  });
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
    if (path === failures) return page([]);
    if (offline) return failure("临时不可用");
    if (path === base) return page([plan]);
    return params.has("before") ? page([{ ...run, schedule_id: "other" }]) : page([run], "next");
  });
  fireEvent.click(await findButton(plan.title));
  expect(screen.queryByText("已启用")).toBeNull();
  fireEvent.click(await findButton("查看回复"));
  expect(openSource).toHaveBeenCalledWith({ direct_chat_id: "weekly", message_id: "reply" });
  expect(screen.queryByText(/核对星河项目/)).toBeNull();
  fireEvent.click(screen.getByText("查看计划消息"));
  expect(screen.getByText("核对星河项目的每列总数")).toBeInTheDocument();
  fireEvent.click(screen.getByText("查看计划消息"));
  expect(screen.queryByText(/核对星河项目/)).toBeNull();
  offline = true;
  fireEvent(window, new Event("focus"));
  await screen.findByText(/计划更新失败/);
  expect(button("暂停")).toBeDisabled();
  expect(button("查看回复")).toBeVisible();
  offline = false;
  click("重新读取计划");
  await waitFor(() => expect(button("暂停")).toBeEnabled());
  click("下一页");
  await screen.findByText("记录与当前计划不符。");
  expect(screen.queryByRole("button", { name: "查看回复" })).toBeNull();
  click("上一页");
  await findButton("查看回复");
});

it("最近 20 次都被跳过时仍能核对原始未结回执，不能编辑或重发", async () => {
  const active = { ...run, state: "unknown", turn_id: "original" };
  const skipped = Array.from({ length: 20 }, (_, i) => ({
    ...run, id: "skip-" + i, state: "skipped", direct_chat_id: undefined, message_id: undefined,
  }));
  let receipt = active;
  const { openSource, attempts } = mount(path => {
    if (path === base) return page([{ ...plan, active_run_id: active.id }]);
    if (path === failures) return page([]);
    return Response.json({ items: skipped, active_run: receipt });
  });
  fireEvent.click(await findButton(plan.title));
  const pending = within(await screen.findByRole("region", { name: "未结束的运行" }));
  fireEvent.click(pending.getByRole("button", { name: "查看私聊" }));
  expect(openSource).toHaveBeenCalledWith({ direct_chat_id: "weekly", message_id: "reply" });
  expect(button("立即执行")).toBeDisabled();
  expect(button("编辑计划")).toBeDisabled();
  click("立即执行");
  click("显示更多");
  expect(screen.getAllByText("已跳过")).toHaveLength(20);
  expect(screen.getAllByRole("button", { name: "查看私聊" })).toHaveLength(1);
  expect(attempts).toHaveLength(0);
  receipt = { ...active, id: "unrelated" };
  fireEvent(window, new Event("focus"));
  await screen.findByText("记录与当前计划不符。");
  expect(screen.queryByRole("button", { name: "查看私聊" })).toBeNull();
});

it("未确认运行只允许定位原私聊，切换状态后才能再次执行", async () => {
  let state = "unknown";
  const { openSource, attempts } = mount(path => path === base ? page([plan]) : path === failures ? page([]) : page([{ ...run, state }]));
  fireEvent.click(await findButton(plan.title));
  fireEvent.click(await findButton("查看私聊"));
  expect(openSource).toHaveBeenCalledWith({ direct_chat_id: "weekly", message_id: "reply" });
  expect(button("立即执行")).toBeDisabled();
  click("立即执行");
  expect(attempts).toHaveLength(0);
  state = "succeeded";
  fireEvent(window, new Event("focus"));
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
  const planBtn = await findButton(plan.title);
  expect(within(planBtn).getByText("已自动暂停")).toBeVisible();
  fireEvent.click(planBtn);
  expect(screen.queryByRole("button", { name: "立即执行" })).toBeNull();
  click("恢复");
  fireEvent.click(await findButton("暂停"));
  await findButton("恢复");
  expect(within(button(plan.title)).getByText("已暂停")).toBeVisible();
  await waitFor(() => expect(button("立即执行")).toBeEnabled());
  click("停用");
  expect(button("取消")).toHaveFocus();
  click("取消");
  click("停用");
  click("确认停用");
  await screen.findByText("已停用", { selector: ".schedule-state-muted" });
  expect(screen.queryByRole("button", { name: "立即执行" })).toBeNull();
  expect(attempts.map(item => item.body)).toEqual([
    { action: "resume", version: 1 }, { action: "pause", version: 2 }, { action: "disable", version: 3 },
  ]);
});

it("失败记录内联页签读失败不冒充空列表，重读保持筛选且不会归档或执行", async () => {
  let offline = true;
  const { attempts } = mount(path => path === failures && offline ? failure("无法读取失败记录") : page([]));
  fireEvent.click(tab("失败记录"));
  expect(screen.queryByRole("dialog")).toBeNull();
  const panel = within(screen.getByRole("region", { name: "失败记录" }));
  await panel.findByText("无法读取失败记录");
  expect(panel.queryByText(/暂无待处理/)).toBeNull();
  offline = false;
  click("重新读取失败记录");
  await panel.findByText("暂无待处理的失败记录");
  const archived = panel.getByRole("button", { name: "已归档" });
  archived.focus();
  fireEvent.click(archived);
  await panel.findByText("暂无已归档的失败记录");
  expect(archived).toHaveFocus();
  expect(panel.queryByText(/暂无待处理/)).toBeNull();
  expect(attempts).toEqual([]);
});

it("失败记录页签仅在存在未处理记录时显示数量徽章，归档后保留单次手动重试入口", async () => {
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
  await waitFor(() => expect(tab("失败记录")).toHaveAccessibleDescription("1 项"));
  fireEvent.click(tab("失败记录"));
  await screen.findByText("私聊无法执行");
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(screen.queryByRole("button", { name: "重放" })).toBeNull();
  click("归档");
  await screen.findByText("暂无待处理的失败记录");
  await waitFor(() => expect(tab("失败记录")).not.toHaveAttribute("aria-description"));
  click("已归档");
  fireEvent.click(await findButton("查看计划"));
  await screen.findByText("私聊无法执行");
  expect(button(plan.title)).toHaveFocus();
  await waitFor(() => expect(button("立即执行")).toBeEnabled());
  expect(screen.queryByRole("button", { name: "恢复" })).toBeNull();
  expect(attempts).toEqual([{ path: failures + "/run-1/archive", body: {}, key: expect.any(String) }]);
});

it("定时工作页签、失败筛选、新建态与选中计划持久化到 URL", async () => {
  history.replaceState(null, "", "/#aw?page=automation&tab=failures&state=archived");
  mount(path => path === base ? page([plan]) : page([]));
  await screen.findByText("暂无已归档的失败记录");
  expect(button("已归档")).toHaveAttribute("aria-pressed", "true");
  fireEvent.click(tab("计划"));
  expect(location.hash).toBe("#aw?page=automation");
  fireEvent.click(await findButton(plan.title));
  expect(location.hash).toBe("#aw?page=automation&schedule=" + plan.id);
  click("新建计划");
  expect(location.hash).toBe("#aw?page=automation&schedule=new");
  click("返回计划");
  expect(location.hash).toBe("#aw?page=automation&schedule=" + plan.id);
});

it("外部跳转只选中一次目标计划，返回自动化时按历史恢复筛选和详情", async () => {
  const archived = "#aw?page=automation&tab=failures&state=archived";
  const direct = "#aw?page=automation&schedule=" + plan.id;
  history.replaceState(null, "", "/" + archived);
  const { show, attempts } = mount(path => path === base ? page([plan]) : page([]), undefined, plan.id);
  expect(await findButton(plan.title)).toHaveAttribute("aria-expanded", "true");
  expect(location.hash).toBe(direct);
  fireEvent.click(tab("失败记录"));
  click("已归档");
  await screen.findByText("暂无已归档的失败记录");
  expect(location.hash).toBe(archived);
  show(false);
  history.replaceState(null, "", "/#aw?page=skills");
  history.replaceState(null, "", "/" + archived);
  show(true);
  await screen.findByText("暂无已归档的失败记录");
  expect(tab("失败记录")).toHaveAttribute("aria-selected", "true");
  expect(button("已归档")).toHaveAttribute("aria-pressed", "true");
  expect(location.hash).toBe(archived);
  show(false);
  history.replaceState(null, "", "/" + direct);
  show(true);
  expect(await findButton(plan.title)).toHaveAttribute("aria-expanded", "true");
  expect(location.hash).toBe(direct);
  expect(attempts).toEqual([]);
});

it("带私聊进入计划后切换失败记录筛选不丢失原会话，后退时保护未保存的草稿", async () => {
  const direct = "a".repeat(32);
  history.replaceState(null, "", "/#aw?page=automation&direct=" + direct);
  mount(path => path === base ? page([plan]) : page([]));
  fireEvent.click(await findButton(plan.title));
  fireEvent.click(tab("失败记录"));
  click("已归档");
  await screen.findByText("暂无已归档的失败记录");
  expect(location.hash).toContain("direct=" + direct);
  fireEvent.click(tab("计划"));
  const original = location.hash;
  click("新建计划");
  field("计划名称", "待补充");
  history.replaceState(null, "", "/" + original);
  fireEvent(window, new PopStateEvent("popstate"));
  expect(button("继续编辑")).toHaveFocus();
  expect(location.hash).toContain("schedule=new");
  click("继续编辑");
  expect(screen.getByLabelText("计划名称")).toHaveValue("待补充");
});

it("死信中心切换工作区定时工作与频道消息，保留同一个弹窗和频道筛选", async () => {
  const onPlan = vi.fn();
  vi.stubGlobal("fetch", async (path: string) => path.startsWith(failures) ? page([{ schedule: plan, run }]) : page([]));
  render(<DeadLetters path="/api/v1/projects/p/channels/c" members={[]} revision={0} readOnly={false} channelName="汇总"
    trigger={document.createElement("button")} onChange={vi.fn()} onPlan={onPlan} onClose={vi.fn()} onLocate={vi.fn()} />);
  await screen.findByText("暂无待处理的死信");
  const node = screen.getByRole("dialog", { name: "死信中心" });
  field("搜索死信", "汇总");
  click("自动化");
  await within(node).findByText(plan.title);
  expect(document.querySelectorAll("dialog")).toHaveLength(1);
  click("频道消息");
  expect(screen.getByLabelText("搜索死信")).toHaveValue("汇总");
  expect(screen.getByRole("dialog", { name: "死信中心" })).toBe(node);
  click("自动化");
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
  await within(screen.getByLabelText("频道")).findByRole("option", { name: channel.name });
  field("频道", channel.id);
}

it("原执行目标读取失败保留执行历史，重新读取后仅恢复原收件人", async () => {
  let offline = true;
  const { attempts } = mount(path => {
    if (path === base) return page([channelPlan]);
    if (path.endsWith("/members") && offline) return failure("名单不可用");
    return directory(path);
  });
  fireEvent.click(await findButton(plan.title));
  const details = within(screen.getByRole("region", { name: "计划详情" }));
  await details.findByText("暂无执行记录");
  expect(await details.findByRole("alert")).toHaveTextContent("读取原执行目标失败。名单不可用");
  expect(button("立即执行")).toBeDisabled();
  click("立即执行");
  expect(screen.queryByText(/先暂停原计划/)).toBeNull();
  offline = false;
  fireEvent.click(details.getByRole("button", { name: "重新读取" }));
  await details.findByText("#汇总");
  expect(details.getByText("收件人「白露」")).toBeVisible();
  await waitFor(() => expect(button("立即执行")).toBeEnabled());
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
  await screen.findByText("暂无定时工作");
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
  fireEvent(window, new Event("focus"));
  await screen.findByText(/成员读取中断/);
  expect(button("创建计划")).toBeDisabled();
  expect(screen.getByLabelText("频道消息")).toHaveValue(" 核查总数 ");
  offline = false;
  click("重新读取");
  await waitFor(() => expect(button("创建计划")).toBeEnabled());
  click("创建计划");
  await screen.findByText("#汇总");
  expect(screen.getByText("收件人「白露」")).toBeVisible();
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
  await screen.findByText("暂无定时工作");
  click("新建计划");
  field("计划名称", plan.title);
  await chooseChannel("subarea");
  const taskOption = await within(screen.getByLabelText("任务子区")).findByRole("option", { name: "核查订单" });
  expect(taskOption).toHaveAccessibleDescription("等待前置");
  expect(screen.queryByRole("option", { name: /暂停任务|已结束任务|其他项目的任务|负责人已退出/ })).toBeNull();
  field("任务子区", area.id);
  await screen.findByText(/追加给当前负责人「白露」.*前置任务完成后才能执行/);
  expect(screen.queryByLabelText("任务负责人")).toBeNull();
  field("追加内容", "核对日期");
  click("创建计划");
  await findButton("重新核对提交");
  expect(screen.getByLabelText("任务子区")).toBeDisabled();
  expect(pendingWrites()).toHaveLength(0);
  click("重新核对提交");
  const detail = within(await screen.findByRole("article", { name: plan.title }));
  expect(await detail.findByText("核查订单")).toBeVisible();
  expect(detail.getByText("负责人「白露」")).toBeVisible();
  const sent = attempts.filter(item => item.path === base);
  expect(sent).toHaveLength(2);
  expect(sent[0]).toEqual(sent[1]);
  expect((sent[0].body as Schedule).target).toEqual({
    kind: "subarea", ...scope, task_id: area.id, member_id: reviewer.id, assignment_id: assignment.id, content: "核对日期",
  });
});

it("焦点刷新发现原任务授权变更或等待切换执行工具，必须重新选择", async () => {
  let detail = { ...area, assignment, mandate, retry_executor_switch: false };
  mount(path => path.endsWith("/tasks/task") ? Response.json(detail) : directory(path));
  await screen.findByText("暂无定时工作");
  click("新建计划");
  field("计划名称", plan.title);
  await chooseChannel("subarea");
  await within(screen.getByLabelText("任务子区")).findByRole("option", { name: "核查订单" });
  field("任务子区", area.id);
  await screen.findByText(/追加给当前负责人/);
  field("追加内容", "核查重复项");
  detail = { ...detail, assignment: { ...assignment, id: "replacement" } };
  fireEvent(window, new Event("focus"));
  await screen.findByText(/任务或负责人授权已变化/);
  expect(screen.getByLabelText("追加内容")).toHaveValue("核查重复项");
  expect(button("创建计划")).toBeDisabled();
  expect(screen.getByLabelText("任务子区")).toHaveValue("");
  field("任务子区", area.id);
  await waitFor(() => expect(button("创建计划")).toBeEnabled());
  detail = { ...detail, status: "failed", retry_executor_switch: true };
  fireEvent(window, new Event("focus"));
  await screen.findByText(/该任务正在等待切换执行工具/);
  expect(button("创建计划")).toBeDisabled();
});

it.each(["new_channel", "new_subarea"])("%s 新建位置明确告知执行后果，只传所选身份与项目", async kind => {
  const { attempts } = mount((path, init) => {
    if (path !== base || init.method !== "POST") return directory(path);
    return Response.json({ error: { message: "执行资格已变化" } }, { status: 412 });
  });
  await screen.findByText("暂无定时工作");
  click("新建计划");
  field("计划名称", plan.title);
  await chooseChannel(kind);
  if (kind === "new_channel") {
    expect(screen.queryByRole("option", { name: "未归属项目" })).toBeNull();
    expect(screen.getByText(/每次执行都会在所选项目新建频道/)).toBeVisible();
    field("执行 Bot", "lin");
    field("频道消息", "核对每月总数");
  } else {
    await within(screen.getByLabelText("任务负责人")).findByRole("option", { name: "白露" });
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

it("频道历史默认折叠超过 3 条记录，展开后隐藏跨位置、缺少投递证据或混入私聊信息的回跳", async () => {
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
  await waitFor(() => expect(screen.getAllByText(/消息位置与计划不符/)).toHaveLength(3));
  click("显示更多");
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

it("绑定 Bot 的频道收件人适用同一间隔，修改只提交消息和规则", async () => {
  let saved = { ...channelPlan, executor_bot_id: "lin" };
  const { attempts } = mount((path, init) => {
    if (path === base) return page([saved]);
    if (path.endsWith("/members")) return page([member, { ...reviewer, bot_id: "lin" }]);
    if (init.method === "PUT") {
      const input = JSON.parse(String(init.body));
      saved = { ...saved, rule: input.rule, version: 2, target: { ...scope, kind: "channel", member_id: reviewer.id, content: input.content } };
      return Response.json(saved);
    }
    return directory(path);
  });
  fireEvent.click(await findButton(plan.title));
  await waitFor(() => expect(button("编辑计划")).toBeEnabled());
  click("编辑计划");
  await screen.findByText(/只发送给「白露」/);
  expect(screen.getByLabelText("执行项目")).toBeDisabled();
  expect(screen.getByLabelText("收件人")).toBeDisabled();
  expect(screen.getByLabelText("频道消息")).toHaveValue("核查总数");
  field("重复方式", "interval");
  field("间隔分钟数", "1");
  expect(screen.getByLabelText("间隔分钟数")).toHaveAttribute("aria-valuenow", "5");
  field("频道消息", "复核本月汇总");
  click("保存修改");
  await screen.findByText("最近 20 条");
  expect(attempts.find(item => item.path === base + "/" + plan.id)?.body).toEqual({
    title: plan.title, version: 1, content: "复核本月汇总", rule: { kind: "interval", interval_minutes: 5 },
  });
});

it("自动化只从列表显示最近结果，找不到原计划时可重读，不自动展开其他计划", async () => {
  const reads: string[] = [];
  let item = false;
  const { attempts } = mount(path => {
    reads.push(path);
    return page(item && path === base ? [{ ...plan, last_run_state: "failed" }] : []);
  }, undefined, "absent");
  expect(screen.getByRole("heading", { name: "自动化" })).toBeVisible();
  expect(await screen.findByText("原计划暂不可用。")).toBeVisible();
  item = true;
  click("重新读取");
  const row = await findButton(plan.title);
  expect(row).toHaveAccessibleDescription(/上次执行失败/);
  expect(row).toHaveAttribute("aria-expanded", "false");
  expect(within(row).getByText("上次执行失败")).toBeVisible();
  expect(reads.some(path => path.endsWith("/runs"))).toBe(false);
  expect(attempts).toEqual([]);
});

it.each(["retired", "handoff", "missing", "other"])("原私聊 %s 不可写，仍可查历史，另选目标须重新新建", async direct_chat_id => {
  const target = { kind: "direct_chat", direct_chat_id, bot_id: "lin", content: "原私聊正文" };
  const { attempts } = mount(path => {
    if (path === base) return page([{ ...plan, target, state: "paused" }]);
    if (path.endsWith("/runs")) return page([{ ...run, direct_chat_id, state: "failed", reason: "历史原因" }]);
    return directory(path);
  });
  fireEvent.click(await findButton(plan.title));
  await screen.findByText("历史原因");
  expect(button("立即执行")).toBeDisabled();
  expect(button("恢复")).toBeDisabled();
  click("立即执行");
  click("恢复");
  click("重新选择目标");
  expect(screen.getByLabelText("执行 Bot")).toHaveValue("");
  expect(screen.getByLabelText("私聊消息")).toHaveValue("");
  expect(button("创建计划")).toBeDisabled();
  expect(attempts.filter(item => !item.path.endsWith("/preview"))).toEqual([]);
});

it.each(["archived", "left", "reassigned", "missing"])("执行目标 %s 阻止立即执行，仍可暂停、停用和查看原消息", async reason => {
  const target = reason === "reassigned" ?
    { ...channelPlan.target, kind: "subarea", task_id: area.id, assignment_id: "previous" } : channelPlan.target;
  const { attempts } = mount(path => {
    if (path === base) return page([{ ...channelPlan, target }]);
    if (reason === "missing" && path.endsWith("/channels/c")) return Response.json({ error: { code: "not_found", message: "频道不可用" } }, { status: 404 });
    if (reason === "archived" && path.endsWith("/channels/c")) return Response.json({ ...channel, archived_at: stamp });
    if (reason === "left" && path.endsWith("/members")) return page([{ ...reviewer, status: "left" }]);
    return directory(path);
  });
  fireEvent.click(await findButton(plan.title));
  await screen.findByText(/先暂停原计划/);
  expect(button("立即执行")).toBeDisabled();
  expect(button("暂停")).toBeEnabled();
  expect(button("停用")).toBeEnabled();
  click("立即执行");
  fireEvent.click(screen.getByText("查看计划消息"));
  expect(screen.getByText("核查总数")).toBeVisible();
  expect(attempts).toEqual([]);
});

it("同名同角色的收件人可区分，详情不显示内部标识", async () => {
  const { attempts } = mount(path => {
    if (path === base) return page([channelPlan]);
    if (path.endsWith("/members")) return page([{ ...reviewer, id: "otherInternalId" }, reviewer]);
    return directory(path);
  });
  fireEvent.click(await findButton(plan.title));
  await screen.findByText("收件人「白露 协作（第 2 位）」");
  expect(screen.queryByText(/reviewer|otherInternalId/)).toBeNull();
  expect(attempts).toEqual([]);
});

it("自动化刷新确认失权后移除旧计划和历史内容，恢复权限后仍能查看", async () => {
  let denied = false;
  const { attempts } = mount(path => {
    if (denied) return Response.json({ error: { code: "forbidden", message: "计划需要访问权限" } }, { status: 403 });
    if (path === base) return page([plan]);
    if (path.endsWith("/runs")) return page([run]);
    return page([]);
  });
  fireEvent.click(await findButton(plan.title));
  await findButton("查看回复");
  fireEvent.click(screen.getByText("查看计划消息"));
  expect(screen.getByText("核对星河项目的每列总数")).toBeVisible();
  denied = true;
  fireEvent(window, new Event("focus"));
  await findButton("重新读取计划");
  expect(screen.queryByText(plan.title)).toBeNull();
  expect(screen.queryByRole("button", { name: "新建计划" })).toBeNull();
  expect(screen.queryByText("核对星河项目的每列总数")).toBeNull();
  expect(screen.queryByRole("button", { name: "查看回复" })).toBeNull();
  expect(screen.queryByText("暂无定时工作")).toBeNull();
  denied = false;
  click("重新读取计划");
  expect(await findButton("查看回复")).toBeVisible();
  expect(attempts).toEqual([]);
});

it("历史查询失权不显示缓存结果，执行状态未知时不宣称正在执行", async () => {
  let denied = false;
  const { attempts } = mount(path => {
    if (path === base) return page([{ ...plan, active_run_id: run.id, last_run_state: "unknown" }]);
    if (path.endsWith("/runs")) return denied ?
      Response.json({ error: { code: "forbidden", message: "记录需要访问权限" } }, { status: 403 }) :
      page([{ ...run, state: "unknown" }]);
    return page([]);
  });
  const row = await findButton(plan.title);
  expect(row).toHaveTextContent("结果待核对");
  expect(row).not.toHaveTextContent("执行中");
  fireEvent.click(row);
  await findButton("查看私聊");
  denied = true;
  fireEvent(window, new Event("focus"));
  await screen.findByText("记录需要访问权限");
  expect(screen.queryByRole("button", { name: "查看私聊" })).toBeNull();
  expect(button("立即执行")).toBeDisabled();
  expect(attempts).toEqual([]);
});

it("执行历史先读到进行中，列表随后确认已完成时复查同一记录，不重新执行", async () => {
  let reads = 0;
  const { attempts } = mount(path => {
    if (path === base) return page([{ ...plan, last_run_state: "succeeded" }]);
    if (path.endsWith("/runs")) return ++reads === 1 ? page([{ ...run, state: "running", message_id: undefined }]) : page([run]);
    return page([]);
  });
  fireEvent.click(await findButton(plan.title));
  expect(await findButton("查看回复")).toBeVisible();
  expect(button("立即执行")).toBeEnabled();
  expect(attempts).toEqual([]);
});
