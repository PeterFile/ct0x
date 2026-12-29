import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { MemberIdentities } from "../../Avatar";
import { pendingWrites } from "../../api/client";
import type { Bot, Member } from "../../api/types";
import { accountDriver } from "../../test/accountDriver";
import { stubDialogMethods } from "../../test/dialog";
import { Members } from "./People";

stubDialogMethods();

const path = "/api/v1/projects/p/channels/c";
const created_at = "2026-12-26T01:00:00Z";
const bot: Bot = { id: "bot", name: "复核", role: "核对资料", provider_id: "test", model: "default-model",
  thinking_level: "high", workspace_id: "ws", avatar: { shape: "star", tint: "blue" }, created_at, updated_at: created_at };
const member: Member = { id: "member", project_id: "p", channel_id: "c", bot_id: bot.id, bot_overrides: {}, name: bot.name,
  avatar: bot.avatar, provider_id: bot.provider_id, role: bot.role, model: bot.model, status: "active", join_kind: "manual", created_at };
const providers = [accountDriver("test", "本地测试")];
const click = (name: string | RegExp) => fireEvent.click(screen.getByRole("button", { name }));
const toggle = (name: string) => fireEvent.click(screen.getByRole("switch", { name }));
const choose = () => {
  click("添加 Bot");
  fireEvent.click(screen.getByRole("menuitem", { name: "选用已有 Bot" }));
};

function open(members: Member[]) {
  const saved = vi.fn();
  render(<MemberIdentities members={members}>
    <Members path={path} members={members} providers={providers} profiles={[]} onMutation={saved} onMention={vi.fn()} />
  </MemberIdentities>);
  return saved;
}

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
});

it("频道按需读取 Bot，禁止重复加入，允许离席 Bot 重入并显式使用运行器默认模型", async () => {
  const writes: unknown[] = [];
  const fetcher = vi.fn(async (url: string, init: RequestInit) => {
    if (url.startsWith("/api/v1/bots?")) return Response.json({ items: [bot, { ...bot, id: "other", name: "在席" }] });
    const input = JSON.parse(String(init.body));
    writes.push([init.method, url, input]);
    return Response.json({ ...member, ...input, id: "new", model: undefined, thinking_level: undefined,
      bot_overrides: { model: { provider_id: "test" } } });
  });
  vi.stubGlobal("fetch", fetcher);
  const saved = open([{ ...member, status: "left" }, { ...member, id: "other-member", name: "在席", bot_id: "other" }]);
  expect(fetcher).not.toHaveBeenCalled();
  choose();
  expect(await screen.findByRole("button", { name: "在席" })).toBeDisabled();
  click("复核");
  expect(screen.getByRole("switch", { name: "覆盖角色" })).not.toBeChecked();
  expect(within(screen.getByRole("dialog", { name: "将 Bot 加入频道" })).getByText("核对资料")).toBeVisible();
  toggle("覆盖模型");
  click(/^选择 Agent/);
  click(/^沿用 Agent 默认模型/);
  click("应用选择");
  toggle("覆盖模型");
  toggle("覆盖模型");
  expect(screen.getByRole("button", { name: /选择 Agent.*默认模型/ })).toBeVisible();
  click("加入频道");
  await waitFor(() => expect(saved).toHaveBeenCalledOnce());
  expect(writes).toEqual([["POST", path + "/members", {
    bot_id: "bot", bot_overrides: { model: { provider_id: "test", model: "", thinking_level: "" } },
  }]]);
  expect(screen.getByRole("button", { name: "添加 Bot" })).toHaveFocus();
});

it.each(["覆盖角色", "覆盖模型"])("只切换「%s」也会拦截离开，放弃后恢复继承", async name => {
  const request = vi.fn(async (_url: string, _init?: RequestInit) => Response.json({ items: [bot] }));
  vi.stubGlobal("fetch", request);
  open([]);
  choose();
  fireEvent.click(await screen.findByRole("button", { name: "复核" }));
  expect(screen.getByRole("switch", { name: "覆盖角色" })).toHaveFocus();
  const control = screen.getByRole("switch", { name });
  fireEvent.click(screen.getByText(name));
  expect(control).toBeChecked();
  expect(screen.getByText("未保存")).toBeVisible();
  click("返回 Bot 列表");
  expect(screen.getByRole("button", { name: "继续编辑" })).toHaveFocus();
  expect(control).toBeDisabled();
  click("继续编辑");
  expect(control).toBeEnabled();
  expect(control).toBeChecked();
  click("返回 Bot 列表");
  click("放弃修改");
  expect(screen.getByRole("searchbox", { name: "搜索 Bot" })).toHaveFocus();
  click("复核");
  expect(screen.getByRole("switch", { name })).not.toBeChecked();
  expect(screen.queryByText("未保存")).toBeNull();
  expect(request.mock.calls.some(([, init]) => init?.method === "POST")).toBe(false);
});

