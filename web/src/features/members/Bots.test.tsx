import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { pendingWrites, request } from "../../api/client";
import type { AgentProfile, Bot } from "../../api/types";
import { accountDriver } from "../../test/accountDriver";
import { stubDialogMethods } from "../../test/dialog";
import { BotChoices, Bots, type BotTarget } from "./Bots";

stubDialogMethods();

const path = "/api/v1/bots";
const stamp = "2026-12-26T01:00:00Z";
const bot: Bot = { id: "reviewer", workspace_id: "ws", name: "复核", role: "核对资料", provider_id: "test",
  avatar: { shape: "star", tint: "blue" }, created_at: stamp, updated_at: stamp };
const providers = [accountDriver("test", "本地测试")];
const click = (name: string | RegExp) => fireEvent.click(screen.getByRole("button", { name }));
const type = (name: string, value: string) => fireEvent.change(screen.getByRole("textbox", { name }), { target: { value } });
const page = (items: unknown[], next_cursor = "") => Response.json({ items, next_cursor });

function open(target: BotTarget, drivers = providers) {
  const save = vi.fn();
  const close = vi.fn();
  const view = (revision: number) => <Bots target={target} providers={drivers} revision={revision}
    templateRevision={revision} onMutation={save} close={close} />;
  const { rerender, unmount } = render(view(0));
  return { save, close, unmount, refresh: () => rerender(view(1)) };
}

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
});

it("空白 Bot 直接打开表单，不重复加载名录或模板", () => {
  const read = vi.fn();
  vi.stubGlobal("fetch", read);
  const { close } = open({ kind: "new" });
  expect(screen.getByRole("heading", { name: "新建 Bot" })).toBeVisible();
  expect(screen.getByLabelText("名称")).toHaveFocus();
  expect(screen.queryByRole("searchbox")).toBeNull();
  expect(read).not.toHaveBeenCalled();
  click("返回 Bot 列表");
  expect(close).toHaveBeenCalledOnce();
});

it("从模板创建只读取模板，退出后交回首页", async () => {
  const read = vi.fn(async (_url: string) => page([]));
  vi.stubGlobal("fetch", read);
  const { close } = open({ kind: "copy" });
  expect(screen.getByRole("heading", { level: 2, name: "从模板创建" })).toBeVisible();
  expect(screen.getByRole("searchbox", { name: "搜索模板" })).toHaveFocus();
  expect(screen.queryByRole("button", { name: "新建 Bot" })).toBeNull();
  await screen.findByText("暂无可用模板");
  expect(read).toHaveBeenCalledOnce();
  expect(read.mock.calls[0][0]).toMatch(/^\/api\/v1\/agent-profiles\?/);
  click("返回 Bot 列表");
  expect(close).toHaveBeenCalledOnce();
});

it.each(["edit", "documents"] as const)("目标 Bot 不可用时不显示其他 Bot 或空白表单，允许返回，目标=%s", async kind => {
  vi.stubGlobal("fetch", async () => page([bot]));
  const { close } = open({ kind, id: "missing" });
  expect(await screen.findByRole("alert")).toHaveTextContent("未找到此 Bot");
  expect(screen.queryByLabelText("名称")).toBeNull();
  expect(screen.queryByRole("region", { name: "Bot 文档" })).toBeNull();
  click("返回 Bot 列表");
  expect(close).toHaveBeenCalledOnce();
});

