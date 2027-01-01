import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { pendingWrites } from "../../api/client";
import type { Schedule } from "../../api/schedules";
import type { Bot, DirectChat } from "../../api/types";
import { setLocale } from "../../i18n";
import { stubDialogMethods } from "../../test/dialog";
import { BotPanel } from "./BotPanel";

stubDialogMethods();

const stamp = "2035-03-26T08:00:00Z";
const workspace = { id: "ws", name: "工作区" };
const pin = "a".repeat(64);
const bot: Bot = {
  id: "lin", workspace_id: "ws", name: "林青", role: "校对周报", provider_id: "local", skills: [pin],
  avatar: { shape: "cloud", tint: "blue" }, created_at: stamp, updated_at: stamp,
};
const chat: DirectChat = {
  id: "weekly", title: "周报", bot_id: bot.id, bot_name: bot.name, bot_avatar: bot.avatar,
  unread: 0, created_at: stamp, updated_at: stamp,
};
const plan: Schedule = {
  id: "plan", title: "晨报", rule: { kind: "daily", timezone: "Asia/Tokyo", time: "08:00" },
  target: { kind: "direct_chat", bot_id: bot.id, direct_chat_id: chat.id, content: "检查日期" },
  executor_bot_id: bot.id, state: "active", version: 2, next_at: stamp, consecutive_failures: 0,
};
const profile = "/api/v1/bots/lin";
const plans = profile + "/schedules";
const actions = "/api/v1/schedules/plan/actions";
const page = (items: unknown[]) => Response.json({ items });
const denied = () => Response.json({ error: { code: "forbidden", message: "仅所有者可访问" } }, { status: 403 });
const button = (name: string) => screen.getByRole("button", { name });
const toggle = (name: string) => screen.getByRole("switch", { name });
const tab = (name: string) => screen.getByRole("tab", { name });
const props = {
  chat, workspace, mobile: false, checking: false, choices: { chats: [chat], projects: [], refresh: vi.fn() },
  botRevision: 0, workRevision: 0, skillRevision: 0, chatRevision: 0, scopeRevision: 0, libraryVisible: true,
  onMessageJump: vi.fn(), onMemory: vi.fn(), onPlan: vi.fn(), onClose: vi.fn(),
};

function mount(handle: (path: string, init: RequestInit) => Response | undefined) {
  const reads: string[] = [];
  const writes: { path: string; body: unknown }[] = [];
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    const { pathname } = new URL(url, "http://localhost");
    if (init.method === "POST" || init.method === "PUT") writes.push({ path: pathname, body: JSON.parse(String(init.body)) });
    else reads.push(url);
    return handle(pathname, init) ?? (pathname === profile ? Response.json(bot) : page([]));
  });
  return { ...render(<BotPanel {...props} />), reads, writes };
}

afterEach(async () => {
  vi.unstubAllGlobals();
  localStorage.clear();
  await setLocale("zh-CN", false);
});

it("显示频道执行归属和两种暂停，按目标时区显示计划，展开才读最近记录", async () => {
  const channel = { ...plan, id: "channel", title: "频道摘要", state: "paused",
    target: { kind: "channel", project_id: "p", channel_id: "c", member_id: "m", content: "核对" } };
  const failed = { ...plan, id: "failed", title: "失效的一次性计划", state: "auto_paused", rule: { kind: "once", at: stamp } };
  const { reads, writes, rerender } = mount(path => path === plans ? page([plan, channel, failed]) : undefined);
  await screen.findByText("晨报");
  expect(screen.getByRole("article", { name: "晨报" })).toHaveTextContent("每天 08:00 · Asia/Tokyo");
  expect(within(screen.getByRole("article", { name: "频道摘要" })).getByText(/发送到已有频道/)).toBeVisible();
  expect(toggle("频道摘要")).not.toBeChecked();
  expect(toggle("失效的一次性计划")).toHaveAccessibleDescription("已自动暂停");
  expect(toggle("失效的一次性计划")).toBeDisabled();
  expect(reads.some(url => url.includes("/runs"))).toBe(false);
  fireEvent.click(button("晨报"));
  await screen.findByText("暂无执行记录");
  expect(reads.filter(url => url.includes("/runs"))).toEqual(["/api/v1/schedules/plan/runs?limit=20"]);
  rerender(<BotPanel {...props} checking />);
  expect(button("立即执行")).toBeDisabled();
  expect(button("编辑计划")).toBeDisabled();
  expect(toggle("晨报")).toBeDisabled();
  expect(button("新建计划")).toBeDisabled();
  expect(writes).toEqual([]);
});

