import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { pendingWrites, request } from "../../api/client";
import type { AgentProfile, Bot } from "../../api/types";
import { accountDriver } from "../../test/accountDriver";
import { stubDialogMethods } from "../../test/dialog";
import { BotChoices, Bots } from "./Bots";

stubDialogMethods();

const path = "/api/v1/bots";
const stamp = "2026-12-26T01:00:00Z";
const bot: Bot = { id: "reviewer", workspace_id: "ws", name: "复核", role: "核对资料", provider_id: "test",
  avatar: { shape: "star", tint: "blue" }, created_at: stamp, updated_at: stamp };
const providers = [accountDriver("test", "本地测试")];
const click = (name: string | RegExp) => fireEvent.click(screen.getByRole("button", { name }));
const type = (name: string, value: string) => fireEvent.change(screen.getByRole("textbox", { name }), { target: { value } });
const page = (items: unknown[], next_cursor = "") => Response.json({ items, next_cursor });

function open() {
  const save = vi.fn();
  render(<Bots providers={providers} revision={0} templateRevision={0} onMutation={save} />);
  return save;
}

afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
});

it("进入模板选择才读取模板，退出后恢复 Bot 搜索和创建入口的焦点", async () => {
  const templates = vi.fn(() => page([]));
  vi.stubGlobal("fetch", async (url: string) => url.startsWith(path + "?") ? page([bot]) : templates());
  open();
  expect(await screen.findByRole("group", { name: "Bot 名录" })).toBeVisible();
  await screen.findByRole("article", { name: "复核" });
  fireEvent.change(screen.getByRole("searchbox", { name: "搜索 Bot" }), { target: { value: "复核" } });
  expect(templates).not.toHaveBeenCalled();
  fireEvent.click(await screen.findByRole("button", { name: "从模板创建" }));
  expect(screen.getByRole("heading", { level: 2, name: "从模板创建" })).toBeVisible();
  expect(screen.getByRole("searchbox", { name: "搜索模板" })).toHaveFocus();
  expect(screen.queryByRole("button", { name: "新建 Bot" })).toBeNull();
  await screen.findByText("暂无可用模板");
  expect(templates).toHaveBeenCalledOnce();
  click("返回 Bot 列表");
  expect(screen.getByRole("button", { name: "从模板创建" })).toHaveFocus();
  expect(screen.getByRole("searchbox", { name: "搜索 Bot" })).toHaveValue("复核");
});

it("Bot 名录只在首次使用时提供创建引导，筛选无匹配时保留搜索焦点", async () => {
  vi.stubGlobal("fetch", async () => page([]));
  open();
  expect(await screen.findByText("暂无 Bot")).toBeVisible();
  expect(screen.queryByRole("searchbox", { name: "搜索 Bot" })).toBeNull();
  expect(screen.getByRole("button", { name: "从模板创建" })).toBeVisible();
  expect(screen.getByRole("button", { name: "新建 Bot" })).toBeVisible();
});

it("筛选无匹配时保留搜索焦点，可清除筛选", async () => {
  vi.stubGlobal("fetch", async () => page([bot]));
  open();
  const search = await screen.findByRole("searchbox", { name: "搜索 Bot" });
  search.focus();
  fireEvent.change(search, { target: { value: "未命中" } });
  expect(screen.getByText("没有匹配的 Bot")).toBeVisible();
  expect(search).toHaveFocus();
  click("清除筛选");
  expect(search).toHaveValue("");
  expect(screen.getByRole("article", { name: bot.name })).toBeVisible();
});