it.each([
  [false, " Bot", "暂无可选 Bot，请先在侧栏的「Bot」中创建。"],
  [true, "模板", "暂无可用模板"],
] as const)("选择器区分加载、重试和无匹配，重试不会提交所在表单，模板=%s", (template, label, empty) => {
  const submit = vi.fn();
  const retry = vi.fn();
  const view = (loading: boolean, error?: string) => <form onSubmit={submit}>
    <BotChoices template={template} items={[]} providers={providers} loading={loading} error={error}
      retry={retry} onChoose={vi.fn()} />
  </form>;
  const { rerender } = render(view(true, "服务忙"));
  expect(screen.getByRole("status")).toHaveTextContent("正在读取" + label + "…");
  expect(screen.queryByRole("alert")).toBeNull();
  expect(screen.queryByText(empty)).toBeNull();
  rerender(view(false, "服务忙"));
  const button = within(screen.getByRole("alert")).getByRole("button", { name: "重新读取" + label });
  expect(screen.queryByRole("status")).toBeNull();
  expect(button).toHaveAccessibleDescription(label.trim() + "读取失败，服务忙");
  fireEvent.click(button);
  expect(retry).toHaveBeenCalledOnce();
  expect(submit).not.toHaveBeenCalled();
  rerender(view(false));
  expect(screen.getByRole("status")).toHaveTextContent(empty);
  const search = screen.getByRole("searchbox", { name: "搜索" + label });
  fireEvent.change(search, { target: { value: "无匹配" } });
  expect(screen.getByRole("status")).toHaveTextContent("没有匹配的" + label);
  expect(screen.queryByText(empty)).toBeNull();
});

it("重试时焦点留在模板结果区，主动移开后响应不抢焦点", async () => {
  let finish!: (response: Response) => void;
  const delayed = new Promise<Response>(resolve => { finish = resolve; });
  const read = vi.fn()
    .mockResolvedValueOnce(Response.json({ error: { message: "服务忙" } }, { status: 503 }))
    .mockReturnValueOnce(delayed);
  vi.stubGlobal("fetch", read);
  open({ kind: "copy" });
  const button = await screen.findByRole("button", { name: "重新读取模板" });
  button.focus();
  fireEvent.click(button);
  const results = screen.getByRole("group", { name: "模板选择结果" });
  expect(results).toHaveFocus();
  expect(within(results).getByRole("status")).toHaveTextContent("正在读取");
  const outside = document.createElement("button");
  document.body.append(outside);
  outside.focus();
  finish(page([bot]));
  await screen.findByRole("button", { name: bot.name });
  expect(outside).toHaveFocus();
  outside.remove();
  expect(read).toHaveBeenCalledTimes(2);
});

it("模板重试成功后连续确认不会误选，按 Escape 返回 Bot 列表", async () => {
  const templates = vi.fn()
    .mockResolvedValueOnce(Response.json({ error: { message: "服务忙" } }, { status: 503 }))
    .mockResolvedValueOnce(page([bot]));
  vi.stubGlobal("fetch", templates);
  const { close } = open({ kind: "copy" });
  const retry = await screen.findByRole("button", { name: "重新读取模板" });
  retry.focus();
  fireEvent.click(retry);
  await screen.findByRole("button", { name: bot.name });
  const results = screen.getByRole("group", { name: "模板选择结果" });
  expect(results).toHaveFocus();
  fireEvent.keyDown(results, { key: "Enter", repeat: true });
  expect(screen.getByRole("button", { name: bot.name })).toBeVisible();
  expect(fireEvent.keyDown(results, { key: "Escape" })).toBe(false);
  expect(close).toHaveBeenCalledOnce();
});