it("拒绝异机工作区、其他 Bot 的计划和权限错误，读取失败可恢复", async () => {
  let allowed = false;
  let mismatch = true;
  const { rerender, writes } = mount(path => {
    if (path === profile && !allowed) return denied();
    if (path === plans) return page([mismatch ? { ...plan, executor_bot_id: "wrong" } : plan]);
  });
  await screen.findByText("仅所有者可访问");
  allowed = true;
  fireEvent.click(button("重新读取Bot 详情"));
  await screen.findByText("计划与当前 Bot 不符。");
  expect(screen.queryByText(plan.title)).toBeNull();
  mismatch = false;
  fireEvent.click(button("重新读取定时工作"));
  await screen.findByText(plan.title);
  const team = { ...workspace, team_host_id: "team" };
  rerender(<BotPanel {...props} workspace={team} />);
  expect(screen.getByText(plan.title)).toBeVisible();
  rerender(<BotPanel {...props} workspace={team} chat={{ ...chat, team_host_id: "other" }} />);
  await screen.findByText("Bot 与当前私聊不符，请重新读取。");
  expect(screen.queryByText(bot.role)).toBeNull();
  expect(screen.queryByText(plan.title)).toBeNull();
  expect(writes).toEqual([]);
});

it("权限拒绝不改变开关，执行人不符的回执进入待核对并阻止重发", async () => {
  let forbidden = true;
  const { writes } = mount(path => {
    if (path === plans) return page([plan]);
    if (path === actions) return forbidden ? denied() : Response.json({ ...plan, version: 3, state: "paused", executor_bot_id: "other" });
  });
  await screen.findByText(plan.title);
  fireEvent.click(toggle(plan.title));
  await screen.findByText(/仅所有者可访问/);
  expect(toggle(plan.title)).toBeChecked();
  forbidden = false;
  fireEvent.click(toggle(plan.title));
  await screen.findByText(/回执与原请求不符/);
  expect(toggle(plan.title)).toBeChecked();
  expect(toggle(plan.title)).toBeDisabled();
  expect(pendingWrites()).toMatchObject([{ path: actions, body: { version: 2, action: "pause" } }]);
  fireEvent.click(toggle(plan.title));
  expect(writes).toEqual(Array(2).fill({ path: actions, body: { version: 2, action: "pause" } }));
});

it("资料库按需加载，失败不复用旧数据，仅展示此私聊可用的记忆和所选版本", async () => {
  const item = { source_revision: "rev", updated_at: stamp, origin: "editor" };
  let allowed = true;
  const { reads, rerender } = mount(path => {
    if (path === profile + "/memory") return !allowed ? denied() : Response.json({ bot_id: bot.id, revision: "v1", items: [
      { ...item, id: "current", content: "私聊备注", private: true },
      { ...item, id: "old", content: "已失效", expires_at: "2021-01-01T00:00:00Z" },
      { ...item, id: "project", content: "项目限定", project_id: "other" },
      { ...item, id: "removed", content: "已撤销", revoked: true },
    ] });
    if (path === "/api/v1/skills/" + pin) return Response.json({ id: "b".repeat(64), name: "其他版本", source: "user" });
  });
  await screen.findByText("暂无定时工作");
  fireEvent.click(tab("资料库"));
  expect(reads.some(path => path.includes("/memory") || path.includes("/skills"))).toBe(false);
  fireEvent.click(screen.getByText("记忆"));
  await screen.findByText("私聊备注");
  expect(screen.queryByText(/已失效|项目限定|已撤销/)).toBeNull();
  allowed = false;
  rerender(<BotPanel {...props} botRevision={1} />);
  expect(screen.queryByText("私聊备注")).toBeNull();
  await screen.findByText("仅所有者可访问");
  fireEvent.click(screen.getByText("技能"));
  await screen.findByText("技能与绑定版本不符。");
  expect(screen.queryByText("其他版本")).toBeNull();
  await act(() => setLocale("en-US", false));
  rerender(<BotPanel {...props} botRevision={1} />);
  fireEvent.click(tab("Details"));
  await waitFor(() => expect(button("New schedule")).toBeEnabled());
  expect(screen.getByText(bot.role)).toBeVisible();
});