it.each([
  [false, " Bot", "暂无可选 Bot，请先在工作区设置的「Bot 与模板」中新建。"],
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

it.each([false, true])("重试时焦点留在结果区，主动移开后响应不抢焦点，模板=%s", async template => {
  let finish!: (response: Response) => void;
  const delayed = new Promise<Response>(resolve => { finish = resolve; });
  const read = vi.fn()
    .mockResolvedValueOnce(Response.json({ error: { message: "服务忙" } }, { status: 503 }))
    .mockReturnValueOnce(delayed);
  const bots = vi.fn(() => page([]));
  vi.stubGlobal("fetch", async (url: string) => template && url.startsWith(path + "?") ? bots() : read());
  open();
  if (template) fireEvent.click(await screen.findByRole("button", { name: "从模板创建" }));
  const button = await screen.findByRole("button", { name: template ? "重新读取模板" : "重新读取 Bot" });
  button.focus();
  fireEvent.click(button);
  const results = screen.getByRole("group", { name: template ? "模板选择结果" : "Bot 名录" });
  expect(results).toHaveFocus();
  expect(within(results).getByRole("status")).toHaveTextContent("正在读取");
  const outside = document.createElement("button");
  document.body.append(outside);
  outside.focus();
  finish(page([bot]));
  await screen.findByRole(template ? "button" : "article", { name: bot.name });
  expect(outside).toHaveFocus();
  outside.remove();
  expect(read).toHaveBeenCalledTimes(2);
  expect(bots).toHaveBeenCalledTimes(template ? 1 : 0);
});

it("模板重试成功后连续确认不会误选，按 Escape 返回 Bot 列表", async () => {
  const templates = vi.fn()
    .mockResolvedValueOnce(Response.json({ error: { message: "服务忙" } }, { status: 503 }))
    .mockResolvedValueOnce(page([bot]));
  vi.stubGlobal("fetch", async (url: string) => url.startsWith(path + "?") ? page([]) : templates());
  open();
  fireEvent.click(await screen.findByRole("button", { name: "从模板创建" }));
  const retry = await screen.findByRole("button", { name: "重新读取模板" });
  retry.focus();
  fireEvent.click(retry);
  await screen.findByRole("button", { name: bot.name });
  const results = screen.getByRole("group", { name: "模板选择结果" });
  expect(results).toHaveFocus();
  fireEvent.keyDown(results, { key: "Enter", repeat: true });
  expect(screen.getByRole("button", { name: bot.name })).toBeVisible();
  expect(fireEvent.keyDown(results, { key: "Escape" })).toBe(false);
  expect(screen.getByRole("button", { name: "从模板创建" })).toHaveFocus();
});

it("空白创建 Bot 时校验必填项，工作区头像与技能随资料保存，重试沿用原请求", async () => {
  const calls: RequestInit[] = [];
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    if (url.startsWith(path + "?")) return page([]);
    if (url !== path || init.method !== "POST") throw Error("意外写入");
    calls.push(init);
    if (calls.length === 1) throw new TypeError();
    return Response.json({ ...bot, ...JSON.parse(String(init.body)) });
  });
  const save = open();
  await screen.findByText("暂无 Bot");
  click("新建 Bot");
  click("创建 Bot");
  expect(screen.getByLabelText("名称")).toHaveFocus();
  expect(screen.getAllByRole("alert")).toHaveLength(3);
  type("名称", " 复核 ");
  type("角色", " 核对资料 ");
  type("技能", "sql， review");
  click("选择头像");
  fireEvent.click(screen.getByRole("radio", { name: "星星" }));
  fireEvent.click(screen.getByRole("radio", { name: "蓝色" }));
  click("收起头像选项");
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
  expect(JSON.parse(String(calls[0].body))).toEqual({ name: "复核", role: "核对资料", provider_id: "test",
    avatar: bot.avatar, skills: ["sql", "review"], model: "", thinking_level: "" });
  expect(pendingWrites()).toHaveLength(0);
  expect(localStorage.getItem("aw:v1:avatar:reviewer")).toBeNull();
  expect(screen.getByRole("button", { name: "新建 Bot" })).toHaveFocus();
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
    return Response.json({ ...bot, ...body });
  });
  const save = open();
  fireEvent.click(await screen.findByRole("button", { name: "从模板创建" }));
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
  expect(writes).toEqual([{ name: "预设复核", role: bot.role, provider_id: "test", template_profile_id: "s1",
    avatar: expect.objectContaining({ shape: expect.any(String), tint: expect.any(String) }),
    model: "", thinking_level: "", skills: [] }]);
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
  const save = open();
  expect(await screen.findByRole("alert")).toHaveTextContent("服务忙");
  expect(screen.queryByText("暂无 Bot")).toBeNull();
  failed = false;
  click("重新读取 Bot");
  const row = await screen.findByRole("article", { name: "复核" });
  fireEvent.change(screen.getByLabelText("搜索 Bot"), { target: { value: "核对资料" } });
  expect(screen.queryByRole("article", { name: "开发" })).toBeNull();
  fireEvent.click(within(row).getByRole("button", { name: "编辑 Bot" }));
  expect(screen.getByRole("img", { name: "预览 蓝色星星" })).toBeVisible();
  click("选择头像");
  fireEvent.click(screen.getByRole("radio", { name: "南瓜" }));
  fireEvent.keyDown(screen.getByRole("radio", { name: "南瓜" }), { key: "Escape" });
  expect(screen.getByRole("button", { name: "选择头像" })).toHaveFocus();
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
  const view = (revision: number) => <Bots providers={providers} revision={0} templateRevision={revision} onMutation={vi.fn()} />;
  const { rerender } = render(view(1));
  fireEvent.click(await screen.findByRole("button", { name: "从模板创建" }));
  fireEvent.click(await screen.findByRole("button", { name: "复核模板" }));
  type("名称", "复核二组");
  archived = true;
  rerender(view(2));
  expect(await screen.findByRole("alert")).toHaveTextContent("模板已变更或不可用");
  expect(screen.getByLabelText("名称")).toHaveValue("复核二组");
  expect(screen.getByRole("button", { name: "创建 Bot" })).toBeDisabled();
  click("返回 Bot 列表");
  click("放弃修改");
  expect(screen.getByRole("button", { name: "从模板创建" })).toHaveFocus();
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
  const save = open();
  fireEvent.click(await screen.findByRole("button", { name: "编辑 Bot" }));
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

it("刷新后恢复筛选、编辑目标与记忆审核页，不把已编辑内容写入链接", async () => {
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
    const props = { providers, revision: 0, templateRevision: 0, onMutation: vi.fn() };
    const current = render(<Bots {...props} />);
    expect(await screen.findByLabelText("名称")).toHaveValue(bot.name);
    type("名称", "私密草稿");
    expect(decodeURIComponent(location.hash)).not.toContain("私密草稿");
    click("返回 Bot 列表");
    click("放弃修改");
    expect(screen.getByRole("searchbox", { name: "搜索 Bot" })).toHaveValue("review");
    expect(location.hash).not.toContain("bot=");
    current.unmount();
    history.replaceState(null, "", "/#aw?page=bots&bot=reviewer&doc=memory&view=approved&before=saved");
    render(<Bots {...props} />);
    expect(await screen.findByText("暂无已批准的建议")).toBeVisible();
    expect(reads.some(url => url.includes("before=saved") && url.includes("status=approved"))).toBe(true);
    click("记忆条目");
    expect(location.hash).toContain("view=entries");
    expect(location.hash).not.toContain("before=");
    click("返回 Bot 列表");
    expect(location.hash).toBe("#aw?page=bots");
    expect(writes).toEqual([]);
  } finally {
    history.replaceState(null, "", "/");
  }
});
