import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { BotMemory, MemoryAction, MemoryCandidate } from "../../api/botMemory";
import { BotDocuments } from "./BotDocuments";

const bot = { id: "bot/id", name: "校对" };
const root = "/api/v1/bots/bot%2Fid";
const source = { candidate_id: "first", project_id: "p", channel_id: "c", member_id: "writer",
  turn_id: "turn-11", message_id: "message-23", source: "[来源](https://example.invalid) <img src=/load>",
  created_at: "2026-12-26T01:00:00Z" };
const suggestion: MemoryCandidate = { ...source, bot_id: bot.id, content: "修改 SOUL.md\n![页面](/image)", status: "pending" };
const reviewed_at = "2026-12-26T02:00:00Z";
const button = (name: string) => screen.getByRole("button", { name });
const click = (name: string) => fireEvent.click(button(name));
const select = (name: string) => fireEvent.click(screen.getByRole("tab", { name }));
const failure = (status: number) => Response.json({ error: { message: "请重新核对。" } }, { status });
const empty: BotMemory = { bot_id: bot.id, revision: "v1", items: [] };
const saved = { id: "m", content: "核对原始页码", project_id: "p", channel_id: "c", origin: "editor" as const,
  source, source_revision: "v2", updated_at: reviewed_at };

async function open(options: {
  disk?: BotMemory;
  read?: (params: URLSearchParams) => Response | Promise<Response>;
  write?: (action: MemoryAction) => Response | Promise<Response>;
} = {}) {
  const writes: RequestInit[] = [];
  vi.stubGlobal("fetch", async (path: string, init: RequestInit) => {
    if (path === root + "/memory") return Response.json(options.disk ?? empty);
    if (path === root + "/memory/actions") {
      writes.push(init);
      return options.write?.(JSON.parse(String(init.body))) ?? failure(400);
    }
    if (path.startsWith(root + "/memory/candidates?")) {
      return options.read?.(new URLSearchParams(path.split("?")[1])) ?? Response.json({ items: [suggestion], pending_count: 1 });
    }
    if (path.startsWith("/api/v1/projects?")) return Response.json({ items: [{ id: "p", name: "产品" }, { id: "q", name: "运营" }] });
    if (path.startsWith("/api/v1/projects/p/channels?")) return Response.json({ items: [{ id: "c", name: "写作", project_id: "p" }] });
    if (path.startsWith("/api/v1/projects/q/channels?")) return Response.json({ items: [{ id: "d", name: "排版", project_id: "q" }] });
    const kind = path.slice((root + "/documents/").length);
    return Response.json({ kind, bot_id: kind === "user" ? undefined : bot.id, revision: "v1", path: "/本机/" + kind + ".md",
      origin: "initial", updated_at: source.created_at, content: "" });
  });
  render(<BotDocuments bot={bot} close={vi.fn()} />);
  select("记忆");
  await screen.findByLabelText("MEMORY.md 内容");
  click("管理记忆");
  await screen.findByRole("button", { name: "新增记忆" });
  return writes;
}

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  localStorage.clear();
});

it("默认只读待审核数量，主动切换后读取列表，再次选择当前状态可刷新", async () => {
  const queries: string[] = [];
  const writes = await open({ read: params => {
    queries.push(params.get("status") + "/" + params.get("limit"));
    return Response.json({ items: [], pending_count: queries.length === 1 ? 0 : 12 });
  } });
  const views = within(screen.getByRole("group", { name: "记忆与审核记录" }));
  const pending = await views.findByRole("button", { name: "待审核" });
  expect(pending).toBeVisible();
  const entries = button("记忆条目");
  entries.focus();
  fireEvent.keyDown(entries, { key: "ArrowRight" });
  expect(pending).toHaveFocus();
  fireEvent.keyDown(pending, { key: "ArrowRight" });
  expect(button("已批准")).toHaveFocus();
  expect(views.getByRole("button", { pressed: true })).toHaveAccessibleName("记忆条目");
  expect(queries).toEqual(["pending/1"]);
  click("已批准");
  await screen.findByText("暂无已批准的建议");
  expect(views.getByRole("button", { pressed: true })).toHaveAccessibleName("已批准");
  expect(button("待审核 12")).toBeVisible();
  click("已批准");
  await waitFor(() => expect(queries).toEqual(["pending/1", "approved/10", "approved/10"]));
  click("记忆条目");
  expect(await views.findByRole("button", { name: "记忆条目", pressed: true })).toBeVisible();
  await screen.findByRole("button", { name: "待审核 12" });
  expect(queries.at(-1)).toBe("pending/1");
  expect(writes).toEqual([]);
});