it("空白创建 Bot 时校验必填项，工作区头像与技能随资料保存，重试沿用原请求", async () => {
  const calls: RequestInit[] = [];
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    if (url.startsWith(path + "?")) return page([]);
    if (url !== path || init.method !== "POST") throw Error("意外写入");
    calls.push(init);
    if (calls.length === 1) throw new TypeError();
    return Response.json({ ...bot, ...JSON.parse(String(init.body)), primary_chat_id: "new-chat" });
  });
  const { save, close } = open({ kind: "new" });
  click("创建 Bot");
  expect(screen.getByLabelText("名称")).toHaveFocus();
  expect(screen.getAllByRole("alert")).toHaveLength(3);
  type("名称", " 复核 ");
  expect(screen.getByLabelText("公开职责")).toHaveAccessibleDescription(/其他 Bot 可按公开职责分工/);
  type("公开职责", " 复核报告 ");
  type("角色", " 核对资料 ");
  type("技能", "sql， review");
  fireEvent.click(screen.getByRole("radio", { name: "星星" }));
  fireEvent.click(screen.getByRole("radio", { name: "蓝色" }));
  click(/^选择 Agent/);
  click("本地测试");
  click("应用选择");
  expect(screen.queryByRole("button", { name: /选择账号/ })).toBeNull();
  click("创建 Bot");
  await screen.findByText("原样重试");
  expect(screen.getByLabelText("角色")).toBeDisabled();
  expect(pendingWrites()).toHaveLength(1);
  expect(save).not.toHaveBeenCalled();
  click("原样重试");
  await waitFor(() => expect(save).toHaveBeenCalledOnce());
  expect(calls).toHaveLength(2);
  const keys = calls.map(call => new Headers(call.headers).get("Idempotency-Key"));
  expect(keys[0]).toBeTruthy();
  expect(keys[0]).toEqual(keys[1]);
  expect(calls[0].body).toEqual(calls[1].body);
  expect(JSON.parse(String(calls[0].body))).toEqual({ name: "复核", role: "核对资料", public_role: "复核报告", provider_id: "test",
    avatar: bot.avatar, skills: ["sql", "review"], model: "", thinking_level: "", greeting_locale: "zh-CN" });
  expect(pendingWrites()).toHaveLength(0);
  expect(localStorage.getItem("aw:v1:avatar:reviewer")).toBeNull();
  expect(save).toHaveBeenCalledWith("new-chat");
  expect(close).not.toHaveBeenCalled();
});

it("新建 Bot 可沿用 Pi 当前默认模型并单独指定思考等级", async () => {
  const post = vi.fn(async (_url: string, init: RequestInit) =>
    Response.json({ ...bot, ...JSON.parse(String(init.body)), primary_chat_id: "new-chat" }));
  vi.stubGlobal("fetch", post);
  const { save } = open({ kind: "new" }, [{
    ...accountDriver("pi", "Pi"), connection: { resolved_model: { provider: "magpie", model: "mac/group/deepseek" } },
    models: [{ id: "other", thinking_levels: ["medium"] }, { id: "magpie/mac/group/deepseek", thinking_levels: ["low", "high", "max"] }],
  }]);
  type("名称", bot.name);
  type("角色", bot.role);
  click(/^选择 Agent/);
  click(/^沿用 Agent 默认模型.*deepseek$/);
  expect(screen.queryByRole("button", { name: "中" })).toBeNull();
  click("最高");
  click("应用选择");
  click("创建 Bot");
  await waitFor(() => expect(save).toHaveBeenCalledWith("new-chat"));
  const [url, init] = post.mock.calls[0];
  expect([url, init.method]).toEqual([path, "POST"]);
  expect(JSON.parse(String(init.body))).toMatchObject({ provider_id: "pi", model: "", thinking_level: "max" });
});

it.each([
  { models: [{ id: "a", is_default: true, is_hidden: true, thinking_levels: ["high"] }] },
  { models: [{ id: "a", is_default: true, thinking_levels: ["high"] }, { id: "b", is_default: true }] },
  { models: [{ id: "a", is_default: true, thinking_levels: ["high"] }], connection: { resolved_model: { provider: "vendor", model: "b" } } },
])("无法确认可见默认模型时不提供默认思考等级 %j", status => {
  open({ kind: "new" }, [{ ...providers[0], ...status }]);
  click(/^选择 Agent/);
  click(/^沿用 Agent 默认模型/);
  expect(screen.queryByRole("group", { name: "推理级别" })).toBeNull();
});