it("Bot 配置保留遮罩和输入法保护，模型取消只返回配置，保存中不能退回或重复加入", async () => {
  let complete!: (value: Response) => void;
  const write = vi.fn(() => new Promise<Response>(resolve => { complete = resolve; }));
  vi.stubGlobal("fetch", async (url: string) => url.startsWith("/api/v1/bots?") ? Response.json({ items: [bot] }) : write());
  const saved = open([]);
  choose();
  fireEvent.click(await screen.findByRole("button", { name: "复核" }));
  const dialog = screen.getByRole("dialog", { name: "将 Bot 加入频道" });
  fireEvent.pointerDown(dialog);
  fireEvent.click(dialog, { detail: 1 });
  toggle("覆盖模型");
  const trigger = screen.getByRole("button", { name: /^选择 Agent/ });
  fireEvent.click(trigger);
  const picker = screen.getByRole("dialog", { name: "选择 Agent 和模型" });
  expect(dialog).toBeVisible();
  expect(dialog).toContainElement(picker);
  expect(document.querySelectorAll("dialog[open]")).toHaveLength(1);
  const search = screen.getByRole("searchbox");
  fireEvent.compositionStart(search);
  expect(fireEvent.keyDown(search, { key: "Escape" })).toBe(false);
  expect(picker).toBeInTheDocument();
  await waitFor(() => expect(search).toHaveFocus());
  fireEvent.compositionEnd(search);
  fireEvent.keyDown(search, { key: "Escape" });
  expect(trigger).toHaveFocus();
  expect(screen.queryByRole("button", { name: "继续编辑" })).toBeNull();
  toggle("覆盖模型");
  click("加入频道");
  const submit = screen.getByRole("button", { name: "正在保存…" });
  fireEvent(dialog, new Event("cancel", { cancelable: true }));
  expect(screen.getByRole("button", { name: "关闭" })).toBeDisabled();
  fireEvent.submit(submit.closest("form")!);
  expect(write).toHaveBeenCalledOnce();
  complete(Response.json(member));
  await waitFor(() => expect(saved).toHaveBeenCalledOnce());
  expect(screen.getByRole("button", { name: "添加 Bot" })).toHaveFocus();
});

it("角色可单独覆盖，失联时保留草稿，收到错误频道回执时继续保留原请求", async () => {
  let ok = false;
  const writes: RequestInit[] = [];
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    if (url.startsWith("/api/v1/bots?")) return Response.json({ items: [bot] });
    writes.push(init);
    if (writes.length === 1) throw new TypeError();
    return Response.json({ ...member, ...JSON.parse(String(init.body)), channel_id: ok ? "c" : "wrong", role: "只校验数字" });
  });
  const saved = open([]);
  choose();
  fireEvent.click(await screen.findByRole("button", { name: "复核" }));
  toggle("覆盖角色");
  const field = screen.getByLabelText("频道角色");
  fireEvent.change(field, { target: { value: "   " } });
  click("加入频道");
  expect(field).toHaveFocus();
  expect(field).toHaveAccessibleDescription("请输入频道角色，或取消覆盖。");
  expect(field).toBeInvalid();
  expect(writes).toHaveLength(0);
  fireEvent.change(field, { target: { value: "只校验数字" } });
  expect(field).toBeValid();
  expect(field).not.toHaveAccessibleDescription();
  toggle("覆盖角色");
  toggle("覆盖角色");
  const restored = screen.getByLabelText("频道角色");
  expect(restored).toHaveValue("只校验数字");
  click("返回 Bot 列表");
  click("继续编辑");
  expect(restored).toHaveValue("只校验数字");
  click("加入频道");
  await screen.findByRole("button", { name: "原样重试" });
  expect(restored).toBeDisabled();
  expect(screen.getByRole("switch", { name: "覆盖角色" })).toBeDisabled();
  expect(screen.getByRole("switch", { name: "覆盖模型" })).toBeDisabled();
  expect(JSON.parse(String(writes[0].body))).toEqual({ bot_id: bot.id, bot_overrides: { role: "只校验数字" } });
  click("原样重试");
  expect(await screen.findByText(/频道配置回执与原请求不符/)).toBeVisible();
  expect(pendingWrites()).toHaveLength(1);
  ok = true;
  click("原样重试");
  await waitFor(() => expect(saved).toHaveBeenCalledOnce());
  expect(writes).toHaveLength(3);
  expect(new Set(writes.map(init => new Headers(init.headers).get("Idempotency-Key"))).size).toBe(1);
  expect(pendingWrites()).toHaveLength(0);
});