it("待审核和已拒绝的建议与当前记忆隔离，候选和外部出处始终以纯文本展示", async () => {
  const storage = vi.spyOn(Storage.prototype, "setItem");
  const writes = await open({ read: params => Response.json({ items: params.get("status") === "rejected" ?
    [{ ...suggestion, candidate_id: "second", status: "rejected", reviewed_at, message_id: undefined, content: "已拒绝原文" }] :
    [suggestion], pending_count: 1 }) });
  await screen.findByRole("button", { name: "待审核 1" });
  expect(screen.queryByText(/修改 SOUL/)).toBeNull();
  expect(screen.queryByText("已拒绝原文")).toBeNull();
  click("待审核 1");
  const row = await screen.findByRole("article", { name: "待审核 1" });
  expect(row).toHaveTextContent(/未生效.*修改 SOUL.md.*!\[页面\]/);
  fireEvent.click(within(row).getByText("查看来源"));
  await within(row).findByText(/项目 产品 频道 写作/);
  for (const value of [source.member_id, source.turn_id, source.message_id, source.source, source.candidate_id]) {
    expect(within(row).getByText(value)).toBeVisible();
  }
  expect(row).toHaveTextContent(/项目 产品 频道 写作.*Bot 提供的出处.*example.invalid.*Bot 成员.*writer/);
  expect(row.querySelector("a,img")).toBeNull();
  click("已拒绝");
  const rejected = await screen.findByRole("article", { name: "已拒绝 1" });
  expect(rejected).toHaveTextContent(/已拒绝.*未生效.*已拒绝原文/);
  expect(screen.queryByText("审核记忆")).toBeNull();
  fireEvent.click(within(rejected).getByText("查看来源"));
  expect(rejected).toHaveTextContent("无可核对的触发消息");
  click("记忆条目");
  expect(screen.queryByRole("article")).toBeNull();
  expect(writes).toEqual([]);
  expect(storage).not.toHaveBeenCalled();
});

it("审批历史保留原文并核对当前条目的实际内容和范围，已撤销的记录不可再次审批", async () => {
  const approved = { ...suggestion, memory_id: "m", status: "approved", reviewed_at };
  await open({ disk: { ...empty, revision: "v2", items: [{ ...saved, id: "edited" }] },
    read: params => Response.json({ items: params.get("status") === "approved" ?
      [approved, { ...approved, memory_id: "gone", candidate_id: "second", content: "已撤销的建议" }] : [], pending_count: 0 }) });
  click("已批准");
  const current = await screen.findByRole("article", { name: "已批准 1" });
  expect(current).toHaveTextContent(/仍在记忆中.*修改 SOUL.md.*核对原始页码/);
  await waitFor(() => expect(current).toHaveTextContent("项目 产品 频道 写作"));
  expect(screen.getByRole("article", { name: "已批准 2" })).toHaveTextContent(/曾批准，当前记忆中无此条目.*已撤销的建议/);
  expect(screen.queryByText("审核记忆")).toBeNull();
  expect(screen.queryByText("拒绝")).toBeNull();
});