it("保存后复核权限范围，焦点跟随同一计划，用户已移走焦点时不抢回", async () => {
  let current = plan;
  const { rerender } = mount((path, init) => {
    if (path === plans) return page([current]);
    if (path.endsWith("/preview")) return Response.json({ times: [stamp] });
    if (path === "/api/v1/schedules/plan" && init.method === "PUT") {
      current = { ...plan, title: "每日晨报", version: plan.version + 1 };
      return Response.json(current);
    }
  });
  fireEvent.click(await screen.findByText(plan.title));
  await waitFor(() => expect(button("编辑计划")).toBeEnabled());
  fireEvent.click(button("编辑计划"));
  fireEvent.change(screen.getByLabelText("计划名称"), { target: { value: "每日晨报" } });
  await waitFor(() => expect(button("保存修改")).toBeEnabled());
  fireEvent.click(button("保存修改"));
  await waitFor(() => expect(button("每日晨报")).toHaveFocus());
  rerender(<BotPanel {...props} scopeRevision={1} />);
  expect(screen.queryByText("每日晨报")).toBeNull();
  await waitFor(() => expect(button("每日晨报")).toHaveFocus());
  rerender(<BotPanel {...props} scopeRevision={2} />);
  button("关闭详情").focus();
  await screen.findByText("每日晨报");
  expect(button("关闭详情")).toHaveFocus();
});

it("私聊收到计划更新就重读，编辑中另一页暂停后保留草稿并拦住旧版本", async () => {
  let current: Schedule[] = [];
  const { writes, rerender } = mount(path => {
    if (path === plans) return page(current);
    if (path.endsWith("/preview")) return Response.json({ times: [stamp] });
  });
  await screen.findByText("暂无定时工作");
  current = [plan];
  rerender(<BotPanel {...props} chatRevision={1} />);
  fireEvent.click(await screen.findByText(plan.title));
  await waitFor(() => expect(button("编辑计划")).toBeEnabled());
  fireEvent.click(button("编辑计划"));
  fireEvent.change(screen.getByLabelText("计划名称"), { target: { value: "修改中的本地标题" } });
  await waitFor(() => expect(button("保存修改")).toBeEnabled());
  current = [{ ...plan, version: 3, state: "paused", next_at: undefined }];
  fireEvent.focus(window);
  await screen.findByText("计划已变化，请保留草稿内容并重新打开计划。");
  expect(screen.getByLabelText("计划名称")).toHaveValue("修改中的本地标题");
  expect(button("保存修改")).toBeDisabled();
  fireEvent.click(button("保存修改"));
  expect(writes.filter(write => !write.path.endsWith("/preview"))).toEqual([]);
  rerender(<BotPanel {...props} chatRevision={1} scopeRevision={1} />);
  await waitFor(() => expect(button("编辑计划")).toBeEnabled());
  fireEvent.click(button("返回计划"));
  fireEvent.click(button("放弃草稿"));
  await waitFor(() => expect(button("编辑计划")).toHaveFocus());
});