it("从模板新建 Bot 支持清空默认模型和技能，不带入账号、工具或旧成员引用", async () => {
  const source: AgentProfile = { id: "s1", workspace_id: "ws", created_at: stamp, updated_at: stamp,
    role: bot.role, provider_id: "test", name: "预设复核", model: "model-a", thinking_level: "high",
    skills: ["sql"], tools: ["create_task"], account_policy: { account_id: "account", auth_revision: 7 } };
  const writes: unknown[] = [];
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    if (url.includes("/agent-profiles")) return page([{ ...source, name: "已归档", id: "s0", archived_at: stamp }, source]);
    if (url.startsWith(path + "?")) return page([]);
    const body = JSON.parse(String(init.body));
    writes.push(body);
    return Response.json({ ...bot, ...body, primary_chat_id: "copy-chat" });
  });
  const { save } = open({ kind: "copy" });
  fireEvent.click(await screen.findByRole("button", { name: "预设复核" }));
  expect(screen.getByLabelText("名称")).toHaveValue("预设复核");
  expect(screen.getByRole("button", { name: "移除 sql" })).toBeVisible();
  expect(screen.getByLabelText("技能")).toHaveValue("");
  expect(screen.queryByRole("button", { name: /账号/ })).toBeNull();
  click("移除 sql");
  expect(screen.getByLabelText("技能")).toHaveFocus();
  expect(screen.getByText("未保存")).toBeVisible();
  click(/^选择 Agent/);
  click(/^沿用 Agent 默认模型/);
  click("应用选择");
  click("创建 Bot");
  await waitFor(() => expect(save).toHaveBeenCalledOnce());
  expect(save).toHaveBeenCalledWith("copy-chat");
  expect(writes).toEqual([{ name: "预设复核", role: bot.role, provider_id: "test", template_profile_id: "s1", greeting_locale: "zh-CN",
    avatar: expect.objectContaining({ shape: expect.any(String), tint: expect.any(String) }),
    model: "", thinking_level: "", skills: [] }]);
});

it("创建 Bot 的回执缺少主私聊时保留原请求", async () => {
  vi.stubGlobal("fetch", async () => Response.json(bot));
  const body = { name: bot.name, role: bot.role, provider_id: bot.provider_id, greeting_locale: "en-US" };
  await expect(request(path, { method: "POST", body })).rejects.toThrow("回执与原请求不符");
  expect(pendingWrites()[0].body).toEqual(body);
});

it("清空公开职责不会改动私有角色，旧职责的回执保留待确认", async () => {
  const original = { ...bot, public_role: "整理月报" };
  vi.stubGlobal("fetch", async (url: string) => url.startsWith(path + "?") ? page([original]) : Response.json(original));
  const { save } = open({ kind: "edit", id: bot.id });
  expect(await screen.findByLabelText("公开职责")).toHaveValue("整理月报");
  type("公开职责", "");
  click("保存更改");
  expect(await screen.findByRole("alert")).toHaveTextContent("回执与原请求不符");
  expect(pendingWrites()[0].body).toMatchObject({ public_role: "", role: bot.role });
  expect(save).not.toHaveBeenCalled();
});

it("读取失败后可重试、翻页查找并编辑 Bot，拒绝错误回执，原请求保留到确认", async () => {
  let failed = true;
  let mismatch = true;
  const methods: string[] = [];
  const original = { ...bot, template_profile_id: "s1", tools: ["read_history"] };
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    if (url.startsWith(path + "?")) {
      if (failed) return Response.json({ error: { message: "服务忙" } }, { status: 503 });
      return url.includes("before=more") ? page([original]) : page([{ ...bot, name: "开发", role: "编写代码", id: "developer" }], "more");
    }
    methods.push(init.method + " " + url);
    return Response.json({ ...original, ...JSON.parse(String(init.body)), id: mismatch ? "wrong" : bot.id });
  });
  const { save, close } = open({ kind: "edit", id: bot.id });
  expect(await screen.findByRole("alert")).toHaveTextContent("服务忙");
  expect(screen.queryByText("暂无 Bot")).toBeNull();
  failed = false;
  click("重新读取 Bot");
  expect(await screen.findByLabelText("名称")).toHaveValue(bot.name);
  expect(screen.getByRole("img", { name: "预览 蓝色星星" })).toBeVisible();
  fireEvent.click(screen.getByRole("radio", { name: "南瓜" }));
  expect(screen.getByRole("radio", { name: "橙色" })).toBeChecked();
  expect(screen.getByRole("radio", { name: "橙色" })).toBeDisabled();
  fireEvent.keyDown(screen.getByRole("radio", { name: "南瓜" }), { key: "Escape" });
  expect(screen.getByRole("button", { name: "继续编辑" })).toHaveFocus();
  click("继续编辑");
  expect(close).not.toHaveBeenCalled();
  expect(screen.getByText("未保存")).toBeVisible();
  click("保存更改");
  expect(await screen.findByRole("alert")).toHaveTextContent("回执与原请求不符");
  expect(save).not.toHaveBeenCalled();
  const [write] = pendingWrites();
  expect(write.body).toEqual({ name: bot.name, role: bot.role, provider_id: "test", avatar: { shape: "pumpkin", tint: "orange" },
    model: "", thinking_level: "", skills: [] });
  await expect(request(write.path, write)).rejects.toThrow("回执与原请求不符");
  expect(pendingWrites()).toHaveLength(1);
  mismatch = false;
  click("原样重试");
  await waitFor(() => expect(save).toHaveBeenCalledOnce());
  expect(methods).toEqual(Array(3).fill("PUT " + path + "/reviewer"));
});