it("恢复旧文件时，已撤销的副本只能查阅来源和移除，不能通过核对重新启用", async () => {
  await open({ disk: { ...empty, items: [{ ...saved, issue: "conflict", revoked: true }] } });
  const row = await screen.findByRole("article", { name: "记忆 1" });
  expect(row).toHaveTextContent("已撤销，副本不生效");
  expect(screen.queryByText("核对记忆")).toBeNull();
  expect(screen.queryByText("编辑记忆")).toBeNull();
  expect(button("移除副本")).toBeEnabled();
  fireEvent.click(within(row).getByText("查看来源"));
  expect(within(row).getByText(source.source)).toBeVisible();
});

it("读取失败或 Bot 不匹配时不伪装为空队列，跨页和切换审核状态不会显示迟到的旧结果", async () => {
  let resolveOld: (response: Response) => void;
  const old = new Promise<Response>(resolve => { resolveOld = resolve; });
  let failureMode = "unavailable";
  const writes = await open({ read: params => {
    if (failureMode === "unavailable") return failure(503);
    if (failureMode === "mismatch") return Response.json({ items: [{ ...suggestion, bot_id: "other" }], pending_count: 2 });
    if (params.get("status") === "rejected") return Response.json({ items: [], pending_count: 2 });
    if (params.get("before") === "a+b") return old;
    return Response.json({ pending_count: 2, next_cursor: "a+b", items: [suggestion] });
  } });
  await screen.findByText(/建议读取失败/);
  expect(screen.queryByRole("button", { name: "待审核 0" })).toBeNull();
  expect(button("新增记忆")).toBeEnabled();
  failureMode = "mismatch";
  click("重新读取建议");
  await screen.findByText(/建议与所选 Bot 或审核状态不符/);
  expect(screen.queryByText(/修改 SOUL/)).toBeNull();
  failureMode = "";
  click("重新读取建议");
  fireEvent.click(await screen.findByRole("button", { name: "待审核 2" }));
  fireEvent.click(await screen.findByRole("button", { name: "查看更早建议" }));
  expect(screen.getByRole("button", { name: /^待审核/, pressed: true })).toHaveFocus();
  click("已拒绝");
  await screen.findByText("暂无已拒绝的建议");
  await act(async () => { resolveOld(Response.json({ items: [{ ...suggestion, bot_id: "other" }], pending_count: 2 })); });
  expect(screen.queryByText(/修改 SOUL/)).toBeNull();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(writes).toEqual([]);
});

const change = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });
const beforeUnload = () => window.dispatchEvent(new Event("beforeunload", { cancelable: true }));

async function review() {
  fireEvent.click(await screen.findByRole("button", { name: "待审核 1" }));
  fireEvent.click(await screen.findByRole("button", { name: "审核记忆" }));
  await screen.findByRole("option", { name: "写作" });
  return screen.getByLabelText("记忆内容");
}