it("编辑频道配置时读取 Bot 默认值，可重试并独立恢复角色和模型继承", async () => {
  const writes: unknown[] = [];
  let failed = true;
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    if (url === "/api/v1/bots/bot") {
      if (failed) return Response.json({ error: { message: "暂不可用" } }, { status: 503 });
      return Response.json(bot);
    }
    writes.push([init.method, url, JSON.parse(String(init.body))]);
    return Response.json(member);
  });
  const saved = open([{ ...member, role: "单独复核", model: "custom",
    bot_overrides: { role: "单独复核", model: { provider_id: "test", model: "custom" } } }]);
  click("设置 复核 的 Agent");
  expect(await screen.findByRole("alert")).toHaveTextContent("暂不可用");
  expect(screen.queryByRole("button", { name: "保存频道配置" })).toBeNull();
  failed = false;
  click("重新读取 Bot");
  expect(await screen.findByLabelText("频道角色")).toHaveValue("单独复核");
  const role = screen.getByRole<HTMLTextAreaElement>("textbox", { name: "频道角色" });
  expect(screen.queryByText("未保存")).toBeNull();
  fireEvent.change(role, { target: { value: "逐行核对\n保留换行" } });
  expect(screen.getByText("未保存")).toBeVisible();
  expect(new FormData(role.form!).getAll("role")).toEqual(["逐行核对\n保留换行"]);
  click("关闭");
  expect(role).toBeDisabled();
  expect(screen.getByRole("button", { name: "继续编辑" })).toHaveFocus();
  click("继续编辑");
  expect(role).toHaveValue("逐行核对\n保留换行");
  expect(screen.getByRole("button", { name: /选择 Agent.*custom/ })).toBeVisible();
  expect(screen.queryByLabelText("名称")).toBeNull();
  expect(screen.queryByRole("button", { name: "选择头像" })).toBeNull();
  toggle("覆盖角色");
  expect(screen.getByText("核对资料")).toBeVisible();
  expect(screen.getByRole("switch", { name: "覆盖模型" })).toBeChecked();
  toggle("覆盖模型");
  expect(screen.getByText(/本地测试 default-model 高/)).toBeVisible();
  click("保存频道配置");
  await waitFor(() => expect(saved).toHaveBeenCalledOnce());
  expect(writes).toEqual([["PATCH", path + "/members/member", { bot_id: bot.id, bot_overrides: {} }]]);
});

it("未覆盖的 Bot 跟随默认值，频道选择的账号不随模型开关丢失", async () => {
  const writes: unknown[] = [];
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    if (url.startsWith("/api/v1/bots?")) return Response.json({ items: [bot] });
    if (url === "/api/v1/me/accounts") return Response.json([
      { id: "local", provider_id: "test", label: "频道专用", auth_revision: 3, auth_present: true },
    ]);
    writes.push(JSON.parse(String(init.body)));
    return Response.json(member);
  });
  const saved = open([]);
  choose();
  fireEvent.click(await screen.findByRole("button", { name: "复核" }));
  click("选择账号");
  fireEvent.change(await screen.findByRole("combobox", { name: "执行账号" }), { target: { value: "local" } });
  toggle("覆盖模型");
  toggle("覆盖模型");
  expect(screen.getByRole("combobox", { name: "执行账号" })).toHaveValue("local");
  click("加入频道");
  await waitFor(() => expect(saved).toHaveBeenCalledOnce());
  expect(writes).toEqual([{ bot_id: "bot", bot_overrides: {}, account_policy: { account_id: "local", auth_revision: 3 } }]);
});