it("新建过程中模板被归档时保留输入并阻止按过期模板提交", async () => {
  const template = { id: "source", name: "复核模板", role: "验收", provider_id: "test", updated_at: stamp };
  let archived = false;
  const writes: unknown[] = [];
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    if (init.method !== "GET") writes.push(init);
    return page(url.includes("/agent-profiles") && !archived ? [template] : []);
  });
  const { close, refresh } = open({ kind: "copy" });
  fireEvent.click(await screen.findByRole("button", { name: "复核模板" }));
  type("名称", "复核二组");
  archived = true;
  refresh();
  expect(await screen.findByRole("alert")).toHaveTextContent("模板已变更或不可用");
  expect(screen.getByLabelText("名称")).toHaveValue("复核二组");
  expect(screen.getByRole("button", { name: "创建 Bot" })).toBeDisabled();
  click("返回 Bot 列表");
  click("放弃修改");
  expect(close).toHaveBeenCalledOnce();
  expect(writes).toEqual([]);
});

it("重名冲突后保留草稿，修改名称后可重新提交", async () => {
  const writes: string[] = [];
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    if (url.startsWith(path + "?")) return page([bot]);
    const body = JSON.parse(String(init.body));
    writes.push(body.name);
    if (writes.length === 1) {
      return Response.json({ error: { code: "conflict", message: "工作区已有同名 Bot，请换一个名称" } }, { status: 409 });
    }
    return Response.json({ ...bot, ...body });
  });
  const { save } = open({ kind: "edit", id: bot.id });
  await screen.findByLabelText("名称");
  type("名称", "复核二组");
  type("角色", "补充来源");
  click("保存更改");
  expect(await screen.findByRole("alert")).toHaveTextContent("同名 Bot");
  expect(screen.getByLabelText("角色")).toHaveValue("补充来源");
  expect(pendingWrites()).toHaveLength(0);
  type("名称", "复核三组");
  click("保存更改");
  await waitFor(() => expect(save).toHaveBeenCalledOnce());
  expect(writes).toEqual(["复核二组", "复核三组"]);
});

it("远端更新后保留编辑快照与本地草稿，阻止提交旧资料", async () => {
  let record = bot;
  const writes: string[] = [];
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    if (init.method !== "GET") writes.push(url);
    return page([record]);
  });
  const { refresh } = open({ kind: "edit", id: bot.id });
  expect(await screen.findByLabelText("名称")).toHaveValue(bot.name);
  type("名称", "新名称");
  record = { ...bot, role: "远端角色", updated_at: "2026-12-27T01:00:00Z" };
  refresh();
  expect(screen.getByRole("button", { name: "保存更改" })).toBeDisabled();
  expect(await screen.findByRole("alert")).toHaveTextContent("Bot 已变更或不可用");
  expect(screen.getByLabelText("名称")).toHaveValue("新名称");
  expect(screen.getByLabelText("角色")).toHaveValue(bot.role);
  expect(screen.getByRole("button", { name: "保存更改" })).toBeDisabled();
  expect(writes).toEqual([]);
});