it("批准前核对原文、范围和草稿，取消不写入，批准后可查看来源并单独撤销", async () => {
  const options = {
    disk: empty,
    read: () => Response.json(options.disk.revision === "v1" ?
      { items: [suggestion], pending_count: 1 } : { items: [], pending_count: 0 }),
    write: (action: MemoryAction) => {
      options.disk = action.action === "remove" ? { ...empty, revision: "v3" } :
        { ...empty, revision: "v2", items: [saved] };
      return Response.json(options.disk);
    },
  };
  const writes = await open(options);
  const editor = await review();
  expect(editor).toHaveFocus();
  expect(editor).toHaveValue(suggestion.content);
  expect(screen.getByLabelText("适用项目")).toHaveValue("p");
  expect(screen.getByLabelText("适用频道")).toHaveValue("c");
  expect(screen.getByText(/仅在此频道和子区中参考/)).toBeVisible();
  expect(beforeUnload()).toBe(true);
  change("记忆内容", saved.content);
  expect(beforeUnload()).toBe(false);
  click("批准为参考");
  const impact = screen.getByRole("alert");
  expect(impact).toHaveTextContent(/项目 产品 频道 写作/);
  expect(impact).toHaveTextContent(/仅供此 Bot 参考/);
  expect(impact).toHaveTextContent(/修改 SOUL.md/);
  expect(impact).toHaveTextContent(saved.content);
  expect(impact.querySelector("a,img")).toBeNull();
  expect(button("继续编辑")).toHaveFocus();
  fireEvent.keyDown(button("继续编辑"), { key: "Escape" });
  expect(editor).toHaveFocus();
  expect(editor).toHaveValue(saved.content);
  expect(writes).toEqual([]);
  click("批准为参考");
  click("确认批准");
  await screen.findByRole("button", { name: "待审核" });
  expect(button("编辑记忆")).toHaveFocus();
  expect(beforeUnload()).toBe(true);
  expect(writes.map(write => JSON.parse(String(write.body)))).toEqual([
    { action: "approve", base_revision: "v1", content: saved.content, candidate_id: "first", project_id: "p", channel_id: "c" },
  ]);
  const row = screen.getByRole("article", { name: "记忆 1" });
  fireEvent.click(within(row).getByText("查看来源"));
  expect(within(row).getByText(source.source)).toBeVisible();
  click("撤销批准");
  expect(screen.getByRole("alert")).toHaveTextContent(/保留审核记录/);
  click("取消");
  expect(button("撤销批准")).toHaveFocus();
  click("撤销批准");
  click("确认撤销");
  await screen.findByText("已撤销批准");
  expect(screen.queryByRole("article")).toBeNull();
  expect(writes).toHaveLength(2);
  expect(JSON.parse(String(writes[1].body))).toEqual({ action: "remove", base_revision: "v2", id: "m" });
});

it("拒绝时可取消，确认仅提交候选编号和原版本，不改磁盘，不授予任何范围", async () => {
  let rejected = false;
  const writes = await open({
    read: () => Response.json(rejected ? { items: [], pending_count: 0 } : { items: [suggestion], pending_count: 1 }),
    write: () => { rejected = true; return Response.json(empty); },
  });
  fireEvent.click(await screen.findByRole("button", { name: "待审核 1" }));
  fireEvent.click(await screen.findByRole("button", { name: "拒绝" }));
  expect(screen.getByRole("alert")).toHaveTextContent(/不写入 MEMORY.md.*修改 SOUL.md/);
  expect(button("取消")).toHaveFocus();
  click("取消");
  expect(button("拒绝")).toHaveFocus();
  expect(writes).toEqual([]);
  click("拒绝");
  click("确认拒绝");
  await screen.findByText("已拒绝建议");
  await screen.findByRole("button", { name: "待审核" });
  expect(writes.map(write => JSON.parse(String(write.body)))).toEqual([
    { action: "reject", candidate_id: "first", base_revision: "v1" },
  ]);
  expect(screen.queryByRole("article")).toBeNull();
});

it.each([
  { project: "p", channel: "", scope: { project_id: "p" }, note: "仅在此项目的全部频道和子区中参考" },
  { project: "q", channel: "d", scope: { project_id: "q", channel_id: "d" }, note: "项目 运营 频道 排版" },
  { project: "", channel: "", scope: { confirm_global: true }, note: "此 Bot 在所有项目和私聊中都能参考" },
])("显式修改范围并核对期限后才批准，选择 $note", async ({ project, channel, scope, note }) => {
  const expires = "2033-04-05T10:30";
  const expires_at = new Date(expires).toISOString();
  const writes = await open({ write: () => Response.json({ ...empty, revision: "v2",
    items: [{ ...saved, project_id: project || undefined, channel_id: channel || undefined, expires_at }] }) });
  await review();
  change("记忆内容", saved.content);
  change("适用项目", project);
  if (channel) await screen.findByRole("option", { name: "排版" });
  change("适用频道", channel);
  change("到期时间", expires);
  await waitFor(() => expect(button("批准为参考")).toBeEnabled());
  click("批准为参考");
  expect(screen.getByRole("alert")).toHaveTextContent(note);
  expect(screen.getByRole("alert")).toHaveTextContent(/2033.*到期/);
  expect(writes).toEqual([]);
  click("确认批准");
  await screen.findByText("已批准为参考");
  expect(writes.map(write => JSON.parse(String(write.body)))).toEqual([
    { action: "approve", candidate_id: "first", base_revision: "v1", content: saved.content, expires_at, ...scope },
  ]);
});