it("文档重新核对时隐藏旧内容，拒绝当前 Bot 以外的文件", async () => {
  let updated = false;
  const { rerender } = mount(path => {
    if (!path.startsWith(profile + "/documents/")) return;
    const user = path.endsWith("/user");
    return Response.json({ kind: user ? "user" : "soul", bot_id: user ? undefined : updated ? "other" : bot.id,
      path: user ? "USER.md" : "SOUL.md", revision: "r1", origin: "disk", updated_at: stamp,
      content: user ? "工作区通用" : updated ? "其他身份" : "独立角色配置" });
  });
  fireEvent.click(await screen.findByRole("tab", { name: "资料库" }));
  fireEvent.click(screen.getByText("个人文档"));
  await screen.findByText("独立角色配置");
  updated = true;
  rerender(<BotPanel {...props} botRevision={1} />);
  expect(screen.queryByText("独立角色配置")).toBeNull();
  await screen.findByText("文档与所选文件不符，请重新读取。");
  expect(screen.queryByText("其他身份")).toBeNull();
  expect(screen.getByText("工作区通用")).toBeVisible();
});

it("项目删除后核对计划时先移除旧正文和历史，已删除计划不保留操作", async () => {
  let removed = false;
  const { rerender, writes } = mount(path => path === plans ? page(removed ? [] : [plan]) : undefined);
  fireEvent.click(await screen.findByText(plan.title));
  fireEvent.click(screen.getByText("查看计划消息"));
  await screen.findByText("检查日期");
  removed = true;
  rerender(<BotPanel {...props} scopeRevision={1} />);
  expect(screen.queryByText("检查日期")).toBeNull();
  expect(screen.queryByText("立即执行")).toBeNull();
  await screen.findByText("暂无定时工作");
  expect(writes).toEqual([]);
});

it("私聊目录暂时不可读时保留待核对计划，恢复后不自动重发", async () => {
  const { rerender, writes } = mount(path => {
    if (path.endsWith("/preview")) return Response.json({ times: [stamp] });
    if (path === "/api/v1/schedules") return Response.json({ error: { code: "unavailable", message: "无法确认" } }, { status: 503 });
  });
  await screen.findByText("暂无定时工作");
  fireEvent.click(button("新建计划"));
  fireEvent.change(screen.getByLabelText("计划名称"), { target: { value: "核对新增记录" } });
  fireEvent.change(screen.getByLabelText("私聊消息"), { target: { value: "检查近日的新稿" } });
  fireEvent.click(button("创建计划"));
  await screen.findByRole("button", { name: "重新核对提交" });
  rerender(<BotPanel {...props} error="暂时离线" />);
  expect(screen.getByLabelText("计划名称")).toHaveValue("核对新增记录");
  expect(screen.getByLabelText("私聊消息")).toHaveValue("检查近日的新稿");
  expect(button("重新核对提交")).toBeDisabled();
  expect(screen.queryByText(bot.role)).toBeNull();
  rerender(<BotPanel {...props} />);
  expect(button("重新核对提交")).toBeEnabled();
  expect(writes.filter(write => write.path === "/api/v1/schedules")).toHaveLength(1);
});

it("定时卡确认后核对私聊目录时不误报目标失效，目录确实缺失时保留提醒", async () => {
  const { rerender, writes } = mount(path => path === plans ? page([plan]) : undefined);
  await screen.findByText(plan.title);
  expect(screen.getByText(chat.title)).toBeVisible();
  rerender(<BotPanel {...props} checking choices={{ ...props.choices, chats: undefined }} />);
  expect(screen.getByText("正在读取原执行目标…")).toBeVisible();
  expect(screen.queryByText("原私聊暂不可用")).toBeNull();
  expect(toggle(plan.title)).toBeDisabled();
  rerender(<BotPanel {...props} choices={{ ...props.choices, chats: [] }} />);
  expect(screen.getByText("原私聊暂不可用")).toBeVisible();
  rerender(<BotPanel {...props} />);
  expect(screen.getByText(chat.title)).toBeVisible();
  expect(writes).toEqual([]);
});