it("按目标打开编辑和记忆审核页，不把已编辑内容写入链接", async () => {
  const reads: string[] = [];
  const writes: string[] = [];
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    if (init.method !== "GET") writes.push(url);
    reads.push(url);
    if (url.startsWith(path + "?")) return page([bot]);
    if (url === path + "/" + bot.id + "/memory") return Response.json({ bot_id: bot.id, revision: "v1", items: [] });
    if (url.includes("/candidates?")) return Response.json({ items: [], pending_count: 0 });
    return page([]);
  });
  history.replaceState(null, "", "/#aw?page=bots&bot=reviewer&q=review");
  try {
    const current = open({ kind: "edit", id: bot.id });
    expect(await screen.findByLabelText("名称")).toHaveValue(bot.name);
    type("名称", "私密草稿");
    expect(decodeURIComponent(location.hash)).not.toContain("私密草稿");
    click("返回 Bot 列表");
    click("放弃修改");
    expect(current.close).toHaveBeenCalledOnce();
    current.unmount();
    history.replaceState(null, "", "/#aw?page=bots&bot=reviewer&doc=memory&view=approved&before=saved");
    const documents = open({ kind: "documents", id: bot.id });
    expect(await screen.findByText("暂无已批准的建议")).toBeVisible();
    expect(reads.some(url => url.includes("before=saved") && url.includes("status=approved"))).toBe(true);
    click("记忆条目");
    expect(location.hash).toContain("view=entries");
    expect(location.hash).not.toContain("before=");
    click("返回 Bot 列表");
    expect(documents.close).toHaveBeenCalledOnce();
    expect(writes).toEqual([]);
  } finally {
    history.replaceState(null, "", "/");
  }
});

it("从工作区给 Bot 选择内置和已提升技能，只绑定确认的版本，排除频道草稿和失效来源", async () => {
  const snapshot = { id: "a".repeat(64), name: "audit", description: "核对账单", source: "user", content_sha256: "1".repeat(64) };
  const builtin = { ...snapshot, id: "b".repeat(64), name: "audit-guide", source: "builtin", content_sha256: "2".repeat(64) };
  const writes: unknown[] = [];
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    if (url.startsWith(path + "?")) return page([bot]);
    if (url.startsWith("/api/v1/skills?")) return page([
      snapshot, builtin, { ...snapshot, id: "channel", channel_id: "test" }, { ...snapshot, id: "project", project_id: "p" },
      { ...snapshot, id: "retired", source_missing: true }, { ...snapshot, id: "unconfirmed", conflict: true },
      { ...snapshot, id: "draft", source: "project_draft" }, { ...snapshot, id: "native", source: "native" },
      { ...snapshot, id: "paused", access: { version: 1, disabled: true } },
      { ...snapshot, id: "uninstalled", access: { version: 1, removed: true } },
      { ...snapshot, id: "scoped", access: { version: 1, bot_ids: ["other"] } },
    ]);
    const body = JSON.parse(String(init.body));
    writes.push(body);
    return Response.json({ ...bot, ...body });
  });
  const { save } = open({ kind: "edit", id: bot.id });
  const input = await screen.findByLabelText("技能");
  fireEvent.focus(input);
  fireEvent.change(input, { target: { value: "audit" } });
  const options = await screen.findAllByRole("option");
  expect(options).toHaveLength(2);
  expect(options[0]).toHaveTextContent("audit · 工作区");
  expect(options[1]).toHaveTextContent("audit-guide · 内置");
  expect(screen.getByRole("listbox")).not.toHaveTextContent(/11111111|22222222|[a-f0-9]{64}/);
  fireEvent.click(options[0]);
  fireEvent.change(input, { target: { value: "audit-guide" } });
  fireEvent.keyDown(input, { key: "Enter" });
  expect(writes).toHaveLength(0);
  click("保存更改");
  await waitFor(() => expect(save).toHaveBeenCalledOnce());
  expect(writes).toEqual([expect.objectContaining({ skills: [snapshot.id, builtin.id] })]);
});