it("审核期间切换文档和取消退出保留编辑稿，断线后只按原幂等键重试，草稿和出处不写本机日志", async () => {
  const storage = vi.spyOn(Storage.prototype, "setItem");
  let finishRetry: (response: Response) => void;
  const retry = new Promise<Response>(resolve => { finishRetry = resolve; });
  let offline = true;
  const options = {
    disk: empty,
    read: () => Response.json(options.disk.revision === "v1" ?
      { items: [suggestion], pending_count: 1 } : { items: [], pending_count: 0 }),
    write: () => {
      options.disk = { ...empty, revision: "v2", items: [saved] };
      if (offline) throw new TypeError();
      return retry;
    },
  };
  const writes = await open(options);
  await review();
  change("记忆内容", saved.content);
  select("用户偏好");
  await screen.findByLabelText("USER.md 内容");
  expect(screen.queryByText(/修改 SOUL/)).toBeNull();
  select("记忆");
  expect(screen.getByLabelText("记忆内容")).toHaveValue(saved.content);
  await waitFor(() => expect(button("批准为参考")).toBeEnabled());
  click("批准为参考");
  click("返回 Bot 列表");
  expect(screen.getByRole("alert")).toHaveTextContent(/离开会放弃.*草稿/);
  click("继续编辑");
  await waitFor(() => expect(screen.getByLabelText("记忆内容")).toHaveFocus());
  expect(writes).toEqual([]);
  click("批准为参考");
  click("确认批准");
  await screen.findByText("重试原请求");
  expect(button("重试原请求")).toHaveFocus();
  expect(beforeUnload()).toBe(false);
  select("角色设定");
  await screen.findByLabelText("SOUL.md 内容");
  select("记忆");
  const editor = screen.getByLabelText("记忆内容");
  expect(editor).toHaveValue(saved.content);
  expect(editor).toBeDisabled();
  expect(button("编辑原文")).toBeDisabled();
  click("返回 Bot 列表");
  expect(screen.getByText(/部分写入尚未确认/)).toBeVisible();
  click("继续编辑");
  await waitFor(() => expect(button("重试原请求")).toHaveFocus());
  offline = false;
  click("重试原请求");
  expect(beforeUnload()).toBe(false);
  let canLeaveOnFocus: boolean | undefined;
  screen.getByRole("region", { name: "记忆条目" }).addEventListener("focusin", () => {
    canLeaveOnFocus = beforeUnload();
  }, { once: true });
  await act(async () => { finishRetry(Response.json(options.disk)); });
  await screen.findByText("已批准为参考");
  expect(canLeaveOnFocus).toBe(true);
  expect(writes).toHaveLength(2);
  const keys = writes.map(write => new Headers(write.headers).get("Idempotency-Key"));
  expect(keys[0]).toBeTruthy();
  expect(keys[1]).toBe(keys[0]);
  expect(writes[0].body).toBe(writes[1].body);
  expect(String(writes[0].body)).not.toContain("source");
  expect(beforeUnload()).toBe(true);
  expect(storage).not.toHaveBeenCalled();
});

it("批准记忆后，其他文档的未保存草稿仍阻止离开", async () => {
  const options = {
    disk: empty,
    write: () => {
      options.disk = { ...empty, revision: "v2", items: [saved] };
      return Response.json(options.disk);
    },
  };
  await open(options);
  select("用户偏好");
  await screen.findByLabelText("USER.md 内容");
  change("USER.md 内容", "还未保存的偏好");
  select("记忆");
  await review();
  change("记忆内容", saved.content);
  click("批准为参考");
  click("确认批准");
  await screen.findByText("已批准为参考");
  expect(beforeUnload()).toBe(false);
  select("用户偏好");
  expect(screen.getByLabelText("USER.md 内容")).toHaveValue("还未保存的偏好");
  change("USER.md 内容", "");
  expect(beforeUnload()).toBe(true);
});