async function editSkills(catalog: unknown[]) {
  const writes: unknown[] = [];
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    if (url.startsWith(path + "?")) return page([bot]);
    if (url.startsWith("/api/v1/skills?")) return page(catalog);
    const body = JSON.parse(String(init.body));
    writes.push(body);
    return Response.json({ ...bot, ...body });
  });
  const { save } = open({ kind: "edit", id: bot.id });
  const input = await screen.findByLabelText("技能");
  fireEvent.focus(input);
  return { input, save, writes };
}

it("手填技能名后转到保存按钮不收起行内候选，保存名称且不自动锁定版本", async () => {
  const skill = { id: "c".repeat(64), name: "ct0x-skill-creator", source: "builtin", content_sha256: "1".repeat(64) };
  const { input, save, writes } = await editSkills([skill]);
  fireEvent.change(input, { target: { value: skill.name } });
  await screen.findByRole("option", { name: /ct0x-skill-creator/ });
  fireEvent.blur(input, { relatedTarget: screen.getByRole("button", { name: "保存更改" }) });
  expect(input).toHaveAttribute("aria-expanded", "true");
  expect(input).toHaveValue(skill.name);
  click("保存更改");
  await waitFor(() => expect(save).toHaveBeenCalledOnce());
  expect(writes).toEqual([expect.objectContaining({ skills: [skill.name] })]);
});

it.each([
  { action: "英文逗号", keys: [","], expected: "review" },
  { action: "中文逗号", keys: ["，"], expected: "review" },
  { action: "回车", keys: ["Enter"], expected: "b".repeat(64) },
  { action: "方向键后回车", keys: ["ArrowDown", "Enter"], expected: "a".repeat(64) },
  { action: "方向键后逗号", keys: ["ArrowDown", ","], expected: "a".repeat(64) },
  { action: "粘贴", keys: [], expected: "review" },
])("输入完整技能名时用 $action 区分同名后缀，保留用户选定的名称或版本", async ({ keys, expected }) => {
  const catalog = ["code-review", "data-review", "file-review", "review-db", "review-web", "review"].map((name, i) => ({
    name, source: "user", id: (name === "review" ? "b" : i ? String(i) : "a").repeat(64), content_sha256: String(i).repeat(64),
  }));
  const { input, save, writes } = await editSkills(catalog);
  fireEvent.change(input, { target: { value: "review" } });
  await screen.findByRole("option", { name: /code-review/ });
  expect(screen.getByRole("option", { selected: true })).toHaveTextContent(/^review ·/);
  fireEvent.compositionStart(input);
  fireEvent.keyDown(input, { key: "Enter" });
  expect(input).toHaveValue("review");
  fireEvent.compositionEnd(input);
  if (keys.length) {
    for (const key of keys) fireEvent.keyDown(input, { key });
  } else {
    fireEvent.paste(input, { clipboardData: { getData: () => "，" } });
  }
  expect(writes).toHaveLength(0);
  click("保存更改");
  await waitFor(() => expect(save).toHaveBeenCalledOnce());
  expect(writes).toEqual([expect.objectContaining({ skills: [expected] })]);
});

it("新建 Bot 切换来源前保护草稿，复制时创建独立身份并保留原工具限制", async () => {
  const writes: unknown[] = [];
  const original: Bot = { ...bot, primary: true, template_profile_id: "past", public_role: "检查资料",
    model: "model-a", thinking_level: "high", skills: ["sql"], tools: ["list_members"] };
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    if (url.startsWith(path + "?")) return page([original]);
    const body = JSON.parse(String(init.body));
    writes.push([url, init.method, body]);
    return Response.json({ id: "new-id", workspace_id: "ws", primary_chat_id: "copy-chat", ...body });
  });
  const { save } = open({ kind: "new" });
  expect(screen.getByRole("button", { name: "从空白开始", pressed: true })).toBeVisible();
  type("名称", "未保存的新成员");
  click("使用模板");
  expect(screen.getByRole("button", { name: "继续编辑" })).toHaveFocus();
  click("继续编辑");
  expect(screen.getByLabelText("名称")).toHaveValue("未保存的新成员");
  click("复制已有 Bot");
  click("放弃修改");
  fireEvent.click(await screen.findByRole("button", { name: original.name }));
  expect(screen.getByLabelText("名称")).toHaveValue("复核的副本");
  expect(screen.getByLabelText("公开职责")).toHaveValue("检查资料");
  expect(screen.getByLabelText("角色")).toHaveValue(bot.role);
  expect(screen.getByRole("button", { name: "移除 sql" })).toBeVisible();
  expect(writes).toEqual([]);
  type("名称", "新复核");
  click("创建 Bot");
  await waitFor(() => expect(save).toHaveBeenCalledExactlyOnceWith("copy-chat"));
  expect(writes).toEqual([[path, "POST", { name: "新复核", public_role: original.public_role, role: bot.role,
    provider_id: bot.provider_id, thinking_level: "high", model: "model-a", skills: ["sql"], tools: ["list_members"], greeting_locale: "zh-CN", avatar: bot.avatar }]]);
});

it("Bot 的模板管理保留选择器搜索和焦点，关闭前保护草稿", async () => {
  const source = { id: "template", name: "资料复核", role: "检查", provider_id: "test", updated_at: stamp };
  vi.stubGlobal("fetch", async () => page([source]));
  open({ kind: "new" });
  click("使用模板");
  await screen.findByRole("button", { name: source.name });
  const search = screen.getByRole("searchbox", { name: "搜索模板" });
  fireEvent.change(search, { target: { value: "资料" } });
  const manage = screen.getByRole("button", { name: "管理模板" });
  fireEvent.click(manage);
  const dialog = screen.getByRole("dialog", { name: "管理模板" });
  fireEvent.click(within(dialog).getByRole("button", { name: "编辑模板" }));
  type("名称", "资料新稿");
  const close = within(dialog).getByRole("button", { name: "关闭" });
  fireEvent.click(close);
  click("继续编辑");
  expect(screen.getByLabelText("名称")).toHaveValue("资料新稿");
  fireEvent.click(close);
  click("放弃修改");
  await waitFor(() => expect(manage).toHaveFocus());
  expect(search).toHaveValue("资料");
});

it("复制 Bot 的回执缺失工具限制时保留原请求，不把副本视作已创建", async () => {
  const source: Bot = { ...bot, tools: ["list_members"] };
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    if (url.startsWith(path + "?")) return page([source]);
    const body = JSON.parse(String(init.body));
    return Response.json({ ...body, id: "wrong", workspace_id: "ws", tools: [] });
  });
  const { save, close } = open({ kind: "new" });
  click("复制已有 Bot");
  fireEvent.click(await screen.findByRole("button", { name: source.name }));
  click("创建 Bot");
  expect(await screen.findByRole("alert")).toHaveTextContent("回执与原请求不符");
  expect(pendingWrites()).toMatchObject([{ method: "POST", path, body: { name: "复核的副本", tools: source.tools } }]);
  expect(save).not.toHaveBeenCalled();
  expect(close).not.toHaveBeenCalled();
});

it("不可用的绑定隐藏技术标识，保存其他内容时保留原始版本", async () => {
  const id = "e".repeat(64);
  const writes: unknown[] = [];
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    if (url.startsWith(path + "?")) return page([{ ...bot, skills: [id] }]);
    if (url.startsWith("/api/v1/skills?")) return page([{ id, name: "仅其他 Bot 可见", source: "user",
      access: { version: 2, bot_ids: ["elsewhere"] } }]);
    const body = JSON.parse(String(init.body));
    writes.push(body);
    return Response.json({ ...bot, ...body });
  });
  const { save } = open({ kind: "edit", id: bot.id });
  expect(await screen.findByRole("button", { name: "移除 已绑定版本" })).toBeVisible();
  expect(document.body).not.toHaveTextContent(id);
  type("角色", "核实摘要");
  click("保存更改");
  await waitFor(() => expect(save).toHaveBeenCalledOnce());
  expect(writes).toEqual([expect.objectContaining({ skills: [id] })]);
});