it("同一建议已被他人审核时保留草稿并阻止重复批准，取消后可核对最新队列", async () => {
  let reviewed = false;
  const writes = await open({
    read: () => Response.json(reviewed ? { items: [], pending_count: 0 } : { items: [suggestion], pending_count: 1 }),
    write: () => { reviewed = true; return failure(409); },
  });
  const editor = await review();
  change("记忆内容", saved.content);
  click("批准为参考");
  click("确认批准");
  await screen.findByText(/本页已找不到这条待审核建议/);
  expect(editor).toHaveValue(saved.content);
  expect(button("批准为参考")).toBeDisabled();
  click("取消编辑");
  click("放弃草稿");
  expect(screen.getByText("暂无待审核的建议")).toBeVisible();
  expect(button("待审核")).toHaveFocus();
  expect(writes).toHaveLength(1);
});

it("来源频道不可核对时不能换成更宽范围绕过，仍可拒绝", async () => {
  const writes = await open({ read: () => Response.json({ items: [{ ...suggestion, channel_id: "archived" }], pending_count: 1 }) });
  await review();
  expect(screen.getByText(/来源项目或频道不可用/)).toBeVisible();
  expect(screen.getByLabelText("适用频道")).toHaveValue("archived");
  expect(button("批准为参考")).toBeDisabled();
  change("适用项目", "");
  expect(button("批准为参考")).toBeDisabled();
  click("取消编辑");
  click("放弃草稿");
  expect(button("审核记忆")).toHaveFocus();
  click("拒绝");
  expect(button("确认拒绝")).toBeEnabled();
  expect(writes).toEqual([]);
});

it("返回审核窗口时重新读取另一窗口的决定，即使拒绝没有改变文档版本", async () => {
  let pending = true;
  const writes = await open({ read: () => Response.json({
    items: pending ? [suggestion] : [], pending_count: pending ? 1 : 0,
  }) });
  await screen.findByRole("button", { name: "待审核 1" });
  click("待审核 1");
  await screen.findByRole("article", { name: "待审核 1" });
  pending = false;
  fireEvent.focus(window);
  await screen.findByRole("button", { name: "待审核" });
  expect(screen.queryByRole("article")).toBeNull();
  expect(writes).toEqual([]);
});

it("另一窗口完成审核后保留本地修改稿，不允许重复批准", async () => {
  let pending = true;
  const writes = await open({ read: () => Response.json({
    items: pending ? [suggestion] : [], pending_count: pending ? 1 : 0,
  }) });
  await review();
  change("记忆内容", "保留我的修订");
  pending = false;
  fireEvent(document, new Event("visibilitychange"));
  await screen.findByText(/本页已找不到这条待审核建议/);
  expect(screen.getByLabelText("记忆内容")).toHaveValue("保留我的修订");
  expect(button("批准为参考")).toBeDisabled();
  expect(writes).toEqual([]);
});

it("有效条目的同文副本不会显示为原批准已撤销", async () => {
  await open({ disk: { ...empty, items: [saved, { ...saved, id: "copy", issue: "conflict", revoked: true }] } });
  const copy = await screen.findByRole("article", { name: "记忆 2" });
  expect(copy).toHaveTextContent("重复副本不生效");
  expect(copy).not.toHaveTextContent("已撤销");
  expect(within(copy).getByRole("button", { name: "移除副本" })).toBeEnabled();
  expect(within(screen.getByRole("article", { name: "记忆 1" })).getByRole("button", { name: "撤销批准" })).toBeEnabled();
});
